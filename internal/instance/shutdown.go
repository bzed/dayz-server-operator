// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/bzed/dayz-server-operator/internal/battleye"
)

// ShutdownRCon bounds the login to RCon and the wait for the answer to #shutdown, each. TimeoutStopSec of the unit
// has to be longer than both, ShutdownOptions.Timeout and the stop of podman together.
const ShutdownRCon = 10 * time.Second

// ShutdownOptions configures Shutdown.
type ShutdownOptions struct {
	Timeout time.Duration                           // how long to wait for the process to exit; default 30s
	Poll    time.Duration                           // how often to look; default 1s
	Running func(ctx context.Context) (bool, error) // reports whether the server process is still there
	Sleep   func(time.Duration)                     // for tests
	Log     func(format string, args ...any)        // progress, may be nil
}

// Shutdown asks the server to shut down (RCon #shutdown) and waits until its process is gone. It
// returns whether the process exited in time. A server that does not answer gets the same time. It
// never kills anything: when it returns false the caller (the unit's own stop) ends the process. A
// server that cannot be asked is not an error either, the caller falls back the same way.
func Shutdown(ctx context.Context, c Commander, o ShutdownOptions) (bool, error) {
	logf := func(format string, a ...any) {
		if o.Log != nil {
			o.Log(format, a...)
		}
	}
	if o.Running == nil {
		return false, fmt.Errorf("instance: Shutdown needs Running")
	}
	if up, err := o.Running(ctx); err == nil && !up {
		return true, nil
	}
	cctx, cancel := context.WithTimeout(ctx, ShutdownRCon)
	_, err := c.Command(cctx, "#shutdown")
	cancel()
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return false, ctx.Err()
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, battleye.ErrConnectionLost):
		// It was sent. The server may be saving, and a hard stop would cut that off.
		logf("no answer to #shutdown (%v), it may have taken it", err)
	default:
		logf("RCon #shutdown failed (%v), leaving it to the hard stop", err)
		return false, nil
	}
	timeout, poll := o.Timeout, o.Poll
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if poll <= 0 {
		poll = time.Second
	}
	sleep := o.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	// By the clock too: the looks take their time, and systemd does not wait longer for that.
	wctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for waited := time.Duration(0); waited < timeout && wctx.Err() == nil; waited += poll {
		sleep(poll)
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if up, err := o.Running(wctx); err == nil && !up {
			logf("server exited after %s", waited+poll)
			return true, nil
		}
	}
	logf("server still running after %s, leaving it to the hard stop", timeout)
	return false, nil
}
