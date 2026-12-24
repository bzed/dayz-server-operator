// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
)

// other changes the configuration of the server y.
func (e *env) other(old, now string) {
	e.t.Helper()
	path := filepath.Join(e.data, "site", "instances", "y", "instance.yaml")
	b, err := os.ReadFile(path) //nolint:gosec // test fixture
	require.NoError(e.t, err)
	require.Contains(e.t, string(b), old)
	write(e.t, path, strings.Replace(string(b), old, now, 1))
}

// job is the units step of a job of the server x.
func (e *env) job() (Result, error) {
	e.t.Helper()
	o := e.opts
	o.Deploy, o.Only, o.Reload = []string{"x"}, "x", true
	return Sync(e.t.Context(), o, e.tree(), e.lc, false)
}

// two installs both servers, each with a restart timer.
func two(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.install("dayz-experimental", "1")
	e.other("network: host\n", "network: host\nrestarts: {schedule: [\"05:00\"]}\n")
	require.Empty(t, e.sync(false).Failed)
	require.Empty(t, e.unapplied())
	return e
}

func names(paths []string) []string {
	out := []string{}
	for _, p := range paths {
		out = append(out, filepath.Base(p))
	}
	return out
}

func TestASyncOfOneServerLeavesTheOthers(t *testing.T) {
	e := two(t)
	gens := filepath.Join(e.opts.runtime("y"), "generations.json")
	before, err := os.ReadFile(gens) //nolint:gosec // test fixture
	require.NoError(t, err)
	e.install("dayz-experimental", "2")
	require.NoError(t, os.Remove(filepath.Join(e.opts.runtime("y"), "build"))) // the next full sync brings build 2
	e.localMod("tools", "g2")
	e.yaml("04:00", "06:00")
	e.yaml(`backup: {schedule: ["00:00", "Sat 12:30"]}`, "")
	e.yaml("check_interval: 30m", "check_interval: 20m") // the timer of the update check is that of all servers
	e.other("05:00", "07:00")
	n := len(e.calls())
	res, err := e.job()
	require.NoError(t, err)
	require.Empty(t, res.Failed)
	assert.ElementsMatch(t, []string{"dzo-x.container", "dzo-restart-x.timer"}, names(res.Written))
	assert.ElementsMatch(t, []string{"dzo-backup-x.timer", "dzo-backup-x.service"}, names(res.Removed))
	calls := e.calls()[n:]
	assert.Contains(t, calls, "--user enable --now dzo-restart-x.timer", "no other unit")
	assert.Contains(t, calls, "--user disable --now dzo-backup-x.timer")
	after, err := os.ReadFile(gens) //nolint:gosec // test fixture
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
	g, _, err := readGens(gensFile(e.opts.runtime("x")))
	require.NoError(t, err)
	assert.Equal(t, "g2", g.Mods["@tools"])
	assert.Empty(t, e.unapplied(), "what is written is applied")

	left := e.sync(true)
	assert.Subset(t, names(left.Written), []string{"dzo-restart-y.timer", "dzo-update-check.timer"}, "the rest still shows as a change")
	assert.NotContains(t, strings.Join(names(left.Written), " "), "-x.")
}

func TestASyncOfOneServerBesideABrokenOne(t *testing.T) {
	e := two(t)
	unit, err := os.ReadFile(e.opts.quadletFile("y"))
	require.NoError(t, err)
	e.other("network: host\n", "network: host\noverlays: [nope]\n")
	e.localMod("tools", "g2")
	res, err := e.job()
	require.NoError(t, err)
	assert.Equal(t, []string{"dzo-x.container"}, names(res.Written))
	assert.Empty(t, res.Removed)
	warnings := strings.Join(res.Warnings, "\n")
	assert.Contains(t, warnings, "nope")
	assert.Contains(t, warnings, `instance "y"`)
	now, err := os.ReadFile(e.opts.quadletFile("y"))
	require.NoError(t, err)
	assert.Equal(t, string(unit), string(now))

	_, err = Sync(t.Context(), e.opts, e.tree(), e.lc, false)
	require.ErrorContains(t, err, "nope", "a sync of the site is as strict as before")
	e.yaml("network: host", "network: host\noverlays: [mine]")
	_, err = e.job()
	require.ErrorContains(t, err, "mine", "the own server is not left out")
}

// What an earlier sync could not do for the others is still open after a job.
func TestASyncOfOneServerKeepsTheNoteOfTheOthers(t *testing.T) {
	for _, verb := range []string{"daemon-reload", "enable", "disable"} {
		t.Run(verb, func(t *testing.T) {
			e := two(t)
			e.yaml("04:00", "06:00")
			e.yaml(`backup: {schedule: ["00:00", "Sat 12:30"]}`, "")
			e.other("restarts: {schedule: [\"05:00\"]}\n", "")
			e.refuse(verb)
			require.NotEmpty(t, e.sync(false).Failed)
			require.Subset(t, e.unapplied(), []string{"dzo-restart-x.timer", "dzo-restart-y.timer"})
			e.refuse()
			n := len(e.calls())
			res, err := e.job()
			require.NoError(t, err)
			require.Empty(t, res.Failed)
			assert.Contains(t, e.unapplied(), "dzo-restart-y.timer")
			assert.NotContains(t, strings.Join(e.unapplied(), " "), "-x.", "its own are done")
			calls := strings.Join(e.calls()[n:], "\n")
			assert.Contains(t, calls, "disable --now dzo-backup-x.timer")
			assert.NotContains(t, calls, "-y.")

			n = len(e.calls())
			require.Empty(t, e.sync(false).Failed)
			assert.Contains(t, strings.Join(e.calls()[n:], "\n"), "disable --now dzo-restart-y.timer", "nobody forgot it")
			assert.Empty(t, e.unapplied())
		})
	}
}

func TestASyncOfOneServerThatSystemdRefuses(t *testing.T) {
	e := two(t)
	e.yaml("04:00", "06:00")
	e.refuse("enable")
	res, err := e.job()
	require.NoError(t, err)
	require.Len(t, res.Failed, 1)
	assert.Contains(t, e.unapplied(), "dzo-restart-x.timer")
	e.refuse()
	_, err = e.job()
	require.NoError(t, err)
	assert.Empty(t, e.unapplied())
}

func TestASyncOfOneServerWithANoteThatCannotBeRead(t *testing.T) {
	e := two(t)
	write(t, notePath(e.opts), "{")
	_, err := e.job()
	require.NoError(t, err)
	assert.Equal(t, []string{"units.unapplied.json"}, e.unapplied(), "nobody knows what is missing for the others")
	require.Empty(t, e.sync(false).Failed)
	assert.Empty(t, e.unapplied())
}

// A job begins and ends while a sync of the site enables its units. Each of them closes its own part.
func TestASyncOfOneServerWithinAnother(t *testing.T) {
	for _, refused := range []bool{false, true} {
		e := two(t)
		e.yaml("04:00", "06:00")
		e.other("05:00", "07:00")
		sc := filepath.Join(e.data, "systemctl")
		write(t, sc, "#!/bin/sh\ncd "+e.data+"\n[ \"$2\" = enable ] || exit 0\n: > first\ni=0\nwhile [ ! -e go ] && [ $i -lt 1000 ]; do sleep 0.01; i=$((i+1)); done\n[ ! -e refuse ]\n")
		done := make(chan Result, 1)
		tree := e.tree()
		go func() { res, _ := Sync(t.Context(), e.opts, tree, e.lc, false); done <- res }()
		require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(e.data, "first")); return err == nil }, 10*time.Second, time.Millisecond)
		site := e.lc
		e.lc = instance.Lifecycle{Command: "true"}
		_, err := e.job()
		require.NoError(t, err)
		e.lc = site
		assert.Contains(t, e.unapplied(), "dzo-restart-y.timer", "that is not enabled yet")
		if refused {
			write(t, filepath.Join(e.data, "refuse"), "")
		}
		write(t, filepath.Join(e.data, "go"), "")
		assert.Len(t, (<-done).Failed, map[bool]int{true: 1}[refused])
		if refused {
			assert.Contains(t, e.unapplied(), "dzo-restart-y.timer")
		} else {
			assert.Empty(t, e.unapplied())
		}
	}
}
