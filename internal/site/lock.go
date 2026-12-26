// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	// lockWait bounds the wait for the lock, for a caller whose context has no deadline or a later one.
	lockWait = 30 * time.Second
	lockPoll = 50 * time.Millisecond
)

// Lock takes the lock of the site checkout: one dzo at a time changes the files of the site or
// moves the checkout on the branch, so that an edit during the download of a save job is seen
// before that job pushes. It is not reentrant. A caller that only reads does not take it.
func Lock(ctx context.Context, dbDir string) (unlock func(), err error) {
	path := filepath.Join(dbDir, "site.lock")
	if err := os.MkdirAll(dbDir, 0o750); err != nil {
		return nil, fmt.Errorf("site: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // dzo's own db dir
	if err != nil {
		return nil, fmt.Errorf("site: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil // which releases it; a second call does nothing
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close()
			return nil, fmt.Errorf("site: lock %s: %w", path, err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("site: another dzo process works on the site checkout and holds %s: %w", path, ctx.Err())
		case <-tick.C:
		}
	}
}
