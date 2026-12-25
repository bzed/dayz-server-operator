// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReloadOnSIGHUPRelaysTheSignalAndStops(t *testing.T) {
	reload, stop := reloadOnSIGHUP(t.Context())
	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGHUP))
	select {
	case <-reload:
	case <-time.After(10 * time.Second):
		require.Fail(t, "SIGHUP did not reach the reload channel")
	}
	stop() // waits for the relay goroutine; a second call is harmless
	stop()
}

func TestRelayHUPDropsASignalWhileOneIsPending(t *testing.T) {
	hup := make(chan os.Signal, 2)
	reload := make(chan struct{}, 1)
	hup <- syscall.SIGHUP
	hup <- syscall.SIGHUP
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { relayHUP(ctx, hup, reload); close(done) }()
	require.Eventually(t, func() bool { return len(hup) == 0 }, 10*time.Second, 5*time.Millisecond)
	cancel()
	<-done
	require.Len(t, reload, 1, "one pending reload, the second signal was dropped")
}

// hupArgs names the command that TestHUPHelper runs.
const hupArgs = "DZO_TEST_HUP_ARGS"

func TestHUPHelper(t *testing.T) {
	args := os.Getenv(hupArgs)
	if args == "" {
		t.Skip("only for TestAnEarlySIGHUPEndsNoService")
	}
	root := newRootCmd()
	root.SetArgs(strings.Fields(args))
	if root.Execute() != nil {
		os.Exit(3)
	}
}

// hupPending reports whether the kernel has a SIGHUP for a process that it did not get yet.
func hupPending(t *testing.T, pid int) bool {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	require.NoError(t, err)
	_, rest, ok := strings.Cut(string(b), "\nShdPnd:\t")
	require.True(t, ok, "no ShdPnd in the status")
	line, _, _ := strings.Cut(rest, "\n")
	set, err := strconv.ParseUint(line, 16, 64)
	require.NoError(t, err)
	return set&(1<<(syscall.SIGHUP-1)) != 0
}

// systemctl reload can come as soon as the process is there. Here it comes while the configuration is read, which
// is a pipe.
func TestAnEarlySIGHUPEndsNoService(t *testing.T) {
	for _, name := range []string{"serve", "web", "exporter"} {
		t.Run(name, func(t *testing.T) {
			cfg := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, syscall.Mkfifo(cfg, 0o600))
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHUPHelper$") //nolint:gosec // this test
			cmd.Env = append(os.Environ(), hupArgs+"="+name+" --config "+cfg)
			require.NoError(t, cmd.Start())
			f, err := os.OpenFile(cfg, os.O_WRONLY, 0) //nolint:gosec // as above; it waits for the reader
			require.NoError(t, err)
			require.NoError(t, cmd.Process.Signal(syscall.SIGHUP))
			// Else the command can be at its end, where it handles no signal any more, before it gets this one.
			require.Eventually(t, func() bool { return !hupPending(t, cmd.Process.Pid) }, 10*time.Second, time.Millisecond)
			_, _ = f.WriteString("paths: [\n") // which ends the command; nobody reads it if the signal did
			_ = f.Close()
			var exit *exec.ExitError
			require.ErrorAs(t, cmd.Wait(), &exit)
			assert.Equal(t, 3, exit.ExitCode(), exit.String())
		})
	}
}
