// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package control knows for dzo serve what happens to every server: the job that runs or failed, the next
// scheduled restart, the updates that wait and the maintenance. It takes this from the files of the jobs,
// from systemd and from the update check, never from the schedule in the site, and says so when something is
// not known. It also launches and cancels the jobs for the API, and compares the configuration with what is
// applied (apply.go).
package control

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
	"github.com/bzed/dayz-server-operator/internal/updates"
)

// systemdWait is how long systemd has for an answer.
const systemdWait = 10 * time.Second

// decisionLasts is how long a decision of the update check is good for: the check runs at least every hour.
const decisionLasts = 90 * time.Minute

// Options are what a Control works with.
type Options struct {
	Cfg *config.Config
	// Hubs get the state of every server.
	Hubs      *admin.Registry
	Lifecycle instance.Lifecycle
	// Launcher starts and cancels the jobs. Its Store is that of Cfg.
	Launcher jobs.Launcher
	// Units are the options of a unit sync, with the configuration as it is now: dzo units sync reads it anew
	// too. ConfigState and Apply need them.
	Units func() (units.Options, error)
	// Scrub hides the secrets in an error or an output. Nil hides nothing.
	Scrub func(string) string
	// Logf receives what cannot be read, once until it changes. Nil logs nothing.
	Logf func(format string, args ...any)
	// Now is the clock, and each value of Tick makes Watch look at the files. Tests set them; nil means the
	// real clock, once a second.
	Now  func() time.Time
	Tick <-chan time.Time
	// Edit are the parts of a save that Watch settles and notes. The zero value looks after none.
	Edit EditOptions
	// SavePoll is how often a cancel looks at the record of a save. Nil means every 200 ms; tests set it.
	SavePoll <-chan time.Time
}

// Control follows the servers of the site that Reloaded was given.
type Control struct {
	o        Options
	store    jobs.Store
	launcher jobs.Launcher
	mods     modCache
	config   applied
	// wake makes Watch look at once.
	wake chan struct{}

	// saveLock is the one save of the web interface: a channel of one place, so that a caller can wait for it
	// with its context. The look at the record of a save holds it for all of its work.
	saveLock chan struct{}
	// lookMu guards when Watch looks at the record of a save next, and what it saw there.
	lookMu     sync.Mutex
	lookStamps []stamp   // of the record file when it was looked at last
	lookAgain  bool      // the record that was read last is not over and noted
	lookNext   time.Time // when it may be looked at again although its file does not change

	// mu guards what the states are made of. It is held while they go to the hubs, so that an older state
	// never replaces a newer one.
	mu       sync.Mutex
	servers  map[string]*server
	reloaded time.Time
	answer   answer
	due      bool // something changed since systemd was asked last

	logMu  sync.Mutex
	logged map[string]string
}

// server is what the files say about one server.
type server struct {
	countdown         // as it was known last
	stamps    []stamp // of the files when they were read
	files     files
}

// learn takes the countdown of a newer answer, if that has one.
func (s *server) learn(c countdown) {
	if c.known {
		s.countdown = c
	}
}

// files is the content of the files of the jobs of a server. The errors are of those that cannot be read.
type files struct {
	rec     *jobs.Record
	recErr  error
	mark    *jobs.Mark // an empty one if it cannot be read
	markErr error
	last    *jobs.Entry
	lastErr error
}

func (f files) err() error { return errors.Join(f.recErr, f.markErr, f.lastErr) }

// answer is what is not in these files: what systemd, the installed mods and the update check said.
type answer struct {
	at      time.Time      // before systemd was asked
	units   instance.Units // nil without an answer
	waiting map[string]waiting
}

// waiting is why and which mods wait for the next start of a server.
type waiting struct {
	modState
	why     string // what the update check decided
	decided time.Time
}

// New returns a Control. It knows no server until Reloaded.
func New(o Options) *Control {
	store := jobs.Store{Dir: o.Cfg.Paths.DB}
	o.Launcher.Store = store
	return &Control{o: o, store: store, launcher: o.Launcher, mods: modCache{cfg: o.Cfg},
		config: applied{looking: make(chan struct{}, 1)}, wake: make(chan struct{}, 1), logged: map[string]string{},
		saveLock: make(chan struct{}, 1)}
}

// Reloaded gives the site that dzo serve works with now, whose servers have their hubs already. Each gets a
// state at once; what only systemd knows is unknown in that of a new server until Watch has asked it.
func (c *Control) Reloaded(tree *site.Tree) {
	c.mods.reset(tree)
	c.config.setAnnounce(tree)
	servers := map[string]*server{}
	for _, name := range tree.InstanceNames() {
		m := c.mods.of(name)
		c.problem("server "+name, m.err)
		servers[name] = &server{countdown: m.countdown}
	}
	c.mu.Lock()
	c.servers, c.reloaded = servers, c.now()
	c.due = true
	c.look()
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// oldest is when the update check must have decided for its reason to be shown: with the present site, and
// not too long ago. mu is held.
func (c *Control) oldest() time.Time {
	if t := c.now().Add(-decisionLasts); t.After(c.reloaded) {
		return t
	}
	return c.reloaded
}

// State asks for the present state of a server. A file that cannot be read, or a server that the site does
// not describe correctly, is an error, beside the state that says what is unknown. A systemd that does not
// answer is none: the state says so.
func (c *Control) State(ctx context.Context, name string) (jobs.State, error) {
	c.mu.Lock()
	var s server
	known, oldest := c.servers[name], c.oldest()
	if known != nil {
		s.countdown = known.countdown
	}
	c.mu.Unlock()
	if known == nil {
		return jobs.State{}, unknown(name)
	}
	a := c.ask(ctx, []string{name})
	s.learn(a.waiting[name].countdown) // it belongs to the error below
	s.files = c.read(name)
	return compose(name, s, a, oldest), errors.Join(s.files.err(), a.waiting[name].err)
}

func unknown(name string) error { return fmt.Errorf("control: unknown server %q", name) }

// has refuses a server that the site does not have: a stop would mark it as in maintenance.
func (c *Control) has(name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.servers[name] == nil {
		return unknown(name)
	}
	return nil
}

// Launch starts a job for a server of the site, see jobs.Launcher.Launch.
func (c *Control) Launch(ctx context.Context, r jobs.Request) (id string, err error) {
	if err := c.has(r.Instance); err != nil {
		return "", err
	}
	return c.launcher.Launch(ctx, r)
}

// Cancel ends the countdown of the job with this id, see jobs.Launcher.Cancel. Without an id it cancels
// nothing.
func (c *Control) Cancel(ctx context.Context, name, id, by string) (jobs.Record, error) {
	if id == "" {
		return jobs.Record{}, fmt.Errorf("%w: no id", jobs.ErrStaleJob)
	}
	return c.launcher.Cancel(ctx, name, id, by)
}

// History returns the last restarts of a server, newest first.
func (c *Control) History(name string, limit int) ([]jobs.Entry, error) {
	return c.store.History(name, limit)
}

// NotLaunched notes in the history of a server that a job of this request never began, and why.
func (c *Control) NotLaunched(r jobs.Request, why string) error {
	if err := c.has(r.Instance); err != nil {
		return err
	}
	return c.store.Append(r.Instance, jobs.Entry{
		Time: c.now(), Kind: r.Kind, Reason: r.Reason, Actor: r.Actor, Source: r.Source, Result: jobs.PhaseFailed, Error: why,
	})
}

// SetStartAfterReboot changes whether a server in maintenance starts again after a reboot of the host. Without
// a mark, or while the server runs, so that its mark is void, that is api.ErrNotInMaintenance.
func (c *Control) SetStartAfterReboot(ctx context.Context, name string, v bool) error {
	if err := c.has(name); err != nil {
		return err
	}
	unlock, err := c.store.LockContext(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	// A start removes the mark without this lock. Written back beside it, the mark would keep the server down.
	// No other job begins while the lock is held.
	busy, err := c.launcher.Busy(ctx, name)
	if err != nil {
		return err
	}
	if busy != nil && !busy.Record.Final() {
		return busy
	}
	switch state, err := c.o.Lifecycle.State(ctx, name); {
	case err != nil:
		return err
	case void(state):
		return api.ErrNotInMaintenance
	}
	mark, found, err := c.store.Mark(name)
	if err != nil {
		return err
	}
	if !found {
		return api.ErrNotInMaintenance
	}
	mark.StartAfterReboot = v
	return c.store.SetMark(name, mark)
}

// void reports whether a maintenance mark means nothing, because the server runs. The watchdog removes it.
func void(state string) bool {
	return state == "active" || state == "activating" || state == "reloading"
}

// read reads the files of the jobs of a server.
func (c *Control) read(name string) (f files) {
	var found bool
	var rec jobs.Record
	if rec, found, f.recErr = c.store.Load(name); found {
		f.rec = &rec
	}
	var mark jobs.Mark
	if mark, found, f.markErr = c.store.Mark(name); found || f.markErr != nil { // systemd does not start a server whose mark is there, whatever is in it
		mark.BootID = ""
		f.mark = &mark
	}
	var h []jobs.Entry
	if h, f.lastErr = c.store.History(name, 1); len(h) > 0 {
		f.last = &h[0]
	}
	return f
}

// ask asks systemd, once for all the servers, and looks up which updates wait and why. It changes nothing.
func (c *Control) ask(ctx context.Context, names []string) answer {
	a := answer{at: c.now(), waiting: map[string]waiting{}}
	if len(names) == 0 {
		return a // systemctl show would tell about systemd itself
	}
	var units []string
	for _, name := range names {
		units = append(append(units, instance.ServerUnits(name)...), jobs.UnitName(name))
	}
	sctx, cancel := context.WithTimeout(ctx, systemdWait)
	defer cancel()
	var err error
	a.units, err = c.o.Lifecycle.Units(sctx, units...)
	if ctx.Err() == nil { // else nobody waits any more
		c.problem("systemd", err)
	}
	check, err := updates.LoadState(updates.StatePath(c.o.Cfg))
	c.problem("update check", err)
	for _, name := range names {
		m := c.mods.of(name)
		c.problem("server "+name, m.err)
		w := waiting{modState: m}
		if i := check.Instances[name]; i != nil {
			w.why, w.decided = i.Decision, i.DecidedAt
		}
		a.waiting[name] = w
	}
	return a
}

// compose makes the state of a server. A decision of the update check that is not newer than oldest is left out.
func compose(name string, known server, a answer, oldest time.Time) jobs.State {
	f := known.files
	w, asked := a.waiting[name]
	s := jobs.State{
		Announce: known.announce, AnnounceUnknown: !known.known, Job: jobOf(name, f, a), Last: f.last, LastUnknown: f.lastErr != nil,
		Waiting: w.mods, WaitingUnknown: !asked || w.err != nil,
	}
	s.Server, _ = a.units.State(instance.ServerUnit(name))
	badMark := false
	if void(s.Server) {
		badMark = f.markErr != nil // the watchdog cannot remove it, and the scheduled restart fails
	} else {
		s.Maintenance = f.mark
	}
	next := a.units.NextRestart(name)
	switch {
	case f.recErr != nil || badMark:
		s.NextUnknown = true
	case s.Job != nil && s.Job.Kind == jobs.KindStop && !s.Job.Final(), // it ends in maintenance
		s.Maintenance != nil && s.Server != "": // the schedule skips it
	case !next.Known:
		s.NextUnknown = true
	case !next.Next.IsZero():
		at := next.Next.Local() // clients show it in the zone of the host
		s.Next = &at
	}
	if len(s.Waiting) > 0 {
		s.WaitingAt = s.Next
		if w.decided.After(oldest) {
			s.WaitingWhy = why(f, w)
		}
	}
	return s
}

// jobOf is the running job, or the last one if it failed.
func jobOf(name string, f files, a answer) *jobs.Record {
	if f.rec == nil {
		return nil
	}
	r := f.rec.Shown()
	switch r.Phase {
	case "", jobs.PhaseDone, jobs.PhaseCancelled:
		return nil
	case jobs.PhaseFailed, jobs.PhaseInterrupted:
		return &r
	}
	// A job saves its end before its unit goes, and saves its record after its unit has started. So this
	// one is dead if the record is older than an answer that has no unit.
	if unit, known := a.units.State(jobs.UnitName(name)); known && instance.Down(unit) && r.Updated.Before(a.at) {
		r.Error = fmt.Sprintf("the job died in the phase %s", r.Phase)
		r.Phase = jobs.PhaseInterrupted
	}
	return &r
}

// why is the reason of the update check, or "" if anything has happened to the server since: the check runs
// once an hour, and may speak of a restart that is over.
func why(f files, w waiting) string {
	if f.recErr != nil || f.lastErr != nil || f.rec != nil && (!f.rec.Final() || !w.decided.After(f.rec.Updated)) ||
		f.last != nil && !w.decided.After(f.last.Time) || !w.decided.After(w.started) {
		return ""
	}
	return w.why
}

// problem logs an error, once until it changes or is over.
func (c *Control) problem(what string, err error) {
	c.logMu.Lock()
	defer c.logMu.Unlock()
	if err == nil {
		delete(c.logged, what)
		return
	}
	if c.logged[what] == err.Error() {
		return
	}
	c.logged[what] = err.Error()
	if c.o.Logf != nil {
		c.o.Logf("state of the servers: %s: %v", what, err)
	}
}

func (c *Control) now() time.Time {
	if c.o.Now != nil {
		return c.o.Now()
	}
	return time.Now()
}
