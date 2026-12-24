// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// cancelPatience is how long a job may take to follow a cancel. A hanging RCon holds up the notice to the
// players and the unlock.
const cancelPatience = 2 * time.Minute

var errNoCountdown = errors.New("no countdown is running")

// cancelCountdown ends the countdown of a server, however it was started, and waits until the server is
// unlocked.
func cancelCountdown(ctx context.Context, cmd *cobra.Command, l jobs.Launcher, name string) error {
	r, err := l.Cancel(ctx, name, "", actor())
	switch {
	case err != nil && ctx.Err() != nil:
		say(cmd.ErrOrStderr(), name, "the cancel was not sent")
		return &exitCodeErr{code: exitInterrupted}
	case errors.Is(err, jobs.ErrNoJob):
		return fmt.Errorf("%w for %s", errNoCountdown, name)
	case errors.Is(err, jobs.ErrTooLate):
		return tooLate(name)
	case err != nil:
		return err
	}
	since := l.Now()
	rec, err := watchJob(ctx, l, name, r.ID, func(r jobs.Record) error {
		switch {
		case !r.Final() && !r.CountingDown():
			return tooLate(name)
		case l.Now().Sub(since) > cancelPatience:
			return fmt.Errorf("the %s of %s has not followed the cancel yet, see %s", r.Kind, name, l.Store.LogPath(name))
		}
		return nil
	})
	switch {
	case err != nil && ctx.Err() != nil:
		say(cmd.ErrOrStderr(), name, "the cancel was sent and still applies, see %s", l.Store.LogPath(name))
		return &exitCodeErr{code: exitInterrupted}
	case err != nil:
		return err
	}
	if rec.Phase == jobs.PhaseDone {
		return tooLate(name)
	}
	return reportJob(cmd, rec)
}

func tooLate(name string) error {
	return fmt.Errorf("it is too late to cancel, the countdown of %s is over", name)
}

// cancelEvery ends every countdown. A server without one is no failure, unless no server has one.
func cancelEvery(cmd *cobra.Command, l jobs.Launcher, names []string) error {
	ctx, stop := interruptible(cmd)
	defer stop()
	without := make([]bool, len(names))
	err := everyServer(ctx, cmd, names, true, func(i int) error {
		err := cancelCountdown(ctx, cmd, l, names[i])
		if without[i] = errors.Is(err, errNoCountdown); without[i] {
			say(cmd.OutOrStdout(), names[i], "%v", errNoCountdown)
			return nil
		}
		return err
	}, func(int) error { return nil })
	if err == nil && len(names) > 0 && !slices.Contains(without, false) {
		return errNoCountdown
	}
	return err
}

// cancelCommand is the command that ends the countdown of a job.
func cancelCommand(r jobs.Record) string {
	verb := "restart"
	if r.Kind == jobs.KindStop {
		verb = "stop"
	}
	return "dzo " + verb + " " + r.Instance + " --cancel"
}
