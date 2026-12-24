// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestHistoryKeepsTheNewest200(t *testing.T) {
	s := newStore(t)
	var wg sync.WaitGroup
	for g := range 5 {
		wg.Go(func() {
			for i := range 50 {
				assert.NoError(t, s.Append("x", jobs.Entry{ID: strconv.Itoa(g), Seconds: i}))
			}
		})
	}
	wg.Wait()

	b, err := os.ReadFile(filepath.Join(s.Dir, "restarts", "x.jsonl"))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	require.Len(t, lines, 200)
	for _, line := range lines {
		require.True(t, json.Valid([]byte(line)), line)
	}
	h, err := s.History("x", 0)
	require.NoError(t, err)
	require.Len(t, h, 200)
	// Newest first: the entries of one writer come back in reverse order, without a gap.
	last := map[string]int{}
	for _, e := range h {
		if prev, ok := last[e.ID]; ok {
			require.Equal(t, prev-1, e.Seconds)
		} else {
			require.Equal(t, 49, e.Seconds)
		}
		last[e.ID] = e.Seconds
	}

	require.NoError(t, s.Append("x", jobs.Entry{ID: "newest"}))
	h, err = s.History("x", 3)
	require.NoError(t, err)
	require.Len(t, h, 3)
	assert.Equal(t, "newest", h[0].ID)
}

func TestHistoryEntryRoundTrip(t *testing.T) {
	s := newStore(t)
	want := jobs.Entry{
		ID: jobs.NewID(), Time: at, Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: []string{"VPP"},
		Build: "1.30", Actor: "anna", Source: "api", Result: jobs.PhaseFailed, Error: "e", EndedBy: "bob", Seconds: 9,
	}
	require.NoError(t, s.Append("x", want))
	h, err := s.History("x", 0)
	require.NoError(t, err)
	assert.Equal(t, []jobs.Entry{want}, h)
}

// An error text of any length must not make the file unreadable.
func TestHistoryBoundsTheErrorText(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.Append("x", jobs.Entry{Error: strings.Repeat("ä", 1<<20)}))
	h, err := s.History("x", 0)
	require.NoError(t, err)
	require.Len(t, h, 1)
	assert.LessOrEqual(t, len(h[0].Error), 4096)
	assert.True(t, strings.HasPrefix(h[0].Error, "ää"))
}

func TestHistorySkipsABrokenLine(t *testing.T) {
	s := newStore(t)
	require.NoError(t, s.Append("x", jobs.Entry{ID: "a"}))
	file := filepath.Join(s.Dir, "restarts", "x.jsonl")
	b, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, append(b, "{\"id\":\"br\n"...), 0o600))

	h, err := s.History("x", 0)
	require.NoError(t, err)
	require.Len(t, h, 1)

	require.NoError(t, s.Append("x", jobs.Entry{ID: "b"}))
	h, err = s.History("x", 0)
	require.NoError(t, err)
	require.Len(t, h, 2)
	assert.Equal(t, "b", h[0].ID)
}

func entry(kind jobs.Kind, reason jobs.Reason, result jobs.Phase) jobs.Entry {
	return jobs.Entry{Kind: kind, Reason: reason, Result: result}
}

func TestHeld(t *testing.T) {
	cancelled := entry(jobs.KindRestart, jobs.ReasonManual, jobs.PhaseCancelled)
	done := func(k jobs.Kind, r jobs.Reason) jobs.Entry { return entry(k, r, jobs.PhaseDone) }
	shutdown, anna := cancelled, cancelled
	shutdown.EndedBy, anna.EndedBy = jobs.EndedByShutdown, "anna"
	tests := []struct {
		name string
		h    []jobs.Entry
		held bool
	}{
		{"cancelled", []jobs.Entry{cancelled}, true},
		{"cancelled stop", []jobs.Entry{entry(jobs.KindStop, jobs.ReasonManual, jobs.PhaseCancelled)}, true},
		{"update failed", []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonUpdate, jobs.PhaseFailed)}, true},
		{"crash", []jobs.Entry{done(jobs.KindRestart, jobs.ReasonCrash), cancelled}, true},
		{"reboot", []jobs.Entry{done(jobs.KindStart, jobs.ReasonReboot), cancelled}, true},
		{"stop", []jobs.Entry{done(jobs.KindStop, jobs.ReasonManual), cancelled}, true},
		{"manual failed", []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonManual, jobs.PhaseFailed), cancelled}, true},
		{"scheduled", []jobs.Entry{done(jobs.KindRestart, jobs.ReasonScheduled), cancelled}, false},
		{"manual start", []jobs.Entry{done(jobs.KindStart, jobs.ReasonManual), cancelled}, false},
		{"upgrade", []jobs.Entry{done(jobs.KindRestart, jobs.ReasonUpgrade), cancelled}, false},
		{"manual failed alone", []jobs.Entry{entry(jobs.KindRestart, jobs.ReasonManual, jobs.PhaseFailed)}, false},
		{"cancelled by shutdown", []jobs.Entry{shutdown}, false},
		{"cancelled by shutdown, cancelled by anna", []jobs.Entry{shutdown, anna}, true},
		{"cancelled by shutdown, scheduled, cancelled", []jobs.Entry{shutdown, done(jobs.KindRestart, jobs.ReasonScheduled), cancelled}, false},
		{"ended by a stop", []jobs.Entry{anna}, true},
		{"empty", nil, false},
	}
	for _, tt := range tests {
		held, why := jobs.Held(tt.h)
		assert.Equal(t, tt.held, held, tt.name)
		assert.Equal(t, tt.held, why != "", tt.name)
	}
	_, why := jobs.Held([]jobs.Entry{cancelled})
	assert.Equal(t, "a restart was cancelled", why)
}

func TestLastRestart(t *testing.T) {
	e := func(k jobs.Kind, r jobs.Reason, result jobs.Phase, min int) jobs.Entry {
		x := entry(k, r, result)
		x.Time = at.Add(time.Duration(min) * time.Minute)
		return x
	}
	assert.True(t, jobs.LastRestart(nil).IsZero())
	h := []jobs.Entry{
		e(jobs.KindStop, jobs.ReasonManual, jobs.PhaseDone, 9),
		e(jobs.KindRestart, jobs.ReasonManual, jobs.PhaseFailed, 8),
		e(jobs.KindRestart, jobs.ReasonCrash, jobs.PhaseDone, 7),
		e(jobs.KindRestart, jobs.ReasonScheduled, jobs.PhaseDone, 6),
	}
	assert.Equal(t, at.Add(7*time.Minute), jobs.LastRestart(h))
	h[2] = e(jobs.KindStart, jobs.ReasonReboot, jobs.PhaseDone, 7)
	assert.Equal(t, at.Add(7*time.Minute), jobs.LastRestart(h))
}
