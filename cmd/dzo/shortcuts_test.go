// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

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
	}
	_, err = e.run("stop", "--all", "--graceful")
	require.NoError(t, err)
	for _, n := range []string{"x", "y"} {
		assert.Equal(t, 30, e.request(n).Minutes, "%s counts down", n)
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
