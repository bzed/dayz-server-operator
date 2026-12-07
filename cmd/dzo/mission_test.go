// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/mission"
	"github.com/bzed/dayz-server-operator/internal/site"
)

func TestMissionDiffAndApply(t *testing.T) {
	staging := t.TempDir()
	live := t.TempDir()
	filehistory := t.TempDir()
	manifest := filepath.Join(t.TempDir(), "manifest.json")

	require.NoError(t, os.MkdirAll(filepath.Join(staging, "db"), 0o750), "mkdir")
	require.NoError(t, os.WriteFile(filepath.Join(staging, "db/types.xml"), []byte("v1"), 0o600), "write")

	out, err := runCmd(t, "mission", "diff", staging, live, "--manifest", manifest)
	require.NoError(t, err, "mission diff")
	assert.Contains(t, out, "db/types.xml", "diff output")
	assert.Contains(t, out, "new", "diff output")

	out, err = runCmd(t, "mission", "apply", staging, live, "--manifest", manifest, "--filehistory", filehistory)
	require.NoError(t, err, "mission apply")
	assert.Contains(t, out, "written: 1", "apply output")

	data, err := os.ReadFile(filepath.Join(live, "db/types.xml"))
	require.NoError(t, err, "read live file")
	assert.Equal(t, "v1", string(data), "live content")

	// Second apply with nothing changed should report no writes.
	out, err = runCmd(t, "mission", "diff", staging, live, "--manifest", manifest)
	require.NoError(t, err, "mission diff (2nd)")
	assert.Contains(t, out, "no changes", "expected no changes on the second diff")
}

func TestMissionDiffRequiresManifestFlag(t *testing.T) {
	_, err := runCmd(t, "mission", "diff", t.TempDir(), t.TempDir())
	require.Error(t, err, "expected an error for missing --manifest")
}

func TestMissionApplyRequiresFilehistoryFlag(t *testing.T) {
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	_, err := runCmd(t, "mission", "apply", t.TempDir(), t.TempDir(), "--manifest", manifest)
	require.Error(t, err, "expected an error for missing --filehistory")
}

func TestMissionDiffWithUnmanagedGlobs(t *testing.T) {
	staging := t.TempDir()
	live := t.TempDir()
	manifest := filepath.Join(t.TempDir(), "manifest.json")
	require.NoError(t, os.MkdirAll(filepath.Join(staging, "expansion"), 0o750), "mkdir")
	require.NoError(t, os.WriteFile(filepath.Join(staging, "expansion/x.json"), []byte("x"), 0o600), "write")

	out, err := runCmd(t, "mission", "diff", staging, live, "--manifest", manifest, "--unmanaged", "expansion/**")
	require.NoError(t, err, "mission diff")
	assert.NotContains(t, out, "expansion", "expansion/* should be excluded via --unmanaged")
}

func TestPrintUpdate(t *testing.T) {
	render := func(u *mission.Update) string {
		var buf bytes.Buffer
		c := &cobra.Command{}
		c.SetOut(&buf)
		printUpdate(c, u)
		return buf.String()
	}
	commit := "0123456789abcdef0123456789abcdef01234567"
	t.Run("first install", func(t *testing.T) {
		out := render(&mission.Update{
			New:   mission.Identity{Install: true, Build: "123", Path: "dayzOffline.chernarusplus"},
			First: true, Changes: []mission.FileChange{{Path: "a", Kind: "added"}}, Unchanged: 2,
		})
		assert.Contains(t, out, "mission source: install 123 dayzOffline.chernarusplus")
		assert.Contains(t, out, "first fetch, 3 file(s)")
	})
	t.Run("changes", func(t *testing.T) {
		out := render(&mission.Update{
			New: mission.Identity{Git: "g", Ref: "main", Commit: commit},
			Changes: []mission.FileChange{
				{Path: "bin.dat", Kind: "changed", Binary: true, OldSize: 1 << 20, NewSize: 3 << 19},
				{Path: "new.xml", Kind: "added"},
				{Path: "old.xml", Kind: "removed"},
			},
			Unchanged: 4,
			Warnings:  []string{"ignoring unreadable source identity /x.source.json: bad"},
		})
		assert.Contains(t, out, "mission source: g main")
		assert.Contains(t, out, "unknown → 01234567")
		assert.Contains(t, out, "1.0 MiB → 1.5 MiB")
		assert.Regexp(t, `added\s+new\.xml`, out)
		assert.Regexp(t, `removed\s+old\.xml`, out)
		assert.Contains(t, out, "  warning: ignoring unreadable source identity /x.source.json: bad")
		assert.Contains(t, out, "4 file(s) unchanged")
	})
}

func TestConfiguredSource(t *testing.T) {
	assert.Equal(t, "source: install m", configuredSource(site.MissionSource{Install: true, Path: "m"}))
	assert.Equal(t, "source: g@main m", configuredSource(site.MissionSource{Git: "g", Ref: "main", Path: "m"}))
}
