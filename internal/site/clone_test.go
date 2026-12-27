// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMain points HOME at an empty directory: git reads the config of the person
// who runs the tests, and a commit.gpgsign or a hook in it would break them.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "dzo-site-home-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "site tests:", err)
		os.Exit(1)
	}
	for name, value := range map[string]string{
		"HOME":                home,
		"XDG_CONFIG_HOME":     filepath.Join(home, "config"),
		"GIT_CONFIG_NOSYSTEM": "1",
	} {
		if err := os.Setenv(name, value); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "site tests:", err)
			os.Exit(1)
		}
	}
	code := m.Run()
	if err := os.RemoveAll(home); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "site tests:", err)
	}
	os.Exit(code)
}

// remote is a bare repository with a clone to make commits in, so that the tests
// can move the branch of a repository that dzo clones.
type remote struct {
	bare string
	work string
}

// newRemote makes an empty bare repository and a clone of it with an identity.
func newRemote(t *testing.T) *remote {
	t.Helper()
	dir := t.TempDir()
	r := &remote{bare: filepath.Join(dir, "remote.git"), work: filepath.Join(dir, "work")}
	runGit(t, dir, "init", "--bare", "--initial-branch=main", r.bare)
	runGit(t, dir, "init", "--initial-branch=main", r.work)
	runGit(t, r.work, "config", "user.email", "test@example.invalid")
	runGit(t, r.work, "config", "user.name", "Test")
	runGit(t, r.work, "remote", "add", "origin", r.bare)
	return r
}

// write puts a file with its directories into the work clone.
func (r *remote) write(t *testing.T, name, content string) {
	t.Helper()
	full := filepath.Join(r.work, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
}

// link makes a symbolic link in the work clone, with target as its content.
func (r *remote) link(t *testing.T, name, target string) {
	t.Helper()
	full := filepath.Join(r.work, filepath.FromSlash(name))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
	require.NoError(t, os.Symlink(target, full))
}

// commit commits everything in the work clone, pushes main and returns the id.
func (r *remote) commit(t *testing.T, message string) string {
	t.Helper()
	runGit(t, r.work, "add", "-A")
	runGit(t, r.work, "commit", "-q", "-m", message)
	if strings.TrimSpace(runGit(t, r.work, "ls-remote", "--heads", "origin", "refs/heads/main")) != "" {
		runGit(t, r.work, "pull", "-q", "--rebase", "origin", "main")
	}
	runGit(t, r.work, "push", "-q", "origin", "main")
	return r.tip(t, "HEAD")
}

// amend replaces the last commit of the work clone and forces it onto the remote.
func (r *remote) amend(t *testing.T, message string) string {
	t.Helper()
	runGit(t, r.work, "add", "-A")
	runGit(t, r.work, "commit", "-q", "--amend", "-m", message)
	runGit(t, r.work, "push", "-q", "--force", "origin", "main")
	return r.tip(t, "HEAD")
}

// branch makes a branch in the bare repository at the current commit.
func (r *remote) branch(t *testing.T, name string) string {
	t.Helper()
	id := r.tip(t, "HEAD")
	runGit(t, r.work, "update-ref", "refs/heads/"+name, id)
	runGit(t, r.work, "push", "-q", "origin", "refs/heads/"+name+":refs/heads/"+name)
	return id
}

// tag makes a tag in the bare repository.
func (r *remote) tag(t *testing.T, name string) {
	t.Helper()
	runGit(t, r.work, "tag", name)
	runGit(t, r.work, "push", "-q", "origin", "refs/tags/"+name)
}

// hook installs an executable hook in the bare repository.
func (r *remote) hook(t *testing.T, name, script string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.bare, "hooks", name), []byte(script), 0o755))
}

// tip is the id that ref has in the work clone.
func (r *remote) tip(t *testing.T, ref string) string {
	t.Helper()
	return strings.TrimSpace(runGit(t, r.work, "rev-parse", ref))
}

// cloneOf makes a Repo for a fresh clone of r at dir and creates the clone.
func cloneOf(t *testing.T, r *remote, dir string) *Repo {
	t.Helper()
	repo := &Repo{Dir: dir, RemoteURL: r.bare, Branch: "main", Batch: true}
	require.NoError(t, repo.Ensure(t.Context(), false), "Ensure")
	return repo
}

// newCloneDir is a path for a clone, in a temporary directory of its own.
func newCloneDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "clone")
}

// entriesOf is what a directory holds, in order.
func entriesOf(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err, "read %s", dir)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// onlyEntries asserts that dir holds exactly these entries, in this order.
func onlyEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	names := entriesOf(t, dir)
	if len(want) == 0 {
		assert.Empty(t, names, "entries of %s", dir)
		return
	}
	assert.Equal(t, want, names, "entries of %s", dir)
}

// readFile is the content of a file.
func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a test reads its own temporary files
	require.NoError(t, err, "read %s", path)
	return string(b)
}

// dirty is the names Dirty reports, in git's order.
func dirty(t *testing.T, r *Repo) []string {
	t.Helper()
	names, err := r.Dirty(t.Context())
	require.NoError(t, err, "Dirty")
	return names
}

// runGitFails runs git in dir and expects it to fail, as a test does to put a
// checkout into a state that dzo has to recover from.
func runGitFails(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.Error(t, err, "git %s succeeded: %s", strings.Join(args, " "), out)
}

// commitFiles is CommitFiles, with the error checked.
func commitFiles(t *testing.T, r *Repo, paths []string, author, message string) string {
	t.Helper()
	id, err := r.CommitFiles(t.Context(), paths, author, message)
	require.NoError(t, err, "CommitFiles")
	return id
}

func TestEnsureMakesABrokenCloneAnew(t *testing.T) {
	other := newRemote(t)
	other.write(t, "other.yaml", "x: 1\n")
	other.commit(t, "on the other remote")

	rem := newRemote(t)
	rem.write(t, "instances/a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")
	rem.branch(t, "side")

	tests := []struct {
		name    string
		prepare func(t *testing.T, dir string)
	}{
		{"an empty directory", func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(dir, 0o750))
		}},
		{"a .git without HEAD", func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core]\n\trepositoryformatversion = 0\n"), 0o600))
		}},
		{"a leftover lock", func(t *testing.T, dir string) {
			t.Helper()
			clone := cloneOf(t, rem, dir)
			require.NoError(t, clone.SetTo(t.Context(), tip), "SetTo")
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "index.lock"), nil, 0o600))
		}},
		{"another remote", func(t *testing.T, dir string) {
			t.Helper()
			runGit(t, filepath.Dir(dir), "clone", "-q", other.bare, dir)
		}},
		{"another branch", func(t *testing.T, dir string) {
			t.Helper()
			runGit(t, filepath.Dir(dir), "clone", "-q", "--branch", "side", rem.bare, dir)
		}},
		{"a bare clone", func(t *testing.T, dir string) {
			t.Helper()
			bare := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "main", Batch: true}
			require.NoError(t, bare.Ensure(t.Context(), true), "Ensure bare")
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := newCloneDir(t)
			tc.prepare(t, dir)

			cloneOf(t, rem, dir)

			assert.Equal(t, tip, strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD")), "the clone is at the tip")
			assert.Equal(t, "main", strings.TrimSpace(runGit(t, dir, "symbolic-ref", "--short", "HEAD")), "on the branch")
			assert.Equal(t, rem.bare, strings.TrimSpace(runGit(t, dir, "config", "--get", "remote.origin.url")))
			assert.Contains(t, runGit(t, dir, "rev-parse", "--is-bare-repository"), "false")
			assert.Empty(t, strings.TrimSpace(runGit(t, dir, "status", "--porcelain")), "a clean checkout")
			assert.FileExists(t, filepath.Join(dir, "instances/a.yaml"))
			assert.NoFileExists(t, filepath.Join(dir, ".git", "index.lock"), "a lock of the broken clone is gone")
			assert.NoFileExists(t, filepath.Join(dir, "index.lock"))
			onlyEntries(t, filepath.Dir(dir), "clone")
		})
	}
}

func TestEnsureMakesABareClone(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "instances/a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")
	dir := newCloneDir(t)
	r := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "main", Batch: true}

	require.NoError(t, r.Ensure(t.Context(), true), "Ensure bare")
	assert.Contains(t, runGit(t, dir, "rev-parse", "--is-bare-repository"), "true")
	assert.NoDirExists(t, filepath.Join(dir, "instances"))
	content, err := r.File(t.Context(), tip, "instances/a.yaml")
	require.NoError(t, err, "File of a bare clone")
	assert.Equal(t, "a: 1\n", string(content))

	require.NoError(t, r.Ensure(t.Context(), false), "Ensure not bare")
	assert.Contains(t, runGit(t, dir, "rev-parse", "--is-bare-repository"), "false")
	assert.FileExists(t, filepath.Join(dir, "instances/a.yaml"))
}

func TestEnsureRefusesADirectoryItMayNotDelete(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")

	for _, dir := range []string{"", "clone", ".", "/", "clone/../clone"} {
		r := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "main", Batch: true}
		require.Error(t, r.Ensure(t.Context(), false), "Ensure(%q) must refuse", dir)
	}
	r := &Repo{Dir: newCloneDir(t), Branch: "main", Batch: true}
	require.Error(t, r.Ensure(t.Context(), false), "Ensure without a remote must refuse")
}

func TestEnsureAFailedCloneLeavesNothingBehind(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "clone")
	r := &Repo{Dir: dir, RemoteURL: filepath.Join(parent, "gone.git"), Branch: "main", Batch: true}

	require.Error(t, r.Ensure(t.Context(), false), "Ensure of a remote that is not there")
	assert.NoDirExists(t, dir)
	onlyEntries(t, parent)

	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "keep.yaml"), []byte("x: 1\n"), 0o600))
	require.Error(t, r.Ensure(t.Context(), false), "Ensure over a clone that cannot be used")
	onlyEntries(t, parent, "clone")
	assert.FileExists(t, filepath.Join(dir, "keep.yaml"), "a failed clone leaves the directory as it was")
}

func TestSetToThrowsEverythingElseAway(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, ".gitignore", "*.log\n")
	rem.write(t, "instances/a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")

	tests := []struct {
		name    string
		disturb func(t *testing.T, dir string)
	}{
		{"changed, untracked, ignored and a nested repository", func(t *testing.T, dir string) {
			t.Helper()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/a.yaml"), []byte("changed\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.yaml"), []byte("x: 1\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "debug.log"), []byte("ignored\n"), 0o600))
			nested := filepath.Join(dir, "nested")
			require.NoError(t, os.MkdirAll(nested, 0o750))
			runGit(t, nested, "init", "--initial-branch=main", ".")
			runGit(t, nested, "-c", "user.email=x@example.invalid", "-c", "user.name=X", "commit", "--allow-empty", "-m", "inner")
		}},
		{"an interrupted merge", func(t *testing.T, dir string) {
			t.Helper()
			identity := []string{"-c", "user.email=x@example.invalid", "-c", "user.name=X"}
			runGit(t, dir, append(identity, "checkout", "-q", "-b", "side")...)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/a.yaml"), []byte("side\n"), 0o600))
			runGit(t, dir, append(identity, "commit", "-q", "-a", "-m", "side")...)
			runGit(t, dir, append(identity, "checkout", "-q", "main")...)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/a.yaml"), []byte("main\n"), 0o600))
			runGit(t, dir, append(identity, "commit", "-q", "-a", "-m", "main")...)
			runGitFails(t, dir, append(identity, "merge", "side")...)
			assert.FileExists(t, filepath.Join(dir, ".git", "MERGE_HEAD"))
		}},
		{"an interrupted rebase", func(t *testing.T, dir string) {
			t.Helper()
			identity := []string{"-c", "user.email=x@example.invalid", "-c", "user.name=X"}
			runGit(t, dir, append(identity, "checkout", "-q", "-b", "feat")...)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/a.yaml"), []byte("feat\n"), 0o600))
			runGit(t, dir, append(identity, "commit", "-q", "-a", "-m", "feat")...)
			runGit(t, dir, append(identity, "checkout", "-q", "main")...)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/a.yaml"), []byte("main\n"), 0o600))
			runGit(t, dir, append(identity, "commit", "-q", "-a", "-m", "main")...)
			runGit(t, dir, append(identity, "checkout", "-q", "feat")...)
			runGitFails(t, dir, append(identity, "rebase", "main")...)
			assert.DirExists(t, filepath.Join(dir, ".git", "rebase-merge"))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := newCloneDir(t)
			r := cloneOf(t, rem, dir)
			tc.disturb(t, dir)

			require.NoError(t, r.SetTo(t.Context(), tip), "SetTo")

			assert.Empty(t, strings.TrimSpace(runGit(t, dir, "status", "--porcelain")), "no other file is left")
			assert.Equal(t, "a: 1\n", readFile(t, filepath.Join(dir, "instances/a.yaml")))
			assert.Equal(t, tip, strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD")))
			assert.Equal(t, "main", strings.TrimSpace(runGit(t, dir, "symbolic-ref", "--short", "HEAD")))
			assert.NoFileExists(t, filepath.Join(dir, "stray.yaml"))
			assert.NoFileExists(t, filepath.Join(dir, "debug.log"))
			assert.NoFileExists(t, filepath.Join(dir, "nested"))
			onlyEntries(t, dir, ".git", ".gitignore", "instances")
		})
	}
}

func TestSetToRefusesWhatIsNotACommit(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")
	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	for _, commit := range []string{"", "main", "HEAD", "-1", tip + "0", strings.ToUpper(tip)} {
		require.Error(t, r.SetTo(t.Context(), commit), "SetTo(%q) must refuse", commit)
	}
	require.NoError(t, r.SetTo(t.Context(), tip), "SetTo of a full id")
}

func TestCommitFilesTakesOnlyThese(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.write(t, "b.yaml", "b: 1\n")
	rem.write(t, "b1.yaml", "b1: 1\n")
	tip := rem.commit(t, "first")
	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 2\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b.yaml"), []byte("b: 2\n"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "instances"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "instances/new.yaml"), []byte("n: 1\n"), 0o600))
	runGit(t, dir, "add", "--", "b.yaml")

	id := commitFiles(t, r, []string{"a.yaml", "instances/new.yaml"}, "Ann", "change a, add new")
	assert.Len(t, id, 40)
	assert.NotEqual(t, tip, id)

	files := strings.Fields(runGit(t, dir, "show", "--name-only", "--format=", id))
	slices.Sort(files)
	assert.Equal(t, []string{"a.yaml", "instances/new.yaml"}, files, "only the named files are in the commit")
	assert.Equal(t, "a: 2", strings.TrimSpace(runGit(t, dir, "show", id+":a.yaml")))
	assert.Equal(t, []string{"b.yaml"}, dirty(t, r), "the other change is not committed")
	assert.Equal(t, "b: 2", strings.TrimSpace(runGit(t, dir, "show", ":b.yaml")), "the other change is still staged")

	assert.Empty(t, commitFiles(t, r, []string{"a.yaml"}, "Ann", "nothing to do"), "no change gives no commit")

	// A glob in a name is a name, not a pattern that takes the file next to it.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b[1].yaml"), []byte("g: 1\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "b1.yaml"), []byte("b1: 2\n"), 0o600))
	glob := commitFiles(t, r, []string{"b[1].yaml"}, "Ann", "a file with a glob in its name")
	assert.Equal(t, []string{"b[1].yaml"}, strings.Fields(runGit(t, dir, "show", "--name-only", "--format=", glob)))
	assert.Contains(t, dirty(t, r), "b1.yaml", "the file next to it is not committed")

	for _, path := range []string{"../outside.yaml", "/etc/passwd", "", "."} {
		_, err := r.CommitFiles(t.Context(), []string{path}, "Ann", "escape")
		require.Error(t, err, "CommitFiles(%q) must refuse the path", path)
	}
}

func TestCommitNames(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")
	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	tests := []struct {
		name, author, want string
	}{
		{"a name and an address", "Bernd <web@dzo.invalid>", "Bernd"},
		{"only angle brackets", "<>", "dzo web"},
		{"nothing", "", "dzo web"},
		{"only what git drops", " .,; ", "dzo web"},
		{"characters that nobody sees", "An\u0085n\u2028\u200b", "Ann"},
		{"spaces around", "  Ann  ", "Ann"},
		{"line breaks and control characters", "Ann\tX\nY", "AnnXY"},
		{"umlauts and quotes", "Zoë \"quoted\" Ann", "Zoë \"quoted\" Ann"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: "+tc.name+"\n"), 0o600))
			id := commitFiles(t, r, []string{"a.yaml"}, tc.author, "a commit")
			who := strings.Split(strings.TrimSpace(runGit(t, dir, "log", "-1", "--format=%an%x00%ae%x00%cn%x00%ce", id)), "\x00")
			require.Len(t, who, 4)
			assert.Equal(t, tc.want, who[0], "author name")
			assert.Equal(t, "web@dzo.invalid", who[1], "author address")
			assert.Equal(t, "dzo", who[2], "committer name")
			assert.Equal(t, "web@dzo.invalid", who[3], "committer address")
		})
	}
}

func TestTheConfigOfTheUserDoesNotReachTheCommit(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")
	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	// A global config as an owner may have it: signing with a signer that is not there,
	// and hooks that fail.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	hookDir := filepath.Join(home, "hooks")
	require.NoError(t, os.MkdirAll(hookDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "post-checkout"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hookDir, "pre-push"), []byte("#!/bin/sh\nexit 1\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(
		"[log]\n\tshowSignature = true\n[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = /nonexistent-gpg\n[core]\n\thooksPath = "+hookDir+"\n"), 0o600))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 2\n"), 0o600))
	id := commitFiles(t, r, []string{"a.yaml"}, "Ann", "a commit")
	assert.Len(t, id, 40)
	require.NoError(t, r.TryPush(t.Context()), "TryPush must not run the hook")
	require.NoError(t, r.PushCommit(t.Context(), id), "PushCommit must not run the hook")

	// A signed commit, with a verifier that writes something: only the commit is in the list.
	verify := filepath.Join(home, "gpg")
	require.NoError(t, os.WriteFile(verify, []byte("#!/bin/sh\necho 'gpg: a signature' >&2\nexit 1\n"), 0o755))
	raw := runGit(t, dir, "cat-file", "commit", id)
	head, body, _ := strings.Cut(raw, "\n\n")
	signed := filepath.Join(home, "signed")
	require.NoError(t, os.WriteFile(signed, []byte(head+"\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\n"+body), 0o600))
	sid := strings.TrimSpace(runGit(t, dir, "hash-object", "-t", "commit", "-w", signed))
	runGit(t, dir, "config", "gpg.program", verify)
	log, err := r.Log(t.Context(), "", sid, 1)
	require.NoError(t, err, "Log of a signed commit")
	require.Len(t, log, 1)
	assert.Equal(t, sid, log[0].ID)

	require.NoError(t, r.SetTo(t.Context(), tip), "SetTo must not run the hook")
	assert.Equal(t, "a: 1\n", readFile(t, filepath.Join(dir, "a.yaml")))
}

func TestPushOntoANewCommit(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")
	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 2\n"), 0o600))
	first := commitFiles(t, r, []string{"a.yaml"}, "Ann", "first push")
	require.NoError(t, r.TryPush(t.Context()), "TryPush")
	require.NoError(t, r.PushCommit(t.Context(), first), "PushCommit")

	// Somebody else pushes, so our next commit stands on a branch that has moved.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 3\n"), 0o600))
	second := commitFiles(t, r, []string{"a.yaml"}, "Ann", "second push")
	rem.write(t, "b.yaml", "b: 1\n")
	theirs := rem.commit(t, "theirs")
	require.ErrorIs(t, r.PushCommit(t.Context(), second), ErrMoved)
	assert.Equal(t, theirs, strings.TrimSpace(runGit(t, rem.bare, "rev-parse", "main")), "the branch is untouched")

	// A hook that refuses is another error, with the text of the server.
	got, err := r.Fetch(t.Context())
	require.NoError(t, err, "Fetch")
	require.NoError(t, r.SetTo(t.Context(), got), "SetTo")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 4\n"), 0o600))
	third := commitFiles(t, r, []string{"a.yaml"}, "Ann", "third push")
	rem.hook(t, "pre-receive", "#!/bin/sh\necho 'the owner says no' >&2\nexit 1\n")
	err = r.PushCommit(t.Context(), third)
	require.Error(t, err, "PushCommit onto a hook that refuses")
	require.NotErrorIs(t, err, ErrMoved)
	assert.Contains(t, err.Error(), "the owner says no", "the text of the server is in the error")

	// Without the hook the push goes through, and a second push of the same commit is no error.
	require.NoError(t, os.Remove(filepath.Join(rem.bare, "hooks", "pre-receive")))
	require.NoError(t, r.PushCommit(t.Context(), third), "PushCommit")
	require.NoError(t, r.PushCommit(t.Context(), third), "PushCommit of a commit that is there already")
	assert.Equal(t, third, strings.TrimSpace(runGit(t, rem.bare, "rev-parse", "main")))
}

func TestARewrittenHistory(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")
	dir := filepath.Join(t.TempDir(), "site")
	r := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "main"}
	require.NoError(t, r.Clone(t.Context()), "Clone")
	head, err := r.HeadCommit(t.Context())
	require.NoError(t, err, "HeadCommit")

	rem.write(t, "a.yaml", "rewritten\n")
	rewritten := rem.amend(t, "the same work, made anew")
	got, err := r.Fetch(t.Context())
	require.NoError(t, err, "Fetch")
	assert.Equal(t, rewritten, got)

	in, err := r.Contains(t.Context(), head, rewritten)
	require.NoError(t, err, "Contains")
	assert.False(t, in, "the old commit is not in the rewritten history")

	require.ErrorIs(t, r.FastForward(t.Context(), rewritten), ErrSplit)
	assert.Equal(t, "a: 1\n", readFile(t, filepath.Join(dir, "a.yaml")), "no file changed")
	assert.Empty(t, strings.TrimSpace(runGit(t, dir, "status", "--porcelain")), "the checkout was not touched")
	now, err := r.HeadCommit(t.Context())
	require.NoError(t, err, "HeadCommit")
	assert.Equal(t, head, now, "still on the old commit")

	in, err = r.Contains(t.Context(), rewritten, rewritten)
	require.NoError(t, err, "Contains of itself")
	assert.True(t, in, "a commit contains itself")

	unknown := strings.Repeat("0", 40)
	in, err = r.Contains(t.Context(), unknown, rewritten)
	require.NoError(t, err, "Contains of an unknown commit")
	assert.False(t, in, "an unknown commit is in nothing")
	_, err = r.Contains(t.Context(), rewritten, unknown)
	require.Error(t, err, "Contains in an unknown commit")
}

func TestAheadAndDirty(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")
	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	assert.Empty(t, dirty(t, r), "a fresh clone is clean")
	ahead, err := r.Ahead(t.Context(), tip)
	require.NoError(t, err, "Ahead")
	assert.Empty(t, ahead, "a fresh clone is not ahead")

	// Dirty names the files, and takes no lock of git: the index stays as it is.
	index := filepath.Join(dir, ".git", "index")
	before := readFile(t, index)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte("a: 2\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.yaml"), []byte("x: 1\n"), 0o600))
	assert.Equal(t, []string{"a.yaml", "stray.yaml"}, dirty(t, r))
	assert.Equal(t, before, readFile(t, index), "Dirty wrote nothing into .git")

	runGit(t, dir, "mv", "a.yaml", "b.yaml")
	names := dirty(t, r)
	slices.Sort(names)
	assert.Equal(t, []string{"a.yaml", "b.yaml", "stray.yaml"}, names, "a rename names both files")

	// Ahead is what HEAD has that the tip does not, newest first.
	runGit(t, dir, "-c", "user.email=x@example.invalid", "-c", "user.name=X", "add", "-A")
	runGit(t, dir, "-c", "user.email=x@example.invalid", "-c", "user.name=X", "commit", "-q", "-m", "rename")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "c.yaml"), []byte("c: 1\n"), 0o600))
	commitFiles(t, r, []string{"c.yaml"}, "Ann", "add c")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "c.yaml"), []byte("c: 2\n"), 0o600))
	commitFiles(t, r, []string{"c.yaml"}, "Ann", "change c")

	ahead, err = r.Ahead(t.Context(), tip)
	require.NoError(t, err, "Ahead")
	require.Len(t, ahead, 3)
	assert.Equal(t, "change c", ahead[0].Subject)
	assert.Equal(t, "add c", ahead[1].Subject)
	assert.Equal(t, "rename", ahead[2].Subject)
	assert.Equal(t, []string{"c.yaml"}, ahead[1].Files)
	assert.Len(t, ahead[1].ID, 40)

	// A tip that came later than our commits has nothing of ours.
	rem.write(t, "d.yaml", "d: 1\n")
	later := rem.commit(t, "later")
	got, err := r.Fetch(t.Context())
	require.NoError(t, err, "Fetch")
	require.Equal(t, later, got)
	require.NoError(t, r.SetTo(t.Context(), later), "SetTo")
	ahead, err = r.Ahead(t.Context(), later)
	require.NoError(t, err, "Ahead of a tip that is ahead")
	assert.Empty(t, ahead)

	_, err = r.Ahead(t.Context(), strings.Repeat("a", 40))
	require.Error(t, err, "Ahead of a commit that is not there")
}

func TestExport(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "instances/a.yaml", "a: 1\n")
	rem.write(t, "sp ace.yaml", "x: 1\n")
	first := rem.commit(t, "first")
	rem.write(t, "instances/a.yaml", "a: 2\n")
	second := rem.commit(t, "second")

	dir := newCloneDir(t)
	bare := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "main", Batch: true}
	require.NoError(t, bare.Ensure(t.Context(), true), "Ensure bare")

	parent := t.TempDir()
	out := filepath.Join(parent, "site-"+first)
	require.NoError(t, bare.Export(t.Context(), first, out), "Export from a bare clone")
	assert.Equal(t, "a: 1\n", readFile(t, filepath.Join(out, "instances/a.yaml")))
	assert.Equal(t, "x: 1\n", readFile(t, filepath.Join(out, "sp ace.yaml")))
	onlyEntries(t, parent, filepath.Base(out))

	require.NoError(t, os.WriteFile(filepath.Join(out, "marker"), []byte("mine\n"), 0o600))
	require.NoError(t, bare.Export(t.Context(), first, out), "Export into a directory that is there")
	assert.FileExists(t, filepath.Join(out, "marker"), "an export into a directory that is there changes nothing")
	onlyEntries(t, parent, filepath.Base(out))

	out2 := filepath.Join(parent, "site-"+second)
	require.NoError(t, bare.Export(t.Context(), second, out2), "Export of another commit")
	assert.Equal(t, "a: 2\n", readFile(t, filepath.Join(out2, "instances/a.yaml")))

	clone := cloneOf(t, rem, newCloneDir(t))
	out3 := filepath.Join(parent, "site-3")
	require.NoError(t, clone.Export(t.Context(), second, out3), "Export from a clone with a checkout")
	assert.Equal(t, "a: 2\n", readFile(t, filepath.Join(out3, "instances/a.yaml")))

	require.Error(t, bare.Export(t.Context(), strings.Repeat("0", 40), filepath.Join(parent, "broken")), "Export of a commit that is not there")
	assert.NoDirExists(t, filepath.Join(parent, "broken"))
	assert.ElementsMatch(t, []string{"site-3", filepath.Base(out), filepath.Base(out2)}, entriesOf(t, parent), "no leftover of an export")
}

func TestAnOptionLikeName(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "-dash.yaml", "in a file that begins with a dash\n")
	tip := rem.commit(t, "a file that begins with a dash")
	rem.branch(t, "-danger")

	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)

	content, err := r.File(t.Context(), tip, "-dash.yaml")
	require.NoError(t, err, "File of a path that begins with a dash")
	assert.Equal(t, "in a file that begins with a dash\n", string(content))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "-new.yaml"), []byte("n: 1\n"), 0o600))
	id := commitFiles(t, r, []string{"-new.yaml"}, "Ann", "a file that begins with a dash")
	assert.Equal(t, "n: 1", strings.TrimSpace(runGit(t, dir, "show", id+":-new.yaml")))

	dash := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "-danger", Batch: true}
	require.Error(t, dash.Ensure(t.Context(), false), "a branch that begins with a dash is never an option")
	_, err = dash.Fetch(t.Context())
	require.Error(t, err, "Fetch of a branch that begins with a dash")
	require.Error(t, dash.PushCommit(t.Context(), tip), "PushCommit of a branch that begins with a dash")
	assert.Equal(t, "main", strings.TrimSpace(runGit(t, dir, "symbolic-ref", "--short", "HEAD")), "the clone was not touched")
}

func TestFileReadsWhatGitHas(t *testing.T) {
	rem := newRemote(t)
	files := map[string]string{
		"crlf.yaml":       "line\r\nanother\r\n",
		"nul.bin":         "a\x00b",
		"sp ace.yaml":     "spaces\n",
		"ümlaut.yaml":     "umlauts\n",
		"a\nnewline.yaml": "a newline in the name\n",
		"-dash.yaml":      "a dash\n",
		"a[1].yaml":       "a glob in the name\n",
		"a1.yaml":         "a glob would match this\n",
	}
	for name, content := range files {
		rem.write(t, name, content)
	}
	rem.write(t, "data/x.yaml", "x: 1\n")
	rem.link(t, "link.yaml", "crlf.yaml")
	rem.link(t, "instances/livonia", "../data")
	tip := rem.commit(t, "files with a lot of things in their names")

	dir := newCloneDir(t)
	r := &Repo{Dir: dir, RemoteURL: rem.bare, Branch: "main", Batch: true}
	require.NoError(t, r.Ensure(t.Context(), true), "Ensure bare")

	for name, want := range files {
		content, err := r.File(t.Context(), tip, name)
		require.NoError(t, err, "File(%q)", name)
		assert.Equal(t, want, string(content), "File(%q) gives the bytes that git has", name)
	}

	_, err := r.File(t.Context(), tip, "link.yaml")
	require.ErrorIs(t, err, ErrLink, "a file that is a symbolic link")
	_, err = r.File(t.Context(), tip, "instances/livonia/x.yaml")
	require.ErrorIs(t, err, ErrLink, "a directory on the way that is a symbolic link")
	_, err = r.File(t.Context(), tip, "data")
	require.Error(t, err, "a directory")
	require.NotErrorIs(t, err, ErrLink)
	require.NotErrorIs(t, err, fs.ErrNotExist)
	_, err = r.File(t.Context(), tip, "gone.yaml")
	require.ErrorIs(t, err, fs.ErrNotExist, "a file that is not there")
	_, err = r.File(t.Context(), tip, "a[0-9].yaml")
	require.ErrorIs(t, err, fs.ErrNotExist, "a glob in a name is not a pattern")
	_, err = r.File(t.Context(), tip, "../outside.yaml")
	require.Error(t, err, "a path above the tree")

	big := strings.Repeat("x", 4<<20+1)
	rem.write(t, "big.bin", big)
	huge := rem.commit(t, "a file that is too big")
	_, err = r.File(t.Context(), huge, "big.bin")
	require.Error(t, err, "a file of more than 4 MiB")

	clone := cloneOf(t, rem, newCloneDir(t))
	content, err := clone.File(t.Context(), huge, "crlf.yaml")
	require.NoError(t, err, "File from a clone with a checkout")
	assert.Equal(t, files["crlf.yaml"], string(content))
}

func TestFetchTakesTheBranch(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	first := rem.commit(t, "first")
	rem.tag(t, "v1")

	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)
	// A clone whose config asks for tags still gets none from Fetch.
	runGit(t, dir, "config", "remote.origin.tagOpt", "--tags")
	rem.write(t, "b.yaml", "b: 1\n")
	tip := rem.commit(t, "second")

	got, err := r.Fetch(t.Context())
	require.NoError(t, err, "Fetch")
	assert.Equal(t, tip, got)
	assert.Empty(t, strings.TrimSpace(runGit(t, dir, "tag")), "Fetch takes no tags")
	assert.Equal(t, first, strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD")), "Fetch moves nothing but the remote ref")
	assert.NoFileExists(t, filepath.Join(dir, "b.yaml"))

	bare := &Repo{Dir: newCloneDir(t), RemoteURL: rem.bare, Branch: "main", Batch: true}
	require.NoError(t, bare.Ensure(t.Context(), true), "Ensure bare")
	got, err = bare.Fetch(t.Context())
	require.NoError(t, err, "Fetch into a bare clone")
	assert.Equal(t, tip, got)

	// The checkout of the servers, made by the command line, fetches too.
	plain := &Repo{Dir: filepath.Join(t.TempDir(), "site"), RemoteURL: rem.bare, Branch: "main"}
	require.NoError(t, plain.Clone(t.Context()), "Clone")
	got, err = plain.Fetch(t.Context())
	require.NoError(t, err, "Fetch in the checkout of the servers")
	assert.Equal(t, tip, got)
}

func TestFastForward(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")
	r := &Repo{Dir: filepath.Join(t.TempDir(), "site"), RemoteURL: rem.bare, Branch: "main"}
	require.NoError(t, r.Clone(t.Context()), "Clone")

	rem.write(t, "b.yaml", "b: 1\n")
	tip := rem.commit(t, "second")
	got, err := r.Fetch(t.Context())
	require.NoError(t, err, "Fetch")
	require.NoError(t, r.FastForward(t.Context(), got), "FastForward")
	assert.Equal(t, tip, strings.TrimSpace(runGit(t, r.Dir, "rev-parse", "HEAD")))
	assert.Equal(t, "b: 1\n", readFile(t, filepath.Join(r.Dir, "b.yaml")))
	require.NoError(t, r.FastForward(t.Context(), got), "FastForward to where it is already")

	for _, name := range []string{"a.yaml", "b.yaml", "c.yaml", "d.yaml", "e.yaml", "f.yaml"} {
		require.NoError(t, os.WriteFile(filepath.Join(r.Dir, name), []byte("x: 1\n"), 0o600))
	}
	err = r.FastForward(t.Context(), got)
	require.ErrorIs(t, err, ErrDirty)
	for _, name := range []string{"a.yaml", "b.yaml", "c.yaml", "d.yaml", "e.yaml"} {
		assert.Contains(t, err.Error(), name, "the error names the files")
	}
	assert.NotContains(t, err.Error(), "f.yaml", "at most five files are named")
}

func TestLogListsTheCommits(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	base := rem.commit(t, "first")

	author := "Zoë \"quoted\" \x01 Tab"
	subject := "ümlaut \"quoted\" <html> & a\tone-byte \x01 here"
	runGit(t, rem.work, "-c", "user.email=zoe@example.invalid", "-c", "user.name="+author, "commit", "-q", "--allow-empty", "-m", subject+"\n\nand a body")

	runGit(t, rem.work, "checkout", "-q", "-b", "side")
	rem.write(t, "c.yaml", "c: 1\n")
	rem.commit(t, "add c")
	runGit(t, rem.work, "checkout", "-q", "main")
	rem.write(t, "d.yaml", "d: 1\n")
	rem.commit(t, "add d")
	runGit(t, rem.work, "merge", "-q", "--no-ff", "-m", "merge side", "side")
	runGit(t, rem.work, "push", "-q", "origin", "main")
	tip := rem.tip(t, "HEAD")

	dir := newCloneDir(t)
	r := cloneOf(t, rem, dir)
	commits, err := r.Log(t.Context(), "", tip, 0)
	require.NoError(t, err, "Log")
	require.Len(t, commits, 5)

	assert.Equal(t, "merge side", commits[0].Subject, "newest first")
	assert.Equal(t, []string{"c.yaml"}, commits[0].Files, "a merge lists the files against its first parent")
	assert.Equal(t, "add d", commits[1].Subject)
	assert.Equal(t, []string{"d.yaml"}, commits[1].Files)
	assert.Equal(t, "add c", commits[2].Subject)
	assert.Equal(t, author, commits[3].Author, "the author is the name only")
	assert.Equal(t, subject, commits[3].Subject)
	assert.Empty(t, commits[3].Files, "a commit without a change has no file")
	assert.Equal(t, "first", commits[4].Subject)
	assert.Equal(t, []string{"a.yaml"}, commits[4].Files, "the first commit lists its files too")
	for _, c := range commits {
		assert.Len(t, c.ID, 40)
		assert.False(t, c.Time.IsZero(), "every commit has a time")
	}
	assert.False(t, commits[0].Time.Before(commits[4].Time), "the newest commit is first")

	limited, err := r.Log(t.Context(), "", tip, 2)
	require.NoError(t, err, "Log with a limit")
	assert.Len(t, limited, 2)
	assert.Equal(t, "merge side", limited[0].Subject)

	from, err := r.Log(t.Context(), base, tip, 0)
	require.NoError(t, err, "Log from a commit")
	require.Len(t, from, 4)
	assert.Equal(t, subject, from[3].Subject)

	_, err = r.Log(t.Context(), "", "main", 0)
	require.Error(t, err, "Log of what is not a commit")
	_, err = r.Log(t.Context(), "main", tip, 0)
	require.Error(t, err, "Log from what is not a commit")
}

func TestBatchNeverAsks(t *testing.T) {
	t.Setenv("GIT_ASKPASS", "/nonexistent/askpass")
	t.Setenv("SSH_ASKPASS", "/nonexistent/askpass")
	t.Setenv("GIT_SSH", "ssh -o Evil=yes")
	t.Setenv("GIT_SSH_COMMAND", "ssh -o Mine=yes")
	t.Setenv("GIT_DIR", "/nonexistent/gitdir")
	t.Setenv("GIT_WORK_TREE", "/nonexistent/tree")
	t.Setenv("GIT_INDEX_FILE", "/nonexistent/index")
	t.Setenv("GIT_CEILING_DIRECTORIES", "/nonexistent")

	r := &Repo{Batch: true}
	env := r.env()
	assert.Contains(t, env, "GIT_TERMINAL_PROMPT=0")
	assert.Contains(t, env, "LC_ALL=C")
	assert.NotContains(t, env, "GIT_SSH_COMMAND=ssh -o Mine=yes", "the options come with the command")
	assert.Contains(t, env, "GIT_SSH_COMMAND=ssh -o Mine=yes -o BatchMode=yes -o ConnectTimeout=10")
	for _, e := range env {
		for _, name := range []string{"GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_SSH=", "GIT_DIR=", "GIT_WORK_TREE=", "GIT_INDEX_FILE=", "GIT_CEILING_DIRECTORIES="} {
			assert.False(t, strings.HasPrefix(e, name), "%s of the caller reached git", name)
		}
	}

	keyed := &Repo{Batch: true, DeployKeyPath: "/tmp/key"}
	var ssh string
	for _, e := range keyed.env() {
		if v, ok := strings.CutPrefix(e, "GIT_SSH_COMMAND="); ok {
			ssh = v
		}
	}
	assert.Equal(t, "ssh -i '/tmp/key' -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new -o BatchMode=yes -o ConnectTimeout=10", ssh)

	plain := &Repo{}
	assert.Equal(t, os.Environ(), plain.env(), "without Batch the environment stays as it is")
}

func TestAPasswordNeverShowsInAnError(t *testing.T) {
	const url = "https://web:s3cret@127.0.0.1:1/site.git"
	plain := &Repo{Dir: filepath.Join(t.TempDir(), "site"), RemoteURL: url, Branch: "main"}

	refused := plain.Ensure(t.Context(), false)
	require.Error(t, refused, "Ensure of a remote that is not there")
	cloneErr := plain.Clone(t.Context())
	require.Error(t, cloneErr, "Clone of a remote that is not there")

	clone := &Repo{Dir: filepath.Join(t.TempDir(), "clone"), RemoteURL: url, Branch: "main", Batch: true}
	ensureErr := clone.Ensure(t.Context(), false)
	_, fetchErr := clone.Fetch(t.Context())
	for _, e := range []error{
		refused,
		cloneErr,
		ensureErr,
		fetchErr,
		clone.TryPush(t.Context()),
		clone.PushCommit(t.Context(), strings.Repeat("0", 40)),
	} {
		require.Error(t, e, "every call of an unreachable remote fails")
		assert.NotContains(t, e.Error(), "s3cret", "the password is in the error: %v", e)
		assert.NotContains(t, e.Error(), "web:", "the user is in the error: %v", e)
	}
	assert.Contains(t, refused.Error(), "https://127.0.0.1:1/site.git", "the error names the repository")
}

func TestACancelledContextEndsTheCall(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")
	r := cloneOf(t, rem, newCloneDir(t))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	_, err := r.Fetch(ctx)
	require.Error(t, err, "Fetch with a cancelled context")
	require.Error(t, r.SetTo(ctx, strings.Repeat("0", 40)), "SetTo with a cancelled context")
	assert.Less(t, time.Since(start), 10*time.Second, "a cancelled context ends the call")
}

// A child of git that lives on, as the shared connection of ssh does, holds the output of
// git. The call that went through still counts as one.
func TestAChildThatHoldsTheOutputIsNoFailure(t *testing.T) {
	t.Parallel()

	r := &Repo{Dir: t.TempDir(), Batch: true}
	out, err := r.output(t.Context(), r.Dir, "-c", "alias.x=!sleep 7 & echo ok", "x")
	require.NoError(t, err)
	assert.Equal(t, "ok\n", string(out))
}

// A directory without a repository of its own, inside the checkout of another one: git
// would find that one, and Ensure must not take it for the clone.
func TestEnsureInsideAnotherCheckout(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	rem.commit(t, "first")
	outer := newCloneDir(t)
	cloneOf(t, rem, outer)

	r := &Repo{Dir: filepath.Join(outer, "cache", "save"), RemoteURL: rem.bare, Branch: "main", Batch: true}
	require.NoError(t, os.MkdirAll(r.Dir, 0o750))
	require.NoError(t, r.Ensure(t.Context(), false), "Ensure")
	assert.DirExists(t, filepath.Join(r.Dir, ".git"))
	assert.FileExists(t, filepath.Join(r.Dir, "a.yaml"))
}

// Two exports of one commit at the same time: both succeed.
func TestTwoExportsAtOnce(t *testing.T) {
	rem := newRemote(t)
	rem.write(t, "a.yaml", "a: 1\n")
	tip := rem.commit(t, "first")
	r := cloneOf(t, rem, newCloneDir(t))
	dir := filepath.Join(t.TempDir(), "tree-"+tip)

	errs := make(chan error)
	for range 4 {
		go func() { errs <- r.Export(t.Context(), tip, dir) }()
	}
	for range 4 {
		require.NoError(t, <-errs)
	}
	assert.Equal(t, "a: 1\n", readFile(t, filepath.Join(dir, "a.yaml")))
	onlyEntries(t, filepath.Dir(dir), "tree-"+tip)
}

// TestReadFileReadsTheSiteOnDisk requires the files of a site directory as the servers have
// them: no link, no directory, no file that is larger than a page reads, and nothing outside
// of the directory.
func TestReadFileReadsTheSiteOnDisk(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(t, os.WriteFile(full, []byte(content), 0o600))
	}
	write("instances/alpha/instance.yaml", "name: alpha\n")
	write("site.yaml", "image: img\n")
	write("big.bin", strings.Repeat("x", 4<<20+1))
	require.NoError(t, os.Symlink("site.yaml", filepath.Join(dir, "link.yaml")))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "data"), 0o750))
	require.NoError(t, os.Symlink("../data", filepath.Join(dir, "instances/linked")))
	// A link that leaves the directory.
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret.yaml"), []byte("secret\n"), 0o600))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.yaml"), filepath.Join(dir, "away.yaml")))

	got, err := ReadFile(dir, "instances/alpha/instance.yaml")
	require.NoError(t, err)
	assert.Equal(t, "name: alpha\n", string(got))

	_, err = ReadFile(dir, "link.yaml")
	require.ErrorIs(t, err, ErrLink, "a file that is a symbolic link")
	_, err = ReadFile(dir, "away.yaml")
	require.ErrorIs(t, err, ErrLink, "a link that leaves the directory")
	_, err = ReadFile(dir, "instances/linked/instance.yaml")
	require.ErrorIs(t, err, ErrLink, "a directory on the way that is a symbolic link")
	_, err = ReadFile(dir, "gone.yaml")
	require.ErrorIs(t, err, fs.ErrNotExist, "a file that is not there")
	_, err = ReadFile(dir, "instances")
	require.Error(t, err, "a directory")
	_, err = ReadFile(dir, "big.bin")
	require.Error(t, err, "a file of more than 4 MiB")
	require.NotErrorIs(t, err, ErrLink)
	_, err = ReadFile(dir, "../outside.yaml")
	require.Error(t, err, "a path above the directory")
}
