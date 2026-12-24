// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// whileTheUnitsWait runs a downtime step while another process writes the units: meanwhile runs when the
// step waits for the lock of the units.
func (e *jobEnv) whileTheUnitsWait(p *progress, f downFunc, r jobs.Record, meanwhile func()) (mods []string, err error) {
	e.t.Helper()
	path := filepath.Join(e.cfg.Paths.DB, "units.lock")
	held, err := os.OpenFile(path, os.O_RDWR, 0o600) //nolint:gosec // test fixture
	require.NoError(e.t, err)
	defer func() { _ = held.Close() }()
	require.NoError(e.t, syscall.Flock(int(held.Fd()), syscall.LOCK_EX))
	path, err = filepath.EvalSymlinks(path)
	require.NoError(e.t, err)

	done := make(chan struct{})
	go func() {
		defer close(done)
		mods, err = p.run(e.t.Context(), f, r)
	}()
	require.Eventually(e.t, func() bool {
		open := 0
		fds, _ := os.ReadDir("/proc/self/fd")
		for _, fd := range fds {
			if to, _ := os.Readlink(filepath.Join("/proc/self/fd", fd.Name())); to == path {
				open++
			}
		}
		return open > 1 // ours and that of the step
	}, 20*time.Second, time.Millisecond)
	meanwhile()
	require.NoError(e.t, held.Close())
	<-done
	return mods, err
}

// A mod that is installed while the units step waits for the lock must not get into the unit without its
// hooks.
func TestAModInstalledWhileTheUnitsStepWaits(t *testing.T) {
	t.Run("deploy", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		var p progress
		mods, err := e.whileTheUnitsWait(&p, e.deploy(), jobs.Record{}, func() { e.mod("g2") })
		require.NoError(t, err)
		assert.Equal(t, []string{"@tools"}, mods)
		assert.Equal(t, []string{"pre_update", "snapshot", "units", "post_update"}, p.steps())
		assert.Contains(t, p.points, "mods:@tools=g1")
		assert.Equal(t, 1, strings.Count(e.hooked(), `"pre_update"`))
		assert.Equal(t, 1, strings.Count(e.hooked(), `"post_update"`))
		assert.Contains(t, e.unit(), "/tools/g2:")
	})
	t.Run("deploy that the hook refuses", func(t *testing.T) {
		e := newJobEnv(t, t.TempDir())
		writeHook(t, e.data, "pre_update.sh", "exit 1")
		var p progress
		_, err := e.whileTheUnitsWait(&p, e.deploy(), jobs.Record{}, func() { e.mod("g2") })
		require.ErrorContains(t, err, "nothing was changed")
		assert.Contains(t, e.unit(), "/tools/g1:")
		assert.NotContains(t, e.unit(), "/tools/g2:")
	})
	t.Run("upgrade", func(t *testing.T) {
		e, _ := upgradeEnv(t, t.TempDir())
		var p progress
		mods, err := e.whileTheUnitsWait(&p, e.upgrade(), upgradeTo2(), func() { e.mod("g2") })
		require.NoError(t, err)
		assert.Equal(t, []string{"@tools"}, mods)
		assert.Contains(t, p.points, "mods:@tools=g1")
		assert.Equal(t, 1, strings.Count(e.hooked(), `"post_update"`))
		assert.Contains(t, e.unit(), "/tools/g2:")
		assert.Contains(t, e.unit(), "/dayz-stable/2:/dayz")
		assert.Equal(t, "2", e.pin())
	})
}
