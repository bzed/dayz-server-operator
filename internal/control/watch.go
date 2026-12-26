// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/instance"
)

const (
	// lookEvery is how often Watch looks at the files of the jobs.
	lookEvery = time.Second
	// askEvery is how often it asks systemd and looks for waiting updates, if nothing changes.
	askEvery = time.Minute
	// askSoon is how often it asks while a server is on the way to another state.
	askSoon = 5 * time.Second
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
	var saving sync.WaitGroup
	defer saving.Wait() // the look at a record is not left half done
	answers := make(chan answer, 1)
	busy := false
	var asked time.Time
	var saveDone chan struct{} // the look at the record of a save that is under way; nil for none
	for {
		if saveDone == nil && c.saveLookDue() { // beside the states: it asks systemd and the branch
			done := make(chan struct{})
			saveDone = done
			saving.Go(func() {
				defer close(done)
				c.lookSave(ctx)
			})
		}
		c.mu.Lock()
		c.look()
		if now := c.now(); !busy && (c.due || now.Sub(asked) >= c.answer.lasts()) {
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
			for name, w := range a.waiting {
				if s := c.servers[name]; s != nil && !a.at.Before(c.reloaded) {
					s.learn(w.countdown)
				}
			}
			c.mu.Unlock()
		case <-saveDone:
			saveDone = nil // its end says whether it has to be looked at again
		}
	}
}

// lasts is how long an answer is good for if no file changes. After a crash systemd is asked while the unit is
// still going down.
func (a answer) lasts() time.Duration {
	for name := range a.waiting {
		switch state, _ := a.units.State(instance.ServerUnit(name)); state {
		case "activating", "deactivating", instance.StateQueued:
			return askSoon
		}
	}
	return askEvery
}

// look reads the files that have changed, and gives every hub the state of its server. mu is held.
func (c *Control) look() {
	for name, s := range c.servers {
		stamps := stampsOf(c.store.StateFiles(name)) // before the files are read, so that no change is lost
		if !slices.Equal(stamps, s.stamps) {
			s.files = c.read(name)
			err := s.files.err()
			c.problem("jobs of "+name, err)
			if s.stamps = stamps; err != nil {
				s.stamps = nil // the next look tries it again
			} else {
				c.due = true // the server, its timer and its mods may have changed with it
			}
		}
		if hub, ok := c.o.Hubs.Hub(name); ok {
			hub.SetRestart(compose(name, *s, c.answer, c.oldest()))
		}
	}
}
