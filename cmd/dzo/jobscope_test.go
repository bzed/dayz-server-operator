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
	"github.com/bzed/dayz-server-operator/internal/control"
	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const brokenYAML = "bogus: [\n"

// neighbour adds the server beta, with ports of its own.
func (e *jobEnv) neighbour(more string) {
	e.t.Helper()
	b, err := os.ReadFile(e.yaml())
	require.NoError(e.t, err)
	yaml, _, _ := strings.Cut(string(b), "mods:")
	yaml = strings.NewReplacer("name: x", "name: beta", "2302", "2402", "2306", "2406", "27016", "27116").Replace(yaml)
	writeFile(e.t, e.beta(), yaml+more)
}

func (e *jobEnv) beta() string {
	return filepath.Join(e.data, "site", "instances", "beta", "instance.yaml")
}

// visible is everything about the restarts of x that the API shows to an operator of x.
func (e *jobEnv) visible() string {
	e.t.Helper()
	tree, err := site.LoadTree(e.cfg.Paths.Site)
	if err != nil { // dzo serve goes on with the site that it has
		tree = &site.Tree{Instances: map[string]site.Instance{"x": {Name: "x"}}}
	}
	ctl := control.New(control.Options{Cfg: e.cfg, Hubs: admin.NewRegistry(e.t.TempDir()), Lifecycle: instance.Lifecycle{UserMode: true}})
	ctl.Reloaded(tree)
	st, _ := ctl.State(e.t.Context(), "x") // what is not known does not matter
	h, err := ctl.History("x", 0)
	require.NoError(e.t, err)
	require.NotEmpty(e.t, h)
	require.NotNil(e.t, st.Last)
	b, err := json.Marshal([]any{st, h})
	require.NoError(e.t, err)
	return string(b)
}

func (e *jobEnv) job(kind jobs.Kind, check bool) {
	e.t.Helper()
	id := e.request(jobs.Request{Kind: kind, Reason: jobs.ReasonManual, Timeline: jobs.Timeline{}, Check: check})
	_, _ = runCmd(e.t, "instance", "job", "x", id, "--config", e.cfgPath) // the record has the result
}

// An operator of x may see why its job failed, but not which other servers there are.
func TestTheRecordDoesNotNameOtherServers(t *testing.T) {
	broken := func(e *jobEnv) { writeFile(e.t, e.beta(), brokenYAML) }
	for name, c := range map[string]struct {
		kind  jobs.Kind
		state string
		wrong func(e *jobEnv)
		log   string // what the log says
	}{
		"in the check":             {jobs.KindRestart, "active", broken, "beta/instance.yaml"},
		"while the server is down": {jobs.KindStart, "inactive", broken, "beta/instance.yaml"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newJobEnv(t, t.TempDir())
			e.setState(c.state)
			c.wrong(e)
			e.job(c.kind, true)
			assert.Equal(t, jobs.PhaseFailed, e.record().Phase)
			assert.Contains(t, e.record().Error, "not about this server")
			assert.NotContains(t, e.record().Error+e.visible(), "beta")
			assert.Contains(t, e.visible(), "not about this server")
			assert.Contains(t, e.log(), c.log, "the log has the details")
		})
	}
	t.Run("before the stop", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		r, _, sent := e.quickRunner(func(cmd string) {
			if cmd == "#lock" {
				broken(e)
			}
		})
		rec, err := r.Run(t.Context(), "x", e.request(jobs.Request{
			Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Timeline: jobs.Timeline{Minutes: 5, Lock: 2, Kick: 1},
		}))
		require.NoError(t, err)
		assert.Contains(t, rec.Error, "the server was not stopped")
		assert.Contains(t, rec.Error, "not about this server")
		assert.NotContains(t, rec.Error+e.visible(), "beta")
		alerts, err := json.Marshal(*sent)
		require.NoError(t, err)
		assert.NotContains(t, string(alerts), "beta")
	})
	t.Run("the host is to blame", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads everything")
		}
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		e.neighbour("")
		require.NoError(t, os.Chmod(e.beta(), 0))
		e.job(jobs.KindRestart, true)
		assert.Contains(t, e.record().Error, "the host has an error: permission denied")
		assert.NotContains(t, e.record().Error+e.visible(), "beta")
		assert.Contains(t, e.log(), "beta/instance.yaml", "the log has the details")
	})
	t.Run("both are broken", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		broken(e)
		writeFile(t, e.yaml(), brokenYAML)
		e.job(jobs.KindRestart, true)
		assert.Contains(t, e.record().Error, "x/instance.yaml", "the own error keeps its text")
		assert.NotContains(t, e.record().Error+e.visible(), "beta")
	})
	t.Run("only its own", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.setState("active")
		e.neighbour("")
		writeFile(t, e.yaml(), brokenYAML)
		e.job(jobs.KindRestart, true)
		assert.Contains(t, e.record().Error, "x/instance.yaml")
		assert.NotContains(t, e.record().Error, "not about this server")
	})
	// The jobs of two servers with the same port run; dzo config check and dzo serve refuse the site.
	t.Run("a shared port", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		e.neighbour("")
		b, err := os.ReadFile(e.beta())
		require.NoError(t, err)
		writeFile(t, e.beta(), strings.Replace(string(b), "2402", "2302", 1))
		e.job(jobs.KindRestart, true)
		assert.Equal(t, jobs.PhaseDone, e.record().Phase, e.record().Error)
		assert.NotContains(t, e.visible(), "beta")
	})
}

// The players are kicked by then. The server gets its unit, and the log says what is wrong with the other one.
func TestAJobBesideABrokenServer(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStart} {
		e := newJobEnv(t, t.TempDir())
		e.neighbour("overlays: [nope]\n")
		e.mod("g2")
		e.job(kind, false)
		assert.Equal(t, jobs.PhaseDone, e.record().Phase, e.record().Error)
		assert.Equal(t, []string{"@tools"}, e.record().Installed)
		assert.Contains(t, e.loaded(), "/tools/g2:")
		assert.Contains(t, e.log(), `instance "beta"`)
		assert.NotContains(t, e.visible(), "beta")

		// The rest is for a sync, which goes on refusing the site.
		_, err := runCmd(t, "units", "sync", "--config", e.cfgPath)
		require.ErrorContains(t, err, "nope")
	}
}

// The watchdog writes to the record of a dead job too.
func TestTheWatchdogDoesNotNameOtherServers(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	e.mod("g2")
	e.apply()
	writeFile(t, e.beta(), brokenYAML)
	require.NoError(t, e.store.Save(jobs.Record{
		Request: jobs.Request{ID: jobs.NewID(), Instance: "x", Kind: jobs.KindRestart}, Phase: jobs.PhaseDeploying, Relaunched: true,
	}))
	out, _ := runCmd(t, "watchdog", "--config", e.cfgPath)
	assert.Contains(t, e.record().Error, "the server stays down")
	assert.Contains(t, e.record().Error, "not about this server")
	assert.NotContains(t, e.record().Error+e.visible(), "beta")
	assert.Contains(t, out, "beta/instance.yaml")
}
