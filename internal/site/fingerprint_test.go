// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package site

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fingerprint is that of a dzo serve that knows nothing yet.
func fingerprint(t *testing.T, dir string) (map[string]string, error) {
	t.Helper()
	return new(Fingerprinter).Fingerprint(t.Context(), dir)
}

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
		fp, err := fingerprint(t, dir)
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
	_, err := fingerprint(t, filepath.Join(t.TempDir(), "nope"))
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
		fp, err := f.Fingerprint(t.Context(), dir)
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
	one, err := fingerprint(t, dir)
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
	was, err := f.Fingerprint(t.Context(), dir)
	require.NoError(t, err)
	assert.Zero(t, f.read, "size and time stand for it")
	require.NoError(t, os.Chtimes(big, then, then.Add(time.Second)))
	now, err := f.Fingerprint(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, []string{"big.pbo"}, Diff(was, now))
	write(t, dir, "x/1", "")
	write(t, dir, "x/2", "")
	_, err = f.Fingerprint(t.Context(), dir)
	require.ErrorContains(t, err, "more than 2 files")
}

// Many large files must not hold up dzo serve. Those beyond the bound have a fingerprint of size and time, and no
// file gets another one because of what else there is to read.
func TestFingerprintReadsNotTooMuch(t *testing.T) {
	dir := t.TempDir()
	then := time.Now().Add(-time.Hour)
	file := func(name, content string) {
		t.Helper()
		write(t, dir, name, content)
		require.NoError(t, os.Chtimes(filepath.Join(dir, name), then, then))
	}
	file("a.pbo", "aaaaaa")
	file("z.xml", "zz")
	file("y.xml", "yyy")
	now := time.Now()
	f := Fingerprinter{maxRead: 6, now: func() time.Time { return now }}
	look := func() map[string]string {
		t.Helper()
		fp, err := f.Fingerprint(t.Context(), dir)
		require.NoError(t, err)
		return fp
	}
	was := look()
	assert.Equal(t, 2, f.read, "the smallest first, whatever their names are")
	file("a.pbo", "bbbbbb")
	assert.Empty(t, Diff(was, look()), "the same size and time")
	then = then.Add(time.Second)
	file("a.pbo", "bbbbbb")
	assert.Equal(t, []string{"a.pbo"}, Diff(was, look()))

	// All are young and read again. A new one does not push the others out.
	was = look()
	file("b.xml", "b")
	file("c.xml", "cc")
	assert.Equal(t, []string{"b.xml", "c.xml"}, Diff(was, look()))
	was = look()
	require.NoError(t, os.Remove(filepath.Join(dir, "z.xml")))
	assert.Equal(t, []string{"z.xml"}, Diff(was, look()), "nor does one that goes let them in")
	now = now.Add(time.Minute)
	was = look()
	assert.Empty(t, Diff(was, look()))
	assert.Zero(t, f.read)
}

// ended is a context that ends when it was asked n times.
type ended struct {
	context.Context
	n int
}

func (e *ended) Err() error {
	if e.n--; e.n < 0 {
		return context.Canceled
	}
	return nil
}

// Nobody waits any more: it stops wherever it is, and what it has read is not lost.
func TestFingerprintEndsWithItsContext(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d"} {
		write(t, dir, name, name)
	}
	later := time.Now().Add(time.Minute)
	most := 0
	for n := 0; ; n++ {
		require.Less(t, n, 100)
		one := Fingerprinter{now: func() time.Time { return later }}
		fp, err := one.Fingerprint(&ended{t.Context(), n}, dir)
		if err == nil {
			assert.Len(t, fp, 4)
			break
		}
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, fp)
		read := one.read
		_, err = one.Fingerprint(t.Context(), dir)
		require.NoError(t, err)
		if read > 0 {
			assert.LessOrEqual(t, one.read, 4-(read-1), "the finished ones are known")
		}
		most = max(most, read)
	}
	assert.Equal(t, 4, most)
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
	was, err := fingerprint(t, dir)
	require.NoError(t, err)
	assert.Len(t, was, 3)
	again, err := fingerprint(t, dir)
	require.NoError(t, err)
	assert.Empty(t, Diff(was, again))
	write(t, dir, "b", "x")
	again, err = fingerprint(t, dir)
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
