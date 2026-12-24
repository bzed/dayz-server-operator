// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package jobs_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestMark(t *testing.T) {
	s := newStore(t)
	want := jobs.Mark{Since: at, By: "anna", Message: "disk", BootID: "boot", StartAfterReboot: true}
	require.NoError(t, s.SetMark("x", want))
	got, found, err := s.Mark("x")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, want, got)

	assert.Equal(t, filepath.Join(s.Dir, "maintenance", "x.json"), s.MarkPath("x"))
	b, err := os.ReadFile(s.MarkPath("x"))
	require.NoError(t, err)
	for _, k := range []string{`"since"`, `"by"`, `"message"`, `"boot_id"`, `"start_after_reboot"`} {
		assert.Contains(t, string(b), k)
	}

	require.NoError(t, s.ClearMark("x"))
	require.NoError(t, s.ClearMark("x"))
	_, found, err = s.Mark("x")
	require.NoError(t, err)
	assert.False(t, found)
}
