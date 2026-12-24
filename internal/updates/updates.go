// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package updates is the update engine (§C7): `dzo update check [--apply]`,
// run hourly by a timer. It refreshes the mods in the download cache, finds
// the servers that run older generations than the cache has (pending updates),
// and acts on each by its policy. auto only decides: it starts a restart job,
// if the rules allow it now and no other restart brings the updates. The job
// announces, stops, deploys and starts. notify tells the admins once; manual
// only records. A new server build is only reported, never applied (D7), and
// while Steam wants a login nothing is downloaded and no server is restarted
// for an update.
package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/cache"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/steam"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	defaultCheckInterval = time.Hour
	// maxTolerance is how much before check_interval a check is due already, for the jitter of the
	// timer; a quarter of the interval if that is less.
	maxTolerance  = 5 * time.Minute
	steamReminder = 6 * time.Hour
	// BuildKey is how a pending server build shows in a pending list.
	BuildKey = "build"
)

// installAtRestart ends a reason why dzo does not restart a server itself.
const installAtRestart = "; the updates install at the next restart"

// InstanceState is what the engine remembers about one instance.
type InstanceState struct {
	LastCheck     time.Time `json:"last_check,omitzero"`
	Pending       []string  `json:"pending,omitempty"`
	PendingSince  time.Time `json:"pending_since,omitzero"`
	LastRestartAt time.Time `json:"last_restart_at,omitzero"` // only read, for a server without a restart in its history
	Notified      string    `json:"notified,omitempty"`       // the pending set the admins were told about
	Decision      string    `json:"decision,omitempty"`
	DecidedAt     time.Time `json:"decided_at,omitzero"` // Decision does not know what happened after it
	LastError     string    `json:"last_error,omitempty"`
}

// State is the engine's state file, below paths.cache.
type State struct {
	LastCheck     time.Time                 `json:"last_check,omitzero"`
	SteamNotified time.Time                 `json:"steam_notified,omitzero"`
	Instances     map[string]*InstanceState `json:"instances"`
}

// StatePath is where the state lives.
func StatePath(cfg *config.Config) string {
	return filepath.Join(cfg.Paths.Cache, "updates", "state.json")
}

// LoadState reads the state file; a missing file is an empty state.
func LoadState(path string) (State, error) {
	b, err := os.ReadFile(path) //nolint:gosec // dzo's cache
	if os.IsNotExist(err) {
		return State{Instances: map[string]*InstanceState{}}, nil
	}
	if err != nil {
		return State{}, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("updates: %s: %w", path, err)
	}
	if s.Instances == nil {
		s.Instances = map[string]*InstanceState{}
	}
	return s, nil
}

// Save writes the state atomically.
func (s State) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck // gone after the rename
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *State) inst(name string) *InstanceState {
	if s.Instances[name] == nil {
		s.Instances[name] = &InstanceState{}
	}
	return s.Instances[name]
}

// Pending sums the pending mod updates per instance (a pending server build
// is not an update dzo applies, and is not counted).
func (s State) Pending() map[string]int {
	out := map[string]int{}
	for n, i := range s.Instances {
		for _, p := range i.Pending {
			if p != BuildKey {
				out[n]++
			}
		}
	}
	return out
}

// Engine runs update checks. Everything with a side effect outside the cache
// and the state file is a function, so the policy logic is tested without
// Steam, systemd or a game server.
type Engine struct {
	Cfg  *config.Config
	Load func() (*site.Tree, error)
	Now  func() time.Time

	// Refresh brings the cache up to date for the mods of these instances
	// (workshop updates, local sources). An error wrapping steam.ErrAuthRequired
	// pauses the engine.
	Refresh func(ctx context.Context, instances []string) error
	// Launch starts the update restart of one instance, with the countdown t, and does not wait for
	// it. A *jobs.BusyError means that a job runs already.
	Launch func(ctx context.Context, inst *resolve.Instance, mods []string, t jobs.Timeline) error
	// Notify delivers an event; its failure never fails the check.
	Notify func(ctx context.Context, ev notify.Event) error
	// SteamAuthRequired reports whether Steam wants a login; MarkAuthRequired
	// records that it does.
	SteamAuthRequired func() bool
	MarkAuthRequired  func()
	// NextScheduledRestart returns the next maintenance restart. It is only asked for an instance
	// with apply_with_scheduled_restart.
	NextScheduledRestart func(ctx context.Context, inst *resolve.Instance) (instance.Schedule, error)
	// History returns the history of the restarts, stops and starts of a server, newest first.
	History func(name string) ([]jobs.Entry, error)
	// Marked reports whether a server is in maintenance.
	Marked func(name string) bool
	Log    func(format string, a ...any)
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) logf(format string, a ...any) {
	if e.Log != nil {
		e.Log(format, a...)
	}
}

func (e *Engine) notify(ctx context.Context, ev notify.Event, inst *resolve.Instance) {
	if e.Notify == nil {
		return
	}
	if inst != nil {
		ev.Targets = inst.Notify.Discord // nil: the default webhook; empty: nobody
	}
	if err := e.Notify(ctx, ev); err != nil {
		e.logf("notification failed: %v", err)
	}
}

// Outcome is what happened to one instance.
type Outcome struct {
	Instance string
	Pending  []string
	Action   string // none, waiting, ready, notified, recorded, launched, failed
	Reason   string
	Err      error
}

// Report is the result of a check.
type Report struct {
	Paused    bool // Steam wants a login
	Refreshed bool
	Outcomes  []Outcome
}

func mods(pending []string) []string {
	var out []string
	for _, p := range pending {
		if p != BuildKey {
			out = append(out, p)
		}
	}
	return out
}

// DefaultAnnounceText is the countdown text of a mod update restart; the
// countdown appends " in N minutes".
const DefaultAnnounceText = "MOD UPDATE! Restart"

// timeline is the countdown of an update restart: updates.restart_announce, fitted as the units fit
// the numbers of a restart timer.
func timeline(inst *resolve.Instance) jobs.Timeline {
	a := inst.Updates.RestartAnnounce
	if strings.TrimSpace(a.Text) == "" {
		a.Text = DefaultAnnounceText
	}
	return jobs.Timeline{Minutes: a.Minutes, Lock: a.Lock, Kick: a.Kick, Text: a.Text}.Fitted(false, false)
}

// Check runs one update check. Without apply it only refreshes, records and
// notifies; with apply it also starts the update restarts that the policy and
// the rules of an instance allow now. The state is saved after each instance.
func (e *Engine) Check(ctx context.Context, apply bool) (Report, error) {
	var rep Report
	path := StatePath(e.Cfg)
	st, err := LoadState(path)
	if err != nil {
		return rep, err
	}
	tree, err := e.Load()
	if err != nil {
		return rep, err
	}
	now := e.now()
	names := tree.InstanceNames()
	insts, failed := e.resolveAll(tree, names)

	if e.SteamAuthRequired != nil && e.SteamAuthRequired() {
		rep.Paused = true
		e.pause(ctx, &st, names, insts, now, "the Steam login has expired")
		return rep, st.Save(path)
	}

	var due []string
	for _, n := range names {
		inst := insts[n]
		if inst == nil {
			continue
		}
		iv := inst.Updates.CheckInterval.Std()
		if iv <= 0 {
			iv = defaultCheckInterval
		}
		if last := st.inst(n).LastCheck; last.IsZero() || now.Sub(last) >= iv-min(maxTolerance, iv/4) {
			due = append(due, n)
		}
	}
	if len(due) > 0 && e.Refresh != nil {
		if err := e.Refresh(ctx, due); err != nil {
			if errors.Is(err, steam.ErrAuthRequired) {
				if e.MarkAuthRequired != nil {
					e.MarkAuthRequired()
				}
				rep.Paused = true
				e.pause(ctx, &st, names, insts, now, err.Error())
				return rep, st.Save(path)
			}
			e.logf("refresh failed: %v", err)
			e.notify(ctx, notify.Event{Kind: notify.KindJobFailed, Data: map[string]any{"Job": "update check", "Error": err.Error()}}, nil)
		} else {
			rep.Refreshed = true
		}
		// An instance has the generations of the time it was resolved; also a failed refresh may
		// have brought some.
		insts, failed = e.resolveAll(tree, names)
	}
	for _, n := range due {
		st.inst(n).LastCheck = now
	}
	st.LastCheck = now
	// What waits is looked up on every run, whether a check is due or not: any restart installs it.
	for _, n := range names {
		if insts[n] != nil {
			e.record(&st, insts[n], now)
		}
	}

	for _, n := range names {
		var out Outcome
		st.inst(n).DecidedAt = e.now()
		if inst := insts[n]; inst != nil {
			out = e.act(ctx, &st, inst, apply)
		} else {
			out = Outcome{Instance: n, Action: "failed", Err: failed[n]}
			unresolved(st.inst(n))
		}
		rep.Outcomes = append(rep.Outcomes, out)
		if err := st.Save(path); err != nil {
			return rep, err
		}
	}
	return rep, st.Save(path)
}

// resolveAll resolves the instances; those that do not resolve are in failed.
func (e *Engine) resolveAll(tree *site.Tree, names []string) (insts map[string]*resolve.Instance, failed map[string]error) {
	insts, failed = map[string]*resolve.Instance{}, map[string]error{}
	for _, n := range names {
		inst, err := resolve.Resolve(e.Cfg, tree, n)
		if err != nil {
			failed[n] = err
			continue
		}
		insts[n] = inst
	}
	return insts, failed
}

// record notes what waits for the next start of a server.
func (e *Engine) record(st *State, inst *resolve.Instance, now time.Time) {
	is := st.inst(inst.Name)
	pending := pendingOf(inst)
	if len(pending) == 0 {
		is.Pending, is.PendingSince, is.Notified, is.LastError = nil, time.Time{}, "", ""
		return
	}
	if is.PendingSince.IsZero() || len(mods(is.Pending)) == 0 {
		is.PendingSince = now
	} else if e.History != nil {
		// What waited before the restart of a job is installed, so what waits now is newer. act
		// reports an error of the history.
		if h, err := e.History(inst.Name); err == nil && lastInstall(h).After(is.PendingSince) {
			is.PendingSince = now
		}
	}
	is.Pending = pending
}

// lastInstall is the time of the newest restart or start of a job that was done; those install what
// waits. A crash, after which systemd starts the server with what it had, does not. h is newest first.
func lastInstall(h []jobs.Entry) time.Time {
	for _, x := range h {
		if x.Result == jobs.PhaseDone && x.Kind != jobs.KindStop && x.Reason != jobs.ReasonCrash {
			return x.Time
		}
	}
	return time.Time{}
}

// unresolved is the Decision of a server whose configuration does not resolve.
func unresolved(is *InstanceState) {
	is.Decision = ""
	if len(mods(is.Pending)) > 0 {
		is.Decision = "the configuration of the server is not valid"
	}
}

// byPolicy is why the updates of a server with the policy manual or notify wait; ok is false for auto.
func byPolicy(p site.UpdatePolicy) (reason, decision string, ok bool) {
	switch p {
	case site.PolicyManual:
		reason = "policy manual: restart when you are ready"
		return reason, reason, true
	case site.PolicyNotify:
		reason = "policy notify"
		return reason, reason + installAtRestart, true
	}
	return "", "", false
}

// pause tells that Steam wants a login, and notes for every server why its updates wait.
func (e *Engine) pause(ctx context.Context, st *State, names []string, insts map[string]*resolve.Instance, now time.Time, reason string) {
	for _, name := range names {
		st.inst(name).DecidedAt = now
		inst := insts[name]
		if inst == nil {
			unresolved(st.inst(name))
			continue
		}
		e.record(st, inst, now)
		is := st.inst(name)
		is.Decision = ""
		if len(mods(is.Pending)) == 0 {
			continue
		}
		var ok bool
		if _, is.Decision, ok = byPolicy(inst.Updates.Policy); !ok {
			is.Decision = "update restarts are paused until `dzo steam login` succeeds"
		}
	}
	if now.Sub(st.SteamNotified) >= steamReminder {
		st.SteamNotified = now
		e.notify(ctx, notify.Event{Kind: notify.KindSteamLoginRequired, Data: map[string]any{"Reason": reason}}, nil)
	}
	e.logf("paused: %s; nothing is downloaded and no server is restarted for an update until `dzo steam login` succeeds", reason)
}

// pendingOf lists the mods that wait for the next start of the server, and BuildKey if a newer server
// build is installed; sorted.
func pendingOf(inst *resolve.Instance) []string {
	out := units.Waiting(inst)
	if slices.Contains(units.Pending(inst), BuildKey) {
		out = append(out, BuildKey)
		sort.Strings(out)
	}
	return out
}

// fingerprint identifies a pending set by the mods and the generations they
// would be updated to, so a newer generation of the same mod is news again.
func fingerprint(inst *resolve.Instance, pending []string) string {
	var out []string
	for _, p := range pending {
		gen := ""
		for _, m := range inst.Mods {
			if m.Name == p {
				gen = m.Generation
			}
		}
		out = append(out, p+"@"+gen)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// act applies the instance's update policy to what is pending. Decision in the state says why the
// mod updates wait; it is shown after "N mod updates waiting:", and is empty if none does.
func (e *Engine) act(ctx context.Context, st *State, inst *resolve.Instance, apply bool) Outcome {
	is := st.inst(inst.Name)
	out := Outcome{Instance: inst.Name, Pending: is.Pending}
	modsPending := mods(is.Pending)
	is.Decision = ""
	if len(is.Pending) == 0 {
		out.Action, out.Reason = "none", "up to date"
		return out
	}
	if len(modsPending) == 0 {
		// only a new server build: reported, never applied (D7)
		out.Action, out.Reason = "recorded", "a new server build is installed; apply it with a restart when you are ready"
		return out
	}

	reason, decision, ok := byPolicy(inst.Updates.Policy)
	if !ok { // auto, or unset
		e.restart(ctx, is, inst, modsPending, apply, &out)
		return out
	}
	out.Action, out.Reason, is.Decision = "recorded", reason, decision
	if inst.Updates.Policy == site.PolicyNotify {
		if fp := fingerprint(inst, modsPending); is.Notified != fp {
			is.Notified = fp
			out.Action = "notified"
			e.notify(ctx, notify.Event{Kind: notify.KindModUpdateDetected, Instance: inst.Name, Data: map[string]any{"Count": len(modsPending)}}, inst)
		}
	}
	return out
}

// blocked reads whether something keeps the check from restarting a server at all: why is the
// reason, or empty. history is that of the server.
func (e *Engine) blocked(name string) (history []jobs.Entry, why string, err error) {
	if e.Marked != nil && e.Marked(name) {
		return nil, "the server is in maintenance; the updates install at its next start", nil
	}
	if e.History != nil {
		if history, err = e.History(name); err != nil {
			return nil, "", err
		}
	}
	if held, why := jobs.Held(history); held {
		return history, why + installAtRestart, nil
	}
	return history, "", nil
}

// restart decides about the update restart of an instance with the policy auto, and starts it.
func (e *Engine) restart(ctx context.Context, is *InstanceState, inst *resolve.Instance, modsPending []string, apply bool, out *Outcome) {
	wait := func(why string) {
		out.Action, out.Reason, is.Decision = "waiting", why, why
	}
	fail := func(err error, why string) {
		out.Action, out.Reason, out.Err, is.Decision = "failed", why, err, why
	}
	const unreadable = "the restart history cannot be read"
	history, why, err := e.blocked(inst.Name)
	switch {
	case err != nil:
		fail(err, unreadable)
		return
	case why != "":
		wait(why)
		return
	}
	countdown := timeline(inst)
	in := product.ScheduleInput{
		PendingSince: is.PendingSince, LastRestartAt: jobs.LastRestart(history), Now: e.now(),
		Lead: time.Duration(countdown.Minutes) * time.Minute,
	}
	if in.LastRestartAt.IsZero() {
		in.LastRestartAt = is.LastRestartAt // of a dzo without a history
	}
	if inst.Updates.ApplyWithScheduledRestart && e.NextScheduledRestart != nil {
		next, err := e.NextScheduledRestart(ctx, inst)
		switch {
		case err != nil:
			e.logf("the next scheduled restart of %s is not known: %v", inst.Name, err)
		case !next.Known:
			e.logf("the next scheduled restart of %s is not known", inst.Name)
		default:
			in.NextScheduledRestart = next.Next
		}
	}
	d, err := product.EvaluateSchedule(inst.Updates, in)
	switch {
	case err != nil:
		fail(err, "the update schedule is invalid")
	case !d.Apply:
		wait(d.Reason)
	case !apply:
		out.Action, out.Reason, is.Decision = "ready", d.Reason, d.Reason
	default:
		// Deciding takes time, and somebody may have stopped the server or cancelled a countdown.
		switch _, why, err := e.blocked(inst.Name); {
		case err != nil:
			fail(err, unreadable)
		case why != "":
			wait(why)
		default:
			err := e.Launch(ctx, inst, modsPending, countdown)
			var busy *jobs.BusyError
			switch {
			case errors.As(err, &busy):
				wait(busy.Error())
			case err != nil:
				e.launchFailed(ctx, is, inst, err)
				fail(err, "the update restart could not be started")
			default:
				out.Action, out.Reason, is.Decision = "launched", d.Reason, "an update restart was started"
				is.LastError = ""
			}
		}
	}
}

// randomID is what differs between two texts of the same error: the id of the request that was not written,
// or the name of its temporary file.
var randomID = regexp.MustCompile(`[0-9a-f]{16}`)

// launchFailed tells that there is no job, once per error: without one nobody else can, and the
// check tries again every hour.
func (e *Engine) launchFailed(ctx context.Context, is *InstanceState, inst *resolve.Instance, err error) {
	text := jobs.LaunchText(err)
	if randomID.ReplaceAllString(is.LastError, "") != randomID.ReplaceAllString(text, "") {
		e.notify(ctx, notify.Event{Kind: notify.KindJobFailed, Instance: inst.Name, Data: map[string]any{"Job": "mod update of " + inst.Name, "Error": text}}, inst)
	}
	is.LastError = text
}

// genStore is what GC needs of a cache store.
type genStore interface {
	Generations() ([]string, error)
	Current() (string, error)
	Remove(string) error
}

// GC removes generations that no instance uses any more and that are older
// than minAge: neither current, nor in the unit of a server, nor its pinned
// build, nor what a server runs since before its unit was rewritten. So a
// running server never sees files change. While an instance does not resolve
// or has a record that cannot be read, it is not known what that one uses, and
// nothing is removed. It returns what it removed.
func (e *Engine) GC(minAge time.Duration) ([]string, error) {
	tree, err := e.Load()
	if err != nil {
		return nil, err
	}
	type target struct {
		label string
		root  string
		store genStore
	}
	targets := map[string]target{}
	keep := map[[2]string]bool{} // the root of a store and a generation
	root := e.Cfg.Paths.Cache
	for name := range e.Cfg.Products {
		s := product.ProductStore(root, name)
		targets[s.Root] = target{label: "product " + name, root: s.Root, store: s}
	}
	for _, n := range tree.InstanceNames() {
		inst, err := resolve.Resolve(e.Cfg, tree, n)
		if err != nil {
			return nil, fmt.Errorf("updates: nothing was removed: %w", err)
		}
		// By name, so that it also finds a mod that has left the list.
		modStore := func(name string) *cache.Store {
			name = strings.TrimPrefix(name, "@")
			if id, err := strconv.ParseUint(name, 10, 64); err == nil { // the name of a local mod is never a number
				return product.ModStore(root, inst.Product.WorkshopAppID, id)
			}
			return product.LocalModStore(root, name)
		}
		for _, m := range inst.Mods {
			s := modStore(m.Name)
			targets[s.Root] = target{label: "mod " + m.Name, root: s.Root, store: s}
		}
		used, err := units.InUse(inst)
		if err != nil {
			return nil, fmt.Errorf("updates: nothing was removed: %w", err)
		}
		for _, g := range used {
			keep[[2]string{product.ProductStore(root, inst.Product.Name).Root, g.Build}] = true
			for name, gen := range g.Mods {
				keep[[2]string{modStore(name).Root, gen}] = true
			}
		}
	}
	var removed []string
	now := e.now()
	for _, t := range targets {
		ids, err := t.store.Generations()
		if err != nil {
			return removed, err
		}
		cur, _ := t.store.Current()
		for _, id := range ids {
			if id == cur || keep[[2]string{t.root, id}] {
				continue
			}
			fi, err := os.Stat(filepath.Join(t.root, id))
			if err != nil || now.Sub(fi.ModTime()) < minAge {
				continue
			}
			if err := t.store.Remove(id); err != nil {
				return removed, err
			}
			removed = append(removed, t.label+"/"+id)
		}
	}
	sort.Strings(removed)
	return removed, nil
}
