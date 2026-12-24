// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package control

import (
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/resolve"
	"github.com/bzed/dayz-server-operator/internal/site"
	"github.com/bzed/dayz-server-operator/internal/units"
)

// modState is what the site and the installed mods say about a server.
type modState struct {
	countdown
	mods    []string  // that wait for its next start
	started time.Time // when it started last
	err     error     // why it is not known which mods wait
}

// countdown is the one that a server is configured with.
type countdown struct {
	announce jobs.Timeline
	known    bool
}

// modCache resolves a server only if its answer can be another one than the last time.
type modCache struct {
	cfg *config.Config

	mu      sync.Mutex
	tree    *site.Tree
	servers map[string]modEntry
}

type modEntry struct {
	modState
	files  []string // that it comes from
	stamps []stamp
}

func (m *modCache) reset(tree *site.Tree) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tree, m.servers = tree, map[string]modEntry{}
}

// of returns what is known of a server, nothing for one that is not in the site any more.
func (m *modCache) of(name string) modState {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.tree.Instances[name]; !ok {
		return modState{}
	}
	e, ok := m.servers[name]
	for {
		stamps := stampsOf(e.files) // before the files are read, so that no change is lost
		if ok && slices.Equal(stamps, e.stamps) {
			return e.modState
		}
		inst, err := resolve.Resolve(m.cfg, m.tree, name)
		if err != nil {
			return modState{countdown: e.countdown, err: err}
		}
		files := units.WaitingFiles(m.cfg, inst)
		if !slices.Equal(files, e.files) {
			e.files = files // known only now: once more
			continue
		}
		a := inst.Restarts.Announce
		configured := countdown{announce: jobs.Configured(a.Minutes, a.Lock, a.Kick, a.Text), known: true}
		if _, err := units.InUse(inst); err != nil { // units.Waiting takes a broken record for none
			return modState{countdown: configured, err: err}
		}
		e = modEntry{files: files, stamps: stamps, modState: modState{
			countdown: configured, mods: units.Waiting(inst), started: units.Started(inst),
		}}
		m.servers[name] = e
		return e.modState
	}
}

// stamp tells two versions of a file apart that is always replaced as a whole. It is zero without the file.
type stamp struct {
	inode       uint64
	size, mtime int64
}

func stampsOf(files []string) []stamp {
	out := make([]stamp, len(files))
	for i, file := range files {
		fi, err := os.Lstat(file)
		if err != nil {
			continue
		}
		out[i] = stamp{size: fi.Size(), mtime: fi.ModTime().UnixNano()}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			out[i].inode = st.Ino
		}
	}
	return out
}
