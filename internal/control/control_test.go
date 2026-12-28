// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
	"github.com/bzed/dayz-server-operator/internal/updates"
)

// env is an installation with the servers x and y, a systemctl that prints what the test says, and a clock
// that only the test moves.
type env struct {
	t     testing.TB
	dir   string
	cfg   *config.Config
	hubs  *admin.Registry
	store jobs.Store
	tick  chan time.Time
	c     *Control

	mu  sync.Mutex
	at  time.Time
	log []string
}

func newEnv(t testing.TB) *env {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Parse([]byte("paths:\n  data: " + dir + "\n"))
	require.NoError(t, err)
	e := &env{
		t: t, dir: dir, cfg: cfg, hubs: admin.NewRegistry(filepath.Join(dir, "secrets")),
		store: jobs.Store{Dir: cfg.Paths.DB}, tick: make(chan time.Time),
		at: time.Date(2026, 12, 24, 17, 48, 0, 0, time.Local),
	}
	e.write("site/site.yaml", "local_mods:\n  tools: {path: "+dir+"/toolsrc}\n")
	e.server("x", 2302)
	e.server("y", 2402)
	e.write("systemctl", `#!/bin/sh
echo "$@" >> `+dir+`/calls
[ -e `+dir+`/hang ] && exec sleep 600
[ -e `+dir+`/broken ] && { echo "Failed to connect to bus" >&2; exit 1; }
cat `+dir+`/units
`)
	require.NoError(t, os.Chmod(filepath.Join(dir, "systemctl"), 0o755))
	e.units("active", "20:00")
	e.mod("g1")
	lc := instance.Lifecycle{Command: filepath.Join(dir, "systemctl"), UserMode: true}
	e.c = New(Options{
		Cfg: cfg, Hubs: e.hubs, Lifecycle: lc, Launcher: jobs.Launcher{LC: lc, Bin: "/usr/bin/dzo"},
		Now: e.now, Tick: e.tick, Logf: e.logf, Units: e.unitOptions,
	})
	e.reload()
	return e
}

func (e *env) now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.at
}

func (e *env) forward(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.at = e.at.Add(d)
}

func (e *env) logf(format string, a ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.log = append(e.log, fmt.Sprintf(format, a...))
}

func (e *env) logged() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.Join(e.log, "\n")
}

// write replaces a file below the directory of the test in one step.
func (e *env) write(rel, body string) {
	e.t.Helper()
	path := filepath.Join(e.dir, rel)
	require.NoError(e.t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(e.t, os.WriteFile(path+".new", []byte(body), 0o600))
	require.NoError(e.t, os.Rename(path+".new", path))
}

func (e *env) server(name string, port int) {
	e.write("site/instances/"+name+"/instance.yaml", fmt.Sprintf(`name: %s
product: dayz-stable
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: %d, rcon: %d, query: %d}
network: host
mods:
  - {local: tools, server: true}
restarts: {schedule: ["04:00"], announce: {minutes: 30, lock: 10, kick: 3, text: "Restart\nsoon"}}
`, name, port, port+4, port+24000))
}

// reload does what dzo serve does at its start and after a SIGHUP.
func (e *env) reload() {
	e.t.Helper()
	fp, tree := e.loadedNow(), e.tree()
	for _, name := range tree.InstanceNames() {
		e.hubs.Add(admin.NewHub(name))
	}
	e.hubs.Retain(tree.InstanceNames())
	e.c.Reloaded(tree)
	e.c.Loaded(fp)
}

func (e *env) tree() *site.Tree {
	e.t.Helper()
	tree, err := site.LoadTree(filepath.Join(e.dir, "site"))
	require.NoError(e.t, err)
	return tree
}

// mod installs a generation of the mod that both servers have.
func (e *env) mod(gen string) {
	e.t.Helper()
	store := product.LocalModStore(e.cfg.Paths.Cache, "tools")
	_, err := store.NewGeneration(gen)
	require.NoError(e.t, err)
	require.NoError(e.t, store.SetCurrent(gen))
}

// started notes that a server has started with the present mods.
func (e *env) started(name string) {
	e.t.Helper()
	inst, err := resolve.Resolve(e.cfg, e.tree(), name)
	require.NoError(e.t, err)
	require.NoError(e.t, os.MkdirAll(inst.Paths.Runtime, 0o750))
	require.NoError(e.t, units.RecordRunning(inst, units.GensOf(inst)))
	require.NoError(e.t, os.Chtimes(filepath.Join(inst.Paths.Runtime, "running.json"), e.now(), e.now()))
}

// clock is a time of the day of the test, or of the next day.
func (e *env) clock(hhmm string) time.Time {
	e.t.Helper()
	tod, err := time.Parse("15:04", hhmm)
	require.NoError(e.t, err)
	now := e.now()
	at := time.Date(now.Year(), now.Month(), now.Day(), tod.Hour(), tod.Minute(), 0, 0, time.Local)
	if at.Before(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}

// units sets what systemd says: both servers have a state, a timer that fires 30 minutes before next, and
// no job. more is appended.
func (e *env) units(state, next string, more ...string) {
	e.t.Helper()
	var out strings.Builder
	for _, n := range []string{"x", "y"} {
		_, _ = fmt.Fprintf(&out, "Id=dzo-%s.service\nLoadState=loaded\nActiveState=%s\nJob=\n\n", n, state)
		if next == "" {
			_, _ = fmt.Fprintf(&out, "Id=dzo-restart-%[1]s.timer\nLoadState=not-found\nActiveState=inactive\n\n", n)
			continue
		}
		_, _ = fmt.Fprintf(&out, "Id=dzo-restart-%[1]s.timer\nLoadState=loaded\nActiveState=active\nNextElapseUSecRealtime=@%[2]d\n\n"+
			"Id=dzo-restart-%[1]s.service\nLoadState=loaded\nActiveState=inactive\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart %[1]s --scheduled --minutes 30 --lock 7 --kick 3 ; }\n\n",
			n, e.clock(next).Add(-30*time.Minute).Unix())
	}
	e.write("units", out.String()+strings.Join(more, "\n\n"))
}

func jobUnit(name, state string) string {
	return "Id=dzo-job@" + name + ".service\nLoadState=loaded\nActiveState=" + state + "\n"
}

func (e *env) calls() []string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "calls"))
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func (e *env) state(name string) jobs.State {
	e.t.Helper()
	s, err := e.c.State(e.t.Context(), name)
	require.NoError(e.t, err)
	return s
}

func (e *env) status(name string) admin.Status {
	e.t.Helper()
	h, ok := e.hubs.Hub(name)
	require.True(e.t, ok)
	return h.Status()
}

// countdown is the record of an update restart that goes down in 12 minutes.
func (e *env) countdown(name string) jobs.Record {
	now := e.now()
	return jobs.Record{
		Request: jobs.Request{
			ID: "0123456789abcdef", Instance: name, Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: []string{"@tools"},
			Timeline: jobs.Timeline{Minutes: 12, Lock: 7, Kick: 3, Text: "MOD UPDATE!"}, Created: now, Check: true, Stagger: true,
		},
		LaunchID: "0123456789abcdee", Began: now, LockAt: now.Add(5 * time.Minute), KickAt: now.Add(9 * time.Minute), DownAt: now.Add(12 * time.Minute),
		Phase: jobs.PhaseAnnouncing, Points: []string{"mods:@secret-note"}, StopFailed: true, BootID: "the-boot", Updated: now,
	}
}

func (e *env) save(r jobs.Record) {
	e.t.Helper()
	require.NoError(e.t, e.store.Save(r))
}

func (e *env) decide(name, why string) {
	e.t.Helper()
	st, err := updates.LoadState(updates.StatePath(e.cfg))
	require.NoError(e.t, err)
	st.Instances[name] = &updates.InstanceState{Decision: why, DecidedAt: e.now()}
	require.NoError(e.t, st.Save(updates.StatePath(e.cfg)))
}

func TestStateOfACountdown(t *testing.T) {
	e := newEnv(t)
	e.units("active", "20:00", jobUnit("x", "active"))
	rec := e.countdown("x")
	e.save(rec)
	s := e.state("x")
	require.NotNil(t, s.Job)
	assert.Equal(t, jobs.PhaseAnnouncing, s.Job.Phase)
	assert.Equal(t, []string{"@tools"}, s.Job.Mods)
	assert.True(t, s.Job.DownAt.Equal(rec.DownAt))
	assert.Equal(t, "active", s.Server)
	require.NotNil(t, s.Next)
	assert.True(t, s.Next.Equal(e.clock("20:00")), "the schedule stays: %v", s.Next)
	assert.Equal(t, jobs.Timeline{Minutes: 30, Lock: 10, Kick: 3, Text: "Restart soon"}, s.Announce, "as a countdown takes it")

	e.reload()
	h, _ := e.hubs.Hub("x")
	h.SetRestart(s)
	require.NotNil(t, e.status("x").NextRestart)
	assert.True(t, e.status("x").NextRestart.Equal(rec.DownAt), "the running restart comes first")
}

// The bookkeeping of a job is not for clients: a point can hold an internal note.
func TestStateHasNoBookkeeping(t *testing.T) {
	e := newEnv(t)
	e.save(e.countdown("x"))
	require.NoError(t, e.store.SetMark("y", jobs.Mark{Since: e.now(), BootID: "the-boot", StartAfterReboot: true}))
	e.units("inactive", "")
	for _, name := range []string{"x", "y"} {
		b, err := json.Marshal(e.state(name))
		require.NoError(t, err)
		for _, not := range []string{"points", "secret-note", "launch_id", "stop_failed", "boot_id", "the-boot", "created", "stagger", "check"} {
			assert.NotContains(t, string(b), not)
		}
	}
}

// F1: site.yaml says 04:00, but what counts is the timer that systemd has.
func TestStateNextComesFromSystemd(t *testing.T) {
	e := newEnv(t)
	e.units("active", "05:00")
	s := e.state("x")
	require.NotNil(t, s.Next)
	assert.True(t, s.Next.Equal(e.clock("05:00")), "next = %v", s.Next)
	assert.Equal(t, time.Local, s.Next.Location(), "clients show it in the zone of the host")
	assert.False(t, s.NextUnknown)

	e.units("active", "")
	s = e.state("x")
	assert.Nil(t, s.Next)
	assert.False(t, s.NextUnknown, "no timer is no schedule")
}

func TestStateWhenSystemdDoesNotAnswer(t *testing.T) {
	e := newEnv(t)
	e.write("broken", "")
	s := e.state("x")
	assert.True(t, s.NextUnknown)
	assert.Nil(t, s.Next)
	assert.Empty(t, s.Server)

	e.write("hang", "")
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	s, err := e.c.State(ctx, "x")
	require.NoError(t, err)
	assert.True(t, s.NextUnknown)
	assert.Empty(t, s.Server)
}

func TestStateOfAnUnknownServer(t *testing.T) {
	_, err := newEnv(t).c.State(t.Context(), "nope")
	require.ErrorContains(t, err, "nope")
}

func TestStateWaiting(t *testing.T) {
	e := newEnv(t)
	e.started("x")
	e.forward(time.Minute)
	e.decide("x", "inside quiet_hours")
	s := e.state("x")
	assert.Empty(t, s.Waiting)
	assert.Nil(t, s.WaitingAt)
	assert.Empty(t, s.WaitingWhy, "nothing waits")

	e.mod("g2")
	s = e.state("x")
	assert.Equal(t, []string{"@tools"}, s.Waiting)
	assert.Equal(t, s.Next, s.WaitingAt)
	assert.NotNil(t, s.WaitingAt)
	assert.Equal(t, "inside quiet_hours", s.WaitingWhy)

	e.decide("x", "")
	assert.Empty(t, e.state("x").WaitingWhy, "nothing decided")
	e.started("x")
	assert.Empty(t, e.state("x").Waiting)
}

// The update check runs once an hour, so what it decided can be about something that is over.
func TestStateDropsAnOldReason(t *testing.T) {
	for name, happens := range map[string]func(e *env){
		"a restart runs": func(e *env) { e.save(e.countdown("x")) },
		"a restart was cancelled": func(e *env) {
			r := e.countdown("x")
			r.Phase = jobs.PhaseCancelled
			e.save(r)
		},
		"the watchdog started it": func(e *env) {
			require.NoError(t, e.store.Append("x", jobs.Entry{Time: e.now(), Kind: jobs.KindStart, Reason: jobs.ReasonReboot, Result: jobs.PhaseDone}))
		},
		"it was started by hand": func(e *env) {
			require.NoError(t, os.Chtimes(filepath.Join(e.cfg.Paths.Instances, "x", "runtime", "running.json"), e.now(), e.now()))
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.started("x")
			e.mod("g2")
			e.forward(time.Minute)
			e.decide("x", "an update restart was started")
			require.NotEmpty(t, e.state("x").WaitingWhy)
			e.forward(time.Minute)
			happens(e)
			s := e.state("x")
			assert.Equal(t, []string{"@tools"}, s.Waiting)
			assert.Empty(t, s.WaitingWhy)
		})
	}
}

func TestStateShowsAFailedJobUntilTheNext(t *testing.T) {
	e := newEnv(t)
	for phase, shown := range map[jobs.Phase]bool{
		jobs.PhaseFailed: true, jobs.PhaseInterrupted: true, jobs.PhaseDone: false, jobs.PhaseCancelled: false,
	} {
		r := e.countdown("x")
		r.Phase, r.Error = phase, "no space left"
		e.save(r)
		require.NoError(t, e.store.Append("x", jobs.Entry{ID: r.ID, Time: e.now(), Kind: r.Kind, Reason: r.Reason, Result: phase}))
		s := e.state("x")
		require.NotNil(t, s.Last, phase)
		assert.Equal(t, phase, s.Last.Result)
		if !shown {
			assert.Nil(t, s.Job, phase)
			continue
		}
		require.NotNil(t, s.Job, phase)
		assert.Equal(t, phase, s.Job.Phase)
		assert.Equal(t, "no space left", s.Job.Error)
	}
}

// A record alone does not say that the job runs: its process may be gone, and the watchdog has not come yet.
func TestStateOfADeadJob(t *testing.T) {
	e := newEnv(t)
	e.units("active", "20:00", jobUnit("x", "inactive"))
	e.save(e.countdown("x"))
	assert.Equal(t, jobs.PhaseAnnouncing, e.state("x").Job.Phase, "the record is as new as the answer: it may have just begun")
	e.forward(time.Second)
	s := e.state("x")
	assert.Equal(t, jobs.PhaseInterrupted, s.Job.Phase)
	assert.Equal(t, "the job died in the phase announcing", s.Job.Error)

	e.units("active", "20:00", jobUnit("x", "activating"))
	assert.Equal(t, jobs.PhaseAnnouncing, e.state("x").Job.Phase, "systemd starts it again")
	e.write("broken", "")
	assert.Equal(t, jobs.PhaseAnnouncing, e.state("x").Job.Phase, "nobody knows better")
}

func TestStateInMaintenance(t *testing.T) {
	e := newEnv(t)
	require.NoError(t, e.store.SetMark("x", jobs.Mark{Since: e.now(), By: "anna", Message: "new disk", StartAfterReboot: true}))
	e.started("x")
	e.mod("g2")
	for state, marked := range map[string]bool{"inactive": true, "failed": true, "deactivating": true, "active": false, "activating": false} {
		e.units(state, "20:00")
		s := e.state("x")
		assert.Equal(t, state, s.Server)
		if !marked {
			assert.Nil(t, s.Maintenance, "%s: the mark of a server that runs is void", state)
			assert.NotNil(t, s.Next, state)
			continue
		}
		require.NotNil(t, s.Maintenance, state)
		assert.Equal(t, jobs.Mark{Since: s.Maintenance.Since, By: "anna", Message: "new disk", StartAfterReboot: true}, *s.Maintenance)
		assert.Nil(t, s.Next, "%s: the schedule skips it", state)
		assert.Nil(t, s.WaitingAt, state)
		assert.False(t, s.NextUnknown, state)
		assert.Equal(t, []string{"@tools"}, s.Waiting, state)
	}
	e.write("broken", "")
	s := e.state("x")
	assert.NotNil(t, s.Maintenance)
	assert.True(t, s.NextUnknown)
}

// The update check runs at least once an hour. If it does not, its last reason says nothing any more.
func TestStateDropsAReasonThatIsTooOld(t *testing.T) {
	e := newEnv(t)
	e.started("x")
	e.mod("g2")
	e.forward(time.Minute)
	e.decide("x", "outside the update window")
	e.forward(89 * time.Minute)
	assert.Equal(t, "outside the update window", e.state("x").WaitingWhy)
	e.forward(time.Minute)
	assert.Empty(t, e.state("x").WaitingWhy)
	e.forward(72 * time.Hour)
	assert.Empty(t, e.state("x").WaitingWhy)
	assert.Equal(t, []string{"@tools"}, e.state("x").Waiting)
}

// A reload can bring another policy.
func TestStateDropsAReasonFromBeforeAReload(t *testing.T) {
	e := newEnv(t)
	e.started("x")
	e.mod("g2")
	e.forward(time.Minute)
	e.decide("x", "outside the update window")
	require.NotEmpty(t, e.state("x").WaitingWhy)
	e.forward(time.Minute)
	e.reload()
	assert.Empty(t, e.state("x").WaitingWhy)
	e.forward(time.Minute)
	e.decide("x", "inside quiet_hours")
	assert.Equal(t, "inside quiet_hours", e.state("x").WaitingWhy)
}

// A stop ends in maintenance, where the schedule skips the server.
func TestStateHasNoNextWhileAStopRuns(t *testing.T) {
	e := newEnv(t)
	e.started("x")
	e.mod("g2")
	e.units("active", "20:00", jobUnit("x", "active"))
	r := e.countdown("x")
	r.Kind, r.Reason = jobs.KindStop, jobs.ReasonManual
	e.save(r)
	s := e.state("x")
	require.NotNil(t, s.Job)
	assert.Nil(t, s.Next)
	assert.False(t, s.NextUnknown)
	assert.Nil(t, s.WaitingAt)
	assert.Equal(t, []string{"@tools"}, s.Waiting)

	r.Phase = jobs.PhaseCancelled
	e.save(r)
	s = e.state("x")
	assert.NotNil(t, s.Next)
	assert.NotNil(t, s.WaitingAt)
}

// Two starts are possible, so the review of a save must name the one that comes first: the restart that
// counts down, not the timer.
func TestNextNamesTheRunningRestart(t *testing.T) {
	e := newEnv(t)
	e.units("active", "20:00", jobUnit("x", "active"))
	rec := e.countdown("x") // it goes down in 12 minutes, hours before the timer
	e.save(rec)
	e.watch()
	e.until("x", func(s jobs.State) bool { return s.Next != nil }, "the timer and the restart are known")
	next := e.c.Next("x")
	require.True(t, next.Equal(rec.DownAt), "the restart that counts down comes first: %v", next)

	// A stop leaves the server down: no start has a time.
	rec.Kind, rec.Reason = jobs.KindStop, jobs.ReasonManual
	e.save(rec)
	e.until("x", func(s jobs.State) bool { return s.Job != nil && s.Job.Kind == jobs.KindStop }, "the stop is known")
	assert.True(t, e.c.Next("x").IsZero(), "a stop names no start: %v", e.c.Next("x"))
}

// A server in maintenance has no start that a save could count from.
func TestNextIsUnknownInMaintenance(t *testing.T) {
	e := newEnv(t)
	e.units("inactive", "20:00")
	require.NoError(t, e.store.SetMark("x", jobs.Mark{Since: e.now()}))
	e.watch()
	e.until("x", func(s jobs.State) bool { return s.Maintenance != nil }, "the mark is known")
	assert.True(t, e.c.Next("x").IsZero(), "in maintenance no start has a time: %v", e.c.Next("x"))
	assert.True(t, e.c.Next("nope").IsZero(), "a server that the site does not have")
}

// Nobody knows whether a job runs, so the scheduled restart is not the next one for sure.
func TestStateOfARecordThatCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.started("x")
	e.mod("g2")
	e.forward(time.Minute)
	e.decide("x", "inside quiet_hours")
	e.write("db/jobs/x.json", "{")
	s, err := e.c.State(t.Context(), "x")
	require.ErrorContains(t, err, "jobs/x.json")
	assert.Nil(t, s.Job)
	assert.True(t, s.NextUnknown)
	assert.Nil(t, s.Next)
	assert.Nil(t, s.WaitingAt)
	assert.Empty(t, s.WaitingWhy, "a restart may run")
	assert.Equal(t, []string{"@tools"}, s.Waiting)
	assert.Equal(t, "active", s.Server)
}

func TestStateOfAMarkThatCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.write("db/maintenance/x.json", "{")
	e.units("inactive", "20:00")
	s, err := e.c.State(t.Context(), "x")
	require.ErrorContains(t, err, "maintenance/x.json")
	assert.Equal(t, &jobs.Mark{}, s.Maintenance, "systemd does not start it")
	assert.Nil(t, s.Next)
	assert.False(t, s.NextUnknown)

	e.units("active", "20:00")
	s, err = e.c.State(t.Context(), "x")
	require.Error(t, err)
	assert.Nil(t, s.Maintenance)
	assert.Nil(t, s.Next, "the scheduled restart fails at the mark")
	assert.True(t, s.NextUnknown)
}

func TestStateOfAHistoryThatCannotBeRead(t *testing.T) {
	e := newEnv(t)
	assert.False(t, e.state("x").LastUnknown, "there is no history")
	e.started("x")
	e.mod("g2")
	e.forward(time.Minute)
	e.decide("x", "inside quiet_hours")
	require.NoError(t, e.store.Append("x", jobs.Entry{Kind: jobs.KindStart, Reason: jobs.ReasonReboot, Result: jobs.PhaseDone}))
	file := e.store.StateFiles("x")[2]
	require.NoError(t, os.Remove(file))
	require.NoError(t, os.Mkdir(file, 0o750))
	s, err := e.c.State(t.Context(), "x")
	require.Error(t, err)
	assert.Nil(t, s.Last)
	assert.True(t, s.LastUnknown)
	assert.Empty(t, s.WaitingWhy, "the server may have started since")
	assert.NotNil(t, s.Next)
}

// What the server runs is not known, so it is not known what waits.
func TestStateOfARunningRecordThatCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.started("x")
	e.mod("g2")
	e.write("instances/x/runtime/running.json", "{")
	s, err := e.c.State(t.Context(), "x")
	require.ErrorContains(t, err, "running.json")
	assert.True(t, s.WaitingUnknown)
	assert.Empty(t, s.Waiting)
	assert.Equal(t, 30, s.Announce.Minutes)
	e.started("x")
	s = e.state("x")
	assert.False(t, s.WaitingUnknown)
}
