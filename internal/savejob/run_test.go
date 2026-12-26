// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package savejob_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// TestMain points HOME at an empty directory: git reads the config of the person who runs
// the tests, and a commit.gpgsign or a hook in it would break them.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "dzo-savejob-home-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "savejob tests:", err)
		os.Exit(1)
	}
	for name, value := range map[string]string{
		"HOME":                home,
		"XDG_CONFIG_HOME":     filepath.Join(home, "config"),
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		if err := os.Setenv(name, value); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "savejob tests:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "savejob tests:", err)
	}
	os.Exit(code)
}

// The files of the site of a test: two servers, and a map preset for both.
const (
	livoniaFile = `name: livonia
product: dayz-stable
map: m
mission_source: {preset: vanilla}
ports: {game: 2302}
network: host
mods:
  - {id: 3808737783}  # HASHIMA AGG Halloween
`
	chernarusFile = `name: chernarus
product: dayz-stable
map: m
mission_source: {preset: vanilla}
ports: {game: 2402}
network: host
mods: []
`
	mapFile = "git: g\nref: r\npath: p\n"
)

// repo is a bare repository and a clone to make commits in, so that the tests can move the
// branch that the save and the servers follow.
type repo struct {
	bare string
	work string
}

// newRepo makes an empty bare repository with a clone of it that has an identity.
func newRepo(t *testing.T) *repo {
	t.Helper()
	dir := t.TempDir()
	r := &repo{bare: filepath.Join(dir, "remote.git"), work: filepath.Join(dir, "work")}
	runGit(t, dir, "init", "--bare", "--initial-branch=main", r.bare)
	runGit(t, dir, "init", "--initial-branch=main", r.work)
	runGit(t, r.work, "config", "user.email", "test@example.invalid")
	runGit(t, r.work, "config", "user.name", "Test")
	runGit(t, r.work, "remote", "add", "origin", r.bare)
	return r
}

// write puts a file with its directories into the work clone.
func (r *repo) write(t *testing.T, name, content string) {
	t.Helper()
	full := filepath.Join(r.work, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
}

// remove deletes a file of the work clone.
func (r *repo) remove(t *testing.T, name string) {
	t.Helper()
	require.NoError(t, os.RemoveAll(filepath.Join(r.work, filepath.FromSlash(name))))
}

// commit commits everything in the work clone, pushes main and returns the id.
func (r *repo) commit(t *testing.T, message string) string {
	t.Helper()
	runGit(t, r.work, "add", "-A")
	runGit(t, r.work, "commit", "-q", "-m", message)
	runGit(t, r.work, "push", "-q", "origin", "main")
	return r.tip(t, "main")
}

// hook installs an executable hook in the bare repository.
func (r *repo) hook(t *testing.T, name, script string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.bare, "hooks", name), []byte(script), 0o755))
}

// tip is the commit that ref points at in the work clone.
func (r *repo) tip(t *testing.T, ref string) string {
	t.Helper()
	return strings.TrimSpace(runGit(t, r.work, "rev-parse", ref))
}

// log lists the commits of the branch of the bare repository, newest first.
func (r *repo) log(t *testing.T) []string {
	t.Helper()
	out := strings.TrimSpace(runGit(t, r.bare, "log", "--format=%H", "main"))
	if out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// commitInfo is what a commit says about itself.
type commitInfo struct {
	id, author, mail, committer, subject, body string
	files                                      []string
}

// show is the commit with this id.
func (r *repo) show(t *testing.T, id string) commitInfo {
	t.Helper()
	format := "%an%x1f%ae%x1f%cn%x1f%s%x1f%B%x1f"
	fields := strings.SplitN(runGit(t, r.bare, "show", "--no-patch", "--format="+format, id), "\x1f", 6)
	require.Len(t, fields, 6, "the fields of the commit")
	files := strings.Split(strings.TrimSuffix(runGit(t, r.bare, "show", "--no-renames", "--name-only", "--format=", id), "\n"), "\n")
	return commitInfo{
		id: id, author: fields[0], mail: fields[1], committer: fields[2],
		subject: fields[3], body: fields[4], files: files,
	}
}

// runGit runs git in dir and expects it to succeed.
func runGit(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return string(out)
}

// env is one save with its site, its clone, its servers' checkout and its store.
type env struct {
	t       *testing.T
	repo    *repo
	store   savejob.Store
	clone   *site.Repo
	servers *site.Repo
	base    string // the commit that the page is made from

	ctx    context.Context
	cancel context.CancelFunc
	poll   chan time.Time

	// How the steps behave, and what the test does when one of them is called.
	downloadErr error
	checkErr    error
	loadErr     error
	applyErr    error
	warnings    []string
	block       string // "download" or "check": the step waits until the save ends
	onDownload  func(dir string)
	onCheck     func()
	onApply     func()
	onLock      func()
	onUnlock    func()
	scrub       func(string) string

	mu         sync.Mutex
	calls      []string
	refreshes  [][]string
	changeSets [][]string
	applied    bool
	phases     []savejob.Phase
	onNow      func(seen savejob.Phase, current bool)
}

// newEnv is a site with two servers on a branch, a clone of the save and a checkout of the
// servers, both at the tip.
func newEnv(t *testing.T) *env {
	t.Helper()
	r := newRepo(t)
	r.write(t, "integrations/maps/vanilla.yaml", mapFile)
	r.write(t, "instances/livonia/instance.yaml", livoniaFile)
	r.write(t, "instances/chernarus/instance.yaml", chernarusFile)
	base := r.commit(t, "the site of the test")

	dir := t.TempDir()
	e := &env{t: t, repo: r, base: base, store: savejob.Store{Dir: filepath.Join(dir, "db")}}
	e.ctx, e.cancel = context.WithCancel(t.Context())
	t.Cleanup(e.cancel)
	e.clone = &site.Repo{Dir: filepath.Join(dir, "cache/save"), RemoteURL: r.bare, Branch: "main", Batch: true}
	e.servers = &site.Repo{Dir: filepath.Join(dir, "site"), RemoteURL: r.bare, Branch: "main", Batch: true}
	require.NoError(t, e.clone.Ensure(t.Context(), false), "the clone of the save")
	require.NoError(t, e.servers.Ensure(t.Context(), false), "the checkout of the servers")
	return e
}

// request is a save of the edits, made from the commit that the page was made from.
func (e *env) request(edits ...configedit.Edit) savejob.Request {
	return savejob.Request{
		ID:      "0123456789abcdef",
		Actor:   "anna",
		Author:  "Anna Beispiel",
		Message: "livonia: switch off HASHIMA",
		Base:    e.base,
		Edits:   edits,
	}
}

// off is the edit that switches the mod of livonia off.
func off() configedit.Edit {
	return configedit.Edit{Instance: "livonia", Action: configedit.ModOff, Mod: "3808737783"}
}

// on is the edit that adds a mod to livonia.
func on() configedit.Edit {
	return configedit.Edit{Instance: "livonia", Action: configedit.ModAdd, Mod: "1111111111", Title: "Winter Chernarus"}
}

// runner is the save with the steps of the test.
func (e *env) runner() savejob.Runner {
	steps := savejob.Steps{
		Download: e.download,
		Check:    e.check,
		Load:     e.load,
		Apply:    e.apply,
		Scrub:    e.scrub,
	}
	now := e.now
	return savejob.Runner{
		Store:   e.store,
		Clone:   e.clone,
		Servers: e.servers,
		Lock:    e.lock,
		Steps:   steps,
		Now:     now,
		Poll:    e.poll,
	}
}

// save writes the request and runs the save for it.
func (e *env) save(req savejob.Request) (savejob.Record, error) {
	e.t.Helper()
	require.NoError(e.t, e.store.PutRequest(req))
	err := e.runner().Run(e.ctx, req.ID)
	rec, found, lerr := e.store.Load()
	require.NoError(e.t, lerr, "Load")
	require.True(e.t, found, "the save wrote a record")
	return rec, err
}

// called is what the steps were asked to do, in order.
func (e *env) called() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{}, e.calls...)
}

// record is what a step did, with the phase that the record had at that moment.
func (e *env) record(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, name)
	if rec, found, err := e.store.Load(); err == nil && found {
		e.phases = append(e.phases, rec.Phase)
	}
}

// now is the clock of the save; it also says which phase the record has before each write.
func (e *env) now() time.Time {
	e.t.Helper()
	var seen savejob.Phase
	found := false
	if rec, ok, err := e.store.Load(); err == nil {
		seen, found = rec.Phase, ok
	}
	if found {
		e.mu.Lock()
		e.phases = append(e.phases, seen)
		e.mu.Unlock()
	}
	if e.onNow != nil {
		e.onNow(seen, found)
	}
	return time.Now()
}

// phasesSeen is the phase of the record at every moment of the save, in order, without a
// phase that repeats the one before it.
func (e *env) phasesSeen() []savejob.Phase {
	e.t.Helper()
	rec, found, err := e.store.Load()
	require.NoError(e.t, err)
	require.True(e.t, found)
	var out []savejob.Phase
	for _, p := range append(e.phasesCopy(), rec.Phase) {
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	return out
}

func (e *env) phasesCopy() []savejob.Phase {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]savejob.Phase{}, e.phases...)
}

// lock is the lock of the servers' checkout, as site.Lock gives it.
func (e *env) lock(ctx context.Context) (func(), error) {
	e.record("lock")
	if e.onLock != nil {
		e.onLock()
	}
	unlock, err := site.Lock(ctx, e.store.Dir)
	if err != nil {
		return nil, err
	}
	return func() {
		e.record("unlock")
		if e.onUnlock != nil {
			e.onUnlock()
		}
		unlock()
	}, nil
}

// download is a download of Steam that says what it does and needs no Steam.
func (e *env) download(ctx context.Context, dir string, refresh []string, say func(savejob.Download)) ([]string, error) {
	e.mu.Lock()
	e.calls = append(e.calls, "download")
	e.refreshes = append(e.refreshes, refresh)
	e.mu.Unlock()
	if e.onDownload != nil {
		e.onDownload(dir)
	}
	if e.block == "download" {
		say(savejob.Download{Mod: "1111111111", Title: "Winter Chernarus", Total: 10})
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if e.downloadErr != nil {
		return e.warnings, e.downloadErr
	}
	return e.warnings, nil
}

// check is the check of the whole site: it loads the files of the clone.
func (e *env) check(ctx context.Context, dir string, changed []string) error {
	e.mu.Lock()
	e.calls = append(e.calls, "check")
	e.changeSets = append(e.changeSets, changed)
	e.mu.Unlock()
	if e.onCheck != nil {
		e.onCheck()
	}
	if e.block == "check" {
		<-ctx.Done()
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.checkErr != nil {
		return e.checkErr
	}
	_, err := site.LoadTree(dir)
	return err
}

// load is the part of the check that only loads.
func (e *env) load(ctx context.Context, dir string) error {
	e.record("load")
	if err := ctx.Err(); err != nil {
		return err
	}
	if e.loadErr != nil {
		return e.loadErr
	}
	_, err := site.LoadTree(dir)
	return err
}

// apply is the apply of the servers' configuration.
func (e *env) apply(ctx context.Context) error {
	e.mu.Lock()
	e.calls = append(e.calls, "apply")
	e.applied = true
	e.mu.Unlock()
	if e.onApply != nil {
		e.onApply()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return e.applyErr
}

// assertServers is the state that every save leaves behind: the checkout of the servers
// loads, has no change of its own, and is an ancestor of the branch or equal to it.
func (e *env) assertServers(t *testing.T) {
	t.Helper()
	head, err := e.servers.HeadCommit(t.Context())
	require.NoError(t, err, "HeadCommit")
	tip, err := e.servers.Fetch(t.Context())
	require.NoError(t, err, "Fetch of the servers")
	in, err := e.servers.Contains(t.Context(), head, tip)
	require.NoError(t, err, "Contains")
	assert.True(t, in, "the checkout of the servers is at the branch or behind it")
	names, err := e.servers.Dirty(t.Context())
	require.NoError(t, err, "Dirty")
	assert.Empty(t, names, "the checkout of the servers has no change of its own")
	_, err = site.LoadTree(e.servers.Dir)
	assert.NoError(t, err, "the checkout of the servers loads")
}

// serversHead is the commit of the checkout of the servers.
func (e *env) serversHead(t *testing.T) string {
	t.Helper()
	head, err := e.servers.HeadCommit(t.Context())
	require.NoError(t, err)
	return head
}

// newCommits are the commits that the save added to the branch, oldest first.
func (e *env) newCommits(t *testing.T) []string {
	t.Helper()
	all := e.repo.log(t)
	at := -1
	for i, id := range all {
		if id == e.base {
			at = i
			break
		}
	}
	require.NotEqual(t, -1, at, "the commit of the page is on the branch")
	out := all[:at]
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

func TestASwapIsOneCommit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	req := e.request(off(), on())
	var duringCheck string
	e.onCheck = func() {
		duringCheck = readFileT(t, filepath.Join(e.clone.Dir, "instances/livonia/instance.yaml"))
	}

	rec, err := e.save(req)
	require.NoError(t, err, "the save")
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	assert.Equal(t, []savejob.Phase{
		savejob.PhaseFetching, savejob.PhaseDownloading, savejob.PhaseChecking,
		savejob.PhasePushing, savejob.PhaseApplying, savejob.PhaseDone,
	}, e.phasesSeen(), "the phases of a save, in their order")

	new := e.newCommits(t)
	require.Len(t, new, 1, "one commit for a swap")
	assert.Equal(t, new[0], rec.Commit, "the record knows the commit")
	assert.True(t, rec.Pushed)

	got := e.repo.show(t, new[0])
	assert.Equal(t, []string{"instances/livonia/instance.yaml"}, got.files, "only the edited file is committed")
	assert.Equal(t, "Anna Beispiel", got.author)
	assert.Equal(t, "web@dzo.invalid", got.mail)
	assert.Equal(t, "dzo", got.committer, "the committer is dzo, not the person")
	assert.Equal(t, req.Message, got.subject)
	assert.Equal(t, req.Message+"\n\nSaved in the web interface of dzo.\n", got.body)

	assert.True(t, e.applied, "the save applies what it pushed")
	assert.Equal(t, []string{"livonia"}, e.changeSets[0], "the server with a changed mod list")
	assert.Equal(t, []string{"1111111111"}, e.refreshes[0], "the mod that is switched on is refreshed")
	assert.Equal(t, new[0], e.serversHead(t), "the checkout of the servers is at the commit")
	e.assertServers(t)
	content := readFileT(t, filepath.Join(e.servers.Dir, "instances/livonia/instance.yaml"))
	assert.Contains(t, content, "\n#  - {id: 3808737783}", "the mod is switched off")
	assert.Contains(t, content, "\n  - {id: 1111111111}  # Winter Chernarus", "the new mod is on")
	assert.Equal(t, content, duringCheck, "the check looked at the site with the edits")
}

func TestAFailureInEachPhase(t *testing.T) {
	// The push that a rule of the server refuses only shows at the real push: a dry run of
	// a push does not fail for it.
	pushRefused := func(t *testing.T, e *env) {
		t.Helper()
		t.Helper()
		e.onNow = func(savejob.Phase, bool) {
			if e.refused() || e.inTheClone(t) == "" {
				return
			}
			e.reject(t)
		}
	}
	tests := []struct {
		name   string
		set    func(t *testing.T, e *env)
		text   string
		push   bool // whether the branch gets the commit
		apply  bool
		clean  bool // whether the checkout of the servers is clean afterwards
		branch bool // whether the branch can be looked at afterwards
	}{
		{"the checkout of the servers has changed files", func(t *testing.T, e *env) {
			t.Helper()
			e.dirtyServers(t)
		}, "dzo site commit -m", false, false, false, true},
		{"the branch cannot be fetched", func(t *testing.T, e *env) {
			t.Helper()
			require.NoError(t, os.Rename(e.repo.bare, e.repo.bare+"-away"))
		}, "remote", false, false, true, false},
		{"the download fails", func(t *testing.T, e *env) {
			t.Helper()
			e.downloadErr = errors.New("the login of Steam expired")
		}, "the login of Steam expired", false, false, true, true},
		{"the check fails", func(t *testing.T, e *env) {
			t.Helper()
			e.checkErr = errors.New("port 2302 is used twice")
		}, "port 2302 is used twice", false, false, true, true},
		{"the push is refused", func(t *testing.T, e *env) { t.Helper(); pushRefused(t, e) }, "failed to push some refs", false, false, true, true},
		{"the apply fails", func(t *testing.T, e *env) {
			t.Helper()
			e.applyErr = errors.New("the units did not start")
		}, "the units did not start", true, true, true, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			head := e.serversHead(t)
			tc.set(t, e)

			rec, err := e.save(e.request(off(), on()))
			require.Error(t, err, "a save that fails says so")
			assert.Equal(t, savejob.PhaseFailed, rec.Phase)
			assert.Contains(t, rec.Error, tc.text, "the record says why")
			assert.Equal(t, tc.push, rec.Pushed, "the record knows whether the change is in git")
			assert.Equal(t, tc.push, rec.Stuck(), "Stuck means failed after the push")
			assert.Equal(t, tc.apply, e.applied)

			if tc.push {
				assert.Len(t, e.newCommits(t), 1, "the commit is on the branch")
				assert.Equal(t, rec.Commit, e.serversHead(t), "the checkout of the servers is at the commit")
			} else {
				if tc.branch {
					assert.Empty(t, e.newCommits(t), "nothing was pushed")
				}
				assert.Equal(t, head, e.serversHead(t), "the checkout of the servers did not move")
			}
			if tc.clean && tc.branch {
				e.assertServers(t)
			}
		})
	}
}

// refused reports whether the branch refuses a push already.
func (e *env) refused() bool {
	_, err := os.Stat(filepath.Join(e.repo.bare, "hooks", "pre-receive"))
	return err == nil
}

// reject makes the branch refuse every push.
func (e *env) reject(t *testing.T) {
	t.Helper()
	e.repo.hook(t, "pre-receive", "#!/bin/sh\nexit 1\n")
}

// dirtyServers changes a file of the checkout of the servers.
func (e *env) dirtyServers(t *testing.T) {
	t.Helper()
	path := filepath.Join(e.servers.Dir, "instances/livonia/instance.yaml")
	require.NoError(t, os.WriteFile(path, []byte(livoniaFile+"# mine\n"), 0o600))
}

// readFileT is the content of a file.
func readFileT(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a test reads its own temporary files
	require.NoError(t, err, "read %s", path)
	return string(b)
}

// count is how often a step was called.
func count(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// texts is the lines of a diff as one text.
func texts(ls []configedit.DiffLine) string {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(l.Op + l.Text + "\n")
	}
	return b.String()
}

// inTheClone is the commit that the clone has, or "" while it has no new one.
func (e *env) inTheClone(t *testing.T) string {
	t.Helper()
	head := strings.TrimSpace(runGit(t, e.clone.Dir, "rev-parse", "HEAD"))
	if head == e.base {
		return ""
	}
	return head
}

// keepRecord is the record as it is on disk now.
func (e *env) keepRecord(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.store.Dir, "save", "record.json")) //nolint:gosec // the db of the test
	require.NoError(t, err, "read the record")
	return b
}

// putRecord writes a record back as it was.
func (e *env) putRecord(t *testing.T, b []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(e.store.Dir, "save", "record.json"), b, 0o600))
}

// breakRecord makes the next write of the record fail, as a full disk does.
func (e *env) breakRecord(t *testing.T) {
	t.Helper()
	dir := filepath.Join(e.store.Dir, "save")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	path := filepath.Join(dir, "record.json")
	require.NoError(t, os.RemoveAll(path))
	require.NoError(t, os.Mkdir(path, 0o750))
}

// healRecord lets the writes of the record go through again.
func (e *env) healRecord(t *testing.T) {
	t.Helper()
	require.NoError(t, os.RemoveAll(filepath.Join(e.store.Dir, "save", "record.json")))
}

func TestAKillInEachPhase(t *testing.T) {
	// A save that is killed writes nothing more; what became of it is read from the record
	// that it had written when it was killed.
	tests := []struct {
		at        string
		killed    func(e *env)
		pushes    bool // whether the branch gets the commit before the kill
		afterward savejob.Phase
		stuck     bool
	}{
		{"fetching", func(e *env) {
			e.onNow = func(_ savejob.Phase, current bool) {
				if !current {
					e.cancel()
				}
			}
		}, false, savejob.PhaseFailed, false},
		{"downloading", func(e *env) {
			e.onDownload = func(string) { e.cancel() }
		}, false, savejob.PhaseFailed, false},
		{"checking", func(e *env) {
			e.onCheck = func() { e.cancel() }
		}, false, savejob.PhaseFailed, false},
		{"pushing", func(e *env) {
			e.onLock = func() { e.cancel() }
		}, false, savejob.PhaseFailed, false},
		{"applying", func(e *env) {
			e.onApply = func() { e.cancel() }
		}, true, savejob.PhaseFailed, true},
	}
	for _, tc := range tests {
		t.Run(tc.at, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			head := e.serversHead(t)
			var kept []byte
			keep := func() {
				if kept == nil {
					kept = e.keepRecord(t)
				}
			}
			tc.killed(e)
			switch tc.at {
			case "downloading":
				inner := e.onDownload
				e.onDownload = func(dir string) { keep(); inner(dir) }
			case "checking":
				inner := e.onCheck
				e.onCheck = func() { keep(); inner() }
			case "pushing":
				inner := e.onLock
				e.onLock = func() { keep(); inner() }
			case "applying":
				inner := e.onApply
				e.onApply = func() { keep(); inner() }
			}

			rec, err := e.save(e.request(off(), on()))
			require.Error(t, err, "a killed save says so")
			assert.Equal(t, savejob.PhaseFailed, rec.Phase, "the record of the killed save")

			if tc.pushes {
				assert.Len(t, e.newCommits(t), 1, "the commit is on the branch")
			} else {
				assert.Empty(t, e.newCommits(t), "the kill came before the push")
				assert.Equal(t, head, e.serversHead(t), "the checkout of the servers did not move")
			}

			if kept != nil {
				e.putRecord(t, kept) // as the process left it when it died
			}
			got, rerr := e.runner().Recover(t.Context())
			require.NoError(t, rerr, "Recover")
			assert.Equal(t, tc.afterward, got.Phase, "the record after the kill was closed")
			assert.Equal(t, tc.stuck, got.Stuck(), "in git, not on the servers yet")
			if tc.pushes {
				assert.True(t, got.Pushed, "the change was pushed")
				assert.Equal(t, rec.Commit, got.Commit)
			}
		})
	}
}

func TestTheAnswerOfThePushIsLost(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// The branch answers with an error although it has the commit: the test hands the
	// commit to the branch itself, and every push is refused.
	e.onNow = func(savejob.Phase, bool) {
		if e.refused() || e.inTheClone(t) == "" {
			return
		}
		runGit(t, e.repo.bare, "fetch", e.clone.Dir, "refs/heads/main:refs/heads/main")
		e.reject(t)
	}

	rec, err := e.save(e.request(off(), on()))
	require.NoError(t, err, "the save goes on when the branch has the commit")
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	assert.True(t, rec.Pushed, "the save counts as pushed")
	require.Len(t, e.newCommits(t), 1)
	assert.Equal(t, rec.Commit, e.serversHead(t), "the servers have the change")
	e.assertServers(t)
}

func TestSomebodyPushedBeforeTheDownload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Somebody changes another server after the page was made.
	e.repo.write(t, "instances/chernarus/instance.yaml", strings.Replace(chernarusFile, "2402", "2403", 1))
	other := e.repo.commit(t, "chernarus: another port")

	rec, err := e.save(e.request(off(), on()))
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	require.Len(t, rec.Along, 1, "the commit of somebody else came along")
	assert.Equal(t, other, rec.Along[0].ID)
	assert.Equal(t, "Test", rec.Along[0].Author)
	assert.Equal(t, "chernarus: another port", rec.Along[0].Subject)

	new := e.newCommits(t)
	require.Len(t, new, 2)
	assert.Equal(t, other, new[0])
	assert.Equal(t, rec.Commit, new[1], "the save is on top of the commit of somebody else")
	assert.Equal(t, []string{"instances/livonia/instance.yaml"}, e.repo.show(t, rec.Commit).files)
	e.assertServers(t)
}

func TestSomebodyPushedAfterTheDownload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.warnings = []string{"Steam does not answer"}
	var other string
	var once sync.Once
	e.onDownload = func(string) {
		once.Do(func() {
			e.repo.write(t, "instances/chernarus/notes.txt", "a note\n")
			other = e.repo.commit(t, "chernarus: a note")
		})
	}

	rec, err := e.save(e.request(off(), on()))
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	assert.Equal(t, 1, rec.Round, "the save worked a second time")
	assert.Equal(t, e.warnings, rec.Warnings, "a warning of the first try is not there twice")
	assert.Equal(t, 2, count(e.called(), "download"), "the mods are downloaded again")
	assert.Equal(t, 2, count(e.called(), "check"), "the site is checked again")
	require.Len(t, rec.Along, 1)
	assert.Equal(t, other, rec.Along[0].ID)

	new := e.newCommits(t)
	require.Len(t, new, 2)
	assert.Equal(t, other, new[0])
	assert.Equal(t, rec.Commit, new[1])
	e.assertServers(t)
}

func TestTheBranchMovesTooFast(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var rounds int
	e.onDownload = func(string) {
		rounds++
		e.repo.write(t, "instances/chernarus/notes.txt", fmt.Sprintf("a note %d\n", rounds))
		e.repo.commit(t, fmt.Sprintf("chernarus: a note %d", rounds))
	}

	rec, err := e.save(e.request(off(), on()))
	require.Error(t, err)
	assert.Equal(t, savejob.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "the repository changes too fast")
	assert.Empty(t, rec.Commit, "nothing was pushed")
	assert.Equal(t, 3, rounds, "three rounds, then the save gives up")
	assert.NotContains(t, runGit(t, e.repo.bare, "show", "main:instances/livonia/instance.yaml"), "#  - {id: 3808737783}")
}

func TestTheSameListWasChanged(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Somebody changes the mod list of the same server after the page was made.
	e.repo.write(t, "instances/livonia/instance.yaml",
		strings.Replace(livoniaFile, "  - {id: 3808737783}  # HASHIMA AGG Halloween\n",
			"  - {id: 3808737783}  # HASHIMA AGG Halloween\n  - {id: 2222222222}  # Another mod\n", 1))
	other := e.repo.commit(t, "livonia: another mod")

	rec, err := e.save(e.request(off()))
	require.Error(t, err)
	assert.Equal(t, savejob.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "load the current state")
	assert.NotContains(t, e.called(), "download", "the conflict is found before the download")

	require.Len(t, rec.Conflict, 1)
	c := rec.Conflict[0]
	assert.Equal(t, off(), c.Edit, "the edit that cannot be made")
	assert.Equal(t, other, c.By.ID, "the commit that changed the file")
	assert.Equal(t, "Test", c.By.Author)
	assert.Contains(t, texts(c.Theirs), "+  - {id: 2222222222}  # Another mod")
	assert.Contains(t, texts(c.Yours), "-  - {id: 3808737783}  # HASHIMA AGG Halloween")
	assert.Contains(t, texts(c.Yours), "+#  - {id: 3808737783}  # HASHIMA AGG Halloween")
	assert.Empty(t, rec.Commit, "nothing was pushed")
	e.assertServers(t)
}

// rewrite moves the branch to a rewritten history, and the checkout of the servers with it.
func (e *env) rewrite(t *testing.T, message string) {
	t.Helper()
	runGit(t, e.repo.work, "add", "-A")
	runGit(t, e.repo.work, "commit", "-q", "--amend", "-m", message)
	runGit(t, e.repo.work, "push", "-q", "--force", "origin", "main")
	tip, err := e.servers.Fetch(t.Context())
	require.NoError(t, err, "Fetch of the servers")
	runGit(t, e.servers.Dir, "reset", "-q", "--hard", tip)
}

func TestARewrittenBase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// The history is rewritten: the commit of the page is not on the branch any more.
	e.rewrite(t, "the site, rewritten")
	head := e.serversHead(t)

	rec, err := e.save(e.request(off()))
	require.Error(t, err)
	assert.Equal(t, savejob.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "the history of the repository was rewritten, load the current state")
	assert.NotContains(t, e.called(), "download")
	assert.Equal(t, head, e.serversHead(t))
	e.assertServers(t)
}

func TestTheServerIsNotInTheSiteAnyMore(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// Somebody removes the server, with its page open.
	e.repo.remove(t, "instances/livonia")
	e.repo.commit(t, "livonia: remove the server")

	rec, err := e.save(e.request(off()))
	require.Error(t, err)
	assert.Equal(t, savejob.PhaseFailed, rec.Phase)
	assert.Contains(t, rec.Error, "livonia is not in the site any more")
	assert.NotContains(t, e.called(), "download")
	assert.Empty(t, rec.Commit, "nothing was pushed")
	e.assertServers(t)
}

func TestRefusedBeforeTheDownload(t *testing.T) {
	tests := []struct {
		name   string
		set    func(t *testing.T, e *env)
		text   string
		branch bool // whether the branch can be looked at afterwards
	}{
		{"changed files in the checkout of the servers", func(t *testing.T, e *env) {
			t.Helper()
			e.dirtyServers(t)
		}, "dzo site commit -m", true},
		{"commits that the branch does not have", func(t *testing.T, e *env) {
			t.Helper()
			path := filepath.Join(e.servers.Dir, "instances/chernarus/instance.yaml")
			require.NoError(t, os.WriteFile(path, []byte(chernarusFile+"# mine\n"), 0o600))
			runGit(t, e.servers.Dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qam", "my own change")
		}, "dzo site commit --push -m", true},
		{"histories that have parted", func(t *testing.T, e *env) {
			t.Helper()
			path := filepath.Join(e.servers.Dir, "instances/chernarus/instance.yaml")
			require.NoError(t, os.WriteFile(path, []byte(chernarusFile+"# mine\n"), 0o600))
			runGit(t, e.servers.Dir, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qam", "my own change")
			e.repo.write(t, "instances/chernarus/notes.txt", "a note\n")
			e.repo.commit(t, "chernarus: a note")
		}, "only git by hand", true},
		{"a branch that cannot be reached", func(t *testing.T, e *env) {
			t.Helper()
			require.NoError(t, os.Rename(e.repo.bare, e.repo.bare+"-away"))
		}, "does not appear to be a git repository", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			tc.set(t, e)
			head := e.serversHead(t)

			rec, err := e.save(e.request(off(), on()))
			require.Error(t, err, "the save is refused")
			assert.Equal(t, savejob.PhaseFailed, rec.Phase)
			assert.Contains(t, rec.Error, tc.text, "the record says what to do")
			assert.NotContains(t, e.called(), "download", "nothing is downloaded")
			assert.Empty(t, rec.Commit, "nothing is pushed")
			assert.Equal(t, head, e.serversHead(t), "the checkout of the servers did not move")
			if tc.branch {
				_, lerr := site.LoadTree(e.servers.Dir)
				assert.NoError(t, lerr, "the checkout of the servers still loads")
			}
		})
	}
}

func TestDirtyDuringTheDownload(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	head := e.serversHead(t)
	e.onDownload = func(string) { e.dirtyServers(t) }

	rec, err := e.save(e.request(off(), on()))
	require.Error(t, err, "the save fails before the push")
	assert.Equal(t, savejob.PhaseFailed, rec.Phase)
	assert.False(t, rec.Pushed)
	assert.Contains(t, rec.Error, "dzo site commit -m")
	assert.Empty(t, e.newCommits(t))
	assert.Equal(t, head, e.serversHead(t))

	// the change of the test is gone again
	path := filepath.Join(e.servers.Dir, "instances/livonia/instance.yaml")
	require.NoError(t, os.WriteFile(path, []byte(livoniaFile), 0o600))
	e.assertServers(t)
}

func TestBrokenBefore(t *testing.T) {
	t.Run("by a commit", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.repo.write(t, "instances/chernarus/instance.yaml", "name: [\n")
		broken := e.repo.commit(t, "chernarus: a broken file")

		rec, err := e.save(e.request(off()))
		require.Error(t, err)
		assert.Equal(t, savejob.PhaseFailed, rec.Phase)
		assert.Contains(t, rec.Error, "the site was broken before, by "+broken[:7]+" of Test (chernarus: a broken file)")
		assert.NotContains(t, e.called(), "apply")
		assert.Empty(t, rec.Commit, "nothing was pushed")
	})
	t.Run("before the page was made", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		// The fault is in the commit that the page was made from.
		e.repo.write(t, "instances/chernarus/instance.yaml", "name: [\n")
		e.rewrite(t, "the site, with a broken file")
		e.base = e.repo.tip(t, "main")

		rec, err := e.save(e.request(off()))
		require.Error(t, err)
		assert.Equal(t, savejob.PhaseFailed, rec.Phase)
		assert.Contains(t, rec.Error, "the site was broken before: ")
		assert.Empty(t, rec.Commit, "nothing was pushed")
	})
}

func TestAHookThatWritesIntoTheClone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var once sync.Once
	e.onDownload = func(dir string) {
		// What a hook of the site writes into the clone, ignored files included.
		once.Do(func() {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "hook-output.txt"), []byte("x\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/chernarus/instance.yaml"), []byte(chernarusFile+"# a hook\n"), 0o600))
		})
	}

	rec, err := e.save(e.request(off()))
	require.NoError(t, err)
	require.Len(t, e.newCommits(t), 1)
	assert.Equal(t, []string{"instances/livonia/instance.yaml"}, e.repo.show(t, rec.Commit).files,
		"only the edited file is in the commit")
	assert.NotContains(t, runGit(t, e.repo.bare, "ls-tree", "-r", "--name-only", "main"), "hook-output.txt")

	// The next save throws away what the hook left.
	e.base = rec.Commit
	second, serr := e.save(e.request(on()))
	require.NoError(t, serr)
	assert.Equal(t, []string{"instances/livonia/instance.yaml"}, e.repo.show(t, second.Commit).files)
	names, derr := e.clone.Dirty(t.Context())
	require.NoError(t, derr)
	assert.Empty(t, names, "the clone has no change of its own")
	assert.NoFileExists(t, filepath.Join(e.clone.Dir, "hook-output.txt"), "what the hook wrote is gone")
	e.assertServers(t)
}

func TestCancelUntilThePush(t *testing.T) {
	tests := []struct {
		at     string
		cancel func(e *env, req savejob.Request)
	}{
		{"fetching", func(e *env, req savejob.Request) {
			e.poll = make(chan time.Time, 1)
			e.poll <- time.Now()
			require.NoError(t, e.store.PutCancel(req.ID))
		}},
		{"downloading", func(e *env, req savejob.Request) {
			e.poll = make(chan time.Time, 1)
			e.block = "download"
			e.onDownload = func(string) {
				require.NoError(t, e.store.PutCancel(req.ID))
				e.poll <- time.Now()
			}
		}},
		{"checking", func(e *env, req savejob.Request) {
			e.poll = make(chan time.Time, 1)
			e.block = "check"
			e.onCheck = func() {
				require.NoError(t, e.store.PutCancel(req.ID))
				e.poll <- time.Now()
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.at, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			head := e.serversHead(t)
			req := e.request(off(), on())
			require.NoError(t, e.store.PutRequest(req))
			tc.cancel(e, req)

			rec, err := e.save(req)
			require.NoError(t, err, "a save that was cancelled is no failure")
			assert.Equal(t, savejob.PhaseCancelled, rec.Phase)
			assert.False(t, rec.Pushed)
			assert.Empty(t, e.newCommits(t), "nothing is pushed")
			assert.Equal(t, head, e.serversHead(t), "the checkout of the servers did not move")
			assert.False(t, e.applied)
			e.assertServers(t)
		})
	}
}

// A save that starts again on a branch that moved can be cancelled like in its first try.
func TestCancelInTheSecondRound(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.poll = make(chan time.Time, 1)
	rounds := 0
	e.onDownload = func(string) {
		rounds++
		if rounds == 1 {
			e.repo.write(t, "instances/chernarus/notes.txt", "a note\n")
			e.repo.commit(t, "chernarus: a note")
			return
		}
		require.NoError(t, e.store.PutCancel("0123456789abcdef"))
		e.poll <- time.Now()
		e.block = "download"
	}
	ctx, cancel := context.WithTimeout(e.ctx, 20*time.Second)
	defer cancel()
	e.ctx = ctx

	rec, err := e.save(e.request(off()))
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseCancelled, rec.Phase)
	assert.Equal(t, 2, rounds)
	assert.False(t, rec.Pushed)
	assert.False(t, e.applied)
}

// A cancel does not touch the clone: the next save uses it.
func TestACancelKeepsTheClone(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	marker := filepath.Join(e.clone.Dir, ".git", "marker")
	require.NoError(t, os.WriteFile(marker, []byte("x"), 0o600))
	e.cancel()

	_, err := e.save(e.request(off()))
	require.Error(t, err)
	assert.FileExists(t, marker)
}

// A server whose file is reached through a symbolic link: the text says what to do.
func TestALinkIsLeftToGit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.repo.remove(t, "instances/livonia")
	require.NoError(t, os.Symlink("chernarus", filepath.Join(e.repo.work, "instances", "livonia")))
	e.repo.commit(t, "livonia is a link")

	rec, err := e.save(e.request(off()))
	require.Error(t, err)
	assert.Contains(t, rec.Error, "has to be made in git")
	assert.Empty(t, e.called())
}

func TestACancelAfterThePushCountsNoMore(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.onUnlock = func() {
		// The push has happened: the web interface cannot stop the save any more.
		require.NoError(t, e.store.PutCancel("0123456789abcdef"))
	}

	rec, err := e.save(e.request(off(), on()))
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseDone, rec.Phase, "the save ends well")
	assert.True(t, e.applied)
	require.Len(t, e.newCommits(t), 1)
	e.assertServers(t)
}

func TestASaveWithoutEdits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	rec, err := e.save(e.request())
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	assert.Empty(t, rec.Commit, "a save without edits commits nothing")
	assert.Empty(t, e.newCommits(t), "nothing is pushed")
	assert.Equal(t, e.base, e.serversHead(t), "the checkout of the servers is at the branch")
	assert.Empty(t, e.refreshes[0], "no mod is refreshed")
	assert.Empty(t, e.changeSets[0], "no server has a changed mod list")
	assert.True(t, e.applied, "the servers get the branch")
	e.assertServers(t)
}

func TestAnEditThatChangesNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// The move of the first entry to its own place leaves the file as it is.
	move := configedit.Edit{Instance: "livonia", Action: configedit.ModMove, Mod: "3808737783", N: 0, To: 0}

	rec, err := e.save(e.request(move))
	require.NoError(t, err)
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	assert.Empty(t, rec.Commit, "no empty commit")
	assert.Empty(t, e.newCommits(t))
	assert.Equal(t, e.base, e.serversHead(t))
	assert.True(t, e.applied)
	e.assertServers(t)
}

// The clone of the save is a folder of the cache: a person looks for the file in the repository.
func TestAnErrorNamesTheFileOfTheRepository(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.downloadErr = fmt.Errorf("site: parse %s: bad", filepath.Join(e.clone.Dir, "instances/livonia/instance.yaml"))
	rec, err := e.save(e.request(off()))
	require.Error(t, err)
	assert.Equal(t, "site: parse instances/livonia/instance.yaml: bad", rec.Error)
}

func TestTheRecordHasNoSecrets(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.scrub = func(s string) string { return strings.ReplaceAll(s, "geheim", "[redacted]") }
	e.downloadErr = errors.New("steamcmd said: geheim")
	e.warnings = []string{"the version geheim is installed already"}

	rec, err := e.save(e.request(off(), on()))
	require.Error(t, err)
	assert.NotContains(t, rec.Error, "geheim", "the secret is not in the record")
	assert.Contains(t, rec.Error, "[redacted]", "the record says where it was")
	require.Len(t, rec.Warnings, 1)
	assert.NotContains(t, rec.Warnings[0], "geheim")

	onDisk, found, lerr := e.store.Load()
	require.NoError(t, lerr)
	require.True(t, found)
	assert.Equal(t, rec.Error, onDisk.Error)
	assert.NotContains(t, string(e.keepRecord(t)), "geheim", "the file holds no secret either")
}

func TestAFullDisk(t *testing.T) {
	t.Run("the first write", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.breakRecord(t)
		req := e.request(off(), on())
		require.NoError(t, e.store.PutRequest(req))

		err := e.runner().Run(e.ctx, req.ID)
		require.Error(t, err, "a save that cannot write its record does not run")
		_, found, _ := e.store.Load()
		assert.False(t, found, "there is no record of it")
		assert.Empty(t, e.newCommits(t))
	})
	t.Run("before the push", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		broken, healed := false, false
		e.onNow = func(seen savejob.Phase, _ bool) {
			switch {
			case broken && !healed:
				e.healRecord(t)
				healed = true
			case !broken && seen == savejob.PhaseChecking:
				e.breakRecord(t)
				broken = true
			}
		}

		rec, err := e.save(e.request(off(), on()))
		require.Error(t, err, "the save fails when it cannot write its record")
		assert.Equal(t, savejob.PhaseFailed, rec.Phase)
		assert.False(t, rec.Pushed)
		assert.Empty(t, e.newCommits(t), "no commit without the record of it")
		assert.False(t, e.applied)
		assert.Equal(t, e.serversHead(t), e.base, "the checkout of the servers did not move")
	})
	t.Run("after the push", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		broken, healed := false, false
		e.onNow = func(seen savejob.Phase, _ bool) {
			onDisk, found, err := e.store.Load()
			hasCommit := found && err == nil && onDisk.Phase == savejob.PhasePushing && onDisk.Commit != ""
			switch {
			case broken && !healed:
				e.healRecord(t)
				healed = true
			case !broken && (hasCommit || seen == savejob.PhaseApplying):
				e.breakRecord(t)
				broken = true
			}
		}

		rec, err := e.save(e.request(off(), on()))
		require.NoError(t, err, "after the push the save goes on without the record")
		assert.Equal(t, savejob.PhaseDone, rec.Phase)
		assert.True(t, rec.Pushed)
		assert.True(t, e.applied, "the servers get the change")
		require.Len(t, e.newCommits(t), 1)
		e.assertServers(t)
	})
}

func TestTheAnswerOfThePushCannotBeAsked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var away string
	e.onNow = func(savejob.Phase, bool) {
		if away != "" || e.inTheClone(t) == "" {
			return
		}
		// The connection dies right before the push.
		away = e.repo.bare + "-away"
		require.NoError(t, os.Rename(e.repo.bare, away))
	}

	rec, err := e.save(e.request(off(), on()))
	require.Error(t, err, "the save says that it cannot tell")
	assert.Equal(t, savejob.PhasePushing, rec.Phase, "the record stays in pushing")
	assert.False(t, rec.Final(), "the question is asked again later")
	assert.NotEmpty(t, rec.Commit, "the commit of the try is noted")
	assert.False(t, rec.Pushed)

	// The next look asks the branch and finds that the commit never arrived.
	require.NoError(t, os.Rename(away, e.repo.bare))
	got, rerr := e.runner().Recover(t.Context())
	require.NoError(t, rerr)
	assert.Equal(t, savejob.PhaseFailed, got.Phase)
	assert.Contains(t, got.Error, "the job ended before the change was in git")
}

func TestASaveWithoutItsPartsIsRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	req := e.request(off())
	require.NoError(t, e.store.PutRequest(req))
	full := e.runner()
	tests := []struct {
		name string
		cut  func(r *savejob.Runner)
	}{
		{"no clone", func(r *savejob.Runner) { r.Clone = nil }},
		{"no checkout of the servers", func(r *savejob.Runner) { r.Servers = nil }},
		{"no lock", func(r *savejob.Runner) { r.Lock = nil }},
		{"no download", func(r *savejob.Runner) { r.Steps.Download = nil }},
		{"no check", func(r *savejob.Runner) { r.Steps.Check = nil }},
		{"no load", func(r *savejob.Runner) { r.Steps.Load = nil }},
		{"no apply", func(r *savejob.Runner) { r.Steps.Apply = nil }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := full
			tc.cut(&r)
			err := r.Run(e.ctx, req.ID)
			require.Error(t, err, "a save with a part missing does not run")
			assert.Contains(t, err.Error(), "cannot run without")
		})
	}
}

func TestACloneWithADirectoryInTheWay(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	// A hook of an earlier save left a directory where the site has a file.
	path := filepath.Join(e.clone.Dir, "instances/livonia/instance.yaml")
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.MkdirAll(filepath.Join(path, "left over"), 0o750))

	rec, err := e.save(e.request(off(), on()))
	require.NoError(t, err, "the save puts the file of the site in its place")
	assert.Equal(t, savejob.PhaseDone, rec.Phase)
	assert.FileExists(t, path)
	names, derr := e.clone.Dirty(t.Context())
	require.NoError(t, derr)
	assert.Empty(t, names, "the clone keeps nothing of it")
	e.assertServers(t)
}

func TestTheCheckoutOfTheServersIsNotThere(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	require.NoError(t, os.RemoveAll(e.servers.Dir))

	rec, err := e.save(e.request(off(), on()))
	require.Error(t, err)
	assert.Contains(t, rec.Error, "dzo site pull", "the record says what to do")
	assert.NotContains(t, e.called(), "download")
	assert.Empty(t, rec.Commit)
}
