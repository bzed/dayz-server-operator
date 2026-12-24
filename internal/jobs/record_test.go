// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestTimelineValidate(t *testing.T) {
	for _, tl := range []jobs.Timeline{
		{Minutes: 30, Lock: 7, Kick: 3, Text: "maintenance"},
		{},
		{Minutes: 1440, Lock: 1440, Kick: 1440},
		{Text: strings.Repeat("ä", 200)}, // 400 bytes
	} {
		require.NoError(t, tl.Validate(), "%+v", tl)
	}
	for _, tl := range []jobs.Timeline{
		{Minutes: 5, Lock: 7, Kick: 3},
		{Minutes: 30, Lock: 3, Kick: 7},
		{Minutes: -1},
		{Kick: -1},
		{Minutes: 1441},
		{Text: strings.Repeat("a", 401)},
		{Text: strings.Repeat("ä", 201)},
		{Text: "a\nb"},
		{Text: "a\x00b"},
		{Text: "a\xffb"},
	} {
		assert.Error(t, tl.Validate(), "%+v", tl)
	}
}

func TestTimelineTextLimitIsInBytes(t *testing.T) {
	require.ErrorContains(t, jobs.Timeline{Text: strings.Repeat("ä", 201)}.Validate(), "402 bytes")
}

func TestPhases(t *testing.T) {
	tests := []struct {
		phase           jobs.Phase
		final, counting bool
	}{
		{jobs.PhaseChecking, false, true},
		{jobs.PhaseAnnouncing, false, true},
		{jobs.PhaseLocked, false, true},
		{jobs.PhaseKicked, false, true},
		{jobs.PhaseStopping, false, false},
		{jobs.PhaseDeploying, false, false},
		{jobs.PhaseStarting, false, false},
		{jobs.PhaseDone, true, false},
		{jobs.PhaseCancelled, true, false},
		{jobs.PhaseFailed, true, false},
		{jobs.PhaseInterrupted, true, false},
	}
	for _, tt := range tests {
		r := jobs.Record{Phase: tt.phase}
		assert.Equal(t, tt.final, r.Final(), tt.phase)
		assert.Equal(t, tt.counting, r.CountingDown(), tt.phase)
	}
}

func TestNewID(t *testing.T) {
	a, b := jobs.NewID(), jobs.NewID()
	assert.Regexp(t, `^[0-9a-f]{16}$`, a)
	assert.NotEqual(t, a, b)
}

func TestBootID(t *testing.T) {
	id, err := jobs.BootID()
	require.NoError(t, err)
	assert.NotEmpty(t, id)
	assert.Equal(t, strings.TrimSpace(id), id)
}

func TestConfigured(t *testing.T) {
	got := jobs.Configured(30, 40, 3, " Restart\nsoon\x1b! ")
	assert.Equal(t, jobs.Timeline{Minutes: 30, Lock: 30, Kick: 3, Text: "Restart soon!"}, got)
	got = jobs.Configured(1, 0, 0, strings.Repeat("ä", 300)+"\xff")
	require.NoError(t, got.Validate())
	assert.Len(t, got.Text, 400)
	got = jobs.Configured(1, 0, 0, "x"+strings.Repeat("ä", 300))
	require.NoError(t, got.Validate())
	assert.Len(t, got.Text, 399, "no half character")
}

func TestOneLine(t *testing.T) {
	assert.Equal(t, "a b c", jobs.OneLine(" a\tb\n\nc ", 10))
	assert.Equal(t, "[31mred", jobs.OneLine("\x1b[31mred\u009b\x00", 10))
	assert.Equal(t, "ä", jobs.OneLine("ää", 3), "no half character")
	assert.Equal(t, "a\tb", jobs.Printable("a\tb\r\x07"), "a tab stays")
}
