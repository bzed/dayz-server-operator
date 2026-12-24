// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"bufio"
	"encoding/json"
	"net/http"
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
