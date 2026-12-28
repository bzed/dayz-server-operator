// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fullState() State {
	at := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	return State{
		Server: "active", Next: &at, Waiting: []string{"@1"}, WaitingWhy: "a restart by anna-maria runs",
		Job: &Record{
			Request: Request{ID: "1", Kind: KindRestart, Actor: "anna", Timeline: Timeline{Minutes: 5, Text: "job text"}},
			Phase:   PhaseFailed, EndedBy: "anna-maria", Note: "anna-maria and anna and ben", Error: "/srv/dayz: anna has no space", Updated: at,
		},
		Maintenance: &Mark{By: "ben", Message: "mark text", StartAfterReboot: true},
		Last:        &Entry{Actor: "anna", EndedBy: "ben", Error: "/srv/dayz: anna has no space", Result: PhaseFailed},
		Announce:    Timeline{Minutes: 30, Text: "default text"},
	}
}

func TestWithoutActors(t *testing.T) {
	s := fullState()
	got := s.WithoutActors()
	assert.Equal(t, "an admin", got.Job.Actor)
	assert.Equal(t, "an admin", got.Job.EndedBy)
	assert.Equal(t, "an admin and an admin and an admin", got.Job.Note)
	assert.Equal(t, "an admin", got.Maintenance.By)
	assert.Equal(t, "an admin", got.Last.Actor)
	assert.Equal(t, "an admin", got.Last.EndedBy)
	b, err := json.Marshal(got)
	require.NoError(t, err)
	for _, name := range []string{"anna", "ben"} {
		assert.NotContains(t, string(b), name)
	}
	assert.Equal(t, fullState(), s, "the state of the others stays")

	s = State{Job: &Record{EndedBy: EndedByShutdown}, Last: &Entry{}}
	got = s.WithoutActors()
	assert.Equal(t, EndedByShutdown, got.Job.EndedBy, "nobody's name")
	assert.Empty(t, got.Job.Actor, "nobody did it")
	assert.Equal(t, State{}, State{}.WithoutActors())
}

func TestWithoutDetails(t *testing.T) {
	s := fullState()
	b, err := json.Marshal(s.WithoutDetails())
	require.NoError(t, err)
	for _, not := range []string{"/srv", "job text", "mark text", "default text", "note"} {
		assert.NotContains(t, string(b), not)
	}
	assert.Equal(t, 30, s.WithoutDetails().Announce.Minutes)
	assert.Equal(t, PhaseFailed, s.WithoutDetails().Job.Phase)
	assert.Equal(t, fullState(), s, "the state of the others stays")
	assert.Equal(t, State{}, State{}.WithoutDetails())
}

func TestSame(t *testing.T) {
	a, b := fullState(), fullState()
	b.Job.Updated = b.Job.Updated.Add(time.Hour)
	assert.True(t, a.Same(b), "a write that changes nothing")
	b.Job.Phase = PhaseDone
	assert.False(t, a.Same(b))
	assert.False(t, a.Same(State{}))
	assert.True(t, State{}.Same(State{}))
}

// TestNextStart requires the restart that counts down to name the next start, and no start to name a time
// while a stop runs or the server is in maintenance.
func TestNextStart(t *testing.T) {
	down := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	evening := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	at := func(kind Kind, phase Phase) *Record {
		return &Record{Request: Request{Kind: kind}, Phase: phase, DownAt: down}
	}
	cases := []struct {
		name string
		s    State
		want time.Time
	}{
		{"a restart counts down", State{Job: at(KindRestart, PhaseAnnouncing), Next: &evening}, down},
		{"the countdown is locked in", State{Job: at(KindRestart, PhaseLocked), Next: &evening}, down},
		{"it has begun to stop", State{Job: at(KindRestart, PhaseStopping), Next: &evening}, time.Time{}},
		{"it starts the server now", State{Job: at(KindRestart, PhaseStarting), Next: &evening}, time.Time{}},
		{"a stop runs", State{Job: at(KindStop, PhaseAnnouncing), Next: &evening}, time.Time{}},
		{"the server is in maintenance", State{Maintenance: &Mark{}, Next: &evening}, time.Time{}},
		{"the schedule", State{Next: &evening}, evening},
		{"no timer", State{}, time.Time{}},
		{"the last restart failed", State{Job: at(KindRestart, PhaseFailed), Next: &evening}, evening},
		{"the check runs, the countdown has no time yet", State{Job: &Record{Request: Request{Kind: KindRestart}, Phase: PhaseChecking}, Next: &evening}, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.True(t, c.s.NextStart().Equal(c.want), "next start %v, want %v", c.s.NextStart(), c.want)
		})
	}
}

func TestStateFiles(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	require.NoError(t, s.Save(Record{Request: Request{Instance: "x"}}))
	require.NoError(t, s.SetMark("x", Mark{}))
	require.NoError(t, s.Append("x", Entry{}))
	files := s.StateFiles("x")
	require.Len(t, files, 3)
	for _, f := range files {
		assert.FileExists(t, f)
	}
	assert.Empty(t, s.StateFiles("../x"))
}
