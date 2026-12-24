// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestSyncReloadsServe(t *testing.T) {
	e := newJobEnv(t, t.TempDir())
	reloads := func() int { return strings.Count(e.calls(), "--user reload dzo-serve.service\n") }
	sync := func(args ...string) string {
		t.Helper()
		out, err := runCmd(t, append(args, "--config", e.cfgPath)...)
		require.NoError(t, err, out)
		return out
	}
	sync("units", "sync")
	assert.Zero(t, reloads(), "dzo serve does not run")

	e.let("serve", true)
	out := sync("units", "sync")
	require.Contains(t, out, "units are up to date")
	assert.Equal(t, 1, reloads(), "also without a changed file, the site may have changed")

	e.mod("g2") // a unit changes, so there is a daemon-reload
	before := len(e.calls())
	sync("instance", "apply", "x")
	assert.Equal(t, 2, reloads())
	calls := e.calls()[before:]
	require.Contains(t, calls, "daemon-reload")
	assert.Less(t, strings.Index(calls, "daemon-reload"), strings.Index(calls, "reload dzo-serve.service"))

	sync("units", "sync", "--dry-run")
	sync("instance", "apply", "x", "--dry-run")
	assert.Equal(t, 2, reloads(), "not in a dry run")

	var p progress
	_, err := p.run(t.Context(), e.deploy(), jobs.Record{})
	require.NoError(t, err)
	assert.Equal(t, 3, reloads(), "the units step of a job")

	e.let("serve-reload-fails", true)
	out = sync("units", "sync")
	assert.Contains(t, out, "warning: reloading dzo-serve.service")
	assert.NotContains(t, e.calls(), "below the lock")
}
