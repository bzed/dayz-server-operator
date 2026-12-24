// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestSetRestartAnnouncesChanges(t *testing.T) {
	h := NewHub("x") // no mod ever connects
	assert.Nil(t, h.Status().Restart)
	assert.Nil(t, h.Status().NextRestart)
	events := h.Subscribe(t.Context())

	next := time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC)
	job := jobs.Record{Request: jobs.Request{ID: "1", Kind: jobs.KindRestart}, Phase: jobs.PhaseAnnouncing, Updated: next}
	state := func(j jobs.Record) jobs.State {
		at := next // each state has pointers of its own
		return jobs.State{Server: "active", Next: &at, Job: &j}
	}
	h.SetRestart(state(job))
	h.SetRestart(state(job))
	job.Updated = next.Add(time.Second)
	h.SetRestart(state(job))
	require.Len(t, events, 1, "one change")
	ev := <-events
	assert.Equal(t, "status", ev.Kind)
	require.NotNil(t, ev.Data.(Status).Restart)
	assert.Equal(t, "active", ev.Data.(Status).Restart.Server)
	assert.True(t, h.Status().Restart.Job.Updated.Equal(next), "since when it is as it is")

	job.Phase = jobs.PhaseLocked
	h.SetRestart(state(job))
	require.Len(t, events, 1)
}

func TestNextRestartOfTheStatus(t *testing.T) {
	next, down := time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC), time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		state jobs.State
		want  *time.Time
	}{
		"schedule":         {jobs.State{Next: &next}, &next},
		"no schedule":      {jobs.State{}, nil},
		"unknown":          {jobs.State{NextUnknown: true}, nil},
		"a restart runs":   {jobs.State{Next: &next, Job: &jobs.Record{Request: jobs.Request{Kind: jobs.KindRestart}, Phase: jobs.PhaseLocked, DownAt: down}}, &down},
		"it is checked":    {jobs.State{Next: &next, Job: &jobs.Record{Request: jobs.Request{Kind: jobs.KindRestart}, Phase: jobs.PhaseChecking}}, &next},
		"a restart failed": {jobs.State{Next: &next, Job: &jobs.Record{Request: jobs.Request{Kind: jobs.KindRestart}, Phase: jobs.PhaseFailed, DownAt: down}}, &next},
		"a stop runs":      {jobs.State{Next: &next, Job: &jobs.Record{Request: jobs.Request{Kind: jobs.KindStop}, Phase: jobs.PhaseLocked, DownAt: down}}, nil},
		"a stop failed":    {jobs.State{Next: &next, Job: &jobs.Record{Request: jobs.Request{Kind: jobs.KindStop}, Phase: jobs.PhaseFailed, DownAt: down}}, &next},
	} {
		h := NewHub("x")
		h.SetRestart(tc.state)
		assert.Equal(t, tc.want, h.Status().NextRestart, name)
	}
}

func TestAReloadKeepsTheRestartState(t *testing.T) {
	r := NewRegistry(t.TempDir())
	r.Add(NewHub("x")).SetRestart(jobs.State{Server: "active"})
	assert.Equal(t, "active", r.Add(NewHub("x")).Status().Restart.Server)
}
