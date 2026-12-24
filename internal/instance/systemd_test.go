// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// showSystemctl returns a Lifecycle whose systemctl prints out and exits with code; its
// arguments are recorded in the returned file.
func showSystemctl(t testing.TB, out string, code int) (Lifecycle, string) {
	t.Helper()
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	data := filepath.Join(dir, "out")
	require.NoError(t, os.WriteFile(data, []byte(out), 0o600))
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + args + "\ncat " + data + "\nexit " + strconv.Itoa(code) + "\n"
	p := filepath.Join(dir, "systemctl")
	require.NoError(t, os.WriteFile(p, []byte(script), 0o755)) //nolint:gosec // test fixture, needs to run
	return Lifecycle{Command: p, UserMode: true}, args
}

func stateBlock(state string) string {
	return "Id=dzo-x.service\nLoadState=loaded\nActiveState=" + state + "\n"
}

func TestBootingServerIsRunning(t *testing.T) {
	for _, state := range []string{"activating", "reloading", "deactivating", "active"} {
		lc, args := showSystemctl(t, stateBlock(state), 0)
		got, err := lc.State(t.Context(), "x")
		require.NoError(t, err)
		assert.Equal(t, state, got)
		running, err := lc.IsRunning(t.Context(), "x")
		require.NoError(t, err)
		assert.True(t, running, "a unit in state %s runs", state)
		assert.Equal(t, []string{"--user", "show", "--timestamp=unix", "-p", "Id,LoadState,ActiveState,Job,NextElapseUSecRealtime,ExecStart", "dzo-x.service"}, readArgsFile(t, args))
	}
}

func TestDownStates(t *testing.T) {
	for _, state := range []string{"inactive", "failed"} {
		lc, _ := showSystemctl(t, stateBlock(state), 0)
		running, err := lc.IsRunning(t.Context(), "x")
		require.NoError(t, err)
		assert.False(t, running, state)
		assert.True(t, Down(state), state)
	}
	for _, state := range []string{"active", "activating", "deactivating", "reloading", "maintenance", ""} {
		assert.False(t, Down(state), state)
	}
	lc, _ := showSystemctl(t, "Failed to connect to bus\n", 1)
	_, err := lc.IsRunning(t.Context(), "x")
	require.ErrorContains(t, err, "Failed to connect to bus")
	lc, _ = showSystemctl(t, "", 0)
	_, err = lc.State(t.Context(), "x")
	require.Error(t, err, "no answer is not a state")
}

// After a boot a unit may wait for the network, with its start queued.
func TestAUnitWithAQueuedJobIsNotDown(t *testing.T) {
	for _, tc := range []struct{ state, job, want string }{
		{"inactive", "Job=4711\n", "queued"},
		{"failed", "Job=4711\n", "queued"},
		{"active", "Job=4711\n", "active"},
		{"activating", "Job=4711\n", "activating"},
		{"inactive", "Job=\n", "inactive"},
		{"inactive", "Job=0\n", "inactive"},
	} {
		lc, _ := showSystemctl(t, stateBlock(tc.state)+tc.job, 0)
		got, err := lc.State(t.Context(), "x")
		require.NoError(t, err)
		assert.Equal(t, tc.want, got, "%+v", tc)
		assert.Equal(t, tc.want == "inactive", Down(got), "%+v", tc)
	}
}

func TestUnitCommand(t *testing.T) {
	lc, _ := showSystemctl(t, "Id=u.service\nActiveState=activating\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo instance job x 12 ; ignore_errors=no ; pid=0 }\n", 0)
	state, command, err := lc.UnitCommand(t.Context(), "u.service")
	require.NoError(t, err)
	assert.Equal(t, "activating", state)
	assert.Equal(t, "/usr/bin/dzo instance job x 12", command)

	lc, _ = showSystemctl(t, "Id=u.service\nActiveState=inactive\n", 0)
	state, command, err = lc.UnitCommand(t.Context(), "u.service")
	require.NoError(t, err)
	assert.Equal(t, "inactive", state)
	assert.Empty(t, command)

	lc, _ = showSystemctl(t, "", 0)
	_, _, err = lc.UnitCommand(t.Context(), "u.service")
	require.Error(t, err)
}

const (
	timerBlock   = "Id=dzo-restart-x.timer\nLoadState=loaded\nNextElapseUSecRealtime=@1798164420\n\n"
	serviceBlock = "Id=dzo-restart-x.service\nLoadState=loaded\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart x --scheduled --minutes 30 --lock 7 --kick 3 ; ignore_errors=no ; start_time=[n/a] ; pid=0 }\n"
)

func TestNextRestartAddsTheLeadOfTheTimer(t *testing.T) {
	lc, args := showSystemctl(t, timerBlock+serviceBlock, 0)
	got, err := lc.NextRestart(t.Context(), "x")
	require.NoError(t, err)
	require.True(t, got.Known)
	assert.True(t, got.Next.Equal(time.Unix(1798164420, 0).Add(30*time.Minute)), "next = %v", got.Next)
	assert.Equal(t, []string{"--user", "show", "--timestamp=unix", "-p", "Id,LoadState,ActiveState,Job,NextElapseUSecRealtime,ExecStart", "dzo-restart-x.timer", "dzo-restart-x.service"}, readArgsFile(t, args))
}

func TestNextRestartWithoutATimer(t *testing.T) {
	lc, _ := showSystemctl(t, "Id=dzo-restart-x.timer\nLoadState=not-found\nNextElapseUSecRealtime=\n\nId=dzo-restart-x.service\nLoadState=not-found\n", 0)
	got, err := lc.NextRestart(t.Context(), "x")
	require.NoError(t, err)
	assert.True(t, got.Known)
	assert.True(t, got.Next.IsZero())
}

func TestNextRestartUnknown(t *testing.T) {
	lc, _ := showSystemctl(t, "Failed to connect to bus\n", 1)
	got, err := lc.NextRestart(t.Context(), "x")
	require.Error(t, err)
	assert.False(t, got.Known)

	lc, _ = showSystemctl(t, "", 0)
	got, err = lc.NextRestart(t.Context(), "x")
	require.Error(t, err, "no answer about the timer")
	assert.False(t, got.Known)

	for what, out := range map[string]string{
		"no next elapse":    "Id=dzo-restart-x.timer\nLoadState=loaded\nNextElapseUSecRealtime=\n\n" + serviceBlock,
		"masked timer":      "Id=dzo-restart-x.timer\nLoadState=masked\nNextElapseUSecRealtime=\n\n" + serviceBlock,
		"not a unix time":   "Id=dzo-restart-x.timer\nLoadState=loaded\nNextElapseUSecRealtime=Thu 2026-12-24\n\n" + serviceBlock,
		"no service":        timerBlock + "Id=dzo-restart-x.service\nLoadState=not-found\n",
		"lead out of range": timerBlock + "Id=dzo-restart-x.service\nLoadState=loaded\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart x --minutes 1441 ; }\n",
		"lead not a number": timerBlock + "Id=dzo-restart-x.service\nLoadState=loaded\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart x --minutes soon ; }\n",
	} {
		lc, _ := showSystemctl(t, out, 0)
		got, err := lc.NextRestart(t.Context(), "x")
		require.NoError(t, err, what)
		assert.False(t, got.Known, what)
		assert.True(t, got.Next.IsZero(), what)
	}
}

func TestNextRestartOldTimerWithoutMinutes(t *testing.T) {
	lc, _ := showSystemctl(t, timerBlock+"Id=dzo-restart-x.service\nLoadState=loaded\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart x --scheduled ; ignore_errors=no }\n", 0)
	got, err := lc.NextRestart(t.Context(), "x")
	require.NoError(t, err)
	assert.False(t, got.Known)
	assert.True(t, got.Next.IsZero(), "never a guess")
}

// systemd 257 ignores --timestamp=unix for NextElapseUSecRealtime and prints a date.
func TestNextRestartReadsTheDateOfSystemd257(t *testing.T) {
	want := time.Unix(1798164420, 0).Add(30 * time.Minute)
	date := time.Unix(1798164420, 0).UTC().Format("Mon 2006-01-02 15:04:05") + " UTC"
	for _, elapse := range []string{"@1798164420", date} {
		lc, _ := showSystemctl(t, strings.Replace(timerBlock, "@1798164420", elapse, 1)+serviceBlock, 0)
		got, err := lc.NextRestart(t.Context(), "x")
		require.NoError(t, err)
		require.True(t, got.Known, elapse)
		assert.True(t, got.Next.Equal(want), "%s: next = %v", elapse, got.Next)
	}
	for _, elapse := range []string{"Fri 2026-12-25 05:00:00 CET", "Fri 2026-12-25 05:00:00", "Fri 2026-12-25 05:00:00 +0100", "n/a"} {
		lc, _ := showSystemctl(t, strings.Replace(timerBlock, "@1798164420", elapse, 1)+serviceBlock, 0)
		got, err := lc.NextRestart(t.Context(), "x")
		require.NoError(t, err)
		assert.False(t, got.Known, elapse)
	}
}

func TestShowAsksForUTC(t *testing.T) {
	t.Setenv("TZ", "Europe/Berlin")
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/4242")
	p := filepath.Join(t.TempDir(), "systemctl")
	script := "#!/bin/sh\necho \"ActiveState=$TZ,$LC_ALL,$XDG_RUNTIME_DIR\"\n"
	require.NoError(t, os.WriteFile(p, []byte(script), 0o755)) //nolint:gosec // test fixture, needs to run
	got, err := Lifecycle{Command: p}.State(t.Context(), "x")
	require.NoError(t, err)
	assert.Equal(t, "UTC,C,/run/user/4242", got)
}
