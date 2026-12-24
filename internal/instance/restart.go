// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Announcement is the timeline of a restart. Every number is minutes before the
// restart itself: the countdown starts Minutes before it, the server is locked
// against new logins Lock minutes before it, and the players are kicked Kick
// minutes before it. The countdown ends at the kick, the server is stopped when
// the restart time is reached.
type Announcement struct {
	Minutes int
	Lock    int
	Kick    int
	Text    string
	// Event names what is coming in the messages to the players: "restart" (the default) or
	// "shutdown".
	Event string
	// Rules say how the announcements reach the players and when; empty means the default of
	// announce.ways (the last ten minutes on screen, once a minute).
	Rules []AnnounceRule
}

func (a Announcement) event() string {
	if a.Event == "" {
		return "restart"
	}
	return a.Event
}

type step struct {
	left time.Duration // time left until the restart
	lock bool
	kick bool
	say  string // announcement text, empty for none
	// How the announcement reaches the players: way (rcon, chat, notification, expansion), typ (the
	// Expansion type), seconds on screen. now marks the NOW notice.
	way, typ string
	seconds  int
	now      bool
}

func durationText(d time.Duration) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	if d >= time.Minute {
		text := plural(int(d/time.Minute), "minute")
		if secs := int(d % time.Minute / time.Second); secs > 0 {
			text += " " + plural(secs, "second")
		}
		return text
	}
	return plural(int(d/time.Second), "second")
}

// Restarter restarts an instance gracefully: announce, lock, kick, stop, do
// something while it is down (an update's snapshot and unit switch), start.
type Restarter struct {
	Lifecycle Lifecycle
	// Dial connects to the instance's RCon; an error means it is unreachable
	// and the restart goes ahead at once, without announcing (§C8).
	Dial func(ctx context.Context) (Commander, error)
	// Notify sends an announcement through the notification system of the game server (way chat,
	// notification or expansion, through dzo-admin). nil, or an error, makes the announcement go
	// out over RCon "say" instead.
	Notify func(ctx context.Context, way, typ, text string, seconds int) error
	// Now is the clock of the countdown; time.Now when nil.
	Now func() time.Time
	// Sleep waits; tests replace it.
	Sleep func(time.Duration)
	// Log reports what happens, for the journal.
	Log func(format string, a ...any)
	// Cancelled, if set, is asked every second of the countdown; true unlocks
	// the server and ends the restart (dzo restart --cancel).
	Cancelled func() bool
}

func (r Restarter) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r Restarter) log(format string, a ...any) {
	if r.Log != nil {
		r.Log(format, a...)
	}
}

// Restart runs the sequence. While the instance is down, between runs; if it
// fails the instance is started again unchanged and the error is returned, so a
// failed snapshot never leaves the server down; only ErrKeepDown does. An
// instance that is not running is not announced to: it is only started (after
// between).
func (r Restarter) Restart(ctx context.Context, name string, a Announcement, between func(ctx context.Context) error) error {
	// An unknown state is not "down": between may only run on a stopped server.
	active, err := r.Lifecycle.IsRunning(ctx, name)
	if err != nil {
		return err
	}
	if active {
		if err := r.announceAndStop(ctx, name, a); err != nil {
			return err
		}
	}
	if between != nil {
		if err := between(ctx); err != nil {
			if active && !errors.Is(err, ErrKeepDown) {
				if serr := r.Lifecycle.Start(ctx, name); serr != nil {
					return fmt.Errorf("%w (and starting %s again failed: %v)", err, name, serr)
				}
			}
			return err
		}
	}
	return r.Lifecycle.Start(ctx, name)
}

// Stop stops the instance and leaves it stopped, after the same countdown a restart makes: the
// announcements, the lock and the kick. An instance that is not running is not announced to.
func (r Restarter) Stop(ctx context.Context, name string, a Announcement) error {
	a.Event = "shutdown"
	switch active, err := r.Lifecycle.IsRunning(ctx, name); {
	case err != nil:
		// A stop is always possible: count down as if the server ran.
		r.log("the state of %s is unknown (%v), stopping it as a running server", name, err)
	case !active:
		return r.Lifecycle.Stop(ctx, name)
	}
	return r.announceAndStop(ctx, name, a)
}

// announceAndStop counts down to the players when RCon is reachable, then stops the unit.
func (r Restarter) announceAndStop(ctx context.Context, name string, a Announcement) error {
	c := Countdown{Dial: r.Dial, Notify: r.Notify, Now: r.Now, Log: r.Log}
	if r.Sleep != nil {
		c.Sleep = func(_ context.Context, d time.Duration) { r.Sleep(d) }
	}
	if r.Cancelled != nil && a.Minutes > 0 { // without a countdown there is nothing to cancel
		c.Poll = func() error {
			if r.Cancelled() {
				return ErrCancelled
			}
			return nil
		}
	}
	err := c.Run(ctx, a, r.now().Add(time.Duration(a.Minutes)*time.Minute), Progress{})
	switch {
	case errors.Is(err, ErrUnreachable):
		r.log("RCon unreachable (%v), stopping without announcement", err)
	case err != nil:
		return err
	}
	return r.Lifecycle.Stop(ctx, name)
}

// redialer is a Commander that connects again after a command failed (a timeout, a dropped
// connection): the next command goes out on a new connection. A command may take timeout, dialling
// included.
type redialer struct {
	dial    func(ctx context.Context) (Commander, error)
	timeout time.Duration
	c       Commander
}

// connect dials when there is no connection.
func (d *redialer) connect(ctx context.Context) error {
	if d.c != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	c, err := d.dial(ctx)
	if err != nil {
		return err
	}
	d.c = c
	return nil
}

func (d *redialer) Command(ctx context.Context, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	if err := d.connect(ctx); err != nil {
		return "", err
	}
	out, err := d.c.Command(ctx, cmd)
	if err != nil {
		d.Close()
	}
	return out, err
}

func (d *redialer) Close() {
	if cl, ok := d.c.(io.Closer); ok {
		_ = cl.Close()
	}
	d.c = nil
}

// Countdown announces, locks and kicks while the time runs down to a fixed instant. It keeps no
// state of its own: a new process goes on with the same Announcement, the same instant and the
// Progress made so far.
//
// RCon is a courtesy to the players, so a command that fails (no answer within commandTimeout, a
// dropped connection) is logged and skipped: the next one goes out on a new connection. The lock and
// the kick are tried once more on the new connection.
type Countdown struct {
	// Dial connects to the server's RCon. Its context ends with the command that needs the
	// connection, the connection must outlive it.
	Dial func(ctx context.Context) (Commander, error)
	// Notify sends an announcement through the notification system of the game server (way chat,
	// notification or expansion). nil, or an error, makes it go out over RCon "say" instead.
	Notify func(ctx context.Context, way, typ, text string, seconds int) error
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Sleep waits for d or until ctx ends; a timer when nil.
	Sleep func(ctx context.Context, d time.Duration)
	// Log reports what happens.
	Log func(format string, a ...any)
	// Poll is asked before every step, between the commands of a kick, after a failed lock or kick,
	// and at least once a second while the countdown waits.
	// ErrCancelled tells the players, unlocks and ends the countdown; any other error ends it as it
	// is (a stop takes over).
	Poll func() error
	// Ready is asked once, when the time is up. Its errors count like those of Poll.
	Ready func(ctx context.Context) error
	// Reached is told when the server was locked ("locked") and when the players were kicked
	// ("kicked").
	Reached func(phase string)
}

// Progress is what an interrupted countdown already did. Each field says that the players were told,
// so the countdown goes on to its end without RCon too.
type Progress struct {
	Begun  bool // the players were told already
	Locked bool
	Kicked bool
}

func (p Progress) begun() bool { return p.Begun || p.Locked || p.Kicked }

var (
	// ErrKeepDown in the error of what runs while a server is down means that the server must not be
	// started: its unit would bring what was refused.
	ErrKeepDown = errors.New("the server stays down")
	// ErrCancelled is returned by a countdown that was cancelled.
	ErrCancelled = errors.New("instance: the restart was cancelled")
	// ErrUnreachable is returned by a countdown that could not begin: nobody was told, nobody can be.
	ErrUnreachable = errors.New("instance: RCon is not reachable")
	// ErrStillLocked is joined to the error of a countdown that ended early and could not unlock the
	// server.
	ErrStillLocked = errors.New("instance: the unlock failed, the server may still be locked")
)

const (
	// notifyTimeout bounds one announcement through the notification system: a slow API or mod must
	// not hold the countdown up, the text goes out over RCon instead.
	notifyTimeout = 3 * time.Second
	// commandTimeout bounds one RCon command of a running countdown, dialling again included: a lost
	// connection must not hold up a cancel or the end.
	commandTimeout = 10 * time.Second
	// pollInterval is the longest the countdown sleeps without asking Poll.
	pollInterval = time.Second
	// lateLimit is how late an announcement may go out; later, its text would be wrong.
	lateLimit = time.Second
	// endTimeout bounds each RCon command that ends a countdown early. The context may be over by then,
	// and a shutdown does not wait for ever.
	endTimeout = 20 * time.Second
)

// Run counts down to down, which decides: nothing the countdown does moves it. An announcement whose
// time has passed is skipped, an overdue lock or kick is carried out at once. When ctx ends, or on a
// cancel, the server is unlocked again; ErrStillLocked is joined to the error if that failed.
func (c Countdown) Run(ctx context.Context, a Announcement, down time.Time, p Progress) error {
	// Without its monotonic reading, down is compared by the wall clock: that is the time the
	// players were told, also when the system clock is set in between.
	down = down.Round(0)
	began := c.now()
	steps := a.timeline()
	rd := &redialer{dial: c.Dial, timeout: commandTimeout}
	defer rd.Close()
	var err error
	if !p.Kicked { // after the kick there is nothing left to send
		err = rd.connect(ctx)
	}
	if err != nil {
		unreachable := fmt.Errorf("%w: %w", ErrUnreachable, err)
		err = c.check(ctx)
		if err == nil && !p.begun() {
			return unreachable
		}
		if err == nil {
			c.log("%v, the countdown goes on", unreachable)
		}
	}
	// The way of the last announcement, which a cancel notice goes out by as well.
	last := lastSaid(steps, down.Sub(began))
	if err == nil {
		err = c.count(ctx, rd, a, steps, began, down, p, &last)
		if err == nil && c.Ready != nil {
			err = c.Ready(ctx)
		}
	}
	cancelled := errors.Is(err, ErrCancelled)
	shutdown := ctx.Err() != nil && errors.Is(err, ctx.Err())
	if !cancelled && !shutdown {
		return err // the end, or somebody else takes over
	}
	// It must not leave the server locked, also when ctx is over.
	live := context.WithoutCancel(ctx)
	rd.timeout = endTimeout
	if cancelled {
		notice := step{way: last.way, typ: last.typ, say: "The " + a.event() + " was cancelled", seconds: noticeSeconds}
		c.once(live, "announcement", func() error { return c.deliver(live, rd, notice) })
	}
	var unlockErr error
	if ok, _ := c.twice("unlock", live.Err, func() error { unlockErr = Unlock(live, rd); return unlockErr }); !ok {
		return errors.Join(err, fmt.Errorf("%w: %w", ErrStillLocked, unlockErr))
	}
	return err
}

// polledCommander asks goOn before every command, and sends no more once that returned an error.
type polledCommander struct {
	Commander
	goOn func() error
	stop error
}

func (p *polledCommander) check() error {
	if p.stop == nil {
		p.stop = p.goOn()
	}
	return p.stop
}

func (p *polledCommander) Command(ctx context.Context, cmd string) (string, error) {
	if err := p.check(); err != nil {
		return "", err
	}
	return p.Commander.Command(ctx, cmd)
}

// lastSaid is the latest announcement that was due when left was left, or the first one.
func lastSaid(steps []step, left time.Duration) step {
	last := step{way: "rcon"}
	for _, st := range steps {
		if st.say != "" && (last.say == "" || st.left >= left) {
			last = st
		}
	}
	return last
}

// count carries out the steps, each when its time has come, and waits for down.
func (c Countdown) count(ctx context.Context, cmd Commander, a Announcement, steps []step, began, down time.Time, p Progress, last *step) error {
	if p.Kicked {
		steps = nil // nobody is left to tell
	}
	text := strings.TrimSpace(a.Text)
	if text == "" {
		text = "Server " + a.event()
	}
	goOn := func() error { return c.check(ctx) }
	locked := p.Locked
	for _, st := range steps {
		due := down.Add(-st.left)
		if err := c.wait(ctx, due); err != nil {
			return err
		}
		// What was due when the countdown began is not late because the login to RCon took a while.
		at := c.now()
		if !due.After(began) {
			at = began
		}
		late := at.Sub(due) > lateLimit
		if (st.lock || st.kick) && !locked {
			ok, err := c.twice("lock", goOn, func() error { return Lock(ctx, cmd) })
			if locked = ok; locked {
				c.reached("locked")
			}
			if err == nil {
				err = goOn()
			}
			if err != nil {
				return err
			}
		}
		if st.say != "" && !late {
			*last = st
			c.once(ctx, "announcement", func() error { return c.deliver(ctx, cmd, st) })
		}
		if st.kick {
			// A kick of many players takes a while: it can be ended between two commands.
			kick := &polledCommander{Commander: cmd, goOn: goOn}
			ok, err := c.twice("kick", kick.check, func() error { return KickAll(ctx, kick, text, 3) })
			if err != nil {
				return err
			}
			if ok {
				c.reached("kicked")
			}
		}
	}
	return c.wait(ctx, down)
}

// wait sleeps until t in short pieces and asks after each whether the countdown goes on, at least
// once.
func (c Countdown) wait(ctx context.Context, t time.Time) error {
	for {
		if err := c.check(ctx); err != nil {
			return err
		}
		d := t.Sub(c.now())
		if d <= 0 {
			return nil
		}
		c.sleep(ctx, min(d, pollInterval))
	}
}

// check reports why the countdown must end now, if it must.
func (c Countdown) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.Poll != nil {
		return c.Poll()
	}
	return nil
}

// once runs f; a failure is logged and skipped.
func (c Countdown) once(ctx context.Context, what string, f func() error) {
	if err := f(); err != nil && ctx.Err() == nil {
		c.log("RCon %s failed (%v), skipped", what, err)
	}
}

// twice is once with a second try after a failure. An error of goOn after a failed try ends it.
func (c Countdown) twice(what string, goOn, f func() error) (bool, error) {
	err := f()
	if err == nil {
		return true, nil
	}
	if stop := goOn(); stop != nil {
		return false, stop
	}
	c.log("RCon %s failed (%v), connecting again", what, err)
	if err = f(); err == nil {
		return true, nil
	}
	if stop := goOn(); stop != nil {
		return false, stop
	}
	c.log("RCon %s failed (%v), skipped", what, err)
	return false, nil
}

// deliver sends a step's announcement the way the step says. A way that needs the game server's
// notification system falls back to RCon "say" when Notify is not set or fails: the players get the
// words either way.
func (c Countdown) deliver(ctx context.Context, cmd Commander, st step) error {
	if st.way != "rcon" && st.way != "" && c.Notify != nil {
		nctx, cancel := context.WithTimeout(ctx, notifyTimeout)
		err := c.Notify(nctx, st.way, st.typ, st.say, st.seconds)
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() == nil {
			c.log("announcement by %s failed (%v), using RCon say", st.way, err)
		}
	}
	return Announce(ctx, cmd, st.say)
}

func (c Countdown) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c Countdown) sleep(ctx context.Context, d time.Duration) {
	if c.Sleep != nil {
		c.Sleep(ctx, d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func (c Countdown) log(format string, a ...any) {
	if c.Log != nil {
		c.Log(format, a...)
	}
}

func (c Countdown) reached(phase string) {
	if c.Reached != nil {
		c.Reached(phase)
	}
}
