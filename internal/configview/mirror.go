// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package configview shows the configuration of the site as the newest commit of the
// branch has it, and says what an edit would do before somebody saves it. It reads from a
// clone of its own, so that it never disturbs a save that runs.
package configview

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/bzed/dayz-server-operator/internal/site"
)

const (
	// fetchEvery is how often the mirror asks the remote: a page that is opened again
	// within it shows what the fetch before it brought.
	fetchEvery = 30 * time.Second
	// fetchLimit bounds a fetch and its export: a remote that does not answer must not
	// hold the goroutine for ever.
	fetchLimit = 2 * time.Minute
	// waitLimit is how long a caller of Newest waits for a fetch under way. A page
	// answers within five seconds, whatever the remote does.
	waitLimit = 5 * time.Second
)

// ErrNoAnswer says that the remote did not answer within the time that a page waits, and
// that the caller gets the servers' checkout instead.
var ErrNoAnswer = errors.New("configview: the remote did not answer")

// Mirror is a bare clone of the site branch with a tree of the newest commit beside it.
// Dir is the cache directory of the web interface: the clone is Dir/view.git, the trees
// are Dir/tree-<commit>, and the clone of a save (Dir/save) is none of its business.
type Mirror struct {
	Repo *site.Repo
	Dir  string
	Now  func() time.Time
	// Wait is how long a caller waits for a fetch under way. Tests shorten it.
	Wait time.Duration

	mu      sync.Mutex
	base    context.Context // ends the fetch under way, and every later one
	stop    context.CancelFunc
	begin   bool // the trees of an earlier process are gone
	closed  bool
	held    map[string]int // the trees that a caller reads
	newest  string
	lastEnd time.Time // when the fetch before ended, worked or not
	lastErr error
	running bool
	done    chan struct{} // closed when the fetch under way has ended
}

// setup prepares the state of the mirror, once, and removes what an earlier process left.
func (m *Mirror) setup() {
	if m.Now == nil {
		m.Now = time.Now
	}
	if m.Wait <= 0 {
		m.Wait = waitLimit
	}
	if m.held == nil {
		m.held = map[string]int{}
	}
	if m.base == nil {
		m.base, m.stop = context.WithCancel(context.Background())
	}
	if m.begin {
		return
	}
	m.begin = true
	m.removeLeftovers()
}

// treeDir is the tree of one commit.
func (m *Mirror) treeDir(commit string) string { return filepath.Join(m.Dir, "tree-"+commit) }

// inRepository is a text with the files of the trees as the repository names them.
func (m *Mirror) inRepository(s string) string {
	trees := regexp.MustCompile(regexp.QuoteMeta(m.treeDir("")) + "[0-9a-f]+/")
	return trees.ReplaceAllLiteralString(s, "")
}

// removeLeftovers deletes the trees and the remains of an export of an earlier process.
// It looks at names of these forms only, and only directly below Dir.
func (m *Mirror) removeLeftovers() {
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		return // no cache yet: the first fetch makes it
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == filepath.Base(m.asideDir()),
			strings.HasPrefix(name, "."+filepath.Base(m.asideDir())+"-clone-"),
			strings.HasPrefix(name, "tree-"),
			strings.HasPrefix(name, ".tree-") && (strings.Contains(name, "-export-") || strings.Contains(name, "-index-")):
			_ = os.RemoveAll(filepath.Join(m.Dir, name)) // the names carry a commit: no other process writes them for us
		}
	}
}

// Newest is the newest commit of the branch and the directory of its tree. It fetches at
// most every 30 seconds, and all callers share one fetch; a caller waits at most Wait for
// it and gets ErrNoAnswer after that. release is never nil, and calling it twice is
// harmless: the tree is removed when it is neither the newest nor held.
func (m *Mirror) Newest(ctx context.Context) (commit, dir string, release func(), err error) {
	m.mu.Lock()
	m.setup()
	for {
		if m.closed {
			m.mu.Unlock()
			return "", "", func() {}, errors.New("configview: the mirror is closed")
		}
		if m.running {
			done, wait := m.done, m.Wait
			m.mu.Unlock()
			timer := time.NewTimer(wait)
			select {
			case <-done:
				timer.Stop()
			case <-ctx.Done():
				timer.Stop()
				return "", "", func() {}, ctx.Err()
			case <-timer.C:
				m.mu.Lock()
				last := m.lastErr
				m.mu.Unlock()
				if last != nil {
					return "", "", func() {}, fmt.Errorf("%w: %w", ErrNoAnswer, last)
				}
				return "", "", func() {}, ErrNoAnswer
			}
			m.mu.Lock()
			continue
		}
		if !m.lastEnd.IsZero() && m.now().Sub(m.lastEnd) < fetchEvery {
			// The fetch before it is the answer, whether it worked or not: a remote
			// that is down must not cost every page five seconds.
			commit, err := m.newest, m.lastErr
			if err != nil {
				m.mu.Unlock()
				return "", "", func() {}, err
			}
			m.held[commit]++
			m.mu.Unlock()
			return commit, m.treeDir(commit), m.releaser(commit), nil
		}
		m.start()
	}
}

// now is the time of the mirror.
func (m *Mirror) now() time.Time { return m.Now() }

// start begins a fetch in a goroutine of its own, which does not end with the context of a
// caller. The caller holds the lock.
func (m *Mirror) start() {
	ctx, cancel := context.WithTimeout(m.base, fetchLimit)
	m.running, m.done = true, make(chan struct{})
	done := m.done
	go func() {
		defer close(done)
		commit, err := m.fetchAll(ctx)
		cancel()
		m.mu.Lock()
		if err == nil {
			m.newest = commit
			// The trees of the commits before go while the fetch still counts as one that
			// runs: no caller takes a tree that is about to be removed, and Close waits
			// for the removal.
			m.dropOtherTrees(commit)
		}
		m.lastErr, m.lastEnd = err, m.now()
		m.running = false
		m.mu.Unlock()
	}()
}

// fetchAll fetches the branch and exports its tip. A clone that Ensure accepted can be
// broken, and its error reads like one of a remote that does not answer: it is told apart
// from one by a clone beside it, and then given up.
func (m *Mirror) fetchAll(ctx context.Context) (string, error) {
	commit, err := m.fetch(ctx)
	if err == nil || ctx.Err() != nil {
		return commit, err
	}
	return m.refetch(ctx)
}

// refetch makes a clone beside the clone of the branch, in a directory of its own, and takes
// it in the place of the old clone only when it brought the branch. A remote that does not
// answer leaves the clone that a caller may read as it is.
func (m *Mirror) refetch(ctx context.Context) (string, error) {
	aside := *m.Repo
	aside.Dir = m.asideDir()
	_ = os.RemoveAll(aside.Dir) // what a try before this one left behind
	commit, err := m.fetchAt(ctx, &aside)
	if err != nil {
		_ = os.RemoveAll(aside.Dir)
		return "", err
	}
	if err := os.RemoveAll(m.Repo.Dir); err != nil {
		_ = os.RemoveAll(aside.Dir)
		return "", fmt.Errorf("configview: %w", err)
	}
	if err := os.Rename(aside.Dir, m.Repo.Dir); err != nil {
		_ = os.RemoveAll(aside.Dir)
		return "", fmt.Errorf("configview: %w", err)
	}
	return commit, nil
}

// asideDir is the clone beside the clone of the branch: a new clone is made there, and only
// one that brought the branch takes the place of the old one.
func (m *Mirror) asideDir() string { return m.Repo.Dir + ".new" }

// fetch brings the branch into the clone of the mirror and writes its tip into a tree.
func (m *Mirror) fetch(ctx context.Context) (string, error) { return m.fetchAt(ctx, m.Repo) }

// fetchAt brings the branch into this clone and writes its tip into a tree.
func (m *Mirror) fetchAt(ctx context.Context, repo *site.Repo) (string, error) {
	if err := repo.Ensure(ctx, true); err != nil {
		return "", err
	}
	commit, err := repo.Fetch(ctx)
	if err != nil {
		return "", err
	}
	return commit, repo.Export(ctx, commit, m.treeDir(commit))
}

// dropOtherTrees deletes the trees that are neither this commit nor held by a caller. The
// caller holds the lock.
func (m *Mirror) dropOtherTrees(commit string) {
	entries, err := os.ReadDir(m.Dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "tree-") || name == "tree-"+commit {
			continue
		}
		if m.held[strings.TrimPrefix(name, "tree-")] > 0 {
			continue
		}
		// A tree of an older commit, below the cache of dzo.
		_ = os.RemoveAll(filepath.Join(m.Dir, name))
	}
}

// releaser gives the tree of a commit free once the caller has read it.
func (m *Mirror) releaser(commit string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			if m.held[commit] > 1 {
				m.held[commit]--
				m.mu.Unlock()
				return
			}
			delete(m.held, commit)
			newest := m.newest
			m.mu.Unlock()
			if commit != newest {
				_ = os.RemoveAll(m.treeDir(commit)) // a tree that nobody reads any more
			}
		})
	}
}

// Forget makes the next Newest fetch again: a save changed the branch.
func (m *Mirror) Forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastEnd = time.Time{}
}

// Close ends a fetch under way and waits for it.
func (m *Mirror) Close() {
	m.mu.Lock()
	m.closed = true
	if m.stop != nil {
		m.stop()
	}
	running, done := m.running, m.done
	m.mu.Unlock()
	if running {
		<-done
	}
}
