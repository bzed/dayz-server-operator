// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestStartAndStopShortForms(t *testing.T) {
	e := newCLIEnv(t, exporterSite(t, ""))
	for c, kind := range map[string]jobs.Kind{"start": jobs.KindStart, "stop": jobs.KindStop} {
		out, err := e.run(c, "x", "--command", filepath.Join(e.dir, "systemctl"), "--systemd-run", filepath.Join(e.dir, "systemd-run"))
		require.NoError(t, err, "dzo %s: %s", c, out)
		assert.Equal(t, kind, e.request("x").Kind)
	}
	assert.Empty(t, e.systemctl(), "the jobs call systemctl")
}

func TestLogsAsksTheJournalOfTheUnit(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	script := filepath.Join(dir, "journalctl")
	writeFile(t, script, "#!/bin/sh\necho \"$@\" > "+args+"\n")
	require.NoError(t, os.Chmod(script, 0o755)) //nolint:gosec // test fixture
	_, err := runCmd(t, "logs", "deerisle", "-f", "-n", "5", "--journalctl", script)
	require.NoError(t, err)
	b, _ := os.ReadFile(args) //nolint:gosec // test fixture
	assert.Equal(t, "--user -u dzo-deerisle.service -n 5 --no-pager -f", strings.TrimSpace(string(b)), "journalctl args")
}

func TestSiteValidateAndPull(t *testing.T) {
	cfg := exporterSite(t, "")
	out, err := runCmd(t, "site", "validate", "--config", cfg)
	require.NoError(t, err, "validate: %s", out)
	require.Contains(t, out, "x", "validate")
	require.Contains(t, out, "ok", "validate")
	// A bad instance fails the validation.
	dir := filepath.Dir(cfg)
	writeFile(t, filepath.Join(dir, "site", "instances", "bad", "instance.yaml"), "name: bad\nproduct: nonexistent\nmap: m\nmission_source: {git: g, ref: r, path: p}\nports: {game: 2402, rcon: 2406, query: 27116}\nnetwork: host\n")
	_, err = runCmd(t, "site", "validate", "--config", cfg)
	require.Error(t, err, "an instance with an unknown product must fail the validation")

	// pull: clone a local remote, then fast-forward it.
	remote := filepath.Join(t.TempDir(), "remote")
	git := func(dir string, a ...string) {
		t.Helper()
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, a...)...) //nolint:gosec // fixed test git calls
		c.Dir = dir
		o, err := c.CombinedOutput()
		require.NoError(t, err, "git %v: %s", a, o)
	}
	writeFile(t, filepath.Join(remote, "site.yaml"), "{}\n")
	git(remote, "init", "-q", "-b", "main")
	git(remote, "add", "-A")
	git(remote, "commit", "-q", "-m", "one")
	pullDir := t.TempDir()
	pcfg := filepath.Join(pullDir, "config.yaml")
	writeFile(t, pcfg, "paths:\n  data: "+pullDir+"\nsite:\n  remote: "+remote+"\n  branch: main\n")
	out, err = runCmd(t, "site", "pull", "--config", pcfg)
	require.NoError(t, err, "clone: %s", out)
	require.Contains(t, out, "up to date", "clone")
	writeFile(t, filepath.Join(remote, "more.yaml"), "x: 1\n")
	git(remote, "add", "-A")
	git(remote, "commit", "-q", "-m", "two")
	_, err = runCmd(t, "site", "pull", "--config", pcfg)
	require.NoError(t, err, "pull")
	_, err = os.Stat(filepath.Join(pullDir, "site", "more.yaml"))
	assert.NoError(t, err, "the second commit was not pulled")
}

// watchSite is exporterSite whose instance x watches two layers with the given icons.
func watchSite(t testing.TB, extra string, icons ...string) string {
	t.Helper()
	cfg := exporterSite(t, extra)
	rules := ""
	for i, icon := range icons {
		rules += "    - {layer: l" + strconv.Itoa(i) + ", classes: [FireplaceBase], icon: " + icon + "}\n"
	}
	writeFile(t, filepath.Join(filepath.Dir(cfg), "site", "instances", "x", "instance.yaml"), `name: x
product: dayz-stable
map: empty.m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2302, rcon: 2306, query: 27016}
network: host
admin_map:
  watch:
`+rules)
	return cfg
}

func TestSiteValidateWarnsAboutUnknownIconsFromTheBuiltInFont(t *testing.T) {
	cfg := watchSite(t, "", "car", "firee")
	out, err := runCmd(t, "site", "validate", "--config", cfg)
	require.NoError(t, err, "validate: %s", out)
	assert.Contains(t, out, `admin_map icon "firee" is not in the Fork Awesome font`,
		"the built-in stylesheet knows no firee")
	assert.NotContains(t, out, `admin_map icon "car"`, "car is in the built-in stylesheet")
}

func TestSiteValidateChecksIconsAgainstAWebAssetsOverride(t *testing.T) {
	dir := t.TempDir()
	css := filepath.Join(dir, "fork-awesome", "css")
	require.NoError(t, os.MkdirAll(css, 0o750))
	writeFile(t, filepath.Join(css, "fork-awesome.css"), ".fa-fire:before{content:\"\\f06d\"}\n")
	cfg := watchSite(t, "web:\n  assets: "+dir+"\n", "fire", "car")
	out, err := runCmd(t, "site", "validate", "--config", cfg)
	require.NoError(t, err, "validate: %s", out)
	assert.Contains(t, out, `admin_map icon "car" is not in the Fork Awesome font`,
		"the override lacks car, so it is reported although the built-in stylesheet has it")
	assert.NotContains(t, out, `admin_map icon "fire"`, "fire is in the override")
}

func TestStopWithCountdownOptions(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	for _, tc := range []struct {
		flags []string
		want  jobs.Timeline
	}{
		{[]string{"--graceful"}, jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3}},
		{[]string{"--minutes", "5", "--lock", "2", "--kick", "1", "--text", "Maintenance"}, jobs.Timeline{Minutes: 5, Lock: 2, Kick: 1, Text: "Maintenance"}},
		{[]string{"--text", "Maintenance"}, jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3, Text: "Maintenance"}},
	} {
		out, err := e.run(append([]string{"stop", "x"}, tc.flags...)...)
		require.NoError(t, err, "dzo stop x %v: %s", tc.flags, out)
		assert.Equal(t, tc.want, e.request("x").Timeline, "%v", tc.flags)
	}
	// the countdown options need the site; an unknown instance fails instead of stopping plainly
	_, err := e.run("stop", "nope", "--graceful")
	assert.Error(t, err, "an unknown instance must fail")
}

// allSite is exporterSite with a second instance, y, for the --all commands.
func allSite(t testing.TB) string {
	t.Helper()
	cfg := exporterSite(t, "")
	writeFile(t, filepath.Join(filepath.Dir(cfg), "site", "instances", "y", "instance.yaml"), `name: y
product: dayz-stable
map: empty.m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2402, rcon: 2406, query: 27116}
network: host
`)
	return cfg
}

func TestStartAllNeedsNameOrAll(t *testing.T) {
	_, err := runCmd(t, "start")
	require.Error(t, err, "start without a name and without --all must fail")
	_, err = runCmd(t, "start", "--all", "x")
	assert.Error(t, err, "start --all together with a name must fail")
}

func TestStartAllContinuesAfterAFailure(t *testing.T) {
	e := newCLIEnv(t, allSite(t))
	e.put("fails-x", "")
	out, err := e.run("start", "--all")
	require.ErrorContains(t, err, "1 instance(s) failed", "one failing instance must fail the run")
	assert.Contains(t, out, "no bus")
	assert.Equal(t, jobs.KindStart, e.request("y").Kind, "y was started although x failed")
}

func TestStopAllNeedsNameOrAll(t *testing.T) {
	_, err := runCmd(t, "stop")
	require.Error(t, err, "stop without a name and without --all must fail")
	_, err = runCmd(t, "stop", "--all", "x")
	assert.Error(t, err, "stop --all together with a name must fail")
}

func TestStopAll(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	out, err := e.run("stop", "--all")
	require.NoError(t, err, "stop --all: %s", out)
	for _, n := range []string{"x", "y"} {
		assert.Equal(t, jobs.KindStop, e.request(n).Kind, n)
		assert.Equal(t, jobs.Timeline{}, e.request(n).Timeline, n)
		assert.True(t, e.request(n).KeepMark, n)
	}
	_, err = e.run("stop", "x")
	require.NoError(t, err)
	assert.False(t, e.request("x").KeepMark, "a stop of this server replaces the mark")
	_, err = e.run("stop", "--all", "--graceful")
	require.NoError(t, err)
	for _, n := range []string{"x", "y"} {
		assert.Equal(t, 30, e.request(n).Minutes, "%s counts down", n)
		assert.True(t, e.request(n).KeepMark, n)
	}
}

func TestStopAllContinuesAfterAResolveFailure(t *testing.T) {
	cfg := allSite(t)
	writeFile(t, filepath.Join(filepath.Dir(cfg), "site", "instances", "y", "instance.yaml"), `name: y
product: nonexistent
map: empty.m
mission_source: {git: g, ref: r, path: p}
ports: {game: 2402, rcon: 2406, query: 27116}
network: host
`)
	e := newCLIEnv(t, cfg)
	_, err := e.run("stop", "--all", "--graceful")
	require.ErrorContains(t, err, "1 instance(s) failed", "one instance failing to resolve must fail the run")
	assert.Equal(t, jobs.KindStop, e.request("x").Kind, "x was stopped although y does not resolve")
	assert.Empty(t, e.read("request-y.json"))
}

func TestStopAllWithNoInstances(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.yaml")
	writeFile(t, cfg, "paths:\n  data: "+dir+"\n")
	e := newCLIEnv(t, cfg)
	for _, flag := range []string{"--graceful", "--cancel"} {
		out, err := e.run("stop", "--all", flag)
		require.NoError(t, err, "stop --all %s on an empty site: %s", flag, out)
	}
}

// The stop of a server does not depend on the job.
func TestStopWithoutAJob(t *testing.T) {
	for name, tc := range map[string]struct {
		breaks func(e *cliEnv)
		why    string
	}{
		"systemd-run fails": {func(e *cliEnv) { e.put("fails-x", "") }, "no bus"},
		"no request":        {func(e *cliEnv) { writeFile(e.t, filepath.Join(e.cfg.Paths.DB, "jobs"), "in the way") }, "not a directory"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCLIEnv(t, announcingSite(t))
			tc.breaks(e)
			out, err := e.run("stop", "x")
			require.NoError(t, err, out)
			assert.Equal(t, "--user stop dzo-x.service", e.systemctl())
			assert.Contains(t, out, tc.why)
			assert.Contains(t, out, "without a countdown")
			assert.Contains(t, out, "not marked as in maintenance")

			out, err = e.run("stop", "x", "--minutes", "5")
			require.NoError(t, err, out)
			assert.Equal(t, 2, strings.Count(e.systemctl(), "stop dzo-x.service"))
			assert.Contains(t, out, "without the countdown of 5 minutes")

			_, err = e.run("restart", "x")
			require.ErrorContains(t, err, tc.why, "only a stop does that")
			assert.Equal(t, 2, strings.Count(e.systemctl(), " dzo-x.service"))
		})
	}
	t.Run("all", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("fails-x", "")
		out, err := e.run("stop", "--all", "--graceful")
		require.NoError(t, err, out)
		assert.Equal(t, "--user stop dzo-x.service", e.systemctl())
		assert.Contains(t, out, "x stops at once, without the countdown of 30 minutes")
		assert.Contains(t, out, "y: the stop is done")
	})
	t.Run("and systemctl fails too", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("fails-x", "")
		e.put("systemctl", "#!/bin/sh\nexit 1\n")
		_, err := e.run("stop", "x")
		require.Error(t, err)
	})
	t.Run("not when a stop runs", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.running("x", jobs.KindStop, jobs.PhaseStopping)
		_, err := e.run("stop", "x")
		require.ErrorContains(t, err, "a stop of x is running")
		assert.Empty(t, e.systemctl())
	})
	t.Run("not with a bad request", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		_, err := e.run("stop", "x", "--minutes", "5", "--lock", "9")
		require.ErrorContains(t, err, "minutes")
		assert.Empty(t, e.systemctl())
	})
}

// What the stop could not write matters only if the server has no mark that says it.
func TestStopWithoutAJobLooksAtTheMark(t *testing.T) {
	const (
		unmarked = "not marked as in maintenance"
		notSaved = "--no-start-after-reboot was not saved"
	)
	at := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		mark *jobs.Mark
		args []string
		says []string
		not  []string
	}{
		"no mark":            {says: []string{unmarked}, not: []string{notSaved}},
		"no mark, stay down": {args: []string{"--no-start-after-reboot"}, says: []string{unmarked, notSaved}},
		"a mark":             {mark: &jobs.Mark{By: "anna", Since: at, StartAfterReboot: true}, says: []string{"x stays in maintenance", "by anna", "it starts again after a reboot"}, not: []string{unmarked, notSaved}},
		"a mark, stay down":  {mark: &jobs.Mark{By: "anna", StartAfterReboot: true}, args: []string{"--no-start-after-reboot"}, says: []string{"x stays in maintenance", notSaved}, not: []string{unmarked}},
		"stays down already": {mark: &jobs.Mark{By: "anna"}, args: []string{"--no-start-after-reboot"}, says: []string{"x stays in maintenance", "stays stopped after a reboot"}, not: []string{unmarked, notSaved}},
	} {
		for _, which := range []string{"x", "--all"} {
			t.Run(name+" "+which, func(t *testing.T) {
				e := newCLIEnv(t, announcingSite(t))
				e.put("fails-x", "")
				if tc.mark != nil {
					require.NoError(t, e.store.SetMark("x", *tc.mark))
				}
				out, err := e.run(append([]string{"stop", which}, tc.args...)...)
				require.NoError(t, err, out)
				for _, s := range tc.says {
					assert.Contains(t, out, s)
				}
				for _, s := range tc.not {
					assert.NotContains(t, out, s)
				}
			})
		}
	}
	t.Run("a mark that cannot be read", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("fails-x", "")
		writeFile(t, e.store.MarkPath("x"), "{")
		out, err := e.run("stop", "x", "--no-start-after-reboot")
		require.NoError(t, err, out)
		assert.Contains(t, out, "the maintenance mark of x cannot be read")
		assert.Contains(t, out, notSaved)
		assert.NotContains(t, out, unmarked)
	})
	t.Run("the server runs in spite of its mark", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		e.put("fails-x", "")
		e.put("state", "active")
		require.NoError(t, e.store.SetMark("x", jobs.Mark{By: "anna"}))
		out, err := e.run("stop", "x", "--no-start-after-reboot")
		require.NoError(t, err, out)
		assert.Contains(t, out, "does not count")
		assert.Contains(t, out, notSaved)
		assert.NotContains(t, out, "stays in maintenance")
	})
	t.Run("the configuration does not load", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		writeFile(t, e.cfgPath, "paths: [\n")
		out, err := e.run("stop", "x", "--no-start-after-reboot")
		require.NoError(t, err, out)
		assert.Contains(t, out, "Unless it was in maintenance before")
		assert.Contains(t, out, notSaved)
	})
}

func TestInterruptedWhileAStopWaits(t *testing.T) {
	for _, args := range [][]string{{"stop", "x"}, {"stop", "--all"}} {
		e := newCLIEnv(t, announcingSite(t))
		r := e.running("x", jobs.KindRestart, jobs.PhaseAnnouncing)
		b := e.start(args...)
		b.says("x: waiting until a restart (manual by bob) hands over to the stop")
		require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
		assert.Equal(t, 130, exitCode(b.wait()), "%v", args)
		assert.Contains(t, b.out.String(), "x: the stop was withdrawn and has not stopped the server")
		assert.NotContains(t, b.out.String(), "context canceled")
		_, asked := e.store.PeekControl("x", r.ID)
		assert.False(t, asked, "the restart goes on")
		assert.Empty(t, e.systemctl(), "no stop without the job either")
	}
}
