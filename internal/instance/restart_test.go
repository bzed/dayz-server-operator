// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the summer time test needs Europe/Berlin

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeSystemctl returns a Lifecycle whose systemctl logs its calls to a file
// and answers show with an active or an inactive unit.
func fakeSystemctl(t testing.TB, active bool) (Lifecycle, func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$@\" >> " + log + "\n"
	state := "inactive"
	if active {
		state = "active"
	}
	script += "[ \"$2\" = show ] && echo ActiveState=" + state + "\n"
	script += "exit 0\n"
	p := filepath.Join(dir, "systemctl")
	err := os.WriteFile(p, []byte(script), 0o755)
	require.NoError(t, err)
	return Lifecycle{Command: p, UserMode: true}, func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// fakeClock is a clock that only its sleeps move, and a test that stands for something slow.
type fakeClock struct{ t time.Time }

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time                           { return c.t }
func (c *fakeClock) Sleep(_ context.Context, d time.Duration) { c.add(d) }
func (c *fakeClock) add(d time.Duration)                      { c.t = c.t.Add(d) }

type recCommander struct {
	cmds    []string
	players string
}

func (r *recCommander) Command(_ context.Context, c string) (string, error) {
	r.cmds = append(r.cmds, c)
	if c == "players" {
		out := r.players
		r.players = "" // everybody is gone after the first kick pass
		return out, nil
	}
	return "", nil
}

func TestRestartAnnouncesLocksKicksStopsAndStarts(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	cmd := &recCommander{players: "Players on server:\n[#] [IP Address]:[Port] [Ping] [GUID] [Name]\n--------\n0   1.2.3.4:5 10 abc(OK) Bob\n(1 players in total)\n"}
	clk := newFakeClock()
	start := clk.t
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return cmd, nil }, Sleep: clk.add, Now: clk.Now}
	var order []string
	err := r.Restart(t.Context(), "x", Announcement{Minutes: 3, Lock: 2, Kick: 1, Text: "MOD UPDATE", Rules: legacyRules()}, func(context.Context) error {
		order = append(order, "between")
		return nil
	})
	require.NoError(t, err)
	want := []string{"say -1 MOD UPDATE in 2 minutes", "say -1 MOD UPDATE in 1 minute", "#lock", "say -1 The server is locked for the restart: no new logins", "say -1 MOD UPDATE in 30 seconds", "say -1 MOD UPDATE in 15 seconds", "say -1 MOD UPDATE in 10 seconds", "say -1 MOD UPDATE in 5 seconds", "say -1 MOD UPDATE in 4 seconds", "say -1 MOD UPDATE in 3 seconds", "say -1 MOD UPDATE in 2 seconds", "say -1 MOD UPDATE in 1 second", "players", "kick 0 MOD UPDATE", "players", "#kick -1"}
	assert.Equal(t, strings.Join(want, "|"), strings.Join(cmd.cmds, "|"))
	assert.Equal(t, 3*time.Minute, clk.t.Sub(start))
	got := calls()
	require.GreaterOrEqual(t, len(got), 3)
	require.Contains(t, got[len(got)-2], "stop")
	assert.True(t, strings.HasSuffix(got[len(got)-1], "start dzo-x.service"), "systemctl calls = %q: stop, then start", got)
	assert.Len(t, order, 1, "between must run once, while the instance is down")
}

func TestRestartWithoutRConStopsAtOnce(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	var logged string
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return nil, errors.New("connection refused") }, Sleep: func(time.Duration) { assert.Fail(t, "nothing to wait for without RCon") }, Log: func(f string, a ...any) { logged = f }}
	err := r.Restart(t.Context(), "x", Announcement{Minutes: 10}, nil)
	require.NoError(t, err)
	require.Contains(t, logged, "RCon unreachable", "logged %q calls %v", logged, calls())
	assert.Contains(t, strings.Join(calls(), "\n"), "stop", "logged %q calls %v", logged, calls())
}

func TestRestartOfAStoppedInstanceOnlyStartsIt(t *testing.T) {
	lc, calls := fakeSystemctl(t, false)
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) {
		assert.Fail(t, "a stopped server has no RCon")
		return nil, nil
	}}
	ran := false
	err := r.Restart(t.Context(), "x", Announcement{Minutes: 5}, func(context.Context) error { ran = true; return nil })
	require.NoError(t, err)
	require.True(t, ran, "between ran %v, calls %v", ran, calls())
	assert.NotContains(t, strings.Join(calls(), "\n"), " stop ", "between ran %v, calls %v", ran, calls())
}

func TestAFailingBetweenStartsTheInstanceAgain(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return &recCommander{}, nil }, Sleep: func(time.Duration) {}}
	boom := errors.New("snapshot failed")
	err := r.Restart(t.Context(), "x", Announcement{}, func(context.Context) error { return boom })
	require.ErrorIs(t, err, boom, "err")
	got := calls()
	assert.True(t, strings.HasSuffix(got[len(got)-1], "start dzo-x.service"), "the server must be running again, unchanged: %v", got)
}

func TestCancelledCountdownUnlocksTheServer(t *testing.T) {
	lc, _ := fakeSystemctl(t, true)
	cmd := &recCommander{}
	ctx, cancel := context.WithCancel(t.Context())
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return cmd, nil }, Sleep: func(time.Duration) { cancel() }, Now: newFakeClock().Now}
	err := r.Restart(ctx, "x", Announcement{Minutes: 5, Lock: 5}, nil)
	require.Error(t, err, "a cancelled restart must stop")
	assert.Equal(t, "#unlock", cmd.cmds[len(cmd.cmds)-1])
}

func TestACancelMarkerEndsTheCountdown(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	cmd := &recCommander{}
	cancelled := false
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return cmd, nil }, Now: newFakeClock().Now,
		Sleep: func(time.Duration) { cancelled = true }, Cancelled: func() bool { return cancelled }}
	err := r.Restart(t.Context(), "x", Announcement{Minutes: 10, Lock: 5}, nil)
	require.ErrorIs(t, err, ErrCancelled, "err")
	require.Equal(t, "#unlock", cmd.cmds[len(cmd.cmds)-1], "a cancelled restart unlocks and does not stop: %v %v", cmd.cmds, calls())
	assert.NotContains(t, strings.Join(calls(), "\n"), " stop ", "a cancelled restart unlocks and does not stop: %v %v", cmd.cmds, calls())
}

func TestTimelineLocksSevenAndKicksThreeMinutesBeforeTheRestart(t *testing.T) {
	var got []string
	for _, st := range (Announcement{Minutes: 30, Lock: 7, Kick: 3, Rules: legacyRules()}).timeline() {
		what := "say"
		switch {
		case st.kick:
			what = "kick"
		case st.lock:
			what = "lock"
		}
		got = append(got, what+"@"+st.left.String())
	}
	// The announcements count down to the kick: 27 minutes left at the start, 3 minutes before the restart.
	want := "say@30m0s say@23m0s say@18m0s say@13m0s say@12m0s say@11m0s say@10m0s say@9m0s say@8m0s say@7m0s lock@7m0s say@6m0s say@5m0s say@4m0s " +
		"say@3m30s say@3m15s say@3m10s say@3m5s say@3m4s say@3m3s say@3m2s say@3m1s kick@3m0s"
	assert.Equal(t, want, strings.Join(got, " "))
}

func TestStopCountsDownThenStopsAndStaysStopped(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	cmd := &recCommander{}
	clk := newFakeClock()
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return cmd, nil }, Sleep: clk.add, Now: clk.Now}
	err := r.Stop(t.Context(), "x", Announcement{Minutes: 2, Lock: 1, Kick: 1})
	require.NoError(t, err)
	said := strings.Join(cmd.cmds, "|")
	for _, want := range []string{"say -1 Server shutdown in 1 minute", "#lock", "kick", "#kick -1"} {
		assert.Contains(t, said, want)
	}
	assert.NotContains(t, said, "restart")
	got := calls()
	require.Contains(t, got[len(got)-1], "stop dzo-x.service")
	assert.NotContains(t, strings.Join(got, "\n"), "start dzo-x.service")
}

func TestStopOfAStoppedInstanceDoesNotAnnounce(t *testing.T) {
	lc, calls := fakeSystemctl(t, false)
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) {
		assert.Fail(t, "a stopped server has no RCon")
		return nil, nil
	}}
	err := r.Stop(t.Context(), "x", Announcement{Minutes: 5})
	require.NoError(t, err)
	assert.Contains(t, strings.Join(calls(), "\n"), "stop dzo-x.service")
}

func TestACancelledStopSaysSoAndKeepsTheServerRunning(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	cmd := &recCommander{}
	clk := newFakeClock()
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return cmd, nil }, Sleep: clk.add, Now: clk.Now, Cancelled: func() bool { return true }}
	err := r.Stop(t.Context(), "x", Announcement{Minutes: 5, Kick: 1})
	require.ErrorIs(t, err, ErrCancelled, "err")
	require.Contains(t, strings.Join(cmd.cmds, "|"), "The shutdown was cancelled", "RCon %q, systemctl %v", cmd.cmds, calls())
	assert.NotContains(t, strings.Join(calls(), "\n"), "stop dzo-x.service", "RCon %q, systemctl %v", cmd.cmds, calls())
}

// flakyRCon hands out connections that share one log; the failAt-th command overall fails once, as a
// connection that times out does, and takes its connection down with it.
type flakyRCon struct {
	cmds   []string
	failAt int
	dials  int
}

type flakyConn struct{ f *flakyRCon }

func (c flakyConn) Command(_ context.Context, cmd string) (string, error) {
	c.f.cmds = append(c.f.cmds, cmd)
	if len(c.f.cmds) == c.f.failAt {
		return "", context.DeadlineExceeded
	}
	return "", nil
}

func (f *flakyRCon) dial(context.Context) (Commander, error) {
	f.dials++
	return flakyConn{f}, nil
}

func TestAFailedRConCommandIsSkippedAndTheNextOneReconnects(t *testing.T) {
	// The commands of a 3 minute countdown with the lock at 2 and the kick at 1 minute before it:
	// 1 say 2 min, 2 say 1 min, 3 #lock, 4 say locked, 5-12 the seconds, 13 players, 14 #kick -1.
	for _, tc := range []struct {
		name    string
		failAt  int
		retried string // the command that is sent twice in a row, if any
		skipped bool   // the first announcement is sent once, the failed attempt, and not again
	}{
		{"an announcement", 1, "", true},
		{"the lock", 3, "#lock", false},
		{"the kick", 13, "players", false},
	} {
		lc, calls := fakeSystemctl(t, true)
		f := &flakyRCon{failAt: tc.failAt}
		clk := newFakeClock()
		start := clk.t
		var logged []string
		r := Restarter{Lifecycle: lc, Dial: f.dial, Sleep: clk.add, Now: clk.Now,
			Log: func(format string, a ...any) { logged = append(logged, fmt.Sprintf(format, a...)) }}
		err := r.Restart(t.Context(), "x", Announcement{Minutes: 3, Lock: 2, Kick: 1, Text: "UP", Rules: legacyRules()}, nil)
		require.NoError(t, err, "%s", tc.name)
		all := strings.Join(f.cmds, "|")
		assert.Equal(t, 2, f.dials)
		if tc.retried != "" {
			assert.Contains(t, all, tc.retried+"|"+tc.retried, "%s: %q was not tried again: %q", tc.name, tc.retried, f.cmds)
		}
		if tc.skipped {
			assert.Equal(t, 1, strings.Count(all, "say -1 UP in 2 minutes"), "%s: the failed announcement was sent again: %q", tc.name, f.cmds)
		}
		require.Contains(t, all, "#lock", "%s: the countdown did not go on after the failure: %q", tc.name, f.cmds)
		require.True(t, strings.HasSuffix(all, "#kick -1"), "%s: the countdown did not go on after the failure: %q", tc.name, f.cmds)
		assert.Contains(t, all, "say -1 UP in 1 second", "%s: the countdown did not go on after the failure: %q", tc.name, f.cmds)
		assert.Equal(t, 3*time.Minute, clk.t.Sub(start))
		got := calls()
		require.GreaterOrEqual(t, len(got), 3, "%s: systemctl calls = %q: stop, then start", tc.name, got)
		require.Contains(t, got[len(got)-2], "stop", "%s: systemctl calls = %q: stop, then start", tc.name, got)
		assert.True(t, strings.HasSuffix(got[len(got)-1], "start dzo-x.service"), "%s: systemctl calls = %q: stop, then start", tc.name, got)
		require.NotEmpty(t, logged, "%s: logged %q", tc.name, logged)
		assert.Contains(t, strings.Join(logged, "\n"), "context deadline exceeded", "%s: logged %q", tc.name, logged)
	}
}

func TestACancelledContextStillEndsTheCountdownAfterAFailure(t *testing.T) {
	lc, _ := fakeSystemctl(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	f := &flakyRCon{failAt: 1}
	r := Restarter{Lifecycle: lc, Dial: f.dial, Sleep: func(time.Duration) { cancel() }, Now: newFakeClock().Now}
	err := r.Restart(ctx, "x", Announcement{Minutes: 3, Lock: 2, Kick: 1}, nil)
	require.ErrorIs(t, err, context.Canceled, "err")
}

// brokenSystemctl answers no query but takes every other command.
func brokenSystemctl(t testing.TB) (Lifecycle, func() []string) {
	t.Helper()
	lc, calls := fakeSystemctl(t, true)
	b, err := os.ReadFile(lc.Command)
	require.NoError(t, err)
	s := strings.Replace(string(b), "exit 0\n", "[ \"$2\" = show ] && exit 1\nexit 0\n", 1)
	require.NoError(t, os.WriteFile(lc.Command, []byte(s), 0o755)) //nolint:gosec // test fixture, needs to run
	return lc, calls
}

func TestAnUnknownStateIsNotReadAsDown(t *testing.T) {
	lc, calls := brokenSystemctl(t)
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return nil, errors.New("refused") }}
	err := r.Restart(t.Context(), "x", Announcement{}, func(context.Context) error {
		assert.Fail(t, "nothing may run while the server might be up")
		return nil
	})
	require.Error(t, err)
	got := strings.Join(calls(), "\n")
	assert.NotContains(t, got, "start", "no start of a server in an unknown state")

	// a stop is always possible: the players are warned as if the server ran
	var logged []string
	r.Log = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	require.NoError(t, r.Stop(t.Context(), "x", Announcement{}))
	assert.Contains(t, strings.Join(logged, "\n"), "RCon unreachable")
	assert.Contains(t, strings.Join(calls(), "\n"), "stop dzo-x.service")
}

func TestABootingServerIsStoppedBeforeBetween(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	b, err := os.ReadFile(lc.Command)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(lc.Command, []byte(strings.Replace(string(b), "ActiveState=active", "ActiveState=activating", 1)), 0o755)) //nolint:gosec // test fixture, needs to run
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return nil, errors.New("still booting") }}
	err = r.Restart(t.Context(), "x", Announcement{}, func(context.Context) error {
		assert.Contains(t, strings.Join(calls(), "\n"), "stop dzo-x.service", "stopped before the snapshot")
		return nil
	})
	require.NoError(t, err)
}

// timedCommander records its commands with the time left until down, and takes a while for each.
type timedCommander struct {
	recCommander
	clk  *fakeClock
	down time.Time
	slow time.Duration
	at   []string
}

func (c *timedCommander) Command(ctx context.Context, cmd string) (string, error) {
	c.at = append(c.at, c.down.Sub(c.clk.t).String()+" "+cmd)
	c.clk.add(c.slow)
	if err := ctx.Err(); err != nil {
		return "", err // a dead context sends nothing
	}
	return c.recCommander.Command(ctx, cmd)
}

// testCountdown is a countdown on a fake clock toward a time that far away.
func testCountdown(left time.Duration) (Countdown, *timedCommander) {
	clk := newFakeClock()
	cmd := &timedCommander{clk: clk, down: clk.t.Add(left)}
	return Countdown{
		Dial: func(context.Context) (Commander, error) { return cmd, nil },
		Now:  clk.Now, Sleep: clk.Sleep,
	}, cmd
}

func TestCountdownEndsAtTheGivenInstant(t *testing.T) {
	c, cmd := testCountdown(30 * mn)
	cmd.slow = 3 * sc
	cmd.players = "0   1.2.3.4:5 10 abc(OK) Bob\n"
	var reached []string
	c.Reached = func(phase string) { reached = append(reached, phase+" "+cmd.down.Sub(cmd.clk.t).String()) }
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3, Rules: legacyRules()}, cmd.down, Progress{}))
	assert.Equal(t, cmd.down, cmd.clk.t)
	assert.Equal(t, []string{"locked 6m54s", "kicked 2m47s"}, reached)
	said := strings.Join(cmd.at, "|")
	assert.Contains(t, said, "8m0s say -1 Server restart in 5 minutes", "a slow command does not move the next one")
	assert.Contains(t, said, "3m5s say -1 Server restart in 5 seconds")
	assert.NotContains(t, said, "in 4 seconds", "two seconds late: skipped")
}

func TestCountdownAcrossSummerTime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	c, cmd := testCountdown(0)
	start := time.Date(2027, 3, 28, 1, 50, 0, 0, berlin)
	cmd.clk.t, cmd.down = start, start.Add(20*mn)
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 20}, cmd.down, Progress{}))
	assert.Equal(t, 20*mn, cmd.clk.t.Sub(start))
	assert.Equal(t, "03:10", cmd.clk.t.In(berlin).Format("15:04"))
}

func TestCountdownResumesWithTheTimeLeft(t *testing.T) {
	c, cmd := testCountdown(5 * mn)
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3, Rules: legacyRules()}, cmd.down, Progress{}))
	want := []string{"5m0s #lock", "5m0s say -1 Server restart in 2 minutes", "4m0s say -1 Server restart in 1 minute"}
	require.Greater(t, len(cmd.at), len(want))
	assert.Equal(t, want, cmd.at[:len(want)])
	assert.Equal(t, []string{"3m0s players", "3m0s #kick -1"}, cmd.at[len(cmd.at)-2:])
	assert.Equal(t, cmd.down, cmd.clk.t)
}

func TestCountdownResumedAfterTheLock(t *testing.T) {
	c, cmd := testCountdown(5 * mn)
	var reached []string
	c.Reached = func(phase string) { reached = append(reached, phase) }
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{Locked: true}))
	assert.NotContains(t, cmd.cmds, "#lock")
	assert.Contains(t, cmd.cmds, "#kick -1")
	assert.Equal(t, []string{"kicked"}, reached)
}

func TestCountdownResumedAfterTheKick(t *testing.T) {
	c, cmd := testCountdown(2 * mn)
	c.Reached = func(phase string) { assert.Fail(t, "nothing new was reached", phase) }
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{Locked: true, Kicked: true}))
	assert.Empty(t, cmd.at)
	assert.Equal(t, cmd.down, cmd.clk.t)
}

func TestCountdownResumedAfterTheEnd(t *testing.T) {
	c, cmd := testCountdown(-mn)
	start := cmd.clk.t
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{}))
	assert.Equal(t, []string{"#lock", "players", "#kick -1"}, cmd.cmds)
	assert.Equal(t, start, cmd.clk.t, "no time was spent")
}

func TestCountdownSaysTheFirstMessageAfterASlowLogin(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	c.Dial = func(context.Context) (Commander, error) {
		cmd.clk.add(5 * sc)
		return cmd, nil
	}
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 10}, cmd.down, Progress{}))
	require.NotEmpty(t, cmd.at)
	assert.Equal(t, "9m55s say -1 Server restart in 10 minutes", cmd.at[0])
	assert.Equal(t, "9m0s say -1 Server restart in 9 minutes", cmd.at[1])
}

func TestCancelIsNoticedWithinASecond(t *testing.T) {
	c, cmd := testCountdown(30 * mn)
	start := cmd.clk.t
	c.Poll = func() error {
		if cmd.clk.t.Sub(start) >= 5*sc {
			return ErrCancelled
		}
		return nil
	}
	require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{}), ErrCancelled)
	assert.LessOrEqual(t, cmd.clk.t.Sub(start), 6*sc)
	assert.Equal(t, []string{"say -1 Server restart in 27 minutes", "say -1 The restart was cancelled", "#unlock"}, cmd.cmds)
}

func TestACancelBeforeAResumeKicksNobody(t *testing.T) {
	refused := errors.New("refused")
	for _, tc := range []struct {
		name    string
		dialErr error
		p       Progress
	}{
		{"reachable", nil, Progress{Locked: true}},
		{"unreachable at first", refused, Progress{Locked: true}},
		{"unreachable, nobody was told", refused, Progress{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dialErr := tc.dialErr
			c, cmd := testCountdown(-mn) // everything is overdue
			c.Dial = func(context.Context) (Commander, error) {
				err := dialErr
				dialErr = nil
				if err != nil {
					return nil, err
				}
				return cmd, nil
			}
			c.Poll = func() error { return ErrCancelled }
			require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, tc.p), ErrCancelled)
			assert.Equal(t, []string{"say -1 The restart was cancelled", "#unlock"}, cmd.cmds)
		})
	}
}

func TestTakeoverLeavesTheLock(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	stop := errors.New("stop")
	locked := false
	c.Reached = func(string) { locked = true }
	c.Poll = func() error {
		if locked {
			return stop
		}
		return nil
	}
	require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 10, Lock: 7, Kick: 3, Rules: legacyRules()}, cmd.down, Progress{}), stop)
	assert.Equal(t, "#lock", cmd.cmds[len(cmd.cmds)-1], "no unlock and no word after the takeover: %q", cmd.cmds)
}

func TestShutdownUnlocks(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.Sleep = func(_ context.Context, d time.Duration) {
		cmd.clk.add(d)
		if cmd.down.Sub(cmd.clk.t) < 6*mn {
			cancel()
		}
	}
	err := c.Run(ctx, Announcement{Minutes: 10, Lock: 7, Kick: 3}, cmd.down, Progress{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Contains(t, cmd.cmds, "#lock")
	assert.Equal(t, "#unlock", cmd.cmds[len(cmd.cmds)-1], "sent with a live context")
}

func TestShutdownDuringACommandUnlocks(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c.Reached = func(string) { cancel() } // right after the lock, between two commands
	err := c.Run(ctx, Announcement{Minutes: 10, Lock: 10, Kick: 3, Rules: legacyRules()}, cmd.down, Progress{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{"say -1 Server restart in 7 minutes", "#lock", "#unlock"}, cmd.cmds)
}

func TestTheDefaultSleepEndsWithTheContext(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	ctx, cancel := context.WithCancel(t.Context())
	c.Now, c.Sleep = nil, nil
	said := make(chan struct{}, 8)
	c.Notify = func(context.Context, string, string, string, int) error { said <- struct{}{}; return nil }
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, Announcement{Minutes: 10}, time.Now().Add(10*mn), Progress{}) }()
	<-said
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	assert.Equal(t, []string{"#unlock"}, cmd.cmds)
}

func TestUnreachableAtTheStart(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	start := cmd.clk.t
	refused := errors.New("connection refused")
	c.Dial = func(context.Context) (Commander, error) { return nil, refused }
	err := c.Run(t.Context(), Announcement{Minutes: 10}, cmd.down, Progress{})
	require.ErrorIs(t, err, ErrUnreachable)
	require.ErrorIs(t, err, refused, "the reason is kept")
	assert.Equal(t, start, cmd.clk.t, "at once")
}

func TestARestartAtOnceIgnoresAnOldCancel(t *testing.T) {
	lc, calls := fakeSystemctl(t, true)
	clk := newFakeClock()
	r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return &recCommander{}, nil }, Now: clk.Now, Sleep: clk.add, Cancelled: func() bool { return true }}
	require.NoError(t, r.Restart(t.Context(), "x", Announcement{}, nil), "without a countdown there is nothing to cancel")
	assert.Contains(t, strings.Join(calls(), "\n"), "stop dzo-x.service")
}

// silentRCon answers no command that starts with one of the prefixes: the clock moves to the deadline
// of the command, as if it had been waited for.
type silentRCon struct {
	t      testing.TB
	cmd    *timedCommander
	silent []string
	waited []time.Duration
}

func (s *silentRCon) block(ctx context.Context) error {
	dl, ok := ctx.Deadline()
	if !assert.True(s.t, ok, "a command without a deadline can hold the countdown up for ever") {
		return errors.New("no deadline")
	}
	d := time.Until(dl).Round(time.Second)
	s.waited = append(s.waited, d)
	s.cmd.clk.add(d)
	return context.DeadlineExceeded
}

func (s *silentRCon) Command(ctx context.Context, cmd string) (string, error) {
	for _, p := range s.silent {
		if strings.HasPrefix(cmd, p) {
			s.cmd.at = append(s.cmd.at, s.cmd.down.Sub(s.cmd.clk.t).String()+" "+cmd)
			return "", s.block(ctx)
		}
	}
	return s.cmd.Command(ctx, cmd)
}

func TestCountdownWithASilentRConStillEnds(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	s := &silentRCon{t: t, cmd: cmd, silent: []string{"say", "#lock", "players", "#kick"}}
	c.Dial = func(context.Context) (Commander, error) { return s, nil }
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 10}, cmd.down, Progress{}))
	assert.LessOrEqual(t, cmd.clk.t.Sub(cmd.down), 4*commandTimeout, "the lock and the kick, each tried twice")
	said := strings.Join(cmd.at, "|")
	assert.Equal(t, 2, strings.Count(said, "#lock"))
	assert.Equal(t, 2, strings.Count(said, "players"))
}

func TestCountdownWithABlockedRedialStillEnds(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	s := &silentRCon{t: t, cmd: cmd, silent: []string{"say"}}
	dials := 0
	c.Dial = func(ctx context.Context) (Commander, error) {
		if dials++; dials > 1 {
			return nil, s.block(ctx)
		}
		return s, nil
	}
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 10, Lock: 5, Kick: 3}, cmd.down, Progress{}))
	assert.Greater(t, dials, 2)
	assert.Equal(t, cmd.down, cmd.clk.t)
}

func TestCancelDuringABlockedLockOrKickIsHonoured(t *testing.T) {
	for _, silent := range []string{"#lock", "players"} {
		t.Run(silent, func(t *testing.T) {
			c, cmd := testCountdown(10 * mn)
			s := &silentRCon{t: t, cmd: cmd, silent: []string{silent}}
			c.Dial = func(context.Context) (Commander, error) { return s, nil }
			c.Poll = func() error {
				if len(s.waited) > 0 { // written while the command was waiting
					return ErrCancelled
				}
				return nil
			}
			require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 10, Lock: 7, Kick: 3}, cmd.down, Progress{}), ErrCancelled)
			assert.Equal(t, []time.Duration{commandTimeout}, s.waited, "no second try after the cancel")
			assert.Equal(t, []string{"say -1 The restart was cancelled", "#unlock"}, cmd.cmds[len(cmd.cmds)-2:])
		})
	}
}

func TestAnEarlyEndGetsMoreTimeAndASecondUnlock(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	s := &silentRCon{t: t, cmd: cmd, silent: []string{"#unlock"}}
	c.Dial = func(context.Context) (Commander, error) { return s, nil }
	c.Poll = func() error { return ErrCancelled }
	require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 10}, cmd.down, Progress{}), ErrCancelled)
	assert.Equal(t, []time.Duration{endTimeout, endTimeout}, s.waited)
}

func TestAResumeWithoutRConEndsAtTheGivenInstant(t *testing.T) {
	for _, p := range []Progress{{Begun: true}, {Locked: true}} {
		t.Run(fmt.Sprintf("%+v", p), func(t *testing.T) {
			c, cmd := testCountdown(5 * mn)
			var logged []string
			c.Log = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
			c.Dial = func(context.Context) (Commander, error) { return nil, errors.New("connection refused") }
			c.Reached = func(phase string) { assert.Fail(t, "nothing was reached", phase) }
			require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, p))
			assert.Equal(t, cmd.down, cmd.clk.t)
			require.NotEmpty(t, logged)
			assert.Contains(t, logged[0], "connection refused")
		})
	}
}

func TestAResumeWithoutRConCanBeEnded(t *testing.T) {
	stop := errors.New("stop")
	for _, want := range []error{ErrCancelled, stop} {
		c, cmd := testCountdown(5 * mn)
		start := cmd.clk.t
		c.Dial = func(context.Context) (Commander, error) { return nil, errors.New("connection refused") }
		c.Poll = func() error {
			if cmd.clk.t.Sub(start) >= 5*sc {
				return want
			}
			return nil
		}
		require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{Begun: true}), want)
		assert.Equal(t, 5*sc, cmd.clk.t.Sub(start))
	}
}

func TestAResumeLocksAndKicksWhenRConAnswersAgain(t *testing.T) {
	c, cmd := testCountdown(10 * mn)
	c.Dial = func(context.Context) (Commander, error) {
		if cmd.down.Sub(cmd.clk.t) > 8*mn {
			return nil, errors.New("connection refused")
		}
		return cmd, nil
	}
	var reached []string
	c.Reached = func(phase string) { reached = append(reached, phase+" "+cmd.down.Sub(cmd.clk.t).String()) }
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{Begun: true}))
	assert.Equal(t, []string{"locked 7m0s", "kicked 3m0s"}, reached)
	assert.Equal(t, "8m0s say -1 Server restart in 5 minutes", cmd.at[0])
	assert.Equal(t, cmd.down, cmd.clk.t)
}

func TestAFailedUnlockIsReported(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{{"cancel", ErrCancelled}, {"shutdown", context.Canceled}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c, cmd := testCountdown(10 * mn)
			s := &silentRCon{t: t, cmd: cmd, silent: []string{"#unlock"}}
			c.Dial = func(context.Context) (Commander, error) { return s, nil }
			if tc.want == ErrCancelled {
				c.Poll = func() error { return ErrCancelled }
			} else {
				c.Sleep = func(_ context.Context, d time.Duration) { cmd.clk.add(d); cancel() }
			}
			err := c.Run(ctx, Announcement{Minutes: 10}, cmd.down, Progress{Begun: true, Locked: true})
			require.ErrorIs(t, err, tc.want)
			require.ErrorIs(t, err, ErrStillLocked)
			require.ErrorContains(t, err, context.DeadlineExceeded.Error(), "the reason is kept")
		})
	}
	c, cmd := testCountdown(10 * mn)
	c.Poll = func() error { return ErrCancelled }
	require.NotErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 10}, cmd.down, Progress{Locked: true}), ErrStillLocked)
}

func TestAResumeAfterTheKickDoesNotConnect(t *testing.T) {
	c, cmd := testCountdown(2 * mn)
	c.Dial = func(context.Context) (Commander, error) {
		assert.Fail(t, "there is nothing to send")
		return nil, errors.New("refused")
	}
	require.NoError(t, c.Run(t.Context(), Announcement{Minutes: 30, Lock: 7, Kick: 3}, cmd.down, Progress{Begun: true, Locked: true, Kicked: true}))
	assert.Equal(t, cmd.down, cmd.clk.t)
}

func TestAKickOfManyPlayersCanBeEnded(t *testing.T) {
	for _, want := range []error{ErrCancelled, errors.New("stop")} {
		c, cmd := testCountdown(10 * mn)
		for i := range 60 {
			cmd.players += fmt.Sprintf("%d   1.2.3.4:5 10 abc(OK) Bob\n", i)
		}
		var logged []string
		c.Log = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
		c.Reached = func(phase string) { assert.Equal(t, "locked", phase, "the kick did not end") }
		asked := false
		c.Poll = func() error { // reports it once, as the cancel file of the Restarter does
			if !asked && len(cmd.cmds) > 0 && strings.HasPrefix(cmd.cmds[len(cmd.cmds)-1], "kick 4 ") {
				asked = true
				return want
			}
			return nil
		}
		require.ErrorIs(t, c.Run(t.Context(), Announcement{Minutes: 10, Lock: 7, Kick: 3}, cmd.down, Progress{}), want)
		all := strings.Join(cmd.cmds, "|")
		assert.Contains(t, all, "kick 4 ")
		assert.NotContains(t, all, "kick 5 ")
		assert.NotContains(t, all, "#kick -1")
		assert.Empty(t, logged, "nothing failed")
	}
}

func TestRestartKeepsAServerDown(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		starts bool
	}{
		"any error":   {errors.New("boom"), true},
		"ErrKeepDown": {fmt.Errorf("boom; %w: why", ErrKeepDown), false},
	} {
		t.Run(name, func(t *testing.T) {
			lc, calls := fakeSystemctl(t, true)
			r := Restarter{Lifecycle: lc, Dial: func(context.Context) (Commander, error) { return nil, errors.New("no rcon") }}
			err := r.Restart(t.Context(), "x", Announcement{}, func(context.Context) error { return tc.err })
			require.ErrorIs(t, err, tc.err)
			assert.Equal(t, tc.starts, strings.Contains(strings.Join(calls(), "|"), "start dzo-x"), "calls %v", calls())
		})
	}
}
