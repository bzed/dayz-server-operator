// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/units"
)

func (e *jobEnv) snapshotsFail(on bool) {
	dir := filepath.Join(e.data, "snapshots")
	require.NoError(e.t, os.RemoveAll(dir))
	if on {
		writeFile(e.t, filepath.Join(dir, "x"), "not a directory")
	}
}

// After `dzo instance apply` the unit has the update already. When the hook refuses it, or its snapshot
// fails, the server must come up with the mods that it ran.
func TestAFailedStepKeepsTheModsThatRan(t *testing.T) {
	hook := func(e *jobEnv, on bool) {
		writeHook(e.t, e.data, "pre_update.sh", map[bool]string{true: "exit 1", false: "exit 0"}[on])
	}
	for name, tc := range map[string]struct {
		request jobs.Request
		fail    func(e *jobEnv, on bool)
		btrfs   bool
		want    string
	}{
		"deploy hook":      {jobs.Request{Reason: jobs.ReasonManual}, hook, false, "pre_update hook"},
		"upgrade hook":     {jobs.Request{Reason: jobs.ReasonUpgrade, Build: "2", PrevBuild: "1"}, hook, false, "pre_update hook"},
		"deploy snapshot":  {jobs.Request{Reason: jobs.ReasonManual}, (*jobEnv).snapshotsFail, true, "snapshot failed"},
		"upgrade snapshot": {jobs.Request{Reason: jobs.ReasonUpgrade, Build: "2", PrevBuild: "1"}, (*jobEnv).snapshotsFail, true, "snapshot failed"},
	} {
		t.Run(name, func(t *testing.T) {
			data := t.TempDir()
			if tc.btrfs {
				data = btrfsData(t)
			}
			e, _ := upgradeEnv(t, data)
			e.mod("g2")
			e.apply()
			require.Contains(t, e.loaded(), "/tools/g2:")
			tc.request.Kind = jobs.KindRestart
			tc.fail(e, true)
			r, _, _ := e.quickRunner(nil)
			rec, err := r.Run(t.Context(), "x", e.request(tc.request))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseFailed, rec.Phase)
			assert.Contains(t, rec.Error, tc.want)
			assert.Equal(t, "active", e.state())
			assert.Contains(t, e.loaded(), "/tools/g1:", "what was started")
			assert.NotContains(t, e.loaded(), "/tools/g2:")
			assert.Contains(t, e.loaded(), "/dayz-stable/1:/dayz")
			assert.Equal(t, "1", e.pin())
			assert.Empty(t, e.history()[0].Mods)
			assert.Equal(t, []string{"@tools"}, units.Waiting(e.inst()), "the update still waits")

			tc.fail(e, false)
			rec, err = r.Run(t.Context(), "x", e.request(tc.request))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
			assert.Contains(t, e.loaded(), "/tools/g2:")
			assert.Equal(t, []string{"@tools"}, rec.Installed)
		})
	}
}

// moreMod adds the mod @more to the list of x.
func (e *jobEnv) moreMod() {
	e.t.Helper()
	writeFile(e.t, filepath.Join(e.data, "site", "site.yaml"), "local_mods:\n  tools: {path: "+e.data+"/src}\n  more: {path: "+e.data+"/src}\n")
	s := product.LocalModStore(e.cfg.Paths.Cache, "more")
	dir, err := s.NewGeneration("m1")
	require.NoError(e.t, err)
	writeFile(e.t, filepath.Join(dir, "addons", "a.pbo"), "m1")
	require.NoError(e.t, s.SetCurrent("m1"))
	e.edit("mods: [", "mods: [{local: more, server: true}, ")
}

// edit changes the configuration of x.
func (e *jobEnv) edit(old, now string) {
	e.t.Helper()
	b, err := os.ReadFile(e.yaml())
	require.NoError(e.t, err)
	require.Contains(e.t, string(b), old)
	writeFile(e.t, e.yaml(), strings.Replace(string(b), old, now, 1))
}

// An applied change of the mod list is what the admin wants, and no update that a hook can refuse.
func TestAChangedModListKeepsNoServerDown(t *testing.T) {
	const more, tools = "{local: more, server: true}, ", "{local: tools, server: true}"
	deploy := jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}
	upgrade := jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonUpgrade, Build: "2", PrevBuild: "1"}
	for name, tc := range map[string]struct {
		request jobs.Request
		change  func(e *jobEnv) // after the server ran @tools g1 and @more m1
		want    []string        // in the unit that was started
		not     []string
	}{
		"removed then an upgrade": {upgrade, func(e *jobEnv) {
			e.edit("mods: ["+more+tools+"]", "mods: []")
			e.apply()
		}, nil, []string{"@tools", "@more"}},
		"removed then an update": {deploy, func(e *jobEnv) {
			e.edit(more, "")
			e.apply()
			e.mod("g2")
		}, []string{"/tools/g1:"}, []string{"@more"}},
		"removed and updated": {deploy, func(e *jobEnv) {
			e.edit(more, "")
			e.mod("g2")
			e.apply()
		}, []string{"/tools/g1:"}, []string{"@more"}},
		"removed after the apply": {deploy, func(e *jobEnv) {
			e.mod("g2")
			e.apply()
			e.edit(more, "")
		}, []string{"/tools/g1:"}, []string{"@more"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := upgradeEnv(t, t.TempDir())
			e.moreMod()
			e.apply()
			e.started()
			tc.change(e)
			writeHook(t, e.data, "pre_update.sh", "exit 1")
			r, _, _ := e.quickRunner(nil)
			rec, err := r.Run(t.Context(), "x", e.request(tc.request))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseFailed, rec.Phase)
			assert.Contains(t, rec.Error, "pre_update hook")
			assert.NotContains(t, rec.Error, "stays down")
			assert.Equal(t, "active", e.state())
			assert.Contains(t, e.loaded(), "/dayz-stable/1:/dayz")
			assert.NotContains(t, e.loaded(), "/tools/g2:")
			for _, s := range tc.want {
				assert.Contains(t, e.loaded(), s)
			}
			for _, s := range tc.not {
				assert.NotContains(t, e.loaded(), s)
			}
		})
	}
	for name, update := range map[string]bool{"added": false, "added and updated": true} {
		t.Run(name, func(t *testing.T) {
			e, _ := upgradeEnv(t, t.TempDir())
			e.moreMod()
			if update {
				e.mod("g2")
			}
			e.apply()
			writeHook(t, e.data, "pre_update.sh", "exit 1")
			r, _, _ := e.quickRunner(nil)
			rec, err := r.Run(t.Context(), "x", e.request(upgrade))
			require.NoError(t, err)
			assert.NotContains(t, rec.Error, "stays down")
			assert.Equal(t, "active", e.state())
			assert.Contains(t, e.loaded(), "/more/m1:")
			assert.Contains(t, e.loaded(), "/tools/g1:")
		})
	}
}

// systemd does not answer, but there is nothing that it would have to read.
func TestAFailedReloadAloneKeepsNoServerDown(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	writeHook(t, e.data, "pre_update.sh", "exit 1")
	e.let("reload-fails", true)
	r, _, _ := e.quickRunner(nil)
	rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}))
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseFailed, rec.Phase)
	assert.NotContains(t, rec.Error, "stays down")
	assert.Equal(t, "active", e.state())
	assert.Contains(t, e.loaded(), "/tools/g1:")
}

// When the unit cannot be put back, a start would bring the update that was refused.
func TestAServerWhoseUnitCannotBePutBackStaysDown(t *testing.T) {
	for name, tc := range map[string]struct {
		broken func(e *jobEnv)
		want   string
	}{
		"the old mod is gone": {func(e *jobEnv) {
			writeHook(e.t, e.data, "pre_update.sh", "exit 1")
			require.NoError(e.t, product.LocalModStore(e.cfg.Paths.Cache, "tools").Remove("g1"))
		}, "pre_update hook"},
		"systemd does not read it": {func(e *jobEnv) {
			writeHook(e.t, e.data, "pre_update.sh", "exit 1")
			e.let("reload-fails", true)
		}, "daemon-reload"},
		"the site is broken": {(*jobEnv).breakSite, "x/instance.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t, t.TempDir())
			e.setState("active")
			e.mod("g2")
			e.apply()
			r, _, sent := e.quickRunner(nil)
			r.Server = stopThen{r.Server, func() { tc.broken(e) }}
			rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseFailed, rec.Phase)
			assert.Contains(t, rec.Error, tc.want)
			assert.Contains(t, rec.Error, "the server stays down")
			assert.Equal(t, "inactive", e.state())
			assert.NotContains(t, e.calls(), "start dzo-x.service")
			require.Len(t, e.history(), 1)
			assert.Equal(t, rec.Error, e.history()[0].Error)
			last := (*sent)[len(*sent)-1]
			assert.Equal(t, notify.KindJobFailed, last.Kind)
			assert.Equal(t, rec.Error, last.Data["Error"])
		})
	}
}

// dzo restart and the update check do not run a job.
func TestRestartCommandKeepsAServerDownToo(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.setState("active")
	e.mod("g2")
	e.apply()
	writeHook(t, e.data, "pre_update.sh", "exit 1")
	require.NoError(t, product.LocalModStore(e.cfg.Paths.Cache, "tools").Remove("g1"))
	lc := instance.Lifecycle{UserMode: true}
	r := instance.Restarter{Lifecycle: lc, Dial: func(context.Context) (instance.Commander, error) { return nil, os.ErrDeadlineExceeded }}
	c, _ := testCmd()
	err := r.Restart(t.Context(), "x", instance.Announcement{}, atOnce(deployFunc(c, e.cfg, e.cfgPath, "x", lc), jobs.Request{}))
	require.ErrorContains(t, err, "the server stays down")
	assert.Equal(t, "inactive", e.state())
}

// A mod that arrives while the hook runs comes along with the switch.
func TestAModThatArrivesInTheHook(t *testing.T) {
	arrive := func(e *jobEnv, gen string) string { // what the update check does
		root := product.LocalModStore(e.cfg.Paths.Cache, "tools").Root
		return "mkdir -p " + root + "/" + gen + "/addons; echo " + gen + " > " + root + "/" + gen + "/addons/a.pbo; ln -sfn " + gen + " " + root + "/current\n"
	}
	note := func(e *jobEnv) string { return "cat >> " + e.marks() + "; echo >> " + e.marks() }
	t.Run("upgrade", func(t *testing.T) {
		e, _ := upgradeEnv(t, btrfsData(t))
		b, err := os.ReadFile(e.yaml())
		require.NoError(t, err)
		writeFile(t, e.yaml(), string(b)+"backup: {before: [mod_update]}\n")
		writeHook(t, e.data, "pre_update.sh", arrive(e, "g2")+note(e))
		var p progress
		mods, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
		require.NoError(t, err)
		require.Contains(t, e.unit(), "/tools/g2:")
		assert.Equal(t, []string{"@tools"}, mods)
		assert.Equal(t, []string{"mod_update"}, e.snapshots())
	})
	t.Run("deploy", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		// The second mod arrives while the hook of the first one runs.
		src := filepath.Join(e.data, "site", "site.yaml")
		writeFile(t, src, "local_mods:\n  tools: {path: "+e.data+"/src}\n  more: {path: "+e.data+"/src}\n")
		b, err := os.ReadFile(e.yaml())
		require.NoError(t, err)
		more := product.LocalModStore(e.cfg.Paths.Cache, "more")
		for _, g := range []string{"m2", "m1"} {
			dir, err := more.NewGeneration(g)
			require.NoError(t, err)
			writeFile(t, filepath.Join(dir, "addons", "a.pbo"), g)
			require.NoError(t, more.SetCurrent(g))
		}
		writeFile(t, e.yaml(), strings.Replace(string(b), "mods: [", "mods: [{local: more, server: true}, ", 1))
		e.apply()
		e.started()
		e.mod("g2")
		writeHook(t, e.data, "pre_update.sh", "ln -sfn m2 "+more.Root+"/current\n"+note(e))
		var p progress
		mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
		require.NoError(t, err)
		require.Contains(t, e.unit(), "/more/m2:")
		assert.Equal(t, []string{"@more", "@tools"}, mods)
		assert.Contains(t, e.hooked(), `"applied":["@more","@tools"]`)
	})
}

// A switch that fails can still have changed what the server gets.
func TestHistoryShowsWhatTheServerGot(t *testing.T) {
	restart := jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}
	t.Run("the unit had it already", func(t *testing.T) {
		e, breakSync := upgradeEnv(t, t.TempDir())
		e.mod("g2")
		e.apply()
		breakSync(true)
		r, _, _ := e.quickRunner(nil)
		rec, err := r.Run(t.Context(), "x", e.request(restart))
		require.NoError(t, err)
		assert.Equal(t, jobs.PhaseFailed, rec.Phase)
		require.Contains(t, e.loaded(), "/tools/g2:")
		assert.Equal(t, []string{"@tools"}, e.history()[0].Mods)
	})
	t.Run("systemd kept the old unit", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.mod("g2")
		e.let("reload-fails", true)
		r, _, _ := e.quickRunner(nil)
		rec, err := r.Run(t.Context(), "x", e.request(restart))
		require.NoError(t, err)
		assert.Equal(t, jobs.PhaseFailed, rec.Phase)
		require.Contains(t, e.loaded(), "/tools/g1:")
		assert.Empty(t, e.history()[0].Mods)
		assert.Equal(t, []string{"@tools"}, units.Waiting(e.inst()), "the server runs g1, whatever the unit on disk says")
	})
}

// A run that goes on after the wipe must not say that nothing was changed.
func TestAnErrorAfterTheWipeSaysSo(t *testing.T) {
	e, _ := upgradeEnv(t, t.TempDir())
	r := upgradeTo2()
	r.Wipe = true
	good, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	for _, tc := range []struct {
		points []string
		want   string
	}{
		{[]string{"pre_update", "snapshot"}, "nothing was changed"},
		{[]string{"pre_update", "snapshot", "destructive"}, "the wipe may have begun"},
		{[]string{"pre_update", "snapshot", "destructive", "wipe"}, "the world is wiped already"},
		{[]string{"pre_update", "snapshot", "destructive", "wipe", "units"}, "the update is installed already"},
	} {
		e.breakSite()
		p := progress{points: tc.points}
		_, err := p.run(t.Context(), e.upgrade(), r)
		require.ErrorContains(t, err, tc.want)
		if len(tc.points) > 2 {
			assert.NotContains(t, err.Error(), "nothing was changed")
		}
		writeFile(t, e.yaml(), string(good))
	}
	t.Run("in one run", func(t *testing.T) {
		e, _ := upgradeEnv(t, btrfsData(t))
		p := progress{points: []string{"pre_update"}}
		_, err := p.run(t.Context(), func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
			return e.upgrade()(ctx, r, done, func(s string) error {
				if s == "wipe" { // a mod gets lost
					if err := os.Remove(filepath.Join(product.LocalModStore(e.cfg.Paths.Cache, "tools").Root, "current")); err != nil {
						return err
					}
				}
				return finish(s)
			})
		}, r)
		require.ErrorContains(t, err, "the world is wiped already")
		assert.NotContains(t, err.Error(), "nothing was changed")
	})
}

// A pin that a kill or a full disk left empty is not the build of the upgrade, but it has to go too.
func TestAnEmptyPinIsRestored(t *testing.T) {
	e, _ := upgradeEnv(t, t.TempDir())
	writeHook(t, e.data, "pre_update.sh", "exit 1")
	pin := resolve.BuildPinFile(e.inst().Paths.Runtime)
	require.NoError(t, os.WriteFile(pin, nil, 0o600))
	var p progress
	_, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
	require.Error(t, err)
	assert.Equal(t, "1", e.pin())
}

// renderLine is the command of the unit that renders the instance before the start, without the binary.
func renderLine(t *testing.T, unit string) []string {
	t.Helper()
	for l := range strings.Lines(unit) {
		if w := strings.Fields(strings.TrimPrefix(l, "ExecStartPre=")); len(w) > 3 && w[1] == "instance" && w[2] == "render" {
			return w[1:]
		}
	}
	require.Fail(t, "the unit does not render")
	return nil
}

func TestRunningIsWhatTheStartedUnitNames(t *testing.T) {
	running := func(e *jobEnv) string {
		g, ok := units.Running(e.inst())
		require.True(e.t, ok)
		return g.Mods["@tools"]
	}
	t.Run("the reload after an apply failed", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.mod("g2")
		e.let("reload-fails", true)
		e.apply() // which only warns
		require.Contains(t, e.unit(), "/tools/g2:")
		e.setState("activating") // systemd starts the unit that it knows
		out, err := runCmd(t, append(renderLine(t, e.loaded()), "--config", e.cfgPath)...)
		require.NoError(t, err, out)
		assert.Equal(t, "g1", running(e))
		assert.Equal(t, []string{"@tools"}, units.Waiting(e.inst()))
	})
	t.Run("a render by hand while the server boots", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("activating")
		e.mod("g2")
		e.apply()
		out, err := runCmd(t, "instance", "render", "x", "--config", e.cfgPath)
		require.NoError(t, err, out)
		assert.Equal(t, "g1", running(e))
	})
	t.Run("the start after an apply", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.mod("g2")
		e.apply()
		e.setState("activating")
		out, err := runCmd(t, append(renderLine(t, e.loaded()), "--config", e.cfgPath)...)
		require.NoError(t, err, out)
		assert.Equal(t, "g2", running(e))
	})
	t.Run("a render that starts nothing", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.mod("g2")
		e.apply()
		line := append(renderLine(t, e.loaded()), "--config", e.cfgPath)
		out, err := runCmd(t, append(line, "--dry-run")...)
		require.NoError(t, err, out)
		assert.Equal(t, "g1", running(e), "a dry run")
		_, err = runCmd(t, "instance", "render", "x", "--generations=%n", "--config", e.cfgPath)
		require.ErrorContains(t, err, "--generations")
		require.NoError(t, os.Remove(filepath.Join(e.data, "site", "instances", "x", "serverDZ.cfg")))
		_, err = runCmd(t, line...)
		require.Error(t, err)
		assert.Equal(t, "g1", running(e), "a render that fails")
	})
}
