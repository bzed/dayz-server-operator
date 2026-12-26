// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configview

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// TestMain points HOME at an empty directory: git reads the config of the person who runs
// the tests, and a commit.gpgsign or a hook in it would break them.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "dzo-configview-home-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "configview tests:", err)
		os.Exit(1)
	}
	for name, value := range map[string]string{
		"HOME":                home,
		"XDG_CONFIG_HOME":     filepath.Join(home, "config"),
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		if err := os.Setenv(name, value); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "configview tests:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "configview tests:", err)
	}
	os.Exit(code)
}

// git runs git in dir and returns its standard output.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...) //nolint:gosec // fixed git subcommands of a test
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return string(out)
}

// gitRepo is a bare repository with a clone to commit in: the branch that dzo mirrors.
type gitRepo struct {
	bare string
	work string
}

// newGitRepo makes an empty bare repository and a clone of it with an identity.
func newGitRepo(t *testing.T) *gitRepo {
	t.Helper()
	dir := t.TempDir()
	r := &gitRepo{bare: filepath.Join(dir, "remote.git"), work: filepath.Join(dir, "work")}
	git(t, dir, "init", "-q", "--bare", "--initial-branch=main", r.bare)
	git(t, dir, "init", "-q", "--initial-branch=main", r.work)
	git(t, r.work, "config", "user.email", "test@example.invalid")
	git(t, r.work, "config", "user.name", "Test")
	git(t, r.work, "remote", "add", "origin", r.bare)
	return r
}

// write puts a file with its directories into the work clone.
func (r *gitRepo) write(t *testing.T, name, content string) {
	t.Helper()
	full := filepath.Join(r.work, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
}

// commit commits everything in the work clone, pushes main and returns the id.
func (r *gitRepo) commit(t *testing.T, message string) string {
	t.Helper()
	git(t, r.work, "add", "-A")
	git(t, r.work, "commit", "-q", "--allow-empty", "-m", message)
	git(t, r.work, "push", "-q", "origin", "main")
	return strings.TrimSpace(git(t, r.work, "rev-parse", "HEAD"))
}

// sshMock is a GIT_SSH_COMMAND that counts its calls and hands the fetch to git itself, or
// one that does not answer at all: a remote that hangs, as a page may find one.
type sshMock struct {
	script, count string
}

// newSSHMock writes the script of a remote that answers, or of one that does not, and points
// GIT_SSH_COMMAND at it. A remote URL of ssh://dzo.invalid/repo reaches it.
func newSSHMock(t *testing.T, bare string, silent bool) *sshMock {
	t.Helper()
	dir := t.TempDir()
	m := &sshMock{script: filepath.Join(dir, "ssh"), count: filepath.Join(dir, "calls")}
	body := fmt.Sprintf("#!/bin/sh\nprintf 'x\\n' >> %q\n", m.count)
	if silent {
		body += "exec sleep 60\n"
	} else {
		body += fmt.Sprintf("exec git upload-pack %q\n", bare)
	}
	require.NoError(t, os.WriteFile(m.script, []byte(body), 0o700))
	t.Setenv("GIT_SSH_COMMAND", "sh "+m.script)
	return m
}

// calls is how often git reached the remote: a clone and every fetch are one call.
func (m *sshMock) calls(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(m.count) //nolint:gosec // a test reads its own temporary file
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return strings.Count(string(b), "x\n")
}

// clock is a time that a test moves on.
type clock struct {
	mu sync.Mutex
	at time.Time
}

func newClock() *clock { return &clock{at: time.Unix(1e9, 0).UTC()} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

// newMirror is the mirror of a remote at a fresh cache directory.
func newMirror(t *testing.T, url string, now func() time.Time) (*Mirror, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "web")
	m := &Mirror{
		Repo: &site.Repo{Dir: filepath.Join(dir, "view.git"), RemoteURL: url, Branch: "main", Batch: true},
		Dir:  dir,
		Now:  now,
	}
	t.Cleanup(m.Close)
	return m, dir
}

// names is what a directory holds, sorted, or nothing for one that is not there.
func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// fetcher marks the clone of the mirror and reports whether a fetch rewrote the mark since.
// git writes FETCH_HEAD at every fetch, whether it brings anything or not.
type fetcher struct {
	path string
}

func newFetcher(t *testing.T, dir string) *fetcher {
	t.Helper()
	return &fetcher{path: filepath.Join(dir, "view.git", "FETCH_HEAD")}
}

// mark puts the mark in place and returns how often the remote was reached with it.
func (f *fetcher) mark(t *testing.T, mock *sshMock) int {
	t.Helper()
	require.NoError(t, os.WriteFile(f.path, []byte("of the test\n"), 0o600))
	return mock.calls(t)
}

// fetched reports whether a fetch happened since the mark.
func (f *fetcher) fetched(t *testing.T) bool {
	t.Helper()
	b, err := os.ReadFile(f.path) //nolint:gosec // a test reads its own temporary files
	require.NoError(t, err)
	return string(b) != "of the test\n"
}

func TestNewestFetchesAtMostEvery30Seconds(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "site.yaml", "image: img\n")
	first := rem.commit(t, "first")
	mock := newSSHMock(t, rem.bare, false)
	clk := newClock()
	m, dir := newMirror(t, "ssh://dzo.invalid/repo", clk.Now)
	fetch := newFetcher(t, dir)

	commit, tree, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	assert.Equal(t, first, commit)
	assert.Equal(t, filepath.Join(dir, "tree-"+first), tree)
	assert.Equal(t, "image: img\n", readAt(t, filepath.Join(tree, "site.yaml")))
	release()

	// One call of the page is one fetch of the branch.
	before := fetch.mark(t, mock)
	clk.Advance(31 * time.Second)
	_, _, release, err = m.Newest(t.Context())
	require.NoError(t, err)
	release()
	require.True(t, fetch.fetched(t), "the page waited for the 30 seconds")
	one := mock.calls(t) - before
	require.Positive(t, one)

	// Ten callers at once make one fetch, and all see the same commit.
	second := rem.commit(t, "second")
	before = fetch.mark(t, mock)
	clk.Advance(31 * time.Second)
	const callers = 10
	got := make([]string, callers)
	fail := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, _, rel, err := m.Newest(t.Context())
			rel()
			got[i], fail[i] = c, err
		}()
	}
	wg.Wait()
	for i := range callers {
		require.NoError(t, fail[i])
		assert.Equal(t, second, got[i], "caller %d", i)
	}
	assert.Equal(t, one, mock.calls(t)-before, "ten callers, one fetch")
	assert.Equal(t, []string{"tree-" + second, "view.git"}, names(t, dir),
		"the tree of the commit before is removed, the clone stays")

	// Within the 30 seconds the answer of the fetch before costs no call of the remote.
	before = fetch.mark(t, mock)
	clk.Advance(10 * time.Second)
	commit, _, release, err = m.Newest(t.Context())
	require.NoError(t, err)
	release()
	assert.Equal(t, second, commit)
	assert.False(t, fetch.fetched(t), "no fetch within 30 seconds")
	assert.Equal(t, before, mock.calls(t))

	// After them it is one fetch, which brings nothing new.
	before = fetch.mark(t, mock)
	clk.Advance(21 * time.Second)
	commit, _, release, err = m.Newest(t.Context())
	require.NoError(t, err)
	release()
	assert.Equal(t, second, commit)
	assert.True(t, fetch.fetched(t), "one fetch")
	assert.Equal(t, before+one, mock.calls(t))

	// A held tree survives the next fetch, and goes when its caller lets go.
	_, heldTree, release, err := m.Newest(t.Context())
	require.NoError(t, err)
	rem.write(t, "site.yaml", "image: other\n")
	third := rem.commit(t, "third")
	fetch.mark(t, mock)
	clk.Advance(31 * time.Second)
	commit, _, release2, err := m.Newest(t.Context())
	require.NoError(t, err)
	release2()
	assert.Equal(t, third, commit)
	require.True(t, fetch.fetched(t))
	assert.DirExists(t, heldTree, "a tree that a caller reads stays")
	release()
	assert.NoDirExists(t, heldTree, "and is removed when it lets go")

	// Forget makes the next look fetch again, at once: a save changed the branch.
	before = fetch.mark(t, mock)
	clk.Advance(time.Second)
	m.Forget()
	_, _, release, err = m.Newest(t.Context())
	require.NoError(t, err)
	release()
	assert.True(t, fetch.fetched(t), "a save asks for the newest state")
	assert.Equal(t, before+one, mock.calls(t))
}

func TestARemoteThatDoesNotAnswer(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "site.yaml", "image: img\n")
	rem.commit(t, "first")
	t.Run("a remote that hangs", func(t *testing.T) {
		mock := newSSHMock(t, rem.bare, true)
		clk := newClock()
		m, _ := newMirror(t, "ssh://dzo.invalid/repo", clk.Now)
		m.Wait = 100 * time.Millisecond

		start := time.Now()
		_, _, release, err := m.Newest(t.Context())
		release()
		require.Error(t, err, "Newest")
		require.ErrorIs(t, err, ErrNoAnswer)
		assert.Less(t, time.Since(start), 5*time.Second, "a page does not wait for a remote")
		assert.Equal(t, 1, mock.calls(t))

		// The caller's context ends the wait as well.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, _, release, err = m.Newest(ctx)
		release()
		require.ErrorIs(t, err, context.Canceled)

		m.Close() // ends the fetch of the goroutine and waits for it
	})
	t.Run("a remote that refuses", func(t *testing.T) {
		clk := newClock()
		m, dir := newMirror(t, filepath.Join(t.TempDir(), "not-a-repository"), clk.Now)
		_, _, release, err := m.Newest(t.Context())
		release()
		require.Error(t, err, "Newest")
		require.NotErrorIs(t, err, ErrNoAnswer, "the machine answered, git did not")

		assert.Empty(t, names(t, dir), "no tree of a fetch that failed")

		// Within the 30 seconds a failure is answered at once.
		start := time.Now()
		_, _, release, err = m.Newest(t.Context())
		release()
		require.Error(t, err)
		assert.Less(t, time.Since(start), time.Second)
	})
}

func TestAMirrorOfAnotherRemoteOrHalfMade(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "instances/alpha/instance.yaml", "name: alpha\n")
	first := rem.commit(t, "first")

	other := newGitRepo(t)
	other.write(t, "site.yaml", "image: other\n")
	other.commit(t, "of another site")

	m, dir := newMirror(t, rem.bare, time.Now)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	// The clone of another remote, a tree of another commit, the remains of an export that
	// was killed, and the clone of a save, which the mirror never touches.
	git(t, dir, "clone", "-q", "--bare", other.bare, filepath.Join(dir, "view.git"))
	save := filepath.Join(dir, "save")
	require.NoError(t, os.MkdirAll(filepath.Join(save, ".git"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(save, "instances.yaml"), []byte("of the save\n"), 0o600))
	for _, name := range []string{
		"tree-" + strings.Repeat("0", 40),
		".tree-" + strings.Repeat("0", 40) + "-export-1234",
		".tree-" + strings.Repeat("0", 40) + "-index-1234",
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0o750))
	}

	commit, tree, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	assert.Equal(t, first, commit, "the newest commit of its own remote")
	assert.Equal(t, "name: alpha\n", readAt(t, filepath.Join(tree, "instances/alpha/instance.yaml")))
	release()

	assert.Equal(t, []string{"save", "tree-" + first, "view.git"}, names(t, dir),
		"the leftovers and the tree of another commit are gone, the save is untouched")
	assert.Equal(t, "of the save\n", readAt(t, filepath.Join(save, "instances.yaml")))
	assert.Equal(t, rem.bare, strings.TrimSpace(git(t, filepath.Join(dir, "view.git"), "config", "--get", "remote.origin.url")))
}

func TestAMirrorOfAHalfMadeClone(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "site.yaml", "image: img\n")
	first := rem.commit(t, "first")
	m, dir := newMirror(t, rem.bare, time.Now)
	// A clone that broke off: the directory is there, the repository is not.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "view.git"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "view.git", "config"), []byte("[core]\n"), 0o600))

	commit, _, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	release()
	assert.Equal(t, first, commit)
}

// treeDirOf is the tree of one commit.
func (m *Mirror) treeDirOf(commit string) string { return m.treeDir(commit) }

// readAt is the content of a file that a test's page read.
func readAt(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a test reads its own temporary files
	require.NoError(t, err)
	return string(b)
}

// TestAFetchThatFailsKeepsTheClone requires the clone of the mirror to stay where it is when
// the remote does not answer: a page reads a tree of it at that moment.
func TestAFetchThatFailsKeepsTheClone(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "site.yaml", "image: img\n")
	first := rem.commit(t, "first")
	clk := newClock()
	m, dir := newMirror(t, rem.bare, clk.Now)

	commit, tree, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	require.Equal(t, first, commit)

	// The remote is away, and the fetch is due.
	away := rem.bare + ".away"
	require.NoError(t, os.Rename(rem.bare, away))
	clk.Advance(31 * time.Second)
	_, _, rel, err := m.Newest(t.Context())
	rel()
	require.Error(t, err, "Newest against a remote that is not there")

	assert.DirExists(t, filepath.Join(dir, "view.git"), "the clone of the branch stays")
	assert.NoDirExists(t, filepath.Join(dir, "view.git.new"), "no clone beside it stays")
	assert.Equal(t, "image: img\n", readAt(t, filepath.Join(tree, "site.yaml")),
		"the tree that a caller holds is still there")
	release()

	// The remote is there again: the old clone brings the branch.
	require.NoError(t, os.Rename(away, rem.bare))
	rem.write(t, "site.yaml", "image: other\n")
	second := rem.commit(t, "second")
	clk.Advance(31 * time.Second)
	commit, _, release, err = m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	release()
	assert.Equal(t, second, commit)
	assert.Equal(t, []string{"tree-" + second, "view.git"}, names(t, dir))
}

// TestABrokenCloneIsReplaced requires a clone that git cannot read to be made anew, in a
// directory of its own, and the old one to go only when the new one brought the branch.
func TestABrokenCloneIsReplaced(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "site.yaml", "image: img\n")
	first := rem.commit(t, "first")
	m, dir := newMirror(t, rem.bare, time.Now)

	commit, _, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	release()
	require.Equal(t, first, commit)

	// The objects of the clone are gone: git cannot read a thing there, and its error reads
	// like one of a remote that does not answer.
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "view.git", "objects")))
	rem.write(t, "site.yaml", "image: other\n")
	second := rem.commit(t, "second")
	m.Forget()

	commit, tree, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	assert.Equal(t, second, commit, "the branch of the clone that was made anew")
	assert.Equal(t, "image: other\n", readAt(t, filepath.Join(tree, "site.yaml")))
	release()
	assert.Equal(t, []string{"tree-" + second, "view.git"}, names(t, dir))
}

// TestTheTreesGoBeforeAFetchEnds requires a fetch to clear the trees of the commits before it
// away before it counts as one that has ended: a caller that comes then gets a tree that is
// there.
func TestTheTreesGoBeforeAFetchEnds(t *testing.T) {
	rem := newGitRepo(t)
	rem.write(t, "site.yaml", "image: img\n")
	first := rem.commit(t, "first")
	clk := newClock()
	m, dir := newMirror(t, rem.bare, clk.Now)

	commit, _, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	release()
	require.Equal(t, first, commit)

	// Trees of commits that nobody reads, so that clearing them away takes a while.
	for i := range 400 {
		fake := filepath.Join(dir, "tree-"+fmt.Sprintf("%040d", i))
		require.NoError(t, os.MkdirAll(filepath.Join(fake, "instances"), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(fake, "instances", "x"), []byte("x\n"), 0o600))
	}
	rem.write(t, "site.yaml", "image: other\n")
	second := rem.commit(t, "second")
	clk.Advance(31 * time.Second)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, rel, err := m.Newest(t.Context())
		rel()
		assert.NoError(t, err)
	}()
	// A caller that comes when the fetch has the branch and clears away the trees of the
	// commits before it.
	for {
		m.mu.Lock()
		running, newest := m.running, m.newest
		m.mu.Unlock()
		if !running && newest == second {
			break
		}
		runtime.Gosched()
	}
	others := map[string]bool{}
	for _, name := range names(t, dir) {
		if strings.HasPrefix(name, "tree-") && name != "tree-"+second {
			others[name] = true
		}
	}
	assert.Empty(t, others, "the trees of the commits before are gone when the fetch has ended")
	_, tree, release, err := m.Newest(t.Context())
	require.NoError(t, err, "Newest")
	assert.Equal(t, "image: other\n", readAt(t, filepath.Join(tree, "site.yaml")),
		"a tree that a caller is given is there")
	release()
	<-done
}
