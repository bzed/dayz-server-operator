// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
)

const (
	// requestAge is how old a request gets that nobody took. A launcher that lives takes its own back.
	requestAge = time.Hour
	// SourceWatchdog is the Source of the jobs that the watchdog launches.
	SourceWatchdog = "watchdog"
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
	Now   func() time.Time
	Log   func(string, ...any)
}

// Check looks after one server. Without an unfinished record and without a maintenance mark it only reads
// these two files. An error means that something is not known or did not work; the next run tries again.
func (w Watchdog) Check(ctx context.Context, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	j := &job{Runner: Runner{Store: w.Store, Server: w.Server, BootID: w.BootID, Now: w.Now, Log: w.Log}, name: name}
	rec, ok := w.load(j)
	if !ok {
		return nil
	}
	var err error
	if rec.live() {
		err = w.finish(ctx, j)
	} else {
		err = w.maintenance(ctx, j, rec)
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
	unlock, err := w.Store.Lock(j.name)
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
	var locked error
	if f.rec.live() && w.mayBeLocked(f) {
		// Not below the lock: RCon may take its time, and a new job needs it. If one begins meanwhile, it
		// closes the record itself.
		f.unlock()
		id := f.rec.ID
		if err := w.unlock(ctx, j.name); err != nil {
			locked = fmt.Errorf("%w: %w", errStillLocked, err)
		}
		if f, err = w.look(ctx, j); f == nil {
			return err
		}
		if f.rec.ID != id {
			f.unlock()
			return nil // the next run looks at that one
		}
	}
	if !f.rec.live() {
		f.unlock()
		return nil
	}
	what, start, err := w.settle(ctx, j, f, locked)
	kind := f.rec.Kind
	f.unlock()
	if what != "" {
		w.alert(ctx, j.name, fmt.Sprintf("the %s: %s", kind, what))
	}
	if !start {
		return err
	}
	if err := w.launch(ctx, j); err != nil {
		// The mark that the stop did not come to write lets the next run try again.
		return errors.Join(err, w.Store.SetMark(j.name, f.rec.mark(j.now(), f.rec.BootID)))
	}
	return nil
}

// mayBeLocked reports whether the dead job may have locked the server that runs now, and does not go on
// with it. After a reboot it is another process. One that is still starting does not answer, and is
// another one too.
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
func (w Watchdog) stopIsVoid(r Record) bool { return w.rebooted(r.BootID) && r.StartAfterReboot }

// settle decides about an unfinished record. locked is the error of the unlock. The lock of the record is
// held, so it waits for nothing but systemd's answers. what is the alert, "" for none; start asks for a
// start job, which needs the lock itself.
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
	case f.state == stateStopping:
		j.log("the last job is dead, and the server is still stopping: the next run looks again")
		return "", false, nil
	case r.Kind == KindStop && w.stopIsVoid(r) && down:
		what, _, err = end(PhaseInterrupted, "the host was restarted, the server is started")
		return what, err == nil, err
	case r.Kind == KindStop && w.stopIsVoid(r):
		return end(PhaseInterrupted, "the host was restarted, the server runs", j.clearMark())
	case r.Kind == KindStop && down:
		return end(PhaseFailed, "the server is down and in maintenance", w.Store.SetMark(j.name, r.mark(j.now(), w.BootID)))
	case r.Kind == KindStop:
		return end(PhaseFailed, "the job was started again before, the server was not stopped")
	case !down:
		return end(PhaseInterrupted, server)
	}
	// Before the record: a run that is cut off in between must not leave the server down.
	return end(PhaseFailed, "the job was started again before, now the server is started without it", w.start(ctx, j))
}

// relaunch starts the job of a record again. The record says so first: a job that dies every time must not
// be started for ever.
func (w Watchdog) relaunch(ctx context.Context, j *job, r Record) (what string, err error) {
	died := fmt.Sprintf("the job died in the phase %s", r.Phase)
	r.Relaunched, r.Updated = true, j.now()
	if err := w.Store.Save(r); err != nil {
		if r.Kind != KindStop { // a full disk must not keep a server down
			err = errors.Join(err, w.start(ctx, j))
		}
		return "", err
	}
	err = w.Launcher.Relaunch(ctx, r)
	var busy *BusyError
	switch {
	case errors.As(err, &busy):
		return "", nil // another job was launched, it ends this one
	case err != nil:
		return fmt.Sprintf("%s and could not be started again: %v", died, err), err
	}
	j.log("%s, it was started again", died)
	return died + ", it was started again and goes on", nil
}

// start starts the server without its job, and waits for nothing. systemd skips a server with a mark.
func (w Watchdog) start(ctx context.Context, j *job) error {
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
	return w.Unlock(ctx, name)
}

// alert goes out also when the time for the server is up: its record has changed, no other run sends it.
func (w Watchdog) alert(ctx context.Context, name, what string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), eventTimeout)
	defer cancel()
	w.Alert(ctx, name, what)
}

// maintenance deals with the mark of a server whose last job, if any, has ended.
func (w Watchdog) maintenance(ctx context.Context, j *job, last Record) error {
	m, found, err := w.Store.Mark(j.name)
	if err != nil {
		j.log("the maintenance mark is not readable, nothing is done: %v", err)
		return nil
	}
	if !found {
		return nil
	}
	state, err := w.state(ctx, j.name)
	if err != nil {
		return err
	}
	if instance.Down(state) {
		// A start that failed leaves the mark if it did not come to the server. One for each boot is enough.
		tried := last.Reason == ReasonReboot && last.BootID == w.BootID
		if !m.StartAfterReboot || !w.rebooted(m.BootID) || tried {
			return nil
		}
		if up, _, err := w.Launcher.unit(ctx, j.name); err != nil || up {
			return err
		}
		return w.launch(ctx, j)
	}
	if state == stateStopping {
		return nil
	}
	f, err := w.look(ctx, j) // a stop writes its mark at its end
	if f == nil {
		return err
	}
	defer f.unlock()
	if f.rec.live() || instance.Down(f.state) || f.state == stateStopping {
		return nil
	}
	if err := w.Store.ClearMark(j.name); err != nil {
		return err
	}
	j.log("the server runs, so it is not in maintenance any more")
	return nil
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
