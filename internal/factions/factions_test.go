// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package factions

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
)

const steamS = "76561198000000001"

type call struct{ instance, steamID, faction string }

type fakeStore struct {
	mu    sync.Mutex
	calls []call
	fail  bool
}

func (f *fakeStore) SeenFaction(_ context.Context, instance, steamID, faction string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("disk full")
	}
	f.calls = append(f.calls, call{instance, steamID, faction})
	return nil
}

func (f *fakeStore) got() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

func (f *fakeStore) setFail(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail = v
}

type fakeSource struct {
	ch    chan admin.StreamEvent
	hello *admin.Hello
}

func (s *fakeSource) Subscribe(context.Context) <-chan admin.StreamEvent { return s.ch }
func (s *fakeSource) Status() admin.Status                               { return admin.Status{Hello: s.hello} }

func newSource(features ...string) *fakeSource {
	return &fakeSource{ch: make(chan admin.StreamEvent, 16), hello: &admin.Hello{Features: features}}
}

func hubs(src Source) func(string) (Source, bool) {
	return func(string) (Source, bool) { return src, true }
}

func players(faction string, set bool) admin.StreamEvent {
	return admin.StreamEvent{Kind: "players", Data: []admin.Player{{SteamID: steamS, Faction: faction, FactionSet: admin.Flag(set)}}}
}

// start runs a recorder that stops with the test.
func start(t *testing.T, st *fakeStore, src *fakeSource) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	rec := &Recorder{Store: st, Logf: func(string, ...any) {}}
	rec.Set(ctx, hubs(src), []string{"a"})
	t.Cleanup(func() { cancel(); rec.Wait() })
}

func TestRecorderWritesOnlyChanges(t *testing.T) {
	st, src := &fakeStore{}, newSource(admin.FeatureFactions)
	start(t, st, src)
	for _, f := range []string{"East", "East", "East", "West"} {
		src.ch <- players(f, true)
	}
	require.Eventually(t, func() bool { return len(st.got()) == 2 }, 5*time.Second, time.Millisecond)
	require.Equal(t, []call{{"a", steamS, "East"}, {"a", steamS, "West"}}, st.got())
}

func TestRecorderWritesNoFaction(t *testing.T) {
	st, src := &fakeStore{}, newSource(admin.FeatureFactions)
	start(t, st, src)
	src.ch <- players("East", true)
	src.ch <- players("", true)
	require.Eventually(t, func() bool { return len(st.got()) == 2 }, 5*time.Second, time.Millisecond)
	require.Equal(t, call{"a", steamS, ""}, st.got()[1])
}

func TestRecorderIgnoresUnsetAndMissingFeature(t *testing.T) {
	st, src := &fakeStore{}, newSource(admin.FeatureFactions)
	start(t, st, src)
	src.ch <- players("East", false)
	src.ch <- players("West", true) // proves the first one was consumed
	require.Eventually(t, func() bool { return len(st.got()) == 1 }, 5*time.Second, time.Millisecond)
	require.Equal(t, "West", st.got()[0].faction)
}

func TestRecorderNeedsTheFeature(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	ctx := t.Context()
	rec := &Recorder{Store: st}
	rec.Set(ctx, hubs(src), []string{"a"})
	src.ch <- players("East", true)
	close(src.ch) // the recorder ends once it consumed the event
	rec.Wait()
	require.Empty(t, st.got())
}

func TestRecorderStoreErrorRetries(t *testing.T) {
	st, src := &fakeStore{fail: true}, newSource(admin.FeatureFactions)
	start(t, st, src)
	src.ch <- players("East", true)
	st.setFail(false)
	require.Eventually(t, func() bool {
		src.ch <- players("East", true)
		return len(st.got()) == 1
	}, 5*time.Second, time.Millisecond)
}
