// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/cache"
	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/steam"
)

func writeFakeSteamcmdCmd(t testing.TB, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-steamcmd.sh")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755), "write fake steamcmd") //nolint:gosec // test fixture, fixed 0755 mode
	return path
}

func runCmdWithStdin(t testing.TB, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := newRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestSteamLoginSuccess(t *testing.T) {
	script := writeFakeSteamcmdCmd(t, `
printf 'password: '
read pass
echo ""
echo "Waiting for user info...OK"
`)
	statusFile := filepath.Join(t.TempDir(), "status.json")

	out, err := runCmdWithStdin(t, "s3cr3t\n", "steam", "login",
		"--user", "bob", "--command", script, "--status-file", statusFile)
	require.NoError(t, err, "steam login: %s", out)
	assert.Contains(t, out, "login OK")

	statusOut, err := runCmdWithStdin(t, "", "steam", "status", "--status-file", statusFile)
	require.NoError(t, err, "steam status: %s", statusOut)
	assert.Contains(t, statusOut, "account:       bob", "status output")
	assert.Contains(t, statusOut, "auth required: false", "status output")
}

func TestSteamLoginFailureSetsAuthRequired(t *testing.T) {
	script := writeFakeSteamcmdCmd(t, `
printf 'password: '
read pass
echo ""
echo "FAILED (Invalid Password)"
`)
	statusFile := filepath.Join(t.TempDir(), "status.json")

	_, err := runCmdWithStdin(t, "wrong\n", "steam", "login",
		"--user", "bob", "--command", script, "--status-file", statusFile)
	require.Error(t, err, "expected an error for a failed login")

	statusOut, err := runCmdWithStdin(t, "", "steam", "status", "--status-file", statusFile)
	require.NoError(t, err, "steam status: %s", statusOut)
	assert.Contains(t, statusOut, "auth required: true", "status output")
	assert.Contains(t, statusOut, "invalid_password", "status output, want the failure reason")
}

func TestSteamStatusNoLoginRecorded(t *testing.T) {
	out, err := runCmdWithStdin(t, "", "steam", "status", "--status-file", filepath.Join(t.TempDir(), "missing.json"))
	require.NoError(t, err, "steam status")
	assert.Contains(t, out, "no login recorded yet")
}

func TestSteamLoginRequiresUser(t *testing.T) {
	_, err := runCmdWithStdin(t, "", "steam", "login", "--status-file", filepath.Join(t.TempDir(), "status.json"))
	require.Error(t, err, "expected an error for a missing --user flag")
}

func TestSteamStatusFallsBackToConfigWithoutStatusFile(t *testing.T) {
	_, err := runCmdWithStdin(t, "", "steam", "status", "--config", "/nonexistent/config.yaml")
	require.Error(t, err, "expected an error resolving the status path from a missing config file")
}

func TestSteamLoginGuardCode(t *testing.T) {
	script := writeFakeSteamcmdCmd(t, `
printf 'password: '
read pass
echo ""
printf 'Steam Guard code: '
read code
echo ""
echo "Waiting for user info...OK"
`)
	statusFile := filepath.Join(t.TempDir(), "status.json")

	out, err := runCmdWithStdin(t, "s3cr3t\n123456\n", "steam", "login",
		"--user", "bob", "--command", script, "--status-file", statusFile)
	require.NoError(t, err, "steam login: %s", out)
	assert.Contains(t, out, "login OK")
}

// A login whose final output the marker table does not recognise is confirmed against the cached
// session before it is reported as failed.
func TestSteamLoginUnrecognisedOutputRechecksCachedSession(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "logged-in")
	script := writeFakeSteamcmdCmd(t, `
if [ -e `+marker+` ]; then
	echo "Waiting for user info...OK"
	exit 0
fi
printf 'password: '
read pass
echo ""
touch `+marker+`
echo "something steamcmd never said before"
`)
	statusFile := filepath.Join(t.TempDir(), "status.json")

	out, err := runCmdWithStdin(t, "s3cr3t\n", "steam", "login",
		"--user", "bob", "--command", script, "--status-file", statusFile)
	require.NoError(t, err, "steam login: %s", out)
	assert.Contains(t, out, "login OK")
	assert.NotContains(t, out, "login failed")
}

func TestSteamLoginAppConfirmWaiting(t *testing.T) {
	script := writeFakeSteamcmdCmd(t, `
printf 'password: '
read pass
echo ""
echo "Please confirm this login in the Steam Mobile app..."
sleep 0.05
echo "Waiting for user info...OK"
`)
	statusFile := filepath.Join(t.TempDir(), "status.json")

	out, err := runCmdWithStdin(t, "s3cr3t\n", "steam", "login",
		"--user", "bob", "--command", script, "--status-file", statusFile)
	require.NoError(t, err, "steam login: %s", out)
	assert.Contains(t, out, "waiting", "want the app-confirmation notice")
}

func TestSteamLoginPassthrough(t *testing.T) {
	script := writeFakeSteamcmdCmd(t, `
echo "Logging in user 'bob' to Steam Public..."
echo "Waiting for user info...OK"
`)
	out, err := runCmdWithStdin(t, "", "steam", "login",
		"--user", "bob", "--command", script, "--passthrough")
	require.NoError(t, err, "steam login --passthrough: %s", out)
	assert.Contains(t, out, "Waiting for user info...OK", "want steamcmd's raw output copied through")
}

func TestSteamLoginMissingCommandErrors(t *testing.T) {
	statusFile := filepath.Join(t.TempDir(), "status.json")
	_, err := runCmdWithStdin(t, "s3cr3t\n", "steam", "login",
		"--user", "bob", "--command", filepath.Join(t.TempDir(), "does-not-exist"), "--status-file", statusFile)
	require.Error(t, err, "expected an error for a missing steamcmd binary")
}

// loginState reads what the commands recorded about the login.
func (e *installEnv) loginState(t testing.TB) steam.Status {
	t.Helper()
	s, err := steam.LoadStatus(filepath.Join(e.data, "secrets", "steam-status.json"))
	require.NoError(t, err)
	return s
}

func (e *installEnv) steamSays(t testing.TB, text string) {
	t.Helper()
	writeFile(t, e.steamcmd, "#!/bin/sh\nprintf '"+text+"'\nsleep 0.2\n")
}

// noSession is what steamcmd prints when it has no valid session.
const noSession = `Cached credentials not found.\n\npassword: `

func TestEverySteamcmdRunRecordsTheLogin(t *testing.T) {
	for _, args := range [][]string{{"product", "install", "dayz-stable"}, {"mod", "update"}, {"update", "check"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			e := newInstallEnv(t)
			good := readFile(t, e.steamcmd)
			e.steamSays(t, noSession)
			_, _ = e.run(t, args...)
			s := e.loginState(t)
			assert.True(t, s.AuthRequired)
			assert.NotNil(t, s.AuthRequiredSince)
			assert.Equal(t, steam.FailureLoginPrompt, s.AuthRequiredReason)
			assert.Equal(t, "bob", s.Account)
			out, err := runCmd(t, "steam", "status", "--config", e.cfg)
			require.NoError(t, err)
			assert.Regexp(t, `auth required: true since \S+ \(login_prompt\)`, out)

			// a download by hand that works shows that the login is back
			writeFile(t, e.steamcmd, good)
			out, err = e.run(t, "product", "install", "dayz-stable")
			require.NoError(t, err, out)
			s = e.loginState(t)
			assert.False(t, s.AuthRequired)
			assert.NotNil(t, s.LastSuccessAt)
		})
	}
}

func TestARateLimitIsRecordedButAsksForNoLogin(t *testing.T) {
	e := newInstallEnv(t)
	e.steamSays(t, `FAILED (Rate Limit Exceeded)\n`)
	out, err := e.run(t, "product", "install", "dayz-stable")
	require.Error(t, err)
	assert.NotContains(t, out, "dzo steam login")
	s := e.loginState(t)
	assert.False(t, s.AuthRequired)
	assert.Equal(t, steam.FailureRateLimited, s.LastFailureReason)
}

func TestTheUpdateCheckTestsTheLoginWhenNothingIsToDownload(t *testing.T) {
	e := newInstallEnv(t)
	out, err := e.run(t, "mod", "update")
	require.NoError(t, err, out)
	e.steamSays(t, noSession)
	out, err = e.run(t, "update", "check")
	require.NoError(t, err, out)
	assert.Contains(t, out, "paused: Steam wants a login")
	assert.True(t, e.loginState(t).AuthRequired)
}

func TestTheUpdateCheckTestsTheLoginOnce(t *testing.T) {
	e := newInstallEnv(t)
	logins := func() int {
		data, _ := os.ReadFile(filepath.Join(e.fake, "calls"))
		return strings.Count(string(data), "+login bob +quit")
	}
	out, err := e.run(t, "update", "check") // downloads the mod, which logs in
	require.NoError(t, err, out)
	assert.Equal(t, 1, logins(), "the login of the download is enough")
	assert.NotNil(t, e.loginState(t).LastSuccessAt)
}

func TestTheUpdateCheckTestsTheLoginAfterAFailedLookup(t *testing.T) {
	e := newInstallEnv(t)
	out, err := e.run(t, "mod", "update")
	require.NoError(t, err, out)
	details := steamDetails
	t.Cleanup(func() { steamDetails = details })
	steamDetails = func(context.Context, []uint64) (map[uint64]product.FileDetails, error) {
		return nil, errors.New("the Web API is down")
	}

	before := e.loginState(t).LastSuccessAt
	out, err = e.run(t, "update", "check") // a login that works does not hide the failed lookup
	require.NoError(t, err, out)
	assert.Contains(t, out, "the Web API is down")
	assert.NotEqual(t, before, e.loginState(t).LastSuccessAt)
}

func TestTheUpdateCheckSeesAnExpiredLoginAfterAFailedLookup(t *testing.T) {
	e := newInstallEnv(t)
	details := steamDetails
	t.Cleanup(func() { steamDetails = details })
	steamDetails = func(context.Context, []uint64) (map[uint64]product.FileDetails, error) {
		return nil, errors.New("the Web API is down")
	}
	e.steamSays(t, noSession)
	out, err := e.run(t, "update", "check")
	require.NoError(t, err, out)
	assert.Contains(t, out, "paused: Steam wants a login")
	assert.True(t, e.loginState(t).AuthRequired)
}

func TestTheUpdateCheckDoesNotWaitForAnotherSteamcmd(t *testing.T) {
	e := newInstallEnv(t)
	out, err := e.run(t, "mod", "update")
	require.NoError(t, err, out)
	unlock, err := cache.Flock(filepath.Join(e.data, "cache", "steamcmd", ".lock"))
	require.NoError(t, err)
	timer := time.AfterFunc(20*time.Second, unlock) // without the fix the check waits: let it end
	out, err = e.run(t, "update", "check")
	require.True(t, timer.Stop(), "the update check waited for the other job")
	unlock()
	require.NoError(t, err, out)
	assert.Contains(t, out, "another steamcmd job runs")
	assert.NotContains(t, out, "refresh failed")
}

func TestAnUpdateCheckDoesNotUndoALoginThatWorkedMeanwhile(t *testing.T) {
	e := newInstallEnv(t)
	out, err := e.run(t, "mod", "update")
	require.NoError(t, err, out)
	good := filepath.Join(t.TempDir(), "steamcmd")
	writeFile(t, good, "#!/bin/sh\necho 'Logged in OK'\n")
	require.NoError(t, os.Chmod(good, 0o755)) //nolint:gosec // fixture

	// steamcmd refuses the session, but before it says so `dzo steam login` ends well.
	started, loggedIn := filepath.Join(e.fake, "started"), filepath.Join(e.fake, "loggedin")
	writeFile(t, e.steamcmd, "#!/bin/sh\n: >"+started+"\nwhile [ ! -e "+loggedIn+" ]; do sleep 0.02; done\nprintf '"+noSession+"'\nsleep 0.2\n")
	login := make(chan error, 1)
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(started); err == nil {
				break
			}
			<-time.After(20 * time.Millisecond)
		}
		_, err := runCmd(t, "steam", "login", "--user", "bob", "--command", good, "--config", e.cfg)
		_ = os.WriteFile(loggedIn, nil, 0o600)
		login <- err
	}()
	out, err = e.run(t, "update", "check")
	require.NoError(t, <-login)
	require.NoError(t, err, out)
	assert.False(t, e.loginState(t).AuthRequired, "the login that worked is newer")
}
