// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/cache"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// saveSteamcmd is the fake steamcmd of the tests of the mod commands, and one more thing: with
// $FAKE/signal it stops the dzo process, which is what a systemd that gives up on the save does.
const saveSteamcmd = "#!/bin/sh\n[ -e \"$FAKE/signal\" ] && { kill -TERM $PPID; exec sleep 30; }\n"

// expiredSteamcmd is a steamcmd whose cached Steam session is gone: a password that nobody types.
const expiredSteamcmd = "#!/bin/sh\necho \"FAILED (Invalid Password)\"\n"

// saveEnv is a host on which a save runs: the site of the job environment on a bare repository, its
// checkout for the servers, the fake systemctl and the fake steamcmd, and the store of the save.
type saveEnv struct {
	*jobEnv
	remote string // the bare repository, the remote of the site
	work   string // a clone to make the commits of somebody else in
	fake   string // the files of the fake steamcmd
	base   string // the commit that the page of the web interface was made from
}

// newSaveEnv is a host with the server x, which loads the mods @tools, @dzo-admin and the workshop
// mod 111, on a branch, and a steamcmd that can download the workshop mods 111 and 222.
func newSaveEnv(t *testing.T) *saveEnv {
	t.Helper()
	data := t.TempDir()
	e := &saveEnv{jobEnv: newJobEnv(t, data), fake: t.TempDir()}
	e.remote = filepath.Join(t.TempDir(), "remote.git")

	// The dzo-admin mod, so that dzo serve has a unit of its own.
	writeFile(t, filepath.Join(data, "site", "localmods", "dzo-admin", "addons", "a.pbo"), string(buildPBO("p/admin")))
	e.modGeneration(resolve.AdminName, "g1")
	// 333 is in the cache from an earlier list, and the site does not list it any more.
	e.workshopGeneration(111, 10)
	e.workshopGeneration(222, 20)
	// 333 is in the cache from a list that is gone, and the site does not list it any more.
	e.workshopGeneration(333, 30)
	e.writeInstance("  - {local: tools, server: true}\n  - {local: dzo-admin, server: true}\n  - {id: 111}  # Winter Chernarus\n  - {id: 222}  # Namalsk\n",
		"hooks:\n  post_download: [hooks/post_download.sh]\n")
	writeHook(t, data, "post_download.sh", "echo \"$DZO_HOOK_POINT\" >> "+e.marks())

	saveGit(t, "", "init", "--bare", "--initial-branch=main", e.remote)
	saveGit(t, e.cfg.Paths.Site, "init", "--initial-branch=main")
	saveGit(t, e.cfg.Paths.Site, "add", "-A")
	saveGit(t, e.cfg.Paths.Site, "commit", "-q", "-m", "the site of the test")
	saveGit(t, e.cfg.Paths.Site, "remote", "add", "origin", e.remote)
	saveGit(t, e.cfg.Paths.Site, "push", "-q", "origin", "main")
	e.base = strings.TrimSpace(saveGit(t, e.remote, "rev-parse", "main"))
	e.work = filepath.Join(t.TempDir(), "work")
	saveGit(t, t.TempDir(), "clone", "-q", e.remote, e.work)

	e.writeConfig("")
	e.startSteamcmd(saveSteamcmd)
	// The units of the site as it is now.
	e.apply()
	return e
}

// writeConfig puts config.yaml of the host, with or without serve.enabled.
func (e *saveEnv) writeConfig(serve string) {
	e.t.Helper()
	writeFile(e.t, e.cfgPath, "paths:\n  data: "+e.data+"\nsteam:\n  account: bob\n"+
		"site:\n  remote: "+e.remote+"\n  branch: main\n  auto_push: true\n"+serve)
	e.cfg = loadCfg(e.t, e.cfgPath)
}

// serveEnabled says what serve.enabled is, and takes the units of that site.
func (e *saveEnv) serveEnabled(on bool) {
	e.t.Helper()
	serve := ""
	if on {
		serve = "serve:\n  enabled: true\n"
	}
	e.writeConfig(serve)
	e.apply()
}

// startSteamcmd puts a steamcmd in PATH, and the workshop mods 111 and 222 where it finds them.
func (e *saveEnv) startSteamcmd(script string) {
	e.t.Helper()
	if e.fake == "" {
		e.fake = e.t.TempDir()
	}
	e.t.Setenv("FAKE", e.fake)
	writeFile(e.t, filepath.Join(e.fake, "buildid"), "500")
	for _, id := range []string{"111", "222", "444", "555"} {
		writeFile(e.t, filepath.Join(e.fake, "mod", id, "meta.cpp"), "x")
		writeFile(e.t, filepath.Join(e.fake, "mod", id, "addons", "a.pbo"), string(buildPBO("p/"+id)))
	}
	dir := e.t.TempDir()
	path := filepath.Join(dir, "steamcmd")
	writeFile(e.t, path, script+fakeSteamcmd)
	require.NoError(e.t, os.Chmod(path, 0o755)) //nolint:gosec // test fixture, needs to run
	e.t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := steamDetails
	steamDetails = e.details()
	e.t.Cleanup(func() { steamDetails = old })
}

// details is what Steam's web API says about the workshop mods of a test.
func (e *saveEnv) details() func(context.Context, []uint64) (map[uint64]product.FileDetails, error) {
	return stubDetails{
		111: {PublishedFileID: 111, Result: 1, TimeUpdated: 10},
		222: {PublishedFileID: 222, Result: 1, TimeUpdated: 20},
		333: {PublishedFileID: 333, Result: 1, TimeUpdated: 30},
		444: {PublishedFileID: 444, Result: 1, TimeUpdated: 40},
		555: {PublishedFileID: 555, Result: 1, TimeUpdated: 50},
	}.get
}

// noSteam answers for a Steam that the save must not ask: asked says afterwards whether it did.
func (e *saveEnv) noSteam(t *testing.T) *bool {
	t.Helper()
	asked := false
	steamDetails = func(context.Context, []uint64) (map[uint64]product.FileDetails, error) {
		asked = true
		return nil, errors.New("no answer from Steam")
	}
	return &asked
}

// noAnswer makes Steam's web API fail, as a host without a network sees it.
func (e *saveEnv) noAnswer() {
	steamDetails = func(context.Context, []uint64) (map[uint64]product.FileDetails, error) {
		return nil, errors.New("Steam's web API does not answer")
	}
}

// instanceHead is the part of the instance file of x above the mods list, as the fixture writes it.
func (e *saveEnv) instanceHead() string {
	e.t.Helper()
	b, err := os.ReadFile(e.yaml())
	require.NoError(e.t, err)
	head, _, ok := strings.Cut(string(b), "mods: [{local: tools, server: true}]")
	require.True(e.t, ok, "the fixture of the job environment changed")
	return head
}

// writeInstance puts a mods list and hooks into the instance file of x, as a list of its own lines:
// what the editor of the web interface changes.
func (e *saveEnv) writeInstance(mods, hooks string) {
	e.t.Helper()
	writeFile(e.t, e.yaml(), e.instanceHead()+"mods:\n"+mods+hooks)
}

// modGeneration puts a local mod into the cache with generation gen.
func (e *saveEnv) modGeneration(name, gen string) {
	e.t.Helper()
	s := product.LocalModStore(e.cfg.Paths.Cache, name)
	dir, err := s.NewGeneration(gen)
	require.NoError(e.t, err)
	writeFile(e.t, filepath.Join(dir, "addons", "a.pbo"), string(buildPBO("p/"+gen)))
	require.NoError(e.t, s.SetCurrent(gen))
}

// workshopGeneration puts a workshop mod of the product of x into the cache.
func (e *saveEnv) workshopGeneration(id uint64, updated int64) {
	e.t.Helper()
	s := product.ModStore(e.cfg.Paths.Cache, e.app(), id)
	gen := product.ModGenerationID(updated, 0)
	dir, err := s.NewGeneration(gen)
	require.NoError(e.t, err)
	writeFile(e.t, filepath.Join(dir, "meta.cpp"), "x")
	writeFile(e.t, filepath.Join(dir, "addons", "a.pbo"), string(buildPBO("p/"+gen)))
	require.NoError(e.t, s.SetCurrent(gen))
}

// app is the workshop app of the product of x.
func (e *saveEnv) app() uint32 {
	e.t.Helper()
	tree, err := site.LoadTree(e.cfg.Paths.Site)
	require.NoError(e.t, err)
	return e.cfg.Products[tree.Instances["x"].Product].WorkshopAppID
}

// store is the store of the save below paths.db.
func (e *saveEnv) store() savejob.Store { return savejob.Store{Dir: e.cfg.Paths.DB} }

// save writes the request and runs the service of the save, as systemd does.
func (e *saveEnv) save(req savejob.Request) (savejob.Record, string, error) {
	e.t.Helper()
	require.NoError(e.t, e.store().PutRequest(req))
	out, err := runCmd(e.t, "site", "save", "--id", req.ID, "--config", e.cfgPath)
	rec, found, lerr := e.store().Load()
	require.NoError(e.t, lerr, "load the record")
	require.True(e.t, found, "the save wrote a record")
	return rec, out, err
}

// request is a save of these edits, made from the commit of the page.
func (e *saveEnv) request(id, message string, edits ...configedit.Edit) savejob.Request {
	return savejob.Request{ID: id, Actor: "anna", Author: "Anna Beispiel", Message: message, Base: e.base, Edits: edits}
}

// steamCalls is what steamcmd was asked to do, one line per call.
func (e *saveEnv) steamCalls() string {
	b, _ := os.ReadFile(filepath.Join(e.fake, "calls")) // none: steamcmd never ran
	return string(b)
}

// subjects are the subjects of the commits of the branch, newest first.
func (e *saveEnv) subjects() []string {
	out := strings.TrimSpace(saveGit(e.t, e.remote, "log", "--format=%s", "main"))
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// unitPath is where the unit of a server is, and whether it is there.
func (e *saveEnv) unitPath(name string) (string, bool) {
	q, u := userDirs()
	for _, p := range []string{filepath.Join(q, "dzo-"+name+".container"), filepath.Join(u, "dzo-"+name+".service")} {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

// unit is what the unit of a server says.
func (e *saveEnv) unit(t *testing.T, name string) string {
	t.Helper()
	path, ok := e.unitPath(name)
	require.True(t, ok, "server %s has a unit", name)
	b, err := os.ReadFile(path) //nolint:gosec // dzo's own unit dir
	require.NoError(t, err)
	return string(b)
}

// serves says whether dzo serve should have a unit, as dzo units sync decides it.
func (e *saveEnv) serves(tree *site.Tree) bool {
	if v := e.cfg.Serve.Enabled; v != nil {
		return *v
	}
	for _, name := range tree.InstanceNames() {
		inst, err := resolve.Resolve(e.cfg, tree, name)
		if err == nil && inst.AdminEnabled() {
			return true
		}
	}
	return false
}

// check is what holds after every save: the servers' checkout loads, and every server of it, and
// dzo serve if it is wanted, has its unit.
func (e *saveEnv) check(t *testing.T) {
	t.Helper()
	tree, err := site.LoadTree(e.cfg.Paths.Site)
	require.NoError(t, err, "the servers' checkout loads")
	for _, name := range tree.InstanceNames() {
		_, ok := e.unitPath(name)
		require.True(t, ok, "server %s has its unit", name)
	}
	_, u := userDirs()
	_, err = os.Stat(filepath.Join(u, "dzo-serve.service"))
	require.Equal(t, e.serves(tree), err == nil, "dzo serve has its unit when a server loads dzo-admin or serve.enabled says so")
}

// others makes a commit in the branch that dzo does not make: somebody else pushed it.
func (e *saveEnv) others(t *testing.T, message string, change func(dir string)) {
	t.Helper()
	change(e.work)
	saveGit(t, e.work, "add", "-A")
	saveGit(t, e.work, "commit", "-q", "-m", message)
	saveGit(t, e.work, "push", "-q", "origin", "main")
}

// saveGit runs git in dir, as the person who runs the tests.
func saveGit(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return string(out)
}

// addMod is the edit that puts the workshop mod id into the list of x.
func addMod(id string, title string) configedit.Edit {
	return configedit.Edit{Instance: "x", Action: configedit.ModAdd, Mod: id, Title: title}
}

// offMod is the edit that switches the mod off in the list of x.
func offMod(mod string) configedit.Edit {
	return configedit.Edit{Instance: "x", Action: configedit.ModOff, Mod: mod}
}

// TestSaveAddsAMod is the whole way of a save: the mod is downloaded, its hook runs, the commit goes
// to the branch and onto the servers, and the unit of the server names the mod.
func TestSaveAddsAMod(t *testing.T) {
	e := newSaveEnv(t)
	// Steam is asked before steamcmd begins with a mod: the record says by then how many there are.
	total, ask := 0, steamDetails
	steamDetails = func(ctx context.Context, ids []uint64) (map[uint64]product.FileDetails, error) {
		if rec, found, err := e.store().Load(); err == nil && found && rec.Download != nil && total == 0 {
			total = rec.Download.Total
		}
		return ask(ctx, ids)
	}
	rec, out, err := e.save(e.request("save-1", "x: add Winter Chernarus", addMod("444", "Winter Chernarus")))
	require.NoError(t, err, "save:\n%s", out)
	require.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v\n%s", rec, out)

	assert.Equal(t, 1, total, "the record says how many mods there are before the first download")
	assert.Contains(t, e.steamCalls(), fmt.Sprintf("workshop_download_item %d 444", e.app()), "the mod was downloaded")
	b, rerr := os.ReadFile(e.marks())
	require.NoError(t, rerr, "the post_download hook wrote its marks")
	assert.Contains(t, string(b), "post_download", "the hook of the download ran")
	assert.Equal(t, "x: add Winter Chernarus", e.subjects()[0], "the commit is on the branch")
	b, rerr = os.ReadFile(e.yaml())
	require.NoError(t, rerr)
	assert.Contains(t, string(b), "{id: 444}", "the servers' checkout has the new list")
	assert.Contains(t, e.unit(t, "x"), "@444", "the unit of the server names the mod")
	e.check(t)
}

// TestSaveSwitchesAModOff asks Steam nothing: the mod is installed already, and the save only takes
// it out of the list.
func TestSaveSwitchesAModOff(t *testing.T) {
	e := newSaveEnv(t)
	asked := e.noSteam(t)
	// Without a Steam account either: a save that asks Steam nothing needs none.
	writeFile(t, e.cfgPath, "paths:\n  data: "+e.data+"\nsite:\n  remote: "+e.remote+"\n  branch: main\n  auto_push: true\n")
	e.cfg = loadCfg(t, e.cfgPath)
	rec, out, err := e.save(e.request("save-2", "x: switch off Winter Chernarus", offMod("111")))
	require.NoError(t, err, "save:\n%s", out)
	require.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v\n%s", rec, out)

	assert.Empty(t, e.steamCalls(), "no steamcmd ran")
	assert.False(t, *asked, "the save asked Steam about no mod")
	b, rerr := os.ReadFile(e.yaml())
	require.NoError(t, rerr)
	assert.Regexp(t, `(?m)^#.*\{id: 111\}`, string(b), "the entry is switched off, not removed")
	assert.NotContains(t, e.unit(t, "x"), "@111", "the unit of the server does not name the mod any more")
	assert.Contains(t, e.unit(t, "x"), "@222", "the other mod stays in the unit")
	e.check(t)
}

// TestSaveInstallsWhatOthersAdded downloads the mod of a commit of somebody else: the servers' checkout
// gets the commit, and the host gets what it lists.
func TestSaveInstallsWhatOthersAdded(t *testing.T) {
	e := newSaveEnv(t)
	e.others(t, "x: add the winter map", func(dir string) {
		writeFile(t, filepath.Join(dir, "instances", "x", "instance.yaml"),
			strings.Replace(readFile(t, filepath.Join(dir, "instances", "x", "instance.yaml")),
				"  - {id: 222}  # Namalsk\n", "  - {id: 222}  # Namalsk\n  - {id: 555}  # Namalsk\n", 1))
	})
	rec, out, err := e.save(savejob.Request{ID: "save-3", Actor: "anna"})
	require.NoError(t, err, "save:\n%s", out)
	require.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v\n%s", rec, out)

	assert.Contains(t, e.steamCalls(), fmt.Sprintf("workshop_download_item %d 555", e.app()), "the mod was downloaded")
	assert.Contains(t, e.unit(t, "x"), "@555", "the unit of the server names the mod")
	e.check(t)
}

// TestSaveWithoutSteam says what a save does when Steam cannot be asked: a mod that is installed stays
// as it is, with a warning, and one that is not fails the save. An expired login names the command.
func TestSaveWithoutSteam(t *testing.T) {
	t.Run("a version is installed", func(t *testing.T) {
		e := newSaveEnv(t)
		e.noAnswer()
		rec, out, err := e.save(e.request("save-4a", "x: add the winter map", addMod("333", "Winter")))
		require.NoError(t, err, "the save goes on with the version that is installed:\n%s", out)
		require.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v\n%s", rec, out)
		require.NotEmpty(t, rec.Warnings, "the record says why the version is the old one")
		assert.Contains(t, strings.Join(rec.Warnings, "\n"), "the installed version is used")
		assert.Contains(t, strings.Join(rec.Warnings, "\n"), "Winter", "the warning names the mod as its entry does")
		assert.Contains(t, e.unit(t, "x"), "@333", "the server loads the version that is installed")
		e.check(t)
	})
	t.Run("none is installed", func(t *testing.T) {
		e := newSaveEnv(t)
		e.noAnswer()
		rec, out, err := e.save(e.request("save-4b", "x: add the winter map", addMod("666", "Nothing")))
		require.Error(t, err, "a mod that is not installed cannot be added:\n%s", out)
		assert.Equal(t, savejob.PhaseFailed, rec.Phase)
		assert.Contains(t, rec.Error, "Nothing", "the record names the mod as its entry does")
		assert.Equal(t, []string{"the site of the test"}, e.subjects(), "nothing was pushed")
		e.check(t)
	})
	t.Run("the login expired", func(t *testing.T) {
		e := newSaveEnv(t)
		e.startSteamcmd(expiredSteamcmd)
		rec, out, err := e.save(e.request("save-4c", "x: add the winter map", addMod("333", "Winter"), addMod("666", "Nothing")))
		require.Error(t, err, "a mod that is not installed cannot be added:\n%s", out)
		assert.Contains(t, rec.Error, "dzo steam login", "the error says how to log in again")
		warnings := strings.Join(rec.Warnings, "\n")
		assert.Contains(t, warnings, "dzo steam login", "the warning says how to log in again")
		assert.Contains(t, warnings, "the installed version is used")
		assert.Equal(t, []string{"the site of the test"}, e.subjects(), "nothing was pushed")
	})
}

// TestSaveCancelledWhileSteamIsBusy ends a save that waits for another download: the record says that
// it waits, and the cancel ends it without an error.
func TestSaveCancelledWhileSteamIsBusy(t *testing.T) {
	e := newSaveEnv(t)
	lock := filepath.Join(e.cfg.Paths.Cache, "steamcmd", ".lock")
	require.NoError(t, os.MkdirAll(filepath.Dir(lock), 0o750))
	unlock, err := cache.Flock(lock)
	require.NoError(t, err, "hold the lock of steamcmd, as another download does")

	req := e.request("save-5", "x: add the winter map", addMod("444", "Winter Chernarus"))
	require.NoError(t, e.store().PutRequest(req))
	type result struct {
		out string
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := runCmd(t, "site", "save", "--id", req.ID, "--config", e.cfgPath)
		done <- result{out, err}
	}()
	// A missing mod is a reason to download, so the save waits for the lock of steamcmd.
	require.Eventually(t, func() bool {
		rec, found, lerr := e.store().Load()
		return lerr == nil && found && rec.Download != nil && rec.Download.Waiting
	}, 20*time.Second, 20*time.Millisecond, "the record says that the save waits for steamcmd")

	require.NoError(t, e.store().PutCancel(req.ID))
	var res result
	select {
	case res = <-done:
	case <-time.After(20 * time.Second):
		unlock()
		require.FailNow(t, "the cancel did not end the save")
	}
	unlock()
	require.NoError(t, res.err, "a cancelled save ends without an error:\n%s", res.out)
	rec, found, lerr := e.store().Load()
	require.NoError(t, lerr)
	require.True(t, found)
	assert.Equal(t, savejob.PhaseCancelled, rec.Phase, "record: %+v", rec)
	assert.Equal(t, []string{"the site of the test"}, e.subjects(), "nothing was pushed")
	e.check(t)
}

// TestSaveChecks looks at the whole site before anything goes to the branch: a file that does not load,
// a port that two servers want, and a render of the changed server that fails.
func TestSaveChecks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		commit string // the commit of somebody else that breaks the site
		breaks func(e *saveEnv)
		err    string
	}{
		{"a file that does not load", "add a server with a wrong key",
			func(e *saveEnv) {
				e.others(t, "add a server with a wrong key", func(dir string) {
					writeFile(t, filepath.Join(dir, "instances", "y", "instance.yaml"), "name: y\nbogus: 1\n")
				})
			}, "the site was broken before"},
		{"a port used twice", "add a server on the port of x",
			func(e *saveEnv) {
				e.others(t, "add a server on the port of x", func(dir string) {
					writeFile(t, filepath.Join(dir, "instances", "y", "instance.yaml"),
						"name: y\nproduct: dayz-stable\nmap: m\nmission_source: {git: g, ref: r, path: p}\nports: {game: 2302}\nnetwork: host\n")
				})
			}, "port 2302"},
		{"a render that fails", "break the serverDZ.cfg of x",
			func(e *saveEnv) {
				e.others(t, "break the serverDZ.cfg of x", func(dir string) {
					writeFile(t, filepath.Join(dir, "instances", "x", "serverDZ.cfg"), "not a config\n")
				})
			}, "serverDZ.cfg"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSaveEnv(t)
			tc.breaks(e)
			rec, out, err := e.save(e.request("save-6", "x: switch off Winter Chernarus", offMod("111")))
			require.Error(t, err, "the check must fail:\n%s", out)
			assert.Equal(t, savejob.PhaseFailed, rec.Phase, "record: %+v", rec)
			assert.Contains(t, rec.Error, tc.err, "the record says what the check found")
			assert.Equal(t, []string{tc.commit, "the site of the test"}, e.subjects(), "nothing was pushed")
		})
	}
}

// TestSaveNeverRemovesAUnit refuses a save that would take the unit of dzo serve away, until
// serve.enabled says that dzo serve is wanted without a server's admin mod.
func TestSaveNeverRemovesAUnit(t *testing.T) {
	e := newSaveEnv(t)
	rec, out, err := e.save(e.request("save-7a", "x: switch off the admin mod", offMod(resolve.AdminName)))
	require.Error(t, err, "the last dzo-admin cannot go while serve.enabled says nothing:\n%s", out)
	assert.Equal(t, savejob.PhaseFailed, rec.Phase, "record: %+v", rec)
	assert.Contains(t, rec.Error, "serve.enabled", "the record says what to set in config.yaml")
	assert.Equal(t, []string{"the site of the test"}, e.subjects(), "nothing was pushed")
	_, u := userDirs()
	require.FileExists(t, filepath.Join(u, "dzo-serve.service"), "dzo serve keeps its unit")

	e.serveEnabled(true)
	rec, out, err = e.save(e.request("save-7b", "x: switch off the admin mod", offMod(resolve.AdminName)))
	require.NoError(t, err, "with serve.enabled it may go:\n%s", out)
	assert.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v", rec)
	assert.NotContains(t, e.unit(t, "x"), "dzo-admin", "the unit of the server does not load the mod any more")
	require.FileExists(t, filepath.Join(u, "dzo-serve.service"), "dzo serve keeps its unit")
	e.check(t)
}

// TestSaveRemovesAServerThatGitRemoved allows what an apply allows: a server that a commit of somebody
// else removed has no unit any more.
func TestSaveRemovesAServerThatGitRemoved(t *testing.T) {
	e := newSaveEnv(t)
	e.serveEnabled(true)
	e.others(t, "remove the server x", func(dir string) {
		require.NoError(t, os.RemoveAll(filepath.Join(dir, "instances", "x")), "remove the instance")
	})
	rec, out, err := e.save(savejob.Request{ID: "save-8", Actor: "anna"})
	require.NoError(t, err, "save:\n%s", out)
	assert.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v\n%s", rec, out)
	_, ok := e.unitPath("x")
	assert.False(t, ok, "the unit of the removed server is gone")
	e.check(t)
}

// TestSaveLeavesTheResultOfTheApply writes the result of the apply where dzo serve reads it, with the
// person who saved.
func TestSaveLeavesTheResultOfTheApply(t *testing.T) {
	e := newSaveEnv(t)
	rec, out, err := e.save(savejob.Request{ID: "save-9", Actor: "anna"})
	require.NoError(t, err, "save:\n%s", out)
	require.Equal(t, savejob.PhaseDone, rec.Phase, "record: %+v\n%s", rec, out)
	r := e.result()
	assert.Equal(t, "anna", r.Actor, "the result names the person who saved")
	assert.True(t, r.OK, "result: %+v", r)
	assert.NotEmpty(t, r.Output, "the result has the output of the sync")
}

// TestSaveGotASignal ends a save whose process is stopped while it downloads: it failed, and the record
// says that it was stopped.
func TestSaveGotASignal(t *testing.T) {
	e := newSaveEnv(t)
	e.startSteamcmd(saveSteamcmd)
	writeFile(t, filepath.Join(e.fake, "signal"), "")
	rec, out, err := e.save(e.request("save-10", "x: add the winter map", addMod("444", "Winter Chernarus")))
	require.Error(t, err, "a save that was stopped before its push failed:\n%s", out)
	assert.Equal(t, savejob.PhaseFailed, rec.Phase, "record: %+v", rec)
	assert.Contains(t, rec.Error, "the save was stopped")
	assert.Equal(t, []string{"the site of the test"}, e.subjects(), "nothing was pushed")
}

// TestScrubberKnowsContainerEnv hides the values of container.env of the site, of the clone of the web
// interface and of a file whose other fields dzo refuses. A short value stays.
func TestScrubberKnowsContainerEnv(t *testing.T) {
	data := t.TempDir()
	siteDir := filepath.Join(data, "site")
	writeFile(t, filepath.Join(siteDir, "site.yaml"),
		"defaults:\n  container:\n    env:\n      WEBHOOK_TOKEN: s3cr3t-token-of-the-site\n")
	writeFile(t, filepath.Join(siteDir, "instances", "x", "instance.yaml"),
		"name: x\ncontainer:\n  env:\n    RCON_SECRET: hunter2\n    SHORT: abc\n    DEBUG: true\n    TRACE: \"False\"\n")
	// dzo refuses the types of this file, and still has to hide what it says.
	writeFile(t, filepath.Join(siteDir, "instances", "y", "instance.yaml"),
		"name: y\nports: {game: notanumber}\ncontainer:\n  env:\n    Y_SECRET: wrong-type-value\n")
	// the clone of the web interface, which no server reads
	writeFile(t, filepath.Join(data, "cache", "web", "save", "instances", "z", "instance.yaml"),
		"name: z\ncontainer: {env: {CLONE_SECRET: from-the-clone}}\n")
	// a tree of the mirror, which holds the newest commit: a secret can be in it and in no
	// other file of the host
	writeFile(t, filepath.Join(data, "cache", "web", "tree-"+strings.Repeat("a", 40), "site.yaml"),
		"defaults:\n  container:\n    env:\n      TREE_TOKEN: only-in-the-newest-commit\n")
	writeFile(t, filepath.Join(data, "cache", "web", "tree-"+strings.Repeat("b", 40), "instances", "m", "instance.yaml"),
		"name: m\ncontainer: {env: {TREE_SECRET: also-only-in-a-tree}}\n")
	cfgPath := filepath.Join(data, "config.yaml")
	writeFile(t, cfgPath, "paths:\n  data: "+data+"\n")

	scrub := scrubberOfAll(loadCfg(t, cfgPath))
	for _, secret := range []string{
		"hunter2", "s3cr3t-token-of-the-site", "wrong-type-value", "from-the-clone",
		"only-in-the-newest-commit", "also-only-in-a-tree",
	} {
		assert.NotContains(t, scrub("output "+secret+" here"), secret, "a value of container.env is hidden")
	}
	assert.Equal(t, "abc stays", scrub("abc stays"), "a value shorter than four characters stays")
	assert.Equal(t, "set serve.enabled: true, not False", scrub("set serve.enabled: true, not False"), "a switch is no secret")
	// An error of the YAML parser names the value of the wrong field.
	assert.Equal(t, "line 2: cannot unmarshal ***", scrub("line 2: cannot unmarshal wrong-type-value"))
}

// TestSaveNeedsAPushableSite refuses a save on a host that may not edit the site from the web: the save
// would have nowhere to push its commit.
func TestSaveNeedsAPushableSite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		config func(e *saveEnv) string
		says   string
	}{
		{"no remote", func(e *saveEnv) string {
			return "paths:\n  data: " + e.data + "\nsite:\n  branch: main\n  auto_push: true\n"
		}, "site.remote"},
		{"no auto_push", func(e *saveEnv) string {
			return "paths:\n  data: " + e.data + "\nsite:\n  remote: " + e.remote + "\n  branch: main\n"
		}, "site.auto_push"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSaveEnv(t)
			writeFile(t, e.cfgPath, tc.config(e))
			req := savejob.Request{ID: "save-11", Actor: "anna"}
			require.NoError(t, e.store().PutRequest(req))
			out, err := runCmd(t, "site", "save", "--id", req.ID, "--config", e.cfgPath)
			require.ErrorContains(t, err, tc.says, "the save says what to set:\n%s", out)
			_, found, lerr := e.store().Load()
			require.NoError(t, lerr)
			assert.False(t, found, "a refused save writes no record")
			assert.Equal(t, []string{"the site of the test"}, e.subjects(), "nothing was pushed")
		})
	}
}
