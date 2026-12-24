// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package instance

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/battleye"
)

type fakeCmd struct {
	got []string
	err error
}

func (f *fakeCmd) Command(_ context.Context, c string) (string, error) {
	f.got = append(f.got, c)
	return "", f.err
}

func TestShutdownWaitsForExit(t *testing.T) {
	c := &fakeCmd{}
	polls := 0
	ok, err := Shutdown(t.Context(), c, ShutdownOptions{
		Timeout: 10 * time.Second, Poll: time.Second, Sleep: func(time.Duration) {},
		Running: func(context.Context) (bool, error) { polls++; return polls < 4, nil },
	})
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c.got, 1)
	assert.Equal(t, "#shutdown", c.got[0])
}

func TestShutdownTimeoutLeavesTheKillToTheCaller(t *testing.T) {
	ok, err := Shutdown(t.Context(), &fakeCmd{}, ShutdownOptions{
		Timeout: 3 * time.Second, Poll: time.Second, Sleep: func(time.Duration) {},
		Running: func(context.Context) (bool, error) { return true, nil },
	})
	require.NoError(t, err)
	require.False(t, ok)
}

func TestShutdownRConFailureIsNoError(t *testing.T) {
	ok, err := Shutdown(t.Context(), &fakeCmd{err: errors.New("refused")}, ShutdownOptions{
		Running: func(context.Context) (bool, error) { return true, nil },
	})
	require.NoError(t, err)
	require.False(t, ok)
}

// Such a server took the login, and maybe the command: it may be saving. It gets the time of one that answered, and
// no more, else systemd would kill the command and the stop would end as a crash.
func TestShutdownOfAServerThatDoesNotAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		cmd     Commander
		timeout time.Duration // stop.timeout
		inspect time.Duration // how long a look at the process takes
		exits   time.Duration // 0 is never
		want    time.Duration
	}{
		"it exits":          {silentCmd{}, 0, 0, 15 * time.Second, 15 * time.Second},
		"it hangs":          {silentCmd{}, 0, 0, 0, 40 * time.Second},
		"with stop.timeout": {silentCmd{}, 10 * time.Minute, 0, 0, 10*time.Minute + 10*time.Second},
		// With the look before. No look ends in the instant of the timeout, or the order of the two would be open.
		"podman is slow":        {silentCmd{}, time.Minute, 3500 * time.Millisecond, 0, 73500 * time.Millisecond},
		"the connection breaks": {&fakeCmd{err: fmt.Errorf("x: %w", battleye.ErrConnectionLost)}, 0, 0, 5 * time.Second, 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				said := ""
				ok, err := Shutdown(t.Context(), tc.cmd, ShutdownOptions{
					Timeout: tc.timeout,
					Running: func(ctx context.Context) (bool, error) {
						select {
						case <-ctx.Done():
							return false, ctx.Err()
						case <-time.After(tc.inspect):
						}
						return tc.exits == 0 || time.Since(start) < tc.exits, nil
					},
					Log: func(f string, a ...any) { said += fmt.Sprintf(f, a...) },
				})
				require.NoError(t, err)
				assert.Equal(t, tc.exits > 0, ok)
				assert.Equal(t, tc.want, time.Since(start))
				assert.Contains(t, said, "it may have taken it")
				assert.Equal(t, tc.exits == 0, strings.Contains(said, "leaving it to the hard stop"))
			})
		})
	}
}

// silentCmd never answers.
type silentCmd struct{}

func (silentCmd) Command(ctx context.Context, _ string) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(time.Hour):
		return "", errors.New("systemd has killed the command")
	}
}

func TestShutdownNotRunningDoesNothing(t *testing.T) {
	c := &fakeCmd{}
	ok, err := Shutdown(t.Context(), c, ShutdownOptions{
		Running: func(context.Context) (bool, error) { return false, nil },
	})
	require.NoError(t, err, "ok=%v err=%v commands=%v", ok, err, c.got)
	require.True(t, ok, "ok=%v err=%v commands=%v", ok, err, c.got)
	require.Empty(t, c.got, "ok=%v err=%v commands=%v", ok, err, c.got)
}
