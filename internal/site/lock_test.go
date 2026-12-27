// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLockHoldsTheSiteCheckout(t *testing.T) {
	db := t.TempDir()
	unlock, err := Lock(t.Context(), db)
	require.NoError(t, err, "Lock")
	info, err := os.Stat(filepath.Join(db, "site.lock"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the lock file is not readable for others")

	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = Lock(short, db)
	require.ErrorIs(t, err, context.DeadlineExceeded, "a second holder waits, but not without a limit")
	require.ErrorContains(t, err, "another dzo process works on the site checkout")

	unlock()
	unlock2, err := Lock(t.Context(), db)
	require.NoError(t, err, "the lock is free after the unlock")
	unlock2()
}

// A command of an admin has a context without a deadline; the lock stops waiting on its own.
func TestTheLockOfTheSiteHasItsOwnLimit(t *testing.T) {
	db := t.TempDir()
	unlock, err := Lock(t.Context(), db)
	require.NoError(t, err)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		_, err := Lock(t.Context(), db)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, lockWait, time.Since(start))
	})
	unlock()
}

// The lock is a file lock of the host, not a name in this process: a second dzo, or a
// second open file of the same process, is refused.
func TestTheLockOfTheSiteIsAHostLock(t *testing.T) {
	db := t.TempDir()
	require.NoError(t, os.MkdirAll(db, 0o750))
	held, err := os.OpenFile(filepath.Join(db, "site.lock"), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // test fixture
	require.NoError(t, err)
	defer func() { _ = held.Close() }()
	require.NoError(t, syscall.Flock(int(held.Fd()), syscall.LOCK_EX))

	short, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = Lock(short, db)
	require.ErrorContains(t, err, "another dzo process works on the site checkout")
}
