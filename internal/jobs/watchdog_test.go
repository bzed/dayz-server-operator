// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const lastBoot = "last boot"

// watched is a server x with a Watchdog, on the systemd of the launcher tests.
type watched struct {
	*fakeSystemd
	w         jobs.Watchdog
	state     string
	stateErr  error
	unlockErr error
	startErr  error
	putErr    error
	onUnlock  func()
	onState   func()
	onAlert   func()
	did       []string // unlock, put back, start
	alerts    []string
	logged    []string
}

func newWatched(t *testing.T, state string) *watched {
	t.Helper()
	f := &watched{fakeSystemd: newSystemd(t, newStore(t)), state: state}
	// Whoever needs the lock of the record must not wait for RCon or a notification.
	free := func() {
		unlock, err := f.store.Lock("x")
		require.NoError(t, err)
		unlock()
	}
	f.w = jobs.Watchdog{
		Store: f.store, Server: watchedServer{f}, Launcher: f.l, BootID: "boot", Now: f.clk.Now,
		Unlock: func(_ context.Context, name string) error {
			free()
			f.did = append(f.did, "unlock "+name)
			if f.onUnlock != nil {
				f.onUnlock()
			}
			return f.unlockErr
		},
		Alert: func(ctx context.Context, name, what string) {
			free()
			require.NoError(t, ctx.Err())
			f.alerts = append(f.alerts, name+": "+what)
			if f.onAlert != nil {
				f.onAlert()
			}
		},
		PutBack: func(_ context.Context, r jobs.Record) error {
			f.did = append(f.did, "put back "+r.Instance)
			return f.putErr
		},
		Log: func(format string, a ...any) { f.logged = append(f.logged, fmt.Sprintf(format, a...)) },
	}
	return f
}

type watchedServer struct{ f *watched }

func (s watchedServer) State(context.Context, string) (string, error) {
	if s.f.onState != nil {
		s.f.onState()
	}
	return s.f.state, s.f.stateErr
}

func (s watchedServer) StartNoBlock(_ context.Context, name string) error {
	marked := ""
	if _, found, _ := s.f.store.Mark(name); found {
		marked = ", but it is marked"
	}
	s.f.did = append(s.f.did, "start "+name+marked)
	return s.f.startErr
}

func (s watchedServer) Start(context.Context, string) error {
	assert.Fail(s.f.t, "the watchdog waits for a start")
	return nil
}

func (s watchedServer) Stop(context.Context, string) error {
	assert.Fail(s.f.t, "the watchdog waits for a stop")
	return nil
}

// The unit file limits the starts of a server that crashes. Nobody asked for this one.
func (s watchedServer) AckFailure(context.Context, string) error {
	assert.Fail(s.f.t, "the watchdog resets the start counter")
	return nil
}

func (f *watched) check() error {
	f.t.Helper()
	return f.w.Check(f.t.Context(), "x")
}

// has saves the record of a job of this boot.
func (f *watched) has(kind jobs.Kind, phase jobs.Phase, change func(r *jobs.Record)) jobs.Record {
	f.t.Helper()
	r := f.record(kind, phase)
	r.LaunchID, r.BootID, r.StartAfterReboot, r.Began = jobs.NewID(), "boot", true, at.Add(-time.Minute)
	if change != nil {
		change(&r)
	}
	require.NoError(f.t, f.store.Save(r))
	return r
}

func (f *watched) now() jobs.Record {
	f.t.Helper()
	r, _, err := f.store.Load("x")
	require.NoError(f.t, err)
	return r
}

func (f *watched) past() []jobs.Entry {
	f.t.Helper()
	h, err := f.store.History("x", 0)
	require.NoError(f.t, err)
	return h
}

func (f *watched) marked() bool {
	f.t.Helper()
	_, found, err := f.store.Mark("x")
	require.NoError(f.t, err)
	return found
}

func (f *watched) mark(boot string, start bool) {
	f.t.Helper()
	require.NoError(f.t, f.store.SetMark("x", jobs.Mark{Since: at, BootID: boot, StartAfterReboot: start}))
}

// launched is the request that systemd-run was started for, if any.
func (f *watched) launched() (r jobs.Request, ok bool) {
	f.t.Helper()
	r, err := f.store.PeekRequest(f.unitID())
	return r, err == nil
}

// The end of a stop of all servers that died, twice.
func TestWatchdogKeepsTheMark(t *testing.T) {
	for _, stays := range []bool{false, true} {
		f := newWatched(t, "inactive")
		require.NoError(t, f.store.SetMark("x", jobs.Mark{Since: at, By: "bob", BootID: lastBoot, StartAfterReboot: !stays}))
		f.has(jobs.KindStop, jobs.PhaseStopping, func(r *jobs.Record) {
			r.Relaunched, r.KeepMark, r.StartAfterReboot, r.Actor = true, true, stays, "anna"
		})
		require.NoError(t, f.check())
		m, _, err := f.store.Mark("x")
		require.NoError(t, err)
		assert.Equal(t, jobs.Mark{Since: at, By: "bob", BootID: "boot"}, jobs.Mark{Since: m.Since.UTC(), By: m.By, BootID: m.BootID, StartAfterReboot: m.StartAfterReboot})
	}
}

func TestWatchdog(t *testing.T) {
	type want struct {
		phase    jobs.Phase // of the record
		text     string     // in the error of the record and of the history
		alert    string     // in the one alert, "" for none
		did      []string
		relaunch bool // the job goes on
		launch   bool // of a start
		marked   bool
		err      string
	}
	unlock, start := []string{"unlock x"}, []string{"put back x", "start x"}
	again := func(r *jobs.Record) { r.Relaunched = true }
	rebooted := func(r *jobs.Record) { r.BootID = lastBoot }
	for _, tc := range []struct {
		name   string
		state  string
		kind   jobs.Kind // of the record, "" for none
		phase  jobs.Phase
		change func(r *jobs.Record)
		set    func(f *watched)
		want   want
	}{
		{name: "a job in the countdown", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseLocked,
			set: (*watched).unitUp, want: want{phase: jobs.PhaseLocked}},
		{name: "a job while the server is down", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying,
			set: (*watched).unitUp, want: want{phase: jobs.PhaseDeploying}},

		{name: "countdown", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseLocked,
			want: want{phase: jobs.PhaseInterrupted, text: "died in the phase locked", alert: "restart", did: unlock}},
		{name: "countdown of a stop", state: "active", kind: jobs.KindStop, phase: jobs.PhaseAnnouncing,
			want: want{phase: jobs.PhaseInterrupted, text: "died in the phase announcing", alert: "stop", did: unlock}},
		{name: "countdown, the unlock fails", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseKicked,
			set:  func(f *watched) { f.unlockErr = errBoom },
			want: want{phase: jobs.PhaseInterrupted, text: "may still be locked: boom", alert: "may still be locked: boom", did: unlock}},
		{name: "countdown, the server went down", state: "failed", kind: jobs.KindRestart, phase: jobs.PhaseLocked,
			want: want{phase: jobs.PhaseInterrupted, text: "the server is down", alert: "the server is down"}},
		// In the appliance the game goes on, locked, while its unit starts again.
		{name: "countdown, the server is still starting", state: "activating", kind: jobs.KindRestart, phase: jobs.PhaseLocked,
			want: want{phase: jobs.PhaseLocked}},
		{name: "countdown, the server is about to start", state: "queued", kind: jobs.KindRestart, phase: jobs.PhaseKicked,
			want: want{phase: jobs.PhaseKicked}},
		{name: "countdown, the server is stopping", state: "deactivating", kind: jobs.KindRestart, phase: jobs.PhaseLocked,
			want: want{phase: jobs.PhaseLocked}},
		{name: "countdown before a reboot", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseLocked, change: rebooted,
			want: want{phase: jobs.PhaseInterrupted, text: "died", alert: "died"}},
		{name: "countdown before a reboot, the server is starting", state: "activating", kind: jobs.KindRestart, phase: jobs.PhaseLocked, change: rebooted,
			want: want{phase: jobs.PhaseInterrupted, text: "died", alert: "died"}},
		{name: "the check of the configuration", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseChecking,
			want: want{phase: jobs.PhaseInterrupted, text: "died in the phase checking", alert: "restart"}},

		{name: "restart, server runs", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseStopping,
			want: want{phase: jobs.PhaseInterrupted, text: "died in the phase stopping", alert: "the server runs", did: unlock}},
		{name: "restart, server runs, the unlock fails", state: "active", kind: jobs.KindRestart, phase: jobs.PhaseStarting,
			change: func(r *jobs.Record) { r.StopFailed, r.Error = true, "the stop failed" }, set: func(f *watched) { f.unlockErr = errBoom },
			want: want{phase: jobs.PhaseInterrupted, text: "the stop failed; ", alert: "may still be locked: boom", did: unlock}},
		{name: "restart, server is starting", state: "activating", kind: jobs.KindRestart, phase: jobs.PhaseStarting,
			want: want{phase: jobs.PhaseStarting}},
		{name: "restart before a reboot, server is starting", state: "activating", kind: jobs.KindRestart, phase: jobs.PhaseStarting, change: rebooted,
			want: want{phase: jobs.PhaseInterrupted, text: "died", alert: "died"}},
		{name: "restart before a reboot, server is about to start", state: "queued", kind: jobs.KindRestart, phase: jobs.PhaseDeploying, change: rebooted,
			want: want{phase: jobs.PhaseDeploying}},
		{name: "restart, server is still stopping", state: "deactivating", kind: jobs.KindRestart, phase: jobs.PhaseStopping,
			want: want{phase: jobs.PhaseStopping}},
		{name: "restart, server down", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying,
			want: want{phase: jobs.PhaseDeploying, alert: "started again", relaunch: true}},
		{name: "start, server down", state: "failed", kind: jobs.KindStart, phase: jobs.PhaseStarting,
			want: want{phase: jobs.PhaseStarting, alert: "started again", relaunch: true}},
		{name: "restart, server down, the job cannot start", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying,
			set:  func(f *watched) { f.put("fail", "no space") },
			want: want{phase: jobs.PhaseDeploying, alert: "no space", relaunch: true, err: "no space"}},
		{name: "restart, server down, the job starts late", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying,
			set:  func(f *watched) { f.put("late", "") },
			want: want{phase: jobs.PhaseDeploying, alert: "started again and goes on", relaunch: true}},
		{name: "restart, server down, for the second time", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying, change: again,
			want: want{phase: jobs.PhaseFailed, text: "died in the phase deploying", alert: "the server is started without it", did: start}},
		{name: "the same with a mark", state: "inactive", kind: jobs.KindStart, phase: jobs.PhaseDeploying, change: again,
			set:  func(f *watched) { f.mark("boot", true) },
			want: want{phase: jobs.PhaseFailed, text: "died in the phase deploying", alert: "died", did: start}},
		{name: "the same, and no start", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying, change: again,
			set:  func(f *watched) { f.startErr = errBoom },
			want: want{phase: jobs.PhaseFailed, text: "boom", alert: "boom", did: start}},
		{name: "the same after the switch of the unit", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseStarting,
			change: func(r *jobs.Record) { again(r); r.Points = []string{"snapshot", jobs.PointUnits} },
			want:   want{phase: jobs.PhaseFailed, text: "died", alert: "the server is started without it", did: start[1:]}},
		{name: "the same, and the unit cannot be put back", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying, change: again,
			set:  func(f *watched) { f.putErr = errBoom },
			want: want{phase: jobs.PhaseFailed, text: "the server stays down", alert: "could not be put back: boom", did: start[:1]}},

		{name: "stop, server runs", state: "active", kind: jobs.KindStop, phase: jobs.PhaseStopping,
			want: want{phase: jobs.PhaseStopping, alert: "started again", relaunch: true}},
		{name: "stop, server down", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping,
			want: want{phase: jobs.PhaseStopping, alert: "started again", relaunch: true}},
		{name: "stop, server runs, for the second time", state: "active", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: again,
			want: want{phase: jobs.PhaseFailed, text: "was not stopped", alert: "was not stopped", did: unlock}},
		{name: "stop, server down, for the second time", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: again,
			want: want{phase: jobs.PhaseFailed, text: "in maintenance", alert: "in maintenance", marked: true}},
		{name: "stop, another boot, server runs", state: "active", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: rebooted,
			set:  func(f *watched) { f.mark(lastBoot, true) },
			want: want{phase: jobs.PhaseInterrupted, text: "restarted", alert: "restarted"}},
		{name: "stop, another boot, server is starting", state: "activating", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: rebooted,
			want: want{phase: jobs.PhaseInterrupted, text: "restarted", alert: "restarted"}},
		{name: "stop, another boot, server down", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: rebooted,
			want: want{phase: jobs.PhaseInterrupted, text: "restarted", alert: "restarted", launch: true, marked: true}},
		{name: "stop, another boot, server is about to start", state: "queued", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: rebooted,
			want: want{phase: jobs.PhaseStopping}},
		{name: "stop, another boot, server down, no launch", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping, change: rebooted,
			set:  func(f *watched) { f.put("fail", "no space") },
			want: want{phase: jobs.PhaseInterrupted, text: "restarted", alert: "restarted", marked: true, err: "no space"}},
		{name: "stop, another boot, to stay down", state: "active", kind: jobs.KindStop, phase: jobs.PhaseStopping,
			change: func(r *jobs.Record) { r.BootID, r.StartAfterReboot = lastBoot, false },
			want:   want{phase: jobs.PhaseStopping, alert: "started again", relaunch: true}},
		{name: "stop of all, another boot, server down", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping,
			change: func(r *jobs.Record) { rebooted(r); r.KeepMark = true }, set: func(f *watched) { f.mark(lastBoot, true) },
			want: want{phase: jobs.PhaseInterrupted, text: "restarted", alert: "restarted", launch: true, marked: true}},
		{name: "stop of all, another boot, the server was to stay down", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping,
			change: func(r *jobs.Record) { rebooted(r); r.KeepMark = true }, set: func(f *watched) { f.mark(lastBoot, false) },
			want: want{phase: jobs.PhaseStopping, alert: "started again", relaunch: true, marked: true}},
		{name: "stop of all, another boot, the server was to stay down, for the second time", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseStopping,
			change: func(r *jobs.Record) { rebooted(r); again(r); r.KeepMark = true }, set: func(f *watched) { f.mark(lastBoot, false) },
			want: want{phase: jobs.PhaseFailed, text: "in maintenance", alert: "in maintenance", marked: true}},

		{name: "mark, server runs", state: "active", kind: jobs.KindStop, phase: jobs.PhaseDone,
			set: func(f *watched) { f.mark("boot", true) }, want: want{phase: jobs.PhaseDone}},
		{name: "mark, server runs, no record", state: "active",
			set: func(f *watched) { f.mark(lastBoot, false) }},
		{name: "mark, server runs, job", state: "active", kind: jobs.KindStop, phase: jobs.PhaseDone,
			set: func(f *watched) { f.mark("boot", true); f.unitUp() }, want: want{phase: jobs.PhaseDone, marked: true}},
		{name: "mark, server is stopping", state: "deactivating",
			set: func(f *watched) { f.mark("boot", true) }, want: want{marked: true}},
		{name: "mark of another boot", state: "inactive", kind: jobs.KindStop, phase: jobs.PhaseDone, change: rebooted,
			set: func(f *watched) { f.mark(lastBoot, true) }, want: want{phase: jobs.PhaseDone, launch: true, marked: true}},
		{name: "mark of another boot, server is about to start", state: "queued",
			set: func(f *watched) { f.mark(lastBoot, true) }, want: want{marked: true}},
		{name: "mark of another boot, job", state: "inactive",
			set: func(f *watched) { f.mark(lastBoot, true); f.unitUp() }, want: want{marked: true}},
		{name: "mark of another boot, the start failed already", state: "inactive", kind: jobs.KindStart, phase: jobs.PhaseFailed,
			change: func(r *jobs.Record) { r.Reason = jobs.ReasonReboot },
			set:    func(f *watched) { f.mark(lastBoot, true) }, want: want{phase: jobs.PhaseFailed, marked: true}},
		{name: "mark of another boot, the start failed in the last boot", state: "inactive", kind: jobs.KindStart, phase: jobs.PhaseFailed,
			change: func(r *jobs.Record) { r.Reason, r.BootID = jobs.ReasonReboot, lastBoot },
			set:    func(f *watched) { f.mark(lastBoot, true) }, want: want{phase: jobs.PhaseFailed, launch: true, marked: true}},
		{name: "mark of another boot, no launch", state: "inactive",
			set: func(f *watched) { f.mark(lastBoot, true); f.put("fail", "no space") }, want: want{marked: true, err: "no space"}},
		{name: "mark of another boot, to stay down", state: "inactive",
			set: func(f *watched) { f.mark(lastBoot, false) }, want: want{marked: true}},
		{name: "mark of this boot", state: "inactive",
			set: func(f *watched) { f.mark("boot", true) }, want: want{marked: true}},
		{name: "mark of an unknown boot", state: "inactive",
			set: func(f *watched) { f.mark("", true) }, want: want{marked: true}},

		{name: "server down, no mark, no record", state: "inactive"},
		{name: "server down after a job", state: "failed", kind: jobs.KindRestart, phase: jobs.PhaseFailed, want: want{phase: jobs.PhaseFailed}},

		{name: "the state of the server is unknown", kind: jobs.KindRestart, phase: jobs.PhaseLocked,
			set: func(f *watched) { f.stateErr = errBoom }, want: want{phase: jobs.PhaseLocked, err: "boom"}},
		{name: "the state of a marked server is unknown",
			set: func(f *watched) { f.stateErr = errBoom; f.mark(lastBoot, true) }, want: want{marked: true, err: "boom"}},
		{name: "the state of the job is unknown", state: "inactive", kind: jobs.KindRestart, phase: jobs.PhaseDeploying,
			set: func(f *watched) { f.put("broken", "") }, want: want{phase: jobs.PhaseDeploying, err: "bus"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatched(t, tc.state)
			var before jobs.Record
			if tc.kind != "" {
				before = f.has(tc.kind, tc.phase, tc.change)
			}
			if tc.set != nil {
				tc.set(f)
			}
			err := f.check()
			if tc.want.err != "" {
				require.ErrorContains(t, err, tc.want.err)
			} else {
				require.NoError(t, err)
			}
			r := f.now()
			assert.Equal(t, before.ID, r.ID)
			assert.Equal(t, tc.want.phase, r.Phase)
			assert.Equal(t, tc.want.did, f.did)
			assert.Equal(t, tc.want.marked, f.marked())
			if tc.want.alert == "" {
				assert.Empty(t, f.alerts)
			} else if assert.Len(t, f.alerts, 1) {
				assert.Contains(t, f.alerts[0], "x: the "+string(tc.kind))
				assert.Contains(t, f.alerts[0], tc.want.alert)
			}
			if tc.phase != tc.want.phase {
				assert.Contains(t, r.Error, tc.want.text)
				assert.Equal(t, at, r.Updated)
				h := f.past()
				require.Len(t, h, 1)
				assert.Equal(t, r.ID, h[0].ID)
				assert.Equal(t, tc.want.phase, h[0].Result)
				assert.Equal(t, r.Error, h[0].Error)
				assert.Equal(t, 60, h[0].Seconds)
			} else {
				assert.Empty(t, f.past())
			}
			assert.Equal(t, before.Relaunched || tc.want.relaunch, r.Relaunched)
			req, launched := f.launched()
			assert.Equal(t, tc.want.launch, launched)
			switch {
			case launched:
				assert.Equal(t, jobs.KindStart, req.Kind)
				assert.Equal(t, jobs.ReasonReboot, req.Reason)
				assert.True(t, req.Stagger)
			case tc.want.relaunch && tc.want.err == "":
				assert.Equal(t, before.LaunchID, f.unitID())
			case tc.want.err == "":
				assert.Empty(t, f.lines("runs"))
			}

			// The next run has nothing new to say.
			f.did, f.logged = nil, nil
			alerts := len(f.alerts)
			if tc.want.err == "" {
				require.NoError(t, f.check())
				assert.Len(t, f.alerts, alerts)
				assert.Empty(t, f.did)
			}
		})
	}
}

func TestWatchdogIsQuiet(t *testing.T) {
	f := newWatched(t, "active")
	require.NoError(t, f.check())
	assert.NoDirExists(t, f.store.Dir, "it creates nothing")
	f.has(jobs.KindRestart, jobs.PhaseDone, nil)
	require.NoError(t, f.check())
	f.has(jobs.KindRestart, jobs.PhaseLocked, nil)
	assert.Empty(t, f.lines("ctl-args"), "nor does it ask systemd without a reason")
	f.unitUp()
	require.NoError(t, f.check())
	assert.Empty(t, f.logged)
	require.Error(t, f.w.Check(t.Context(), "../x"))
}

// A job may go on, end or be replaced after the first look at its record.
func TestWatchdogReadsTheRecordAgainUnderTheLock(t *testing.T) {
	for name, meanwhile := range map[string]func(f *watched, r jobs.Record){
		"it ended": func(f *watched, r jobs.Record) {
			r.Phase = jobs.PhaseDone
			require.NoError(f.t, f.store.Save(r))
		},
		"another one began": func(f *watched, _ jobs.Record) { f.running(jobs.KindRestart, jobs.PhaseLocked) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newWatched(t, "active")
			r := f.has(jobs.KindRestart, jobs.PhaseLocked, nil)
			unlock, err := f.store.Lock("x")
			require.NoError(t, err)
			ended := make(chan error, 1)
			go func() { ended <- f.check() }()
			require.Eventually(t, func() bool {
				_, err := os.Stat(filepath.Join(f.dir, "ctl-args"))
				return err == nil
			}, 10*time.Second, time.Millisecond, "the first look has found a dead job")
			meanwhile(f, r)
			now := f.now()
			unlock()
			require.NoError(t, <-ended)
			assert.Equal(t, now, f.now())
			assert.Empty(t, f.did)
			assert.Empty(t, f.alerts)
			assert.Empty(t, f.past())
		})
		t.Run(name+" during the unlock", func(t *testing.T) {
			f := newWatched(t, "active")
			r := f.has(jobs.KindRestart, jobs.PhaseLocked, nil)
			var now jobs.Record
			f.onUnlock = func() { meanwhile(f, r); now = f.now() }
			require.NoError(t, f.check())
			assert.Equal(t, now, f.now())
			assert.Empty(t, f.alerts)
			assert.Empty(t, f.past())
		})
	}
	t.Run("the server went down during the unlock", func(t *testing.T) {
		f := newWatched(t, "active")
		f.has(jobs.KindRestart, jobs.PhaseStopping, nil)
		f.onUnlock = func() { f.state = "inactive" }
		require.NoError(t, f.check())
		assert.Equal(t, jobs.PhaseStopping, f.now().Phase)
		assert.True(t, f.now().Relaunched)
	})
}

func TestWatchdogLeavesARecordItCannotUse(t *testing.T) {
	for name, content := range map[string]string{
		"no phase":      `{"id":"0123456789abcdef","kind":"restart"}`,
		"unknown phase": `{"id":"0123456789abcdef","kind":"restart","phase":"dancing"}`,
		"unknown kind":  `{"id":"0123456789abcdef","kind":"dance","phase":"locked"}`,
		"broken":        `{`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newWatched(t, "active")
			f.mark("boot", true)
			file := filepath.Join(f.store.Dir, "jobs", "x.json")
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
			require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
			require.NoError(t, f.check())
			require.Len(t, f.logged, 1)
			assert.Contains(t, f.logged[0], "record")
			b, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Equal(t, content, string(b))
			assert.True(t, f.marked())
			assert.Empty(t, f.did)
			assert.Empty(t, f.alerts)
		})
	}
	t.Run("broken mark", func(t *testing.T) {
		f := newWatched(t, "active")
		f.mark("boot", true)
		require.NoError(t, os.WriteFile(f.store.MarkPath("x"), []byte("{"), 0o600))
		require.NoError(t, f.check())
		assert.Len(t, f.logged, 1)
		assert.FileExists(t, f.store.MarkPath("x"))
	})
}

func TestWatchdogRemovesOldRequests(t *testing.T) {
	f := newWatched(t, "active")
	put := func(id, content string, age time.Duration) string {
		file := filepath.Join(f.store.Dir, "jobs", "requests", id+".json")
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
		require.NoError(t, os.Chtimes(file, at.Add(-age), at.Add(-age)))
		return file
	}
	request := func(name string) string {
		b, err := json.Marshal(jobs.Request{Instance: name, Kind: jobs.KindStop})
		require.NoError(t, err)
		return string(b)
	}
	old := put(jobs.NewID(), request("x"), 61*time.Minute)
	broken := put(".tmp-0123", `{"inst`, 61*time.Minute)
	young := put(jobs.NewID(), request("x"), 59*time.Minute)
	other := put(jobs.NewID(), request("y"), 61*time.Minute)

	// A job that could not save its record still needs the request.
	f.unitUp()
	require.NoError(t, f.check())
	assert.FileExists(t, old)
	f.unitDown()
	require.NoError(t, f.check())
	assert.NoFileExists(t, old)
	assert.NoFileExists(t, broken)
	assert.FileExists(t, young)
	assert.FileExists(t, other, "the check of y removes it")

	names, err := f.store.Names()
	require.NoError(t, err)
	assert.Equal(t, []string{"x", "y"}, names)

	old = put(jobs.NewID(), request("x"), 61*time.Minute)
	require.NoError(t, os.WriteFile(filepath.Join(f.store.Dir, "jobs", "x.json"), []byte("{"), 0o600))
	require.NoError(t, f.check())
	assert.NoFileExists(t, old, "also beside a record that is not usable")
}

func TestStoreNames(t *testing.T) {
	s := newStore(t)
	names, err := s.Names()
	require.NoError(t, err)
	assert.Empty(t, names)
	for _, name := range []string{"b", "x.json"} {
		require.NoError(t, s.Save(jobs.Record{Request: jobs.Request{Instance: name}}))
		require.NoError(t, s.PutControl(name, jobs.Control{}))
	}
	require.NoError(t, s.SetMark("b", jobs.Mark{}))
	require.NoError(t, s.SetMark("a", jobs.Mark{}))
	require.NoError(t, os.WriteFile(filepath.Join(s.Dir, "jobs", ".tmp-1.json"), nil, 0o600))
	names, err = s.Names()
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "x.json"}, names)
}

// The record cannot say that its job is dead, so for a while every run finds it again.
func TestWatchdogWithAFullDisk(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for _, tc := range []struct {
		name  string
		state string
		phase jobs.Phase
		did   []string
	}{
		{"server down", "inactive", jobs.PhaseDeploying, []string{"put back x", "start x"}},
		{"server locked", "active", jobs.PhaseLocked, []string{"unlock x"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWatched(t, tc.state)
			f.has(jobs.KindRestart, tc.phase, func(r *jobs.Record) { r.Updated = at })
			unlock, err := f.store.Lock("x") // the lock file is there
			require.NoError(t, err)
			unlock()
			readOnly(t, f.store)
			for minute := range 10 {
				f.did = nil
				require.Error(t, f.check())
				if minute <= 5 {
					assert.Equal(t, tc.did, f.did, "minute %d: a full disk keeps no server down or locked", minute)
				} else {
					assert.Empty(t, f.did, "minute %d: somebody may have stopped or locked it since", minute)
				}
				f.clk.Sleep(t.Context(), time.Minute)
			}
			assert.Empty(t, f.lines("runs"), "a job that nobody could count would be started again for ever")
			require.NotEmpty(t, f.alerts)
			assert.LessOrEqual(t, len(f.alerts), 2, "not every minute")
			assert.Contains(t, f.alerts[0], "cannot be saved: the host has an error: permission denied")
			assert.NotContains(t, f.alerts[0], "safefs")
		})
	}
	t.Run("the server takes its time to start", func(t *testing.T) {
		f := newWatched(t, "inactive")
		f.has(jobs.KindRestart, jobs.PhaseDeploying, func(r *jobs.Record) { r.Updated = at })
		unlock, err := f.store.Lock("x")
		require.NoError(t, err)
		unlock()
		readOnly(t, f.store)
		for range 10 {
			require.Error(t, f.check())
			f.state = "activating"
			f.clk.Sleep(t.Context(), time.Minute)
		}
		assert.Equal(t, []string{"put back x", "start x"}, f.did)
		assert.NotEmpty(t, f.alerts)
		assert.LessOrEqual(t, len(f.alerts), 2)
	})
	t.Run("a stop", func(t *testing.T) {
		f := newWatched(t, "inactive")
		f.has(jobs.KindStop, jobs.PhaseStopping, func(r *jobs.Record) { r.Updated = at })
		unlock, err := f.store.Lock("x")
		require.NoError(t, err)
		unlock()
		readOnly(t, f.store)
		require.Error(t, f.check())
		assert.Empty(t, f.did)
	})
}

// The start after a stop that a reboot cut off must not get lost, and must not end a newer maintenance.
func TestWatchdogStartAfterACutOffStop(t *testing.T) {
	stopped := func(t *testing.T) *watched {
		t.Helper()
		f := newWatched(t, "inactive")
		f.has(jobs.KindStop, jobs.PhaseStopping, func(r *jobs.Record) { r.BootID = lastBoot })
		return f
	}
	t.Run("the alert comes last", func(t *testing.T) {
		f := stopped(t)
		f.onAlert = func() {
			_, launched := f.launched()
			assert.True(t, launched, "it may take ten seconds")
		}
		require.NoError(t, f.check())
		require.Len(t, f.alerts, 1)
	})
	t.Run("the next run tries again", func(t *testing.T) {
		f := stopped(t)
		f.put("fail", "no space")
		require.ErrorContains(t, f.check(), "no space")
		require.Len(t, f.alerts, 1)
		assert.Contains(t, f.alerts[0], "no space")
		require.NoError(t, os.Remove(filepath.Join(f.dir, "fail")))
		require.NoError(t, f.check())
		_, launched := f.launched()
		assert.True(t, launched)
		assert.Len(t, f.alerts, 1)
	})
	t.Run("a stop came in between", func(t *testing.T) {
		f := stopped(t)
		f.onState = func() {
			if r := f.now(); r.Final() {
				f.mark("boot", true)
			}
		}
		require.NoError(t, f.check())
		assert.Empty(t, f.lines("runs"))
		m, _, err := f.store.Mark("x")
		require.NoError(t, err)
		assert.Equal(t, "boot", m.BootID)
	})
}

func TestWatchdogRelaunchMeetsAnotherJob(t *testing.T) {
	f := newWatched(t, "inactive")
	f.has(jobs.KindRestart, jobs.PhaseDeploying, nil)
	f.put("other", jobs.NewID())
	require.NoError(t, f.check())
	assert.Empty(t, f.alerts, "that job ends the dead one")
}

func TestWatchdogDoesNotWaitForAStuckLock(t *testing.T) {
	f := newWatched(t, "active")
	f.has(jobs.KindRestart, jobs.PhaseLocked, nil)
	unlock, err := f.store.Lock("x")
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, f.w.Check(ctx, "x"), context.DeadlineExceeded)
	assert.Equal(t, jobs.PhaseLocked, f.now().Phase)
}

// A shutdown of the host, or something else, ended the job while the server was down.
func TestWatchdogAndRunner(t *testing.T) {
	t.Run("a stop goes on", func(t *testing.T) {
		f := newWatched(t, "inactive")
		b := newBenchIn(t, f.store, "x")
		b.setState("inactive")
		r := f.has(jobs.KindStop, jobs.PhaseStopping, nil)
		f.serve(b)
		require.NoError(t, f.check())
		require.Eventually(t, func() bool { return f.now().Phase == jobs.PhaseDone }, 10*time.Second, time.Millisecond)
		assert.Equal(t, r.ID, f.now().ID)
		assert.True(t, f.marked())
	})
	t.Run("the start after a reboot takes the mark along", func(t *testing.T) {
		f := newWatched(t, "inactive")
		b := newBenchIn(t, f.store, "x")
		b.setState("inactive")
		f.mark(lastBoot, true)
		f.serve(b)
		require.NoError(t, f.check())
		require.Eventually(t, func() bool { return f.now().Phase == jobs.PhaseDone }, 10*time.Second, time.Millisecond)
		assert.False(t, f.marked())
		assert.Equal(t, jobs.ReasonReboot, f.now().Reason)
	})
}

func TestWatchdogBeginsOnce(t *testing.T) {
	s := newStore(t)
	unlock, ok, err := s.LockWatchdog()
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = s.LockWatchdog()
	require.NoError(t, err)
	assert.False(t, ok)
	unlock()
	unlock, ok, err = s.LockWatchdog()
	require.NoError(t, err)
	require.True(t, ok)
	unlock()
}

func TestUnlockSaysWhatFailed(t *testing.T) {
	b := newBench(t)
	require.NoError(t, jobs.Unlock(t.Context(), b.dial))
	assert.Equal(t, "#unlock", b.said())
	b.cmdErr["#unlock"] = errBoom
	require.ErrorIs(t, jobs.Unlock(t.Context(), b.dial), errBoom)
}
