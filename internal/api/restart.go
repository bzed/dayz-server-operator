// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"errors"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// statusAs is a status as a role may see it. Every status goes through it on its way out. Below operator it
// does not say which admin did something, nor the messages, errors and notes of a job: messages are for the
// audit log (see feedActions in package serve), and errors can name paths of the host.
func statusAs(s admin.Status, role Role) admin.Status {
	if s.Restart != nil && role.Rank() < RoleOperator.Rank() {
		r := restartAs(*s.Restart, role)
		s.Restart = &r
	}
	return s
}

// restartAs is statusAs for the state of the restarts alone.
func restartAs(s jobs.State, role Role) jobs.State {
	if role.Rank() < RoleOperator.Rank() {
		return s.WithoutActors().WithoutDetails()
	}
	return s
}

// StreamKinds reads the only parameter of the stream: which kinds of events it is limited to, none for all.
func StreamKinds(only string) ([]string, error) {
	if only == "" {
		return nil, nil
	}
	kinds := strings.Split(only, ",")
	for _, k := range kinds {
		if k != "feed" && k != "status" {
			return nil, errors.New("only must be feed, status or feed,status")
		}
	}
	return kinds, nil
}
