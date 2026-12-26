// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package steam

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadStatusMissingFileReturnsZeroValue(t *testing.T) {
	s, err := LoadStatus(filepath.Join(t.TempDir(), "missing.json"))
	require.NoError(t, err, "LoadStatus")
	require.Empty(t, s.Account)
	require.False(t, s.AuthRequired)
}

func TestStatusSaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	want := Status{Account: "bob", AuthRequired: true, LastFailureAt: &now, LastFailureReason: FailureInvalidPassword}

	err := want.Save(path)
	require.NoError(t, err, "Save")
	got, err := LoadStatus(path)
	require.NoError(t, err, "LoadStatus")
	require.Equal(t, want.Account, got.Account)
	require.Equal(t, want.AuthRequired, got.AuthRequired)
	require.Equal(t, want.LastFailureReason, got.LastFailureReason)
	require.NotNil(t, got.LastFailureAt)
	require.True(t, got.LastFailureAt.Equal(now))
}

func TestLoadStatusInvalidJSONErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "status.json")
	err := os.WriteFile(path, []byte("not json"), 0o600)
	require.NoError(t, err, "WriteFile")
	_, err = LoadStatus(path)
	require.Error(t, err, "expected an error for invalid JSON")
}

func TestStatusSaveMissingParentDirErrors(t *testing.T) {
	s := Status{Account: "bob"}
	err := s.Save(filepath.Join(t.TempDir(), "missing-dir", "status.json"))
	require.Error(t, err, "expected an error when the parent directory does not exist")
}

func TestStatusRecordSuccessClearsAuthRequired(t *testing.T) {
	s := Status{Account: "bob", AuthRequired: true, LastFailureReason: FailureInvalidPassword}
	now := time.Now()
	s.Record("bob", Result{Success: true}, now)

	assert.False(t, s.AuthRequired, "AuthRequired should be cleared on a successful login")
	assert.Empty(t, s.LastFailureReason)
	require.NotNil(t, s.LastSuccessAt)
	assert.True(t, s.LastSuccessAt.Equal(now))
}

func TestStatusRecordAuthFailureSetsAuthRequired(t *testing.T) {
	s := Status{}
	now := time.Now()
	s.Record("bob", Result{Success: false, Reason: FailureInvalidPassword}, now)

	assert.True(t, s.AuthRequired, "expected AuthRequired to be set on an auth failure")
	require.NotNil(t, s.LastFailureAt)
	assert.True(t, s.LastFailureAt.Equal(now))
	assert.Equal(t, FailureInvalidPassword, s.LastFailureReason)
}

func TestStatusRecordTransientFailureDoesNotSetAuthRequired(t *testing.T) {
	s := Status{}
	s.Record("bob", Result{Success: false, Reason: FailureRateLimited}, time.Now())
	assert.False(t, s.AuthRequired, "a rate-limit failure should not require re-authentication")
}

func TestIsAuthFailure(t *testing.T) {
	authFailures := []FailureReason{
		FailureInvalidPassword, FailureGuardCodeMismatch, FailureAccountLogonDenied, FailureCachedCredentialsGone, FailureLoginPrompt,
	}
	for _, r := range authFailures {
		assert.True(t, IsAuthFailure(r), "IsAuthFailure(%v) = false, want true", r)
	}
	transient := []FailureReason{FailureRateLimited, FailureNoSubscription, FailureUnknown, ""}
	for _, r := range transient {
		assert.False(t, IsAuthFailure(r), "IsAuthFailure(%v) = true, want false", r)
	}
}

func TestStatusKeepsWhenTheLoginWasFirstRefused(t *testing.T) {
	first := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	refused := Result{Reason: FailureCachedCredentialsGone}
	var s Status
	s.Record("bob", refused, first)
	s.Record("bob", refused, first.Add(time.Hour))
	require.NotNil(t, s.AuthRequiredSince)
	assert.True(t, s.AuthRequiredSince.Equal(first), "the first refusal counts, not the last")

	s.Record("bob", Result{Reason: FailureRateLimited}, first.Add(2*time.Hour))
	assert.True(t, s.AuthRequired, "a rate limit does not repair the login")
	assert.Equal(t, FailureCachedCredentialsGone, s.AuthRequiredReason, "the reason of the refusal stays")

	s.Record("bob", Result{Success: true}, first.Add(3*time.Hour))
	assert.False(t, s.AuthRequired)
	assert.Nil(t, s.AuthRequiredSince)
	assert.Empty(t, s.AuthRequiredReason)

	s.RequireLogin(FailureUnknown, first.Add(4*time.Hour), first.Add(4*time.Hour))
	s.RequireLogin(FailureLoginPrompt, time.Time{}, first.Add(5*time.Hour))
	assert.True(t, s.AuthRequired)
	assert.True(t, s.AuthRequiredSince.Equal(first.Add(4*time.Hour)))
	assert.Equal(t, FailureUnknown, s.AuthRequiredReason)
}

func TestUpdateStatusLosesNoChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "steam-status.json")
	now := time.Now()
	require.NoError(t, UpdateStatus(path, func(s *Status) { s.RequireLogin(FailureLoginPrompt, now, now) }))

	// A login succeeds while another process is between its read and its write.
	second := make(chan error, 1)
	require.NoError(t, UpdateStatus(path, func(s *Status) {
		go func() {
			second <- UpdateStatus(path, func(s *Status) { s.Record("bob", Result{Success: true}, now) })
		}()
		select {
		case err := <-second: // not locked: this change is overwritten below
			second <- err
		case <-time.After(200 * time.Millisecond):
		}
		s.Record("bob", Result{Reason: FailureRateLimited}, now)
	}))
	require.NoError(t, <-second)
	s, err := LoadStatus(path)
	require.NoError(t, err)
	assert.False(t, s.AuthRequired, "the old state came back")
}

func TestUpdateStatusErrors(t *testing.T) {
	keep := func(*Status) {}
	path := filepath.Join(t.TempDir(), "s.json")
	require.Error(t, UpdateStatus(filepath.Join("/dev/null", "s.json"), keep), "no directory")
	require.NoError(t, os.Mkdir(path+".lock", 0o700))
	require.Error(t, UpdateStatus(path, keep), "no lock")
	require.NoError(t, os.Remove(path+".lock"))
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	require.Error(t, UpdateStatus(path, keep))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{", string(data), "a file that cannot be read is left alone")
}

func TestUpdateStatusCreatesTheDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "secrets", "s.json")
	require.NoError(t, UpdateStatus(path, func(s *Status) { s.Account = "bob" }))
	s, err := LoadStatus(path)
	require.NoError(t, err)
	assert.Equal(t, "bob", s.Account)
}

func TestARefusalFromBeforeTheLastSuccessDoesNotCount(t *testing.T) {
	success := time.Now()
	refused := Result{Reason: FailureLoginPrompt, Started: success.Add(-time.Second)}
	var s Status
	s.Record("bob", Result{Success: true}, success)
	s.Record("bob", refused, success.Add(time.Second))
	assert.False(t, s.AuthRequired, "this login began before the one that worked")
	assert.Equal(t, FailureLoginPrompt, s.LastFailureReason)

	refused.Started = success.Add(time.Second)
	s.Record("bob", refused, success.Add(2*time.Second))
	assert.True(t, s.AuthRequired)
}
