// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Lifecycle drives one instance's systemd unit (`systemctl --user
// start/stop/restart dzo-<name>.service`, §C8). Command is overridden in
// tests to point at a fake systemctl script.
type Lifecycle struct {
	Command  string // defaults to "systemctl"
	UserMode bool   // true adds --user (the normal case: dzo runs as the "dayz" user's systemd instance)
}

func (l Lifecycle) command() string {
	if l.Command == "" {
		return "systemctl"
	}
	return l.Command
}

func (l Lifecycle) run(ctx context.Context, args ...string) (string, error) {
	full := args
	if l.UserMode {
		full = append([]string{"--user"}, args...)
	}
	cmd := exec.CommandContext(ctx, l.command(), full...) //nolint:gosec // command/args are operator-configured or built from a validated instance name, not external input
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("instance: systemctl %s: %w: %s", strings.Join(full, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// unitName returns the systemd unit name for instance name.
func unitName(name string) string { return "dzo-" + name + ".service" }

// Start runs `systemctl start dzo-<name>.service`.
func (l Lifecycle) Start(ctx context.Context, name string) error {
	_, err := l.run(ctx, "start", unitName(name))
	return err
}

// StartNoBlock is Start without the wait: no error means that systemd has taken the start.
func (l Lifecycle) StartNoBlock(ctx context.Context, name string) error {
	_, err := l.run(ctx, "start", "--no-block", unitName(name))
	return err
}

// Stop runs `systemctl stop dzo-<name>.service` ("stop and stay stopped").
func (l Lifecycle) Stop(ctx context.Context, name string) error {
	_, err := l.run(ctx, "stop", unitName(name))
	return err
}

// Restart runs `systemctl restart dzo-<name>.service`. Callers wanting
// the graceful announce/lock/kick sequence first use GracefulRestart
// instead; this is a plain, immediate restart.
func (l Lifecycle) Restart(ctx context.Context, name string) error {
	_, err := l.run(ctx, "restart", unitName(name))
	return err
}

// AckFailure runs `systemctl reset-failed dzo-<name>.service`, the
// systemd half of `dzo instance ack-failure` (F3 layer 2/3): it lets the
// unit's own start-limit counter accept new attempts again. Clearing the
// FailureGate itself is the caller's job.
func (l Lifecycle) AckFailure(ctx context.Context, name string) error {
	_, err := l.run(ctx, "reset-failed", unitName(name))
	return err
}

// DaemonReload runs `systemctl daemon-reload`, needed after materializing
// new/changed unit files before systemd will notice them.
func (l Lifecycle) DaemonReload(ctx context.Context) error {
	_, err := l.run(ctx, "daemon-reload")
	return err
}

// Reload runs `systemctl reload <unit>`, which tells a running service to read its configuration again.
func (l Lifecycle) Reload(ctx context.Context, unit string) error {
	_, err := l.run(ctx, "reload", unit)
	return err
}

// EnableNow runs `systemctl --user enable --now <units>`: timers and the
// exporter, never a game server.
func (l Lifecycle) EnableNow(ctx context.Context, units ...string) error {
	_, err := l.run(ctx, append([]string{"enable", "--now"}, units...)...)
	return err
}

// Enable runs `systemctl --user enable <units>`: it only links the units into
// the default.target wants directory, it never starts one. `dzo units sync`
// uses it for a supervised instance unit (podman.mode: remote), which must
// come up with the user manager after a reboot but must never be started by
// the sync itself.
func (l Lifecycle) Enable(ctx context.Context, units ...string) error {
	_, err := l.run(ctx, append([]string{"enable"}, units...)...)
	return err
}

// Disable runs `systemctl --user disable --now <unit>` for units dzo no longer generates. A unit that is
// already gone is not an error. Each unit has a call of its own: systemd stops none of them if it does not
// know one. Without a file and a link of the unit, disable fails before the stop, so that is done here.
// A timer whose file is gone fails at the reload, which would show for ever.
func (l Lifecycle) Disable(ctx context.Context, units ...string) error {
	gone := func(out string) bool {
		return strings.Contains(out, "does not exist") || strings.Contains(out, "not loaded")
	}
	var errs []error
	for _, u := range units {
		out, err := l.run(ctx, "disable", "--now", u)
		if err != nil && gone(out) {
			if out, err = l.run(ctx, "stop", u); gone(out) {
				err = nil
			}
		}
		errs = append(errs, err)
		_, _ = l.run(ctx, "reset-failed", u) // an error for most: they are not loaded any more
	}
	return errors.Join(errs...)
}
