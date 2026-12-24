// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package updates

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/steam"
	"github.com/bzed/dayz-server-operator/internal/units"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func write(t testing.TB, path, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

type env struct {
	t    testing.TB
	data string
	cfg  *config.Config
	e    *Engine
	now  time.Time

	refreshed  [][]string
	refreshErr error
	onRefresh  func()
	launched   []string
	mods       []string      // of the last launch
	countdown  jobs.Timeline // of the last launch
	onNext     func()
	launchErr  error
	onLaunch   func(name string)
	events     []notify.Event
	authNeeded bool
	authMarked bool
	maintained map[string]bool
	history    map[string][]jobs.Entry
	historyErr error
	next       instance.Schedule
	nextErr    error
	logs       []string
}

const instanceYAML = `name: x
product: dayz-stable
map: m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2302, rcon: 2306, query: 27016}
network: host
mods:
  - {local: tools, server: true}
`

func newEnv(t testing.TB, extra string) *env {
	t.Helper()
	data := t.TempDir()
	cfg, err := config.Parse([]byte("paths:\n  data: " + data + "\n"))
	require.NoError(t, err)
	ev := &env{t: t, data: data, cfg: cfg, now: time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC),
		maintained: map[string]bool{}, history: map[string][]jobs.Entry{}, next: instance.Schedule{Known: true}}
	write(t, filepath.Join(data, "site", "site.yaml"), "local_mods:\n  tools: {path: "+filepath.Join(data, "src")+"}\n")
	write(t, filepath.Join(data, "site", "instances", "x", "instance.yaml"), instanceYAML+extra)
	ev.build("1")
	ev.mod("g1")
	_ = ev.deploy()
	ev.e = &Engine{
		Cfg: cfg, Load: func() (*site.Tree, error) { return site.LoadTree(cfg.Paths.Site) },
		Now: func() time.Time { return ev.now },
		Refresh: func(_ context.Context, names []string) error {
			ev.refreshed = append(ev.refreshed, names)
			if ev.onRefresh != nil {
				ev.onRefresh()
			}
			return ev.refreshErr
		},
		// The job: what it brings to the server, the test does at once.
		Launch: func(_ context.Context, inst *resolve.Instance, mods []string, t jobs.Timeline) error {
			if ev.onLaunch != nil {
				ev.onLaunch(inst.Name)
			}
			if ev.launchErr != nil {
				return ev.launchErr
			}
			ev.launched, ev.mods, ev.countdown = append(ev.launched, inst.Name), mods, t
			return ev.deployOf(inst.Name)
		},
		Notify:            func(_ context.Context, e notify.Event) error { ev.events = append(ev.events, e); return nil },
		SteamAuthRequired: func() bool { return ev.authNeeded },
		MarkAuthRequired:  func() { ev.authMarked = true },
		NextScheduledRestart: func(context.Context, *resolve.Instance) (instance.Schedule, error) {
			if ev.onNext != nil {
				ev.onNext()
			}
			return ev.next, ev.nextErr
		},
		History: func(name string) ([]jobs.Entry, error) { return ev.history[name], ev.historyErr },
		Marked:  func(name string) bool { return ev.maintained[name] },
		Log:     func(f string, a ...any) { ev.logs = append(ev.logs, fmt.Sprintf(f, a...)) },
	}
	return ev
}

func (ev *env) tree() *site.Tree {
	tree, err := site.LoadTree(ev.cfg.Paths.Site)
	require.NoError(ev.t, err)
	return tree
}

func (ev *env) build(id string) {
	ev.t.Helper()
	s := product.ProductStore(ev.cfg.Paths.Cache, "dayz-stable")
	dir, err := s.NewGeneration(id)
	require.NoError(ev.t, err)
	write(ev.t, filepath.Join(dir, "DayZServer"), id)
	require.NoError(ev.t, s.SetCurrent(id))
}

func (ev *env) mod(gen string) {
	ev.t.Helper()
	s := product.LocalModStore(ev.cfg.Paths.Cache, "tools")
	dir, err := s.NewGeneration(gen)
	require.NoError(ev.t, err)
	write(ev.t, filepath.Join(dir, "addons", "a.pbo"), gen)
	require.NoError(ev.t, s.SetCurrent(gen))
}

// deploy records the current generations, like a unit sync does.
func (ev *env) deploy() error { return ev.deployOf("x") }

func (ev *env) deployOf(name string) error {
	inst, err := resolve.Resolve(ev.cfg, ev.tree(), name)
	if err != nil {
		return err
	}
	return units.Record(inst)
}

func (ev *env) check(apply bool) Report {
	ev.t.Helper()
	rep, err := ev.e.Check(ev.t.Context(), apply)
	require.NoError(ev.t, err)
	return rep
}

func (ev *env) outcome(rep Report) Outcome {
	ev.t.Helper()
	require.Len(ev.t, rep.Outcomes, 1)
	return rep.Outcomes[0]
}

func (ev *env) kinds() string {
	var ks []string
	for _, e := range ev.events {
		ks = append(ks, string(e.Kind))
	}
	return strings.Join(ks, ",")
}

func (ev *env) advance(d time.Duration) { ev.now = ev.now.Add(d) }

func TestUpToDateAndTheCheckInterval(t *testing.T) {
	ev := newEnv(t, "")
	o := ev.outcome(ev.check(true))
	require.Equal(t, "none", o.Action, "outcome %+v", o)
	require.Len(t, ev.refreshed, 1)
	require.Empty(t, ev.launched)
	ev.advance(30 * time.Minute)
	ev.check(true)
	assert.Len(t, ev.refreshed, 1, "an instance is only refreshed when its check_interval (1h by default) is due")
	ev.advance(31 * time.Minute)
	ev.check(true)
	assert.Len(t, ev.refreshed, 2, "an hour later it is due again")
}

func TestAutoLaunchesOneAnnouncedJob(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, restart_announce: {minutes: 5, lock: 2, kick: 3, text: MOD UPDATE}}\n")
	ev.mod("g2") // Refresh finds a new generation
	o := ev.outcome(ev.check(false))
	require.Equal(t, "ready", o.Action, "without --apply nothing is restarted")
	require.Empty(t, ev.launched, "without --apply nothing is restarted")
	ev.advance(time.Hour)
	o = ev.outcome(ev.check(true))
	require.Equal(t, "launched", o.Action)
	require.Equal(t, []string{"x"}, ev.launched)
	assert.Equal(t, []string{"@tools"}, ev.mods)
	assert.Equal(t, jobs.Timeline{Minutes: 5, Lock: 3, Kick: 3, Text: "MOD UPDATE"}, ev.countdown, "fitted: the lock is not later than the kick")
	assert.Empty(t, ev.kinds(), "the job sends the notifications")
	assert.Equal(t, "an update restart was started", mustState(t, ev).Instances["x"].Decision)
	assert.True(t, mustState(t, ev).Instances["x"].DecidedAt.Equal(ev.now), "it can be compared with what happened later")
	ev.advance(time.Hour)
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "none", o.Action, "after the update nothing is pending")
	is := mustState(t, ev).Instances["x"]
	assert.Empty(t, is.Pending)
	assert.True(t, is.PendingSince.IsZero(), "state = %+v", is)
	assert.Empty(t, is.Decision, "nothing waits")
}

func TestBatchDelayWindowMinIntervalAndMaxDelay(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, batch_delay: 20m, window: ['06:00-18:00'], min_restart_interval: 4h, max_delay: 10h}\n")
	ev.mod("g2")
	o := ev.outcome(ev.check(true))
	require.Equal(t, "waiting", o.Action, "first detection waits for more updates")
	require.Contains(t, o.Reason, "batch_delay")
	assert.Equal(t, o.Reason, mustState(t, ev).Instances["x"].Decision)
	ev.advance(61 * time.Minute) // past the batch delay, inside the window
	o = ev.outcome(ev.check(true))
	require.Equal(t, "launched", o.Action, "%+v", o)
	ev.history["x"] = []jobs.Entry{{Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Result: jobs.PhaseDone, Time: ev.now}}
	ev.mod("g3")
	ev.advance(time.Hour)
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action, "a second update within 4 h is batched")
	assert.Contains(t, o.Reason, "min_restart_interval")
	ev.advance(4 * time.Hour) // 19:00, outside the window
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action, "outside the window")
	assert.Contains(t, o.Reason, "window")
	ev.advance(6 * time.Hour) // pending for more than max_delay
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "launched", o.Action, "max_delay applies even outside the window")
	assert.Contains(t, o.Reason, "max_delay")
}

func TestAScheduledRestartIsUsedInstead(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, apply_with_scheduled_restart: true}\n")
	ev.mod("g2")
	ev.next = instance.Schedule{Next: ev.now.Add(2 * time.Hour), Known: true}
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action)
	assert.Contains(t, o.Reason, "scheduled restart")
}

func TestNotifyAndManualPolicies(t *testing.T) {
	ev := newEnv(t, "updates: {policy: notify}\nnotify: {discord: [admins]}\n")
	ev.mod("g2")
	o := ev.outcome(ev.check(true))
	require.Equal(t, "notified", o.Action)
	require.Equal(t, "mod_update_detected", ev.kinds())
	require.Empty(t, ev.launched)
	require.NotNil(t, ev.events[0].Targets, "the instance's webhooks are used")
	assert.Equal(t, "admins", (*ev.events[0].Targets)[0], "the instance's webhooks are used")
	ev.advance(2 * time.Hour)
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "recorded", o.Action, "the same pending set is told once")
	assert.Len(t, ev.events, 1, "the same pending set is told once: %s", ev.kinds())
	ev.mod("g3")
	ev.advance(2 * time.Hour)
	ev.check(true)
	assert.Len(t, ev.events, 2, "a changed set is told again: %s", ev.kinds())

	ev = newEnv(t, "updates: {policy: manual}\n")
	ev.mod("g2")
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "recorded", o.Action, "manual only records")
	assert.Empty(t, ev.events, "manual only records")
	assert.Empty(t, ev.launched, "manual only records")
	assert.Equal(t, 1, mustState(t, ev).Pending()["x"], "pending updates are counted for the exporter")
}

func mustState(t testing.TB, ev *env) State {
	t.Helper()
	st, err := LoadState(StatePath(ev.cfg))
	require.NoError(t, err)
	return st
}

func TestANewServerBuildIsNeverApplied(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.build("2")
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "recorded", o.Action, "D7: a build is reported, not applied")
	assert.Contains(t, o.Reason, "server build")
	assert.Empty(t, ev.launched)
	assert.Zero(t, mustState(t, ev).Pending()["x"], "a pending build is not a mod update")
	assert.Empty(t, mustState(t, ev).Instances["x"].Decision, "no mod waits")
}

func TestSteamAuthPausesEverything(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	ev.authNeeded = true
	rep := ev.check(true)
	require.True(t, rep.Paused)
	require.Empty(t, ev.refreshed)
	require.Empty(t, ev.launched)
	require.Equal(t, "steam_login_required", ev.kinds())
	ev.advance(time.Hour)
	ev.check(true)
	assert.Len(t, ev.events, 1, "one notification, then a reminder after hours: %s", ev.kinds())
	ev.advance(6 * time.Hour)
	ev.check(true)
	assert.Len(t, ev.events, 2, "the reminder: %s", ev.kinds())
	ev.authNeeded = false
	ev.advance(time.Hour)
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "launched", o.Action, "after the login the pending update goes ahead")

	// a download that finds the login expired pauses too
	ev = newEnv(t, "updates: {policy: auto}\n")
	ev.refreshErr = fmt.Errorf("%w: run `dzo steam login`", steam.ErrAuthRequired)
	rep = ev.check(true)
	assert.True(t, rep.Paused)
	assert.True(t, ev.authMarked)
	assert.Equal(t, "steam_login_required", ev.kinds())
}

func TestRefreshAndApplyFailures(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.refreshErr = errors.New("steamcmd timed out")
	rep := ev.check(true)
	assert.False(t, rep.Refreshed, "a failed refresh is reported and the check goes on")
	assert.Equal(t, "job_failed", ev.kinds(), "a failed refresh is reported and the check goes on")
	assert.Equal(t, "none", ev.outcome(rep).Action, "a failed refresh is reported and the check goes on")

	ev = newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	ev.launchErr = errors.New("the snapshot failed")
	o := ev.outcome(ev.check(true))
	require.Equal(t, "failed", o.Action)
	require.Error(t, o.Err)
	assert.Equal(t, "job_failed", ev.kinds(), "there is no job that could tell")
	st := mustState(t, ev)
	assert.Len(t, st.Instances["x"].Pending, 1, "the update stays pending")
	assert.Equal(t, "the snapshot failed", st.Instances["x"].LastError, "the update stays pending")
	assert.Equal(t, "the update restart could not be started", st.Instances["x"].Decision)
	ev.launchErr = nil
	ev.advance(time.Hour)
	o = ev.outcome(ev.check(true))
	assert.Equal(t, "launched", o.Action, "the next check tries again")
	assert.Empty(t, mustState(t, ev).Instances["x"].LastError)
}

func TestALaunchThatKeepsFailingIsToldOnce(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	store := jobs.Store{Dir: filepath.Join(t.TempDir(), "db")}
	requests := filepath.Join(store.Dir, "jobs", "requests")
	var says string // "" is the text of the error
	fails := func() string {
		ev.events = nil
		// The temporary file has another name each time.
		ev.launchErr = store.PutRequest(jobs.Request{ID: jobs.NewID(), Instance: "x"})
		require.Error(t, ev.launchErr)
		require.Equal(t, "failed", ev.outcome(ev.check(true)).Action)
		if says == "" {
			says = ev.launchErr.Error()
		}
		assert.Equal(t, says, mustState(t, ev).Instances["x"].LastError)
		ev.advance(time.Hour)
		return ev.kinds()
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(requests), 0o750))
	require.NoError(t, os.Mkdir(requests, 0o500))
	says = "the host has an error: permission denied"
	assert.Equal(t, "job_failed", fails())
	assert.Equal(t, says, ev.events[0].Data["Error"], "without the path")
	first := ev.launchErr.Error()
	assert.Empty(t, fails(), "the same error, an hour later")
	assert.NotEqual(t, first, ev.launchErr.Error(), "its text is another one")
	require.NoError(t, os.Remove(requests))
	write(t, requests, "")
	says = ""
	assert.Equal(t, "job_failed", fails(), "another error")
}

func TestAnInstanceThatDoesNotResolveDoesNotStopTheOthers(t *testing.T) {
	ev := newEnv(t, "")
	write(t, filepath.Join(ev.data, "site", "instances", "bad", "instance.yaml"), "name: bad\nproduct: nope\nmap: m\nmission_source: {git: g, ref: r, path: p}\nports: {game: 1}\nnetwork: host\n")
	rep := ev.check(true)
	var bad, good Outcome
	for _, o := range rep.Outcomes {
		if o.Instance == "bad" {
			bad = o
		} else {
			good = o
		}
	}
	assert.Equal(t, "failed", bad.Action)
	require.Error(t, bad.Err)
	assert.Equal(t, "none", good.Action)
}

func TestStateFile(t *testing.T) {
	ev := newEnv(t, "")
	st, err := LoadState(filepath.Join(ev.data, "nothing"))
	require.NoError(t, err, "a missing state is an empty one")
	assert.NotNil(t, st.Instances, "a missing state is an empty one")
	write(t, StatePath(ev.cfg), "{broken")
	_, err = ev.e.Check(t.Context(), true)
	assert.Error(t, err, "a corrupt state file must not be ignored silently")
}

func TestGCKeepsWhatIsInUse(t *testing.T) {
	ev := newEnv(t, "")
	ev.mod("g2") // current is g2, the unit runs g1
	ev.mod("g3") // current is g3
	old := ev.now.Add(-40 * 24 * time.Hour)
	root := product.LocalModStore(ev.cfg.Paths.Cache, "tools").Root
	for _, g := range []string{"g1", "g2"} {
		require.NoError(t, os.Chtimes(filepath.Join(root, g), old, old))
	}
	removed, err := ev.e.GC(14 * 24 * time.Hour)
	require.NoError(t, err)
	require.Equal(t, []string{"mod @tools/g2"}, removed, "g1 runs, g3 is current, g2 is old and unused")
	for _, g := range []string{"g1", "g3"} {
		assert.DirExists(t, filepath.Join(root, g), "%s must stay", g)
	}
	ev.mod("g4")
	require.NoError(t, os.Chtimes(filepath.Join(root, "g3"), old, old))
	_ = ev.deploy() // the unit now runs g4; g1 and g3 are no longer used
	_ = os.Chtimes(filepath.Join(root, "g1"), old, old)
	removed, _ = ev.e.GC(14 * 24 * time.Hour)
	assert.Len(t, removed, 2)
	removed, _ = ev.e.GC(14 * 24 * time.Hour)
	assert.Empty(t, removed, "nothing left to remove")
}

// started is a start of the server: its render records what it runs.
func (ev *env) started() {
	ev.t.Helper()
	inst, err := resolve.Resolve(ev.cfg, ev.tree(), "x")
	require.NoError(ev.t, err)
	require.NoError(ev.t, units.RecordRunning(inst, units.GensOf(inst)))
}

func TestGCKeepsWhatRuns(t *testing.T) {
	ev := newEnv(t, "")
	ev.started() // g1, build 1
	ev.mod("g2")
	ev.build("2")
	inst, err := resolve.Resolve(ev.cfg, ev.tree(), "x")
	require.NoError(t, err)
	require.NoError(t, resolve.PinBuild(inst.Paths.Runtime, "2"))
	require.NoError(t, ev.deploy()) // `dzo instance apply`: the unit has g2 and build 2 now
	ev.now = time.Now().Add(time.Hour)
	removed, err := ev.e.GC(0)
	require.NoError(t, err)
	assert.Empty(t, removed, "the server still runs g1 and build 1")

	ev.started()
	removed, err = ev.e.GC(0)
	require.NoError(t, err)
	assert.Equal(t, []string{"mod @tools/g1", "product dayz-stable/1"}, removed)
}

func TestGCKeepsARunningModThatLeftTheList(t *testing.T) {
	ev := newEnv(t, "")
	ev.started()
	yaml := filepath.Join(ev.data, "site", "instances")
	write(t, filepath.Join(yaml, "y", "instance.yaml"), strings.NewReplacer("name: x", "name: y", "2302", "2402", "2306", "2406", "27016", "27116").Replace(instanceYAML))
	without, _, _ := strings.Cut(instanceYAML, "mods:")
	write(t, filepath.Join(yaml, "x", "instance.yaml"), without)
	require.NoError(t, ev.deploy())
	ev.mod("g2")
	ev.now = time.Now().Add(time.Hour)
	removed, err := ev.e.GC(0)
	require.NoError(t, err)
	assert.Empty(t, removed, "x still runs g1, y uses the same mod")
}

func TestGCRemovesNothingWhenAnInstanceIsUnknown(t *testing.T) {
	ev := newEnv(t, "")
	ev.mod("g2")
	ev.mod("g3")
	write(t, filepath.Join(ev.data, "site", "instances", "bad", "instance.yaml"), strings.NewReplacer("name: x", "name: bad", "dayz-stable", "nope", "2302", "2402", "2306", "2406", "27016", "27116").Replace(instanceYAML))
	ev.now = time.Now().Add(time.Hour)
	removed, err := ev.e.GC(0)
	require.ErrorContains(t, err, "nothing was removed")
	assert.Empty(t, removed)
}

// A clone has the pin of its original and no record; an upgrade that died has a pin that is not on record yet.
func TestGCKeepsThePinnedBuild(t *testing.T) {
	ev := newEnv(t, "")
	ev.build("2")
	ev.build("3")
	inst, err := resolve.Resolve(ev.cfg, ev.tree(), "x")
	require.NoError(t, err)
	require.NoError(t, resolve.PinBuild(inst.Paths.Runtime, "2"))
	ev.now = time.Now().Add(time.Hour)
	removed, err := ev.e.GC(0)
	require.NoError(t, err)
	assert.Empty(t, removed, "the unit has 1, the pin 2, and 3 is current")

	require.NoError(t, os.Remove(filepath.Join(inst.Paths.Runtime, "generations.json")))
	removed, err = ev.e.GC(0)
	require.NoError(t, err)
	assert.Equal(t, []string{"product dayz-stable/1"}, removed)
}

func TestGCStopsAtARecordItCannotRead(t *testing.T) {
	for _, file := range []string{"generations.json", "running.json", "build"} {
		for name, spoil := range map[string]func(path string) error{
			"unreadable": func(path string) error { return errors.Join(os.RemoveAll(path), os.Mkdir(path, 0o750)) },
			"cut off":    func(path string) error { return os.WriteFile(path, nil, 0o600) },
		} {
			t.Run(file+" "+name, func(t *testing.T) {
				ev := newEnv(t, "")
				ev.started()
				ev.mod("g2")
				ev.mod("g3") // nothing uses g2
				inst, err := resolve.Resolve(ev.cfg, ev.tree(), "x")
				require.NoError(t, err)
				require.NoError(t, spoil(filepath.Join(inst.Paths.Runtime, file)))
				ev.now = time.Now().Add(time.Hour)
				removed, err := ev.e.GC(0)
				require.ErrorContains(t, err, "nothing was removed")
				require.ErrorContains(t, err, file)
				assert.Empty(t, removed)
			})
		}
	}
}

func TestAnUpdateStaysPendingUntilTheServerRunsIt(t *testing.T) {
	ev := newEnv(t, "updates: {policy: manual}\n")
	ev.started()
	ev.mod("g2")
	ev.build("2")
	require.NoError(t, ev.deploy()) // `dzo instance apply`
	assert.Equal(t, []string{"@tools", "build"}, ev.outcome(ev.check(false)).Pending)
	ev.started()
	ev.advance(2 * time.Hour)
	assert.Equal(t, []string{"build"}, ev.outcome(ev.check(false)).Pending)
}

func TestAnnouncementDefaultsText(t *testing.T) {
	inst := &resolve.Instance{}
	assert.Equal(t, "MOD UPDATE! Restart", timeline(inst).Text, "default text")
	inst.Updates.RestartAnnounce.Text = "Patching"
	assert.Equal(t, "Patching", timeline(inst).Text, "configured text")
}

// second adds the server y with the same settings as x.
func (ev *env) second(extra string) {
	ev.t.Helper()
	yaml := strings.NewReplacer("name: x", "name: y", "2302", "2402", "2306", "2406", "27016", "27116").Replace(instanceYAML)
	write(ev.t, filepath.Join(ev.data, "site", "instances", "y", "instance.yaml"), yaml+extra)
	require.NoError(ev.t, ev.deployOf("y"))
}

func entry(kind jobs.Kind, reason jobs.Reason, result jobs.Phase, at time.Time) jobs.Entry {
	return jobs.Entry{Kind: kind, Reason: reason, Result: result, Time: at}
}

func TestDueToleratesTimerJitter(t *testing.T) {
	ev := newEnv(t, "") // check_interval 1h
	ev.check(true)
	ev.advance(50 * time.Minute)
	ev.check(true)
	require.Len(t, ev.refreshed, 1)
	ev.advance(9*time.Minute + 30*time.Second)
	ev.check(true)
	assert.Len(t, ev.refreshed, 2, "59m30s is an hour, the timer has jitter")

	ev = newEnv(t, "updates: {check_interval: 8m}\n") // a quarter of it, not 5 minutes
	ev.check(true)
	ev.advance(5 * time.Minute)
	ev.check(true)
	require.Len(t, ev.refreshed, 1)
	ev.advance(time.Minute)
	ev.check(true)
	assert.Len(t, ev.refreshed, 2)
}

func TestWaitingIsComputedOnEveryRun(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, check_interval: 24h}\n")
	ev.check(true)
	ev.mod("g2") // `dzo mod update`, long before the check is due
	ev.advance(time.Hour)
	require.Equal(t, "ready", ev.outcome(ev.check(false)).Action)
	require.NoError(t, ev.deploy()) // and a restart installs it
	ev.advance(time.Hour)
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "none", o.Action, "%+v", o)
	assert.Empty(t, ev.launched)
	assert.Len(t, ev.refreshed, 1)
}

func TestWhatTheRefreshBringsIsSeenAtOnce(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.onRefresh = func() { ev.mod("g2") }
	assert.Equal(t, "launched", ev.outcome(ev.check(true)).Action)
}

func TestMaxDelayCountsFromTheLastRestart(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, window: ['06:00-07:00'], max_delay: 10h}\n")
	ev.mod("g2")
	ev.check(true)
	ev.advance(9 * time.Hour)
	require.NoError(t, ev.deploy()) // a restart installs g2
	ev.history["x"] = []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonScheduled, jobs.PhaseDone, ev.now)}
	ev.mod("g3") // and another update comes before the next check
	ev.advance(time.Hour)
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action, "g3 does not wait for 10 hours: %s", o.Reason)
}

func TestPolicyUsesTheTimeOfEachServer(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, quiet_hours: ['20:00-23:00']}\n")
	ev.second("updates: {policy: auto, quiet_hours: ['20:00-23:00']}\n")
	ev.now = time.Date(2026, 10, 1, 19, 50, 0, 0, time.UTC)
	ev.mod("g2")
	ev.onLaunch = func(string) { ev.advance(15 * time.Minute) }
	rep := ev.check(true)
	require.Len(t, rep.Outcomes, 2)
	assert.Equal(t, "launched", rep.Outcomes[0].Action)
	assert.Equal(t, "waiting", rep.Outcomes[1].Action)
	assert.Contains(t, rep.Outcomes[1].Reason, "inside quiet_hours")
}

func TestTheCountdownOfTheUpdateEndsOutsideQuietHours(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, quiet_hours: ['20:00-23:00'], restart_announce: {minutes: 30}}\n")
	ev.now = time.Date(2026, 10, 1, 19, 45, 0, 0, time.UTC)
	ev.mod("g2")
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action)
	assert.Contains(t, o.Reason, "inside quiet_hours")
}

func TestHeldServerIsNotRestarted(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, max_delay: 1h}\n")
	ev.mod("g2")
	ev.history["x"] = []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonScheduled, jobs.PhaseCancelled, ev.now)}
	o := ev.outcome(ev.check(true))
	require.Equal(t, "waiting", o.Action)
	const why = "a restart was cancelled; the updates install at the next restart"
	assert.Equal(t, why, o.Reason)
	assert.Equal(t, why, mustState(t, ev).Instances["x"].Decision)
	ev.advance(2 * time.Hour) // max_delay does not end the hold
	assert.Equal(t, "waiting", ev.outcome(ev.check(true)).Action)
	ev.history["x"] = []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonUpdate, jobs.PhaseFailed, ev.now)}
	assert.Equal(t, "an update restart failed; the updates install at the next restart", ev.outcome(ev.check(true)).Reason)
	assert.Empty(t, ev.launched)
	ev.history["x"] = append([]jobs.Entry{entry(jobs.KindStart, jobs.ReasonManual, jobs.PhaseDone, ev.now)}, ev.history["x"]...)
	assert.Equal(t, "launched", ev.outcome(ev.check(true)).Action)
}

func TestAHistoryThatCannotBeReadRestartsNothing(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	ev.historyErr = errors.New("permission denied")
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "failed", o.Action)
	require.ErrorContains(t, o.Err, "permission denied")
	assert.Empty(t, ev.launched)
}

func TestMarkedServerIsSkipped(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	ev.maintained["x"] = true
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action)
	assert.Equal(t, "the server is in maintenance; the updates install at its next start", o.Reason)
	assert.Empty(t, ev.launched)
	assert.Len(t, ev.refreshed, 1, "downloads still run")
}

func TestBusyIsNotAFailure(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	ev.launchErr = fmt.Errorf("%w; it can be cancelled", &jobs.BusyError{Record: jobs.Record{
		Request: jobs.Request{Instance: "x", Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled}, Phase: jobs.PhaseAnnouncing}})
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action)
	require.NoError(t, o.Err)
	assert.Equal(t, "a restart of x is running (announcing, scheduled)", o.Reason)
	is := mustState(t, ev).Instances["x"]
	assert.Equal(t, o.Reason, is.Decision)
	assert.Empty(t, is.LastError)
}

func TestUnknownScheduleDoesNotDefer(t *testing.T) {
	for name, spoil := range map[string]func(*env){
		"an error": func(ev *env) { ev.next, ev.nextErr = instance.Schedule{}, errors.New("no user bus") },
		"unknown":  func(ev *env) { ev.next = instance.Schedule{} },
	} {
		t.Run(name, func(t *testing.T) {
			ev := newEnv(t, "updates: {policy: auto, apply_with_scheduled_restart: true}\n")
			ev.mod("g2")
			spoil(ev)
			assert.Equal(t, "launched", ev.outcome(ev.check(true)).Action)
			assert.Contains(t, strings.Join(ev.logs, "\n"), "next scheduled restart of x is not known")
		})
	}
}

func TestMinRestartIntervalCountsEveryRestart(t *testing.T) {
	const cfg = "updates: {policy: auto, min_restart_interval: 4h}\n"
	ev := newEnv(t, cfg)
	ev.mod("g2")
	ev.history["x"] = []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonManual, jobs.PhaseDone, ev.now.Add(-10*time.Minute))}
	o := ev.outcome(ev.check(true))
	assert.Equal(t, "waiting", o.Action)
	assert.Contains(t, o.Reason, "min_restart_interval")

	// The restart of a dzo without a history counts until the history has one.
	for name, h := range map[string][]jobs.Entry{
		"none":             nil,
		"a stop":           {entry(jobs.KindStop, jobs.ReasonManual, jobs.PhaseDone, ev.now.Add(-5*time.Minute))},
		"a failed restart": {entry(jobs.KindRestart, jobs.ReasonScheduled, jobs.PhaseFailed, ev.now.Add(-5*time.Minute))},
		"a restart":        {entry(jobs.KindRestart, jobs.ReasonManual, jobs.PhaseDone, ev.now.Add(-5*time.Hour))},
	} {
		t.Run(name, func(t *testing.T) {
			ev := newEnv(t, cfg)
			ev.mod("g2")
			ev.history["x"] = h
			require.NoError(t, State{Instances: map[string]*InstanceState{"x": {LastRestartAt: ev.now.Add(-10 * time.Minute)}}}.Save(StatePath(ev.cfg)))
			o := ev.outcome(ev.check(true))
			if name == "a restart" {
				assert.Equal(t, "launched", o.Action, "the history knows better")
				return
			}
			assert.Equal(t, "waiting", o.Action)
			assert.Contains(t, o.Reason, "min_restart_interval")
		})
	}
}

func TestStateIsSavedAfterEachServer(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.second("updates: {policy: auto}\n")
	ev.mod("g2")
	ev.onLaunch = func(name string) {
		if name == "y" {
			panic("boom")
		}
	}
	require.Panics(t, func() { _, _ = ev.e.Check(t.Context(), true) })
	assert.Equal(t, "an update restart was started", mustState(t, ev).Instances["x"].Decision)
}

func TestAPausedCheckSaysWhyUpdatesWait(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\n")
	ev.mod("g2")
	ev.authNeeded = true
	ev.check(true)
	is := mustState(t, ev).Instances["x"]
	assert.Equal(t, []string{"@tools"}, is.Pending)
	assert.Equal(t, "update restarts are paused until `dzo steam login` succeeds", is.Decision)
	assert.True(t, is.DecidedAt.Equal(ev.now))
}

func TestCrashesDoNotStartMaxDelayAgain(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto, min_restart_interval: 4h, batch_delay: 2h, max_delay: 12h}\n")
	ev.mod("g2")
	start := ev.now
	for hour := 0; hour <= 24 && len(ev.launched) == 0; hour++ {
		if hour%3 == 1 { // the server comes back with its old mods
			ev.history["x"] = append([]jobs.Entry{entry(jobs.KindRestart, jobs.ReasonCrash, jobs.PhaseDone, ev.now)}, ev.history["x"]...)
		}
		ev.check(true)
		if len(ev.launched) == 0 {
			ev.advance(time.Hour)
		}
	}
	require.Len(t, ev.launched, 1)
	assert.Equal(t, 12*time.Hour, ev.now.Sub(start), "max_delay")
}

func TestAStartOfAJobStartsMaxDelayAgain(t *testing.T) {
	for _, reason := range []jobs.Reason{jobs.ReasonManual, jobs.ReasonReboot} {
		ev := newEnv(t, "updates: {policy: auto, window: ['06:00-07:00'], max_delay: 10h}\n")
		ev.mod("g2")
		ev.check(true)
		ev.advance(9 * time.Hour)
		ev.history["x"] = []jobs.Entry{entry(jobs.KindStart, reason, jobs.PhaseDone, ev.now)}
		ev.advance(time.Hour)
		assert.Equal(t, "waiting", ev.outcome(ev.check(true)).Action, reason)
	}
}

func TestAPausedCheckKeepsTheReasonOfThePolicy(t *testing.T) {
	for policy, why := range map[string]string{
		"manual": "policy manual: restart when you are ready",
		"notify": "policy notify; the updates install at the next restart",
	} {
		ev := newEnv(t, "updates: {policy: "+policy+"}\n")
		ev.mod("g2")
		ev.authNeeded = true
		ev.check(true)
		assert.Equal(t, why, mustState(t, ev).Instances["x"].Decision, policy)
		assert.NotContains(t, ev.kinds(), "mod_update_detected", policy)
	}
}

func TestAPausedCheckDropsTheOldReasonOfAServerThatDoesNotResolve(t *testing.T) {
	ev := newEnv(t, "")
	write(t, filepath.Join(ev.data, "site", "instances", "bad", "instance.yaml"), "name: bad\nproduct: nope\nmap: m\nmission_source: {git: g, ref: r, path: p}\nports: {game: 1}\nnetwork: host\n")
	old := State{Instances: map[string]*InstanceState{"bad": {Decision: "an update restart was started"}}}
	require.NoError(t, old.Save(StatePath(ev.cfg)))
	ev.authNeeded = true
	ev.check(true)
	assert.Empty(t, mustState(t, ev).Instances["bad"].Decision, "nothing waits")

	old.Instances["bad"].Pending = []string{"@tools"}
	require.NoError(t, old.Save(StatePath(ev.cfg)))
	ev.check(true)
	assert.Equal(t, "the configuration of the server is not valid", mustState(t, ev).Instances["bad"].Decision)
}

func TestTheMarkAndTheHoldAreReadAgainBeforeTheLaunch(t *testing.T) {
	for name, tc := range map[string]struct {
		happens func(*env)
		why     string
	}{
		"a stop": {func(ev *env) { ev.maintained["x"] = true }, "the server is in maintenance; the updates install at its next start"},
		"a cancel": {func(ev *env) {
			ev.history["x"] = []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonScheduled, jobs.PhaseCancelled, ev.now)}
		}, "a restart was cancelled; the updates install at the next restart"},
	} {
		t.Run(name, func(t *testing.T) {
			ev := newEnv(t, "updates: {policy: auto, apply_with_scheduled_restart: true}\n")
			ev.mod("g2")
			ev.onNext = func() { tc.happens(ev) } // while the check decides
			o := ev.outcome(ev.check(true))
			assert.Equal(t, "waiting", o.Action)
			assert.Equal(t, tc.why, o.Reason)
			assert.Empty(t, ev.launched)
		})
	}
}

func TestALaunchThatFailsIsToldOncePerError(t *testing.T) {
	ev := newEnv(t, "updates: {policy: auto}\nnotify: {discord: [admins]}\n")
	ev.mod("g2")
	ev.launchErr = errors.New("systemd-run: no bus")
	ev.check(true)
	require.Equal(t, "job_failed", ev.kinds())
	assert.Equal(t, "x", ev.events[0].Instance)
	assert.Equal(t, map[string]any{"Job": "mod update of x", "Error": "systemd-run: no bus"}, ev.events[0].Data)
	require.NotNil(t, ev.events[0].Targets)
	assert.Equal(t, []string{"admins"}, *ev.events[0].Targets)
	ev.advance(time.Hour)
	ev.check(true)
	assert.Len(t, ev.events, 1, "the same error")
	ev.launchErr = errors.New("systemd-run: unit exists")
	ev.advance(time.Hour)
	ev.check(true)
	assert.Len(t, ev.events, 2, "another error")

	ev.launchErr = &jobs.BusyError{Record: jobs.Record{Request: jobs.Request{Instance: "x"}}}
	ev.advance(time.Hour)
	ev.check(true)
	assert.Len(t, ev.events, 2, "a running job is no failure")
}
