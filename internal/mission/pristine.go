// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package mission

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
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// Update is the result of UpdatePristine: what the pristine mission was and is,
// and which files differ.
type Update struct {
	Old       *Identity // nil: no identity recorded (first fetch or pre-change pristine)
	New       Identity
	First     bool // the compare dir did not exist
	Changes   []FileChange
	Unchanged int
	Warnings  []string // problems that did not stop the update
}

var shortCommit = regexp.MustCompile(`^[0-9a-f]{7,39}$`)

// UpdatePristine builds the pristine mission from src into dest and records
// where it came from. compare is the tree (and identity) the result is
// reported against: pass dest for a real update, or the real pristine dir for
// a dry run into scratch. installDir and build are the instance's installed
// server build; they are used only when src.Install is set.
// The tree is built next to dest and swapped in with a rename, so a failed
// update leaves the old pristine mission alone (pristine is replaceable any
// time).
func UpdatePristine(ctx context.Context, src site.MissionSource, installDir, build, dest, compare string) (*Update, error) {
	if err := site.ValidMissionPath(src.Path); err != nil {
		return nil, fmt.Errorf("mission: %w", err)
	}
	if strings.HasPrefix(src.Git, "-") {
		return nil, fmt.Errorf("mission: mission_source.git %q must not start with '-'", src.Git)
	}
	if src.Install && installDir == "" {
		return nil, errors.New("mission: mission_source.install needs an installed server build; run dzo instance upgrade")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
		return nil, fmt.Errorf("mission: %w", err)
	}
	work, err := os.MkdirTemp(filepath.Dir(dest), ".fetch-*")
	if err != nil {
		return nil, fmt.Errorf("mission: %w", err)
	}
	defer os.RemoveAll(work) //nolint:errcheck // best-effort cleanup of the scratch checkout

	var from string
	var id Identity
	if src.Install {
		from = filepath.Join(installDir, "mpmissions", src.Path)
		if fi, err := os.Stat(from); err != nil || !fi.IsDir() {
			return nil, fmt.Errorf("mission: installed mission %q is not a directory in %s", src.Path, installDir)
		}
		id = Identity{Install: true, Build: build, Path: src.Path}
	} else {
		from, id, err = fetchGit(ctx, src, work)
		if err != nil {
			return nil, err
		}
	}

	staged := filepath.Join(work, "pristine")
	if err := os.Mkdir(staged, 0o750); err != nil {
		return nil, fmt.Errorf("mission: %w", err)
	}
	if err := CopyPristine(from, staged); err != nil {
		return nil, err
	}

	up := &Update{New: id}
	if _, err := os.Stat(compare); errors.Is(err, fs.ErrNotExist) {
		up.First = true
	}
	if up.Old, err = ReadIdentity(compare); err != nil {
		// A damaged identity file must not block an update.
		up.Old = nil
		up.Warnings = append(up.Warnings, fmt.Sprintf("ignoring unreadable source identity %s: %v", IdentityPath(compare), err))
	}
	if up.Changes, up.Unchanged, err = DiffTrees(compare, staged); err != nil {
		return nil, err
	}

	// Drop the old identity first: if writing the new one fails, no file may describe the old commit.
	if err := os.Remove(IdentityPath(dest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("mission: remove old source identity: %w", err)
	}
	if err := os.RemoveAll(dest); err != nil {
		return nil, fmt.Errorf("mission: replace pristine: %w", err)
	}
	if err := os.Rename(staged, dest); err != nil {
		return nil, fmt.Errorf("mission: install pristine: %w", err)
	}
	up.New.Fetched = time.Now().UTC()
	if err := writeIdentity(dest, up.New); err != nil {
		return nil, err
	}
	return up, nil
}

// fetchGit checks out src.Ref into work/repo and returns the mission
// directory inside it and the identity with the resolved commit.
func fetchGit(ctx context.Context, src site.MissionSource, work string) (string, Identity, error) {
	repo := filepath.Join(work, "repo")
	if err := runGit(ctx, "init", "-q", repo); err != nil {
		return "", Identity{}, err
	}
	if err := runGit(ctx, "-C", repo, "fetch", "-q", "--depth", "1", "--", src.Git, src.Ref); err != nil {
		if shortCommit.MatchString(src.Ref) {
			return "", Identity{}, fmt.Errorf("mission: if %q is a commit ID, give the full 40-character commit ID: %w", src.Ref, err)
		}
		return "", Identity{}, err
	}
	if err := runGit(ctx, "-C", repo, "checkout", "-q", "FETCH_HEAD"); err != nil {
		return "", Identity{}, err
	}
	commit, err := gitOut(ctx, "-C", repo, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return "", Identity{}, err
	}

	matches, err := filepath.Glob(filepath.Join(repo, src.Path))
	if err != nil {
		return "", Identity{}, fmt.Errorf("mission: mission_source.path %q: %w", src.Path, err)
	}
	if len(matches) != 1 {
		return "", Identity{}, fmt.Errorf("mission: mission_source.path %q matches %d entries in %s@%s, want exactly 1", src.Path, len(matches), src.Git, src.Ref)
	}
	// Resolve symlinks: a committed link in the middle of the path must not lead out of the checkout.
	realRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return "", Identity{}, fmt.Errorf("mission: %w", err)
	}
	realMatch, err := filepath.EvalSymlinks(matches[0])
	if err != nil {
		return "", Identity{}, fmt.Errorf("mission: mission_source.path %q: %w", src.Path, err)
	}
	if rel, err := filepath.Rel(realRepo, realMatch); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", Identity{}, fmt.Errorf("mission: mission_source.path %q must stay inside the repository", src.Path)
	}
	if fi, err := os.Stat(realMatch); err != nil || !fi.IsDir() {
		return "", Identity{}, fmt.Errorf("mission: mission_source.path %q is not a directory", src.Path)
	}
	return realMatch, Identity{Git: src.Git, Ref: src.Ref, Commit: commit, Path: src.Path}, nil
}

func runGit(ctx context.Context, args ...string) error {
	_, err := gitOut(ctx, args...)
	return err
}

// gitOut runs git and returns its trimmed standard output.
func gitOut(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // fixed subcommands; url/ref come from the operator's site repo
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("mission: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stdout.String()+stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}
