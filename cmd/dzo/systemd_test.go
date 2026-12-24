// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pathSystemctl puts a systemctl that runs body first in PATH, for the commands without --command.
func pathSystemctl(t testing.TB, body string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "systemctl"), []byte("#!/bin/sh\n"+body+"exit 0\n"), 0o755)) //nolint:gosec // test fixture, needs to run
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// showState are the shell lines a fake systemctl answers `show` with. No job runs.
func showState(state string) string {
	return "for a in \"$@\"; do case $a in dzo-job@*) echo ActiveState=inactive; exit 0 ;; esac; done\n" +
		"for a in \"$@\"; do [ \"$a\" = show ] && { echo ActiveState=" + state + "; exit 0; }; done\n"
}

const brokenShow = "for a in \"$@\"; do [ \"$a\" = show ] && { echo no user manager >&2; exit 1; }; done\n"

func TestNothingDestructiveWithAnUnknownState(t *testing.T) {
	isolatedHome(t)
	cfg, root, _ := renderSetup(t)
	storage := filepath.Join(root, "storage", "empty.m", "storage_1", "data.bin")
	writeFile(t, storage, "world")
	pathSystemctl(t, brokenShow)
	for _, args := range [][]string{
		{"wipe", "x", "--yes", "--no-snapshot"},
		{"instance", "remove", "x", "--yes"},
		{"mission", "reinit", "x", "--yes"},
		{"rcon", "rotate", "x"},
	} {
		_, err := runCmd(t, append(args, "--config", cfg)...)
		require.ErrorContains(t, err, "no user manager", "%v", args)
	}
	_, err := os.Stat(storage)
	require.NoError(t, err, "nothing was deleted")
}

func TestABootingServerIsNotWiped(t *testing.T) {
	cfg, root, _ := renderSetup(t)
	writeFile(t, filepath.Join(root, "storage", "empty.m", "storage_1", "data.bin"), "world")
	pathSystemctl(t, showState("activating"))
	_, err := runCmd(t, "wipe", "x", "--yes", "--no-snapshot", "--config", cfg)
	assert.ErrorContains(t, err, "is running")
}
