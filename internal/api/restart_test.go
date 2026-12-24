// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

func restartState() jobs.State {
	return jobs.State{
		Server: "active", Announce: jobs.Timeline{Minutes: 30, Text: "default text"},
		Job: &jobs.Record{
			Request: jobs.Request{ID: "1", Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "mara", Timeline: jobs.Timeline{Minutes: 5, Text: "job text"}},
			Phase:   jobs.PhaseFailed, Error: "/srv/dayz is full",
		},
		Last: &jobs.Entry{Actor: "mara", Result: jobs.PhaseFailed, Error: "/srv/dayz is full"},
	}
}

type event struct{ kind, data string }

// openStream reads the events of a stream until the test ends.
func openStream(t *testing.T, url, token string, hdr ...string) (code int, events <-chan event) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	out := make(chan event, 100)
	status := make(chan int, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(out)
		defer close(status)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		status <- resp.StatusCode
		sc := bufio.NewScanner(resp.Body)
		var kind string
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				kind = v
			}
			if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				out <- event{kind, v}
			}
		}
	}()
	t.Cleanup(func() { <-done }) // the context of the test has ended then
	return <-status, out
}

func nextEvent(t *testing.T, events <-chan event) event {
	t.Helper()
	select {
	case ev, ok := <-events:
		require.True(t, ok, "the stream ended")
		return ev
	case <-time.After(10 * time.Second):
		require.FailNow(t, "no event")
	}
	return event{}
}

func TestActorsAreHiddenBelowOperator(t *testing.T) {
	e := newEnv(t)
	e.alpha.SetRestart(restartState())
	secrets := []string{"mara", "job text", "default text", "/srv/dayz"}
	check := func(role Role, where, body string) {
		var got struct {
			Restart *jobs.State `json:"restart"`
		}
		if strings.HasPrefix(body, "[") {
			var all []json.RawMessage
			require.NoError(t, json.Unmarshal([]byte(body), &all), body)
			body = string(all[0])
		}
		require.NoError(t, json.Unmarshal([]byte(body), &got), body)
		require.NotNil(t, got.Restart, "%s %s", role, where)
		assert.Equal(t, jobs.PhaseFailed, got.Restart.Job.Phase)
		if role.Rank() >= RoleOperator.Rank() {
			assert.Equal(t, "mara", got.Restart.Job.Actor, "%s %s", role, where)
			for _, s := range secrets {
				assert.Contains(t, body, s, "%s %s", role, where)
			}
			return
		}
		assert.Equal(t, "an admin", got.Restart.Job.Actor, "%s %s", role, where)
		assert.Equal(t, "an admin", got.Restart.Last.Actor, "%s %s", role, where)
		for _, s := range secrets {
			assert.NotContains(t, body, s, "%s %s", role, where)
		}
	}
	for _, role := range []Role{RoleViewer, RoleAnnouncer, RoleModerator, RoleOperator, RoleAdmin} {
		tok := e.token(role, nil, false)
		code, b := e.do("GET", "/api/v1/instances/alpha", tok, "")
		require.Equal(t, 200, code)
		check(role, "status", string(b))
		code, b = e.do("GET", "/api/v1/instances", tok, "")
		require.Equal(t, 200, code)
		check(role, "instances", string(b))
		for _, only := range []string{"", "?only=status"} {
			_, events := openStream(t, e.ts.URL+"/api/v1/instances/alpha/stream"+only, tok)
			ev := nextEvent(t, events)
			require.Equal(t, "status", ev.kind)
			check(role, "first event"+only, ev.data)
			if only == "" {
				continue
			}
			s := restartState()
			s.Server = "failed-" + string(role)
			e.alpha.SetRestart(s)
			ev = nextEvent(t, events)
			require.Contains(t, ev.data, s.Server)
			check(role, "later event", ev.data)
		}
	}
}

// A person who used the web interface is a Steam ID in the records. The API says their name, if they have one.
func TestPeopleAreCalledByName(t *testing.T) {
	w := newWebEnv(t)
	f := &fakeControl{states: map[string]jobs.State{}}
	w.srv.Control = f
	tok := w.webToken(RoleAdmin)
	operator, viewer := w.login(steamA, g("alpha", RoleOperator)), w.login(steamB, g("alpha", RoleViewer))
	require.NoError(t, w.m.st.PutPerson(t.Context(), moderation.Person{SteamID: steamC, Username: "nameless", Grants: []moderation.Grant{g("*", RoleAdmin)}}, banNow))
	const stranger, player = "web:76561198000000099", "76561198000000098"
	require.NoError(t, w.m.st.PlayerJoined(t.Context(), "alpha", player, "Old Name", banNow.Add(-time.Hour)))
	require.NoError(t, w.m.st.PlayerJoined(t.Context(), "alpha", player, "Mara", banNow))
	require.NoError(t, w.m.st.PlayerJoined(t.Context(), "alpha", steamA, "in the game", banNow))
	hub, _ := w.hubs.Hub("alpha")
	state := func(actor, ender string) jobs.State {
		text := "a restart of alpha is running (locked, manual by " + ender + "), says a stop by " + ender
		return jobs.State{
			Job:         &jobs.Record{Request: jobs.Request{ID: "1", Actor: actor}, EndedBy: ender, Phase: jobs.PhaseFailed, Error: text},
			Maintenance: &jobs.Mark{By: actor}, Last: &jobs.Entry{ID: "2", Actor: actor, EndedBy: ender, Error: text},
		}
	}
	for _, tc := range []struct{ actor, want string }{
		{"web:" + steamA, "P1"},
		{"web:" + steamC, "web:" + steamC}, // has only a login name, which is not for operators
		{stranger, stranger},
		{"web:" + player, "Mara"}, // the newest name in the game
		{"anna", "anna"},
		{steamA, steamA}, // no one of the web
		{"", ""},
		{jobs.EndedByShutdown, jobs.EndedByShutdown},
	} {
		stored := state(tc.actor, "web:"+steamB)
		f.history = []jobs.Entry{*stored.Last, *stored.Last}
		hub.SetRestart(stored)
		check := func(where string, got jobs.State) {
			want := state(tc.want, "P2")
			assert.Equal(t, want.Job, got.Job, "%s: %s", where, tc.actor)
			assert.Equal(t, want.Maintenance, got.Maintenance, "%s: %s", where, tc.actor)
			assert.Equal(t, want.Last, got.Last, "%s: %s", where, tc.actor)
		}
		var one, streamed admin.Status
		code, b := w.as("GET", alphaPath, tok, operator, "")
		require.Equal(t, 200, code)
		require.NoError(t, json.Unmarshal(b, &one))
		check("status", *one.Restart)
		var all []admin.Status
		_, b = w.as("GET", "/api/v1/instances", tok, operator, "")
		require.NoError(t, json.Unmarshal(b, &all))
		check("instances", *all[0].Restart)
		_, events := openStream(t, w.ts.URL+alphaPath+"/stream?only=status", tok, "X-Dzo-Session", operator)
		require.NoError(t, json.Unmarshal([]byte(nextEvent(t, events).data), &streamed))
		check("stream", *streamed.Restart)
		var h []jobs.Entry
		_, b = w.as("GET", alphaPath+"/restarts", tok, operator, "")
		require.NoError(t, json.Unmarshal(b, &h))
		require.Len(t, h, 2)
		for _, e := range h {
			assert.Equal(t, *state(tc.want, "P2").Last, e, "history")
		}
		assert.Equal(t, tc.actor, hub.Status().Restart.Job.Actor, "the state of the hub stays")
		assert.Equal(t, tc.actor, f.history[0].Actor, "the entries of the store stay")

		for _, path := range []string{alphaPath, alphaPath + "/restarts"} {
			_, b := w.as("GET", path, tok, viewer, "")
			for _, secret := range []string{steamA, steamB, `"P1"`, `"P2"`, "nameless", "anna"} {
				assert.NotContains(t, string(b), secret, path)
			}
		}
	}
}

// A status goes out for every event of every stream, and does not ask the database about the same person each time.
func TestNamesAreKeptForAWhile(t *testing.T) {
	w := newWebEnv(t)
	now := banNow
	w.srv.now = func() time.Time { return now }
	call := func() string { return w.srv.namesIn(t.Context()).of("web:" + steamA) }
	assert.Equal(t, "web:"+steamA, call())
	require.NoError(t, w.m.st.PlayerJoined(t.Context(), "alpha", steamA, "Mara", banNow))
	assert.Equal(t, "web:"+steamA, call(), "kept")
	now = now.Add(nameLife)
	assert.Equal(t, "Mara", call())
	require.NoError(t, w.m.st.PutPerson(t.Context(), moderation.Person{SteamID: steamA, Name: "Ann"}, banNow))
	now = now.Add(nameLife)
	assert.Equal(t, "Ann", call())
}

// The role of a person can change while the stream is open.
func TestStreamHidesActorsAfterADemotion(t *testing.T) {
	w := newWebEnv(t)
	w.srv.Recheck = 10 * time.Millisecond
	tok := w.webToken(RoleAdmin)
	session := w.login(steamA, g("alpha", RoleOperator))
	hub, _ := w.hubs.Hub("alpha")
	hub.SetRestart(restartState())
	_, events := openStream(t, w.ts.URL+"/api/v1/instances/alpha/stream?only=status", tok, "X-Dzo-Session", session)
	require.Contains(t, nextEvent(t, events).data, "mara")
	require.NoError(t, w.m.st.PutPerson(t.Context(), moderation.Person{SteamID: steamA, Grants: []moderation.Grant{g("alpha", RoleViewer)}}, banNow))
	i := 0
	require.Eventually(t, func() bool {
		i++
		s := restartState()
		s.Waiting = make([]string, i)
		hub.SetRestart(s)
		return !strings.Contains(nextEvent(t, events).data, "mara")
	}, 10*time.Second, 5*time.Millisecond)
}

func TestStreamOnlyFeedAndStatus(t *testing.T) {
	e := newEnv(t)
	e.alpha.SetRestart(jobs.State{Server: "active"})
	tok := e.token(RoleViewer, nil, false)
	for _, only := range []string{"feed,status", "status,feed"} {
		code, events := openStream(t, e.ts.URL+"/api/v1/instances/alpha/stream?only="+only, tok)
		require.Equal(t, 200, code)
		require.Equal(t, "status", nextEvent(t, events).kind, "the present status comes first")
		e.alpha.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{{ID: "v"}}}) // not wanted
		for ev := (event{}); ev.kind != "feed"; {
			e.alpha.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Text: "hi"})
			ev = nextEvent(t, events)
			require.Contains(t, []string{"feed", "status"}, ev.kind)
		}
		e.alpha.SetRestart(jobs.State{Server: only})
		for ev := (event{}); !strings.Contains(ev.data, only); {
			ev = nextEvent(t, events)
			require.Contains(t, []string{"feed", "status"}, ev.kind)
		}
	}
	for _, only := range []string{"players", "feed,players", "feed,", ",", "feed%20status"} {
		code, b := e.do("GET", "/api/v1/instances/alpha/stream?only="+only, tok, "")
		require.Equal(t, 400, code, only)
		require.Contains(t, string(b), "only must be")
	}
}

// slowWriter is a client that takes the first event and nothing more until ready.
type slowWriter struct {
	header http.Header
	wrote  chan string
	ready  chan struct{}
	gone   <-chan struct{}
}

func (w *slowWriter) Header() http.Header { return w.header }
func (w *slowWriter) WriteHeader(int)     {}
func (w *slowWriter) Flush()              {}

func (w *slowWriter) Write(b []byte) (int, error) {
	select {
	case w.wrote <- string(b):
	case <-w.gone:
		return 0, http.ErrHandlerTimeout
	}
	select {
	case <-w.ready:
	case <-w.gone:
	}
	return len(b), nil
}

// The queue of a client that reads slowly runs full, and the hub drops the rest. The last state may stay for
// hours, so the stream sends it later.
func TestStreamSendsTheStateThatASlowClientMissed(t *testing.T) {
	e := newEnv(t)
	e.srv.Beat = 10 * time.Millisecond
	e.alpha.SetRestart(jobs.State{Server: "active"})
	ctx, cancel := context.WithCancel(t.Context())
	w := &slowWriter{header: http.Header{}, wrote: make(chan string), ready: make(chan struct{}), gone: ctx.Done()}
	r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/instances/alpha/stream?only=status", nil)
	r.Header.Set("Authorization", "Bearer "+e.token(RoleViewer, nil, false))
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.srv.Handler().ServeHTTP(w, r)
	}()
	defer func() { cancel(); <-done }()
	next := func() string {
		select {
		case s := <-w.wrote:
			return s
		case <-time.After(10 * time.Second):
			require.FailNow(t, "the last state never came")
		}
		return ""
	}
	require.Contains(t, next(), "event: status")
	for i := range 100 {
		e.alpha.SetRestart(jobs.State{Server: fmt.Sprintf("state-%d.", i)})
	}
	close(w.ready)
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(next(), "state-99.") {
		require.True(t, time.Now().Before(deadline), "the last state never came")
	}
}

// A server that was removed from the site has a hub that nobody feeds any more.
func TestStreamEndsWithItsServer(t *testing.T) {
	for name, change := range map[string]func(e *env){
		"removed":           func(e *env) { e.hubs.Retain([]string{"beta"}) },
		"removed and added": func(e *env) { e.hubs.Retain([]string{"beta"}); e.hubs.Add(admin.NewHub("alpha")) },
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.srv.Recheck = 10 * time.Millisecond
			_, events := openStream(t, e.ts.URL+"/api/v1/instances/alpha/stream?only=status", e.token(RoleViewer, nil, false))
			nextEvent(t, events)
			change(e)
			select {
			case _, open := <-events:
				require.False(t, open, "no more events")
			case <-time.After(10 * time.Second):
				require.FailNow(t, "the stream stays open")
			}
		})
	}
}
