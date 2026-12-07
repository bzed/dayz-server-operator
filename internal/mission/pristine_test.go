// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package mission

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

func gitCmd(t testing.TB, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func gitCommit(t testing.TB, repo string, files map[string]string) string {
	t.Helper()
	writeTree(t, repo, files)
	gitCmd(t, repo, "add", "-A")
	gitCmd(t, repo, "commit", "-q", "-m", "next")
	return gitCmd(t, repo, "rev-parse", "HEAD")
}

func gitSrc(repo, ref, path string) site.MissionSource {
	return site.MissionSource{Git: repo, Ref: ref, Path: path}
}

func newDest(t testing.TB) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "servermpmissions", "m")
}

func TestUpdatePristineRecordsCommit(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "c", "other/x": "y"})
	dest := newDest(t)
	up, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "m"), "", "", dest, dest)
	require.NoError(t, err)
	assert.Equal(t, gitCmd(t, repo, "rev-parse", "HEAD"), up.New.Commit)
	assert.True(t, up.First)
	assert.Nil(t, up.Old)
	got, err := ReadIdentity(dest)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, up.New, *got)
	assert.Equal(t, map[string]string{"init.c": "c"}, snapshot(t, dest))
}

func TestUpdatePristineReportsChanges(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "a\n"})
	first := gitCmd(t, repo, "rev-parse", "HEAD")
	dest := newDest(t)
	_, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "m"), "", "", dest, dest)
	require.NoError(t, err)
	gitCommit(t, repo, map[string]string{"m/init.c": "b\n", "m/new.xml": "<a/>"})
	up, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "m"), "", "", dest, dest)
	require.NoError(t, err)
	require.NotNil(t, up.Old)
	assert.Equal(t, first, up.Old.Commit)
	assert.False(t, up.First)
	require.Len(t, up.Changes, 2)
	assert.Equal(t, "init.c", up.Changes[0].Path)
	assert.Equal(t, "new.xml", up.Changes[1].Path)
	assert.Equal(t, "b\n", readString(t, filepath.Join(dest, "init.c")))
}

func TestUpdatePristineWithoutOldIdentity(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "a"})
	dest := newDest(t)
	writeTree(t, dest, map[string]string{"stale": "x"})
	up, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "m"), "", "", dest, dest)
	require.NoError(t, err)
	assert.Nil(t, up.Old)
	assert.False(t, up.First)
	assert.NotEmpty(t, up.Changes)
	assert.NoFileExists(t, filepath.Join(dest, "stale"), "an update replaces the old pristine tree")
}

func TestUpdatePristineFullCommitRef(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "one"})
	first := gitCmd(t, repo, "rev-parse", "HEAD")
	gitCommit(t, repo, map[string]string{"m/init.c": "two"})
	dest := newDest(t)
	up, err := UpdatePristine(t.Context(), gitSrc(repo, first, "m"), "", "", dest, dest)
	require.NoError(t, err)
	assert.Equal(t, first, up.New.Commit)
	assert.Equal(t, "one", readString(t, filepath.Join(dest, "init.c")))
}

func TestUpdatePristineShortCommitHint(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "one"})
	short := gitCmd(t, repo, "rev-parse", "HEAD")[:7]
	dest := newDest(t)
	_, err := UpdatePristine(t.Context(), gitSrc(repo, short, "m"), "", "", dest, dest)
	require.ErrorContains(t, err, "full 40-character")
}

func TestUpdatePristineRefusesOptionURL(t *testing.T) {
	dest := newDest(t)
	writeTree(t, dest, map[string]string{"keep": "me"})
	_, err := UpdatePristine(t.Context(), gitSrc("-c", "main", "m"), "", "", dest, dest)
	require.Error(t, err)
	assert.Equal(t, "me", readString(t, filepath.Join(dest, "keep")))
}

func TestUpdatePristinePathEscape(t *testing.T) {
	repo := gitRepo(t, map[string]string{"a/m/f": "1", "other/x": "2"})
	dest := newDest(t)
	writeTree(t, dest, map[string]string{"keep": "me"})
	_, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "a/../../x"), "", "", dest, dest)
	require.ErrorContains(t, err, "inside")
	assert.Equal(t, "me", readString(t, filepath.Join(dest, "keep")))
}

func TestUpdatePristineGlobAndErrors(t *testing.T) {
	repo := gitRepo(t, map[string]string{"empty.map/init.c": "c", "empty.map/db/types.xml": "t", "a/f": "1", "b/f": "2", "file": "x"})
	dest := newDest(t)
	up, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "empty.*"), "", "", dest, dest)
	require.NoError(t, err)
	assert.Equal(t, "empty.*", up.New.Path)
	assert.Len(t, snapshot(t, dest), 2)

	writeTree(t, dest, map[string]string{"keep": "me"})
	for name, src := range map[string]site.MissionSource{
		"bad ref":   gitSrc(repo, "nope", "a"),
		"bad url":   gitSrc("/nonexistent/repo", "main", "a"),
		"two match": gitSrc(repo, "main", "?"),
		"no match":  gitSrc(repo, "main", "zzz"),
		"not a dir": gitSrc(repo, "main", "file"),
		"bad glob":  gitSrc(repo, "main", "["),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := UpdatePristine(t.Context(), src, "", "", dest, dest)
			require.Error(t, err)
			assert.Equal(t, "me", readString(t, filepath.Join(dest, "keep")), "a failed update must leave the old pristine mission alone")
		})
	}
	blocker := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(blocker, nil, 0o600))
	_, err = UpdatePristine(t.Context(), gitSrc(repo, "main", "a"), "", "", filepath.Join(blocker, "x", "p"), "")
	require.Error(t, err)
}

func TestUpdatePristineInstall(t *testing.T) {
	inst := t.TempDir()
	writeTree(t, inst, map[string]string{"mpmissions/dayzOffline.enoch/init.c": "c"})
	dest := newDest(t)
	up, err := UpdatePristine(t.Context(), site.MissionSource{Install: true, Path: "dayzOffline.enoch"}, inst, "b1", dest, dest)
	require.NoError(t, err)
	assert.Equal(t, "c", readString(t, filepath.Join(dest, "init.c")))
	assert.Equal(t, Identity{Install: true, Build: "b1", Path: "dayzOffline.enoch", Fetched: up.New.Fetched}, up.New)
	assert.False(t, up.New.Fetched.IsZero())

	_, err = UpdatePristine(t.Context(), site.MissionSource{Install: true, Path: "nope"}, inst, "b1", dest, dest)
	require.Error(t, err)
	_, err = UpdatePristine(t.Context(), site.MissionSource{Install: true, Path: "../x"}, inst, "b1", dest, dest)
	require.ErrorContains(t, err, "inside")
}

func TestUpdatePristineInstallNeedsBuild(t *testing.T) {
	dest := newDest(t)
	writeTree(t, dest, map[string]string{"keep": "me"})
	_, err := UpdatePristine(t.Context(), site.MissionSource{Install: true, Path: "m"}, "", "", dest, dest)
	require.ErrorContains(t, err, "dzo instance upgrade")
	assert.Equal(t, "me", readString(t, filepath.Join(dest, "keep")))
}

func TestUpdatePristineDryRunCompare(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "new"})
	real := newDest(t)
	writeTree(t, real, map[string]string{"init.c": "old"})
	require.NoError(t, writeIdentity(real, Identity{Git: repo, Ref: "main", Commit: "abc", Path: "m"}))
	before, err := os.ReadFile(IdentityPath(real))
	require.NoError(t, err)

	scratch := filepath.Join(t.TempDir(), "pristine")
	up, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "m"), "", "", scratch, real)
	require.NoError(t, err)
	require.NotNil(t, up.Old)
	assert.Equal(t, "abc", up.Old.Commit)
	assert.False(t, up.First)
	require.Len(t, up.Changes, 1)
	assert.Equal(t, "old", readString(t, filepath.Join(real, "init.c")))
	after, err := os.ReadFile(IdentityPath(real))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}

func TestUpdatePristineRefusesSymlinkedParent(t *testing.T) {
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"m/secret": "s3cret"})
	repo := gitRepo(t, map[string]string{"a": "b"})
	require.NoError(t, os.Symlink(outside, filepath.Join(repo, "link")))
	gitCmd(t, repo, "add", "-A")
	gitCmd(t, repo, "commit", "-q", "-m", "link")
	dest := newDest(t)
	writeTree(t, dest, map[string]string{"keep": "me"})
	_, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "link/m"), "", "", dest, dest)
	require.ErrorContains(t, err, "inside")
	assert.Equal(t, "me", readString(t, filepath.Join(dest, "keep")))
	assert.NoFileExists(t, filepath.Join(dest, "secret"))
}

func TestUpdatePristineIgnoresBadIdentity(t *testing.T) {
	repo := gitRepo(t, map[string]string{"m/init.c": "a"})
	dest := newDest(t)
	writeTree(t, dest, map[string]string{"stale": "x"})
	require.NoError(t, os.WriteFile(IdentityPath(dest), []byte("{garbage"), 0o600))
	up, err := UpdatePristine(t.Context(), gitSrc(repo, "main", "m"), "", "", dest, dest)
	require.NoError(t, err)
	assert.Nil(t, up.Old)
	require.Len(t, up.Warnings, 1)
	assert.Contains(t, up.Warnings[0], IdentityPath(dest))
	got, err := ReadIdentity(dest)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, up.New.Commit, got.Commit)
}
