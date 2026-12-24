// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/units"
)

const unitName = "dzo-apply@site.service"

// siteEnv is an installation whose configuration is applied: the units are written and dzo serve has loaded
// the site. systemd-run notes its arguments and starts nothing.
func siteEnv(t *testing.T) *env {
	t.Helper()
	e := asked(t)
	store := product.ProductStore(e.cfg.Paths.Cache, "dayz-stable")
	_, err := store.NewGeneration("1")
	require.NoError(t, err)
	require.NoError(t, store.SetCurrent("1"))
	e.write("systemctl", strings.Replace(e.read("systemctl"), "#!/bin/sh\n", "#!/bin/sh\necho \"$@\" >> "+e.dir+"/calls\n", 1))
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemctl"), 0o755)) //nolint:gosec // fixture
	e.write("systemd-run", `#!/bin/sh
echo "$@" >> `+e.dir+`/runs
[ -e `+e.dir+`/refuse ] && { echo "no bus https://bot:hunter2@host/x" >&2; exit 1; }
exit 0
`)
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemd-run"), 0o755)) //nolint:gosec // fixture
	e.c.launcher.SystemdRun = filepath.Join(e.dir, "systemd-run")
	e.sync()
	e.reload()
	return e
}

func (e *env) read(rel string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.dir, rel))
	require.NoError(e.t, err)
	return string(b)
}

func (e *env) unitOptions() (units.Options, error) {
	return units.Options{Cfg: e.cfg, DzoBin: "/usr/bin/dzo", QuadletDir: filepath.Join(e.dir, "q"), UnitDir: filepath.Join(e.dir, "u")}, nil
}

// sync does what dzo units sync does, without the reload of dzo serve.
func (e *env) sync() {
	e.t.Helper()
	o, _ := e.unitOptions()
	_, err := units.Sync(e.t.Context(), o, e.tree(), e.c.o.Lifecycle, false)
	require.NoError(e.t, err)
}

func (e *env) config() api.ConfigState {
	e.t.Helper()
	s, err := e.c.ConfigState(e.t.Context())
	require.NoError(e.t, err)
	return s
}

// edit replaces a text in the file of a server, and lets the last look be too old.
func (e *env) edit(name, from, to string) {
	e.t.Helper()
	rel := "site/instances/" + name + "/instance.yaml"
	old := e.read(rel)
	require.Contains(e.t, old, from)
	e.write(rel, strings.Replace(old, from, to, 1))
	e.forward(time.Minute)
}

func (e *env) runs() []string {
	b, _ := os.ReadFile(filepath.Join(e.dir, "runs"))
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func (e *env) applyFile() string { return filepath.Join(e.cfg.Paths.DB, "apply.json") }

func TestNothingIsChanged(t *testing.T) {
	e := siteEnv(t)
	s := e.config()
	assert.Equal(t, []string{}, s.Changed)
	assert.Empty(t, s.Error)
	assert.False(t, s.Applying)
	assert.Nil(t, s.Last)
	assert.Zero(t, s.Announce)
	assert.Equal(t, 1, strings.Count(e.read("calls"), "daemon-reload"), "a look changes nothing")

	e.write("site/site.yaml", "local_mods:\n  tools: {path: "+e.dir+"/toolsrc}\ndefaults: {restarts: {announce: {minutes: 5, lock: 9, text: \"Bye\\nall\"}}}\n")
	e.reload()
	assert.Equal(t, jobs.Timeline{Minutes: 5, Lock: 5, Text: "Bye all"}, e.config().Announce, "the defaults of the site")
}

func TestHeldUnitsAreNotAChange(t *testing.T) {
	e := siteEnv(t)
	e.mod("g2")
	e.forward(time.Minute)
	assert.Empty(t, e.config().Changed)
	e.started("x") // nor what a start and a job write
	e.save(e.countdown("x"))
	e.forward(time.Minute)
	assert.Empty(t, e.config().Changed)
}

func TestTimerChangeIsAChange(t *testing.T) {
	e := siteEnv(t)
	e.edit("x", "04:00", "05:00")
	s := e.config()
	assert.Equal(t, []string{"dzo-restart-x.timer", "instances/x/instance.yaml"}, s.Changed)
	assert.Equal(t, []api.Scoped{{Instance: "x", Text: "dzo-restart-x.timer"}, {Instance: "x", Text: "instances/x/instance.yaml"}}, s.Files)

	// The sync alone does not tell dzo serve.
	e.sync()
	e.forward(time.Minute)
	assert.Equal(t, []string{"instances/x/instance.yaml"}, e.config().Changed)
	e.reload()
	assert.Empty(t, e.config().Changed, "at once, without waiting for a minute")

	// One that is removed, and files of the whole site.
	e.edit("x", `schedule: ["05:00"], `, "")
	e.write("site/overlays/a/b.xml", "x")
	s = e.config()
	assert.Equal(t, []string{"dzo-restart-x.service", "dzo-restart-x.timer", "instances/x/instance.yaml", "overlays/a/b.xml"}, s.Changed)
	assert.Contains(t, s.Files, api.Scoped{Text: "overlays/a/b.xml"})
}

// The timers and services of a server that is gone are about none that anybody can see.
func TestFilesOfARemovedServer(t *testing.T) {
	e := siteEnv(t)
	require.NoError(t, os.RemoveAll(filepath.Join(e.dir, "site", "instances", "y")))
	e.forward(time.Minute)
	files := map[string]string{}
	for _, f := range e.config().Files {
		files[f.Text] = f.Instance
	}
	assert.Equal(t, map[string]string{
		"instances/y/instance.yaml": "y", "dzo-y.container": "", "dzo-restart-y.timer": "", "dzo-restart-y.service": "",
		"dzo-y.service.d/10-dzo-maintenance.conf": "",
	}, files)
}

func TestTheSiteIsLookedAtOnceAMinute(t *testing.T) {
	e := siteEnv(t)
	looks := 0
	e.c.o.Units = func() (units.Options, error) { looks++; return e.unitOptions() }
	for range 5 {
		e.config()
		e.forward(10 * time.Second)
	}
	assert.Equal(t, 1, looks)
	e.forward(10 * time.Second)
	e.config()
	assert.Equal(t, 2, looks)
	e.reload()
	e.config()
	e.config()
	assert.Equal(t, 3, looks)
	require.NoError(t, FinishApply(e.applyFile(), e.now(), "x", errors.New("x")))
	e.config()
	e.config()
	assert.Equal(t, 4, looks, "an apply that failed may have written a part")
}

// A reload while the look is under way makes the result an old one.
func TestAReloadDuringALook(t *testing.T) {
	e := siteEnv(t)
	e.edit("x", "Restart", "Reboot")
	fp := e.loadedNow() // what dzo serve waited for
	e.c.o.Units = func() (units.Options, error) {
		e.c.o.Units = e.unitOptions
		e.c.Reloaded(e.tree())
		e.c.Loaded(fp)
		return e.unitOptions()
	}
	e.config()
	assert.Empty(t, e.config().Changed)
}

func TestBrokenSiteIsShown(t *testing.T) {
	e := siteEnv(t)
	e.edit("x", "map: m", "mapp: m")
	e.edit("y", "map: m", "mapp: m")
	s := e.config()
	assert.Contains(t, s.Error, "x/instance.yaml")
	assert.Contains(t, s.Error, "y/instance.yaml")
	require.Len(t, s.Errors, 2)
	for i, name := range []string{"x", "y"} {
		assert.Equal(t, name, s.Errors[i].Instance)
		assert.Contains(t, s.Errors[i].Text, name+"/instance.yaml")
	}
	assert.Equal(t, []string{"instances/x/instance.yaml", "instances/y/instance.yaml"}, s.Changed)

	var broken *api.ConfigError
	require.ErrorAs(t, e.c.Apply(t.Context(), "mara"), &broken)
	assert.Contains(t, broken.Error(), "mapp")
	assert.NoFileExists(t, filepath.Join(e.dir, "runs"))
	last := e.config().Last // the client may have had its answer before the look was over
	require.NotNil(t, last)
	assert.False(t, last.OK)
	assert.Equal(t, "mara", last.Actor)
	assert.Contains(t, last.Output, "not applied: the configuration has an error")
	assert.Contains(t, last.Output, "mapp")

	// It is looked at anew: the state may be a minute old.
	e.edit("x", "mapp: m", "map: m")
	e.edit("y", "mapp: m", "map: m")
	e.config()
	e.write("site/site.yaml", "bogus: 1\n")
	require.ErrorAs(t, e.c.Apply(t.Context(), "mara"), &broken)
	assert.Contains(t, broken.Error(), "bogus")
}

// dzo serve refuses what the units alone would take.
func TestAPortOfTwoServersIsAnError(t *testing.T) {
	e := siteEnv(t)
	e.edit("y", "game: 2402", "game: 2302")
	assert.Contains(t, e.config().Error, "port 2302")
}

func TestAConfigThatDoesNotLoad(t *testing.T) {
	e := siteEnv(t)
	e.c.o.Units = func() (units.Options, error) { return units.Options{}, errors.New("config: bad") }
	e.forward(time.Minute)
	assert.Equal(t, "config: bad", e.config().Error)
	e.c.o.Units = e.unitOptions
	require.NoError(t, os.Rename(filepath.Join(e.dir, "site"), filepath.Join(e.dir, "gone")))
	e.forward(time.Minute)
	assert.NotEmpty(t, e.config().Error, "no site is not an empty one, whose units would all go")
}

func TestApplyRunsAsAService(t *testing.T) {
	e := siteEnv(t)
	e.c.launcher.ConfigPath = "/srv/dzo.yaml"
	require.NoError(t, e.c.Apply(t.Context(), "web:mara"))
	run := e.runs()
	require.Len(t, run, 1)
	assert.Contains(t, run[0], "--user --quiet --collect --expand-environment=no --unit="+unitName+" -p Type=exec -p RuntimeMaxSec=")
	assert.True(t, strings.HasSuffix(run[0], " -- /usr/bin/dzo units sync --result "+e.applyFile()+" --config /srv/dzo.yaml"), run[0])
	assert.NotContains(t, run[0], "mara", "everybody on the host can read the command line")
	fi, err := os.Stat(e.applyFile())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	e.unit(unitName, "active", "")
	s := e.config()
	assert.True(t, s.Applying)
	assert.Nil(t, s.Last, "there is no result yet")
	require.ErrorIs(t, e.c.Apply(t.Context(), "nils"), api.ErrApplying)
	assert.Len(t, e.runs(), 1)

	require.NoError(t, FinishApply(e.applyFile(), e.now(), "wrote x\n", nil))
	require.NoError(t, os.Remove(filepath.Join(e.dir, "unit", unitName)))
	s = e.config()
	assert.False(t, s.Applying)
	require.NotNil(t, s.Last)
	assert.True(t, s.Last.Time.Equal(e.now()))
	assert.Equal(t, api.ApplyResult{Time: s.Last.Time, OK: true, Output: "wrote x\n", Actor: "web:mara"}, *s.Last)

	n := len(e.calls())
	e.config()
	assert.Len(t, e.calls(), n, "systemd is not asked while nothing can run")
	require.NoError(t, e.c.Apply(t.Context(), "nils"))
	assert.Len(t, e.runs(), 2)
}

// After a restart of dzo serve the service may still run, whoever began it.
func TestApplyOutlivesServe(t *testing.T) {
	e := siteEnv(t)
	require.NoError(t, e.c.Apply(t.Context(), "mara"))
	e.unit(unitName, "active", "")
	o := e.c.o
	o.Launcher = e.c.launcher
	e.c = New(o)
	e.reload()
	assert.True(t, e.config().Applying)
	require.ErrorIs(t, e.c.Apply(t.Context(), "nils"), api.ErrApplying)
}

// Killed, it leaves no result. That is not a success, and not the result of the one before.
func TestAnApplyWithoutAResult(t *testing.T) {
	e := siteEnv(t)
	require.NoError(t, FinishApply(e.applyFile(), e.now(), "fine", nil))
	began := e.now()
	require.NoError(t, e.c.Apply(t.Context(), "mara"))
	e.forward(time.Hour)
	s := e.config()
	assert.False(t, s.Applying)
	require.NotNil(t, s.Last)
	assert.False(t, s.Last.OK)
	assert.True(t, s.Last.Time.Equal(began))
	assert.Equal(t, "mara", s.Last.Actor)
	assert.Contains(t, s.Last.Output, "journalctl --user -u dzo-apply@site")
}

func TestApplyWithoutSystemd(t *testing.T) {
	e := siteEnv(t)
	e.write("refuse", "")
	err := e.c.Apply(t.Context(), "mara")
	require.ErrorContains(t, err, "no bus")
	s := e.config()
	require.NotNil(t, s.Last)
	assert.False(t, s.Last.OK)
	assert.Contains(t, s.Last.Output, "no bus")
	assert.False(t, s.Applying)

	// It said no, but the service runs: a timeout, for example.
	e.write("unit/"+unitName, "")
	e.write("systemctl", "#!/bin/sh\n[ -e "+e.dir+"/up ] && echo ActiveState=active || echo ActiveState=inactive\ntouch "+e.dir+"/up\n")
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemctl"), 0o755)) //nolint:gosec // fixture
	require.NoError(t, e.c.Apply(t.Context(), "mara"))
	assert.True(t, e.config().Applying)

	e.write("systemctl", "#!/bin/sh\nexit 1\n")
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemctl"), 0o755)) //nolint:gosec // fixture
	runs := len(e.runs())
	require.ErrorContains(t, e.c.Apply(t.Context(), "nils"), "it is not known whether")
	assert.Len(t, e.runs(), runs)
	assert.True(t, e.config().Applying, "there is no result yet, and nothing says that it ended")
	assert.Contains(t, e.logged(), "systemctl")
}

// A sync can be over before systemd-run has given up. Its result stays.
func TestAnApplyThatWasFasterThanItsLaunch(t *testing.T) {
	e := siteEnv(t)
	e.write("result", `{"time":"2026-12-24T17:48:00Z","ok":true,"output":"wrote x","actor":"mara"}`)
	e.write("systemd-run", "#!/bin/sh\ncp "+e.dir+"/result "+e.applyFile()+"\nexit 1\n")
	require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemd-run"), 0o755)) //nolint:gosec // fixture
	require.NoError(t, e.c.Apply(t.Context(), "mara"))
	s := e.config()
	require.NotNil(t, s.Last)
	assert.True(t, s.Last.OK)
}

func TestFailedApplyShowsItsOutput(t *testing.T) {
	e := siteEnv(t)
	e.c.o.Scrub = func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") }
	require.NoError(t, e.c.Apply(t.Context(), "mara"))
	long := "begin\n" + strings.Repeat("ü", 20<<10) + "\nerror: \x1b[31mport 1 is taken\n"
	require.NoError(t, FinishApply(e.applyFile(), e.now(), long, errors.New("x")))
	s := e.config()
	require.NotNil(t, s.Last)
	assert.False(t, s.Last.OK)
	assert.Equal(t, "mara", s.Last.Actor)
	assert.LessOrEqual(t, len(s.Last.Output), 16<<10)
	assert.True(t, strings.HasSuffix(s.Last.Output, "ü\nerror: [31mport 1 is taken\n"), "the end counts")
	assert.NotContains(t, s.Last.Output, "begin")

	e.write("refuse", "")
	err := e.c.Apply(t.Context(), "mara")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "hunter2")
	assert.NotContains(t, e.config().Last.Output, "hunter2")
	b, err := os.ReadFile(e.applyFile())
	require.NoError(t, err)
	assert.NotContains(t, string(b), "hunter2")
	e.edit("x", "minutes: 30", "minutes: hunter2")
	s = e.config()
	assert.NotContains(t, s.Error+s.Errors[0].Text, "hunter2")

	e.write("db/apply.json", "{")
	assert.Nil(t, e.config().Last)
	assert.Contains(t, e.logged(), "apply.json")
}

func TestConfigStateOfAClientThatIsGone(t *testing.T) {
	e := siteEnv(t)
	inside, release := make(chan struct{}), make(chan struct{})
	e.c.o.Units = func() (units.Options, error) { close(inside); <-release; return e.unitOptions() }
	done := make(chan error, 1)
	go func() { _, err := e.c.ConfigState(context.WithoutCancel(t.Context())); done <- err }()
	<-inside
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := e.c.ConfigState(ctx)
	require.ErrorIs(t, err, context.Canceled, "it does not wait for the look of another request")
	close(release)
	require.NoError(t, <-done)
}

// An end without a start is a result, too, unless another apply has the file.
func TestApplyThatDoesNotBegin(t *testing.T) {
	e := siteEnv(t)
	good := e.read("systemctl")
	ctx, cancel := context.WithCancel(t.Context())
	e.c.o.Units = func() (units.Options, error) { cancel(); return e.unitOptions() }
	require.ErrorIs(t, e.c.Apply(ctx, "mara"), context.Canceled)
	e.c.o.Units = e.unitOptions
	require.NotNil(t, e.config().Last)
	assert.False(t, e.config().Last.OK)
	assert.Contains(t, e.config().Last.Output, "canceled")

	broken := "#!/bin/sh\nexit 1\n"
	set := func(script string) {
		e.write("systemctl", script)
		require.NoError(t, os.Chmod(filepath.Join(e.dir, "systemctl"), 0o755)) //nolint:gosec // fixture
	}
	set(broken)
	require.Error(t, e.c.Apply(t.Context(), "nils"))
	assert.Contains(t, e.config().Last.Output, "it is not known whether")
	assert.Equal(t, "nils", e.config().Last.Actor)

	set(good)
	require.NoError(t, e.c.Apply(t.Context(), "mara"))
	was := e.read("db/apply.json")
	set(broken)
	require.Error(t, e.c.Apply(t.Context(), "nils"))
	assert.Equal(t, was, e.read("db/apply.json"), "that one may still run")
	set(good)
	e.unit(unitName, "active", "")
	require.ErrorIs(t, e.c.Apply(t.Context(), "nils"), api.ErrApplying)
	assert.Equal(t, was, e.read("db/apply.json"))
}

// dzo serve reads the site after a fingerprint, and then the first look comes: no file is read twice. A look that
// nobody waited for is done again.
func TestALookIsNotDoneTwice(t *testing.T) {
	e := siteEnv(t)
	e.edit("x", "Restart", "Reboot")
	ctx, cancel := context.WithCancel(t.Context())
	e.c.o.Units = func() (units.Options, error) { cancel(); return e.unitOptions() }
	_, err := e.c.ConfigState(ctx)
	require.ErrorIs(t, err, context.Canceled)
	e.c.o.Units = e.unitOptions
	require.Equal(t, []string{"instances/x/instance.yaml"}, e.config().Changed)
	e.reload()
	ctx, cancel = context.WithCancel(t.Context())
	e.c.o.Units = func() (units.Options, error) { cancel(); return e.unitOptions() }
	_, err = e.c.ConfigState(ctx)
	require.ErrorIs(t, err, context.Canceled)
	e.c.o.Units = e.unitOptions
	assert.Empty(t, e.config().Changed, "what was found before the reload is over")

	// While a look is under way, the one of dzo serve waits, as long as it wants to.
	e.forward(time.Minute)
	inside, release := make(chan struct{}), make(chan struct{})
	e.c.o.Units = func() (units.Options, error) { close(inside); <-release; return e.unitOptions() }
	done := make(chan error, 1)
	go func() { _, err := e.c.ConfigState(context.WithoutCancel(t.Context())); done <- err }()
	<-inside
	ctx, cancel = context.WithCancel(t.Context())
	cancel()
	_, err = e.c.Fingerprint(ctx)
	require.ErrorIs(t, err, context.Canceled)
	close(release)
	require.NoError(t, <-done)
}

// The names of files are text of whoever writes the site.
func TestNamesOfChangedFilesAreText(t *testing.T) {
	e := siteEnv(t)
	e.c.o.Scrub = func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") }
	e.write("site/instances/x/hunter2\n\x1b[31m.xml", "x")
	e.write("site/instances/x/"+strings.Repeat("hunter2/", 3)+"a", "x")
	e.write("db/units.unapplied.json", `{"id":"1","files":["`+e.dir+`/u/dzo-hunter2\u001b.timer","`+e.dir+`/u/dzo-restart-x.timer"]}`)
	e.forward(time.Minute)
	assert.Equal(t, []api.Scoped{
		{Text: "dzo-***.timer"},
		{Instance: "x", Text: "dzo-restart-x.timer"},
		{Instance: "x", Text: "instances/x/***/***/***/a"},
		{Instance: "x", Text: "instances/x/***[31m.xml"},
	}, e.config().Files)
}

// What systemd has not taken shows without a wait for the next look, and is there once.
func TestUnitsThatSystemdDidNotTake(t *testing.T) {
	e := siteEnv(t)
	require.Empty(t, e.config().Changed)
	note := `{"id":"1","files":["` + e.dir + `/u/dzo-restart-x.timer","` + e.dir + `/u/dzo-y.service.d/10-dzo-maintenance.conf","` + e.dir + `/u/dzo-status.timer"]}`
	e.write("db/units.unapplied.json", note)
	e.write("instances/y/runtime/unread.json", "[]")
	want := []api.Scoped{
		{Instance: "x", Text: "dzo-restart-x.timer"}, {Text: "dzo-status.timer"},
		{Instance: "y", Text: "dzo-y.container"}, {Instance: "y", Text: "dzo-y.service.d/10-dzo-maintenance.conf"},
	}
	assert.Equal(t, want, e.config().Files)
	assert.Len(t, e.config().Changed, 4)
	e.edit("x", "04:00", "05:00")
	assert.Equal(t, []string{"dzo-restart-x.timer", "dzo-status.timer", "dzo-y.container", "dzo-y.service.d/10-dzo-maintenance.conf", "instances/x/instance.yaml"}, e.config().Changed)
	e.edit("x", "05:00", "04:00")

	// It needs a site that loads only for the names of the servers.
	e.edit("x", "map: m", "mapp: m")
	assert.Contains(t, e.config().Files, api.Scoped{Text: "dzo-y.container"})
	e.edit("x", "mapp: m", "map: m")

	e.sync()
	assert.Empty(t, e.config().Changed)
}

// What the web gets has no names of servers in a form that nobody has checked.
func TestTheScopesAreNotSent(t *testing.T) {
	b, err := json.Marshal(api.ConfigState{Files: []api.Scoped{{Instance: "x"}}, Errors: []api.Scoped{{Instance: "x"}}})
	require.NoError(t, err)
	assert.NotContains(t, string(b), `"x"`)
}

// loadedNow is what dzo serve gives: the site as it is before it is read.
func (e *env) loadedNow() map[string]string {
	e.t.Helper()
	fp, err := e.c.Fingerprint(e.t.Context())
	require.NoError(e.t, err)
	return fp
}
