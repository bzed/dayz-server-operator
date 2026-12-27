// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const (
	// maxFile is the largest file File hands out. An edit in the web interface
	// never needs more.
	maxFile = 4 << 20
	// gitWait is how long git may hold its output open after the context ended.
	// An ssh child of git can hold it.
	gitWait = 5 * time.Second
	// noHooks is the git setting that keeps the hooks of the user out of a clone of dzo.
	noHooks = "core.hooksPath=/dev/null"
)

// Commit is one commit of the repository, as the web interface shows it.
type Commit struct {
	ID      string    `json:"id"`
	Author  string    `json:"author"` // the name only, without the address
	Subject string    `json:"subject"`
	Time    time.Time `json:"time,omitzero"`
	Files   []string  `json:"files,omitempty"` // against the first parent
}

// ErrMoved is returned by PushCommit when the branch has commits that this clone
// does not have: a push would rewrite them, so the caller fetches and tries again.
var ErrMoved = errors.New("site: somebody pushed to the branch in the meantime, fetch and try again")

// ErrSplit is returned by FastForward when the checkout and the branch have parted:
// only git by hand helps.
var ErrSplit = errors.New("site: the checkout and the branch have parted, only git by hand helps")

// gitOpts are the options of every git call of dzo: a connection that died must fail
// instead of hanging, and git must leave no background process behind.
var gitOpts = []string{
	"-c", "http.lowSpeedLimit=1000",
	"-c", "http.lowSpeedTime=30",
	"-c", "gc.autoDetach=false",
	"-c", "maintenance.autoDetach=false",
}

// userinfo is a user and a password in the URL of a remote, as git writes it into
// its errors.
var userinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^/\s]*@`)

// redact removes the user and the password of every URL in s.
func redact(s string) string {
	return userinfo.ReplaceAllString(s, "$1")
}

// result is what a git call wrote and how it ended.
type result struct {
	stdout, stderr []byte
	code           int
}

// failure is the error of a git call that ended with a code other than 0. A user and
// a password of a URL in it are removed.
func failure(args []string, res result) error {
	text := strings.TrimSpace(string(res.stderr))
	if text == "" {
		text = strings.TrimSpace(string(res.stdout))
	}
	return errors.New(redact(fmt.Sprintf("site: git %s: exit %d: %s", strings.Join(args, " "), res.code, text)))
}

// call runs git with dir as its working directory and returns what it wrote, also
// when it failed. An error comes back only when git could not run at all.
func (r *Repo) call(ctx context.Context, dir string, env []string, stdin []byte, args ...string) (result, error) {
	cmd := exec.CommandContext(ctx, "git", append(append([]string{}, gitOpts...), args...)...) //nolint:gosec // fixed git subcommands with operator-configured values, never a shell
	cmd.Dir = dir
	cmd.Env = append(r.env(), env...)
	// git is killed with the context, but a child of it may hold the output.
	cmd.WaitDelay = gitWait
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	err := cmd.Run()
	res := result{stdout: out.Bytes(), stderr: errOut.Bytes()}
	if err == nil {
		return res, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return res, fmt.Errorf("site: git %s: %w", redact(strings.Join(args, " ")), ctxErr)
	}
	if errors.Is(err, exec.ErrWaitDelay) {
		// git ended well, and only a child that lives on (the shared connection of ssh) held
		// its output.
		return res, nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return res, fmt.Errorf("site: git %s: %w", redact(strings.Join(args, " ")), err)
	}
	res.code = exit.ExitCode()
	return res, nil
}

// ask is the standard output of a git call, and an error with its standard error when
// it failed.
func (r *Repo) ask(ctx context.Context, dir string, env []string, stdin []byte, args ...string) ([]byte, error) {
	res, err := r.call(ctx, dir, env, stdin, args...)
	if err != nil {
		return nil, err
	}
	if res.code != 0 {
		return res.stdout, failure(args, res)
	}
	return res.stdout, nil
}

// output is ask for a call that needs neither an environment of its own nor input.
func (r *Repo) output(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return r.ask(ctx, dir, nil, nil, args...)
}

// branchRef is the full name of the branch, and refuses a name that git could read as
// an option.
func (r *Repo) branchRef() (string, error) {
	if r.Branch == "" || strings.HasPrefix(r.Branch, "-") {
		return "", fmt.Errorf("site: %q is not a branch of the repository", r.Branch)
	}
	return "refs/heads/" + r.Branch, nil
}

// checkCommit refuses anything but a full id: a branch name or an option of git never
// reaches git as a commit.
func checkCommit(id string) error {
	if (len(id) != 40 && len(id) != 64) || strings.Trim(id, "0123456789abcdef") != "" {
		return fmt.Errorf("site: %q is not a commit id", id)
	}
	return nil
}

// checkPath refuses a path that could leave the tree.
func checkPath(p string) error {
	if p == "" || filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return fmt.Errorf("site: %q is not a path in the repository", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("site: %q is not a path in the repository", p)
		}
	}
	return nil
}

// ownDir refuses a directory that dzo may not delete, because Ensure and Export
// write it.
func ownDir(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) == "/" {
		return fmt.Errorf("site: %q is not a directory of its own", dir)
	}
	return nil
}

// hasCommit reports whether the clone has commit in its history.
func (r *Repo) hasCommit(ctx context.Context, commit string) bool {
	res, err := r.call(ctx, r.Dir, nil, nil, "cat-file", "-e", commit+"^{commit}")
	return err == nil && res.code == 0
}

// Ensure makes sure that Dir holds a clone of the remote branch, bare or with a
// checkout as asked, and clones it anew when it is missing or in any other state: it
// deletes Dir for that. The clone is made in a sibling directory and renamed into
// place, so that a clone that broke off never looks like a good one.
func (r *Repo) Ensure(ctx context.Context, bare bool) error {
	if _, err := r.branchRef(); err != nil {
		return err
	}
	if r.RemoteURL == "" {
		return errors.New("site: remote URL is not configured")
	}
	if err := ownDir(r.Dir); err != nil {
		return err
	}
	if r.goodClone(ctx, bare) {
		return nil
	}
	parent := filepath.Dir(r.Dir)
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return fmt.Errorf("site: %w", err)
	}
	prefix := "." + filepath.Base(r.Dir) + "-clone-"
	dropSiblings(parent, prefix)
	tmp, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return fmt.Errorf("site: %w", err)
	}
	args := []string{"clone", "--branch", r.Branch, "--single-branch", "--no-tags"}
	if bare {
		args = append(args, "--bare")
	}
	args = append(args, "--", r.RemoteURL, tmp)
	// git runs in the parent, so a path in the URL is relative to the cache of dzo
	// and not to the directory that dzo was started in.
	if _, err := r.output(ctx, parent, args...); err != nil {
		_ = os.RemoveAll(tmp) // a clone that broke off leaves nothing behind
		return err
	}
	if err := os.RemoveAll(r.Dir); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("site: %w", err)
	}
	if err := os.Rename(tmp, r.Dir); err != nil {
		_ = os.RemoveAll(tmp)
		return fmt.Errorf("site: %w", err)
	}
	return nil
}

// goodClone reports whether Dir holds a clone of the remote branch in the state that
// Ensure wants.
func (r *Repo) goodClone(ctx context.Context, bare bool) bool {
	if _, err := os.Stat(r.Dir); err != nil {
		return false
	}
	out, err := r.output(ctx, r.Dir, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return false
	}
	gitDir, own := strings.TrimSpace(string(out)), r.Dir
	if !bare {
		own = filepath.Join(r.Dir, ".git")
	}
	if !sameDir(gitDir, own) {
		return false // git found a repository around Dir
	}
	for _, name := range dirEntries(gitDir) {
		if strings.HasSuffix(name, ".lock") {
			return false
		}
	}
	if out, err = r.output(ctx, r.Dir, "rev-parse", "--is-bare-repository"); err != nil || strings.TrimSpace(string(out)) != strconv.FormatBool(bare) {
		return false
	}
	if out, err = r.output(ctx, r.Dir, "config", "--get", "remote.origin.url"); err != nil || strings.TrimSuffix(string(out), "\n") != r.RemoteURL {
		return false
	}
	out, err = r.output(ctx, r.Dir, "symbolic-ref", "--short", "HEAD")
	return err == nil && strings.TrimSpace(string(out)) == r.Branch
}

// sameDir reports whether two paths are the same directory.
func sameDir(a, b string) bool {
	ai, aErr := os.Stat(a)
	bi, bErr := os.Stat(b)
	return aErr == nil && bErr == nil && os.SameFile(ai, bi)
}

// dirEntries is what a directory holds, and nothing for a directory that is not there.
func dirEntries(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// dropSiblings deletes what an earlier try of Ensure left behind.
func dropSiblings(parent, prefix string) {
	for _, name := range dirEntries(parent) {
		if strings.HasPrefix(name, prefix) {
			_ = os.RemoveAll(filepath.Join(parent, name)) // an old try of ours, below the cache of dzo
		}
	}
}

// Fetch brings the branch of the remote into refs/remotes/origin/<branch> and returns
// the id that it points at. It moves nothing else, also not in a checkout.
func (r *Repo) Fetch(ctx context.Context) (string, error) {
	ref, err := r.branchRef()
	if err != nil {
		return "", err
	}
	tracked := "refs/remotes/origin/" + r.Branch
	if _, err := r.output(ctx, r.Dir, "fetch", "--no-tags", "origin", "+"+ref+":"+tracked); err != nil {
		return "", err
	}
	out, err := r.output(ctx, r.Dir, "rev-parse", "--verify", tracked)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// SetTo puts the clone on commit, on the branch, and throws away every file that the
// commit does not have, ignored ones included. The hooks of the owner do not run.
func (r *Repo) SetTo(ctx context.Context, commit string) error {
	if err := checkCommit(commit); err != nil {
		return err
	}
	if _, err := r.branchRef(); err != nil {
		return err
	}
	if _, err := r.output(ctx, r.Dir, "-c", noHooks, "checkout", "-f", "-B", r.Branch, commit); err != nil {
		return err
	}
	_, err := r.output(ctx, r.Dir, "clean", "-ffdxq")
	return err
}

// ReadFile is path below dir as the files of a site on disk have them: what the servers
// run, also in a directory that is no clone of the branch. It reads through an os.Root, so
// that no name and no link reaches out of dir, and it hands out only a regular file of the
// size that File does. A symbolic link is ErrLink, as it is in a commit, and a file that
// the directory does not have is fs.ErrNotExist.
func ReadFile(dir, path string) ([]byte, error) {
	if err := checkPath(path); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("site: %w", err)
	}
	defer func() { _ = root.Close() }()
	parts := strings.Split(path, "/")
	for i := range parts {
		at := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(at)
		if err != nil {
			return nil, fmt.Errorf("site: %s: %w", at, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("site: %s: %w", at, ErrLink)
		}
		if i < len(parts)-1 {
			if !info.IsDir() {
				return nil, fmt.Errorf("site: %s is not a directory", at)
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("site: %s is not a file", at)
		}
		if info.Size() > maxFile {
			return nil, fmt.Errorf("site: %s is %d bytes, more than the %d bytes that dzo reads", at, info.Size(), maxFile)
		}
		b, err := root.ReadFile(at)
		if err != nil {
			return nil, fmt.Errorf("site: %s: %w", at, err)
		}
		return b, nil
	}
	return nil, fmt.Errorf("site: %s: %w", path, fs.ErrNotExist)
}

// File is the content of path in commit, as git has it. It is fs.ErrNotExist for a
// file that the commit does not have, and ErrLink for a symbolic link anywhere on the
// path: an edit in the web interface writes the file itself, never what a link points
// at.
func (r *Repo) File(ctx context.Context, commit, path string) ([]byte, error) {
	if err := checkCommit(commit); err != nil {
		return nil, err
	}
	if err := checkPath(path); err != nil {
		return nil, err
	}
	parts := strings.Split(path, "/")
	at := ""
	for i, part := range parts {
		if at == "" {
			at = part
		} else {
			at += "/" + part
		}
		id, mode, size, err := r.treeEntry(ctx, commit, at)
		if err != nil {
			return nil, err
		}
		if mode == "120000" {
			return nil, fmt.Errorf("site: %s in %s: %w", at, commit, ErrLink)
		}
		if i < len(parts)-1 {
			if mode != "040000" {
				return nil, fmt.Errorf("site: %s is not a directory in %s", at, commit)
			}
			continue
		}
		if mode == "040000" {
			return nil, fmt.Errorf("site: %s is a directory in %s", at, commit)
		}
		if mode != "100644" && mode != "100755" {
			return nil, fmt.Errorf("site: %s is not a file in %s", at, commit)
		}
		if size > maxFile {
			return nil, fmt.Errorf("site: %s in %s is %d bytes, more than the %d bytes that dzo reads", at, commit, size, maxFile)
		}
		return r.output(ctx, r.Dir, "cat-file", "blob", id)
	}
	return nil, fmt.Errorf("site: %s in %s: %w", path, commit, fs.ErrNotExist)
}

// treeEntry is the id, the mode and the size of one path of a commit. The size is -1
// for a directory.
func (r *Repo) treeEntry(ctx context.Context, commit, at string) (id, mode string, size int64, err error) {
	out, err := r.output(ctx, r.Dir, "--literal-pathspecs", "ls-tree", "-l", "-z", commit, "--", at)
	if err != nil {
		return "", "", 0, err
	}
	entries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(entries) != 1 || entries[0] == "" {
		return "", "", 0, fmt.Errorf("site: %s in %s: %w", at, commit, fs.ErrNotExist)
	}
	meta, _, ok := strings.Cut(entries[0], "\t")
	if !ok {
		return "", "", 0, fmt.Errorf("site: git ls-tree: cannot read %q", entries[0])
	}
	fields := strings.Fields(meta)
	if len(fields) != 4 {
		return "", "", 0, fmt.Errorf("site: git ls-tree: cannot read %q", meta)
	}
	size = -1
	if n, convErr := strconv.ParseInt(fields[3], 10, 64); convErr == nil {
		size = n
	}
	return fields[2], fields[0], size, nil
}

// Export writes the files of commit into dir, from a bare clone too. An export into a
// directory that is there already does nothing, and no error: its name carries the
// commit.
func (r *Repo) Export(ctx context.Context, commit, dir string) error {
	if err := checkCommit(commit); err != nil {
		return err
	}
	if err := ownDir(dir); err != nil {
		return err
	}
	switch _, err := os.Stat(dir); {
	case err == nil:
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("site: %w", err)
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return fmt.Errorf("site: %w", err)
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dir)+"-export-")
	if err != nil {
		return fmt.Errorf("site: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }() // nothing after the rename: tmp is gone then
	index, err := os.CreateTemp(parent, "."+filepath.Base(dir)+"-index-")
	if err != nil {
		return fmt.Errorf("site: %w", err)
	}
	name := index.Name()
	if err := index.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("site: %w", err)
	}
	_ = os.Remove(name) // git writes the index anew, below the parent of dir
	defer func() { _ = os.Remove(name) }()
	env := []string{"GIT_INDEX_FILE=" + name}
	if _, err := r.ask(ctx, r.Dir, env, nil, "read-tree", commit); err != nil {
		return err
	}
	if _, err := r.ask(ctx, r.Dir, env, nil, "--work-tree="+tmp, "checkout-index", "-a", "-f", "--prefix="+tmp+string(os.PathSeparator)); err != nil {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		if errors.Is(err, fs.ErrExist) || errors.Is(err, syscall.ENOTEMPTY) {
			return nil // another export of the same commit was faster
		}
		return fmt.Errorf("site: %w", err)
	}
	return nil
}

// Log lists the commits from from, or from the first one, up to to, newest first, with
// the files of each commit against its first parent.
func (r *Repo) Log(ctx context.Context, from, to string, limit int) ([]Commit, error) {
	if err := checkCommit(to); err != nil {
		return nil, err
	}
	span := to
	if from != "" {
		if err := checkCommit(from); err != nil {
			return nil, err
		}
		span = from + ".." + to
	}
	// The id, the time and the parents cannot hold the separator, and the subject is
	// the last field, which takes the rest of the line.
	args := []string{"log", "-z", "--no-show-signature", "--no-renames", "--format=%H\x1f%at\x1f%P\x1f%an\x1f%s"}
	if limit > 0 {
		args = append(args, "--max-count="+strconv.Itoa(limit))
	}
	args = append(args, span)
	out, err := r.output(ctx, r.Dir, args...)
	if err != nil {
		return nil, err
	}
	entries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(entries) == 1 && entries[0] == "" {
		return nil, nil
	}
	commits := make([]Commit, 0, len(entries))
	for _, entry := range entries {
		fields := strings.SplitN(entry, "\x1f", 5)
		if len(fields) != 5 {
			return nil, fmt.Errorf("site: git log: cannot read %q", entry)
		}
		when, convErr := strconv.ParseInt(fields[1], 10, 64)
		if convErr != nil {
			return nil, fmt.Errorf("site: git log: cannot read the time of %s: %w", fields[0], convErr)
		}
		files, filesErr := r.filesOf(ctx, fields[0], fields[2])
		if filesErr != nil {
			return nil, filesErr
		}
		commits = append(commits, Commit{
			ID:      fields[0],
			Author:  fields[3],
			Subject: fields[4],
			Time:    time.Unix(when, 0).UTC(),
			Files:   files,
		})
	}
	return commits, nil
}

// filesOf is the files that a commit changed against its first parent.
func (r *Repo) filesOf(ctx context.Context, commit, parents string) ([]string, error) {
	args := []string{"diff-tree", "-r", "--no-renames", "--name-only", "-z", "--no-commit-id"}
	first, rest, _ := strings.Cut(parents, " ")
	switch {
	case first == "":
		args = append(args, "--root")
	case rest != "":
		args = append(args, first) // a merge: against its first parent
	}
	args = append(args, commit)
	out, err := r.output(ctx, r.Dir, args...)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// Contains reports whether commit is in the history of in. An unknown commit is in
// nothing, and an unknown in is an error: the caller forgot to fetch.
func (r *Repo) Contains(ctx context.Context, commit, in string) (bool, error) {
	if err := checkCommit(commit); err != nil {
		return false, err
	}
	if err := checkCommit(in); err != nil {
		return false, err
	}
	if !r.hasCommit(ctx, commit) {
		return false, nil
	}
	args := []string{"merge-base", "--is-ancestor", commit, in}
	res, err := r.call(ctx, r.Dir, nil, nil, args...)
	if err != nil {
		return false, err
	}
	switch res.code {
	case 0:
		return true, nil
	case 1:
		return false, nil
	}
	return false, failure(args, res)
}

// CommitFiles commits the changes of these paths, and only of these, under author.
// Changed or staged files outside of paths stay out. It returns "" when the paths hold
// no change.
func (r *Repo) CommitFiles(ctx context.Context, paths []string, author, message string) (string, error) {
	if len(paths) == 0 {
		return "", errors.New("site: no file to commit")
	}
	for _, path := range paths {
		if err := checkPath(path); err != nil {
			return "", err
		}
	}
	quiet := []string{"-c", noHooks, "-c", "commit.gpgsign=false"}
	stage := append(append([]string{}, quiet...), "--literal-pathspecs", "add", "--")
	stage = append(stage, paths...)
	if _, err := r.output(ctx, r.Dir, stage...); err != nil {
		return "", err
	}
	staged, err := r.output(ctx, r.Dir, append([]string{"--literal-pathspecs", "diff", "--cached", "--name-only", "-z", "--"}, paths...)...)
	if err != nil {
		return "", err
	}
	if len(staged) == 0 {
		return "", nil
	}
	// The identity of the caller of dzo is not necessarily there, and the commit is
	// made in the name of the person who edited in the web interface.
	env := []string{
		"GIT_AUTHOR_NAME=" + authorName(author),
		"GIT_AUTHOR_EMAIL=web@dzo.invalid",
		"GIT_COMMITTER_NAME=dzo",
		"GIT_COMMITTER_EMAIL=web@dzo.invalid",
	}
	commit := append(append([]string{}, quiet...), "--literal-pathspecs", "commit", "--no-verify", "--cleanup=whitespace", "-F", "-", "--only", "--")
	commit = append(commit, paths...)
	if _, err := r.ask(ctx, r.Dir, env, []byte(message), commit...); err != nil {
		return "", err
	}
	out, err := r.output(ctx, r.Dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// authorName is the display name of a commit: an address in angle brackets is not part
// of it, and the characters that git would read as one, a line break or a character
// that nobody sees are dropped. A name that says nothing is "dzo web".
func authorName(author string) string {
	name, _, _ := strings.Cut(author, "<")
	name = strings.Map(func(c rune) rune {
		if c == '<' || c == '>' || !unicode.IsPrint(c) {
			return -1
		}
		return c
	}, name)
	// git refuses a name of nothing but these characters.
	if name = strings.TrimSpace(name); strings.Trim(name, " .,:;\"\\'") == "" {
		return "dzo web"
	}
	return name
}

// TryPush checks whether a push of the branch would go through, without pushing.
func (r *Repo) TryPush(ctx context.Context) error {
	ref, err := r.branchRef()
	if err != nil {
		return err
	}
	args := []string{"-c", noHooks, "push", "--dry-run", "--porcelain", "origin", ref + ":" + ref}
	res, err := r.call(ctx, r.Dir, nil, nil, args...)
	if err != nil {
		return err
	}
	if res.code == 0 {
		return nil
	}
	return pushed(args, res)
}

// PushCommit pushes commit onto the branch. It is ErrMoved when the branch has commits
// that the commit does not have, and the error of the server when a rule there refuses
// the push.
func (r *Repo) PushCommit(ctx context.Context, commit string) error {
	if err := checkCommit(commit); err != nil {
		return err
	}
	ref, err := r.branchRef()
	if err != nil {
		return err
	}
	args := []string{"-c", noHooks, "push", "--porcelain", "origin", commit + ":" + ref}
	res, err := r.call(ctx, r.Dir, nil, nil, args...)
	if err != nil {
		return err
	}
	if res.code == 0 {
		return nil
	}
	return pushed(args, res)
}

// pushed is the error of a push that failed: ErrMoved for a branch that has moved, and
// the text of the server for anything else.
func pushed(args []string, res result) error {
	if movedStatus(res.stdout) {
		return ErrMoved
	}
	return failure(args, res)
}

// movedStatus reports whether the table of a porcelain push says that the branch has
// moved, rather than that the server refused the push. The table is stable text, so it
// needs no translation.
func movedStatus(table []byte) bool {
	for _, line := range strings.Split(string(table), "\n") {
		if !strings.HasPrefix(line, "!") {
			continue
		}
		if strings.Contains(line, "[rejected]") {
			return true
		}
		if strings.Contains(line, "[remote rejected]") && (strings.Contains(line, "failed to lock") || strings.Contains(line, "cannot lock ref")) {
			return true
		}
	}
	return false
}

// Dirty is the files of the checkout that were changed, staged, unstaged or untracked,
// and for a rename both names. It takes no lock of git, so that it never blocks a git
// command of the owner.
func (r *Repo) Dirty(ctx context.Context) ([]string, error) {
	out, err := r.output(ctx, r.Dir, "--no-optional-locks", "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	entries := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	names := make([]string, 0, len(entries))
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		if len(entry) < 4 {
			return nil, fmt.Errorf("site: git status: cannot read %q", entry)
		}
		names = append(names, entry[3:])
		if strings.ContainsAny(entry[:2], "RC") {
			i++ // a rename or a copy names the file it came from next
			if i < len(entries) {
				names = append(names, entries[i])
			}
		}
	}
	return names, nil
}

// Ahead is the commits of the checkout that tip does not have, newest first.
func (r *Repo) Ahead(ctx context.Context, tip string) ([]Commit, error) {
	if err := checkCommit(tip); err != nil {
		return nil, err
	}
	if !r.hasCommit(ctx, tip) {
		return nil, fmt.Errorf("site: the clone does not have %s, fetch first", tip)
	}
	out, err := r.output(ctx, r.Dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return nil, err
	}
	return r.Log(ctx, tip, strings.TrimSpace(string(out)), 0)
}

// FastForward moves the checkout onto commit, and only when that is a fast-forward: the
// checkout has no change of its own and its commit is in the history of commit.
func (r *Repo) FastForward(ctx context.Context, commit string) error {
	if err := checkCommit(commit); err != nil {
		return err
	}
	names, err := r.Dirty(ctx)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		return fmt.Errorf("site: %s in the checkout: %w", namesInList(names), ErrDirty)
	}
	out, err := r.output(ctx, r.Dir, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return err
	}
	head := strings.TrimSpace(string(out))
	in, err := r.Contains(ctx, commit, head)
	if err != nil {
		return err
	}
	if in {
		return nil
	}
	if in, err = r.Contains(ctx, head, commit); err != nil {
		return err
	} else if !in {
		return ErrSplit
	}
	_, err = r.output(ctx, r.Dir, "merge", "--ff-only", commit)
	return err
}

// namesInList lists at most five names, sorted, as a text for a person.
func namesInList(names []string) string {
	const most = 5
	listed := append([]string{}, names...)
	slices.Sort(listed)
	if len(listed) > most {
		return fmt.Sprintf("%s and %d more", strings.Join(listed[:most], ", "), len(listed)-most)
	}
	return strings.Join(listed, ", ")
}
