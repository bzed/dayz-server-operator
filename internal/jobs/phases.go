// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/safefs"
)

const (
	noteRunning     = "was already running"
	noteStarting    = "was already starting"
	noteMaintenance = "the server is in maintenance, skipped"
	noteUnreachable = "RCon was not reachable, no announcement"
	noteUnfinished  = "the installation before the stop was interrupted, it may be unfinished"
)

var errStillLocked = errors.New("the unlock failed, the server may still be locked")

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

// down and up are both false while the state is not known, and in between.
func (j *job) down(ctx context.Context) bool {
	state, err := j.state(ctx)
	return err == nil && instance.Down(state)
}

func (j *job) up(ctx context.Context) bool {
	state, err := j.state(ctx)
	return err == nil && isUp(state)
}

// isUp reports whether a server in this state has started. One that is activating does not answer yet.
func isUp(state string) bool { return state == "active" || state == "reloading" }

func (j *job) stateTimeout() time.Duration {
	if j.StateTimeout > 0 {
		return j.StateTimeout
	}
	return defaultStateTimeout
}

func (j *job) state(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, j.stateTimeout())
	defer cancel()
	state, err := j.Server.State(ctx, j.name)
	if err != nil {
		j.log("the state of the server is unknown: %v", err)
	}
	return state, err
}

// check looks at the configuration before anybody is told.
func (j *job) check(ctx context.Context) Phase {
	c, err := j.beside(ctx, j.leadStop, j.Steps.Check)
	switch {
	case c != nil && c.Stop != nil:
		return j.record().Phase
	case c != nil:
		return j.cancelled(c.By, nil)
	case ctx.Err() != nil:
		return j.cancelled(EndedByShutdown, nil)
	case err != nil:
		return j.move(PhaseFailed, nil, fmt.Errorf("the check failed, nothing was changed: %w", err))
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
	taken := false // the record is that of a stop, which has a countdown of its own
	cd := instance.Countdown{
		Dial: j.Steps.Dial, Notify: j.Steps.Notify, Now: j.now, Sleep: j.sleep, Log: j.log,
		Reached: func(phase string) {
			if !taken {
				j.update(func(r *Record) { r.Phase = Phase(phase) })
			}
		},
		Poll: func() error {
			if taken {
				return errTakenOver
			}
			switch c = j.poll(); {
			case c == nil:
				return nil
			case c.Stop == nil:
				return instance.ErrCancelled
			}
			if taken = j.takeOver(j.leadStop(ctx)); taken {
				return errTakenOver
			}
			return nil
		},
	}
	var notReady error
	if r.Kind == KindRestart && j.Steps.Ready != nil {
		cd.Ready = func(ctx context.Context) error {
			if j.down(ctx) {
				return nil // there is no server to keep
			}
			ctl, err := j.beside(ctx, j.leadStop, j.Steps.Ready)
			switch {
			case ctl != nil && ctl.Stop != nil:
				taken = true
				return errTakenOver
			case ctl != nil:
				c = ctl
				return instance.ErrCancelled
			case ctx.Err() != nil:
				return ctx.Err()
			case err != nil:
				notReady = err
				return instance.ErrCancelled // which tells the players and unlocks the server
			}
			return nil
		}
	}
	// Beside the job: a slow notification must neither eat the first message nor hold up the stop.
	if !j.told && r.Kind == KindRestart {
		j.sending.Go(func() {
			j.event(ctx, notify.KindRestartStarted, map[string]any{"Reason": reasonText(r.Reason)})
		})
	}
	j.told = true
	err := cd.Run(ctx, a, r.DownAt, p)
	unreachable := errors.Is(err, instance.ErrUnreachable)
	if unreachable && ctx.Err() == nil && cd.Ready != nil { // then there was no countdown to ask it
		if rerr := cd.Ready(ctx); rerr != nil {
			err = rerr
		}
	}
	var locked error
	if errors.Is(err, instance.ErrStillLocked) {
		locked = errStillLocked
	}
	switch {
	case taken:
		return j.record().Phase
	case notReady != nil:
		return j.move(PhaseFailed, nil, fmt.Errorf("the server was not stopped, it could not be started again: %w", notReady), locked)
	case errors.Is(err, instance.ErrCancelled):
		return j.cancelled(c.By, locked)
	case ctx.Err() != nil:
		if err == nil || unreachable { // it ended after the countdown did
			locked = j.unlock(ctx)
		}
		return j.cancelled(EndedByShutdown, locked)
	case unreachable:
		j.log("%v", err)
		return j.move(PhaseStopping, func(r *Record) { r.Note = noteUnreachable })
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

func (j *job) cancelled(by string, err error) Phase {
	return j.move(PhaseCancelled, func(r *Record) { r.EndedBy = by }, err)
}

// stop stops the server, whatever its state looks like.
func (j *job) stop(ctx context.Context) (Phase, error) {
	if j.record().KeepMark && j.markIsVoid(ctx) {
		_ = j.clearMark() // logged; else the stop would keep what is in it
	}
	_, err := j.beside(ctx, nil, func(ctx context.Context) error { return j.Server.Stop(ctx, j.name) })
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
		merr := j.setMark()
		what := "the server is not marked as in maintenance"
		if _, found, _ := j.Store.Mark(j.name); found {
			what = "the server is in maintenance, but its mark was not changed"
		}
		return j.move(PhaseDone, func(r *Record) {
			if merr != nil {
				r.Unmarked = true
				r.Note = also(r.Note, what+": "+safefs.HostText(merr, merr.Error()))
			}
		}), nil
	case err == nil:
		return PhaseDeploying, nil
	case stop:
		return j.move(PhaseFailed, nil, err, j.unlock(ctx)), nil
	}
	return j.move(PhaseStarting, func(r *Record) { r.StopFailed = true }, err), nil
}

// deploy installs what waits, while the server is down for sure.
func (j *job) deploy(ctx context.Context) (Phase, error) {
	if j.record().Kind == KindStop { // it took over beside a Down that died with its process
		return j.move(PhaseStopping, func(r *Record) { r.Note = also(r.Note, noteUnfinished) }), nil
	}
	state, stopped, err := j.awaitDown(ctx)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if stopped {
		return PhaseStopping, nil
	}
	r := j.record()
	start := r.Kind == KindStart
	refused := "nothing was installed"
	if len(r.Points) > 0 { // by the process before this one
		refused = "the installation is not finished"
	}
	switch {
	case err != nil:
		return j.move(PhaseStarting, nil, fmt.Errorf("%s, the state of the server is unknown: %w", refused, err)), nil
	case instance.Down(state):
	case start && isUp(state):
		_ = j.clearMark() // logged, and void while the server runs
		return j.move(PhaseDone, func(r *Record) { r.Note = noteRunning }), nil
	case start && state == "activating":
		// Which waits until it answers.
		return j.move(PhaseStarting, func(r *Record) { r.Note = noteStarting }), nil
	case start && passing(state):
		return j.move(PhaseFailed, nil, fmt.Errorf("the server is still %s after %s, it was not started", state, j.stopWait())), nil
	default:
		return j.move(PhaseStarting, nil, fmt.Errorf("%s, the server is %s", refused, state)), nil
	}

	var installed []string
	_, err = j.beside(ctx, nil, func(ctx context.Context) (err error) {
		installed, err = j.Steps.Down(ctx, r, j.done, j.finish)
		return err
	})
	j.takeNote()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	keep := func(r *Record) {
		if len(installed) > 0 {
			r.Installed = installed
		}
	}
	if j.record().Kind == KindStop { // it took over meanwhile
		return j.move(PhaseStopping, func(r *Record) {
			keep(r)
			if err != nil {
				j.log("%v", err)
				r.Note = also(r.Note, "the installation before the stop failed: "+err.Error())
			}
		}), nil
	}
	if errors.Is(err, instance.ErrKeepDown) {
		return j.move(PhaseFailed, keep, err), nil
	}
	return j.move(PhaseStarting, keep, err), nil
}

// stateStopping is the state of a unit whose server is going down, but still there.
const stateStopping = "deactivating"

// passing reports whether to wait for the next state: the server is going down, or systemd is about to start
// it and nothing may be installed below that start.
func passing(state string) bool { return state == stateStopping || state == instance.StateQueued }

func (j *job) stopWait() time.Duration {
	if j.StopWait > 0 {
		return j.StopWait
	}
	return defaultStopWait
}

// awaitDown waits until the server is down and it is the turn of this job, in this order: a server that
// takes its time to stop must not hold up the starts of the others. It returns the state of the server;
// if that is not down, the job may not have its turn yet.
func (j *job) awaitDown(ctx context.Context) (state string, taken bool, err error) {
	for {
		state, taken, err = j.awaitStopped(ctx)
		if taken || err != nil || !instance.Down(state) {
			return state, taken, err
		}
		if taken, err = j.awaitTurn(ctx); taken || err != nil {
			return "", taken, err
		}
		// That may have taken long.
		if state, err = j.state(ctx); err != nil || !passing(state) {
			return state, false, err
		}
		j.endTurn()
	}
}

// awaitStopped returns the state of the server, after a stop or a queued start of systemd is over. taken means
// that a stop took the job over meanwhile.
func (j *job) awaitStopped(ctx context.Context) (state string, taken bool, err error) {
	for end := j.now().Add(j.stopWait()); ; {
		state, err = j.state(ctx)
		if err != nil || !passing(state) || !j.now().Before(end) {
			return state, false, err
		}
		if j.poll() != nil && j.takeOver(PhaseStopping) {
			return state, true, nil
		}
		j.sleep(ctx, pollInterval)
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
	}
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
	stopping := func(context.Context) Phase { return PhaseStopping }
	c, err := j.beside(ctx, stopping, func(ctx context.Context) error {
		j.resetStarts(ctx)
		return j.Server.Start(ctx, j.name)
	})
	j.endTurn()
	if c != nil { // a boot that hangs must not hold up a stop
		return PhaseStopping, nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	state, serr := j.state(ctx)
	down := serr == nil && instance.Down(state)
	if err != nil {
		err = fmt.Errorf("the start failed: %w", err)
	} else if down {
		// systemd skips the start of a server that has a mark, and reports success.
		err = fmt.Errorf("the server is %s after the start", state)
		if merr != nil {
			err = fmt.Errorf("%w: %s", err, safefs.HostText(merr, merr.Error()))
		}
	}
	if err != nil {
		// A shutdown of the host ends the start of the server and this job, in any order. Then the start did not
		// fail, and the watchdog deals with the record after the boot.
		if j.sleep(ctx, shutdownGrace); ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	r := j.record()
	if j.Steps.Got != nil && !down {
		if got := j.Steps.Got(r); !slices.Equal(got, r.Installed) {
			j.update(func(r *Record) { r.Installed = got })
		}
	}
	var locked error
	if r.StopFailed && !down { // it may still be the old process, locked by the countdown
		locked = j.unlock(ctx)
	}
	if err == nil && locked == nil && r.Error == "" {
		return PhaseDone, nil
	}
	return j.move(PhaseFailed, nil, err, locked), nil
}

// resetStarts makes systemd forget the starts before this one. It counts those that somebody asked for like those
// after a crash, and refuses one above restart_limit. Without the reset the start may still work.
func (j *job) resetStarts(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, j.stateTimeout())
	defer cancel()
	if err := j.Server.AckFailure(ctx, j.name); err != nil {
		j.log("the start counter was not reset: %v", err)
	}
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
		if j.poll() != nil && j.takeOver(PhaseStopping) {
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
func (j *job) setMark() error {
	err := j.Store.SetMark(j.name, j.Store.stopMark(j.record(), j.now(), j.BootID))
	if err != nil {
		j.log("%v", err)
	}
	return err
}

// markIsVoid reports whether a mark of the server says nothing, because the server came up after it.
func (j *job) markIsVoid(ctx context.Context) bool {
	state, err := j.state(ctx)
	return err == nil && !instance.Down(state) && state != instance.StateQueued
}

// stopMark is the maintenance mark that the stop of a record leaves. With KeepMark, a server that has one keeps
// it: somebody stopped it for a reason. It then starts after a reboot only if both say so.
func (s Store) stopMark(r Record, since time.Time, bootID string) Mark {
	m := Mark{Since: since, By: r.Actor, Message: r.Text, BootID: bootID, StartAfterReboot: r.StartAfterReboot}
	if !r.KeepMark {
		return m
	}
	old, found, err := s.Mark(r.Instance)
	switch {
	case err != nil:
		m.StartAfterReboot = false // the unreadable one may say so
	case found:
		m.Since, m.By, m.Message = old.Since, old.By, old.Message
		m.StartAfterReboot = m.StartAfterReboot && old.StartAfterReboot
	}
	return m
}

func (j *job) clearMark() error {
	err := j.Store.ClearMark(j.name)
	if err != nil {
		j.log("%v", err)
	}
	return err
}

// unlock lets the players in again on a server that keeps running. Its error is errStillLocked.
func (j *job) unlock(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unlockTimeout)
	defer cancel()
	if err := Unlock(ctx, j.Steps.Dial); err != nil {
		j.log("%v", err)
		return errStillLocked
	}
	return nil
}

// Unlock lets the players in again on a server. dial connects to its RCon.
func Unlock(ctx context.Context, dial func(context.Context) (instance.Commander, error)) error {
	c, err := dial(ctx)
	if err != nil {
		return err
	}
	err = instance.Unlock(ctx, c)
	if cl, ok := c.(io.Closer); ok {
		_ = cl.Close() // the unlock was answered, or failed
	}
	return err
}
