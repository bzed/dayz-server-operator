// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package structures turns what dzo-admin reports about base objects into the structure records: who built a
// flag and who last built or repaired a part of a rebuilt house. It reads the event feed and the map markers of
// each instance; it never talks to the game server and changes nothing on the bases.
package structures

import (
	"context"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
	"github.com/bzed/dayz-server-operator/internal/vehicles"
)

// The marker sources and the layer dzo-admin marks base objects with (see its Flags.c and Rebuilt.c).
const (
	sourceFlags = "flags"
	// sourceRebuilt is a rebuildable map building; the houses layer holds the bases, the wells layer does not.
	sourceRebuilt = "rebuilt"
	// layerRebuiltHouses is where DZOAdminRebuilt puts a rebuilt house; a well is on "Rebuilt wells".
	layerRebuiltHouses = "Rebuilt houses"
)

// flagClass is the class of a flag whose marker names none: a mod before 0.9.0 puts no type prop on a flag.
const flagClass = "TerritoryFlag"

// Store keeps the records (moderation.Store).
type Store interface {
	RecordStructureWork(ctx context.Context, instance string, w moderation.StructureWork, now time.Time) error
	SyncStructures(ctx context.Context, instance string, seen []moderation.StructureSeen, now time.Time) error
	ForgetStructures(ctx context.Context, instance string, cutoff time.Time) (int64, error)
}

// Source is what the recorder needs of an instance's hub (admin.Hub).
type Source interface {
	Markers(layer string) []admin.Marker
	Subscribe(ctx context.Context) <-chan admin.StreamEvent
	// ReportsBuilders tells whether the mod announced admin.FeatureBuilders. Without it a build or a repair
	// names no object, so nothing is recorded.
	ReportsBuilders() bool
}

// FromRegistry looks the hubs of a registry up by instance name.
func FromRegistry(reg *admin.Registry) func(string) (Source, bool) {
	return func(name string) (Source, bool) {
		h, ok := reg.Hub(name)
		if !ok {
			return nil, false
		}
		return h, true
	}
}

// Recorder keeps one goroutine per instance.
type Recorder struct {
	Store Store
	// Now is the clock (default time.Now). Tick paces the forget sweep (default: hourly); tests replace both.
	Now  func() time.Time
	Tick <-chan time.Time
	Logf func(string, ...any)
	// Forget is how long the record of a vanished base object of an instance is kept (default: 7 days).
	Forget func(instance string) time.Duration

	mu    sync.Mutex
	insts map[string]*running
	wg    sync.WaitGroup
}

type running struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *Recorder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Recorder) logf(format string, args ...any) {
	if r.Logf != nil {
		r.Logf(format, args...)
	}
}

func (r *Recorder) forgetAfter(name string) time.Duration {
	if r.Forget != nil {
		return r.Forget(name)
	}
	return vehicles.DefaultForgetDays * 24 * time.Hour
}

// Set starts and stops the recording so it matches instances. An instance that stays keeps running; one that is
// gone stops, and Set returns once it has. ctx ends all of them.
func (r *Recorder) Set(ctx context.Context, hubs func(string) (Source, bool), instances []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.insts == nil {
		r.insts = map[string]*running{}
	}
	want := map[string]bool{}
	for _, n := range instances {
		want[n] = true
	}
	for name, in := range r.insts {
		if !want[name] {
			in.cancel()
			<-in.done
			delete(r.insts, name)
		}
	}
	for name := range want {
		if _, ok := r.insts[name]; ok {
			continue
		}
		src, ok := hubs(name)
		if !ok {
			continue
		}
		ictx, cancel := context.WithCancel(ctx)
		in := &running{cancel: cancel, done: make(chan struct{})}
		r.insts[name] = in
		r.wg.Add(1)
		go r.run(ictx, in, name, src)
	}
}

// Wait blocks until every goroutine has ended, which they do once the context given to Set is done.
func (r *Recorder) Wait() { r.wg.Wait() }

func (r *Recorder) run(ctx context.Context, in *running, name string, src Source) {
	defer r.wg.Done()
	defer close(in.done)
	sub := src.Subscribe(ctx)
	// A snapshot that is already there is recorded. None yet is not "no bases": nothing is hidden before the
	// mod has reported a marker.
	sawSnapshot := false
	if list := bases(src.Markers("")); len(list) > 0 {
		sawSnapshot = true
		r.sync(ctx, name, list)
	}
	tick := r.Tick
	if tick == nil {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub:
			if !ok {
				return
			}
			switch ev.Kind {
			case "feed":
				if e, ok := ev.Data.(admin.FeedEvent); ok {
					r.work(ctx, name, src, e)
				}
			case "markers":
				list, ok := ev.Data.([]admin.Marker)
				if !ok {
					continue
				}
				seen := bases(list)
				if len(seen) == 0 && !sawSnapshot {
					continue
				}
				sawSnapshot = true
				r.sync(ctx, name, seen)
			}
		case <-tick:
			cutoff := r.now().Add(-r.forgetAfter(name))
			if _, err := r.Store.ForgetStructures(ctx, name, cutoff); err != nil && ctx.Err() == nil {
				r.logf("structures: %s: %v", name, err)
			}
		}
	}
}

// work records one feed event, when it is the build or the repair of a base object and the mod names it.
// It is judged at every event, so the records start once the mod is updated.
func (r *Recorder) work(ctx context.Context, name string, src Source, e admin.FeedEvent) {
	if !src.ReportsBuilders() || e.OID == "" {
		return
	}
	var kind string
	switch e.Kind {
	case admin.FeedBuild:
		kind = moderation.WorkBuild
	case admin.FeedRepair:
		kind = moderation.WorkRepair
	default:
		return
	}
	w := moderation.StructureWork{ID: e.OID, Type: e.Text, Kind: kind, SteamID: e.SteamID, Name: e.Name, X: e.X, Z: e.Z}
	if err := r.Store.RecordStructureWork(ctx, name, w, r.now()); err != nil && ctx.Err() == nil {
		r.logf("structures: %s: %v", name, err)
	}
}

// sync records one snapshot of the base objects. An empty one is a real snapshot (the records are hidden, not
// deleted).
func (r *Recorder) sync(ctx context.Context, name string, seen []moderation.StructureSeen) {
	if err := r.Store.SyncStructures(ctx, name, seen, r.now()); err != nil && ctx.Err() == nil {
		r.logf("structures: %s: %v", name, err)
	}
}

// bases picks the base objects out of a marker list: a flag, and a rebuilt house. A territory is the flag it
// belongs to, a rebuilt well is no house, and the other sources are no bases at all. The store validates the
// fields.
func bases(ms []admin.Marker) []moderation.StructureSeen {
	out := []moderation.StructureSeen{}
	for _, m := range ms {
		typ := prop(m, "type")
		switch m.Source {
		case sourceFlags:
			if typ == "" {
				typ = flagClass
			}
		case sourceRebuilt:
			if m.Layer != layerRebuiltHouses {
				continue
			}
		default:
			continue
		}
		out = append(out, moderation.StructureSeen{ID: m.ID, Type: typ, X: m.X, Z: m.Z})
	}
	return out
}

// prop is the value of one tooltip entry of a marker.
func prop(m admin.Marker, key string) string {
	for _, kv := range m.Props {
		if kv.K == key {
			return kv.V
		}
	}
	return ""
}
