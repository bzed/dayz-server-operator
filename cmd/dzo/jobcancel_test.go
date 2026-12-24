// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestCancelWithoutACountdown(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	for _, args := range [][]string{{"restart", "x"}, {"stop", "x"}, {"stop", "--all"}} {
		_, err := e.run(append(args, "--cancel")...)
		require.ErrorContains(t, err, "no countdown is running", "%v", args)
	}
	e.running("x", jobs.KindRestart, jobs.PhaseStarting)
	_, err := e.run("restart", "x", "--cancel")
	require.ErrorContains(t, err, "too late")
}

func TestCancelWaitsForTheEnd(t *testing.T) {
	// The job sees the cancel and ends.
	obey := func(e *cliEnv, name string, id string, change func(r *jobs.Record)) {
		require.Eventually(e.t, func() bool {
			c, ok := e.store.PeekControl(name, id)
			return ok && c.Cancel && c.By == "anna"
		}, 10*time.Second, 5*time.Millisecond)
		e.end(name, change)
	}
	cancelled := func(r *jobs.Record) { r.Phase, r.EndedBy = jobs.PhaseCancelled, "anna" }
	t.Run("cancelled", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		r := e.running("x", jobs.KindRestart, jobs.PhaseLocked)
		b := e.start("stop", "x", "--cancel")
		obey(e, "x", r.ID, cancelled)
		require.NoError(t, b.wait())
		assert.Contains(t, b.out.String(), "x: the restart was cancelled by anna")
	})
	t.Run("still locked", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		r := e.running("x", jobs.KindStop, jobs.PhaseLocked)
		b := e.start("restart", "x", "--cancel")
		obey(e, "x", r.ID, func(r *jobs.Record) {
			cancelled(r)
			r.Error = "the unlock failed, the server may still be locked"
		})
		require.NoError(t, b.wait())
		assert.Contains(t, b.out.String(), "warning: the unlock failed, the server may still be locked")
	})
	t.Run("too late after all", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		r := e.running("x", jobs.KindRestart, jobs.PhaseKicked)
		b := e.start("restart", "x", "--cancel")
		require.Eventually(t, func() bool { _, ok := e.store.PeekControl("x", r.ID); return ok }, 10*time.Second, 5*time.Millisecond)
		r.Phase = jobs.PhaseStopping
		e.save(r)
		require.ErrorContains(t, b.wait(), "too late")
	})
	t.Run("all", func(t *testing.T) {
		e := newCLIEnv(t, announcingSite(t))
		r := e.running("y", jobs.KindStop, jobs.PhaseAnnouncing)
		b := e.start("stop", "--all", "--cancel")
		obey(e, "y", r.ID, cancelled)
		require.NoError(t, b.wait(), "x has no countdown, which is no failure")
		assert.Contains(t, b.out.String(), "y: the stop was cancelled")
		assert.Contains(t, b.out.String(), "x: no countdown is running")
	})
}

func TestInterruptedCancelStillApplies(t *testing.T) {
	for _, args := range [][]string{{"restart", "x", "--cancel"}, {"stop", "x", "--cancel"}, {"stop", "--all", "--cancel"}} {
		e := newCLIEnv(t, announcingSite(t))
		r := e.running("x", jobs.KindRestart, jobs.PhaseAnnouncing)
		b := e.start(args...)
		require.Eventually(t, func() bool { _, ok := e.store.PeekControl("x", r.ID); return ok }, 10*time.Second, 5*time.Millisecond)
		require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))
		assert.Equal(t, 130, exitCode(b.wait()), "%v", args)
		assert.Contains(t, b.out.String(), "x: the cancel was sent and still applies", "%v", args)
		assert.NotContains(t, b.out.String(), "context canceled")
		c, ok := e.store.PeekControl("x", r.ID)
		assert.True(t, ok && c.Cancel, "%v", args)
	}
}

func TestACancelThatNobodyFollows(t *testing.T) {
	e := newCLIEnv(t, announcingSite(t))
	e.running("x", jobs.KindRestart, jobs.PhaseAnnouncing)
	cmd, l, waited := e.fastLauncher()
	err := cancelCountdown(t.Context(), cmd, l, "x")
	require.ErrorContains(t, err, "the restart of x has not followed the cancel yet")
	require.ErrorContains(t, err, e.store.LogPath("x"))
	assert.InDelta(t, 2*time.Minute, waited(), float64(time.Second))
}
