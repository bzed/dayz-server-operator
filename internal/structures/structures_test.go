// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package structures

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

type workCall struct {
	instance string
	work     moderation.StructureWork
	now      time.Time
}

type syncCall struct {
	instance string
	seen     []moderation.StructureSeen
	now      time.Time
}

type forgetCall struct {
	instance string
	cutoff   time.Time
}

type fakeStore struct {
	mu      sync.Mutex
	works   []workCall
	syncs   []syncCall
	forgets []forgetCall
}

func (f *fakeStore) RecordStructureWork(_ context.Context, instance string, w moderation.StructureWork, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.works = append(f.works, workCall{instance, w, now})
	return nil
}

func (f *fakeStore) SyncStructures(_ context.Context, instance string, seen []moderation.StructureSeen, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs = append(f.syncs, syncCall{instance, seen, now})
	return nil
}

func (f *fakeStore) ForgetStructures(_ context.Context, instance string, cutoff time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgets = append(f.forgets, forgetCall{instance, cutoff})
	return 0, nil
}

func (f *fakeStore) nWorks() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.works)
}

func (f *fakeStore) nSyncs() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.syncs)
}

func (f *fakeStore) nForgets() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.forgets)
}

// snapshot returns the recorded calls once no more are expected.
func (f *fakeStore) snapshot() (works []workCall, syncs []syncCall, forgets []forgetCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]workCall(nil), f.works...), append([]syncCall(nil), f.syncs...), append([]forgetCall(nil), f.forgets...)
}

type fakeSource struct {
	markers []admin.Marker
	ch      chan admin.StreamEvent
	mu      sync.Mutex
	noFeat  bool
}

// setBuilders makes the mod announce (or not) admin.FeatureBuilders, as an update of the mod does.
func (s *fakeSource) setBuilders(v bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noFeat = !v
}

func (s *fakeSource) ReportsBuilders() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.noFeat
}

// Markers returns the markers of one layer (all layers if empty), as admin.Hub does.
func (s *fakeSource) Markers(layer string) []admin.Marker {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []admin.Marker{}
	for _, m := range s.markers {
		if layer == "" || m.Layer == layer {
			out = append(out, m)
		}
	}
	return out
}

func (s *fakeSource) Subscribe(context.Context) <-chan admin.StreamEvent { return s.ch }

func newSource(m ...admin.Marker) *fakeSource {
	return &fakeSource{markers: m, ch: make(chan admin.StreamEvent, 8)}
}

func hubs(src Source) func(string) (Source, bool) {
	return func(string) (Source, bool) { return src, true }
}

var t0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// flag is a flag marker as DZOAdminFlags.Collect makes it: no type prop, so its class is the flag class.
func flag(id string, x, z float64) admin.Marker {
	return admin.Marker{Layer: "Flags", ID: id, Shape: "point", X: x, Z: z, Source: "flags", Visibility: "operator"}
}

// house is a rebuilt house marker as DZOAdminRebuilt.Collect makes it.
func house(id, typ string, x, z float64) admin.Marker {
	return admin.Marker{Layer: "Rebuilt houses", ID: id, Shape: "point", X: x, Z: z, Source: "rebuilt",
		Visibility: "operator", Props: []admin.KV{{K: "type", V: typ}, {K: "parts", V: "3/7"}}}
}

func TestRecorderRecordsBuildAndRepair(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	rec := &Recorder{Store: st, Now: func() time.Time { return t0 }}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedBuild, OID: "f1.2.3.4",
		SteamID: "76561198000000001", Name: "Bob", Text: "TerritoryFlag", X: 1000, Z: 2000}}
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedRepair, OID: "rLand_House@5,6",
		SteamID: "76561198000000002", Name: "Alice", Text: "Land_House", X: 3000, Z: 4000}}
	require.Eventually(t, func() bool { return st.nWorks() == 2 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
	works, _, _ := st.snapshot()
	require.Equal(t, []workCall{
		{"alpha", moderation.StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: moderation.WorkBuild,
			SteamID: "76561198000000001", Name: "Bob", X: 1000, Z: 2000}, t0},
		{"alpha", moderation.StructureWork{ID: "rLand_House@5,6", Type: "Land_House", Kind: moderation.WorkRepair,
			SteamID: "76561198000000002", Name: "Alice", X: 3000, Z: 4000}, t0},
	}, works)
}

func TestRecorderIgnoresWithoutFeature(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	src.setBuilders(false)
	rec := &Recorder{Store: st}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedBuild, OID: "f1.2.3.4",
		SteamID: "76561198000000001", Name: "Bob", Text: "TerritoryFlag"}}
	// The stream is drained before the counts are read: the event above has been handled.
	src.ch <- admin.StreamEvent{Kind: "players", Data: []admin.Player{}}
	require.Eventually(t, func() bool { return len(src.ch) == 0 }, 5*time.Second, 5*time.Millisecond)
	require.Zero(t, st.nWorks(), "a mod without the feature names no object: nothing is recorded")
	// The mod is updated and announces the feature; then the events that name no object, or that are no
	// work on a base, are still ignored.
	src.setBuilders(true)
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedBuild,
		SteamID: "76561198000000001", Name: "Bob", Text: "Fence"}}
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedDismantle, OID: "f1.2.3.4",
		SteamID: "76561198000000001", Name: "Bob", Text: "TerritoryFlag"}}
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedFlagRaised, OID: "f1.2.3.4",
		SteamID: "76561198000000001", Name: "Bob", Object: "TerritoryFlag"}}
	// The stream is drained before the counts are read: the events above have been handled.
	src.ch <- admin.StreamEvent{Kind: "players", Data: []admin.Player{}}
	require.Eventually(t, func() bool { return len(src.ch) == 0 }, 5*time.Second, 5*time.Millisecond)
	require.Zero(t, st.nWorks(), "nothing is recorded without the feature, without an oid, or for other kinds")
	src.ch <- admin.StreamEvent{Kind: "feed", Data: admin.FeedEvent{Kind: admin.FeedBuild, OID: "f1.2.3.4",
		SteamID: "76561198000000001", Name: "Bob", Text: "TerritoryFlag"}}
	require.Eventually(t, func() bool { return st.nWorks() == 1 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
}

func TestRecorderSyncsMarkerSnapshots(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	rec := &Recorder{Store: st, Now: func() time.Time { return t0 }}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	// Before the mod has reported any marker, an empty snapshot is no "no bases": nothing is hidden.
	src.ch <- admin.StreamEvent{Kind: "markers", Data: []admin.Marker{}}
	src.ch <- admin.StreamEvent{Kind: "players", Data: []admin.Player{}}
	require.Eventually(t, func() bool { return len(src.ch) == 0 }, 5*time.Second, 5*time.Millisecond)
	require.Zero(t, st.nSyncs(), "an empty snapshot before the first one hides nothing")
	src.ch <- admin.StreamEvent{Kind: "markers", Data: []admin.Marker{
		flag("f1.2.3.4", 1000, 2000),
		house("r1.2.3.5", "Land_House_1W01", 3000, 4000),
		// A rebuilt well has a layer of its own: a base is a house, not a well.
		{Layer: "Rebuilt wells", ID: "r9", X: 5000, Z: 6000, Source: "rebuilt"},
		// The territory of a flag is the same base, drawn as a circle.
		{Layer: "Territories", ID: "tf1.2.3.4", Shape: "circle", X: 1000, Z: 2000, Radius: 50, Source: "territory"},
		// A watch rule is a place somebody watches, not a base.
		{Layer: "watch", ID: "w1", X: 7000, Z: 8000, Source: "watch"},
	}}
	require.Eventually(t, func() bool { return st.nSyncs() == 1 }, 5*time.Second, 5*time.Millisecond)
	// After a real snapshot, an empty one is a real snapshot too: the records are hidden.
	src.ch <- admin.StreamEvent{Kind: "markers", Data: []admin.Marker{}}
	require.Eventually(t, func() bool { return st.nSyncs() == 2 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
	_, syncs, _ := st.snapshot()
	require.Equal(t, syncCall{"alpha", []moderation.StructureSeen{
		{ID: "f1.2.3.4", Type: "TerritoryFlag", X: 1000, Z: 2000},
		{ID: "r1.2.3.5", Type: "Land_House_1W01", X: 3000, Z: 4000},
	}, t0}, syncs[0])
	require.Empty(t, syncs[1].seen)
}

func TestRecorderSyncsTheSnapshotThatIsThere(t *testing.T) {
	st, src := &fakeStore{}, newSource(flag("f1.2.3.4", 1000, 2000))
	rec := &Recorder{Store: st}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	require.Eventually(t, func() bool { return st.nSyncs() == 1 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
}

// A flag marker names the class of its flag, so that a flag of a subclass (DayZed_TerritoryFlag) keeps its
// record when its id changes after a restart: dzo re-keys a record by position only to a marker of the same
// class. A marker without the prop is a plain TerritoryFlag, as a mod before 0.9.0 sends it.
func TestRecorderFlagMarkerNamesItsClass(t *testing.T) {
	st := &fakeStore{}
	src := newSource(
		flag("f1.2.3.4", 1000, 2000),
		admin.Marker{Layer: "Flags", ID: "f5.6.7.8", Shape: "point", X: 1100, Z: 2100, Source: "flags",
			Visibility: "operator", Props: []admin.KV{{K: "type", V: "DayZed_TerritoryFlag"}}},
	)
	rec := &Recorder{Store: st, Now: func() time.Time { return t0 }}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	require.Eventually(t, func() bool { return st.nSyncs() == 1 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
	_, syncs, _ := st.snapshot()
	require.Equal(t, []moderation.StructureSeen{
		{ID: "f1.2.3.4", Type: "TerritoryFlag", X: 1000, Z: 2000},
		{ID: "f5.6.7.8", Type: "DayZed_TerritoryFlag", X: 1100, Z: 2100},
	}, syncs[0].seen)
}

func TestRecorderForgetsOnTick(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	tick := make(chan time.Time)
	rec := &Recorder{Store: st, Tick: tick, Now: func() time.Time { return t0 },
		Forget: func(string) time.Duration { return 3 * 24 * time.Hour }}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	tick <- t0
	require.Eventually(t, func() bool { return st.nForgets() == 1 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
	_, _, forgets := st.snapshot()
	require.Equal(t, []forgetCall{{"alpha", t0.Add(-3 * 24 * time.Hour)}}, forgets)
}

func TestRecorderForgetsAfterAWeekByDefault(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	tick := make(chan time.Time)
	rec := &Recorder{Store: st, Tick: tick, Now: func() time.Time { return t0 }}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha"})
	tick <- t0
	require.Eventually(t, func() bool { return st.nForgets() == 1 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	rec.Wait()
	_, _, forgets := st.snapshot()
	require.Equal(t, t0.Add(-7*24*time.Hour), forgets[0].cutoff)
}

func TestRecorderStopsWithContext(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	rec := &Recorder{Store: st}
	ctx, cancel := context.WithCancel(t.Context())
	rec.Set(ctx, hubs(src), []string{"alpha", "beta"})
	rec.Set(ctx, hubs(src), []string{"alpha"}) // returns once beta has stopped
	cancel()
	rec.Wait()
}

func TestRecorderSkipsInstancesWithoutHub(t *testing.T) {
	st, src := &fakeStore{}, newSource()
	rec := &Recorder{Store: st}
	ctx, cancel := context.WithCancel(t.Context())
	defer func() { cancel(); rec.Wait() }()
	rec.Set(ctx, func(string) (Source, bool) { return nil, false }, []string{"alpha"})
	src.ch <- admin.StreamEvent{Kind: "markers", Data: []admin.Marker{flag("f1", 1, 2)}}
	require.Zero(t, st.nSyncs())
}
