// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/notify"
)

const (
	noteRunning     = "was already running"
	noteUnreachable = "RCon was not reachable, no announcement"
)

var (
	errTakenOver   = errors.New("jobs: a stop takes over")
	errStillLocked = errors.New("the unlock failed, the server may still be locked")
)

// lead is the first phase that touches the server.
func (j *job) lead(ctx context.Context, kind Kind) Phase {
	switch {
	case kind == KindStart:
		return PhaseDeploying
	case j.down(ctx):
		return PhaseStopping // there is nobody to announce to
	}
	return PhaseAnnouncing
}

// down and running are both false while the state is not known.
func (j *job) down(ctx context.Context) bool {
	state, err := j.state(ctx)
	return err == nil && instance.Down(state)
}

func (j *job) running(ctx context.Context) bool {
	state, err := j.state(ctx)
	return err == nil && !instance.Down(state)
}

func (j *job) state(ctx context.Context) (string, error) {
	state, err := j.Server.State(ctx, j.name)
	if err != nil {
		j.log("the state of the server is unknown: %v", err)
	}
	return state, err
}

// check looks at the configuration before anybody is told.
func (j *job) check(ctx context.Context) Phase {
	c, err := j.beside(ctx, true, j.Steps.Check)
	switch {
	case c != nil && c.Stop != nil:
		return j.replace(ctx, c)
	case c != nil:
		return j.cancelled(c.By)
	case ctx.Err() != nil:
		return j.cancelled(EndedByShutdown)
	case err != nil:
		j.fail(fmt.Errorf("the check failed, nothing was changed: %w", err))
		return PhaseFailed
	}
	return j.lead(ctx, j.record().Kind)
}

// countdown counts down to DownAt, from wherever the record is.
func (j *job) countdown(ctx context.Context) Phase {
	r := j.record()
	p := instance.Progress{Begun: j.told, Locked: r.Phase != PhaseAnnouncing, Kicked: r.Phase == PhaseKicked}
	a := instance.Announcement{Minutes: r.Minutes, Lock: r.Lock, Kick: r.Kick, Text: r.Text}
	if r.Kind == KindStop {
		a.Event = "shutdown"
	}
	if j.Steps.Rules != nil {
		a.Rules = j.Steps.Rules(r)
	}
	var c *Control
	cd := instance.Countdown{
		Dial: j.Steps.Dial, Notify: j.Steps.Notify, Now: j.now, Sleep: j.sleep, Log: j.log,
		Reached: func(phase string) {
			j.update(func(r *Record) { r.Phase = Phase(phase) })
		},
		Poll: func() error {
			switch c = j.poll(); {
			case c == nil:
				return nil
			case c.Stop != nil:
				return errTakenOver
			}
			return instance.ErrCancelled
		},
	}
	// Beside the countdown: a slow notification must not eat its first message.
	var started sync.WaitGroup
	if !j.told && r.Kind == KindRestart {
		started.Go(func() {
			j.event(ctx, notify.KindRestartStarted, map[string]any{"Reason": reasonText(r.Reason)})
		})
	}
	j.told = true
	err := cd.Run(ctx, a, r.DownAt, p)
	started.Wait()

	if errors.Is(err, instance.ErrStillLocked) {
		j.fail(errStillLocked)
	}
	unreachable := errors.Is(err, instance.ErrUnreachable)
	switch {
	case errors.Is(err, errTakenOver):
		return j.replace(ctx, c)
	case errors.Is(err, instance.ErrCancelled):
		return j.cancelled(c.By)
	case ctx.Err() != nil:
		if err == nil || unreachable { // it ended after the countdown did
			j.unlock(ctx)
		}
		return j.cancelled(EndedByShutdown)
	case unreachable:
		j.log("%v", err)
		j.update(func(r *Record) { r.Note = noteUnreachable })
	}
	return PhaseStopping
}

// reasonText is the reason in a notification.
func reasonText(r Reason) string {
	if r == ReasonUpdate {
		return "mod update"
	}
	return string(r)
}

func (j *job) cancelled(by string) Phase {
	j.update(func(r *Record) {
		r.EndedBy = by
		r.enter(PhaseCancelled, j.now())
	})
	return PhaseCancelled
}

// stop stops the server, whatever its state looks like.
func (j *job) stop(ctx context.Context) (Phase, error) {
	_, err := j.beside(ctx, false, func(ctx context.Context) error { return j.Server.Stop(ctx, j.name) })
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	state, serr := j.state(ctx)
	switch {
	case serr == nil && instance.Down(state):
		if err != nil {
			j.log("the server is down, although the stop failed: %v", err)
		}
		err = nil
	case err != nil:
		err = fmt.Errorf("the stop failed: %w", err)
	case serr == nil:
		err = fmt.Errorf("the server is %s after the stop", state)
	}
	stop := j.record().Kind == KindStop // also when it took over meanwhile
	switch {
	case err == nil && stop:
		j.setMark()
		return PhaseDone, nil
	case err == nil:
		return PhaseDeploying, nil
	}
	j.fail(err)
	if stop {
		j.unlock(ctx)
		return PhaseFailed, nil
	}
	j.stopFailed = true
	return PhaseStarting, nil
}

// deploy installs what waits, while the server is down for sure.
func (j *job) deploy(ctx context.Context) (Phase, error) {
	if stopped, err := j.awaitTurn(ctx); stopped || err != nil {
		return PhaseStopping, err
	}
	state, err := j.state(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	r := j.record()
	switch {
	case err != nil:
		j.fail(fmt.Errorf("nothing was installed, the state of the server is unknown: %w", err))
		return PhaseStarting, nil
	case !instance.Down(state) && r.Kind == KindStart:
		_ = j.clearMark() // logged, and void while the server runs
		j.update(func(r *Record) { r.Note = noteRunning })
		return PhaseDone, nil
	case !instance.Down(state):
		j.fail(fmt.Errorf("nothing was installed, the server is %s again", state))
		return PhaseStarting, nil
	}

	var installed []string
	_, err = j.beside(ctx, false, func(ctx context.Context) (err error) {
		installed, err = j.Steps.Down(ctx, r, j.done, j.finish)
		return err
	})
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if len(installed) > 0 {
		j.update(func(r *Record) { r.Installed = installed })
	}
	if j.record().Kind == KindStop { // it took over meanwhile
		if err != nil {
			j.log("%v", err)
			j.update(func(r *Record) { r.Note = "the installation before the stop failed: " + err.Error() })
		}
		return PhaseStopping, nil
	}
	if err != nil {
		j.fail(err)
	}
	return PhaseStarting, nil
}

func (j *job) done(point string) bool { return slices.Contains(j.record().Points, point) }

// finish never fails: a point that is not saved is at worst done again after a crash, but an error
// would end the installation.
func (j *job) finish(point string) error {
	j.update(func(r *Record) {
		if !slices.Contains(r.Points, point) {
			r.Points = append(r.Points, point)
		}
	})
	return nil
}

// start starts the server and waits until it is healthy.
func (j *job) start(ctx context.Context) (Phase, error) {
	if stopped, err := j.awaitTurn(ctx); stopped || err != nil {
		return PhaseStopping, err
	}
	merr := j.clearMark()
	c, err := j.beside(ctx, true, func(ctx context.Context) error { return j.Server.Start(ctx, j.name) })
	j.endTurn()
	if c != nil { // a boot that hangs must not hold up a stop
		j.takeOver(c, PhaseStopping)
		return PhaseStopping, nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		err = fmt.Errorf("the start failed: %w", err)
	} else if state, serr := j.state(ctx); serr == nil && instance.Down(state) {
		// systemd skips the start of a server that has a mark, and reports success.
		err = fmt.Errorf("the server is %s after the start", state)
		if merr != nil {
			err = fmt.Errorf("%w: %w", err, merr)
		}
	}
	if err != nil {
		j.fail(err)
	} else if j.stopFailed { // it is still the old process, locked by the countdown
		j.unlock(ctx)
	}
	if j.record().Error != "" {
		return PhaseFailed, nil
	}
	return PhaseDone, nil
}

// awaitTurn waits until no other staggered job starts its server. stopped means that a stop took the
// job over, now or before a crash.
func (j *job) awaitTurn(ctx context.Context) (stopped bool, err error) {
	for {
		r := j.record()
		if r.Kind == KindStop {
			return true, nil
		}
		if !r.Stagger || j.turn != nil {
			return false, nil
		}
		unlock, ok, err := j.Store.tryStart()
		if err != nil {
			j.log("the starts are not staggered: %v", err)
			return false, nil
		}
		if ok {
			j.turn = unlock
			if r.Queued {
				j.update(func(r *Record) { r.Queued = false })
			}
			return false, nil
		}
		if !r.Queued {
			j.update(func(r *Record) { r.Queued = true })
		}
		if c := j.poll(); c != nil {
			j.takeOver(c, PhaseStopping)
			return true, nil
		}
		j.sleep(ctx, pollInterval)
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
	}
}

func (j *job) endTurn() {
	if j.turn != nil {
		j.turn()
		j.turn = nil
	}
}

// setMark puts the stopped server into maintenance.
func (j *job) setMark() {
	r := j.record()
	err := j.Store.SetMark(j.name, Mark{
		Since: j.now(), By: r.Actor, Message: r.Text, BootID: j.BootID, StartAfterReboot: r.StartAfterReboot,
	})
	if err != nil {
		j.log("%v", err)
		j.update(func(r *Record) { r.Note = "the server is not marked as in maintenance: " + err.Error() })
	}
}

func (j *job) clearMark() error {
	err := j.Store.ClearMark(j.name)
	if err != nil {
		j.log("%v", err)
	}
	return err
}

// unlock lets the players in again on a server that keeps running.
func (j *job) unlock(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unlockTimeout)
	defer cancel()
	c, err := j.Steps.Dial(ctx)
	if err == nil {
		err = instance.Unlock(ctx, c)
		if cl, ok := c.(io.Closer); ok {
			_ = cl.Close() // the unlock was answered, or failed
		}
	}
	if err != nil {
		j.log("%v", err)
		j.fail(errStillLocked)
	}
}

// beside runs a step and looks for a control once a second. With abort, a control ends the step and is
// returned. Without it a stop takes the job over and the step goes on to its end.
func (j *job) beside(ctx context.Context, abort bool, step func(context.Context) error) (*Control, error) {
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
			if abort {
				// Its end comes first: a start that overtakes the stop would leave the server running.
				// One that hangs is left behind.
				cancel()
				j.sleep(ended, abortGrace)
				return c, nil
			}
			j.takeOver(c, j.record().Phase)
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

// replace lets a stop take over before the server went down, with its own countdown.
func (j *job) replace(ctx context.Context, c *Control) Phase {
	next := j.lead(ctx, KindStop)
	j.takeOver(c, next)
	return next
}

// takeOver makes this the job of a stop and ends the old one. What was finished while the server was
// down stays in the record, so that Down can go on.
func (j *job) takeOver(c *Control, next Phase) {
	by := c.By
	if by == "" {
		by = c.Stop.Actor
	}
	old := j.record()
	old.Phase, old.EndedBy = PhaseCancelled, by
	j.log("a stop by %q takes over", by)
	// Before the record: after a crash in between the control is still there, and this runs again.
	j.addHistory(old)
	j.update(func(r *Record) {
		*r = Record{
			Request: *c.Stop, LaunchID: r.LaunchID, PrevBuild: r.PrevBuild, Began: j.now(), BootID: j.BootID,
			Points: r.Points, Installed: r.Installed,
		}
		r.enter(next, j.now())
	})
	j.Store.PeekControl(j.name, c.Stop.ID) // drops the control, which is for the old job
}
