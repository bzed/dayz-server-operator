// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const patience = 10 * time.Second

// watch runs Watch until the test ends, or until the returned function is called, which waits for its end.
func (e *env) watch() (stop func()) {
	ctx, cancel := context.WithCancel(e.t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.c.Watch(ctx)
	}()
	stop = func() {
		cancel()
		<-done
	}
	e.t.Cleanup(stop)
	return stop
}

// round is a second of Watch. It returns when Watch has begun with it.
func (e *env) round() {
	e.t.Helper()
	select {
	case e.tick <- e.now():
	case <-time.After(patience):
		require.FailNow(e.t, "Watch does not look any more")
	}
}

// until rounds until the state of a server that the hub has is as wanted.
func (e *env) until(name string, want func(s jobs.State) bool, msg string) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		e.round()
		r := e.status(name).Restart
		return r != nil && want(*r)
	}, patience, 5*time.Millisecond, msg)
}

func known(s jobs.State) bool { return !s.NextUnknown }

func (e *env) subscribe(name string) <-chan admin.StreamEvent {
	e.t.Helper()
	h, ok := e.hubs.Hub(name)
	require.True(e.t, ok)
	ctx, cancel := context.WithCancel(e.t.Context())
	e.t.Cleanup(cancel)
	return h.Subscribe(ctx)
}

// F2: also without the mod, and without an answer of systemd yet, the status has the restart part.
func TestReloadedGivesEveryServerAState(t *testing.T) {
	e := newEnv(t)
	for _, name := range []string{"x", "y"} {
		r := e.status(name).Restart
		require.NotNil(t, r)
		assert.True(t, r.NextUnknown)
		assert.True(t, r.WaitingUnknown)
		assert.Equal(t, 30, r.Announce.Minutes)
	}
	_, err := os.Stat(filepath.Join(e.dir, "calls"))
	require.ErrorIs(t, err, os.ErrNotExist, "a reload does not wait for systemd")
}

func TestWatchPushesWithoutAMod(t *testing.T) {
	e := newEnv(t)
	e.units("active", "20:00", jobUnit("x", "active"))
	e.watch()
	e.until("x", known, "the first answer")
	events := e.subscribe("x")
	e.save(e.countdown("x"))
	e.round()
	select {
	case ev := <-events:
		require.Equal(t, "status", ev.Kind)
		s := ev.Data.(admin.Status)
		assert.False(t, s.Connected)
		require.NotNil(t, s.Restart.Job)
		assert.True(t, s.NextRestart.Equal(e.countdown("x").DownAt))
	case <-time.After(patience):
		require.FailNow(t, "no event")
	}
	assert.Nil(t, e.status("y").Restart.Job)
}

func TestWatchIsQuietWhenNothingChanges(t *testing.T) {
	e := newEnv(t)
	e.units("active", "20:00", jobUnit("x", "active"))
	rec := e.countdown("x")
	e.save(rec)
	e.reload()
	events := e.subscribe("x")
	stop := e.watch()
	e.until("x", known, "the first answer")
	for i := range 5 {
		// The job saves its record also when nothing changed that anybody sees.
		rec.Updated = rec.Updated.Add(time.Second)
		rec.Points = append(rec.Points, string(rune('a'+i)))
		e.save(rec)
		e.round()
	}
	stop()
	assert.Len(t, events, 1, "only the first answer of systemd")
}

func TestWatchSeesATimerChangeWithinAMinute(t *testing.T) {
	e := newEnv(t)
	e.watch()
	e.until("x", known, "the first answer")
	asked := len(e.calls())
	e.units("active", "21:00")
	for range 59 {
		e.forward(time.Second)
		e.round()
	}
	assert.Len(t, e.calls(), asked, "not before the minute is over")
	e.forward(time.Second)
	want := e.clock("21:00")
	e.until("x", func(s jobs.State) bool { return s.Next != nil && s.Next.Equal(want) }, "the new time")
	calls := e.calls()
	require.Len(t, calls, asked+1)
	for _, unit := range []string{"dzo-x.service", "dzo-restart-x.timer", "dzo-restart-x.service", "dzo-job@x.service", "dzo-y.service", "dzo-restart-y.timer"} {
		assert.Contains(t, calls[asked], unit, "one call for all servers")
	}
}

func TestWatchAsksAgainAfterAChange(t *testing.T) {
	e := newEnv(t)
	e.watch()
	e.until("x", known, "the first answer")
	e.units("deactivating", "20:00")
	e.save(e.countdown("x"))
	e.until("x", func(s jobs.State) bool { return s.Server == "deactivating" }, "the clock did not move")
}

// After a crash the unit is still going down when systemd is asked. A state on the way to another one is
// asked for again soon, but not every second: a boot can take ten minutes.
func TestWatchAsksAgainSoonForAStateThatPasses(t *testing.T) {
	for _, state := range []string{"deactivating", "activating", "queued"} {
		t.Run(state, func(t *testing.T) {
			e := newEnv(t)
			if state == "queued" {
				e.units("inactive", "20:00")
				e.write("units", strings.ReplaceAll(string(mustRead(t, filepath.Join(e.dir, "units"))), "Job=\n", "Job=77\n"))
			} else {
				e.units(state, "20:00")
			}
			e.watch()
			e.until("x", func(s jobs.State) bool { return s.Server == state }, "the first answer")
			asked := len(e.calls())
			e.units("failed", "20:00")
			for range 4 {
				e.forward(time.Second)
				e.round()
			}
			e.round() // the answer to a question of the round before would be there now or soon
			assert.Len(t, e.calls(), asked, "not every second")
			e.forward(time.Second)
			e.until("x", func(s jobs.State) bool { return s.Server == "failed" }, "the state it came to")
			asked = len(e.calls())
			for range 10 {
				e.forward(time.Second)
				e.round()
			}
			assert.Len(t, e.calls(), asked, "failed stays")
		})
	}
}

// A countdown runs, and its record breaks: the hub must not go back to the schedule.
func TestWatchSaysThatARecordCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.units("active", "20:00", jobUnit("x", "active"))
	e.save(e.countdown("x"))
	e.watch()
	e.until("x", func(s jobs.State) bool { return known(s) && s.Job != nil }, "the first answer")
	e.write("db/jobs/x.json", "{")
	e.until("x", func(s jobs.State) bool { return s.Job == nil }, "broken")
	assert.True(t, e.status("x").Restart.NextUnknown)
	assert.Nil(t, e.status("x").NextRestart)
	e.save(e.countdown("x"))
	e.until("x", func(s jobs.State) bool { return s.Job != nil && known(s) }, "it is back")
}

func TestWatchGoesOnWhileSystemdHangs(t *testing.T) {
	e := newEnv(t)
	e.write("hang", "")
	stop := e.watch()
	require.Eventually(t, func() bool { return len(e.calls()) == 1 && e.calls()[0] != "" }, patience, 5*time.Millisecond, "asked")
	e.save(e.countdown("x"))
	e.until("x", func(s jobs.State) bool { return s.Job != nil && s.NextUnknown }, "the record is shown at once")
	assert.Len(t, e.calls(), 1, "one question at a time")
	begin := time.Now()
	stop()
	assert.Less(t, time.Since(begin), 5*time.Second, "the end of dzo serve does not wait for systemd")
}

func TestWatchSaysWhenSystemdStopsAnswering(t *testing.T) {
	e := newEnv(t)
	e.watch()
	e.until("x", known, "the first answer")
	e.write("broken", "")
	e.forward(time.Minute)
	e.until("x", func(s jobs.State) bool { return s.NextUnknown && s.Server == "" && s.Next == nil }, "unknown")
	assert.Contains(t, e.logged(), "Failed to connect to bus")
}

func TestWatchFollowsTheSite(t *testing.T) {
	e := newEnv(t)
	e.watch()
	e.until("x", known, "the first answer")
	e.server("z", 2502)
	require.NoError(t, os.RemoveAll(filepath.Join(e.dir, "site", "instances", "y")))
	e.reload()
	require.NotNil(t, e.status("z").Restart, "at once")
	require.Eventually(t, func() bool { return len(e.calls()) == 2 }, patience, 5*time.Millisecond, "systemd is asked at once")
	last := e.calls()[1]
	assert.Contains(t, last, "dzo-z.service")
	assert.NotContains(t, last, "dzo-y.service")
}

// A change of the installed mods is found, and nothing is resolved again without one.
func TestWaitingIsLookedUpOnlyAfterAChange(t *testing.T) {
	e := newEnv(t)
	e.write("site/overlays/o/readme", "")
	e.write("site/instances/x/instance.yaml", string(mustRead(t, filepath.Join(e.dir, "site/instances/x/instance.yaml")))+"overlays: [o]\n")
	e.reload()
	e.started("x")
	assert.Empty(t, e.state("x").Waiting)
	e.mod("g2")
	assert.Equal(t, []string{"@tools"}, e.state("x").Waiting)

	require.NoError(t, os.RemoveAll(filepath.Join(e.dir, "site", "overlays"))) // now x does not resolve any more
	assert.Equal(t, []string{"@tools"}, e.state("x").Waiting)
	assert.NotContains(t, e.logged(), "overlay")
	e.mod("g3")
	s, err := e.c.State(t.Context(), "x")
	require.ErrorContains(t, err, "overlay")
	assert.Empty(t, s.Waiting)
	assert.True(t, s.WaitingUnknown, "empty alone would say that nothing waits")
	assert.Nil(t, s.WaitingAt)
	assert.Contains(t, e.logged(), "overlay")
}

func mustRead(t testing.TB, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}
