// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"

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
		r := s.namesIn(ctx).state(restartAs(*st.Restart, role))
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

const (
	nameLife   = time.Minute // how long a name is kept: a status goes out for every event of every stream
	maxNameLen = 64          // bytes; a name in the game is what the player likes
)

// nameCache holds what people are called, by Steam ID, "" for nobody known.
type nameCache struct {
	mu sync.Mutex
	m  map[string]calledName
}

type calledName struct {
	name string
	at   time.Time
}

// names puts the names of people in place of their Steam IDs, for operator and up. A person without a name keeps the
// ID: the login name is not for others to know.
type names struct {
	s   *Server
	ctx context.Context // of the answer that they are for
}

func (s *Server) namesIn(ctx context.Context) names { return names{s, ctx} }

// of is what somebody who did something is called.
func (n names) of(actor string) string {
	m := webActor.FindStringSubmatch(actor)
	if m == nil || n.s.Accounts == nil {
		return actor
	}
	return cmp.Or(n.s.nameOf(n.ctx, m[1]), actor)
}

// state is a state with these names, also in its errors and notes.
func (n names) state(st jobs.State) jobs.State {
	st = st.WithActors(n.of) // a copy
	if st.Job != nil {
		st.Job.Error = n.text(st.Job.Error)
	}
	if st.Last != nil {
		st.Last.Error, st.Last.Note = n.text(st.Last.Error), n.text(st.Last.Note)
	}
	return st
}

// byWebActor is a person in a text, as jobs.BusyError names them.
var byWebActor = regexp.MustCompile(`\bby [^:]+:\d{17}\b`)

func (n names) text(t string) string {
	return byWebActor.ReplaceAllStringFunc(t, func(m string) string {
		i := strings.LastIndex(m, "by ") + len("by ")
		return m[:i] + n.of(m[i:])
	})
}

// nameOf asks for a name at most once in nameLife.
func (s *Server) nameOf(ctx context.Context, steamID string) string {
	now := s.now()
	s.called.mu.Lock()
	c, ok := s.called.m[steamID]
	s.called.mu.Unlock()
	if ok && now.Sub(c.at) < nameLife {
		return c.name
	}
	name, err := s.Accounts.DisplayName(ctx, steamID)
	if err != nil {
		return c.name // an old one is better than none
	}
	name = jobs.OneLine(name, maxNameLen)
	s.called.mu.Lock()
	defer s.called.mu.Unlock()
	if s.called.m == nil {
		s.called.m = map[string]calledName{}
	}
	maps.DeleteFunc(s.called.m, func(_ string, c calledName) bool { return now.Sub(c.at) >= nameLife })
	s.called.m[steamID] = calledName{name, now}
	return name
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
