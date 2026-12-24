// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"time"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// SetRestart sets what the status says about the restarts of the server. It does not need the mod: a server
// that is down or has no mod has this part too. A change is announced at once. s must not change any more.
func (h *Hub) SetRestart(s jobs.State) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.restart != nil && h.restart.Same(s) {
		return
	}
	h.restart = &s
	h.emit("status", h.statusLocked())
}

// nextRestart is when the server restarts next: by the job that runs, or else by its schedule. While a stop
// runs there is none, since the schedule skips a server in maintenance.
func nextRestart(s *jobs.State) *time.Time {
	if s == nil {
		return nil
	}
	if j := s.Job; j != nil && !j.Final() {
		switch {
		case j.Kind == jobs.KindStop:
			return nil
		case j.Kind == jobs.KindRestart && !j.DownAt.IsZero():
			return &j.DownAt
		}
	}
	return s.Next
}
