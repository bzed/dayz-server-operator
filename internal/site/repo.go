// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Repo is a checkout of the site config repo (D16): remote URL and branch
// are configurable, and pull/commit/push behaviour is configurable per
// deployment. It shells out to the system `git` binary rather than
// vendoring a Go git implementation (lazy engineering, D35): git is
// already a hard package dependency (debian/control) and every operation
// here is a plain, well-documented git command.
type Repo struct {
	Dir       string
	RemoteURL string
	Branch    string
	// Batch makes git and ssh never ask for anything: a clone that dzo owns answers
	// for itself, and a question would wait for a person who is not there.
	Batch         bool
	DeployKeyPath string // optional SSH private key for git+ssh remotes
	AutoPush      bool
}

// ErrDirty is returned by Pull when the checkout has uncommitted local
// changes: automatic pulls must never silently overwrite operator or web
// edits that have not been committed yet.
var ErrDirty = fmt.Errorf("site: checkout has uncommitted local changes")

// ErrLink is returned for a file of the site that is a symbolic link: an edit from
// the web interface writes the file itself, never what a link points at.
var ErrLink = errors.New("site: the file is a symbolic link")

// shellQuote quotes s for a POSIX shell, as git runs GIT_SSH_COMMAND through one.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (r *Repo) env() []string {
	if r.Batch {
		return r.batchEnv()
	}
	env := os.Environ()
	if r.DeployKeyPath == "" {
		return env
	}
	// Drop an inherited ssh override so only the deploy key command applies.
	kept := make([]string, 0, len(env)+1)
	for _, e := range env {
		if strings.HasPrefix(e, "GIT_SSH=") || strings.HasPrefix(e, "GIT_SSH_COMMAND=") {
			continue
		}
		kept = append(kept, e)
	}
	ssh := fmt.Sprintf("ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new", shellQuote(r.DeployKeyPath))
	return append(kept, "GIT_SSH_COMMAND="+ssh)
}

// droppedFromBatchEnv are the variables that would point git at another repository
// than the clone, or let it wait for a password.
var droppedFromBatchEnv = map[string]bool{
	"GIT_ASKPASS":                      true,
	"SSH_ASKPASS":                      true,
	"SSH_ASKPASS_REQUIRE":              true,
	"GIT_TERMINAL_PROMPT":              true,
	"LC_ALL":                           true,
	"GIT_SSH":                          true,
	"GIT_ALTERNATE_OBJECT_DIRECTORIES": true,
	"GIT_CONFIG":                       true,
	"GIT_CONFIG_PARAMETERS":            true,
	"GIT_CONFIG_COUNT":                 true,
	"GIT_OBJECT_DIRECTORY":             true,
	"GIT_DIR":                          true,
	"GIT_WORK_TREE":                    true,
	"GIT_IMPLICIT_WORK_TREE":           true,
	"GIT_GRAFT_FILE":                   true,
	"GIT_INDEX_FILE":                   true,
	"GIT_NO_REPLACE_OBJECTS":           true,
	"GIT_REPLACE_REF_BASE":             true,
	"GIT_PREFIX":                       true,
	"GIT_SHALLOW_FILE":                 true,
	"GIT_COMMON_DIR":                   true,
	"GIT_NAMESPACE":                    true,
	"GIT_CEILING_DIRECTORIES":          true,
	"GIT_DISCOVERY_ACROSS_FILESYSTEM":  true,
	"GIT_QUARANTINE_PATH":              true,
	"GIT_INTERNAL_SUPER_PREFIX":        true,
}

// batchEnv is the environment of a git call that never asks and never reports in the
// language of the host: only an explicit ssh command of the owner is kept.
func (r *Repo) batchEnv() []string {
	env := make([]string, 0, len(os.Environ())+3)
	ssh := ""
	for _, e := range os.Environ() {
		name, value, ok := strings.Cut(e, "=")
		if !ok {
			continue
		}
		if name == "GIT_SSH_COMMAND" {
			if r.DeployKeyPath == "" {
				ssh = value
			}
			continue
		}
		if droppedFromBatchEnv[name] {
			continue
		}
		env = append(env, e)
	}
	if r.DeployKeyPath != "" {
		ssh = fmt.Sprintf("ssh -i %s -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new", shellQuote(r.DeployKeyPath))
	}
	if ssh == "" {
		ssh = "ssh"
	}
	return append(env,
		"GIT_SSH_COMMAND="+ssh+" -o BatchMode=yes -o ConnectTimeout=10",
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
	)
}

// run runs git in dir and returns its output, the standard error included. Its errors
// name the user and the password of a URL after they were removed.
func (r *Repo) run(ctx context.Context, dir string, args ...string) (string, error) {
	res, err := r.call(ctx, dir, nil, nil, args...)
	if err != nil {
		return "", err
	}
	if res.code != 0 {
		return "", failure(args, res)
	}
	return string(res.stdout) + string(res.stderr), nil
}

// Cloned reports whether Dir already holds a git checkout.
func (r *Repo) Cloned() bool {
	info, err := os.Stat(r.Dir + "/.git")
	return err == nil && (info.IsDir() || info.Mode().IsRegular()) // a worktree's .git is a file
}

// Clone clones RemoteURL/Branch into Dir, which must not exist yet (or
// must be empty).
func (r *Repo) Clone(ctx context.Context) error {
	if r.RemoteURL == "" {
		return fmt.Errorf("site: remote URL is not configured")
	}
	args := []string{"clone", "--branch", r.Branch, "--single-branch", r.RemoteURL, r.Dir}
	if _, err := r.run(ctx, "", args...); err != nil {
		return err
	}
	return nil
}

// IsDirty reports whether the checkout has uncommitted changes (staged,
// unstaged or untracked).
func (r *Repo) IsDirty(ctx context.Context) (bool, error) {
	out, err := r.run(ctx, r.Dir, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// Status returns `git status --short --branch` of the checkout.
func (r *Repo) Status(ctx context.Context) (string, error) {
	return r.run(ctx, r.Dir, "status", "--short", "--branch")
}

// Pull fast-forwards the checkout to the remote branch's tip. It refuses
// (ErrDirty) when the checkout has uncommitted local changes, rather than
// overwriting them.
func (r *Repo) Pull(ctx context.Context) error {
	dirty, err := r.IsDirty(ctx)
	if err != nil {
		return err
	}
	if dirty {
		return ErrDirty
	}
	if _, err := r.run(ctx, r.Dir, "fetch", "origin", r.Branch); err != nil {
		return err
	}
	if _, err := r.run(ctx, r.Dir, "merge", "--ff-only", "origin/"+r.Branch); err != nil {
		return err
	}
	return nil
}

// Commit stages every change and commits it under the given author
// ("Name <email>"). It returns (false, nil) rather than an error when
// there was nothing to commit.
func (r *Repo) Commit(ctx context.Context, message, author string) (bool, error) {
	if _, err := r.run(ctx, r.Dir, "add", "-A"); err != nil {
		return false, err
	}
	dirty, err := r.IsDirty(ctx)
	if err != nil {
		return false, err
	}
	if !dirty {
		return false, nil
	}
	args := []string{"commit", "-m", message}
	if author != "" {
		args = append(args, "--author", author)
	}
	if _, err := r.run(ctx, r.Dir, args...); err != nil {
		return false, err
	}
	return true, nil
}

// Push pushes the current branch to origin, if AutoPush is set. It is a
// no-op (not an error) when AutoPush is false, so callers can call it
// unconditionally after Commit.
func (r *Repo) Push(ctx context.Context) error {
	if !r.AutoPush {
		return nil
	}
	_, err := r.run(ctx, r.Dir, "push", "origin", "HEAD:"+r.Branch)
	return err
}

// Unpushed is how many commits of the checkout the remote branch does not have. A checkout
// without that remote branch, one that was never pushed to, has no unpushed commit.
func (r *Repo) Unpushed(ctx context.Context) (int, error) {
	ref := "origin/" + r.Branch
	have, err := r.run(ctx, r.Dir, "for-each-ref", "--format=%(refname)", "refs/remotes/"+ref)
	if err != nil {
		return 0, err
	}
	if strings.TrimSpace(have) == "" {
		return 0, nil
	}
	out, err := r.run(ctx, r.Dir, "rev-list", "--count", ref+"..HEAD")
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("site: git rev-list --count: %w", err)
	}
	return n, nil
}

// Upstream is the commit that the clone's remote-tracking branch of Branch points at, and ""
// when it never fetched it. It reads the clone, and changes nothing.
func (r *Repo) Upstream(ctx context.Context) (string, error) {
	have, err := r.run(ctx, r.Dir, "for-each-ref", "--format=%(objectname)", "refs/remotes/origin/"+r.Branch)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(have), nil
}

// HeadCommit returns the checkout's current commit hash.
func (r *Repo) HeadCommit(ctx context.Context) (string, error) {
	out, err := r.run(ctx, r.Dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
