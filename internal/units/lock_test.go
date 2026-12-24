// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowReload makes a reload wait until release is called, and returns when it has begun.
func (e *env) slowReload() (begun func(), release func()) {
	e.t.Helper()
	write(e.t, filepath.Join(e.data, "systemctl"), "#!/bin/sh\necho \"$@\" >> "+filepath.Join(e.data, "systemctl.log")+
		"\ncd "+e.data+"\n[ \"$2\" = daemon-reload ] || exit 0\n: > reloading\ni=0\nwhile [ ! -e go ] && [ $i -lt 1000 ]; do sleep 0.01; i=$((i+1)); done\n")
	return func() {
			require.Eventually(e.t, func() bool { _, err := os.Stat(filepath.Join(e.data, "reloading")); return err == nil }, 10*time.Second, time.Millisecond)
		}, func() {
			write(e.t, filepath.Join(e.data, "go"), "")
		}
}

// syncOther is the units step of a job of another server.
func (e *env) syncOther(ctx context.Context) error {
	o := e.opts
	o.Deploy = []string{"other"}
	_, err := Sync(ctx, o, e.tree(), e.lc, false)
	return err
}

func TestNoSyncWhilePutBackReloads(t *testing.T) {
	e := applied(t, false)
	begun, release := e.slowReload()
	done := make(chan error, 1)
	go func() { _, err := PutBack(t.Context(), e.opts, e.lc, "x", ""); done <- err }()
	begun()
	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := e.syncOther(short)
	assert.Contains(t, e.unit(), "/tools/g1:", "the sync has not written the refused update again")
	require.ErrorIs(t, err, context.DeadlineExceeded, "it waits, but not without a limit")
	_, err = Sync(t.Context(), e.opts, e.tree(), e.lc, true)
	require.NoError(t, err, "a dry run does not wait")
	release()
	require.NoError(t, <-done)
	require.NoError(t, e.syncOther(t.Context()))
	assert.Contains(t, e.unit(), "/tools/g1:", "and then the unit is held back")
}

func TestPutBackDoesNotWaitWithoutALimit(t *testing.T) {
	locked := func(t *testing.T, e *env) (Result, error) {
		t.Helper()
		unlock, err := lock(t.Context(), e.opts.Cfg)
		require.NoError(t, err)
		defer unlock()
		short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		return PutBack(short, e.opts, e.lc, "x", "")
	}
	t.Run("an update to put back", func(t *testing.T) {
		e := applied(t, false)
		_, err := locked(t, e)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "units.lock")
	})
	t.Run("nothing to put back", func(t *testing.T) {
		e := newEnv(t)
		e.sync(false)
		require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))))
		res, err := locked(t, e)
		require.NoError(t, err, "the server does not stay down for that")
		require.Len(t, res.Warnings, 1)
		assert.Contains(t, res.Warnings[0], "units.lock")
	})
}

// A command of an admin has a context without a deadline.
func TestTheLockHasItsOwnLimit(t *testing.T) {
	e := newEnv(t)
	unlock, err := lock(t.Context(), e.opts.Cfg)
	require.NoError(t, err)
	info, err := os.Stat(filepath.Join(e.opts.Cfg.Paths.DB, "units.lock"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		_, err := lock(t.Context(), e.opts.Cfg)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, lockWait, time.Since(start))
	})
	unlock()
	e.sync(false)
	e.sync(false)
}

func TestSyncAfterAFailedReloadOfPutBack(t *testing.T) {
	e := applied(t, false)
	e.failReloads(2)
	_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
	require.ErrorContains(t, err, "daemon-reload")
	calls := len(e.calls())
	require.NoError(t, e.syncOther(t.Context()))
	assert.Contains(t, e.unit(), "/tools/g1:", "the unit is held back")
	g, _ := Applied(e.inst("x"))
	assert.Equal(t, "g1", g.Mods["@tools"])
	require.Greater(t, len(e.calls()), calls)
	assert.Contains(t, e.calls()[calls], "daemon-reload", "systemd still has the update")

	e.failReloads(2)
	_, err = PutBack(t.Context(), e.opts, e.lc, "x", "")
	require.NoError(t, err, "now it has not")
}

// The reload of `dzo instance apply` failed, which is only a warning.
func TestPutBackAfterAFailedReloadOfAnApply(t *testing.T) {
	// The server ran g1, systemd has g2, and the admin went back to g1.
	back := func(t *testing.T) *env {
		t.Helper()
		e := applied(t, false)
		e.current("tools", "g1")
		e.failReloads(1)
		require.NotEmpty(t, e.sync(false).Warnings)
		require.Contains(t, e.unit(), "/tools/g1:")
		return e
	}
	t.Run("the reload works now", func(t *testing.T) {
		e := back(t)
		_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.NoError(t, err)
		e.failReloads(2)
		_, err = PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.NoError(t, err)
	})
	t.Run("the reload fails again", func(t *testing.T) {
		e := back(t)
		e.failReloads(4)
		for range 2 {
			_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
			require.ErrorContains(t, err, "daemon-reload", "systemd would start g2")
		}
	})
	t.Run("a mark that cannot be read", func(t *testing.T) {
		e := back(t)
		for _, content := range []string{"", "{"} { // a second write keeps it unknown
			write(t, unreadFile(e.inst("x").Paths.Runtime), content)
			require.NoError(t, markUnread(e.opts, "x"))
			e.failReloads(2)
			_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
			require.ErrorContains(t, err, "daemon-reload")
		}
	})
	t.Run("two applies", func(t *testing.T) {
		e := back(t)
		e.yaml("network: host", "network: host\nparams: {limitFPS: 77}")
		e.failReloads(3)
		require.NotEmpty(t, e.sync(false).Warnings)
		_, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.ErrorContains(t, err, "daemon-reload", "the second write does not hide g2")
	})
	t.Run("a change of the configuration only", func(t *testing.T) {
		e := newEnv(t)
		e.sync(false)
		require.NoError(t, RecordRunning(e.inst("x"), GensOf(e.inst("x"))))
		e.yaml("network: host", "network: host\nparams: {limitFPS: 77}")
		e.failReloads(3)
		require.NotEmpty(t, e.sync(false).Warnings)
		res, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
		require.NoError(t, err, "whatever systemd has, it is no update")
		assert.NotEmpty(t, res.Warnings)
	})
}

func TestPutBackWithoutItsRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	e := applied(t, false)
	runtime := e.inst("x").Paths.Runtime
	require.NoError(t, os.Chmod(runtime, 0o500))       //nolint:gosec // a directory
	t.Cleanup(func() { _ = os.Chmod(runtime, 0o750) }) //nolint:gosec // a directory
	res, err := PutBack(t.Context(), e.opts, e.lc, "x", "")
	require.NoError(t, err, "the unit is right, and systemd has read it")
	assert.NotEmpty(t, res.Warnings)
	assert.Contains(t, e.unit(), "/tools/g1:")
	require.NoError(t, os.Chmod(runtime, 0o750)) //nolint:gosec // a directory
	require.NoError(t, e.syncOther(t.Context()))
	assert.Contains(t, e.unit(), "/tools/g1:", "a sync looks at the unit, not at the wrong record")
}

// With Reload, a failed one is an error, and there is always one.
func TestSyncWithReload(t *testing.T) {
	e := newEnv(t)
	e.sync(false)
	e.opts.Reload = true
	calls := len(e.calls())
	e.sync(false)
	assert.Contains(t, e.calls()[calls], "daemon-reload", "although nothing was written")
	e.failReloads(2) // it tries twice
	_, err := Sync(t.Context(), e.opts, e.tree(), e.lc, false)
	require.ErrorContains(t, err, "daemon-reload")
}
