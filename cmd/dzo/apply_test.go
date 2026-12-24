// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/control"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// serving is the Control of a dzo serve that has loaded the site as it is now. Its systemd-run does not start the
// command, it writes it to the returned file.
func (e *jobEnv) serving() (c *control.Control, load func(), started string) {
	e.t.Helper()
	started = filepath.Join(e.ctl, "started")
	run := filepath.Join(e.ctl, "systemd-run")
	writeFile(e.t, run, "#!/bin/sh\necho \"$@\" > "+started+"\n")
	require.NoError(e.t, os.Chmod(run, 0o755)) //nolint:gosec // test fixture, needs to run
	lc := instance.Lifecycle{Command: filepath.Join(e.ctl, "systemctl"), UserMode: true}
	c = control.New(control.Options{
		Cfg: e.cfg, Hubs: admin.NewRegistry(e.t.TempDir()), Lifecycle: lc,
		Launcher: jobs.Launcher{LC: lc, SystemdRun: run, Bin: "dzo", ConfigPath: e.cfgPath},
		Units:    siteUnits(e.cfgPath), Scrub: scrubberOfAll(e.cfg), Logf: e.t.Logf,
	})
	load = func() {
		e.t.Helper()
		fp, err := site.Fingerprint(e.cfg.Paths.Site)
		require.NoError(e.t, err)
		tree, err := site.LoadTree(e.cfg.Paths.Site)
		require.NoError(e.t, err)
		c.Reloaded(tree)
		c.Loaded(fp)
	}
	load()
	return c, load, started
}

// service runs the command that systemd-run was given.
func (e *jobEnv) service(started string) error {
	e.t.Helper()
	b, err := os.ReadFile(started) //nolint:gosec // test fixture
	require.NoError(e.t, err)
	_, command, found := strings.Cut(string(b), " -- dzo ")
	require.True(e.t, found, string(b))
	_, err = runCmd(e.t, strings.Fields(command)...)
	return err
}

// The whole way: a change shows, the apply writes the unit, and after the reload of dzo serve nothing is changed.
func TestApplyFromServe(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	c, load, started := e.serving()
	state := func() api.ConfigState {
		t.Helper()
		s, err := c.ConfigState(t.Context())
		require.NoError(t, err)
		return s
	}
	s := state()
	require.Empty(t, s.Changed)
	require.Empty(t, s.Error)

	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	writeFile(t, e.yaml(), string(b)+"params: {limitFPS: 77}\n")
	require.NoError(t, c.Apply(t.Context(), "mara"))
	assert.Equal(t, []string{"dzo-x.container", "instances/x/instance.yaml"}, state().Changed)
	e.let("serve", true)
	require.NoError(t, e.service(started))
	assert.Contains(t, e.unit(), "-limitFPS=77")
	assert.Contains(t, e.calls(), "reload dzo-serve.service")
	load() // that reload

	s = state()
	assert.Empty(t, s.Changed)
	require.NotNil(t, s.Last)
	assert.True(t, s.Last.OK)
	assert.Equal(t, "mara", s.Last.Actor)
	assert.Contains(t, s.Last.Output, "wrote ")
	assert.Contains(t, s.Last.Output, "dzo-x.container")
}

func TestUnitsSyncResultHidesSecrets(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	file := filepath.Join(e.cfg.Paths.DB, "apply.json")
	writeFile(t, filepath.Join(e.cfg.Paths.Secrets, "rcon", "x"), "hunter2\n")
	writeFile(t, e.cfgPath, "paths:\n  data: "+e.data+"\nnotify: {discord: [{name: default, url: \"https://hooks.example/abc\"}]}\n")
	b, err := os.ReadFile(e.yaml())
	require.NoError(t, err)
	result := func() (api.ApplyResult, string) {
		t.Helper()
		var r api.ApplyResult
		b, err := os.ReadFile(file) //nolint:gosec // test fixture
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &r))
		return r, string(b)
	}
	writeFile(t, e.yaml(), string(b)+"hunter2: https://hooks.example/abc\n\"https://bot:pw@git\": 1\n")
	out, err := runCmd(t, "units", "sync", "--result", file, "--config", e.cfgPath)
	require.Error(t, err)
	r, raw := result()
	assert.False(t, r.OK)
	assert.Contains(t, r.Output, "error: ")
	assert.Contains(t, r.Output, "field *** not found")
	for _, secret := range []string{"hunter2", "bot:pw"} {
		assert.NotContains(t, raw+out+err.Error(), secret)
	}
	fi, err := os.Stat(file)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

	// It needs no configuration to say that there is none.
	_, err = runCmd(t, "units", "sync", "--result", file, "--config", filepath.Join(e.data, "nope.yaml"))
	require.Error(t, err)
	r, _ = result()
	assert.Contains(t, r.Output, "nope.yaml")

	out, err = runCmd(t, "units", "sync", "--help")
	require.NoError(t, err)
	assert.NotContains(t, out, "--result", "it is for dzo serve")
}
