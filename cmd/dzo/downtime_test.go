// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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

// lostMod is the server x that ran @tools g1 and @more m1, after @more went from its list: DayZ deletes the
// items of a mod that is gone from the list at the next start.
func lostMod(t *testing.T, data string) *jobEnv {
	t.Helper()
	e := newJobEnv(t, data)
	e.moreMod()
	e.apply()
	e.started()
	e.edit("{local: more, server: true}, ", "")
	return e
}

// A list that is not the one that the server ran is a change of the world: a restart and a start take the
// mod_update snapshot before they switch the unit.
func TestASnapshotBeforeAChangedModList(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStart} {
		t.Run(string(kind), func(t *testing.T) {
			e := lostMod(t, btrfsData(t))
			r, _, _ := e.quickRunner(nil)
			rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{Kind: kind, Reason: jobs.ReasonManual}))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
			assert.Equal(t, []string{"snapshot", "units"}, rec.Points, "the snapshot comes before the switch")
			assert.Equal(t, []string{"mod_update"}, e.snapshots())
			assert.NotContains(t, e.loaded(), "/more/m1:", "the server starts with the new list")
			assert.Empty(t, rec.Note, "nothing went wrong")
		})
	}
}

// Only a list that is not the one that the server ran is a change: another order is none.
func TestNoSnapshotForAnUnchangedModList(t *testing.T) {
	const more, tools = "{local: more, server: true}, ", "{local: tools, server: true}"
	for name, reorder := range map[string]bool{"the same list": false, "another order": true} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t, btrfsData(t))
			e.moreMod()
			e.apply()
			e.started()
			if reorder {
				e.edit(more+tools, tools+", "+strings.TrimSuffix(more, ", "))
			}
			r, _, _ := e.quickRunner(nil)
			rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}))
			require.NoError(t, err)
			assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
			assert.Equal(t, []string{"units"}, rec.Points, "no snapshot")
			assert.Empty(t, e.snapshots())
		})
	}
}

// The policy decides about the snapshot of a changed list, as about every other reason.
func TestBackupBeforeSwitchesTheListSnapshotOff(t *testing.T) {
	e := lostMod(t, btrfsData(t))
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"backup: {before: [update]}\n")
	r, _, _ := e.quickRunner(nil)
	rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}))
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseDone, rec.Phase, rec.Error)
	assert.Empty(t, e.snapshots())
	assert.NotContains(t, e.loaded(), "/more/m1:", "the server starts with the new list")
}

// said is a Discord webhook that notes what it is told.
type said struct {
	mu    sync.Mutex
	texts []string
	url   string
}

func newWebhook(t *testing.T) *said {
	t.Helper()
	w := &said{}
	ts := httptest.NewServer(http.HandlerFunc(func(wr http.ResponseWriter, r *http.Request) {
		var body struct{ Content string }
		_ = json.NewDecoder(r.Body).Decode(&body) // the test says whether it was a notification
		w.mu.Lock()
		w.texts = append(w.texts, body.Content)
		w.mu.Unlock()
	}))
	t.Cleanup(ts.Close)
	w.url = ts.URL
	return w
}

func (w *said) all() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.texts)
}

// A snapshot that fails must not keep the server down for a list that the person changed: it starts with the
// new list, and the failure is said in a warning, an alert and a note.
func TestAFailedListSnapshotDoesNotKeepTheServerDown(t *testing.T) {
	data := btrfsData(t)
	e := lostMod(t, data)
	w := newWebhook(t)
	writeFile(t, e.cfgPath, "paths:\n  data: "+data+"\nnotify:\n  discord: [{name: default, url: \""+w.url+"\"}]\n")
	e.snapshotsFail(true)
	out, err := runCmd(t, "instance", "job", "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}), "--config", e.cfgPath)
	require.NoError(t, err, out)
	assert.Equal(t, "active", e.state(), "the server starts with the new list")
	assert.NotContains(t, e.loaded(), "/more/m1:")
	assert.Equal(t, 1, strings.Count(e.log(), "no snapshot before the changed mod list: "), "one warning")

	require.Len(t, e.history(), 1)
	h := e.history()[0]
	assert.Equal(t, jobs.PhaseDone, h.Result)
	assert.Contains(t, h.Note, "no snapshot before the changed mod list: ")
	rec := e.record()
	assert.Contains(t, rec.Note, h.Note, "the record says it too")
	assert.NotContains(t, rec.Points, "snapshot", "a snapshot that failed is not done")

	alerts := w.all()
	require.Len(t, alerts, 1, "one alert")
	assert.Contains(t, alerts[0], "job restart of x failed: ")
	assert.Contains(t, alerts[0], h.Note)
}

// A snapshot that fails because somebody changed the list while the job ran is said once, also when the job
// goes round again.
func TestAFailedListSnapshotIsSaidOnce(t *testing.T) {
	data := btrfsData(t)
	e := lostMod(t, data)
	writeFile(t, e.cfgPath, "paths:\n  data: "+data+"\nnotify:\n  discord: [{name: default, url: \"http://127.0.0.1:1/api/webhooks/4711/t0ken\"}]\n")
	e.cfg = loadCfg(t, e.cfgPath)
	e.snapshotsFail(true)
	c, errs := testCmd()
	var notes []string
	down := deployFunc(c, e.cfg, e.cfgPath, "x", instance.Lifecycle{UserMode: true}, func(text string) { notes = append(notes, text) })
	var points []string
	asks := 0
	done := func(point string) bool {
		// The job asks the units step once before it reads the site, and once for the step itself.
		if point == pointUnits {
			if asks++; asks == 2 { // the site changes while the job writes the unit
				b, err := os.ReadFile(e.yaml())
				require.NoError(t, err)
				writeFile(t, e.yaml(), string(b)+"params: {limitFPS: 77}\n")
			}
		}
		return slices.Contains(points, point)
	}
	_, err := down(t.Context(), jobs.Record{}, done, func(point string) error {
		points = append(points, point)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"units"}, points, "the snapshot that failed is not done, and not done again")
	assert.Equal(t, 1, strings.Count(errs.String(), "no snapshot before the changed mod list: "), "one warning")
	assert.Equal(t, 1, strings.Count(errs.String(), "notification failed"), "one alert")
	assert.Len(t, notes, 1, "one note")
}

// A shutdown of the host that ends the snapshot is no failure of it: the job goes on after the boot, and nobody
// gets an alert.
func TestAShutdownDuringTheListSnapshotIsNoFailure(t *testing.T) {
	e := lostMod(t, btrfsData(t))
	e.snapshotsFail(true)
	c, errs := testCmd()
	ctx, shutdown := context.WithCancel(t.Context())
	var notes []string
	down := deployFunc(c, e.cfg, e.cfgPath, "x", instance.Lifecycle{UserMode: true}, func(text string) { notes = append(notes, text) })
	_, err := down(ctx, jobs.Record{}, func(point string) bool {
		if point == pointSnapshot {
			shutdown()
		}
		return false
	}, func(string) error { return nil })
	require.Error(t, err, "the job does not go on")
	assert.Empty(t, notes)
	assert.NotContains(t, errs.String(), "no snapshot before the changed mod list")
}

// With a mod that waits, a snapshot that fails holds the update back as it does today: the generations that
// ran start again, with the list that the person applied.
func TestAFailedSnapshotWithAWaitingUpdateHoldsTheUpdate(t *testing.T) {
	e := newJobEnv(t, btrfsData(t))
	e.moreMod()
	e.apply()
	e.started()
	e.mod("g2")
	e.apply()
	e.snapshotsFail(true)
	e.edit("{local: more, server: true}, ", "")
	r, _, _ := e.quickRunner(nil)
	rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}))
	require.NoError(t, err)
	assert.Equal(t, jobs.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "snapshot failed")
	assert.NotContains(t, rec.Error, "stays down")
	assert.Equal(t, "active", e.state())
	assert.Contains(t, e.loaded(), "/tools/g1:", "the version that ran starts again")
	assert.NotContains(t, e.loaded(), "/tools/g2:")
	assert.NotContains(t, e.loaded(), "/more/", "with the list that the person applied")
	assert.Empty(t, e.history()[0].Note, "the failure of the job needs no note beside it")
}

// An upgrade takes the mod_update snapshot for a changed list too, also when no mod update waits: the world
// is the same, and DayZ deletes the items of a mod that is gone from the list.
func TestAnUpgradeTakesTheListSnapshot(t *testing.T) {
	e, _ := upgradeEnv(t, btrfsData(t))
	e.moreMod()
	e.apply()
	e.started()
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"backup: {before: [mod_update]}\n")
	e.edit("{local: more, server: true}, ", "")
	var p progress
	_, err = p.run(t.Context(), e.upgrade(), upgradeTo2())
	require.NoError(t, err)
	assert.Equal(t, []string{"mod_update"}, e.snapshots(), "not of the build: the policy asks for none")
	assert.Equal(t, "2", e.pin())
	assert.NotContains(t, e.unit(), "/more/m1:", "the list that the person applied")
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

// withMore installs the local mod more with the generation m1 and returns the site.yaml and the
// instance.yaml of x that run it: a change of the configuration that a job must not overwrite.
func withMore(t *testing.T, e *jobEnv) (siteYAML, instanceYAML string) {
	t.Helper()
	s := product.LocalModStore(e.cfg.Paths.Cache, "more")
	dir, err := s.NewGeneration("m1")
	require.NoError(t, err)
	writeFile(t, filepath.Join(dir, "addons", "a.pbo"), "m1")
	require.NoError(t, s.SetCurrent("m1"))
	src := filepath.Join(e.data, "src")
	siteYAML = "local_mods:\n  tools: {path: " + src + "}\n  more: {path: " + src + "}\n"
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	instanceYAML = strings.Replace(string(b), "mods: [", "mods: [{local: more, server: true}, ", 1)
	require.NotEqual(t, string(b), instanceYAML, "the instance has a mod list")
	return siteYAML, instanceYAML
}

// changeHook is the pre_update hook that applies what withMore gives, as `dzo instance apply` would.
func changeHook(t *testing.T, e *jobEnv) string {
	t.Helper()
	siteYAML, instanceYAML := withMore(t, e)
	dir := filepath.Join(e.data, "change")
	writeFile(t, filepath.Join(dir, "site.yaml"), siteYAML)
	writeFile(t, filepath.Join(dir, "instance.yaml"), instanceYAML)
	return "cp " + filepath.Join(dir, "site.yaml") + " " + filepath.Join(e.data, "site", "site.yaml") + "\n" +
		"cp " + filepath.Join(dir, "instance.yaml") + " " + e.yaml() + "\n" +
		"cat >> " + e.marks() + "\necho >> " + e.marks()
}

// A configuration that somebody applies while a hook runs is what the unit gets, and the start.
func TestAChangeDuringTheHooksIsNotOverwritten(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2") // what waits, and what makes the hook run
	writeHook(t, e.data, "pre_update.sh", changeHook(t, e))
	var p progress
	mods, err := p.run(t.Context(), e.deploy(), jobs.Record{})
	require.NoError(t, err)
	assert.Equal(t, []string{"@tools"}, mods)
	assert.Equal(t, []string{"pre_update", "snapshot", "units", "post_update"}, p.steps())
	assert.Equal(t, 1, strings.Count(e.hooked(), `"pre_update"`), "a hook that has run does not run again")
	require.Contains(t, e.unit(), "/more/m1:", "the unit has the list that was applied")
	assert.Contains(t, e.unit(), "/tools/g2:")
	assert.Contains(t, e.loaded(), "/more/m1:", "the start has it too")
}

// Nothing waits and no hook runs: a plain start has only the units step. A change that arrives while that
// step waits for the lock of the units is what the unit gets, and the start.
func TestAChangeDuringAPlainStartIsNotOverwritten(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	var points []string
	asks := 0
	done := func(point string) bool {
		// The job asks the units step once before it reads the site, and once for the step itself.
		if point == pointUnits {
			if asks++; asks == 2 {
				siteYAML, instanceYAML := withMore(t, e)
				writeFile(t, filepath.Join(e.data, "site", "site.yaml"), siteYAML)
				writeFile(t, e.yaml(), instanceYAML)
			}
		}
		return slices.Contains(points, point)
	}
	mods, err := e.deploy()(t.Context(), jobs.Record{}, done, func(point string) error {
		points = append(points, point)
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, mods, "the mod that was added waits for the start after this one")
	assert.Equal(t, []string{"snapshot", "units"}, points, "a list that changed gets the snapshot, without a hook")
	assert.Empty(t, e.hooked(), "no hook runs without a mod that waits")
	require.Contains(t, e.unit(), "/more/m1:", "the unit has the list that was applied")
	assert.Contains(t, e.loaded(), "/more/m1:", "the start has it too")
}

// A site that breaks while the job runs must not keep the server down: the unit is that of the site as it was
// read, and a warning says why.
func TestASiteThatBreaksDuringTheJob(t *testing.T) {
	for name, tc := range map[string]struct {
		hook func(e *jobEnv) string
		want string
	}{
		"the file is not YAML any more": {func(e *jobEnv) string { return "printf 'name: x\\nbogus: [\\n' > " + e.yaml() }, "instance.yaml"},
		"the server is gone from it":    {func(e *jobEnv) string { return "rm " + e.yaml() }, "not in the site any more"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t, t.TempDir())
			e.mod("g2")
			writeHook(t, e.data, "pre_update.sh", tc.hook(e))
			out, err := runCmd(t, "instance", "job", "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}), "--config", e.cfgPath)
			require.NoError(t, err, out)
			assert.Equal(t, "active", e.state(), "the server starts")
			assert.Contains(t, e.unit(), "/tools/g2:", "the site as it was read")
			assert.Equal(t, 1, strings.Count(e.log(), "changed while the job ran"), "a warning, once per job")
			assert.Contains(t, e.log(), tc.want, "which names the reason")
			require.Len(t, e.history(), 1)
			assert.Equal(t, jobs.PhaseDone, e.history()[0].Result)
			assert.Equal(t, []string{"@tools"}, e.history()[0].Mods)
		})
	}
}

// A change of another server is not a change of this one: a job of x goes on without a word about it, and
// only what the unit of x is made of repeats the units step.
func TestAnotherServersChangeDoesNotRepeatTheStep(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	// y is another server of the site, which the hook changes while the job runs.
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	y := strings.NewReplacer("name: x", "name: y", "2302", "2402", "2306", "2406", "27016", "27116").Replace(string(b))
	writeFile(t, filepath.Join(e.data, "site", "instances", "y", "instance.yaml"), y)
	writeFile(t, filepath.Join(e.data, "site", "instances", "y", "serverDZ.cfg"), "hostname = \"y\";\n")
	writeFile(t, filepath.Join(e.data, "change", "y.yaml"), y+"params: {limitFPS: 99}\n")
	writeHook(t, e.data, "pre_update.sh", "cp "+filepath.Join(e.data, "change", "y.yaml")+" "+
		filepath.Join(e.data, "site", "instances", "y", "instance.yaml")+"\n"+"cat >> "+e.marks()+"\necho >> "+e.marks())
	out, err := runCmd(t, "instance", "job", "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}), "--config", e.cfgPath)
	require.NoError(t, err, out)
	assert.Equal(t, 1, strings.Count(e.hooked(), `"pre_update"`), "the hook changed y while the job ran")
	assert.NotContains(t, e.log(), "changed while the job ran", "the change of y is not the change of x")
	assert.Equal(t, "active", e.state())
	assert.Contains(t, e.unit(), "/tools/g2:", "the mod that waits comes along")

	// What the step is repeated for, with a job that has just read the site.
	c, _ := testCmd()
	d, err := newDowntime(c, e.cfg, e.cfgPath, "x", instance.Lifecycle{UserMode: true}, jobs.Record{},
		func(string) bool { return false }, func(string) error { return nil })
	require.NoError(t, err)
	writeFile(t, filepath.Join(e.data, "site", "instances", "y", "instance.yaml"), y+"params: {limitFPS: 98}\n")
	changed, err := d.siteChanged()
	require.NoError(t, err)
	assert.False(t, changed, "y is not part of the unit of x")
	src := filepath.Join(e.data, "src")
	writeFile(t, filepath.Join(e.data, "site", "site.yaml"), "local_mods:\n  tools: {path: "+src+"}\n  more: {path: "+src+"}\n")
	changed, err = d.siteChanged()
	require.NoError(t, err)
	assert.True(t, changed, "site.yaml is")
	b, err = os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"params: {limitFPS: 99}\n")
	changed, err = d.siteChanged()
	require.NoError(t, err)
	assert.True(t, changed, "and so is the instance of x")
}

// A new list with a mod that is not installed is not used: the job writes the list that it read, and says
// why.
func TestAModMissingAfterTheChange(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	changed := strings.Replace(string(b), "mods: [", "mods: [{id: 77}, ", 1)
	require.NotEqual(t, string(b), changed, "the instance has a mod list")
	writeFile(t, filepath.Join(e.data, "change", "instance.yaml"), changed)
	writeHook(t, e.data, "pre_update.sh", "cp "+filepath.Join(e.data, "change", "instance.yaml")+" "+e.yaml())
	out, err := runCmd(t, "instance", "job", "x", e.request(jobs.Request{Kind: jobs.KindRestart, Reason: jobs.ReasonManual}), "--config", e.cfgPath)
	require.NoError(t, err, out)
	assert.Equal(t, "active", e.state(), "the server starts")
	assert.Contains(t, e.unit(), "/tools/g2:", "as before the change")
	assert.Equal(t, 1, strings.Count(e.log(), "changed while the job ran"), "a warning, once per job")
	assert.Contains(t, e.log(), "not installed completely", "which names the reason")
}

// An upgrade that somebody changes meanwhile ends on the new build and on the new list.
func TestAChangeDuringAnUpgradeIsNotOverwritten(t *testing.T) {
	e, _ := upgradeEnv(t, t.TempDir())
	writeHook(t, e.data, "pre_update.sh", changeHook(t, e))
	var p progress
	_, err := p.run(t.Context(), e.upgrade(), upgradeTo2())
	require.NoError(t, err)
	assert.Equal(t, "2", e.pin(), "the pin is that of the new build")
	require.Contains(t, e.unit(), "/dayz-stable/2:/dayz")
	require.Contains(t, e.unit(), "/more/m1:", "the unit has the list that was applied")
	assert.Contains(t, e.loaded(), "/more/m1:", "the start has it too")
	assert.Equal(t, 1, strings.Count(e.hooked(), `"pre_update"`), "a hook that has run does not run again")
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
		_, err := runCmd(t, "instance", "apply", "x", "--config", e.cfgPath)
		require.ErrorContains(t, err, "daemon-reload") // the unit is written all the same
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
