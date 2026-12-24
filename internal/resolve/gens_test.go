// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package resolve

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A kill in the middle leaves the old pin: the new one replaces the file, it is not written into it.
func TestPinBuildReplacesTheFile(t *testing.T) {
	runtime := filepath.Join(t.TempDir(), "runtime")
	require.NoError(t, PinBuild(runtime, "1"))
	old := filepath.Join(filepath.Dir(runtime), "old")
	require.NoError(t, os.Link(BuildPinFile(runtime), old))
	require.NoError(t, PinBuild(runtime, "2"))
	b, err := os.ReadFile(old) //nolint:gosec // test fixture
	require.NoError(t, err)
	assert.Equal(t, "1\n", string(b), "the file of the old pin was not touched")
	assert.Equal(t, "2", pinnedBuild(runtime))
	es, err := os.ReadDir(runtime)
	require.NoError(t, err)
	assert.Len(t, es, 1, "no temporary file is left")
}

// Nothing in the argument may be special for systemd, whatever the generations are called.
func TestGensArgument(t *testing.T) {
	for _, g := range []Gens{
		{Build: "100", Mods: map[string]string{"@1559212036": "111"}},
		{Build: `%n $HOME "q" 'q' \ ;`, Mods: map[string]string{"@a b\n": "=,\u00e4???>>>"}},
		{Mods: map[string]string{}},
	} {
		arg := g.arg()
		assert.Regexp(t, `^[A-Za-z0-9_-]+$`, arg)
		got, err := ParseGens(arg)
		require.NoError(t, err)
		assert.Equal(t, g, got)
		got, ok := UnitGens("[Service]\nExecStartPre=-/usr/bin/dzo logs rotate x\nExecStartPre=/usr/bin/dzo instance render x --generations=" + arg + "\nRestart=always\n")
		assert.True(t, ok)
		assert.Equal(t, g, got)
	}
	_, ok := UnitGens("ExecStartPre=/usr/bin/dzo instance render x\n")
	assert.False(t, ok, "the unit of an older dzo")
	_, err := ParseGens("eyJ")
	require.Error(t, err)
}
