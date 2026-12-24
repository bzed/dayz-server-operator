// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
)

func (b *bench) breaks() { b.onReady = func(context.Context) error { return errBoom } }

func TestARestartThatIsNotReadyKeepsTheServer(t *testing.T) {
	b := newBench(t)
	b.breaks()
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "boom")
	assert.Empty(t, b.did(), "neither stopped nor started")
	assert.Equal(t, 1, b.asked)
	assert.Contains(t, b.said(), "#kick -1", "asked at the end of the countdown")
	assert.True(t, strings.HasSuffix(b.said(), "|say -1 The restart was cancelled|#unlock"), b.said())
	require.Len(t, b.history(), 1)
	assert.Equal(t, r.Error, b.history()[0].Error)
	require.Len(t, b.sent(notify.KindJobFailed), 1)
	assert.Equal(t, r.Error, b.sent(notify.KindJobFailed)[0].Data["Error"])
	assert.NotContains(t, b.phases, jobs.PhaseStopping)
}

func TestReadyOfAnUnreachableServer(t *testing.T) {
	b := newBench(t)
	b.breaks()
	b.dial = func(context.Context) (instance.Commander, error) { return nil, errors.New("no rcon") }
	r := b.run(b.ask(jobs.KindRestart, nil))
	assert.Equal(t, jobs.PhaseFailed, r.Phase)
	assert.Contains(t, r.Error, "boom")
	assert.NotContains(t, r.Error, "locked", "nobody has locked it")
	assert.Empty(t, b.did())
}

func TestReadyIsOnlyForARestartOfARunningServer(t *testing.T) {
	for name, tc := range map[string]struct {
		kind  jobs.Kind
		state string
	}{
		"a stop":                   {jobs.KindStop, "active"},
		"a start":                  {jobs.KindStart, "inactive"},
		"a restart, it is down":    {jobs.KindRestart, "inactive"},
		"a restart, it has failed": {jobs.KindRestart, "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.breaks()
			b.setState(tc.state)
			r := b.run(b.ask(tc.kind, nil))
			assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
			assert.Zero(t, b.asked)
		})
	}
	t.Run("a server that went down in the countdown", func(t *testing.T) {
		b := newBench(t)
		b.breaks()
		b.at[jobs.PhaseKicked] = func() { b.setState("failed") }
		r := b.run(b.ask(jobs.KindRestart, nil))
		assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
		assert.Zero(t, b.asked)
		assert.Contains(t, b.did(), "start")
	})
}

func TestAResumedStopIsNotAskedAgain(t *testing.T) {
	b := newBench(t)
	b.breaks()
	id := b.ask(jobs.KindRestart, nil)
	req, err := b.store.PeekRequest(id)
	require.NoError(t, err)
	require.NoError(t, b.store.Save(jobs.Record{Request: req, Phase: jobs.PhaseStopping, DownAt: at}))
	r := b.run(id)
	assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
	assert.Zero(t, b.asked)
	assert.Equal(t, []string{"stop", "down", "start"}, b.did())
}

func TestAControlWhileReadyIsAsked(t *testing.T) {
	hangs := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	t.Run("a cancel", func(t *testing.T) {
		b := newBench(t)
		id := b.ask(jobs.KindRestart, nil)
		b.onReady = func(ctx context.Context) error { b.cancel(id); return hangs(ctx) }
		r := b.run(id)
		assert.Equal(t, jobs.PhaseCancelled, r.Phase, r.Error)
		assert.Equal(t, "bob", r.EndedBy)
		assert.Empty(t, b.did())
		assert.True(t, strings.HasSuffix(b.said(), "The restart was cancelled|#unlock"), b.said())
	})
	t.Run("a stop", func(t *testing.T) {
		b := newBench(t)
		id := b.ask(jobs.KindRestart, nil)
		b.onReady = func(ctx context.Context) error { b.takeOver(id); return hangs(ctx) }
		r := b.run(id)
		assert.Equal(t, jobs.KindStop, r.Kind)
		assert.Equal(t, jobs.PhaseDone, r.Phase, r.Error)
		assert.Equal(t, []string{"stop"}, b.did())
		assert.NotContains(t, b.said(), "The restart was cancelled")
	})
	t.Run("a shutdown", func(t *testing.T) {
		b := newBench(t)
		id := b.ask(jobs.KindRestart, nil)
		ctx, cancel := context.WithCancel(t.Context())
		b.onReady = func(ctx context.Context) error { cancel(); return hangs(ctx) }
		r, err := b.runner.Run(ctx, b.name, id)
		require.NoError(t, err)
		assert.Equal(t, jobs.PhaseCancelled, r.Phase, r.Error)
		assert.Equal(t, jobs.EndedByShutdown, r.EndedBy)
		assert.Empty(t, b.did())
		assert.Contains(t, b.said(), "#unlock")
	})
}

// Down can forbid the start: the unit would bring what a hook has refused.
func TestAServerThatMustStayDown(t *testing.T) {
	for _, kind := range []jobs.Kind{jobs.KindRestart, jobs.KindStart} {
		t.Run(string(kind), func(t *testing.T) {
			b := newBench(t)
			if kind == jobs.KindStart {
				b.setState("inactive")
				require.NoError(t, b.store.SetMark(b.name, jobs.Mark{By: "anna"}))
			}
			b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
				return nil, fmt.Errorf("the hook failed; %w: no old mod", instance.ErrKeepDown)
			}
			r := b.run(b.ask(kind, nil))
			assert.Equal(t, jobs.PhaseFailed, r.Phase)
			assert.NotContains(t, b.did(), "start")
			const why = "the hook failed; the server stays down: no old mod"
			assert.Equal(t, why, r.Error)
			require.Len(t, b.history(), 1)
			assert.Equal(t, why, b.history()[0].Error)
			require.Len(t, b.sent(notify.KindJobFailed), 1)
			assert.Equal(t, why, b.sent(notify.KindJobFailed)[0].Data["Error"])
			assert.Equal(t, kind == jobs.KindStart, b.marked(), "a maintenance goes on")
		})
	}
}

func TestInstalledIsWhatTheServerGot(t *testing.T) {
	for name, tc := range map[string]struct {
		down  []string
		err   error
		start error
		state string // after the start
		got   []string
		want  []string
	}{
		"a failed switch brought them":   {nil, errBoom, nil, "active", []string{"@a"}, []string{"@a"}},
		"a switch that did not reach it": {[]string{"@a"}, nil, nil, "active", nil, nil},
		"a start that failed":            {[]string{"@a"}, nil, errBoom, "failed", nil, []string{"@a"}},
		"a start that has not ended":     {nil, errBoom, errBoom, "activating", []string{"@a"}, []string{"@a"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.onDown = func(context.Context, jobs.Record, func(string) bool, func(string) error) ([]string, error) {
				return tc.down, tc.err
			}
			b.runner.Steps.Got = func(jobs.Record) []string { return tc.got }
			b.onStart = func(context.Context) error { return tc.start }
			b.runner.Server = startsAs{fakeServer{b}, tc.state}
			r := b.run(b.ask(jobs.KindRestart, nil))
			assert.Equal(t, tc.want, r.Installed)
			assert.Equal(t, tc.want, b.history()[0].Mods)
		})
	}
}

// startsAs is a server that has the state after a start, whether that failed or not.
type startsAs struct {
	fakeServer
	state string
}

func (s startsAs) Start(ctx context.Context, name string) error {
	err := s.fakeServer.Start(ctx, name)
	s.b.setState(s.state)
	return err
}

// "nothing was installed" is not true for a job that goes on after a part of it.
func TestUnknownStateOfAResumedInstallation(t *testing.T) {
	b := newBench(t)
	b.stateErr = errBoom
	id := b.ask(jobs.KindRestart, nil)
	req, err := b.store.PeekRequest(id)
	require.NoError(t, err)
	require.NoError(t, b.store.Save(jobs.Record{Request: req, Phase: jobs.PhaseDeploying, DownAt: at, Points: []string{"wipe"}}))
	r := b.run(id)
	assert.Contains(t, r.Error, "the installation is not finished")
	assert.NotContains(t, r.Error, "nothing was installed")
}
