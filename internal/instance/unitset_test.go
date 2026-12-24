// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnitsAsksOnce(t *testing.T) {
	lc, args := showSystemctl(t, stateBlock("active")+"\n"+timerBlock+serviceBlock+"\nId=dzo-y.service\nActiveState=inactive\nJob=12\n", 0)
	names := append(ServerUnits("x"), ServerUnits("y")...)
	u, err := lc.Units(t.Context(), names...)
	require.NoError(t, err)
	assert.Equal(t, []string{"dzo-x.service", "dzo-restart-x.timer", "dzo-restart-x.service", "dzo-y.service", "dzo-restart-y.timer", "dzo-restart-y.service"}, readArgsFile(t, args)[5:])

	state, known := u.State("dzo-x.service")
	assert.True(t, known)
	assert.Equal(t, "active", state)
	state, known = u.State("dzo-y.service")
	assert.True(t, known)
	assert.Equal(t, StateQueued, state)
	_, known = u.State("dzo-z.service")
	assert.False(t, known)

	assert.True(t, u.NextRestart("x").Next.Equal(time.Unix(1798164420, 0).Add(30*time.Minute)))
	assert.True(t, u.NextRestart("x").Known)
	assert.Equal(t, Schedule{}, u.NextRestart("y"), "nothing was said about its timer")
	assert.Equal(t, Schedule{}, Units(nil).NextRestart("x"))
}

func TestUnitsWithoutAnAnswer(t *testing.T) {
	lc, _ := showSystemctl(t, "Failed to connect to bus\n", 1)
	_, err := lc.Units(t.Context(), "a.service")
	require.ErrorContains(t, err, "Failed to connect to bus")
}

// A child that keeps the output open must not hold up the caller after the end of the context.
func TestAHangingSystemctlEnds(t *testing.T) {
	p := filepath.Join(t.TempDir(), "systemctl")
	require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\nsleep 20 &\nwait\n"), 0o755)) //nolint:gosec // test fixture, needs to run
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	begin := time.Now()
	_, err := Lifecycle{Command: p}.Units(ctx, "a.service")
	require.Error(t, err)
	assert.Less(t, time.Since(begin), 10*time.Second)
}
