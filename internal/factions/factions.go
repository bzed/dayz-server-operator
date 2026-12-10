// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package factions remembers the last Expansion AI faction each player was seen with, from the live player
// lists of dzo-admin. It writes a row only when the faction is new or changed, and never talks to the game.
package factions

import (
	"context"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
)

// Store keeps the records (moderation.Store).
type Store interface {
	SeenFaction(ctx context.Context, instance, steamID, faction string, now time.Time) error
}

// Source is what the recorder needs of an instance's hub (admin.Hub).
type Source interface {
	Subscribe(ctx context.Context) <-chan admin.StreamEvent
	Status() admin.Status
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
	// Now is the clock (default time.Now).
	Now  func() time.Time
	Logf func(string, ...any)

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
	last := map[string]string{} // steam ID -> faction written last
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-sub:
			if !ok {
				return
			}
			if ev.Kind != "players" {
				continue
			}
			list, ok := ev.Data.([]admin.Player)
			if !ok || !src.Status().Hello.Has(admin.FeatureFactions) {
				continue
			}
			for _, p := range list {
				if !bool(p.FactionSet) || p.SteamID == "" {
					continue
				}
				if f, seen := last[p.SteamID]; seen && f == p.Faction {
					continue
				}
				if err := r.Store.SeenFaction(ctx, name, p.SteamID, p.Faction, r.now()); err != nil {
					if ctx.Err() == nil {
						r.logf("factions: %s: %v", name, err)
					}
					continue // not remembered, so the next list tries again
				}
				last[p.SteamID] = p.Faction
			}
		}
	}
}
