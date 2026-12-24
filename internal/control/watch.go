// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	// lookEvery is how often Watch looks at the files of the jobs.
	lookEvery = time.Second
	// askEvery is how often it asks systemd and looks for waiting updates, if nothing changes.
	askEvery = time.Minute
)

// Watch keeps the state of every server in its hub up to date until ctx ends. Systemd is asked beside it, so
// that one that hangs holds up nothing.
func (c *Control) Watch(ctx context.Context) {
	tick := c.o.Tick
	if tick == nil {
		t := time.NewTicker(lookEvery)
		defer t.Stop()
		tick = t.C
	}
	var asking sync.WaitGroup
	defer asking.Wait() // ctx ends it too
	answers := make(chan answer, 1)
	busy := false
	var asked time.Time
	for {
		c.mu.Lock()
		c.look()
		if now := c.now(); !busy && (c.due || now.Sub(asked) >= askEvery) {
			busy, c.due, asked = true, false, now
			names := slices.Sorted(maps.Keys(c.servers))
			asking.Go(func() { answers <- c.ask(ctx, names) })
		}
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-tick:
		case <-c.wake:
		case a := <-answers:
			if ctx.Err() != nil { // it is no answer of systemd
				return
			}
			busy = false
			c.mu.Lock()
			c.answer = a
			c.mu.Unlock()
		}
	}
}

// look reads the files that have changed, and gives every hub the state of its server. mu is held.
func (c *Control) look() {
	for name, s := range c.servers {
		stamps := stampsOf(c.store.StateFiles(name)) // before the files are read, so that no change is lost
		if !slices.Equal(stamps, s.stamps) {
			var err error
			s.files, err = c.read(name)
			c.problem("jobs of "+name, err)
			if s.stamps = stamps; err != nil {
				s.stamps = nil // the next look tries it again
			} else {
				c.due = true // the server, its timer and its mods may have changed with it
			}
		}
		if hub, ok := c.o.Hubs.Hub(name); ok {
			hub.SetRestart(compose(name, s.announce, s.files, c.answer))
		}
	}
}
