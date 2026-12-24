// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/safefs"
)

const (
	// requestAge is how old a request gets that nobody took. A launcher that lives takes its own back.
	requestAge = time.Hour
	// SourceWatchdog is the Source of the jobs that the watchdog launches.
	SourceWatchdog = "watchdog"
	// unsavedLimit is how long after the last write of a record that cannot be saved the watchdog still acts
	// on it. It cannot note what it did, and later somebody may have stopped or locked the server.
	unsavedLimit = 5 * time.Minute
	// unsavedAlert is the end of that time, in which the alert goes out: a run comes every minute, so this is
	// in one or two of them.
	unsavedAlert = 90 * time.Second
)

// Watchdog finishes or undoes what a job left behind that has no unit any more: the host or the user
// manager was restarted, or systemd gave up on it. It also ends the maintenance of a server that runs, and
// starts the servers in maintenance after a reboot of the host.
//
// It does nothing to a server whose job has a unit. Everything it does can be done again by the next run,
// so a run may be cut off anywhere. Two must not run at once, see Store.LockWatchdog.
type Watchdog struct {
	Store    Store
	Server   Server
	Launcher Launcher
	BootID   string // the running boot of the host, "" if it is not known
	// Unlock lets the players in again on a server that runs.
	Unlock func(ctx context.Context, name string) error
	// Alert tells the admins what became of a dead job, once for each change of its record.
	Alert func(ctx context.Context, name, what string)
	// PutBack is called before the server of a record is started without its job, unless that has finished
	// PointUnits: the unit may bring an update whose hook and snapshot did not run (units.PutBack). After an
	// error the server stays down.
	PutBack func(ctx context.Context, r Record) error
	Now     func() time.Time
	Log     func(string, ...any)
}

// Check looks after one server. Without an unfinished record and without a maintenance mark it only reads
// these two files. An error means that something is not known or did not work; the next run tries again.
func (w Watchdog) Check(ctx context.Context, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	j := &job{Runner: Runner{Store: w.Store, Server: w.Server, BootID: w.BootID, Now: w.Now, Log: w.Log}, name: name}
	var err error
	switch rec, ok := w.load(j); {
	case !ok:
	case rec.live():
		err = w.finish(ctx, j)
	default:
		err = w.maintenance(ctx, j)
	}
	return errors.Join(err, w.dropRequests(ctx, j))
}

// load reads the record, a zero one if there is none. One that nothing can go on with is only named in the
// log: nobody knows what became of the server.
func (w Watchdog) load(j *job) (rec Record, ok bool) {
	rec, found, err := w.Store.Load(j.name)
	if err == nil && found && !rec.Final() {
		rec.Instance = j.name
		err = rec.usable()
	}
	if err != nil {
		j.log("the record of the last job is not usable, nothing is done: %v", err)
		return Record{}, false
	}
	return rec, true
}

// found is what the watchdog sees below the lock of the record, while no job has a unit.
type found struct {
	rec    Record
	state  string // of the server
	unlock func()
}

// look takes the lock of the record and looks at everything again. nil means that there is nothing to do:
// a job is alive. The record is read last. A job saves its end before its unit goes, and a new one waits
// for the lock before it begins, so an unfinished record is that of a dead job.
func (w Watchdog) look(ctx context.Context, j *job) (*found, error) {
	unlock, err := w.Store.LockContext(ctx, j.name)
	if err != nil {
		return nil, err
	}
	f := &found{unlock: unlock}
	up, _, err := w.Launcher.unit(ctx, j.name)
	if err == nil && !up {
		f.state, err = w.state(ctx, j.name)
	}
	ok := false
	if err == nil && !up {
		f.rec, ok = w.load(j)
	}
	if !ok {
		unlock()
		return nil, err
	}
	return f, nil
}

func (w Watchdog) state(ctx context.Context, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultStateTimeout)
	defer cancel()
	state, err := w.Server.State(ctx, name)
	if err != nil {
		return "", fmt.Errorf("jobs: the state of %s is unknown: %w", name, err)
	}
	return state, nil
}

// rebooted reports whether the host was started again since the boot id.
func (w Watchdog) rebooted(id string) bool { return id != "" && w.BootID != "" && id != w.BootID }

// finish deals with an unfinished record.
func (w Watchdog) finish(ctx context.Context, j *job) error {
	if up, _, err := w.Launcher.unit(ctx, j.name); err != nil || up {
		return err
	}
	f, err := w.look(ctx, j)
	if f == nil {
		return err
	}
	if !f.rec.live() {
		f.unlock()
		return nil
	}
	// Before anything is done: what cannot be noted would be done again in every run.
	if err := w.Store.Save(f.rec); err != nil {
		return w.unsaved(ctx, j, f, err)
	}
	if w.waits(j, f) {
		f.unlock()
		return nil
	}
	var locked error
	if w.mayBeLocked(f) {
		// Not below the lock: RCon may take its time, and a new job needs it. If one begins meanwhile, it
		// closes the record itself.
		f.unlock()
		id := f.rec.ID
		locked = w.unlock(ctx, j.name)
		if f, err = w.look(ctx, j); f == nil {
			return err
		}
		if f.rec.ID != id || !f.rec.live() || w.waits(j, f) {
			f.unlock()
			return nil // the next run looks again
		}
	}
	kind := f.rec.Kind
	what, start, err := w.settle(ctx, j, f, locked)
	f.unlock()
	if start { // before the alert, which may take its time
		if err = w.maintenance(ctx, j); err != nil {
			what = also(what, fmt.Sprintf("it did not start yet, the next run tries again: %v", err))
		}
	}
	if what != "" {
		w.alert(ctx, j.name, kind, what)
	}
	return err
}

// waits reports whether an unfinished record is left to the next run. A server between two states is not
// touched. In the appliance it may be the game that the countdown locked: that goes on while its unit starts
// again, and does not answer before the unit is active.
func (w Watchdog) waits(j *job, f *found) bool {
	r, wait := f.rec, false
	switch {
	case f.state == instance.StateQueued:
		wait = true
	case w.goesOn(f): // a stop
	case f.state == stateStopping && !r.CountingDown():
		wait = true // a restart that is closed now would leave the server down
	case f.state == stateStopping, f.state == "activating":
		wait = r.Phase != PhaseChecking && !w.rebooted(r.BootID)
	}
	if wait {
		j.log("the last job is dead, and the server is %s: the next run looks again", f.state)
	}
	return wait
}

// unsaved does for a server what can be done without a record, which could not be saved because of err. It
// gives back the lock.
func (w Watchdog) unsaved(ctx context.Context, j *job, f *found, err error) error {
	r := f.rec
	died := fmt.Sprintf("the job died in the phase %s, and its record cannot be saved: ", r.Phase)
	what := errors.New(died + safefs.HostText(err, err.Error())) // the alert
	err = fmt.Errorf("%s%w", died, err)
	age := j.now().Sub(r.Updated)
	if age < 0 || age > unsavedLimit {
		f.unlock()
		return err
	}
	switch {
	case w.waits(j, f):
		f.unlock()
	case w.mayBeLocked(f):
		f.unlock()
		uerr := w.unlock(ctx, j.name)
		err, what = errors.Join(err, uerr), errors.Join(what, uerr)
	case r.Kind != KindStop && !r.CountingDown() && instance.Down(f.state):
		serr := w.start(ctx, j, r)
		err, what = errors.Join(err, serr), errors.Join(what, serr)
		f.unlock()
	default:
		f.unlock()
	}
	if age > unsavedLimit-unsavedAlert {
		w.alert(ctx, j.name, r.Kind, what.Error())
	}
	return err
}

// mayBeLocked reports whether the dead job may have locked the server that runs now, and does not go on
// with it. After a reboot it is another process. For one that is still starting see waits.
func (w Watchdog) mayBeLocked(f *found) bool {
	return isUp(f.state) && f.rec.Phase != PhaseChecking && !w.rebooted(f.rec.BootID) && !w.goesOn(f)
}

// goesOn reports whether the job of the record is started again: once, to finish a stop, or for a server
// that is down.
func (w Watchdog) goesOn(f *found) bool {
	r := f.rec
	switch {
	case r.CountingDown() || r.Relaunched:
		return false
	case r.Kind == KindStop:
		return !w.stopIsVoid(r)
	}
	return instance.Down(f.state)
}

// stopIsVoid reports whether a reboot has ended the maintenance that a stop was about to begin.
func (w Watchdog) stopIsVoid(r Record) bool {
	return w.rebooted(r.BootID) && w.Store.stopMark(r, r.Updated, r.BootID).StartAfterReboot
}

// settle decides about an unfinished record. locked is the error of the unlock. The lock of the record is
// held, so it waits for nothing but short answers of systemd. what is the alert, "" for none. start means
// that the server now has a mark which maintenance starts it for: a job needs the lock itself.
func (w Watchdog) settle(ctx context.Context, j *job, f *found, locked error) (what string, start bool, err error) {
	r, down := f.rec, instance.Down(f.state)
	end := func(result Phase, why string, errs ...error) (string, bool, error) {
		for _, err := range append(errs, locked) {
			if err != nil {
				why = also(why, err.Error())
			}
		}
		// The history comes first, it takes an entry only once. The alert belongs to the saved record.
		closed := j.bury(r, result, why)
		if err := w.Store.Save(closed); err != nil {
			return "", false, err
		}
		return closed.Error, false, nil
	}
	server := "the server runs"
	if down {
		server = "the server is down"
	}
	switch {
	case r.CountingDown():
		return end(PhaseInterrupted, server)
	case w.goesOn(f):
		what, err = w.relaunch(ctx, j, r)
		return what, false, err
	case r.Kind == KindStop && w.stopIsVoid(r) && down:
		// The mark that the stop did not come to write. As long as it is there, every run tries the start.
		if err := w.Store.SetMark(j.name, w.Store.stopMark(r, j.now(), r.BootID)); err != nil {
			return "", false, err
		}
		what, _, err = end(PhaseInterrupted, "the host was restarted, the server is started")
		return what, err == nil, err
	case r.Kind == KindStop && w.stopIsVoid(r):
		return end(PhaseInterrupted, "the host was restarted, the server runs", j.clearMark())
	case r.Kind == KindStop && down:
		err := w.Store.SetMark(j.name, w.Store.stopMark(r, j.now(), w.BootID))
		if err != nil {
			j.log("%v", err)
			err = errors.New(safefs.HostText(err, err.Error()))
		}
		return end(PhaseFailed, "the server is down and in maintenance", err)
	case r.Kind == KindStop:
		return end(PhaseFailed, "the job was started again before, the server was not stopped")
	case !down:
		return end(PhaseInterrupted, server)
	}
	// Before the record: a run that is cut off in between must not leave the server down.
	why := "the job was started again before"
	err = w.start(ctx, j, r)
	if !errors.Is(err, instance.ErrKeepDown) {
		why += ", now the server is started without it"
	}
	return end(PhaseFailed, why, err)
}

// relaunch starts the job of a record again. The record says so first: a job that dies every time must not
// be started for ever.
func (w Watchdog) relaunch(ctx context.Context, j *job, r Record) (what string, err error) {
	died := fmt.Sprintf("the job died in the phase %s", r.Phase)
	r.Relaunched, r.Updated = true, j.now()
	if err := w.Store.Save(r); err != nil {
		return "", err
	}
	err = w.Launcher.Relaunch(ctx, r)
	var busy *BusyError
	switch {
	case errors.As(err, &busy):
		if busy.Record.ID != r.ID && (r.LaunchID == "" || busy.Record.LaunchID != r.LaunchID) {
			return "", nil // another job was launched, it ends this one
		}
		// It is this one: systemd-run failed after it had started the unit.
	case err != nil:
		return fmt.Sprintf("%s and could not be started again: %s", died, LaunchText(err)), err
	}
	j.log("%s, it was started again", died)
	return died + ", it was started again and goes on", nil
}

// start starts the server without its job, and does not wait until it answers. systemd skips a server with
// a mark. It goes on when the time for the server is up: the record is closed after it.
func (w Watchdog) start(ctx context.Context, j *job, r Record) error {
	ctx = context.WithoutCancel(ctx)
	if !slices.Contains(r.Points, PointUnits) {
		if err := w.PutBack(ctx, r); err != nil {
			return fmt.Errorf("%w, because its unit may bring an update and could not be put back: %w", instance.ErrKeepDown, err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	err := errors.Join(j.clearMark(), w.Server.StartNoBlock(ctx, j.name))
	if err != nil {
		return fmt.Errorf("the start failed: %w", err)
	}
	return nil
}

// launch starts the server after a reboot of the host, as a job. If one runs already, that is fine.
func (w Watchdog) launch(ctx context.Context, j *job) error {
	_, err := w.Launcher.Launch(ctx, Request{
		Instance: j.name, Kind: KindStart, Reason: ReasonReboot, Source: SourceWatchdog, Stagger: true,
	})
	var busy *BusyError
	if errors.As(err, &busy) {
		return nil
	}
	if err == nil {
		j.log("the host was restarted, the server is started")
	}
	return err
}

func (w Watchdog) unlock(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, unlockTimeout)
	defer cancel()
	if err := w.Unlock(ctx, name); err != nil {
		return fmt.Errorf("%w: %w", errStillLocked, err)
	}
	return nil
}

// alert goes out also when the time for the server is up: its record has changed, no other run sends it.
func (w Watchdog) alert(ctx context.Context, name string, kind Kind, what string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventTimeout)
	defer cancel()
	w.Alert(ctx, name, fmt.Sprintf("the %s: %s", kind, what))
}

// maintenance deals with the mark of a server whose last job, if any, has ended.
func (w Watchdog) maintenance(ctx context.Context, j *job) error {
	m, found, err := w.Store.Mark(j.name)
	if err != nil {
		j.log("the maintenance mark is not readable, nothing is done: %v", err)
		return nil
	}
	if !found {
		return nil
	}
	state, err := w.state(ctx, j.name)
	if err != nil || passing(state) || instance.Down(state) && !w.ends(m) {
		return err
	}
	f, err := w.look(ctx, j) // a stop writes its mark at its end
	if f == nil {
		return err
	}
	start, err := w.endMaintenance(j, f)
	f.unlock()
	if start {
		return w.launch(ctx, j)
	}
	return err
}

// ends reports whether a reboot of the host has ended the maintenance.
func (w Watchdog) ends(m Mark) bool { return m.StartAfterReboot && w.rebooted(m.BootID) }

// endMaintenance removes the mark of a server that runs, or asks for the start of one that is down. The lock
// of the record is held.
func (w Watchdog) endMaintenance(j *job, f *found) (start bool, err error) {
	m, found, err := w.Store.Mark(j.name)
	if err != nil || !found || f.rec.live() || passing(f.state) {
		return false, err
	}
	if instance.Down(f.state) {
		// A start that failed leaves the mark if it did not come to the server. One for each boot is enough.
		tried := f.rec.Reason == ReasonReboot && f.rec.BootID == w.BootID
		return w.ends(m) && !tried, nil
	}
	if err := w.Store.ClearMark(j.name); err != nil {
		return false, err
	}
	j.log("the server runs, so it is not in maintenance any more")
	return false, nil
}

// dropRequests removes the old requests of a server, and those that nobody can read. A job that could not
// save its record still needs its request.
func (w Watchdog) dropRequests(ctx context.Context, j *job) error {
	return w.Store.eachRequest(func(rel string, r Request, e fs.DirEntry) error {
		if r.Instance != j.name && r.Instance != "" {
			return nil
		}
		info, err := e.Info()
		if err != nil || j.now().Sub(info.ModTime()) < requestAge { // an error: it was just taken
			return nil
		}
		if up, _, err := w.Launcher.unit(ctx, j.name); err != nil || up {
			return err
		}
		return w.Store.remove(rel)
	})
}
