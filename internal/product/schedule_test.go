// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package product

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

func mustParse(t testing.TB, s string) time.Time {
	t.Helper()
	tm, err := time.Parse("2006-01-02T15:04:05", s)
	require.NoError(t, err, "parse %q", s)
	return tm
}

func TestEvaluateScheduleNothingPending(t *testing.T) {
	d, err := EvaluateSchedule(site.UpdatesConfig{}, ScheduleInput{Now: mustParse(t, "2026-01-01T12:00:00")})
	require.NoError(t, err, "EvaluateSchedule")
	assert.False(t, d.Apply, "Apply = true, want false: %s", d.Reason)
}

func TestEvaluateScheduleNoConstraintsAppliesImmediately(t *testing.T) {
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(site.UpdatesConfig{}, ScheduleInput{PendingSince: now, Now: now})
	require.NoError(t, err, "EvaluateSchedule")
	assert.True(t, d.Apply, "Apply = false, want true: %s", d.Reason)
}

func TestEvaluateScheduleQuietHoursBlocks(t *testing.T) {
	cfg := site.UpdatesConfig{QuietHours: []string{"18:00-24:00"}}
	now := mustParse(t, "2026-01-01T20:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now, Now: now})
	require.NoError(t, err, "EvaluateSchedule")
	assert.False(t, d.Apply, "Apply = true, want false (quiet hours): %s", d.Reason)
}

func TestEvaluateScheduleOutsideWindowBlocks(t *testing.T) {
	cfg := site.UpdatesConfig{Window: []string{"06:00-10:00", "14:00-16:00"}}
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now, Now: now})
	require.NoError(t, err, "EvaluateSchedule")
	assert.False(t, d.Apply, "Apply = true, want false (outside window): %s", d.Reason)
}

func TestEvaluateScheduleInsideWindowApplies(t *testing.T) {
	cfg := site.UpdatesConfig{Window: []string{"06:00-10:00", "14:00-16:00"}}
	now := mustParse(t, "2026-01-01T15:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now, Now: now})
	require.NoError(t, err, "EvaluateSchedule")
	assert.True(t, d.Apply, "Apply = false, want true (inside window): %s", d.Reason)
}

func TestEvaluateScheduleWindowSpanningMidnight(t *testing.T) {
	cfg := site.UpdatesConfig{Window: []string{"22:00-02:00"}}
	cases := map[string]bool{
		"2026-01-01T23:00:00": true,
		"2026-01-01T01:00:00": true,
		"2026-01-01T12:00:00": false,
	}
	for ts, want := range cases {
		now := mustParse(t, ts)
		d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now, Now: now})
		require.NoError(t, err, "EvaluateSchedule(%s)", ts)
		assert.Equal(t, want, d.Apply)
	}
}

func TestEvaluateScheduleMinRestartIntervalBlocks(t *testing.T) {
	cfg := site.UpdatesConfig{MinRestartInterval: site.Duration(4 * time.Hour)}
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{
		PendingSince:  now,
		LastRestartAt: now.Add(-1 * time.Hour),
		Now:           now,
	})
	require.NoError(t, err, "EvaluateSchedule")
	assert.False(t, d.Apply, "Apply = true, want false (min_restart_interval): %s", d.Reason)
}

func TestEvaluateScheduleMinRestartIntervalElapsedApplies(t *testing.T) {
	cfg := site.UpdatesConfig{MinRestartInterval: site.Duration(4 * time.Hour)}
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{
		PendingSince:  now,
		LastRestartAt: now.Add(-5 * time.Hour),
		Now:           now,
	})
	require.NoError(t, err, "EvaluateSchedule")
	assert.True(t, d.Apply, "Apply = false, want true: %s", d.Reason)
}

func TestEvaluateScheduleBatchDelayBlocks(t *testing.T) {
	cfg := site.UpdatesConfig{BatchDelay: site.Duration(20 * time.Minute)}
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{
		PendingSince: now.Add(-5 * time.Minute),
		Now:          now,
	})
	require.NoError(t, err, "EvaluateSchedule")
	assert.False(t, d.Apply, "Apply = true, want false (batch_delay): %s", d.Reason)
}

func TestEvaluateScheduleBatchDelayElapsedApplies(t *testing.T) {
	cfg := site.UpdatesConfig{BatchDelay: site.Duration(20 * time.Minute)}
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{
		PendingSince: now.Add(-30 * time.Minute),
		Now:          now,
	})
	require.NoError(t, err, "EvaluateSchedule")
	assert.True(t, d.Apply, "Apply = false, want true: %s", d.Reason)
}

func TestEvaluateScheduleDeferredToScheduledRestart(t *testing.T) {
	cfg := site.UpdatesConfig{ApplyWithScheduledRestart: true}
	now := mustParse(t, "2026-01-01T12:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{
		PendingSince:         now,
		NextScheduledRestart: now.Add(1 * time.Hour),
		Now:                  now,
	})
	require.NoError(t, err, "EvaluateSchedule")
	assert.False(t, d.Apply, "Apply = true, want false (deferred to scheduled restart): %s", d.Reason)
}

func TestMaxDelayOverridesTheRest(t *testing.T) {
	half := 30
	cfg := site.UpdatesConfig{
		Window:                    []string{"06:00-10:00"},
		QuietHours:                []string{"20:00-23:00"},
		BatchDelay:                site.Duration(48 * time.Hour),
		MinRestartInterval:        site.Duration(4 * time.Hour),
		ApplyWithScheduledRestart: true,
		RestartMinute:             &half,
		MaxDelay:                  site.Duration(12 * time.Hour),
	}
	now := mustParse(t, "2026-01-01T12:17:00")
	in := ScheduleInput{
		PendingSince:         now.Add(-13 * time.Hour),
		LastRestartAt:        now.Add(-1 * time.Minute),
		NextScheduledRestart: now.Add(time.Hour),
		Now:                  now,
	}
	d, err := EvaluateSchedule(cfg, in)
	require.NoError(t, err)
	assert.True(t, d.Apply, d.Reason)
	assert.Contains(t, d.Reason, "max_delay")

	in.PendingSince = now.Add(-time.Hour) // not yet
	d, err = EvaluateSchedule(cfg, in)
	require.NoError(t, err)
	assert.False(t, d.Apply, d.Reason)
}

func TestQuietHoursWinOverMaxDelay(t *testing.T) {
	cfg := site.UpdatesConfig{QuietHours: []string{"20:00-23:00"}, MaxDelay: site.Duration(12 * time.Hour)}
	now := mustParse(t, "2026-01-01T21:00:00")
	d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now.Add(-13 * time.Hour), Now: now})
	require.NoError(t, err)
	assert.False(t, d.Apply, d.Reason)
	assert.Contains(t, d.Reason, "inside quiet_hours")
}

func TestCountdownMustEndOutsideQuietHours(t *testing.T) {
	cfg := site.UpdatesConfig{QuietHours: []string{"20:00-23:00"}, MaxDelay: site.Duration(12 * time.Hour)}
	for _, c := range []struct {
		now   string
		apply bool
	}{
		{"19:25", true},
		{"19:30", false}, // the restart would be at 20:00, which is inside
		{"19:45", false},
		{"22:45", false},
		{"23:00", true}, // the end is outside
	} {
		now := mustParse(t, "2026-01-01T"+c.now+":00")
		for name, since := range map[string]time.Duration{"new": 0, "max_delay exceeded": 13 * time.Hour} {
			d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now.Add(-since), Now: now, Lead: 30 * time.Minute})
			require.NoError(t, err)
			assert.Equal(t, c.apply, d.Apply, "%s, %s: %s", c.now, name, d.Reason)
			if !c.apply {
				assert.Contains(t, d.Reason, "inside quiet_hours", c.now)
			}
		}
	}
}

func TestQuietHoursAcrossMidnightAndSummerTime(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, berlin)
	}
	for _, c := range []struct {
		quiet string
		now   time.Time
		lead  time.Duration
		apply bool
	}{
		{"23:00-01:00", at(1, 1, 22, 45), 30 * time.Minute, false},
		{"23:00-01:00", at(1, 2, 0, 45), 30 * time.Minute, false},
		{"23:00-01:00", at(1, 2, 1, 0), 30 * time.Minute, true},
		// 2026-03-29 02:00 jumps to 03:00: 20 minutes after 01:50 the clock shows 03:10.
		{"03:00-04:00", at(3, 29, 1, 50), 20 * time.Minute, false},
		{"03:00-04:00", at(3, 29, 1, 30), 20 * time.Minute, true},
	} {
		cfg := site.UpdatesConfig{QuietHours: []string{c.quiet}}
		d, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: c.now, Now: c.now, Lead: c.lead})
		require.NoError(t, err)
		assert.Equal(t, c.apply, d.Apply, "%s at %s: %s", c.quiet, c.now, d.Reason)
	}
}

func TestEvaluateScheduleInvalidWindowErrors(t *testing.T) {
	cfg := site.UpdatesConfig{Window: []string{"not-a-range"}}
	now := mustParse(t, "2026-01-01T12:00:00")
	_, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now, Now: now})
	require.Error(t, err)
}

func TestEvaluateScheduleInvalidQuietHoursErrors(t *testing.T) {
	cfg := site.UpdatesConfig{QuietHours: []string{"25:00-26:00"}}
	now := mustParse(t, "2026-01-01T12:00:00")
	_, err := EvaluateSchedule(cfg, ScheduleInput{PendingSince: now, Now: now})
	require.Error(t, err)
}

func TestParseClockAcceptsTwentyFourZeroZero(t *testing.T) {
	d, err := parseClock("24:00")
	require.NoError(t, err, "parseClock")
	assert.Equal(t, 24*time.Hour, d)
}

func TestParseClockRejectsInvalid(t *testing.T) {
	cases := []string{"24:30", "abc", "12", "12:60", "-1:00"}
	for _, c := range cases {
		_, err := parseClock(c)
		require.Error(t, err)
	}
}

func TestEvaluateScheduleDefaultsNowWhenZero(t *testing.T) {
	// A zero ScheduleInput.Now must not be treated as a real timestamp
	// (year 1); EvaluateSchedule should fall back to time.Now().
	d, err := EvaluateSchedule(site.UpdatesConfig{}, ScheduleInput{PendingSince: time.Now()})
	require.NoError(t, err, "EvaluateSchedule")
	assert.True(t, d.Apply, "Apply = false, want true: %s", d.Reason)
}

func TestEvaluateScheduleUpdateSlot(t *testing.T) {
	zero, half := 0, 30
	ann := site.Announce{Minutes: 30, Lock: 7, Kick: 3}
	for _, c := range []struct {
		minute *int
		now    string
		apply  bool
	}{
		{&zero, "2026-01-01T12:30:00", true},  // announced from :30, restart at 13:00
		{&zero, "2026-01-01T12:35:00", true},  // a late timer still starts the slot
		{&zero, "2026-01-01T12:45:00", false}, // too late for this hour's slot
		{&zero, "2026-01-01T12:00:00", false},
		{&half, "2026-01-01T12:00:00", true}, // announced from :00, restart at 12:30
		{&half, "2026-01-01T12:30:00", false},
		{nil, "2026-01-01T12:17:00", true}, // no slot: immediately
	} {
		now := mustParse(t, c.now)
		d, err := EvaluateSchedule(site.UpdatesConfig{RestartMinute: c.minute, RestartAnnounce: ann}, ScheduleInput{PendingSince: now.Add(-time.Hour), Now: now})
		require.NoError(t, err)
		assert.Equal(t, c.apply, d.Apply)
	}
}

// The reasons are shown until the next check, so they have no time that is wrong a minute later.
func TestReasonsHaveNoTimes(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	d, err := EvaluateSchedule(site.UpdatesConfig{ApplyWithScheduledRestart: true}, ScheduleInput{
		PendingSince: now, Now: now, NextScheduledRestart: now.Add(3 * time.Hour),
	})
	require.NoError(t, err)
	assert.Equal(t, "deferred to the next scheduled restart", d.Reason)
	d, err = EvaluateSchedule(site.UpdatesConfig{MinRestartInterval: site.Duration(4 * time.Hour)}, ScheduleInput{
		PendingSince: now, Now: now, LastRestartAt: now.Add(-3 * time.Minute),
	})
	require.NoError(t, err)
	assert.Equal(t, "min_restart_interval has not passed since the last restart", d.Reason)
}
