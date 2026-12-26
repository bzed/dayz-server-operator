// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package steam

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bzed/dayz-server-operator/internal/cache"
)

// Status is the persisted state of the Steam account's login session:
// what `dzo steam status` prints, and (once internal/monitor's Source is
// wired to a real backend by internal/instance) the source of
// dzo_steam_session_valid/dzo_steam_auth_required.
type Status struct {
	Account      string `json:"account"`
	AuthRequired bool   `json:"auth_required"`
	// AuthRequiredSince and AuthRequiredReason tell when and why Steam first refused the session;
	// later failures do not change them. A status written before dzo 0.14 has neither.
	AuthRequiredSince  *time.Time    `json:"auth_required_since,omitempty"`
	AuthRequiredReason FailureReason `json:"auth_required_reason,omitempty"`

	LastLoginAt       *time.Time    `json:"last_login_at,omitempty"`
	LastSuccessAt     *time.Time    `json:"last_success_at,omitempty"`
	LastFailureAt     *time.Time    `json:"last_failure_at,omitempty"`
	LastFailureReason FailureReason `json:"last_failure_reason,omitempty"`
}

// LoadStatus reads path's persisted Status. A missing file is not an
// error: it returns a zero Status, matching an account that has never
// logged in from this installation.
func LoadStatus(path string) (Status, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is the operator-configured steam status file, not external input
	if err != nil {
		if os.IsNotExist(err) {
			return Status{}, nil
		}
		return Status{}, fmt.Errorf("steam: read status %s: %w", path, err)
	}
	var s Status
	if err := json.Unmarshal(data, &s); err != nil {
		return Status{}, fmt.Errorf("steam: parse status %s: %w", path, err)
	}
	return s, nil
}

// Save writes s to path atomically (temp file + rename), mirroring
// internal/mission's manifest write pattern.
func (s Status) Save(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("steam: marshal status: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".steam-status-*.tmp")
	if err != nil {
		return fmt.Errorf("steam: create temp status: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) //nolint:errcheck // best-effort cleanup; the rename below removes it on success

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("steam: write temp status: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("steam: close temp status: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("steam: activate status: %w", err)
	}
	return nil
}

// UpdateStatus changes the Status in path. A lock covers the read and the write, so that a process that read
// an older state cannot undo what another one saved. It creates the directory of path.
func UpdateStatus(path string, edit func(*Status)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("steam: %w", err)
	}
	unlock, err := cache.Flock(path + ".lock")
	if err != nil {
		return fmt.Errorf("steam: lock status: %w", err)
	}
	defer unlock()
	s, err := LoadStatus(path)
	if err != nil {
		return err
	}
	edit(&s)
	return s.Save(path)
}

// Record updates s in place from a completed Run result, observed at now.
func (s *Status) Record(account string, result Result, now time.Time) {
	s.Account = account
	s.LastLoginAt = &now
	if result.Success {
		s.AuthRequired, s.AuthRequiredSince, s.AuthRequiredReason = false, nil, ""
		s.LastSuccessAt = &now
		s.LastFailureReason = ""
		return
	}
	s.LastFailureAt = &now
	s.LastFailureReason = result.Reason
	if IsAuthFailure(result.Reason) {
		s.RequireLogin(result.Reason, result.Started, now)
	}
}

// RequireLogin notes that a person must log in again. It keeps the time and the reason of the first call
// until a login succeeds. started is when the refused login began (zero: unknown): if another login worked
// after that, the session is valid again and the refusal is out of date.
func (s *Status) RequireLogin(reason FailureReason, started, now time.Time) {
	if s.AuthRequired || !started.IsZero() && s.LastSuccessAt != nil && s.LastSuccessAt.After(started) {
		return
	}
	s.AuthRequired, s.AuthRequiredSince, s.AuthRequiredReason = true, &now, reason
}

// IsAuthFailure reports whether reason means a human needs to
// re-authenticate (wrong password/code, an invalidated cached session), as
// opposed to a transient condition (rate limiting) that resolves on its
// own without a new login attempt. internal/product's job classifier
// reuses this to decide when to set the global steam_auth_required state
// (§C7) from a non-interactive steamcmd failure.
func IsAuthFailure(reason FailureReason) bool {
	switch reason {
	case FailureInvalidPassword, FailureGuardCodeMismatch, FailureAccountLogonDenied, FailureCachedCredentialsGone, FailureLoginPrompt:
		return true
	default:
		return false
	}
}
