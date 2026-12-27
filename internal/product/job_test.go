// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package product

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/config"
	"github.com/bzed/dayz-server-operator/internal/steam"
)

// writeFakeSteamcmd writes a shell script that scripts steamcmd for a job
// to drive. Each job runs the fake binary twice - once via ensureLoggedIn
// for a bare "+login <account> +quit", and again with the job's own
// arguments - so the script branches on "$*" to only print job-specific
// lines when job-specific args are actually present, the same way real
// steamcmd would never mention app_update/workshop_download_item during a
// plain login check. Real steamcmd output for these operations is not
// verified against a live account from this environment; the success line
// quoted here ("Success. Downloaded item <id>") is taken directly from the
// plan's record of the legacy tool's own detection logic, and the
// app_update line is widely documented steamcmd usage - see the package
// doc comment.
func writeFakeSteamcmd(t testing.TB, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-steamcmd.sh")
	err := os.WriteFile(path, []byte("#!/bin/sh\necho \"Waiting for user info...OK\"\n"+script), 0o755)
	require.NoError(t, err, "write fake steamcmd")
	return path
}

// writeFakeSteamcmdNoLogin is like writeFakeSteamcmd but for scripts that
// need to control the login line themselves (e.g. simulating a rejected
// cached session).
func writeFakeSteamcmdNoLogin(t testing.TB, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-steamcmd.sh")
	err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755)
	require.NoError(t, err, "write fake steamcmd")
	return path
}

func TestRunAppUpdateSuccess(t *testing.T) {
	script := writeFakeSteamcmd(t, `
case "$*" in
  *app_update*) echo "Success! App '223350' fully installed." ;;
esac
`)
	result, err := RunAppUpdate(t.Context(), AppUpdateOptions{
		Command: script, Account: "bob", AppID: 223350, InstallDir: t.TempDir(), Validate: true,
	})
	require.NoError(t, err, "RunAppUpdate")
	require.True(t, result.Success, "result = %+v", result)
	require.False(t, result.AuthRequired, "result = %+v", result)
}

func TestRunAppUpdateAuthRequired(t *testing.T) {
	// A stale cached session can be rejected outright, with no prompt at
	// all - this must be classified as AuthRequired just like a declined
	// prompt (see ensureLoggedIn's doc comment). No prompt also means no
	// blocked "read" left over in the fake steamcmd for Run's cleanup to
	// wait out, so this stays fast.
	script := writeFakeSteamcmdNoLogin(t, `
echo "FAILED (Invalid Password)"
`)
	result, err := RunAppUpdate(t.Context(), AppUpdateOptions{
		Command: script, Account: "bob", AppID: 223350, InstallDir: t.TempDir(),
	})
	require.NoError(t, err, "RunAppUpdate")
	require.True(t, result.AuthRequired, "result = %+v, want AuthRequired", result)
	require.False(t, result.Success, "result = %+v, want AuthRequired", result)
}

func TestRunAppUpdateMissingOptionsErrors(t *testing.T) {
	_, err := RunAppUpdate(t.Context(), AppUpdateOptions{})
	require.Error(t, err)
}

func TestRunAppUpdateFailureWithoutSuccessMarker(t *testing.T) {
	script := writeFakeSteamcmd(t, `
case "$*" in
  *app_update*)
    echo "ERROR! Failed to install app '223350' (No space left on device)"
    exit 7
    ;;
esac
`)
	result, err := RunAppUpdate(t.Context(), AppUpdateOptions{
		Command: script, Account: "bob", AppID: 223350, InstallDir: t.TempDir(),
	})
	require.NoError(t, err, "RunAppUpdate")
	require.False(t, result.Success, "result = %+v, want a plain (non-auth) failure", result)
	require.False(t, result.AuthRequired, "result = %+v, want a plain (non-auth) failure", result)
}

func TestRunAppUpdateBetaBranch(t *testing.T) {
	var gotArgs string
	script := writeFakeSteamcmd(t, `
case "$*" in
  *app_update*)
    echo "$@" > "$(dirname "$0")/args.txt"
    echo "Success! App '1042420' fully installed."
    ;;
esac
`)
	dir := filepath.Dir(script)
	result, err := RunAppUpdate(t.Context(), AppUpdateOptions{
		Command: script, Account: "bob", AppID: 1042420, InstallDir: t.TempDir(),
		BetaBranch: "experimental", BetaPassword: "s3cr3t",
	})
	require.NoError(t, err, "RunAppUpdate")
	require.True(t, result.Success, "result = %+v", result)
	data, err := os.ReadFile(filepath.Join(dir, "args.txt")) //nolint:gosec // test fixture path under t.TempDir()
	require.NoError(t, err, "read args.txt")
	gotArgs = string(data)
	for _, want := range []string{"-beta", "experimental", "-betapassword", "s3cr3t"} {
		assert.True(t, contains(gotArgs, want), "args = %q, want it to contain %q", gotArgs, want)
	}
}

func contains(s, substr string) bool { return containsFold(s, substr) }

func TestRunWorkshopDownloadAllSucceed(t *testing.T) {
	script := writeFakeSteamcmd(t, `
case "$*" in
  *workshop_download_item*)
    echo "Success. Downloaded item 111111 to..."
    echo "Success. Downloaded item 222222 to..."
    ;;
esac
`)
	result, err := RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{
		Command: script, Account: "bob", WorkshopAppID: 221100, ItemIDs: []uint64{111111, 222222},
	})
	require.NoError(t, err, "RunWorkshopDownload")
	require.True(t, result.Success, "result = %+v", result)
	require.Empty(t, result.FailedItems)
}

func TestRunWorkshopDownloadPartialFailure(t *testing.T) {
	script := writeFakeSteamcmd(t, `
case "$*" in
  *workshop_download_item*)
    echo "Success. Downloaded item 111111 to..."
    echo "ERROR! Download item 222222 failed (Failure)."
    ;;
esac
`)
	result, err := RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{
		Command: script, Account: "bob", WorkshopAppID: 221100, ItemIDs: []uint64{111111, 222222},
	})
	require.NoError(t, err, "RunWorkshopDownload")
	require.False(t, result.Success, "result = %+v, want Success=false", result)
	msg, ok := result.FailedItems[222222]
	require.True(t, ok, "FailedItems[222222] = %q, ok=%v", msg, ok)
	assert.NotEmpty(t, msg, "FailedItems[222222] = %q, ok=%v", msg, ok)
	_, ok = result.FailedItems[111111]
	assert.False(t, ok, "111111 should not be in FailedItems: %+v", result.FailedItems)
}

func TestRunWorkshopDownloadMissingResultLineCountsAsFailed(t *testing.T) {
	script := writeFakeSteamcmd(t, `
case "$*" in
  *workshop_download_item*) echo "Success. Downloaded item 111111 to..." ;;
esac
`)
	result, err := RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{
		Command: script, Account: "bob", WorkshopAppID: 221100, ItemIDs: []uint64{111111, 333333},
	})
	require.NoError(t, err, "RunWorkshopDownload")
	require.False(t, result.Success, "result = %+v, want Success=false", result)
	_, ok := result.FailedItems[333333]
	assert.True(t, ok, "expected 333333 (no result line) to be marked failed: %+v", result.FailedItems)
}

func TestRunWorkshopDownloadAuthRequired(t *testing.T) {
	script := writeFakeSteamcmdNoLogin(t, `
echo "FAILED (Invalid Password)"
`)
	result, err := RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{
		Command: script, Account: "bob", WorkshopAppID: 221100, ItemIDs: []uint64{111111},
	})
	require.NoError(t, err, "RunWorkshopDownload")
	require.True(t, result.AuthRequired, "result = %+v, want AuthRequired", result)
}

func TestRunWorkshopDownloadMissingOptionsErrors(t *testing.T) {
	_, err := RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{})
	require.Error(t, err)
}

func TestRunAppUpdateMissingBinaryErrors(t *testing.T) {
	_, err := RunAppUpdate(t.Context(), AppUpdateOptions{
		Command: filepath.Join(t.TempDir(), "does-not-exist"), Account: "bob", AppID: 1, InstallDir: t.TempDir(),
	})
	require.Error(t, err)
}

func TestExtractItemID(t *testing.T) {
	id, ok := extractItemID("success. downloaded item 123456 to /foo", "downloaded item")
	require.True(t, ok, "id=%d ok=%v, want 123456/true", id, ok)
	assert.Equal(t, uint64(123456), id, "id=%d ok=%v, want 123456/true", id, ok)
	_, ok = extractItemID("no marker here", "downloaded item")
	assert.False(t, ok, "expected ok=false when marker is absent")
	_, ok = extractItemID("downloaded item notanumber", "downloaded item")
	assert.False(t, ok, "expected ok=false when what follows isn't numeric")
}

func TestEveryLoginIsReported(t *testing.T) {
	check := func(script string) (steam.Result, error) {
		var seen []steam.Result
		in := &Installer{CacheRoot: t.TempDir(), Command: script, Account: "bob", OnLogin: func(r steam.Result) { seen = append(seen, r) }}
		err := in.CheckLogin(t.Context())
		require.Len(t, seen, 1)
		return seen[0], err
	}

	r, err := check(writeFakeSteamcmd(t, ""))
	require.NoError(t, err)
	assert.True(t, r.Success)

	r, err = check(writeFakeSteamcmdNoLogin(t, "echo 'FAILED (Invalid Password)'\n"))
	require.ErrorIs(t, err, steam.ErrAuthRequired)
	assert.Equal(t, steam.FailureInvalidPassword, r.Reason)

	// steamcmd asks for the password: there is no session
	r, err = check(writeFakeSteamcmdNoLogin(t, "printf 'password: '\nsleep 0.3\n"))
	require.ErrorIs(t, err, steam.ErrAuthRequired)
	assert.Equal(t, steam.FailureLoginPrompt, r.Reason)

	// neither says anything about the session
	for _, line := range []string{"FAILED (Rate Limit Exceeded)", "no connection"} {
		_, err = check(writeFakeSteamcmdNoLogin(t, "echo '"+line+"'\n"))
		require.Error(t, err, line)
		require.NotErrorIs(t, err, steam.ErrAuthRequired, line)
	}
}

func TestARateLimitNeedsNoNewLogin(t *testing.T) {
	script := writeFakeSteamcmdNoLogin(t, "echo 'FAILED (Rate Limit Exceeded)'\n")
	res, err := RunAppUpdate(t.Context(), AppUpdateOptions{Command: script, Account: "bob", AppID: 1, InstallDir: t.TempDir()})
	require.ErrorContains(t, err, "rate_limited")
	require.NotErrorIs(t, err, steam.ErrAuthRequired)
	assert.False(t, res.AuthRequired)
}

func TestALoginThatExpiresDuringTheJobIsReported(t *testing.T) {
	for output, want := range map[string]steam.FailureReason{
		"FAILED (Invalid Password)": steam.FailureInvalidPassword,
		"Logging in user 'bob' to Steam Public...FAILED (Account Logon Denied)": steam.FailureAccountLogonDenied,
		"FAILED (Two-factor code mismatch)":                                     steam.FailureGuardCodeMismatch,
		"Cached credentials not found.\n\npassword: ":                           steam.FailureLoginPrompt,
	} {
		t.Run(output, func(t *testing.T) {
			seen, app, mods := expireDuringTheJob(t, output)
			assert.True(t, app.AuthRequired)
			assert.True(t, mods.AuthRequired)
			require.Len(t, seen, 4)
			for _, i := range []int{1, 3} {
				assert.False(t, seen[i].Success)
				assert.Equal(t, want, seen[i].Reason)
			}
		})
	}
}

func TestAFailedDownloadIsNoRefusedLogin(t *testing.T) {
	for _, output := range []string{
		"FAILED (Rate Limit Exceeded)",
		"ERROR! Download item 1 failed (Access Denied).",
		"ERROR! Failed to install app '1' (No subscription)",
	} {
		t.Run(output, func(t *testing.T) {
			seen, app, mods := expireDuringTheJob(t, output)
			assert.False(t, app.AuthRequired)
			assert.False(t, mods.AuthRequired)
			assert.Len(t, seen, 2, "only the two logins before the jobs")
		})
	}
}

// expireDuringTheJob runs both jobs with a login that works, then steamcmd prints output in the job itself.
func expireDuringTheJob(t *testing.T, output string) (seen []steam.Result, app, mods JobResult) {
	t.Helper()
	text := filepath.Join(t.TempDir(), "output")
	require.NoError(t, os.WriteFile(text, []byte(output), 0o600))
	script := writeFakeSteamcmdNoLogin(t, `
case "$*" in
  *app_update*|*workshop_download_item*) cat "`+text+`" ;;
  *) echo "Waiting for user info...OK" ;;
esac
`)
	see := func(r steam.Result) { seen = append(seen, r) }
	app, err := RunAppUpdate(t.Context(), AppUpdateOptions{Command: script, Account: "bob", AppID: 1, InstallDir: t.TempDir(), OnLogin: see})
	require.NoError(t, err)
	mods, err = RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{Command: script, Account: "bob", WorkshopAppID: 1, ItemIDs: []uint64{1}, OnLogin: see})
	require.NoError(t, err)
	return seen, app, mods
}

func TestTheLoginCheckDoesNotWaitForAnotherJob(t *testing.T) {
	in := &Installer{CacheRoot: t.TempDir(), Command: writeFakeSteamcmd(t, ""), Account: "bob"}
	unlock, err := in.lockSteam(t.Context())
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- in.CheckLogin(t.Context()) }()
	require.Eventually(t, func() bool { return len(done) > 0 }, 10*time.Second, 10*time.Millisecond, "CheckLogin waits for the other job")
	require.ErrorIs(t, <-done, ErrSteamBusy)
	unlock()
	require.NoError(t, in.CheckLogin(t.Context()))
}

func TestALoginReportsWhenItStarted(t *testing.T) {
	before := time.Now()
	seen, _, _ := expireDuringTheJob(t, "FAILED (Invalid Password)")
	last := before
	for _, r := range seen {
		assert.False(t, r.Started.Before(last), "%v", r)
		last = r.Started
	}
}

// TestRunWorkshopDownloadTellsEveryItem reports the items that steamcmd begins, so that a caller with
// a record can show how far the download is.
func TestRunWorkshopDownloadTellsEveryItem(t *testing.T) {
	script := writeFakeSteamcmd(t, `
case "$*" in
  *workshop_download_item*)
    echo "Downloading item 111111 ..."
    echo "Success. Downloaded item 111111 to..."
    printf 'Downloading item 222222'
    sleep 0.1
    printf ' ...\n'
    echo "Success. Downloaded item 222222 to..."
    ;;
esac
`)
	var mu sync.Mutex
	var seen []uint64
	result, err := RunWorkshopDownload(t.Context(), WorkshopDownloadOptions{
		Command: script, Account: "bob", WorkshopAppID: 221100, ItemIDs: []uint64{111111, 222222},
		OnItem: func(id uint64) { mu.Lock(); seen = append(seen, id); mu.Unlock() },
	})
	require.NoError(t, err, "RunWorkshopDownload")
	require.True(t, result.Success, "result = %+v", result)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []uint64{111111, 222222}, seen, "a line that two writes complete is still one item")
	assert.Contains(t, result.Log, "Downloading item 111111", "the whole log stays")
}

func TestJobsNeedTheirDirectory(t *testing.T) {
	in := &Installer{CacheRoot: "/dev/null", Command: writeFakeSteamcmd(t, ""), Account: "bob"}
	require.Error(t, in.CheckLogin(t.Context()))
	_, err := in.InstallProduct(t.Context(), "x", config.Product{AppID: 1}, false)
	require.Error(t, err)

	in.CacheRoot = t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(in.CacheRoot, "steamcmd", ".lock"), 0o750))
	err = in.CheckLogin(t.Context())
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrSteamBusy)
}
