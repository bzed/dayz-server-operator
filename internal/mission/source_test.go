// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package mission

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIdentityRoundTrip(t *testing.T) {
	pristine := filepath.Join(t.TempDir(), "m")
	assert.Equal(t, "/a/m.source.json", IdentityPath("/a/m"))
	want := Identity{
		Git: "https://example.org/r.git", Ref: "main", Commit: "0123456789abcdef",
		Path: "missions/x", Fetched: time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
	}
	require.NoError(t, writeIdentity(pristine, want))
	fi, err := os.Stat(IdentityPath(pristine))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	got, err := ReadIdentity(pristine)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.True(t, want.Fetched.Equal(got.Fetched))
	got.Fetched = want.Fetched
	assert.Equal(t, want, *got)
	assert.Equal(t, "https://example.org/r.git main 01234567", got.String())
	inst := Identity{Install: true, Build: "123", Path: "/srv/x"}
	assert.Equal(t, "install 123 /srv/x", inst.String())
}

func TestReadIdentityMissing(t *testing.T) {
	got, err := ReadIdentity(filepath.Join(t.TempDir(), "m"))
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestReadIdentityRefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	pristine := filepath.Join(dir, "m")
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte(`{"path":"x"}`), 0o600))
	require.NoError(t, os.Symlink(target, IdentityPath(pristine)))
	got, err := ReadIdentity(pristine)
	require.Error(t, err)
	assert.Nil(t, got)
}

func TestDiffTrees(t *testing.T) {
	dir := t.TempDir()
	oldDir, newDir := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	writeTree(t, oldDir, map[string]string{"a": "1\n2\n3\n", "b": "x", "gone": "g"})
	writeTree(t, newDir, map[string]string{"a": "1\n2\n4\n5\n", "b": "x", "new/n": "n"})
	changes, unchanged, err := DiffTrees(oldDir, newDir)
	require.NoError(t, err)
	assert.Equal(t, 1, unchanged)
	assert.Equal(t, []FileChange{
		{Path: "a", Kind: "changed", Added: 2, Removed: 1},
		{Path: "gone", Kind: "removed", Removed: 1},
		{Path: "new/n", Kind: "added", Added: 1},
	}, changes)
}

func TestDiffTreesBinarySameSize(t *testing.T) {
	dir := t.TempDir()
	oldDir, newDir := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	writeTree(t, oldDir, map[string]string{"f.bin": "a\x00b"})
	writeTree(t, newDir, map[string]string{"f.bin": "a\x00c"})
	changes, unchanged, err := DiffTrees(oldDir, newDir)
	require.NoError(t, err)
	assert.Equal(t, 0, unchanged)
	assert.Equal(t, []FileChange{{Path: "f.bin", Kind: "changed", Binary: true, OldSize: 3, NewSize: 3}}, changes)
}

func TestDiffTreesMissingOld(t *testing.T) {
	dir := t.TempDir()
	newDir := filepath.Join(dir, "new")
	writeTree(t, newDir, map[string]string{"a": "1\n", "d/b": "2\n3\n"})
	changes, unchanged, err := DiffTrees(filepath.Join(dir, "nope"), newDir)
	require.NoError(t, err)
	assert.Equal(t, 0, unchanged)
	require.Len(t, changes, 2)
	assert.Equal(t, FileChange{Path: "a", Kind: "added", Added: 1}, changes[0])
	assert.Equal(t, FileChange{Path: "d/b", Kind: "added", Added: 2}, changes[1])
}
