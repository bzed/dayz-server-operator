// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const (
	quadletGenerator = "/usr/lib/systemd/user-generators/podman-user-generator"
	// unitWait is how long a test waits for something that takes at most a few seconds.
	unitWait = 30 * time.Second
	unitTick = 50 * time.Millisecond
	// minSystemd is the oldest systemd that dzo supports, see docs/installation.rst.
	minSystemd = 257
)

// The [Service] sections of the dummies. If the test is killed and removes nothing, each of them ends within
// ten minutes. Only the timer of "schedule" stays until the logout, and runs /bin/true. "WAIT.x" waits until the
// test opens the gate x, see dummy.open and waitGate.
const (
	plainService = "Type=exec\nExecStart=sleep infinity\nRuntimeMaxSec=300\n"
	// It never says that it is ready, like a server that hangs in its boot.
	bootingService = "Type=notify\nExecStart=sleep infinity\nTimeoutStartSec=300\n"
	slowService    = "Type=notify\nNotifyAccess=all\nExecStart=sh -c 'WAIT.boot; systemd-notify --ready; exec sleep infinity'\nTimeoutStartSec=300\nRuntimeMaxSec=300\n"
	// Like that of a server. startLimit ends it.
	brokenService = "Type=notify\nExecStart=false\nRestart=always\nRestartSec=60\n"
	startLimit    = "StartLimitIntervalSec=600\nStartLimitBurst=2\n"
	lazyService   = plainService + "ExecStop=WAIT.stop\n"
	// The oneshot that the server of lazyService waits for.
	firstService = "Type=oneshot\nExecStart=WAIT.first\nTimeoutStartSec=300\n"
)

// TestJobsWithRealSystemd runs the launcher, the runner, the watchdog and instance.Lifecycle against the
// systemd of the user, with dummy services in place of the servers. All units are named dzo-zztest<random>...
// or dzo-job@zztest<random>..., and their files are below $XDG_RUNTIME_DIR.
func TestJobsWithRealSystemd(t *testing.T) {
	s := newRealSystemd(t)
	tests := []struct {
		name string
		unit string // of the server
		down string // what Steps.Down of its jobs does
		run  func(d *dummy)
	}{
		{"killed in the countdown", plainService, "", testKilledInCountdown},
		{"killed after the stop", plainService, downHangs, testKilledAfterStop},
		{"unit stopped after the stop", plainService, downHangs, testWatchdogFinishes},
		{"terminated after the stop", plainService, downHangs, testTerminatedAfterStop},
		{"shutdown after the stop", plainService, downHangs, testShutdownAfterStop},
		{"killed in the boot", slowService, "", testKilledInTheBoot},
		{"dies every time", plainService, downCrashes, testDiesEveryTime},
		{"failed", brokenService, "", testFailed},
		{"start limit", plainService, "", testStartLimit},
		{"cancel", plainService, "", testCancel},
		{"shutdown", plainService, "", testShutdown},
		{"stop takes over", plainService, "", testTakeOver},
		{"stop in the boot", bootingService, "", testStopInTheBoot},
		{"states", lazyService, "", testStates},
		{"removed units", plainService, "", testRemovedUnits},
		{"schedule", plainService, "", testSchedule},
		{"quadlet", "", "", testQuadlet},
	}
	dummies := make([]*dummy, len(tests))
	for i, tt := range tests {
		dummies[i] = s.dummy(strings.ReplaceAll(tt.name, " ", "-"), tt.unit, tt.down)
	}
	s.load(dummies)
	// A group, so that the cleanup of s comes after all of them.
	t.Run("servers", func(t *testing.T) {
		for i, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				d := dummies[i]
				d.t = t
				t.Cleanup(d.report)
				tt.run(d)
			})
		}
	})
}

func testKilledInCountdown(d *dummy) {
	t := d.t
	d.start()
	const text = "50% off ${HOME} $HOME %h"
	id := d.launch(jobs.KindRestart, 5, func(r *jobs.Request) { r.Text = text })
	before := d.phase(jobs.PhaseAnnouncing, jobs.PhaseLocked)
	d.refuses(id)
	_, command, err := d.s.lc.UnitCommand(t.Context(), d.job)
	require.NoError(t, err)
	assert.Contains(t, command, " instance job "+d.name+" "+id+" --config "+d.config)
	assert.NotContains(t, command, "off")

	d.killJob()
	// Between two starts of the unit nothing runs, and it still is the lock.
	d.jobState("activating")
	d.refuses(id)
	_, err = d.s.launcher(d).Launch(t.Context(), jobs.Request{Instance: d.name, Kind: jobs.KindStart, Reason: jobs.ReasonManual})
	require.ErrorAs(t, err, new(*jobs.BusyError))

	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	assert.Equal(t, before.DownAt, rec.DownAt, "the players were told this time")
	assert.True(t, d.s.cfg(d).now().After(rec.DownAt))
	assert.Equal(t, 1, strings.Count(d.logged(), "going on with the restart"))
	assert.Contains(t, d.rcon(), "say -1 "+text)
	d.is("active", 2, 1)
	assert.Equal(t, []string{"restart done"}, d.history())
	entries, err := os.ReadDir(filepath.Join(d.s.store.Dir, "jobs", "requests"))
	require.NoError(t, err)
	for _, e := range entries {
		r, err := d.s.store.PeekRequest(strings.TrimSuffix(e.Name(), ".json"))
		assert.False(t, err == nil && r.Instance == d.name, "a refused request is left: %+v", r)
	}
}

func testKilledAfterStop(d *dummy) {
	t := d.t
	d.start()
	id := d.launch(jobs.KindRestart, 0, nil)
	d.hangs()
	d.is("inactive", 1, 1)
	d.killJob()
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.is("active", 2, 1)
	assert.Equal(t, []string{"restart done"}, d.history())
}

// testTerminatedAfterStop ends the process of the job with a signal that does not come from systemd.
func testTerminatedAfterStop(d *dummy) {
	t := d.t
	d.start()
	id := d.launch(jobs.KindRestart, 0, nil)
	d.hangs()
	d.signalJob(syscall.SIGTERM)
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	assert.Equal(t, 1, strings.Count(d.logged(), "going on with the restart"))
	assert.False(t, rec.Relaunched, "by systemd")
	d.is("active", 2, 1)
}

// testShutdownAfterStop ends the job as a shutdown does, while the server is down.
func testShutdownAfterStop(d *dummy) {
	t := d.t
	d.start()
	id := d.launch(jobs.KindRestart, 0, nil)
	d.hangs()
	d.systemctl("stop", d.job)
	d.jobGone()
	assert.Equal(t, jobs.PhaseDeploying, d.phase().Phase, "the job is not finished")
	assert.Zero(t, strings.Count(d.logged(), "going on with the restart"))
	w, alerts := d.watchdog()
	require.NoError(t, w.Check(t.Context(), d.name))
	assert.Len(t, *alerts, 1)
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.is("active", 2, 1)
}

// testKilledInTheBoot kills a job, and with it the systemctl that waits for the server.
func testKilledInTheBoot(d *dummy) {
	t := d.t
	id := d.launch(jobs.KindStart, 0, nil)
	d.phase(jobs.PhaseStarting)
	d.state("activating")
	d.killJob()
	d.logs("going on with the start", 1)
	d.logs(logStart, 2)
	d.is("activating", 1, 0) // the boot went on, and the new process waits for it too
	assert.Equal(t, jobs.PhaseStarting, d.phase().Phase)
	d.open("boot")
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.is("active", 1, 0)
}

// testWatchdogFinishes loses the unit of a job, as with a restart of the user manager.
func testWatchdogFinishes(d *dummy) {
	t := d.t
	d.start()
	id := d.launch(jobs.KindRestart, 0, nil)
	d.hangs()
	w, alerts := d.watchdog()
	require.NoError(t, w.Check(t.Context(), d.name))
	assert.Empty(t, *alerts, "the job lives")
	d.killJob()
	d.jobState("activating")
	require.NoError(t, w.Check(t.Context(), d.name))
	assert.Empty(t, *alerts, "systemd starts the job again")
	d.systemctl("stop", d.job)
	d.jobGone()
	d.is("inactive", 1, 1)

	require.NoError(t, w.Check(t.Context(), d.name))
	require.Len(t, *alerts, 1)
	assert.Contains(t, (*alerts)[0], "it was started again and goes on")
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	assert.True(t, rec.Relaunched)
	d.is("active", 2, 1)
	require.NoError(t, w.Check(t.Context(), d.name))
	assert.Len(t, *alerts, 1)
}

func testDiesEveryTime(d *dummy) {
	t := d.t
	id := d.launch(jobs.KindStart, 0, nil)
	d.jobGone() // systemd gives up
	assert.Equal(t, 4, strings.Count(d.logged(), "going on with the start"), "StartLimitBurst=5")
	assert.Equal(t, jobs.PhaseDeploying, d.phase().Phase)
	d.is("inactive", 0, 0)

	w, alerts := d.watchdog()
	require.NoError(t, w.Check(t.Context(), d.name))
	require.Len(t, *alerts, 1, "%v", *alerts)
	assert.Contains(t, (*alerts)[0], "it was started again and goes on")
	d.jobState("activating") // it died again; do not wait for all five
	d.systemctl("stop", d.job)
	d.jobGone()

	require.NoError(t, w.Check(t.Context(), d.name))
	require.Len(t, *alerts, 2)
	assert.Contains(t, (*alerts)[1], "now the server is started without it")
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseFailed, rec.Phase)
	d.state("active")
	d.is("active", 1, 0)
}

func testFailed(d *dummy) {
	t := d.t
	id := d.launch(jobs.KindStart, 0, nil)
	rec := d.ended(id) // also the unit is gone, so nothing can start it again
	assert.Equal(t, jobs.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "the start failed")
	assert.Equal(t, 1, strings.Count(d.logged(), "phase deploying"), "one process")
	d.is("activating", 1, 1) // systemd tries it again later
	assert.Equal(t, []string{"start failed"}, d.history())
}

// testStartLimit restarts a server more often than its unit allows after a crash.
func testStartLimit(d *dummy) {
	t := d.t
	// systemd forgets a stopped unit, and with it the counter, unless another one names it. For a server that is
	// default.target.
	d.systemctl("start", "dzo-"+d.name+"-ref.service")
	d.start()
	for i := range 3 {
		rec := d.ended(d.launch(jobs.KindRestart, 0, nil))
		require.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
		d.is("active", i+2, i+1)
	}
	// Without a job the limit is as before.
	d.systemctl("stop", d.unit)
	d.systemctl("start", d.unit)
	d.systemctl("stop", d.unit)
	require.Error(t, d.s.lc.Start(t.Context(), d.name))
	d.state("failed")
	// Which a job ends.
	rec := d.ended(d.launch(jobs.KindStart, 0, nil))
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.state("active")
}

func testCancel(d *dummy) {
	t := d.t
	d.start()
	l := d.s.launcher(d)
	_, err := l.Cancel(t.Context(), d.name, "", "bob")
	require.ErrorIs(t, err, jobs.ErrNoJob)
	id := d.launch(jobs.KindRestart, 5, nil)
	d.phase(jobs.PhaseLocked)
	_, err = l.Cancel(t.Context(), d.name, jobs.NewID(), "bob")
	require.ErrorIs(t, err, jobs.ErrStaleJob)
	rec, err := l.Cancel(t.Context(), d.name, id, "bob")
	require.NoError(t, err)
	assert.Equal(t, id, rec.ID)
	rec = d.ended(id)
	assert.Equal(t, jobs.PhaseCancelled, rec.Phase, rec.Error)
	assert.Equal(t, "bob", rec.EndedBy)
	assert.True(t, strings.HasSuffix(d.rcon(), "#unlock\n"), d.rcon())

	// While systemd is about to start the job again there is no process that could hear it.
	id = d.launch(jobs.KindRestart, 10, nil)
	d.phase(jobs.PhaseAnnouncing)
	d.killJob()
	d.jobState("activating")
	_, err = l.Cancel(t.Context(), d.name, id, "bob")
	require.NoError(t, err)
	rec = d.ended(id)
	assert.Equal(t, jobs.PhaseCancelled, rec.Phase, rec.Error)
	d.is("active", 1, 0)
	assert.Equal(t, []string{"restart cancelled", "restart cancelled"}, d.history())
}

// testShutdown stops the unit of the job, as a shutdown of the host does.
func testShutdown(d *dummy) {
	t := d.t
	d.start()
	id := d.launch(jobs.KindRestart, 5, nil)
	d.phase(jobs.PhaseLocked)
	d.systemctl("stop", d.job)
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseCancelled, rec.Phase, rec.Error)
	assert.Equal(t, "system shutdown", rec.EndedBy)
	assert.True(t, strings.HasSuffix(d.rcon(), "#unlock\n"), d.rcon())
	d.is("active", 1, 0)
}

func testTakeOver(d *dummy) {
	t := d.t
	d.start()
	restart := d.launch(jobs.KindRestart, 20, nil)
	d.phase(jobs.PhaseAnnouncing)
	stop := d.launch(jobs.KindStop, 3, func(r *jobs.Request) { r.Text = "disk" })
	rec := d.phase()
	assert.Equal(t, stop, rec.ID)
	assert.Equal(t, restart, rec.LaunchID)
	d.killJob() // the unit still has the id of the restart
	d.jobState("activating")
	busy, err := d.s.launcher(d).Busy(t.Context(), d.name)
	require.NoError(t, err)
	require.NotNil(t, busy)
	assert.Equal(t, stop, busy.Record.ID)
	rec = d.ended(stop)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.is("inactive", 1, 1)
	assert.Equal(t, []string{"stop done", "restart cancelled"}, d.history())

	// Now it is in maintenance: the drop-in skips each start.
	mark, found, err := d.s.store.Mark(d.name)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "disk", mark.Message)
	require.NoError(t, d.s.lc.Start(t.Context(), d.name), "a skipped start is no failure")
	require.NoError(t, d.s.lc.StartNoBlock(t.Context(), d.name))
	d.state("inactive")
	assert.Equal(t, "no", d.show(d.unit, "ConditionResult")["ConditionResult"])
	w, alerts := d.watchdog()
	require.NoError(t, w.Check(t.Context(), d.name))
	assert.Empty(t, *alerts)
	d.is("inactive", 1, 1) // no ExecStopPost

	rec = d.ended(d.launch(jobs.KindStart, 0, nil))
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.is("active", 2, 1)
	_, found, err = d.s.store.Mark(d.name)
	require.NoError(t, err)
	assert.False(t, found)
}

func testStopInTheBoot(d *dummy) {
	t := d.t
	d.launch(jobs.KindStart, 0, nil)
	d.phase(jobs.PhaseStarting)
	d.state("activating")
	running, err := d.s.lc.IsRunning(t.Context(), d.name)
	require.NoError(t, err)
	assert.True(t, running, "a server that boots is not down")
	rec := d.ended(d.launch(jobs.KindStop, 0, nil))
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	d.is("inactive", 1, 1)
	assert.Equal(t, []string{"stop done", "start cancelled"}, d.history())
}

func testStates(d *dummy) {
	t := d.t
	state, err := d.s.lc.State(t.Context(), d.name+"-none")
	require.NoError(t, err)
	assert.Equal(t, "inactive", state, "a unit that systemd does not know")
	d.state("inactive")

	// Its start waits for a oneshot, as after a boot for the network.
	require.NoError(t, d.s.lc.StartNoBlock(t.Context(), d.name))
	state, err = d.s.lc.State(t.Context(), d.name)
	require.NoError(t, err)
	assert.Equal(t, instance.StateQueued, state)
	id := d.launch(jobs.KindStart, 0, nil)
	d.logs(logState+instance.StateQueued, 1)
	d.open("first")
	rec := d.ended(id)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	assert.NotContains(t, d.logged(), logDown, "nothing is installed below a start")
	assert.Regexp(t, "^was already (running|starting)$", rec.Note)
	d.is("active", 1, 0)

	stopped := make(chan error, 1)
	go func() { stopped <- d.s.lc.Stop(t.Context(), d.name) }()
	d.state("deactivating")
	id = d.launch(jobs.KindStart, 0, nil)
	d.logs(logState+"deactivating", 1)
	assert.NotContains(t, d.logged(), logDown, "the server is still there")
	d.open("stop")
	rec = d.ended(id)
	require.NoError(t, <-stopped)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	assert.Empty(t, rec.Note, "it waits for the end of the stop")
	assert.Contains(t, d.logged(), logDown)
	d.is("active", 2, 1)
}

// testRemovedUnits disables units as dzo units sync does, after their files are gone.
func testRemovedUnits(d *dummy) {
	t := d.t
	old := "dzo-" + d.name + "-old"
	d.systemctl("start", old+".service", old+".timer")
	for _, ext := range []string{".service", ".timer"} {
		require.NoError(t, os.Remove(filepath.Join(d.s.unitDir, old+ext)))
	}
	require.NoError(t, d.s.lc.DaemonReload(t.Context()))
	state, err := d.s.lc.UnitState(t.Context(), old+".service")
	require.NoError(t, err)
	require.Equal(t, "active", state)
	require.NoError(t, d.s.lc.Disable(t.Context(), "dzo-"+d.name+"-none.service", old+".service", old+".timer"))
	for _, ext := range []string{".service", ".timer"} {
		state, err := d.s.lc.UnitState(t.Context(), old+ext)
		require.NoError(t, err)
		assert.Equal(t, "inactive", state, ext) // not failed
	}
}

// testSchedule reads the timer that dzo generates, see renamedUnits.
func testSchedule(d *dummy) {
	t := d.t
	lc := instance.Lifecycle{Command: filepath.Join(d.s.out, "renamed-units"), UserMode: true}

	next, err := lc.NextRestart(t.Context(), d.name+"-none")
	require.NoError(t, err)
	assert.Equal(t, instance.Schedule{Known: true}, next, "no timer, no schedule")
	next, err = lc.NextRestart(t.Context(), d.name)
	require.NoError(t, err)
	assert.False(t, next.Known, "a timer that does not run")
	d.systemctl("start", "dzo-"+d.name+"-restart.timer")
	next, err = lc.NextRestart(t.Context(), d.name)
	require.NoError(t, err)
	require.True(t, next.Known)
	assert.True(t, d.s.restart.Equal(next.Next), "want %s, got %s", d.s.restart, next.Next)
}

// testQuadlet looks whether systemd takes the drop-in for a unit that podman generates. Nothing is started.
func testQuadlet(d *dummy) {
	t := d.t
	if d.s.skipQuadlet != "" {
		t.Skip(d.s.skipQuadlet)
	}
	p := d.show(d.unit, "LoadState", "DropInPaths", "SourcePath")
	assert.Equal(t, "loaded", p["LoadState"])
	assert.Equal(t, units.MaintenanceDropIn(d.s.unitDir, d.name), p["DropInPaths"])
	assert.Contains(t, p["SourcePath"], d.name+".container")
}
