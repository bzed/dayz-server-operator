// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/config"
)

// refuse makes systemctl fail for the verbs, and for no other.
func (e *env) refuse(verbs ...string) {
	e.t.Helper()
	write(e.t, filepath.Join(e.data, "systemctl"), "#!/bin/sh\necho \"$@\" >> "+filepath.Join(e.data, "systemctl.log")+
		"\ncase \" "+strings.Join(verbs, " ")+" \" in *\" $2 \"*) echo no $2; exit 1 ;; esac\nexit 0\n")
}

// unapplied has the names without the directories.
func (e *env) unapplied() []string {
	out := []string{}
	for _, p := range Unapplied(e.opts) {
		out = append(out, filepath.Base(p))
	}
	return out
}

func TestSyncSaysWhatSystemdRefused(t *testing.T) {
	for _, verb := range []string{"daemon-reload", "enable", "disable"} {
		t.Run(verb, func(t *testing.T) {
			e := newEnv(t)
			require.Empty(t, e.sync(false).Failed)
			assert.Empty(t, e.unapplied())
			e.yaml(`backup: {schedule: ["00:00", "Sat 12:30"]}`, "")
			e.yaml("04:00", "05:00")
			e.refuse(verb)
			res := e.sync(false)
			require.Len(t, res.Failed, 1)
			require.ErrorContains(t, res.Failed[0], verb)
			assert.NotContains(t, strings.Join(res.Warnings, "\n"), "no "+verb, "said once")
			assert.Subset(t, e.unapplied(), []string{"dzo-restart-x.timer", "dzo-backup-x.timer", "dzo-backup-x.service"})
			fi, err := os.Stat(filepath.Join(e.opts.Cfg.Paths.DB, "units.unapplied.json"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())

			// The files are right by now, and it still is not applied.
			res = e.sync(false)
			assert.Empty(t, res.Written)
			assert.NotEmpty(t, res.Failed)
			assert.NotEmpty(t, e.unapplied())

			e.refuse()
			n := len(e.calls())
			require.Empty(t, e.sync(false).Failed)
			assert.Empty(t, e.unapplied())
			calls := strings.Join(e.calls()[n:], "\n")
			assert.Contains(t, calls, "daemon-reload")
			assert.Contains(t, calls, "disable --now dzo-backup-x.timer", "it was not stopped yet")
			n = len(e.calls())
			e.sync(false)
			assert.NotContains(t, strings.Join(e.calls()[n:], "\n"), "disable")
		})
	}
}

// A unit that is wanted again is not switched off because of an older sync.
func TestAUnitThatCameBackStaysOn(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	const backup = `backup: {schedule: ["00:00", "Sat 12:30"]}`
	e.yaml(backup, "#none")
	e.refuse("disable")
	require.NotEmpty(t, e.sync(false).Failed)
	e.yaml("#none", backup)
	n := len(e.calls())
	require.Empty(t, e.sync(false).Failed)
	assert.NotContains(t, strings.Join(e.calls()[n:], "\n"), "disable")
	assert.Empty(t, e.unapplied())
}

// A server that left the site while systemd refused, and is back in it, may run. An older sync does not switch it
// off, also when its unit is a quadlet now or is not written because something is missing.
func TestAServerThatCameBackStaysOn(t *testing.T) {
	for name, back := range map[string]func(e *env){
		"as a quadlet": func(e *env) { e.opts.Cfg.Podman.Mode = config.PodmanLocal },
		"with something missing": func(e *env) {
			e.yaml("- {local: tools, server: true}", "- {local: gone, server: true}")
			write(e.t, filepath.Join(e.data, "site", "site.yaml"), "image: localhost/dzo-runtime:test\nlocal_mods:\n  gone: {path: "+filepath.Join(e.data, "gone")+"}\n")
		},
	} {
		for _, verb := range []string{"daemon-reload", "disable"} {
			t.Run(name+" after "+verb, func(t *testing.T) {
				e := newEnv(t)
				e.remote()
				e.sync(false)
				dir := filepath.Join(e.data, "site", "instances", "x")
				require.NoError(t, os.Rename(dir, filepath.Join(e.data, "away")))
				e.refuse(verb)
				require.NotEmpty(t, e.sync(false).Failed)
				require.NoError(t, os.Rename(filepath.Join(e.data, "away"), dir))
				back(e)
				e.refuse()
				n := len(e.calls())
				require.Empty(t, e.sync(false).Failed)
				assert.NoFileExists(t, e.opts.serviceFile("x"), "the case of this test: the service is not wanted")
				assert.NotContains(t, strings.Join(e.calls()[n:], "\n"), "dzo-x.service")
				assert.Empty(t, e.unapplied())
			})
		}
	}
}

// Nothing was to be written, and the timers do not run.
func TestAFailedEnableWithoutAChange(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	e.refuse("enable")
	res := e.sync(false)
	require.Empty(t, res.Written)
	require.Len(t, res.Failed, 1)
	assert.Contains(t, e.unapplied(), "dzo-restart-x.timer")
	assert.NotContains(t, e.unapplied(), "dzo-restart-x.service", "only what was to be enabled")
	e.refuse()
	e.sync(false)
	assert.Empty(t, e.unapplied())
}

func TestASyncThatWasCutOff(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	e.yaml("04:00", "05:00")
	ctx, cancel := context.WithCancel(t.Context())
	write(t, filepath.Join(e.data, "systemctl"), "#!/bin/sh\ntouch "+e.data+"/inside\nexec sleep 60\n")
	done := make(chan Result, 1)
	go func() {
		res, _ := Sync(ctx, e.opts, e.tree(), e.lc, false)
		done <- res
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(e.data, "inside")); return err == nil }, 10*time.Second, time.Millisecond)
	assert.Contains(t, e.unapplied(), "dzo-restart-x.timer", "also while it runs, because it can be killed")
	cancel()
	assert.NotEmpty(t, (<-done).Failed)
	assert.Contains(t, e.unapplied(), "dzo-restart-x.timer")

	// A dry run changes nothing about that.
	e.refuse()
	e.sync(true)
	assert.NotEmpty(t, e.unapplied())
}

// The result of a sync that another one has overtaken does not count.
func TestTheLastSyncDecides(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	e.yaml("04:00", "05:00")
	// The enable of the first sync begins the second, which systemd refuses.
	other := make(chan Result, 1)
	write(t, filepath.Join(e.data, "systemctl"), "#!/bin/sh\n[ \"$2\" = enable ] && [ ! -e "+e.data+"/first ] && { touch "+e.data+"/first; while [ ! -e "+e.data+"/go ]; do sleep 0.01; done; }\nexit 0\n")
	first := make(chan Result, 1)
	tree := e.tree()
	go func() { res, _ := Sync(t.Context(), e.opts, tree, e.lc, false); first <- res }()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(e.data, "first")); return err == nil }, 10*time.Second, time.Millisecond)
	second := e.lc
	second.Command = filepath.Join(e.data, "refuses")
	write(t, second.Command, "#!/bin/sh\necho no\nexit 1\n")
	require.NoError(t, os.Chmod(second.Command, 0o755)) //nolint:gosec // fixture
	go func() { res, _ := Sync(t.Context(), e.opts, tree, second, false); other <- res }()
	assert.NotEmpty(t, (<-other).Failed)
	write(t, filepath.Join(e.data, "go"), "")
	assert.Empty(t, (<-first).Failed)
	assert.Contains(t, e.unapplied(), "dzo-restart-x.timer", "the second one has told systemd nothing")
}

// The unit of a server that systemd has not read, because the reload of a job failed, is not applied either.
func TestAnUnreadUnitIsNotApplied(t *testing.T) {
	for _, remote := range []bool{false, true} {
		e := applied(t, remote)
		require.NoError(t, markUnread(e.opts, "x"))
		want := "dzo-x.container"
		if remote {
			want = "dzo-x.service"
		}
		assert.Equal(t, []string{want}, e.unapplied())
		require.Empty(t, e.sync(false).Failed)
		assert.Empty(t, e.unapplied())
	}
}

func TestANoteThatCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	write(t, filepath.Join(e.opts.Cfg.Paths.DB, "units.unapplied.json"), "{")
	assert.Equal(t, []string{"units.unapplied.json"}, e.unapplied(), "nobody knows what is missing")
	n := len(e.calls())
	require.Empty(t, e.sync(false).Failed)
	assert.True(t, slices.ContainsFunc(e.calls()[n:], func(s string) bool { return strings.Contains(s, "daemon-reload") }))
	assert.Empty(t, e.unapplied())
}
