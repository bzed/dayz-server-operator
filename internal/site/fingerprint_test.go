// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFingerprintDiff(t *testing.T) {
	outside := t.TempDir()
	write(t, outside, "secret", "one")
	dir := t.TempDir()
	write(t, dir, "site.yaml", "image: a\n")
	write(t, dir, "instances/a/instance.yaml", goodInstance)
	write(t, dir, "instances/b/serverDZ.cfg", "x")
	write(t, dir, ".git/index", "1")
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(dir, "out")))
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "outdir")))
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600)) // reading it would hang

	look := func() map[string]string {
		t.Helper()
		fp, err := Fingerprint(dir)
		require.NoError(t, err)
		return fp
	}
	was := look()
	assert.Contains(t, was, "instances/a/instance.yaml")
	assert.Len(t, was["site.yaml"], 64)
	for name := range was {
		assert.NotContains(t, name, ".git")
		assert.NotContains(t, name, "outdir/")
	}
	assert.Empty(t, Diff(was, look()))

	later := time.Now().Add(time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "site.yaml"), later, later))
	write(t, dir, ".git/index", "2")
	write(t, outside, "secret", "two")
	write(t, outside, "more", "x")
	assert.Empty(t, Diff(was, look()), "a touch, the bookkeeping of git and files outside are no change")

	write(t, dir, "site.yaml", "image: b\n") // of the same size
	write(t, dir, "instances/c/instance.yaml", "new")
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "instances", "b")))
	assert.Equal(t, []string{"instances/b/serverDZ.cfg", "instances/c/instance.yaml", "site.yaml"}, Diff(was, look()))

	// A link is what it points to: the site is read through it.
	was = look()
	require.NoError(t, os.Remove(filepath.Join(dir, "out")))
	require.NoError(t, os.Symlink("site.yaml", filepath.Join(dir, "out")))
	assert.Equal(t, []string{"out"}, Diff(was, look()))
}

func TestFingerprintOfADirectoryThatIsNotThere(t *testing.T) {
	_, err := Fingerprint(filepath.Join(t.TempDir(), "nope"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// A file is read again only after a change, and one that has just changed always is: another change in the same
// moment could leave size and time as they are.
func TestFingerprinterReadsOnlyWhatChanged(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a", "a")
	write(t, dir, "b", "b")
	now := time.Now()
	f := Fingerprinter{now: func() time.Time { return now }}
	look := func(read int) map[string]string {
		t.Helper()
		fp, err := f.Fingerprint(dir)
		require.NoError(t, err)
		assert.Equal(t, read, f.read)
		return fp
	}
	first := look(2)
	look(2) // too young
	now = now.Add(time.Minute)
	look(2)
	assert.Equal(t, first, look(0))
	write(t, dir, "a", "c")
	assert.Equal(t, []string{"a"}, Diff(first, look(1)))
	require.NoError(t, os.Remove(filepath.Join(dir, "b")))
	assert.NotContains(t, look(0), "b")
	one, err := Fingerprint(dir)
	require.NoError(t, err)
	assert.Equal(t, one, look(0), "the same as without a memory")
}

func TestFingerprintIsBounded(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.pbo")
	require.NoError(t, os.WriteFile(big, nil, 0o600))
	require.NoError(t, os.Truncate(big, maxHashed+1)) // sparse
	then := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(big, then, then))
	f := Fingerprinter{maxFiles: 2}
	was, err := f.Fingerprint(dir)
	require.NoError(t, err)
	assert.Zero(t, f.read, "size and time stand for it")
	require.NoError(t, os.Chtimes(big, then, then.Add(time.Second)))
	now, err := f.Fingerprint(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"big.pbo"}, Diff(was, now))
	write(t, dir, "x/1", "")
	write(t, dir, "x/2", "")
	_, err = f.Fingerprint(dir)
	require.ErrorContains(t, err, "more than 2 files")
}

// A file that dzo cannot read is no reason to know nothing about the others.
func TestFingerprintWithAnUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	dir := t.TempDir()
	write(t, dir, "a", "a")
	write(t, dir, "b", "b")
	write(t, dir, "d/c", "c")
	require.NoError(t, os.Chmod(filepath.Join(dir, "a"), 0))
	require.NoError(t, os.Chmod(filepath.Join(dir, "d"), 0))
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "d"), 0o700) }) //nolint:gosec // fixture
	was, err := Fingerprint(dir)
	require.NoError(t, err)
	assert.Len(t, was, 3)
	again, err := Fingerprint(dir)
	require.NoError(t, err)
	assert.Empty(t, Diff(was, again))
	write(t, dir, "b", "x")
	again, err = Fingerprint(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, Diff(was, again))
}

// The name of a server that the units of dzo itself need.
func TestANameOfAnApplyUnitIsRefused(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "instances/apply@site/instance.yaml", strings.Replace(goodInstance, "name: a", "name: apply@site", 1))
	_, err := LoadTree(dir)
	require.ErrorContains(t, err, "must not start with")
}
