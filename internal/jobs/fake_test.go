// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/instance"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/notify"
)

// tick is the real time that a sleep of the fake clock takes, so that a step beside it gets its turn.
const tick = 50 * time.Microsecond

// fakeClock is a clock that only its sleeps move.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) {
	if yield(ctx) {
		c.mu.Lock()
		c.t = c.t.Add(d)
		c.mu.Unlock()
	}
}

// yield lets others run for a tick, and reports whether ctx is still alive. A timer would take a
// millisecond, twenty times as long.
func yield(ctx context.Context) bool {
	for end := time.Now().Add(tick); time.Now().Before(end) && ctx.Err() == nil; {
		runtime.Gosched()
	}
	return ctx.Err() == nil
}

// wait is a step that takes d: it ends when the sleeps of the job beside it have moved the clock.
func (c *fakeClock) wait(ctx context.Context, d time.Duration) error {
	for end := c.Now().Add(d); c.Now().Before(end); {
		if !yield(ctx) {
			return ctx.Err()
		}
	}
	return nil
}

// bench is a server on a fake clock with everything a Runner needs. Its steps take five seconds.
type bench struct {
	t      *testing.T
	name   string
	store  jobs.Store
	clk    *fakeClock
	runner jobs.Runner
	// The steps; tests replace them.
	onCheck, onReady, onStop, onStart func(ctx context.Context) error
	onAck                             func(ctx context.Context) error // not in calls: every start has it
	onDown                            func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) ([]string, error)
	dial                              func(ctx context.Context) (instance.Commander, error)

	mu       sync.Mutex
	state    string
	stateErr error
	calls    []string // check, stop, down, start
	asked    int      // how often Ready was called
	acked    []int    // the length of calls at each reset of the start counter
	cmds     []string // to RCon
	cmdErr   map[string]error
	phases   []jobs.Phase // as saved
	at       map[jobs.Phase]func()
	events   []notify.Event
	logged   []string
	entered  map[jobs.Phase]time.Time // exact, a step beside the loop reads the clock too late
}

func newBench(t *testing.T) *bench {
	t.Helper()
	return newBenchIn(t, newStore(t), "x")
}

func newBenchIn(t *testing.T, s jobs.Store, name string) *bench {
	t.Helper()
	b := &bench{t: t, name: name, store: s, clk: &fakeClock{t: at}, state: "active", at: map[jobs.Phase]func(){}, cmdErr: map[string]error{}, entered: map[jobs.Phase]time.Time{}}
	takes := func(ctx context.Context) error { return b.clk.wait(ctx, 5*time.Second) }
	b.onCheck, b.onStop, b.onStart = takes, takes, takes
	b.onReady = func(context.Context) error { return nil }
	b.onAck = b.onReady
	b.onDown = func(ctx context.Context, _ jobs.Record, _ func(string) bool, _ func(string) error) ([]string, error) {
		return nil, takes(ctx)
	}
	b.dial = func(context.Context) (instance.Commander, error) { return b, nil }
	b.runner = jobs.Runner{
		Store: s, Server: fakeServer{b}, BootID: "boot", Now: b.clk.Now,
		Sleep: func(ctx context.Context, d time.Duration) { b.look(); b.clk.Sleep(ctx, d) },
		Steps: jobs.Steps{
			Check: func(ctx context.Context) error { b.call("check"); return b.onCheck(ctx) },
			// Not in calls: every restart has it, and only its own tests look at it.
			Ready: func(ctx context.Context) error {
				b.mu.Lock()
				b.asked++
				b.mu.Unlock()
				return b.onReady(ctx)
			},
			Down: func(ctx context.Context, r jobs.Record, done func(string) bool, finish func(string) error) ([]string, error) {
				b.call("down")
				return b.onDown(ctx, r, done, finish)
			},
			Dial: func(ctx context.Context) (instance.Commander, error) { return b.dial(ctx) },
		},
		Event: func(_ context.Context, ev notify.Event) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.events = append(b.events, ev)
		},
		Log: func(f string, a ...any) {
			b.mu.Lock()
			defer b.mu.Unlock()
			b.logged = append(b.logged, fmt.Sprintf(f, a...))
			if phase, ok := strings.CutPrefix(b.logged[len(b.logged)-1], "phase "); ok {
				b.entered[jobs.Phase(phase)] = b.clk.Now()
			}
		},
	}
	return b
}

// look notes the phase of the saved record, and runs what a test wants to happen in it, once.
func (b *bench) look() {
	r, found, err := b.store.Load(b.name)
	if err != nil || !found {
		return
	}
	b.mu.Lock()
	if n := len(b.phases); n == 0 || b.phases[n-1] != r.Phase {
		b.phases = append(b.phases, r.Phase)
	}
	f := b.at[r.Phase]
	delete(b.at, r.Phase)
	b.mu.Unlock()
	if f != nil {
		f()
	}
}

func (b *bench) call(what string) {
	b.mu.Lock()
	b.calls = append(b.calls, what)
	b.mu.Unlock()
	b.look()
}

func (b *bench) setState(state string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.state = state
}

func (b *bench) did() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

func (b *bench) said() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.cmds, "|")
}

func (b *bench) sent(kind notify.Kind) []notify.Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(b.events), func(e notify.Event) bool { return e.Kind != kind })
}

// Command makes the bench its own RCon.
func (b *bench) Command(_ context.Context, cmd string) (string, error) {
	b.look()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cmds = append(b.cmds, cmd)
	return "", b.cmdErr[cmd]
}

type fakeServer struct{ b *bench }

func (s fakeServer) State(context.Context, string) (string, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	if s.b.stateErr != nil {
		return "", s.b.stateErr
	}
	return s.b.state, nil
}

func (s fakeServer) Stop(ctx context.Context, name string) error {
	return s.run(ctx, name, "stop", s.b.onStop, "inactive")
}

func (s fakeServer) Start(ctx context.Context, name string) error {
	return s.run(ctx, name, "start", s.b.onStart, "active")
}

func (s fakeServer) StartNoBlock(context.Context, string) error {
	return errors.New("a job waits for its start")
}

func (s fakeServer) AckFailure(ctx context.Context, name string) error {
	if name != s.b.name {
		return errors.New("wrong server " + name)
	}
	s.b.mu.Lock()
	s.b.acked = append(s.b.acked, len(s.b.calls))
	s.b.mu.Unlock()
	return s.b.onAck(ctx)
}

func (s fakeServer) run(ctx context.Context, name, what string, f func(context.Context) error, state string) error {
	if name != s.b.name {
		return errors.New("wrong server " + name)
	}
	s.b.call(what)
	if err := f(ctx); err != nil {
		return err
	}
	s.b.setState(state)
	return nil
}

// ask writes a request with a countdown of four minutes.
func (b *bench) ask(kind jobs.Kind, change func(r *jobs.Request)) string {
	b.t.Helper()
	r := jobs.Request{
		ID: jobs.NewID(), Instance: b.name, Kind: kind, Reason: jobs.ReasonManual, Actor: "anna", Source: "cli",
		Timeline: jobs.Timeline{Minutes: 4, Lock: 2, Kick: 1}, StartAfterReboot: true,
	}
	if change != nil {
		change(&r)
	}
	require.NoError(b.t, b.store.PutRequest(r))
	return r.ID
}

func (b *bench) run(id string) jobs.Record {
	b.t.Helper()
	r, err := b.runner.Run(b.t.Context(), b.name, id)
	require.NoError(b.t, err)
	require.True(b.t, r.Final())
	saved, _, err := b.store.Load(b.name)
	require.NoError(b.t, err)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.phases = append(b.phases, saved.Phase)
	return r
}

func (b *bench) cancel(id string) {
	require.NoError(b.t, b.store.PutControl(b.name, jobs.Control{JobID: id, Cancel: true, By: "bob"}))
}

// takeOver sends a stop with a countdown of two minutes to a job, and returns its request.
func (b *bench) takeOver(id string) jobs.Request {
	stop := jobs.Request{
		ID: jobs.NewID(), Instance: b.name, Kind: jobs.KindStop, Reason: jobs.ReasonManual, Actor: "bob",
		Timeline: jobs.Timeline{Minutes: 2, Text: "disk"},
	}
	require.NoError(b.t, b.store.PutControl(b.name, jobs.Control{JobID: id, By: "bob", Stop: &stop}))
	return stop
}

func (b *bench) history() []jobs.Entry {
	b.t.Helper()
	h, err := b.store.History(b.name, 0)
	require.NoError(b.t, err)
	return h
}

func (b *bench) marked() bool {
	_, found, err := b.store.Mark(b.name)
	require.NoError(b.t, err)
	return found
}

// has saves the record of a job whose process died in a phase, and returns its id.
func (b *bench) has(kind jobs.Kind, phase jobs.Phase, change func(r *jobs.Record)) string {
	b.t.Helper()
	r := jobs.Record{
		Request: jobs.Request{ID: jobs.NewID(), Instance: b.name, Kind: kind, Reason: jobs.ReasonManual, Actor: "anna", Source: "cli", StartAfterReboot: true},
		Began:   at, Phase: phase, BootID: "boot",
	}
	r.LaunchID = r.ID
	if change != nil {
		change(&r)
	}
	require.NoError(b.t, b.store.Save(r))
	return r.ID
}
