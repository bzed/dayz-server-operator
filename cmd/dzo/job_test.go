// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/backup"
	"github.com/bzed/dayz-server-operator/internal/btrfs"
	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// jobEnv is the site of the server x with the mod @tools, deployed with the generation g1 and build 1,
// hooks that note their calls, and a systemctl in PATH that starts and stops the server.
type jobEnv struct {
	t       *testing.T
	data    string
	cfgPath string
	cfg     *config.Config
	store   jobs.Store
	ctl     string // the files of the fake systemctl: state, log, and what is to fail
}

// systemd starts the unit that it loaded at the last reload, not the one on disk. Its first command is the
// render, which records the generations of the unit; that is all of a start that happens here.
const fakeSystemctl = `#!/bin/sh
cd "$(dirname "$0")" || exit 1
echo "$@" >> log
[ -e "killed-in-$2" ] && { kill -TERM $PPID; exec sleep 60; }
for a in "$@"; do
	case $a in
	show)
		case "$*" in
		*dzo-job@*) [ -e job ] && echo ActiveState=active || echo ActiveState=inactive ;;
		*dzo-serve.service*) [ -e serve ] && echo ActiveState=active || echo ActiveState=inactive ;;
		*) echo "ActiveState=$(cat state)" ;;
		esac
		exit 0 ;;
	reload)
		flock -n UNITSLOCK true || echo "reload below the lock of the units" >> log
		[ -e serve-reload-fails ] && { echo no; exit 1; }
		exit 0 ;;
	start)
		gens=$(sed -n 's/^ExecStartPre=.*--generations=//p' loaded | tr '_-' '/+' | awk '{ while (length($0) % 4) $0 = $0 "="; print }')
		[ -z "$gens" ] || echo "$gens" | base64 -d > RUNTIME/running.json
		[ -e start-fails ] && { echo failed > state; exit 1; }
		echo active > state; exit 0 ;;
	enable)
		[ -e enable-fails ] && { echo no enable; exit 1; }
		case "$*" in *--now*dzo-serve.service*) : > serve ;; esac
		exit 0 ;;
	disable)
		[ -e disable-fails ] && { echo no disable; exit 1; }
		exit 0 ;;
	stop) [ -e stop-hangs ] && exec sleep 60; echo inactive > state; exit 0 ;;
	daemon-reload)
		[ -e reload-fails ] && { echo no reload; exit 1; }
		cp UNIT loaded 2>/dev/null || rm -f loaded
		exit 0 ;;
	esac
done
exit 0
`

func newJobEnv(t *testing.T, data string) *jobEnv {
	t.Helper()
	isolatedHome(t)
	cfgPath, _, _ := renderSetupIn(t, data)
	e := &jobEnv{t: t, data: data, cfgPath: cfgPath, cfg: loadCfg(t, cfgPath), ctl: t.TempDir()}
	e.store = jobs.Store{Dir: e.cfg.Paths.DB}
	q, _ := userDirs()
	writeFile(t, filepath.Join(e.ctl, "systemctl"), strings.NewReplacer("UNIT", filepath.Join(q, "dzo-x.container"),
		"RUNTIME", filepath.Join(data, "instances", "x", "runtime"),
		"UNITSLOCK", filepath.Join(e.cfg.Paths.DB, "units.lock")).Replace(fakeSystemctl))
	require.NoError(t, os.Chmod(filepath.Join(e.ctl, "systemctl"), 0o755)) //nolint:gosec // test fixture, needs to run
	t.Setenv("PATH", e.ctl+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.setState("inactive")

	writeFile(t, filepath.Join(data, "site", "site.yaml"), "local_mods:\n  tools: {path: "+data+"/src}\n")
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"mods: [{local: tools, server: true}]\nhooks: {pre_update: [hooks/pre_update.sh], post_update: [hooks/post_update.sh]}\n")
	for _, h := range []string{"pre_update", "post_update"} {
		writeHook(t, data, h+".sh", "cat >> "+e.marks()+"\necho >> "+e.marks())
	}
	e.mod("g1")
	// As the first render does.
	if ok, _ := btrfs.IsBtrfs(data); ok {
		require.NoError(t, os.MkdirAll(filepath.Join(data, "instances"), 0o750))
		require.NoError(t, btrfs.CreateSubvolume(filepath.Join(data, "instances", "x")))
	}
	e.apply()
	e.started()
	return e
}

func (e *jobEnv) yaml() string {
	return filepath.Join(e.data, "site", "instances", "x", "instance.yaml")
}
func (e *jobEnv) marks() string { return filepath.Join(e.data, "marks") }

func (e *jobEnv) mod(gen string) {
	e.t.Helper()
	s := product.LocalModStore(e.cfg.Paths.Cache, "tools")
	dir, err := s.NewGeneration(gen)
	require.NoError(e.t, err)
	writeFile(e.t, filepath.Join(dir, "addons", "a.pbo"), gen)
	require.NoError(e.t, s.SetCurrent(gen))
}

func (e *jobEnv) apply() {
	e.t.Helper()
	out, err := runCmd(e.t, "instance", "apply", "x", "--config", e.cfgPath)
	require.NoError(e.t, err, "apply: %s", out)
}

// started is a start of the server with the unit as it is.
func (e *jobEnv) started() {
	e.t.Helper()
	require.NoError(e.t, units.RecordRunning(e.inst(), units.GensOf(e.inst())))
}

func (e *jobEnv) inst() *resolve.Instance {
	e.t.Helper()
	_, inst, err := loadInstance(e.cfgPath, "x")
	require.NoError(e.t, err)
	return inst
}

func (e *jobEnv) setState(s string) { writeFile(e.t, filepath.Join(e.ctl, "state"), s+"\n") }

func (e *jobEnv) state() string {
	b, _ := os.ReadFile(filepath.Join(e.ctl, "state"))
	return strings.TrimSpace(string(b))
}

// let makes the fake systemctl fail or hang, or not any more.
func (e *jobEnv) let(what string, on bool) {
	if p := filepath.Join(e.ctl, what); on {
		writeFile(e.t, p, "")
	} else {
		require.NoError(e.t, os.Remove(p))
	}
}

func (e *jobEnv) calls() string {
	b, _ := os.ReadFile(filepath.Join(e.ctl, "log"))
	return string(b)
}

// hooked returns what the hooks were given.
func (e *jobEnv) hooked() string {
	b, _ := os.ReadFile(e.marks())
	return string(b)
}

func (e *jobEnv) unit() string {
	q, _ := userDirs()
	b, err := os.ReadFile(filepath.Join(q, "dzo-x.container")) //nolint:gosec // test fixture
	require.NoError(e.t, err)
	return string(b)
}

// loaded is the unit that systemd would start.
func (e *jobEnv) loaded() string {
	b, _ := os.ReadFile(filepath.Join(e.ctl, "loaded"))
	return string(b)
}

func (e *jobEnv) pin() string {
	b, _ := os.ReadFile(resolve.BuildPinFile(e.inst().Paths.Runtime))
	return strings.TrimSpace(string(b))
}

// snapshots are the reasons of the snapshots.
func (e *jobEnv) snapshots() []string {
	e.t.Helper()
	index, err := backup.ReadIndex(filepath.Join(e.data, "snapshots", "x"))
	require.NoError(e.t, err)
	var out []string
	for _, s := range index {
		out = append(out, string(s.Reason))
	}
	return out
}

// request puts a request there, as the launcher does.
func (e *jobEnv) request(r jobs.Request) string {
	e.t.Helper()
	r.ID, r.Instance = jobs.NewID(), "x"
	require.NoError(e.t, e.store.PutRequest(r))
	return r.ID
}

func (e *jobEnv) record() jobs.Record {
	e.t.Helper()
	r, _, err := e.store.Load("x")
	require.NoError(e.t, err)
	return r
}

func (e *jobEnv) log() string {
	b, _ := os.ReadFile(e.store.LogPath("x"))
	return string(b)
}

func (e *jobEnv) history() []jobs.Entry {
	e.t.Helper()
	h, err := e.store.History("x", 0)
	require.NoError(e.t, err)
	return h
}

// progress is the record of a job that a Down works on. A crash after a point is an error of finish, and
// what Down does then must not matter.
type progress struct {
	points     []string
	crashAfter string
}

var errCrash = errors.New("crashed")

func (p *progress) run(ctx context.Context, f downFunc, r jobs.Record) ([]string, error) {
	r.Points = slices.Clone(p.points)
	return f(ctx, r, func(s string) bool { return slices.Contains(p.points, s) }, func(s string) error {
		if s == p.crashAfter {
			p.crashAfter = ""
			return errCrash // the work is done, but not on record
		}
		p.points = append(p.points, s)
		return nil
	})
}

// steps are the finished points without the note of the mods.
func (p *progress) steps() []string {
	return slices.DeleteFunc(slices.Clone(p.points), func(s string) bool { return strings.HasPrefix(s, "mods:") })
}

func (e *jobEnv) deploy() downFunc {
	c, _ := testCmd()
	return deployFunc(c, e.cfg, e.cfgPath, "x", instance.Lifecycle{UserMode: true}, func(string) {})
}

func (e *jobEnv) upgrade() downFunc {
	c, _ := testCmd()
	return upgradeFunc(c, e.cfg, e.cfgPath, "x", instance.Lifecycle{UserMode: true})
}

func TestDeployAfterApplyTakesSnapshotAndHooks(t *testing.T) {
	check := func(t *testing.T, data string, snapshots []string) {
		t.Helper()
		e := newJobEnv(t, data)
		e.mod("g2")
		e.apply() // the unit has g2, the server still runs g1
		require.Empty(t, units.Pending(e.inst()))
		var p progress
		mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
		require.NoError(t, err)
		assert.Equal(t, []string{"@tools"}, mods)
		assert.Equal(t, []string{"pre_update", "snapshot", "units", "post_update"}, p.steps())
		assert.Equal(t, []string{
			`{"instance":"x","point":"pre_update","extra":{"pending":["@tools"]}}`,
			`{"instance":"x","point":"post_update","extra":{"applied":["@tools"]}}`,
		}, strings.Fields(e.hooked()))
		assert.Equal(t, snapshots, e.snapshots())
	}
	t.Run("without btrfs", func(t *testing.T) {
		data := t.TempDir()
		if ok, _ := btrfs.IsBtrfs(data); ok {
			t.Skip("the temp dir is on btrfs")
		}
		check(t, data, nil)
	})
	t.Run("btrfs", func(t *testing.T) { check(t, btrfsData(t), []string{"mod_update"}) })
}

func TestDeployWithNothingWaiting(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	installBuild(t, e.data, "2")
	require.NoError(t, product.ProductStore(e.cfg.Paths.Cache, "dayz-stable").SetCurrent("2"))
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"params: {limitFPS: 77}\n")
	var p progress
	mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
	require.NoError(t, err)
	assert.Empty(t, mods)
	assert.Equal(t, []string{"units"}, p.points, "no hook and no snapshot, a new build waits for an upgrade")
	assert.Empty(t, e.hooked())
	assert.Contains(t, e.unit(), "-limitFPS=77", "a restart applies the configuration")
	assert.Equal(t, "1", e.pin())
}

// The unit of the server is read. That a timer is not on is no reason to leave the server down.
func TestDeployWithATimerThatIsNotEnabled(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"restarts: {schedule: [\"04:00\"]}\n")
	e.let("enable-fails", true)
	c, errs := testCmd()
	mods, err := new(progress).run(t.Context(), deployFunc(c, e.cfg, e.cfgPath, "x", instance.Lifecycle{UserMode: true}, func(string) {}), jobs.Record{})
	require.NoError(t, err)
	assert.Equal(t, []string{"@tools"}, mods)
	assert.Contains(t, errs.String(), "no enable")
}

func TestDeployResumedSkipsHookAndSnapshot(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	e.let("reload-fails", true)
	var p progress
	_, err := p.run(t.Context(), e.deploy(), jobs.Record{})
	require.ErrorContains(t, err, "daemon-reload")
	assert.Equal(t, []string{"pre_update", "snapshot"}, p.steps(), "the unit is not switched before systemd knows it")
	e.let("reload-fails", false)
	reloads := strings.Count(e.calls(), "daemon-reload")
	mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
	require.NoError(t, err)
	assert.Equal(t, []string{"@tools"}, mods)
	assert.Equal(t, []string{"pre_update", "snapshot", "units", "post_update"}, p.steps())
	assert.Equal(t, 1, strings.Count(e.hooked(), `"pre_update"`))
	assert.Equal(t, 1, strings.Count(e.hooked(), `"post_update"`))
	assert.Greater(t, strings.Count(e.calls(), "daemon-reload"), reloads,
		"the second run finds no unit to write, but systemd may not know what the first wrote")
}

// After the switch the unit says what is current, so nothing but the record of the job knows what it brought,
// if the server never started since dzo records what runs.
func TestDeployResumedKnowsWhatItInstalled(t *testing.T) {
	for _, running := range []bool{true, false} {
		for _, point := range []string{"pre_update", "snapshot", "units", "post_update"} {
			t.Run(point+map[bool]string{true: "", false: " without a running record"}[running], func(t *testing.T) {
				e := newJobEnv(t, t.TempDir())
				if !running {
					require.NoError(t, os.Remove(filepath.Join(e.inst().Paths.Runtime, "running.json")))
				}
				e.mod("g2")
				p := progress{crashAfter: point}
				_, err := p.run(t.Context(), e.deploy(), jobs.Record{})
				require.ErrorIs(t, err, errCrash)
				mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
				require.NoError(t, err)
				assert.Equal(t, []string{"@tools"}, mods)
				assert.Equal(t, []string{"pre_update", "snapshot", "units", "post_update"}, p.steps())
				assert.Contains(t, e.hooked(), `"applied":["@tools"]`)
			})
		}
	}
}

// A shutdown in the middle: the switch goes on to its end, the hook after it is left for the next process.
func TestDeployIsNotCutOffInTheSwitch(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	var p progress
	ctx, cancel := context.WithCancel(t.Context())
	down := func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
		return e.deploy()(ctx, r, done, func(s string) error {
			if s == "snapshot" { // right before the switch
				cancel()
			}
			return finish(s)
		})
	}
	_, err := p.run(ctx, down, jobs.Record{})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, []string{"pre_update", "snapshot", "units"}, p.steps())
	assert.Contains(t, e.unit(), "/tools/g2:")
	assert.Contains(t, e.calls(), "daemon-reload")
	_, err = p.run(t.Context(), e.deploy(), jobs.Record{})
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(e.hooked(), `"post_update"`))
}

func TestDeployResumedAfterTheSwitchIgnoresNewerMods(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	p := progress{}
	_, err := p.run(t.Context(), e.deploy(), jobs.Record{}) // nothing waits
	require.NoError(t, err)
	e.mod("g2") // arrives while the job is restarted
	mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
	require.NoError(t, err)
	assert.Empty(t, mods, "the unit still has g1")
	assert.Empty(t, e.hooked())
}

func TestDeployStopsBeforeItChangesAnything(t *testing.T) {
	t.Run("a hook fails", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		before := e.unit()
		e.mod("g2")
		writeHook(t, e.data, "pre_update.sh", "exit 1")
		var p progress
		_, err := p.run(t.Context(), e.deploy(), jobs.Record{})
		require.ErrorContains(t, err, "nothing was changed")
		assert.Empty(t, p.points)
		assert.Equal(t, before, e.unit())
	})
	t.Run("a mod is not downloaded", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		before := e.unit()
		b, err := os.ReadFile(e.yaml())
		require.NoError(t, err)
		writeFile(t, e.yaml(), strings.Replace(string(b), "mods: [", "mods: [{id: 77}, ", 1))
		var p progress
		_, err = p.run(t.Context(), e.deploy(), jobs.Record{})
		require.ErrorContains(t, err, "not installed completely")
		assert.Equal(t, before, e.unit(), "a sync would remove the unit, and the server could not start")
	})
}

// upgradeEnv has build 2 installed, and a note of the units that a test can block: then no unit is synced.
func upgradeEnv(t *testing.T, data string) (e *jobEnv, breakSync func(bool)) {
	t.Helper()
	e = newJobEnv(t, data)
	installBuild(t, data, "2")
	note := filepath.Join(e.cfg.Paths.DB, "units.unapplied.json")
	return e, func(on bool) {
		require.NoError(t, os.RemoveAll(note))
		if on {
			writeFile(t, filepath.Join(note, "file"), "a file cannot replace a directory")
		}
	}
}

func upgradeTo2() jobs.Record {
	return jobs.Record{Request: jobs.Request{Build: "2", PrevBuild: "1", Reason: jobs.ReasonUpgrade}}
}

func TestUpgradeStepRestoresThePin(t *testing.T) {
	e, breakSync := upgradeEnv(t, t.TempDir())
	breakSync(true)
	var p progress
	_, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
	require.ErrorContains(t, err, "units.unapplied.json")
	assert.Equal(t, "1", e.pin())
	assert.Equal(t, []string{"pre_update", "snapshot"}, p.steps())

	t.Run("resumed", func(t *testing.T) { // the process died after it had set the pin
		require.NoError(t, resolve.PinBuild(e.inst().Paths.Runtime, "2"))
		_, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
		require.ErrorContains(t, err, "units.unapplied.json")
		assert.Equal(t, "1", e.pin())
	})
	t.Run("resumed with a broken site", func(t *testing.T) {
		require.NoError(t, resolve.PinBuild(e.inst().Paths.Runtime, "2"))
		b, err := os.ReadFile(e.yaml())
		require.NoError(t, err)
		writeFile(t, e.yaml(), "name: x\nbogus: [\n")
		_, err = p.run(t.Context(), e.upgrade(), upgradeTo2())
		require.Error(t, err)
		writeFile(t, e.yaml(), string(b))
		assert.Equal(t, "1", e.pin())
	})
	t.Run("and goes on", func(t *testing.T) {
		breakSync(false)
		_, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
		require.NoError(t, err)
		assert.Equal(t, "2", e.pin())
		assert.Contains(t, e.unit(), "/dayz-stable/2:/dayz")
		assert.Equal(t, 1, strings.Count(e.hooked(), `"pre_update"`))
	})
}

func TestUpgradePutsTheUnitBackToo(t *testing.T) {
	e, _ := upgradeEnv(t, t.TempDir())
	e.let("reload-fails", true)
	var p progress
	_, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
	require.ErrorContains(t, err, "daemon-reload")
	assert.Equal(t, "1", e.pin())
	assert.Contains(t, e.unit(), "/dayz-stable/1:/dayz", "the next start must not bring build 2")

	// A mark shows that systemd has not read the unit yet. The next failure reads it.
	e.let("reload-fails", false)
	reloads := strings.Count(e.calls(), "daemon-reload")
	_, err = p.run(t.Context(), e.upgrade(), jobs.Record{Request: jobs.Request{Build: "9", PrevBuild: "1"}})
	require.ErrorContains(t, err, "not installed")
	assert.NotContains(t, err.Error(), "stays down")
	assert.Greater(t, strings.Count(e.calls(), "daemon-reload"), reloads)
	g, _ := units.Applied(e.inst())
	assert.Equal(t, "1", g.Build)
}

func TestUpgradeRefusesABadRequest(t *testing.T) {
	e, _ := upgradeEnv(t, t.TempDir())
	for name, tc := range map[string]struct {
		r    jobs.Request
		want string
	}{
		"not installed":     {jobs.Request{Build: "9", PrevBuild: "1"}, `build "9" of dayz-stable is not installed`},
		"no previous build": {jobs.Request{Build: "2"}, "build to go back to"},
		"wipe, no snapshot": {jobs.Request{Build: "2", PrevBuild: "1", Wipe: true}, "no wipe without a snapshot"},
	} {
		if ok, _ := btrfs.IsBtrfs(e.data); ok && tc.r.Wipe {
			continue
		}
		world := filepath.Join(e.inst().Paths.Storage, "storage_1", "data.bin")
		writeFile(t, world, "world")
		var p progress
		_, err := p.run(t.Context(), e.upgrade(), jobs.Record{Request: tc.r})
		require.ErrorContains(t, err, tc.want, name)
		assert.Equal(t, "1", e.pin(), name)
		assert.FileExists(t, world, name)
	}
}

func TestUpgradeWithAWipe(t *testing.T) {
	for _, crash := range []string{"", "destructive", "wipe", "units"} {
		t.Run("crash after "+crash, func(t *testing.T) {
			e, _ := upgradeEnv(t, btrfsData(t))
			world := filepath.Join(e.inst().Paths.Storage, "storage_1", "data.bin")
			writeFile(t, world, "world")
			e.mod("g2")
			r := upgradeTo2()
			r.Wipe = true
			p := progress{crashAfter: crash}
			mods, err := p.run(t.Context(), e.upgrade(), r)
			if crash != "" {
				require.ErrorIs(t, err, errCrash)
				mods, err = p.run(t.Context(), e.upgrade(), r)
			}
			require.NoError(t, err)
			assert.Equal(t, []string{"@tools"}, mods, "an upgrade brings the waiting mods too")
			assert.Equal(t, []string{"pre_update", "snapshot", "destructive", "wipe", "units", "post_update"}, p.steps())
			assert.NoFileExists(t, world)
			assert.Equal(t, "2", e.pin())
			want := []string{"update", "destructive"}
			if crash == "destructive" {
				want = append(want, "destructive")
			}
			assert.ElementsMatch(t, want, e.snapshots())
			dirs, _ := filepath.Glob(filepath.Join(e.data, "snapshots", "x", "*-destructive*", "storage", "empty.m", "storage_1", "data.bin"))
			assert.Len(t, dirs, len(want)-1, "every destructive snapshot has the world")
		})
	}
}

// An upgrade installs the waiting mods too, so a policy that wants a snapshot before those gets one.
func TestUpgradeTakesTheSnapshotOfAModUpdate(t *testing.T) {
	e, _ := upgradeEnv(t, btrfsData(t))
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"backup: {before: [mod_update]}\n")
	e.mod("g2")
	var p progress
	_, err = p.run(t.Context(), e.upgrade(), upgradeTo2())
	require.NoError(t, err)
	assert.Equal(t, []string{"mod_update"}, e.snapshots())
}

// jobClock is a clock that only its sleeps move.
type jobClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *jobClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *jobClock) sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(100 * time.Microsecond): // a step beside it gets its turn
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type commandFunc func(cmd string) (string, error)

func (f commandFunc) Command(_ context.Context, cmd string) (string, error) { return f(cmd) }

// quickRunner is the runner of x on a clock that only its sleeps move. said is what went to RCon; heard is
// called before that, sent are the notifications.
func (e *jobEnv) quickRunner(heard func(cmd string)) (r jobs.Runner, said *[]string, sent *[]notify.Event) {
	c, _ := testCmd()
	r = jobRunner(c, e.cfg, e.cfgPath, "x")
	clk := &jobClock{t: time.Now()}
	r.Now, r.Sleep = clk.now, clk.sleep
	said, sent = &[]string{}, &[]notify.Event{}
	r.Steps.Dial = func(context.Context) (instance.Commander, error) {
		return commandFunc(func(cmd string) (string, error) {
			*said = append(*said, cmd)
			if heard != nil {
				heard(cmd)
			}
			return "", nil
		}), nil
	}
	r.Event = func(_ context.Context, ev notify.Event) { *sent = append(*sent, ev) }
	return r, said, sent
}

func (e *jobEnv) breakSite() { writeFile(e.t, e.yaml(), "name: x\nbogus: [\n") }

func TestJobWithABrokenSite(t *testing.T) {
	restart := jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Timeline: jobs.Timeline{Minutes: 5, Lock: 2, Kick: 1}}
	for name, broken := range map[string]func(e *jobEnv){
		"the site":          (*jobEnv).breakSite,
		"the configuration": func(e *jobEnv) { writeFile(e.t, e.cfgPath, "paths: [\n") },
		"a mod not downloaded": func(e *jobEnv) {
			b, err := os.ReadFile(e.yaml())
			require.NoError(e.t, err)
			writeFile(e.t, e.yaml(), strings.Replace(string(b), "mods: [", "mods: [{id: 77}, ", 1))
		},
	} {
		t.Run("in the countdown "+name, func(t *testing.T) {
			e := newJobEnv(t, t.TempDir())
			e.setState("active")
			e.mod("g2")
			before := e.unit()
			r, said, _ := e.quickRunner(func(cmd string) {
				if cmd == "#lock" {
					broken(e)
				}
			})
			rec, err := r.Run(t.Context(), "x", e.request(restart))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseFailed, rec.Phase)
			if name == "the configuration" { // it is that of every server
				assert.Contains(t, rec.Error, "not about this server")
				assert.NotContains(t, rec.Error, "yaml")
			} else {
				assert.NotContains(t, rec.Error, "not about this server")
			}
			assert.Contains(t, *said, "#kick -1", "the countdown went on to its end")
			assert.Equal(t, []string{"say -1 The restart was cancelled", "#unlock"}, (*said)[len(*said)-2:])
			assert.NotContains(t, e.calls(), "stop dzo-x.service")
			assert.Equal(t, "active", e.state())
			assert.Equal(t, before, e.unit())
			assert.Len(t, e.history(), 1)
		})
	}
	t.Run("after the stop", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		e.mod("g2")
		before := e.unit()
		r, _, _ := e.quickRunner(nil)
		r.Server = stopThen{r.Server, e.breakSite}
		rec, err := r.Run(t.Context(), "x", e.request(restart))
		require.NoError(t, err)
		assert.Equal(t, jobs.PhaseFailed, rec.Phase)
		assert.Contains(t, rec.Error, "x/instance.yaml")
		assert.Equal(t, "active", e.state(), "the start was tried")
		assert.Equal(t, before, e.unit())
		assert.Empty(t, rec.Installed)
	})
}

// stopThen is a server that something happens to right after its stop.
type stopThen struct {
	jobs.Server
	then func()
}

func (s stopThen) Stop(ctx context.Context, name string) error {
	defer s.then()
	return s.Server.Stop(ctx, name)
}

// A site that is broken from the start: there is no way to tell the players, and nothing can be deployed.
func TestJobDoesNotStopAServerItCannotDeploy(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.setState("active")
	writeFile(t, e.yaml(), "name: x\nbogus: [\n")
	id := e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled})
	_, err := runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
	require.Error(t, err)
	assert.Equal(t, jobs.PhaseFailed, e.record().Phase)
	assert.Contains(t, e.record().Error, "x/instance.yaml")
	assert.NotContains(t, e.calls(), "stop dzo-x.service")

	// A stop is always possible.
	id = e.request(jobs.Request{Kind: jobs.KindStop, Reason: jobs.ReasonManual})
	_, err = runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
	require.NoError(t, err)
	assert.Equal(t, "inactive", e.state())
	_, marked, err := e.store.Mark("x")
	require.NoError(t, err)
	assert.True(t, marked)
}

func exitCode(err error) int {
	var code *exitCodeErr
	switch {
	case err == nil:
		return 0
	case errors.As(err, &code):
		return code.code
	}
	return 1
}

func TestJobExitCodes(t *testing.T) {
	restart := jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}
	t.Run("done", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.mod("g2")
		out, err := runCmd(t, "instance", "job", "x", e.request(restart), "--config", e.cfgPath)
		assert.Equal(t, 0, exitCode(err), out)
		assert.Equal(t, jobs.PhaseDone, e.record().Phase)
		assert.Equal(t, []string{"@tools"}, e.record().Installed)
		assert.Equal(t, "active", e.state())
		require.Len(t, e.history(), 1)
		assert.Equal(t, []string{"@tools"}, e.history()[0].Mods)
	})
	t.Run("cancelled", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		r := restart
		r.Check = true
		id := e.request(r)
		require.NoError(t, e.store.PutControl("x", jobs.Control{JobID: id, Cancel: true, By: "anna"}))
		out, err := runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
		assert.Equal(t, 0, exitCode(err), out)
		assert.Equal(t, jobs.PhaseCancelled, e.record().Phase)
	})
	t.Run("failed", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.breakSite()
		r := restart
		r.Check = true
		out, err := runCmd(t, "instance", "job", "x", e.request(r), "--config", e.cfgPath)
		require.Error(t, err)
		assert.Equal(t, 1, exitCode(err), out)
		assert.Equal(t, jobs.PhaseFailed, e.record().Phase)
	})
	t.Run("no record", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		id := e.request(restart)
		writeFile(t, filepath.Join(e.store.Dir, "jobs", "x.json", "file"), "a file cannot replace a directory")
		_, err := runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
		require.ErrorContains(t, err, "did not begin")
		assert.Equal(t, 1, exitCode(err), "systemd does not start it again")
		assert.NotContains(t, e.calls(), " stop ")
		assert.Contains(t, e.log(), "the record was not saved")
	})
	t.Run("no such job", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		writeFile(t, e.store.LogPath("x"), "the last job\n")
		_, err := runCmd(t, "instance", "job", "x", jobs.NewID(), "--config", e.cfgPath)
		require.ErrorContains(t, err, "nothing was done")
		assert.Equal(t, 1, exitCode(err))
		assert.Equal(t, "the last job\n", e.log(), "the log of the last job stays")
	})
	// systemd starts a job again that ends with anything but 0 and 1.
	t.Run("ended by a signal", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		e.let("stop-hangs", true)
		id := e.request(jobs.Request{Kind: jobs.KindStop, Reason: jobs.ReasonManual})
		rec := jobs.Record{Request: jobs.Request{ID: id, Instance: "x", Kind: jobs.KindStop, Reason: jobs.ReasonManual}, Phase: jobs.PhaseStopping, DownAt: time.Now()}
		require.NoError(t, e.store.Save(rec)) // the countdown is over
		ctx, cancel := context.WithCancel(t.Context())
		root := newRootCmd()
		root.SetOut(&syncBuf{})
		root.SetErr(&syncBuf{})
		root.SetArgs([]string{"instance", "job", "x", id, "--config", e.cfgPath})
		ended := make(chan error, 1)
		go func() { ended <- root.ExecuteContext(ctx) }()
		require.Eventually(t, func() bool { return strings.Contains(e.calls(), "stop dzo-x.service") }, 10*time.Second, 5*time.Millisecond)
		cancel()
		select {
		case err := <-ended:
			assert.Equal(t, 75, exitCode(err))
		case <-time.After(20 * time.Second):
			require.Fail(t, "the job does not end")
		}
		assert.Equal(t, jobs.PhaseStopping, e.record().Phase, "unfinished")

		e.let("stop-hangs", false)
		_, err := runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
		require.NoError(t, err, "the next process goes on")
		assert.Equal(t, jobs.PhaseDone, e.record().Phase)
	})
}

func TestJobLog(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	writeFile(t, e.store.LogPath("x"), "an old job\n")
	id := e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual})
	out, err := runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
	require.NoError(t, err)
	first := e.log()
	assert.NotContains(t, first, "an old job", "a new job begins a new log")
	assert.Contains(t, first, "phase deploying")
	assert.Equal(t, out, first, "the journal gets the same")
	fi, err := os.Stat(e.store.LogPath("x"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	rec := e.record()
	rec.Phase = jobs.PhaseStarting // systemd starts the process again
	require.NoError(t, e.store.Save(rec))
	_, err = runCmd(t, "instance", "job", "x", id, "--config", e.cfgPath)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(e.log(), first), "the same job goes on in its log")
	assert.Contains(t, e.log(), "going on with the restart")
}

func TestJobLogHasNoSecrets(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	writeFile(t, e.cfgPath, "paths:\n  data: "+e.data+"\nnotify:\n  discord: [{name: default, url: \"http://127.0.0.1:1/api/webhooks/4711/t0ken\"}]\n")
	writeFile(t, filepath.Join(e.data, "secrets", "rcon", "x"), "rc0npassw0rd\n")
	e.cfg = loadCfg(t, e.cfgPath)
	require.Equal(t, filepath.Join(e.data, "secrets"), e.cfg.Paths.Secrets)
	e.mod("g2")
	writeHook(t, e.data, "pre_update.sh", "echo rcon is rc0npassw0rd, git is https://bob:s3cret@example.org/m.git; echo bob:s3cret@ rc0npassw0rd >&2; "+
		"echo two at: https://bob:pa@s3cret@example.org/m.git; echo n3wpassw0rd > "+filepath.Join(e.data, "secrets", "rcon", "x")+"; echo rotated: n3wpassw0rd, was rc0npassw0rd")
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), regexp.MustCompile(`git: [^,]+`).ReplaceAllString(string(b), `git: "http://bob:s3cret@127.0.0.1:1/"`))

	secret := func(where, text string) {
		for _, s := range []string{"t0ken", "rc0npassw0rd", "n3wpassw0rd", "s3cret"} {
			assert.NotContains(t, text, s, where)
		}
	}
	_, err = runCmd(t, "instance", "job", "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}), "--config", e.cfgPath)
	require.NoError(t, err)
	assert.Contains(t, e.log(), "rcon is ***, git is https://***@example.org/m.git")
	assert.Contains(t, e.log(), "two at: https://***@example.org/m.git")
	assert.Contains(t, e.log(), "rotated: ***, was ***")
	assert.Contains(t, e.log(), "notification failed")
	secret("the log", e.log())

	// The check fetches the mission.
	e.setState("active")
	_, err = runCmd(t, "instance", "job", "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Check: true}), "--config", e.cfgPath)
	require.Error(t, err)
	assert.Contains(t, e.record().Error, "http://***@127.0.0.1:1/")
	secret("the log", e.log())
	secret("the record", e.record().Error)
}

func TestJobCheckIsADryRun(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	c, out := testCmd()
	check := jobSteps(c, e.cfg, e.cfgPath, "x").Check
	require.NoError(t, check(t.Context()))
	assert.Contains(t, out.String(), "+ init.c (new)")
	assert.NoDirExists(t, filepath.Join(e.data, "instances", "x", "mpmissions"))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.Error(t, check(ctx), "a cancel ends it")

	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), strings.Replace(string(b), "mods: [", "mods: [{id: 77}, ", 1))
	require.ErrorContains(t, check(t.Context()), "not installed completely")
	require.NoError(t, os.Remove(filepath.Join(e.data, "site", "instances", "x", "serverDZ.cfg")))
	writeFile(t, e.yaml(), string(b))
	require.ErrorContains(t, check(t.Context()), "serverDZ.cfg")
}

func TestJobSettings(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"stop: {timeout: 10m}\n"+
		"restarts: {announce: {minutes: 5, lock: 2, kick: 1, ways: [{way: chat, within: 5m, every: 1m}]}}\n"+
		"updates: {restart_announce: {minutes: 5, lock: 2, kick: 1, ways: [{way: rcon, within: 3m, every: 1m}]}}\n")
	c, _ := testCmd()
	r := jobRunner(c, e.cfg, e.cfgPath, "x")
	assert.Greater(t, r.StopWait, e.inst().StopLimit())
	assert.GreaterOrEqual(t, e.inst().StopLimit(), 10*time.Minute)
	assert.NotEmpty(t, r.BootID)
	writeFile(t, e.yaml(), "name: x\nbogus: [\n") // the settings are kept
	assert.Equal(t, "chat", r.Steps.Rules(jobs.Record{Request: jobs.Request{Reason: jobs.ReasonScheduled}})[0].Way)
	assert.Equal(t, "rcon", r.Steps.Rules(jobs.Record{Request: jobs.Request{Reason: jobs.ReasonUpdate}})[0].Way)
}

func TestCrashSummaryWritesHistory(t *testing.T) {
	crash := func(t *testing.T, e *jobEnv, result string) string {
		t.Helper()
		t.Setenv("SERVICE_RESULT", result)
		t.Setenv("EXIT_CODE", "killed")
		t.Setenv("EXIT_STATUS", "SEGV")
		out, err := runCmd(t, "logs", "crash-summary", "x", "--config", e.cfgPath)
		require.NoError(t, err, "it never fails the unit")
		return out
	}
	t.Run("a crash", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		crash(t, e, "signal")
		h := e.history()
		require.Len(t, h, 1)
		assert.Equal(t, jobs.ReasonCrash, h[0].Reason)
		assert.Equal(t, jobs.KindRestart, h[0].Kind)
		assert.Equal(t, jobs.PhaseDone, h[0].Result)
		assert.Contains(t, h[0].Error, "signal (killed, SEGV)")
		assert.WithinDuration(t, time.Now(), h[0].Time, time.Minute)
	})
	t.Run("a clean end", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		crash(t, e, "success")
		assert.Empty(t, e.history())
	})
	for phase, entries := range map[jobs.Phase]int{
		jobs.PhaseAnnouncing: 1, jobs.PhaseKicked: 1, jobs.PhaseStopping: 0, jobs.PhaseDeploying: 0, jobs.PhaseStarting: 0,
		jobs.PhaseDone: 1, jobs.PhaseFailed: 1,
	} {
		t.Run("a job in phase "+string(phase), func(t *testing.T) {
			e := newJobEnv(t, t.TempDir())
			require.NoError(t, e.store.Save(jobs.Record{Request: jobs.Request{ID: jobs.NewID(), Instance: "x"}, Phase: phase}))
			crash(t, e, "timeout")
			assert.Len(t, e.history(), entries)
		})
	}
	t.Run("a broken site", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		writeFile(t, e.yaml(), "name: x\nbogus: [\n")
		assert.Contains(t, crash(t, e, "signal"), "x/instance.yaml", "logged")
		assert.Len(t, e.history(), 1)
	})
	t.Run("a broken config", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		writeFile(t, e.cfgPath, "paths: [\n")
		assert.NotEmpty(t, crash(t, e, "signal"))
	})
	t.Run("by hand", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		_, err := runCmd(t, "logs", "crash-summary", "x", "--force", "--config", e.cfgPath)
		require.NoError(t, err)
		assert.Empty(t, e.history(), "nothing crashed")
		_, err = runCmd(t, "logs", "crash-summary", "nope", "--force", "--config", e.cfgPath)
		require.Error(t, err)
	})
}
