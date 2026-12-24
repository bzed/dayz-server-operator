// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package units

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bzed/dayz-server-operator/internal/config"
)

const (
	// lockWait bounds the wait for the lock, for a caller whose context has no deadline or a later one.
	lockWait = 30 * time.Second
	lockPoll = 50 * time.Millisecond
)

// lock takes the lock that everything holds which decides about the units and writes them, from its look
// at the state until systemd has read them. It is not reentrant.
func lock(ctx context.Context, cfg *config.Config) (unlock func(), err error) {
	path := filepath.Join(cfg.Paths.DB, "units.lock")
	if err := os.MkdirAll(cfg.Paths.DB, 0o750); err != nil {
		return nil, fmt.Errorf("units: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // dzo's own db dir
	if err != nil {
		return nil, fmt.Errorf("units: %w", err)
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
			return nil, fmt.Errorf("units: lock %s: %w", path, err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("units: another dzo process writes the units and holds %s: %w", path, ctx.Err())
		case <-tick.C:
		}
	}
}
