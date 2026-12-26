// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/safefs"
)

const (
	// pollInterval is how often a running step looks for a control.
	pollInterval = time.Second
	// abortGrace is how long an aborted step may take to end before the job goes on without it.
	abortGrace = time.Second
	// shutdownGrace is how long a start that failed waits for the signal of a shutdown.
	shutdownGrace = 5 * time.Second
	// eventTimeout bounds one notification.
	eventTimeout = 10 * time.Second
	// unlockTimeout bounds the unlock of a server that could not be stopped.
	unlockTimeout = 20 * time.Second
	// defaultStopWait is the StopWait of a Runner without one.
	defaultStopWait = 5 * time.Minute
	// defaultStateTimeout is the StateTimeout of a Runner without one.
	defaultStateTimeout = 15 * time.Second
)

// Server starts and stops the unit of a server; instance.Lifecycle is one.
type Server interface {
	// State is the ActiveState of the unit, or instance.StateQueued. An error means that it is not known.
	State(ctx context.Context, name string) (string, error)
	// Start returns when the server is healthy, StartNoBlock at once.
	Start(ctx context.Context, name string) error
	StartNoBlock(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	// AckFailure resets the counter with which systemd limits the starts of the unit (restart_limit).
	AckFailure(ctx context.Context, name string) error
}

// Steps are the parts of a job that need the site and the configuration.
type Steps struct {
	// Check looks whether the server would start with its present configuration.
	Check func(ctx context.Context) error
	// Ready looks right before the stop of a restart whether the server could be deployed and started
	// again. It is quick and runs no scripts. When it fails, the server keeps running.
	Ready func(ctx context.Context) error
	// Down runs while the server is down: hooks, snapshot, wipe, unit switch. done reports whether a
	// point is finished, finish records one. It returns the mods it installed. After an error with
	// instance.ErrKeepDown the server is not started, after any other it is.
	Down func(ctx context.Context, r Record, done func(point string) bool, finish func(point string) error) (installed []string, err error)
	// Note says what the last Down did that did not end the job, for example that a snapshot failed and
	// the server starts anyway. The runner asks it after Down, also when Down returned an error. It may be
	// nil. A text goes into the note of the record and of the history entry.
	Note func() string
	// Got is asked after the start which mods came with it. It knows better than Down: a unit switch that
	// failed may still have brought them.
	Got func(r Record) []string
	// Rules say how the countdown of a job reaches the players; none means the default.
	Rules func(r Record) []instance.AnnounceRule
	// Dial and Notify reach the players, see instance.Countdown.
	Dial   func(ctx context.Context) (instance.Commander, error)
	Notify func(ctx context.Context, way, typ, text string, seconds int) error
}

// Runner runs the job of one server.
type Runner struct {
	Store  Store
	Server Server
	Steps  Steps
	BootID string // the running boot of the host, see BootID
	// CheckRestart runs Steps.Check before a restart that did not ask for it. It is for a caller that
	// knows already that the site is broken: without it the players would be kicked for nothing.
	CheckRestart bool
	// StopWait is how long a start waits for a server that is just stopping, 0 means five minutes. It
	// has to be longer than systemd waits before it kills the server.
	StopWait time.Duration
	// StateTimeout bounds one call of Server.State or Server.AckFailure, 0 means 15 seconds. Some are made under
	// the lock of the record, which everybody waits for who talks to the job.
	StateTimeout time.Duration
	Now          func() time.Time
	// Sleep waits for d or until ctx ends.
	Sleep func(ctx context.Context, d time.Duration)
	// Event sends a notification; the caller adds its targets.
	Event func(ctx context.Context, ev notify.Event)
	Log   func(format string, a ...any)
}

// Run runs the job id of a server to its end, or goes on with it: a process that systemd started
// again after a crash finds the record of the first one. It returns no error for a job that ended,
// whatever its result: that is the phase of the record. An error means that there is no such job, or that its
// first record cannot be saved, and then nothing was touched, or that ctx ended while the server was down; the record then stays
// unfinished, for the watchdog.
func (r Runner) Run(ctx context.Context, name, id string) (Record, error) {
	j := &job{Runner: r, name: name}
	if err := j.open(ctx, id); err != nil {
		return Record{}, err
	}
	defer j.sending.Wait()
	defer j.endTurn()
	j.tidyUp(ctx)
	for {
		var next Phase
		var err error
		switch now := j.record().Phase; now {
		case PhaseChecking:
			next = j.check(ctx)
		case PhaseAnnouncing, PhaseLocked, PhaseKicked:
			next = j.countdown(ctx)
		case PhaseStopping:
			next, err = j.stop(ctx)
		case PhaseDeploying:
			next, err = j.deploy(ctx)
		case PhaseStarting:
			next, err = j.start(ctx)
		default: // final, open refuses anything else
			j.conclude(ctx)
			return j.record(), nil
		}
		if err != nil {
			return j.record(), err
		}
		if next != j.record().Phase {
			j.update(func(r *Record) { r.enter(next, j.now()) })
		}
	}
}

// job is one run of a Runner.
type job struct {
	Runner
	name string

	told    bool           // the players were told about the countdown
	dead    *Record        // the job that this one replaced, if it died
	turn    func()         // gives the start lock back, nil without it
	sending sync.WaitGroup // the notifications that go out beside the job
	sendMu  sync.Mutex     // one at a time

	mu    sync.Mutex // guards rec and the order of its writes: Down records its points beside the loop
	rec   Record
	saved bool // the record on disk is rec
	// note is what Steps.Note said, which is what the history entry says about the job beside its error.
	note string
}

// open finds what to do: the record of this job, or its request.
func (j *job) open(ctx context.Context, id string) error {
	// The watchdog closes the record of a dead job under this lock.
	unlock, err := j.Store.Lock(j.name)
	if err != nil {
		if cerr := checkName(j.name); cerr != nil {
			return cerr
		}
		j.log("%v", err)
	} else {
		defer unlock()
	}
	rec, found, err := j.Store.Load(j.name)
	if found && id != "" && (rec.ID == id || rec.LaunchID == id) {
		return j.resume(ctx, rec, id)
	}
	req, rerr := j.Store.PeekRequest(id)
	if rerr != nil {
		if err != nil {
			rerr = fmt.Errorf("%w (%w)", rerr, err)
		}
		return fmt.Errorf("jobs: %s has no job %q, nothing was done: %w", j.name, id, rerr)
	}
	req.ID = id
	if err != nil {
		j.log("the last record is not readable, it is replaced: %v", err)
	}
	return j.begin(ctx, req, rec)
}

// begin starts the job of a request. The request goes away after the record is there, so that a crash
// in between loses nothing. last is the record that it replaces.
func (j *job) begin(ctx context.Context, req Request, last Record) error {
	if err := req.validate(j.name); err != nil {
		_, _ = j.Store.TakeRequest(req.ID) // it never gets better
		return err
	}
	if last.ID != "" && !last.Final() {
		j.interrupted(last)
	}
	rec := Record{Request: req, LaunchID: req.ID, Began: j.now(), BootID: j.BootID}
	var next Phase
	marked, merr := j.leftAlone(req)
	switch {
	case merr != nil:
		next, rec.Error = PhaseFailed, "the maintenance mark cannot be read, nothing was done: "+safefs.HostText(merr, merr.Error())
		j.log("the maintenance mark cannot be read, nothing was done: %v", merr)
	case marked:
		next, rec.Note = PhaseCancelled, noteMaintenance
		j.log("%s", noteMaintenance)
	case req.Kind == KindStart && j.up(ctx):
		next, rec.Note = PhaseDone, noteRunning
		_ = j.clearMark() // logged, and void while the server runs
	case req.Check, j.CheckRestart && req.Kind == KindRestart:
		next = PhaseChecking
	default:
		next = j.lead(ctx, req.Kind)
	}
	saved := j.update(func(r *Record) {
		*r = rec
		r.enter(next, j.now())
	})
	if !saved {
		// Without a record nobody could cancel the job, and nothing would unlock the server after a crash. The
		// server is as it was. A write that failed at its very end has left the record, though.
		now, _, _ := j.Store.Load(j.name)
		saved = now.ID == req.ID
	}
	if _, err := j.Store.TakeRequest(req.ID); err != nil {
		j.log("%v", err)
	}
	if !saved {
		return fmt.Errorf("jobs: the %s of %s did not begin, nothing was done: its record cannot be saved", req.Kind, j.name)
	}
	return nil
}

// leftAlone reports whether a server is in maintenance, for a restart that nobody asked for. Who launched it looked
// for the mark too, but a stop may have ended since.
func (j *job) leftAlone(r Request) (bool, error) {
	if r.Kind != KindRestart || r.Reason != ReasonScheduled && r.Reason != ReasonUpdate {
		return false, nil
	}
	_, marked, err := j.Store.Mark(j.name)
	return marked, err
}

// interrupted ends a job that has no unit any more, before the watchdog came to it: its record is about
// to be replaced.
func (j *job) interrupted(last Record) {
	dead := j.bury(last, PhaseInterrupted, "")
	dead.Phase = last.Phase // the one it died in
	j.dead = &dead
}

// bury ends the record of a dead job with a result, and writes the history. why is what else there is to
// say. It does not save the record.
func (j *job) bury(last Record, result Phase, why string) Record {
	j.log("the last job, a %s, ended in the phase %s", last.Kind, last.Phase)
	last.Error = also(last.Error, fmt.Sprintf("the job died in the phase %s", last.Phase))
	if why != "" {
		last.Error = also(last.Error, why)
	}
	last.Phase, last.Queued, last.Updated = result, false, j.now()
	j.addHistory(last)
	return last
}

// tidyUp does for a dead job what the watchdog does: it unlocks the server that it may have left locked,
// and sends the alert. The countdown of this job locks the server again.
func (j *job) tidyUp(ctx context.Context) {
	if j.dead == nil {
		return
	}
	rec := *j.dead
	if rec.Phase != PhaseChecking && j.up(ctx) {
		if err := j.unlock(ctx); err != nil {
			rec.Error = also(rec.Error, err.Error())
		}
	}
	j.sending.Go(func() { j.failed(context.WithoutCancel(ctx), rec) })
}

// failed sends the alert that a job failed.
func (j *job) failed(ctx context.Context, rec Record) {
	what := string(rec.Kind)
	if rec.Reason == ReasonUpdate {
		what = "mod update"
	}
	j.event(ctx, notify.KindJobFailed, map[string]any{"Job": what + " of " + j.name, "Error": rec.Error})
}

// resume goes on with the record of a process that died.
func (j *job) resume(ctx context.Context, rec Record, id string) error {
	rec.Instance = j.name
	if err := rec.usable(); err != nil {
		return err
	}
	if _, err := j.Store.PeekRequest(id); err == nil { // it died before it took the request
		_, _ = j.Store.TakeRequest(id)
	}
	j.rec, j.saved = rec, true
	if rec.Final() {
		return nil
	}
	j.log("going on with the %s in phase %s", rec.Kind, rec.Phase)
	j.told = !rec.DownAt.IsZero()
	next := rec.Phase
	if rec.CountingDown() && rec.Phase != PhaseChecking && (!j.told || j.down(ctx)) {
		next = j.lead(ctx, rec.Kind) // no countdown for a server that went down meanwhile
	}
	j.update(func(r *Record) {
		r.LaunchID, r.BootID = id, j.BootID
		if next != r.Phase || !j.told {
			r.enter(next, j.now())
		}
	})
	return nil
}

// validate refuses a request that this job must not act on.
func (r Request) validate(name string) error {
	if r.Instance != name {
		return fmt.Errorf("jobs: request %s is for %q, not for %q", r.ID, r.Instance, name)
	}
	switch r.Kind {
	case KindRestart, KindStop, KindStart:
	default:
		return fmt.Errorf("jobs: request %s has an unknown kind %q", r.ID, r.Kind)
	}
	return r.Validate()
}

// usable refuses a record that nothing can go on with.
func (r Record) usable() error {
	if !r.Final() && !r.CountingDown() && r.Phase != PhaseStopping && r.Phase != PhaseDeploying && r.Phase != PhaseStarting {
		return fmt.Errorf("jobs: the record of %s has an unknown phase %q", r.Instance, r.Phase)
	}
	return r.validate(r.Instance)
}

// enter changes the phase. A countdown begins with it, its times are set here.
func (r *Record) enter(p Phase, now time.Time) {
	r.Phase = p
	r.Queued = false
	if p == PhaseAnnouncing {
		at := func(minutes int) time.Time { return r.DownAt.Add(-time.Duration(minutes) * time.Minute) }
		r.DownAt = now.Add(time.Duration(r.Minutes) * time.Minute)
		r.LockAt, r.KickAt = at(r.Lock), at(r.Kick)
	}
}

func (j *job) record() Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.snapshot()
}

// snapshot is the record without a slice that a later change writes to. mu is held.
func (j *job) snapshot() Record {
	r := j.rec
	r.Points = slices.Clone(r.Points)
	return r
}

// update changes the record and saves it. A failed write is logged and the job goes on: a full disk
// must not leave a server down or locked. Only begin ends the job then.
func (j *job) update(change func(r *Record)) (saved bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	before := j.rec.Phase
	change(&j.rec)
	j.rec.Updated = j.now()
	if j.rec.Phase != before {
		j.log("phase %s", j.rec.Phase)
	}
	err := j.Store.Save(j.rec)
	if err != nil {
		j.log("the record was not saved: %v", err)
	}
	j.saved = err == nil
	return j.saved
}

func (j *job) isSaved() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.saved
}

// takeNote asks Steps.Note after Down and records what it says: in the note of the record, beside what is
// there already, and apart for the history entry, which says only this.
func (j *job) takeNote() {
	if j.Steps.Note == nil {
		return
	}
	text := OneLine(j.Steps.Note(), maxError) // as long as an error of an entry
	if text == "" {
		return
	}
	j.mu.Lock()
	j.note = text
	j.mu.Unlock()
	j.update(func(r *Record) { r.Note = also(r.Note, text) })
}

// stepNote is what Steps.Note said, or "".
func (j *job) stepNote() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.note
}

// move enters the next phase together with what the last one brought about, in one write: after a crash
// in between, an error without its phase would stay on a run that goes well.
func (j *job) move(next Phase, change func(r *Record), errs ...error) Phase {
	for _, err := range errs {
		if err != nil {
			j.log("%v", err)
		}
	}
	j.update(func(r *Record) {
		if change != nil {
			change(r)
		}
		for _, err := range errs {
			if err != nil {
				r.Error = also(r.Error, err.Error())
			}
		}
		r.enter(next, j.now())
	})
	return next
}

// also adds a text to one that may be there already.
func also(have, text string) string {
	if have == "" {
		return text
	}
	return have + "; " + text
}

// conclude writes the history and sends the notifications of a job that ended. A process that was
// started again after the end does what the first one did not come to.
func (j *job) conclude(ctx context.Context) {
	rec := j.record()
	if j.isSaved() { // else a new process, which finds an older record, still needs it
		_, _ = j.Store.TakeControl(j.name, rec.ID) // the cancel that ended it, or one that came too late
	}
	if rec.didNothing() || !j.addHistory(rec) {
		return
	}
	j.sending.Wait() // one notification at a time
	ctx = context.WithoutCancel(ctx)
	switch {
	case rec.Phase == PhaseCancelled && rec.Error != "" && rec.EndedBy == EndedByShutdown && !j.stillUp(ctx):
		// It goes down with the host, and with it its lock.
	case rec.Phase == PhaseFailed, rec.Phase == PhaseCancelled && rec.Error != "": // the server may still be locked
		j.failed(ctx, rec)
	case rec.Unmarked:
		rec.Error = rec.Note
		j.failed(ctx, rec)
	case rec.Phase == PhaseDone && rec.Kind != KindStop && len(rec.Installed) > 0:
		j.event(ctx, notify.KindModUpdateApplied, map[string]any{"Count": len(rec.Installed)})
	}
}

// stillUp reports whether the server runs although this job was told to end: then only the job was stopped, not the
// host. Without an answer of systemd it is the host.
func (j *job) stillUp(ctx context.Context) bool {
	state, err := j.state(ctx)
	return err == nil && isUp(state)
}

// didNothing reports whether the job was a start that found the server running or starting, or a restart that
// found it in maintenance. It gets no history entry, which would begin or end a hold and count as the last
// restart.
func (r Record) didNothing() bool {
	return r.Phase == PhaseCancelled && r.Note == noteMaintenance || r.Kind == KindStart && r.Phase == PhaseDone && (r.Note == noteRunning || r.Note == noteStarting)
}

// addHistory appends the entry of an ended job, unless it is there already.
func (j *job) addHistory(rec Record) (added bool) {
	h, err := j.Store.History(j.name, 0)
	if err != nil {
		j.log("%v", err)
	}
	if slices.ContainsFunc(h, func(e Entry) bool { return e.ID == rec.ID }) {
		return false
	}
	now := j.now()
	e := Entry{
		ID: rec.ID, Time: now, Kind: rec.Kind, Reason: rec.Reason, Mods: rec.Mods, Build: rec.Build,
		Actor: rec.Actor, Source: rec.Source, Result: rec.Phase, Error: rec.Error, Note: j.stepNote(), EndedBy: rec.EndedBy,
		Seconds: int(now.Sub(rec.Began) / time.Second),
	}
	if len(rec.Installed) > 0 {
		e.Mods = rec.Installed
	}
	if err := j.Store.Append(j.name, e); err != nil {
		j.log("the history was not written: %v", err)
	}
	return true
}

func (j *job) event(ctx context.Context, kind notify.Kind, data map[string]any) {
	if j.Event == nil {
		return
	}
	j.sendMu.Lock()
	defer j.sendMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, eventTimeout)
	defer cancel()
	j.Event(ctx, notify.Event{Kind: kind, Instance: j.name, Data: data})
}

func (j *job) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

func (j *job) sleep(ctx context.Context, d time.Duration) {
	if j.Sleep != nil {
		j.Sleep(ctx, d)
		return
	}
	sleep(ctx, d)
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (j *job) log(format string, a ...any) {
	if j.Log != nil {
		j.Log(format, a...)
	}
}
