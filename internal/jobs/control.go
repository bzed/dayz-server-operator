// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"errors"
	"fmt"
)

// errTakenOver ends a countdown whose job a stop takes over.
var errTakenOver = errors.New("jobs: a stop takes over")

// beside runs a step and looks for a control once a second. A stop takes the job over. With abort, a
// control also ends the step and is returned, and a stop goes on in the phase that abort gives. Without
// it the step goes on to its end.
func (j *job) beside(ctx context.Context, abort func(context.Context) Phase, step func(context.Context) error) (*Control, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stepCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	ended, end := context.WithCancel(ctx)
	defer end()
	done := make(chan error, 1)
	go func() {
		defer end()
		done <- step(stepCtx)
	}()
	for ended.Err() == nil {
		if c := j.poll(); c != nil {
			next := j.record().Phase
			if c.Stop != nil && abort != nil {
				next = abort(ctx)
			}
			followed := c.Stop == nil || j.takeOver(next)
			if followed && abort != nil {
				// Its end comes before the stop: a start that overtakes it would leave the server running.
				// One that hangs is left behind.
				cancel()
				j.sleep(ended, abortGrace)
				return c, nil
			}
		}
		j.sleep(ended, pollInterval)
	}
	return nil, <-done
}

// poll returns a control that this job can follow now. It stays on disk until the record says what
// came of it. Any other is dropped.
func (j *job) poll() *Control {
	r := j.record()
	c, ok := j.Store.PeekControl(j.name, r.ID)
	if !ok {
		return nil
	}
	if c.Stop != nil && c.Stop.ID == r.ID {
		// This job is that stop already. The control stays until the job ends: if the takeover could
		// not be saved, a new process finds the old record and needs it.
		return nil
	}
	err := r.follows(c)
	if err == nil {
		return &c
	}
	// Judged again: another control may have replaced it since.
	if c, ok = j.Store.TakeControl(j.name, r.ID); !ok {
		return nil
	}
	if err = r.follows(c); err == nil {
		return &c
	}
	j.log("ignored: %v", err)
	return nil
}

// follows reports why a job in this state does not follow a control.
func (r Record) follows(c Control) error {
	switch {
	case c.Stop != nil && c.Stop.Kind != KindStop:
		return fmt.Errorf("a %s cannot take over", c.Stop.Kind)
	case c.Stop != nil && !validID(c.Stop.ID):
		return fmt.Errorf("a stop with the invalid id %q", c.Stop.ID)
	case c.Stop != nil && r.Kind == KindStop && !r.CountingDown():
		return errors.New("a stop, the server is stopping already")
	case c.Stop != nil:
		return c.Stop.validate(r.Instance)
	case !c.Cancel:
		return errors.New("an empty control")
	case !r.CountingDown():
		return errors.New("a cancel, it is too late to cancel")
	}
	return nil
}

// leadStop is the first phase of a stop that takes over before the server went down: it has its own
// countdown.
func (j *job) leadStop(ctx context.Context) Phase { return j.lead(ctx, KindStop) }

// takeOver makes this the job of the stop that poll has seen, and ends the old one. The points and mods of
// the old one stay: a Down that still runs beside the loop asks for its points. After a crash nothing goes
// on with it.
//
// It reads the control again under the lock of the record. A launcher that gives up takes its stop back
// under this lock, and tells its caller that the server was not stopped; false means that it did.
func (j *job) takeOver(next Phase) bool {
	if unlock, err := j.Store.Lock(j.name); err != nil {
		j.log("%v", err)
	} else {
		defer unlock()
	}
	old := j.record()
	c, ok := j.Store.PeekControl(j.name, old.ID)
	if !ok || c.Stop == nil || c.Stop.ID == old.ID || old.follows(c) != nil {
		return false
	}
	by := c.By
	if by == "" {
		by = c.Stop.Actor
	}
	old.Phase, old.EndedBy = PhaseCancelled, by
	j.log("a stop by %q takes over", by)
	j.endTurn() // this job starts nothing any more
	// Before the record: after a crash in between the control is still there, and this runs again.
	j.addHistory(old)
	stop := *c.Stop
	if stop.KeepMark && old.Kind == KindStop { // the mark that this one would have left, see stopMark
		stop.StartAfterReboot = stop.StartAfterReboot && old.StartAfterReboot
	}
	j.update(func(r *Record) {
		*r = Record{
			Request: stop, LaunchID: r.LaunchID, Began: j.now(), BootID: j.BootID,
			Points: r.Points, Installed: r.Installed,
		}
		r.enter(next, j.now())
	})
	return true
}
