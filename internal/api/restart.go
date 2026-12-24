// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// webActor is what the records say about a person of the web interface: the name of its token and their Steam ID.
var webActor = regexp.MustCompile(`^[^:]+:(\d{17})$`)

// statusAs is a status as a role may see it. Every status goes through it on its way out. Below operator it
// does not say which admin did something, nor the messages, errors and notes of a job: messages are for the
// audit log (see feedActions in package serve), and errors can name paths of the host. From operator up it says
// the names of people.
func (s *Server) statusAs(ctx context.Context, st admin.Status, role Role) admin.Status {
	if st.Restart != nil {
		r := s.namesIn(ctx)(restartAs(*st.Restart, role))
		st.Restart = &r
	}
	return st
}

// restartAs is statusAs for the state of the restarts alone.
func restartAs(s jobs.State, role Role) jobs.State {
	if role.Rank() < RoleOperator.Rank() {
		return s.WithoutActors().WithoutDetails()
	}
	return s
}

// namesIn returns a function that puts the names of people into a state, in place of their Steam IDs. It asks for
// each of them once. A person without a name keeps the ID: the login name is not for others to know.
func (s *Server) namesIn(ctx context.Context) func(jobs.State) jobs.State {
	known := map[string]string{}
	return func(st jobs.State) jobs.State {
		return st.WithActors(func(actor string) string {
			m := webActor.FindStringSubmatch(actor)
			if m == nil || s.Accounts == nil {
				return actor
			}
			name, ok := known[actor]
			if !ok {
				p, err := s.Accounts.Person(ctx, m[1])
				if name = p.Name; err != nil || name == "" {
					name = actor
				}
				known[actor] = name
			}
			return name
		})
	}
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
