// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// fakeSystemd is a systemd-run and a systemctl that know one unit: it is there while the directory
// "unit" exists. A file "fail" makes systemd-run fail with its content, "broken" makes systemctl fail.
// With "late" the unit starts although systemd-run fails, with "other" it is that of the job whose id the file has.
type fakeSystemd struct {
	t     *testing.T
	dir   string
	store jobs.Store
	clk   *fakeClock
	l     jobs.Launcher

	mu    sync.Mutex
	sleep []func() // what happens in the next sleeps of the launcher
}

// The lock is needed: when two processes make a directory at the same time, the mkdir of the Rust coreutils (Ubuntu
// 26.04) can succeed for both.
const systemdRunScript = `#!/bin/sh
printf '%s\n' "$@" > DIR/args
echo run >> DIR/runs
if [ -e DIR/fail ]; then cat DIR/fail >&2; exit 1; fi
exec 9> DIR/lock
flock 9
if [ -d DIR/unit ]; then echo "Unit was already loaded." >&2; exit 1; fi
mkdir DIR/unit
while [ "$1" != job ]; do shift; done
id=$3
[ -e DIR/other ] && id=$(cat DIR/other)
echo "$id" > DIR/unit/id.new
mv DIR/unit/id.new DIR/unit/id
if [ -e DIR/late ] || [ -e DIR/other ]; then echo "Job timed out" >&2; exit 1; fi
`

const systemctlScript = `#!/bin/sh
printf '%s\n' "$@" > DIR/ctl-args
if [ -e DIR/broken ]; then echo "Failed to connect to bus" >&2; exit 1; fi
state=inactive
if [ -d DIR/unit ]; then state=activating; fi
printf 'Id=dzo-job@x.service\nLoadState=loaded\nActiveState=%s\n' "$state"
if [ -e DIR/unit/id ]; then
	echo "ExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo instance job x $(cat DIR/unit/id) --config /c ; ignore_errors=no ; pid=0 }"
fi
`

func newSystemd(t *testing.T, s jobs.Store) *fakeSystemd {
	t.Helper()
	f := &fakeSystemd{t: t, dir: t.TempDir(), store: s, clk: &fakeClock{t: at}}
	script := func(name, text string) string {
		p := filepath.Join(f.dir, name)
		require.NoError(t, os.WriteFile(p, []byte(strings.ReplaceAll(text, "DIR", f.dir)), 0o755))
		return p
	}
	f.l = jobs.Launcher{
		Store: s, LC: instance.Lifecycle{Command: script("systemctl", systemctlScript), UserMode: true},
		SystemdRun: script("systemd-run", systemdRunScript), Bin: "/usr/bin/dzo", Now: f.clk.Now,
		Sleep: func(ctx context.Context, d time.Duration) {
			f.mu.Lock()
			var next func()
			if len(f.sleep) > 0 {
				next, f.sleep = f.sleep[0], f.sleep[1:]
			}
			f.mu.Unlock()
			if next != nil {
				next()
			}
			f.clk.Sleep(ctx, d)
		},
	}
	return f
}

func (f *fakeSystemd) put(name, text string) {
	require.NoError(f.t, os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0o600))
}

func (f *fakeSystemd) lines(name string) []string {
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	require.NoError(f.t, err)
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

func (f *fakeSystemd) unitUp() {
	require.NoError(f.t, os.MkdirAll(filepath.Join(f.dir, "unit"), 0o750))
}
func (f *fakeSystemd) unitDown() { require.NoError(f.t, os.RemoveAll(filepath.Join(f.dir, "unit"))) }

// unitID is the id on the command line of the unit.
func (f *fakeSystemd) unitID() string {
	if l := f.lines("unit/id"); len(l) == 1 {
		return l[0]
	}
	return ""
}

// running is a job of the unit in a phase.
func (f *fakeSystemd) running(kind jobs.Kind, phase jobs.Phase) jobs.Record {
	r := f.record(kind, phase)
	f.unitUp()
	f.put("unit/id", r.ID)
	return r
}

// record is the record of a job without a unit.
func (f *fakeSystemd) record(kind jobs.Kind, phase jobs.Phase) jobs.Record {
	r := jobs.Record{Request: ask(kind), Phase: phase}
	r.ID = jobs.NewID()
	r.Actor = ""
	r.Reason = jobs.ReasonScheduled
	require.NoError(f.t, f.store.Save(r))
	return r
}

// became makes the record that of the request, as after a takeover.
func (f *fakeSystemd) became(r jobs.Request, phase jobs.Phase) {
	require.NoError(f.t, f.store.Save(jobs.Record{Request: r, Phase: phase, LaunchID: f.unitID()}))
}

func (f *fakeSystemd) requests() []os.DirEntry {
	e, err := os.ReadDir(filepath.Join(f.store.Dir, "jobs", "requests"))
	if !errors.Is(err, os.ErrNotExist) {
		require.NoError(f.t, err)
	}
	return e
}

func (f *fakeSystemd) noControl() {
	f.t.Helper()
	assert.NoFileExists(f.t, filepath.Join(f.store.Dir, "jobs", "x.control"))
}

func ask(kind jobs.Kind) jobs.Request {
	return jobs.Request{
		Instance: "x", Kind: kind, Reason: jobs.ReasonManual, Actor: "anna",
		Timeline: jobs.Timeline{Minutes: 4, Lock: 2, Kick: 1},
	}
}

func TestLaunchArguments(t *testing.T) {
	f := newSystemd(t, newStore(t))
	want := func(id string, more ...string) []string {
		return append([]string{
			"--user", "--quiet", "--collect", "--expand-environment=no", "--unit=dzo-job@x.service", "-p", "Type=exec", "-p", "Restart=on-failure",
			"-p", "RestartPreventExitStatus=1", "-p", "RestartSec=2", "-p", "StartLimitIntervalSec=600",
			"-p", "StartLimitBurst=5", "-p", "KillMode=mixed", "-p", "TimeoutStopSec=90",
			"--setenv=" + instance.ServicePathEnv, "--", "/usr/bin/dzo", "instance", "job", "x", id,
		}, more...)
	}
	id, err := f.l.Launch(t.Context(), ask(jobs.KindRestart))
	require.NoError(t, err)
	assert.Regexp(t, "^[0-9a-f]{16}$", id)
	assert.Equal(t, want(id), f.lines("args"))
	r, err := f.store.PeekRequest(id)
	require.NoError(t, err)
	assert.Equal(t, id, r.ID)
	assert.True(t, at.Equal(r.Created))

	f.unitDown()
	f.l.ConfigPath = "/etc/dzo/config.yaml"
	id, err = f.l.Launch(t.Context(), ask(jobs.KindRestart))
	require.NoError(t, err)
	assert.Equal(t, want(id), f.lines("args"), "the default is not passed")

	f.unitDown()
	t.Chdir(f.dir)
	f.l.ConfigPath = "my.yaml"
	id, err = f.l.Launch(t.Context(), ask(jobs.KindRestart))
	require.NoError(t, err)
	assert.Equal(t, want(id, "--config", filepath.Join(f.dir, "my.yaml")), f.lines("args"), "the unit has another working directory")
}

func TestTextNeverReachesTheCommandLine(t *testing.T) {
	f := newSystemd(t, newStore(t))
	r := ask(jobs.KindRestart)
	r.Text = `${HOME} %n <b>"`
	id, err := f.l.Launch(t.Context(), r)
	require.NoError(t, err)
	for _, part := range []string{"HOME", "%n", "<b>"} {
		assert.NotContains(t, strings.Join(f.lines("args"), "\n"), part)
	}
	saved, err := f.store.PeekRequest(id)
	require.NoError(t, err)
	assert.Equal(t, r.Text, saved.Text)
	fi, err := os.Stat(filepath.Join(f.store.Dir, "jobs", "requests", id+".json"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestLaunchRefusesABadRequest(t *testing.T) {
	f := newSystemd(t, newStore(t))
	for _, change := range []func(r *jobs.Request){
		func(r *jobs.Request) { r.Lock = 9 },
		func(r *jobs.Request) { r.Text = "a\nb" },
		func(r *jobs.Request) { r.Kind = "reboot" },
		func(r *jobs.Request) { r.Instance = "../x" },
		func(r *jobs.Request) { r.Instance = "-x" },
	} {
		r := ask(jobs.KindRestart)
		change(&r)
		_, err := f.l.Launch(t.Context(), r)
		require.Error(t, err)
	}
	assert.Empty(t, f.lines("runs"))
	assert.Empty(t, f.requests())
}

func TestSecondLaunchIsBusy(t *testing.T) {
	f := newSystemd(t, newStore(t))
	running := f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	_, err := f.l.Launch(t.Context(), ask(jobs.KindRestart))
	var busy *jobs.BusyError
	require.ErrorAs(t, err, &busy)
	assert.Equal(t, running.ID, busy.Record.ID)
	assert.Equal(t, "a restart of x is running (announcing, scheduled)", err.Error())
	assert.Equal(t, []string{"--user", "show", "dzo-job@x.service"}, append(f.lines("ctl-args")[:2:2], f.lines("ctl-args")[5]))
	assert.Empty(t, f.requests())
	f.noControl()

	busy.Record.Actor, busy.Record.Reason = "anna", jobs.ReasonManual
	assert.Equal(t, "a restart of x is running (announcing, manual by anna)", busy.Error())
}

func TestLaunchFailureIsNotBusy(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStop} {
		f := newSystemd(t, newStore(t))
		f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
		f.unitDown() // the record of a dead job is no running job
		f.put("fail", "Failed to start transient service unit: no space")
		_, err := f.l.Launch(t.Context(), ask(kind))
		require.ErrorContains(t, err, "no space")
		var busy *jobs.BusyError
		require.NotErrorAs(t, err, &busy)
		assert.Len(t, f.lines("runs"), 3)
		assert.Empty(t, f.requests())
		f.noControl()
	}
}

func TestLaunchWithAnUnknownStateIsAnError(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	f.put("broken", "")
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStop} {
		_, err := f.l.Launch(t.Context(), ask(kind))
		require.ErrorContains(t, err, "Failed to connect to bus")
		require.ErrorContains(t, err, "already loaded")
	}
	busy, err := f.l.Busy(t.Context(), "x")
	require.Error(t, err, "not free")
	assert.Nil(t, busy)
	_, err = f.l.Cancel(t.Context(), "x", "", "bob")
	require.ErrorContains(t, err, "Failed to connect to bus")
	assert.Empty(t, f.requests())
	f.noControl()
}

func TestAHangingSystemdDoesNotBlock(t *testing.T) {
	f := newSystemd(t, newStore(t))
	hang := filepath.Join(f.dir, "hang")
	require.NoError(t, os.WriteFile(hang, []byte("#!/bin/sh\necho run >> "+f.dir+"/runs\nexec sleep 60\n"), 0o755))
	f.l.Timeout = 50 * time.Millisecond
	f.l.SystemdRun = hang
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Empty(t, f.requests(), "a job that systemd starts later finds nothing to do")
	assert.Len(t, f.lines("runs"), 1, "it is not tried again")

	f.l.LC.Command = hang
	_, err = f.l.Busy(t.Context(), "x")
	require.Error(t, err)
}

// systemd has started the process. That is no job yet.
func TestLaunchWaitsUntilTheJobBegins(t *testing.T) {
	begins := func(f *fakeSystemd, phase jobs.Phase) func() {
		return func() {
			r, err := f.store.TakeRequest(f.unitID())
			require.NoError(t, err)
			f.became(r, phase)
		}
	}
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStop, jobs.KindStart} {
		f := newSystemd(t, newStore(t))
		f.sleep = []func(){nil, begins(f, jobs.PhaseAnnouncing)}
		id, err := f.l.Launch(t.Context(), ask(kind))
		require.NoError(t, err)
		rec, _, err := f.store.Load("x")
		require.NoError(t, err)
		assert.Equal(t, id, rec.ID, "it has begun")

		f = newSystemd(t, newStore(t)) // it is over already
		f.sleep = []func(){func() { begins(f, jobs.PhaseDone)(); f.unitDown() }}
		_, err = f.l.Launch(t.Context(), ask(kind))
		require.NoError(t, err)

		f = newSystemd(t, newStore(t)) // its record was not saved
		f.sleep = []func(){nil, f.unitDown}
		id, err = f.l.Launch(t.Context(), ask(kind))
		require.ErrorContains(t, err, "the job of x ended before it began, see journalctl --user -u dzo-job@x.service")
		assert.Empty(t, id)
		assert.Empty(t, f.requests())
		require.NotErrorAs(t, err, new(*jobs.BusyError))
		require.NotErrorAs(t, err, new(*jobs.UnknownError))

		f = newSystemd(t, newStore(t)) // a host that has much to do, or systemd does not answer
		if kind == jobs.KindStop {
			f.put("broken", "")
		}
		_, err = f.l.Launch(t.Context(), ask(kind))
		require.NoError(t, err)
		assert.Equal(t, 10*time.Second, f.clk.Now().Sub(at))
		assert.Len(t, f.requests(), 1, "it is still for the job")
	}
	f := newSystemd(t, newStore(t))
	ctx, cancel := context.WithCancel(t.Context())
	f.sleep = []func(){cancel}
	_, err := f.l.Launch(ctx, ask(jobs.KindRestart))
	require.NoError(t, err, "the job goes on")
}

func TestALaunchThatFailedAfterTheJobBeganIsNoFailure(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.running(jobs.KindRestart, jobs.PhaseDone)
	f.mu.Lock()
	f.sleep = append(f.sleep, func() { // the job reads its request while the launcher looks
		e := f.requests()
		require.Len(t, e, 1)
		r, err := f.store.TakeRequest(strings.TrimSuffix(e[0].Name(), ".json"))
		require.NoError(t, err)
		f.became(r, jobs.PhaseAnnouncing)
	})
	f.mu.Unlock()
	id, err := f.l.Launch(t.Context(), ask(jobs.KindRestart))
	require.NoError(t, err)
	r, _, err := f.store.Load("x")
	require.NoError(t, err)
	assert.Equal(t, r.ID, id)
}

func TestLaunchWaitsForAJobThatIsEnding(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindStart, jobs.KindStop} {
		f := newSystemd(t, newStore(t))
		f.running(jobs.KindRestart, jobs.PhaseDone)
		f.sleep = []func(){nil, f.unitDown}
		id, err := f.l.Launch(t.Context(), ask(kind))
		require.NoError(t, err)
		assert.Equal(t, []string{id}, f.lines("unit/id"))
		f.noControl()

		f = newSystemd(t, newStore(t))
		f.running(jobs.KindRestart, jobs.PhaseDone)
		_, err = f.l.Launch(t.Context(), ask(kind))
		require.Error(t, err, "it never ends")
		assert.Empty(t, f.requests())
		var busy *jobs.BusyError
		require.ErrorAs(t, err, &busy)
		assert.Equal(t, "a job of x is just beginning or ending", busy.Error())
		require.ErrorContains(t, err, "Unit was already loaded.", "why it was not launched")
		if kind != jobs.KindStop {
			assert.Equal(t, 10*time.Second, f.clk.Now().Sub(at))
		}
	}
}

func TestStopTakesOverARunningJob(t *testing.T) {
	for _, phase := range allPhases {
		f := newSystemd(t, newStore(t))
		running := f.running(jobs.KindRestart, phase)
		stop := ask(jobs.KindStop)
		stop.Text = "disk"
		var offered jobs.Control
		f.sleep = []func(){nil, func() {
			c, ok := f.store.PeekControl("x", running.ID)
			require.True(t, ok)
			offered = c
			f.became(*c.Stop, jobs.PhaseAnnouncing) // the control stays
		}}
		id, err := f.l.Launch(t.Context(), stop)
		require.NoError(t, err)
		assert.Equal(t, running.ID, offered.JobID)
		assert.Equal(t, "anna", offered.By)
		assert.Equal(t, id, offered.Stop.ID)
		assert.Equal(t, "disk", offered.Stop.Text)
		assert.Len(t, f.lines("runs"), 1)
		assert.Empty(t, f.requests(), "nobody else takes it")
	}
}

func TestALaunchTellsWhatItWaitsFor(t *testing.T) {
	f := newSystemd(t, newStore(t))
	running := f.running(jobs.KindRestart, jobs.PhaseLocked)
	var told []string
	f.l.Waiting = func(r jobs.Record) { told = append(told, r.ID+" "+string(r.Phase)) }
	f.sleep = []func(){nil, func() {
		c, ok := f.store.PeekControl("x", running.ID)
		require.True(t, ok)
		f.became(*c.Stop, jobs.PhaseAnnouncing)
	}}
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.NoError(t, err)
	want := running.ID + " locked"
	assert.Equal(t, []string{want, want}, told)
}

func TestAnInvalidRequestIsNamedSo(t *testing.T) {
	f := newSystemd(t, newStore(t))
	var invalid *jobs.InvalidError
	r := ask(jobs.KindStop)
	r.Minutes, r.Lock = 5, 9
	_, err := f.l.Launch(t.Context(), r)
	require.ErrorAs(t, err, &invalid)
	require.ErrorContains(t, err, "lock 9")
	f.put("fail", "no bus")
	_, err = f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.ErrorContains(t, err, "no bus")
	assert.NotErrorAs(t, err, &invalid, "the same request may work later")
}

func TestStopWhenTheJobEndsMeanwhile(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.running(jobs.KindRestart, jobs.PhaseStarting)
	f.sleep = []func(){nil, f.unitDown}
	id, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.NoError(t, err)
	assert.Equal(t, []string{id}, f.lines("unit/id"))
	assert.Len(t, f.lines("runs"), 2)
	_, err = f.store.PeekRequest(id)
	require.NoError(t, err)
}

func TestStopThatWasTakenAndDoneIsNotLaunchedAgain(t *testing.T) {
	f := newSystemd(t, newStore(t))
	running := f.running(jobs.KindRestart, jobs.PhaseStarting)
	f.sleep = []func(){func() {
		c, _ := f.store.PeekControl("x", running.ID)
		f.became(*c.Stop, jobs.PhaseDone)
		f.unitDown()
	}}
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.NoError(t, err)
	assert.Len(t, f.lines("runs"), 1)
}

func TestStopDuringAStopThatIsUnderWay(t *testing.T) {
	f := newSystemd(t, newStore(t))
	running := f.running(jobs.KindStop, jobs.PhaseStopping)
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	var busy *jobs.BusyError
	require.ErrorAs(t, err, &busy)
	assert.Equal(t, running.ID, busy.Record.ID)
	f.noControl()
	assert.Empty(t, f.requests())
}

func TestStopThatNobodyTakesIsWithdrawn(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	var busy *jobs.BusyError
	require.ErrorAs(t, err, &busy)
	require.ErrorContains(t, err, "within 45s")
	assert.Equal(t, 45*time.Second, f.clk.Now().Sub(at), "a countdown with a lost RCon connection is deaf for a while")
	f.noControl()
	assert.Empty(t, f.requests())

	ctx, cancel := context.WithCancel(t.Context())
	f.sleep = []func(){cancel}
	_, err = f.l.Launch(ctx, ask(jobs.KindStop))
	require.ErrorIs(t, err, context.Canceled)
	f.noControl()
	assert.Empty(t, f.requests())
}

func TestStopFollowsTheJobThatRunsNow(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.running(jobs.KindRestart, jobs.PhaseStarting)
	var next jobs.Record
	f.sleep = []func(){
		func() { next = f.running(jobs.KindRestart, jobs.PhaseAnnouncing) }, // the first ended in between
		func() {
			c, ok := f.store.PeekControl("x", next.ID)
			require.True(t, ok)
			f.became(*c.Stop, jobs.PhaseAnnouncing)
		},
	}
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.NoError(t, err)
}

func TestASecondStopWaitsForTheFirst(t *testing.T) {
	f := newSystemd(t, newStore(t))
	running := f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	first := ask(jobs.KindStop)
	first.ID = jobs.NewID()
	require.NoError(t, f.store.PutControl("x", jobs.Control{JobID: running.ID, Stop: &first}))
	f.sleep = []func(){
		func() {
			c, ok := f.store.PeekControl("x", running.ID)
			require.True(t, ok)
			assert.Equal(t, first.ID, c.Stop.ID, "it is not lost")
			_, err := f.l.Cancel(t.Context(), "x", running.ID, "bob")
			require.ErrorIs(t, err, jobs.ErrStaleJob, "a cancel does not replace it either")
			_, err = f.l.Cancel(t.Context(), "x", "", "bob")
			require.ErrorIs(t, err, jobs.ErrStaleJob)
			f.became(first, jobs.PhaseAnnouncing)
		},
		func() {
			c, ok := f.store.PeekControl("x", first.ID)
			require.True(t, ok)
			assert.NotEqual(t, first.ID, c.Stop.ID)
			f.became(*c.Stop, jobs.PhaseAnnouncing)
		},
	}
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.NoError(t, err)
	assert.Empty(t, f.sleep)
}

// serve runs the jobs that systemd-run started, one at a time, until the test ends.
func (f *fakeSystemd) serve(b *bench) {
	ctx, cancel := context.WithCancel(f.t.Context())
	var wg sync.WaitGroup
	f.t.Cleanup(func() { cancel(); wg.Wait() })
	wg.Go(func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			id, err := os.ReadFile(filepath.Join(f.dir, "unit", "id"))
			if err != nil {
				continue
			}
			// The record says how it went; the log of the bench has what the record cannot say.
			_, err = b.runner.Run(ctx, "x", strings.TrimSpace(string(id)))
			b.runner.Log("the process of %q ended: %v", id, err)
			_ = os.RemoveAll(filepath.Join(f.dir, "unit"))
		}
	})
}

// gate lets the time of the jobs stand still until it is opened, so that no job ends before.
func gate(b *bench) (open func()) {
	c := make(chan struct{})
	sleep := b.runner.Sleep
	b.runner.Sleep = func(ctx context.Context, d time.Duration) {
		select {
		case <-c:
		default:
			d = 0
		}
		sleep(ctx, d)
	}
	return func() { close(c) }
}

func TestRestartAndStopAllAtOnce(t *testing.T) {
	for range 10 {
		s := newStore(t)
		f, b := newSystemd(t, s), newBenchIn(t, s, "x")
		f.l.Now, f.l.Sleep = nil, nil
		open := gate(b)
		f.serve(b)
		var wg sync.WaitGroup
		var stopID string
		var restartErr, stopErr error
		wg.Go(func() { _, restartErr = f.l.Launch(t.Context(), ask(jobs.KindRestart)) })
		wg.Go(func() { stopID, stopErr = f.l.Launch(t.Context(), ask(jobs.KindStop)) })
		wg.Wait()
		open()
		require.NoError(t, stopErr)
		if restartErr != nil {
			var busy *jobs.BusyError
			require.ErrorAs(t, restartErr, &busy)
		}
		b.reaches(func(r jobs.Record) bool { return r.Final() })
		r, _, err := s.Load("x")
		require.NoError(t, err)
		assert.Equal(t, stopID, r.ID)
		assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
		assert.Equal(t, []string{"stop"}, b.did())
		assert.Len(t, f.lines("runs"), 2)
		assert.Empty(t, f.requests())
		if t.Failed() {
			b.mu.Lock()
			defer b.mu.Unlock()
			require.Fail(t, "what happened", "stop %s, restart: %v, history: %+v, log:\n%s", stopID, restartErr, b.history(), strings.Join(b.logged, "\n"))
		}
	}
}

// The process of a launch can end before it begins its job, and another job can have the unit before the launcher
// looks again. That is not the job of the launcher.
func TestALaunchDoesNotTakeAnotherJobForItsOwn(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.sleep = []func(){func() {
		f.unitDown()
		f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	}}
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStart))
	require.ErrorContains(t, err, "ended before it began")
	assert.Empty(t, f.requests())
	assert.Less(t, f.clk.Now().Sub(at), time.Second)
}

func TestTwoStopsAtOnceBothCount(t *testing.T) {
	for range 5 {
		s := newStore(t)
		f, b := newSystemd(t, s), newBenchIn(t, s, "x")
		f.l.Now, f.l.Sleep = nil, nil
		open := gate(b)
		f.serve(b)
		_, err := f.l.Launch(t.Context(), ask(jobs.KindRestart))
		require.NoError(t, err)
		var wg sync.WaitGroup
		ids, errs := make([]string, 2), make([]error, 2)
		for i := range ids {
			wg.Go(func() { ids[i], errs[i] = f.l.Launch(t.Context(), ask(jobs.KindStop)) })
		}
		wg.Wait()
		open()
		require.NoError(t, errors.Join(errs...))
		b.reaches(func(r jobs.Record) bool { return r.Final() })
		require.Eventually(t, func() bool { return len(b.history()) == 3 }, 10*time.Second, time.Millisecond)
		h := b.history()
		assert.ElementsMatch(t, ids, []string{h[0].ID, h[1].ID})
		assert.Equal(t, jobs.PhaseDone, h[0].Result)
		assert.Equal(t, jobs.PhaseCancelled, h[1].Result)
		assert.Equal(t, jobs.KindRestart, h[2].Kind)
	}
}

func TestCancel(t *testing.T) {
	f := newSystemd(t, newStore(t))
	_, err := f.l.Cancel(t.Context(), "x", "", "bob")
	require.ErrorIs(t, err, jobs.ErrNoJob)
	running := f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	f.unitDown()
	_, err = f.l.Cancel(t.Context(), "x", running.ID, "bob")
	require.ErrorIs(t, err, jobs.ErrNoJob, "a dead job")

	f.unitUp()
	_, err = f.l.Cancel(t.Context(), "x", jobs.NewID(), "bob")
	require.ErrorIs(t, err, jobs.ErrStaleJob)
	f.noControl()

	for _, phase := range allPhases {
		for _, given := range []bool{true, false} {
			running = f.running(jobs.KindRestart, phase)
			id := ""
			if given {
				id = running.ID
			}
			r, err := f.l.Cancel(t.Context(), "x", id, "bob")
			c, ok := f.store.TakeControl("x", running.ID)
			if !running.CountingDown() {
				require.ErrorIs(t, err, jobs.ErrTooLate, phase)
				assert.False(t, ok)
				continue
			}
			require.NoError(t, err)
			assert.Equal(t, running.ID, r.ID)
			assert.Equal(t, jobs.Control{JobID: running.ID, Cancel: true, By: "bob"}, c)
		}
	}
}

func TestCancelBetweenTwoJobs(t *testing.T) {
	f := newSystemd(t, newStore(t))
	last := f.running(jobs.KindRestart, jobs.PhaseDone)
	_, err := f.l.Cancel(t.Context(), "x", last.ID, "bob")
	require.ErrorIs(t, err, jobs.ErrTooLate)
	_, err = f.l.Cancel(t.Context(), "x", "", "bob")
	var busy *jobs.BusyError
	require.ErrorAs(t, err, &busy, "it is not known which one")

	f.unitDown()
	id, err := f.l.Launch(t.Context(), ask(jobs.KindRestart))
	require.NoError(t, err)
	r, err := f.l.Cancel(t.Context(), "x", id, "bob") // its process has not read the request yet
	require.NoError(t, err)
	assert.Equal(t, id, r.ID)
	c, ok := f.store.PeekControl("x", id)
	require.True(t, ok)
	assert.True(t, c.Cancel)
}

func TestCancelOfAStopThatHasTakenOver(t *testing.T) {
	f := newSystemd(t, newStore(t))
	running := f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	stop := ask(jobs.KindStop)
	stop.ID = jobs.NewID()
	require.NoError(t, f.store.PutControl("x", jobs.Control{JobID: running.ID, Stop: &stop}))
	f.became(stop, jobs.PhaseAnnouncing) // and its control is still there
	_, err := f.l.Cancel(t.Context(), "x", stop.ID, "bob")
	require.NoError(t, err)
	c, ok := f.store.PeekControl("x", stop.ID)
	require.True(t, ok)
	assert.True(t, c.Cancel)
}

// A job that has just been launched has no record of its own yet. The one that is there may be that of a
// job that died.
func TestTheRecordOfADeadJobIsNotTheRunningOne(t *testing.T) {
	begins := func(f *fakeSystemd) {
		r, err := f.store.TakeRequest(f.unitID())
		require.NoError(t, err)
		f.became(r, jobs.PhaseAnnouncing)
	}
	launched := func(dead jobs.Kind, phase jobs.Phase, kind jobs.Kind) (*fakeSystemd, string) {
		f := newSystemd(t, newStore(t))
		f.record(dead, phase)
		id, err := f.l.Launch(t.Context(), ask(kind))
		require.NoError(t, err)
		return f, id
	}

	// A stop, while a restart begins after a dead stop.
	f, id := launched(jobs.KindStop, jobs.PhaseStopping, jobs.KindRestart)
	f.sleep = []func(){nil, f.noControl, func() { begins(f) }, func() {
		c, ok := f.store.PeekControl("x", id)
		require.True(t, ok)
		f.became(*c.Stop, jobs.PhaseAnnouncing)
	}}
	_, err := f.l.Launch(t.Context(), ask(jobs.KindStop))
	require.NoError(t, err)

	// A restart, while a stop begins after a dead restart.
	f, id = launched(jobs.KindRestart, jobs.PhaseLocked, jobs.KindStop)
	busy, err := f.l.Busy(t.Context(), "x")
	require.NoError(t, err)
	assert.Equal(t, "a job of x is just beginning or ending", busy.Error())
	f.sleep = []func(){nil, func() { begins(f) }}
	_, err = f.l.Launch(t.Context(), ask(jobs.KindRestart))
	require.ErrorAs(t, err, &busy)
	assert.Equal(t, id, busy.Record.ID)
	assert.Equal(t, "a stop of x is running (announcing, manual by anna)", err.Error())

	// A cancel, while a restart begins after a dead restart.
	f, id = launched(jobs.KindRestart, jobs.PhaseLocked, jobs.KindRestart)
	r, err := f.l.Cancel(t.Context(), "x", "", "bob")
	require.NoError(t, err)
	assert.Equal(t, id, r.ID)
	cancelled := func() {
		c, ok := f.store.PeekControl("x", id)
		require.True(t, ok)
		assert.True(t, c.Cancel)
	}
	cancelled()
	f.sleep = []func(){nil, cancelled}
	_, err = f.l.Launch(t.Context(), ask(jobs.KindStop)) // which never gets its turn
	require.Error(t, err)
	cancelled()

	_, err = f.store.TakeRequest(id)
	require.NoError(t, err)
	_, err = f.l.Cancel(t.Context(), "x", "", "bob")
	require.ErrorAs(t, err, &busy, "a job without a request does nothing")
}

func TestCancelOfAStartThatBegins(t *testing.T) {
	for _, check := range []bool{false, true} {
		f := newSystemd(t, newStore(t))
		start := ask(jobs.KindStart)
		start.Check = check
		id, err := f.l.Launch(t.Context(), start)
		require.NoError(t, err)
		_, err = f.l.Cancel(t.Context(), "x", id, "bob")
		if check {
			require.NoError(t, err)
			continue
		}
		require.ErrorIs(t, err, jobs.ErrTooLate, "it has no countdown")
		f.noControl()
	}
}

func TestRelaunch(t *testing.T) {
	f := newSystemd(t, newStore(t))
	r := f.running(jobs.KindStop, jobs.PhaseStopping)
	r.LaunchID = jobs.NewID() // a restart, before the stop took over
	require.NoError(t, f.store.Save(r))
	f.unitDown()
	unlock, err := f.store.Lock("x") // the watchdog holds it
	require.NoError(t, err)
	require.NoError(t, f.l.Relaunch(t.Context(), r))
	unlock()
	assert.Equal(t, []string{r.LaunchID}, f.lines("unit/id"))
	assert.Empty(t, f.requests())

	b := newBenchIn(t, f.store, "x")
	assert.Equal(t, r.ID, b.run(r.LaunchID).ID, "the runner finds the record")

	var busy *jobs.BusyError
	require.ErrorAs(t, f.l.Relaunch(t.Context(), r), &busy)

	f.unitDown()
	r.LaunchID = "" // the record of an older job
	require.NoError(t, f.l.Relaunch(t.Context(), r))
	assert.Equal(t, []string{r.ID}, f.lines("unit/id"))
	f.unitDown()
	f.put("fail", "no space")
	require.ErrorContains(t, f.l.Relaunch(t.Context(), r), "no space")
	r.ID = "--help"
	require.ErrorContains(t, f.l.Relaunch(t.Context(), r), "invalid job id")
}

// Another process can hold the lock of the record for long. Whoever waits for a launch or a cancel does not.
func TestAHeldLockDoesNotBlock(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.l.Timeout = 200 * time.Millisecond // also of the withdrawal
	running := f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	unlock, err := f.store.Lock("x")
	require.NoError(t, err)
	within := func(what string, do func(ctx context.Context) error) error {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- do(ctx) }()
		select {
		case err := <-done:
			return err
		case <-time.After(20 * time.Second):
			unlock()
			require.FailNow(t, "it waits for the lock", what)
			return nil
		}
	}
	err = within("cancel", func(ctx context.Context) error {
		_, err := f.l.Cancel(ctx, "x", running.ID, "bob")
		return err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	err = within("stop", func(ctx context.Context) error {
		_, err := f.l.Launch(ctx, ask(jobs.KindStop))
		return err
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "it is not known whether")
	var open *jobs.UnknownError
	require.ErrorAs(t, err, &open)
	assert.Equal(t, jobs.KindStop, open.Kind)
	unlock()
	f.noControl()
	assert.Empty(t, f.requests(), "nothing does it later")
}

// A launch that was ended still waits a moment for the lock, so that it can say for sure what became of the request.
func TestAnEndedLaunchStillTakesItsRequestBack(t *testing.T) {
	f := newSystemd(t, newStore(t))
	f.running(jobs.KindRestart, jobs.PhaseAnnouncing)
	ctx, cancel := context.WithCancel(t.Context())
	f.sleep = []func(){func() {
		unlock, err := f.store.Lock("x")
		require.NoError(t, err)
		time.AfterFunc(150*time.Millisecond, unlock)
		cancel()
	}}
	_, err := f.l.Launch(ctx, ask(jobs.KindStop))
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, err.Error(), "not known")
	f.noControl()
	assert.Empty(t, f.requests())
}
