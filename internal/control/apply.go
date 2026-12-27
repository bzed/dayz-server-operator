// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/safefs"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	// applyUnit runs dzo units sync. dzo-apply.service would be the unit of a server with the name "apply".
	applyUnit = "dzo-apply@site.service"
	// applyFile is its result, below paths.db.
	applyFile = "apply.json"
	// applyMode is the mode of that file.
	applyMode = 0o600
	// maxOutput bounds the output in it, in bytes.
	maxOutput = 16 << 10
	// maxResult bounds the file when it is read: JSON makes six bytes of some.
	maxResult = 8 * maxOutput
	// maxProblem bounds the text of one error, in bytes.
	maxProblem = 4 << 10
	// compareEvery is how often the configuration is compared with what is applied, if nothing says that it is
	// another one.
	compareEvery = time.Minute
)

// applyLimits end a sync that hangs. It waits up to 30 seconds for the lock of the units and as long for dzo
// serve, and systemctl gives up after 90 seconds. The signal lets it write its result.
var applyLimits = []string{"RuntimeMaxSec=300", "TimeoutStopSec=30"}

// applied is what is known about the configuration.
type applied struct {
	// looking is taken by the one look at a time. It guards prints.
	looking chan struct{}
	prints  site.Fingerprinter

	mu       sync.Mutex // guards the rest
	loaded   map[string]string
	announce jobs.Timeline
	stale    bool // loaded is newer than found
	found    found
	at       time.Time // of the look that found it
	result   stamp     // of the result file then

	phase applyPhase
	turn  int // counts the applies
}

// applyPhase is what is known about the unit of an apply.
type applyPhase int

const (
	applyUnknown  applyPhase = iota // systemd knows
	applyStarting                   // Apply works on it
	applyIdle                       // it is down, and only Apply starts it
)

// found is what a look found.
type found struct {
	files, errs []api.Scoped
	// opts say where the units are, and servers which server a unit file is about, by its path.
	opts    units.Options
	servers map[string]string
}

func (f found) text() string { return strings.Join(texts(f.errs), "\n") }

func texts(list []api.Scoped) []string {
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = s.Text
	}
	return out
}

func (a *applied) setAnnounce(tree *site.Tree) {
	d := tree.Site.Defaults.Restarts.Announce
	a.mu.Lock()
	defer a.mu.Unlock()
	a.announce = jobs.Configured(d.Minutes, d.Lock, d.Kick, d.Text)
}

// Loaded gives the fingerprint of the site that dzo serve works with now, taken before it was read: what has
// changed since then counts as changed. Nil means that there is none, then every file does.
func (c *Control) Loaded(fp map[string]string) {
	c.config.mu.Lock()
	defer c.config.mu.Unlock()
	c.config.loaded, c.config.stale = fp, true
}

// Fingerprint returns that of the site as it is now. It shares its memory with the looks of ConfigState, so that
// no file is read twice, and waits for the one that is under way.
func (c *Control) Fingerprint(ctx context.Context) (map[string]string, error) {
	leave, err := c.config.look(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return c.config.prints.Fingerprint(ctx, c.o.Cfg.Paths.Site)
}

// look waits until no other look is under way.
func (a *applied) look(ctx context.Context) (leave func(), err error) {
	select {
	case a.looking <- struct{}{}:
		return func() { <-a.looking }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("control: %w", ctx.Err())
	}
}

// ConfigState compares the configuration with what is applied. It looks at most once a minute, and again after a
// reload of dzo serve and after an apply. What systemd has not taken yet is always as of now. An error means only
// that ctx has ended.
func (c *Control) ConfigState(ctx context.Context) (api.ConfigState, error) {
	var s api.ConfigState
	// In this order: once the service is down, its result is there.
	applying, known := c.applying(ctx)
	rec := c.lastApply()
	if rec != nil && rec.Running && rec.unit() == SaveUnit {
		// A save applies with a unit of its own. It is asked after the file, and the file is read once more
		// then, so that a result that is written in between is not missed either.
		applying, known = c.saveApplying(ctx)
		rec = c.lastApply()
	}
	s.Applying = applying || !known && rec != nil && rec.Running
	switch {
	case rec == nil || rec.Running && s.Applying:
	case rec.Running:
		s.Last = &rec.ApplyResult
		s.Last.OK = false
		s.Last.Output = "it ended without a result, see journalctl --user -u " + strings.TrimSuffix(rec.unit(), ".service")
	default:
		s.Last = &rec.ApplyResult
	}
	f, err := c.compare(ctx, false)
	if err != nil {
		return api.ConfigState{}, err
	}
	s.Files, s.Errors = c.withUnapplied(f), f.errs
	s.Changed, s.Error = texts(s.Files), f.text()
	c.config.mu.Lock()
	defer c.config.mu.Unlock()
	s.Announce = c.config.announce
	return s, nil
}

// compare returns what the last look found, or looks again if that is old, or if fresh is set.
func (c *Control) compare(ctx context.Context, fresh bool) (found, error) {
	a := &c.config
	leave, err := a.look(ctx)
	if err != nil {
		return found{}, err
	}
	defer leave()
	result, now := stampsOf([]string{c.applyPath()})[0], c.now() // before the look, so that no change is lost
	a.mu.Lock()
	age := now.Sub(a.at)
	if !fresh && !a.stale && result == a.result && age >= 0 && age < compareEvery {
		defer a.mu.Unlock()
		return a.found, nil
	}
	loaded := a.loaded
	a.stale = false
	a.mu.Unlock()
	f := c.examine(ctx, loaded)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil { // it stopped half way
		a.stale = true
		return found{}, fmt.Errorf("control: %w", err)
	}
	a.found, a.at, a.result = f, now, result
	return f, nil
}

// examine compares the site and the units with what is applied. It does what dzo units sync and the reload of dzo
// serve do, as a dry run, so that everything that they would refuse is an error. It changes nothing and takes no
// lock.
func (c *Control) examine(ctx context.Context, loaded map[string]string) (f found) {
	wrong := func(err error) { f.errs = append(f.errs, c.scoped(err)...) }
	o, err := c.o.Units()
	if err != nil {
		wrong(err)
		o = units.Options{Cfg: c.o.Cfg}
	}
	f.opts = o
	now, ferr := c.config.prints.Fingerprint(ctx, o.Cfg.Paths.Site)
	if ferr != nil { // for example no site at all, which would load as an empty one
		wrong(ferr)
		return f
	}
	for _, name := range site.Diff(loaded, now) {
		f.files = append(f.files, api.Scoped{Instance: siteOwner(name), Text: c.shown(name)})
	}
	if err == nil {
		res, err := changedUnits(ctx, o, c.o.Lifecycle)
		if err != nil {
			wrong(err)
		}
		f.servers = res.Servers
		f.files = append(f.files, c.unitFiles(f, slices.Concat(res.Written, res.Removed))...)
	}
	return f
}

// withUnapplied are the files of the last look and those that systemd has not taken, sorted.
func (c *Control) withUnapplied(f found) []api.Scoped {
	files := slices.Concat(f.files, c.unitFiles(f, units.Unapplied(f.opts)))
	slices.SortFunc(files, func(a, b api.Scoped) int {
		return cmp.Or(cmp.Compare(a.Text, b.Text), cmp.Compare(a.Instance, b.Instance))
	})
	return slices.Compact(files)
}

// unitFiles are the unit files with these paths, without the directories of the host.
func (c *Control) unitFiles(f found, paths []string) []api.Scoped {
	out := make([]api.Scoped, 0, len(paths))
	for _, path := range paths {
		name := filepath.Base(path)
		for _, dir := range []string{f.opts.QuadletDir, f.opts.UnitDir} {
			if rel, ok := strings.CutPrefix(path, dir+string(filepath.Separator)); ok && dir != "" {
				name = rel
			}
		}
		out = append(out, api.Scoped{Instance: f.servers[path], Text: c.shown(name)})
	}
	return out
}

// shown is the name of a file for a client. Whoever writes the site chooses it, and can take a secret or an end of
// line for it.
func (c *Control) shown(name string) string { return jobs.Printable(tidy(c.scrub(name), maxProblem)) }

// changedUnits tells which unit files a sync would write or remove. The unit of a server that is held back because
// of a waiting update is not one of them.
func changedUnits(ctx context.Context, o units.Options, lc instance.Lifecycle) (units.Result, error) {
	tree, err := site.LoadTree(o.Cfg.Paths.Site)
	if err != nil {
		return units.Result{}, err
	}
	if _, err := resolve.ResolveAll(o.Cfg, tree); err != nil {
		return units.Result{}, err
	}
	return units.Sync(ctx, o, tree, lc, true)
}

// siteOwner is the server that a file of the site belongs to, "" for one of the whole site.
func siteOwner(name string) string {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) == 3 && parts[0] == "instances" {
		return parts[1]
	}
	return ""
}

// scoped takes the errors of the site apart, each with the server that it is about.
func (c *Control) scoped(err error) []api.Scoped {
	if all, ok := err.(interface{ Unwrap() []error }); ok && err.Error() == errors.Join(all.Unwrap()...).Error() { //nolint:errorlint // only what LoadTree joined
		var out []api.Scoped
		for _, e := range all.Unwrap() {
			out = append(out, c.scoped(e)...)
		}
		return out
	}
	var instance string
	if s, ok := err.(*site.ScopeError); ok { //nolint:errorlint // one inside another error does not speak for all of it
		instance = s.Instance
	}
	return []api.Scoped{{Instance: instance, Text: tidy(c.scrub(err.Error()), maxProblem)}}
}

func (c *Control) scrub(s string) string {
	if c.o.Scrub == nil {
		return s
	}
	return c.o.Scrub(s)
}

// tidy is a text for a client: without control characters but the ends of its lines, and only its end if it is
// longer than limit bytes.
func tidy(s string, limit int) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = jobs.Printable(lines[i])
	}
	s = strings.Join(lines, "\n")
	if len(s) > limit {
		s = strings.ToValidUTF8(s[len(s)-limit:], "")
	}
	return s
}

// Apply starts dzo units sync as a service of its own, which outlives dzo serve and reloads it. It looks at the
// configuration first, whatever ConfigState said. No error means that the service has started. Every other end is
// in the result file as well, because the client may have its answer before: but not ErrApplying, whose apply writes
// a result of its own.
func (c *Control) Apply(ctx context.Context, actor string) error {
	// A save that puts its commit on the servers applies the configuration as well: one at a time.
	if c.savingNow(ctx) {
		return api.ErrApplying
	}
	a := &c.config
	a.mu.Lock()
	if a.phase == applyStarting {
		a.mu.Unlock()
		return api.ErrApplying
	}
	a.phase = applyStarting
	a.turn++
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.phase = applyUnknown
	}()

	// The service takes the actor from the file: its command line is for everybody on the host.
	began := applyRecord{ApplyResult: api.ApplyResult{Time: c.now(), Actor: actor}, Running: true}
	failed := func(err error) error {
		text := tidy(c.scrub(fmt.Sprintf("the configuration was not applied: %v", err)), maxProblem)
		began.Running, began.Output = false, text
		c.problem("result of the apply", began.write(c.applyPath()))
		return &startError{text, err}
	}
	switch up, err := c.applyRuns(ctx); {
	case err != nil:
		err = fmt.Errorf("it is not known whether the configuration is being applied: %w", err)
		if rec := c.lastApply(); rec != nil && rec.Running { // maybe it is, and then this is its file
			return err
		}
		return failed(err)
	case up:
		return api.ErrApplying
	}
	f, err := c.compare(ctx, true)
	if err != nil {
		return failed(err)
	}
	if len(f.errs) > 0 {
		return failed(&api.ConfigError{Text: f.text()})
	}
	if err := BeginApply(c.applyPath(), applyUnit, began.Time, actor); err != nil {
		return err
	}
	// From here on it is not given up half way: nobody would know whether it runs.
	ctx = context.WithoutCancel(ctx)
	err = c.launcher.StartUnit(ctx, applyUnit, applyLimits, "units", "sync", "--result", c.applyPath())
	if err == nil {
		return nil
	}
	if up, uerr := c.applyRuns(ctx); uerr == nil && up {
		return nil
	}
	if rec := c.lastApply(); rec != nil && !rec.Running { // over already
		return nil
	}
	return failed(err)
}

// startError is an error with a text that hides the secrets.
type startError struct {
	text string
	err  error
}

func (e *startError) Error() string { return e.text }
func (e *startError) Unwrap() error { return e.err }

// applying reports whether the configuration is being applied. known is false if systemd does not say.
func (c *Control) applying(ctx context.Context) (running, known bool) {
	a := &c.config
	a.mu.Lock()
	phase, turn := a.phase, a.turn
	a.mu.Unlock()
	switch phase {
	case applyStarting:
		return true, true
	case applyIdle:
		return false, true
	}
	up, err := c.applyRuns(ctx)
	if ctx.Err() == nil { // else nobody waits any more
		c.problem("apply", err)
	}
	if err != nil {
		return false, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.turn != turn { // another one began meanwhile
		return true, true
	}
	if !up && a.phase == applyUnknown {
		a.phase = applyIdle
	}
	return up, true
}

func (c *Control) applyRuns(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, systemdWait)
	defer cancel()
	state, err := c.o.Lifecycle.UnitState(ctx, applyUnit)
	return err == nil && !instance.Down(state), err
}

func (c *Control) applyPath() string { return ApplyPath(c.o.Cfg.Paths.DB) }

// ApplyPath is where the result of the last apply is, below paths.db. An apply of dzo serve writes it,
// and so does a save that applies its own commit: the last one shows in the web interface.
func ApplyPath(dbDir string) string { return filepath.Join(dbDir, applyFile) }

// applyRecord is the content of the result file.
type applyRecord struct {
	api.ApplyResult
	// Running is there from the start until the service has a result.
	Running bool `json:"running,omitempty"`
	// Unit is the service that applies, in the file only: a save applies with a unit of its own. "" is the
	// apply of dzo serve.
	Unit string `json:"unit,omitempty"`
}

// unit is the service that writes the result.
func (r *applyRecord) unit() string {
	if r.Unit == "" {
		return applyUnit
	}
	return r.Unit
}

// lastApply returns the content of the result file, nil without one.
func (c *Control) lastApply() *applyRecord {
	r, err := readApply(c.applyPath())
	c.problem(applyFile, err)
	return r
}

func readApply(path string) (*applyRecord, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // nothing was applied yet
	}
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	defer func() { _ = root.Close() }() // only read from
	b, err := safefs.ReadFile(root, filepath.Base(path), maxResult)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // as above
	}
	if err != nil {
		return nil, fmt.Errorf("control: %w", err)
	}
	var r applyRecord
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("control: %s: %w", path, err)
	}
	return &r, nil
}

func (r applyRecord) write(path string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("control: %w", err)
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("control: %w", err)
	}
	defer func() { _ = root.Close() }() // the write reports its own errors
	if err := safefs.WriteFileSync(root, filepath.Base(path), append(b, '\n'), applyMode); err != nil {
		return fmt.Errorf("control: %w", err)
	}
	return nil
}

// BeginApply writes the record that says that an apply is running, before its service starts. The
// command of the service writes the result over it, with this actor: its command line is for
// everybody on the host. unit is the service that applies, "" for the apply of dzo serve.
func BeginApply(path, unit string, now time.Time, actor string) error {
	return applyRecord{ApplyResult: api.ApplyResult{Time: now, Actor: actor}, Running: true, Unit: unit}.write(path)
}

// FinishApply writes the result of dzo units sync --result to the file that Apply has given it. The output is
// without secrets, and only its end is kept if it is long. failed is why the sync failed.
func FinishApply(path string, now time.Time, output string, failed error) error {
	r := applyRecord{ApplyResult: api.ApplyResult{Time: now, OK: failed == nil, Output: tidy(output, maxOutput)}}
	if began, err := readApply(path); err == nil && began != nil {
		r.Actor, r.Unit = began.Actor, began.Unit
	}
	return r.write(path)
}
