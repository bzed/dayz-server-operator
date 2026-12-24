// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const aliceID = "76561198000000001"

func seedFeed(e *env) {
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, SteamID: aliceID, Name: "Alice", Channel: "Global", Text: "<script>alert(1)</script>"})
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedKill, SteamID: aliceID, Name: "Alice", TargetName: "AI (East)", TargetAI: true,
		Weapon: "M4-A1", Distance: 123, HasPos: true, X: 7500, Z: 7600})
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedConnect, Name: "Ghost"})
}

func TestEventsPage(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	seedFeed(e)
	code, body, _ := e.get("/b/main/i/alpha/events")
	require.Equal(t, 200, code, body)
	require.Contains(t, body, "&lt;script&gt;alert(1)&lt;/script&gt;", "chat text is escaped")
	require.NotContains(t, body, "<script>alert")
	require.Contains(t, body, `href="/b/main/i/alpha#player-`+aliceID+`"`, "a player with a Steam ID links to the players list")
	require.NotContains(t, body, `#player-"`, "no link without a Steam ID")
	require.Contains(t, body, "Ghost")
	require.Contains(t, body, `href="/b/main/i/alpha/map?x=7500&amp;z=7600&amp;label=`, "a position links to the map")
	require.Contains(t, body, `data-kind="kill"`)
	require.Contains(t, body, "123 m")
	require.Contains(t, body, `data-stream="/b/main/i/alpha/stream?only=feed,status"`)
	require.Contains(t, body, `data-last="3"`)
	require.Contains(t, body, `src="/static/events.js"`)
	require.NotContains(t, body, "<script>", "CSP: no inline scripts")
	c, js, _ := e.get("/static/events.js")
	require.Equal(t, 200, c)
	require.Contains(t, js, "dzoStream(")
}

// A repair reads like a build: what was repaired and of what (the part is the object, the target the type).
func TestEventsRepair(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedRepair, SteamID: aliceID, Name: "Alice", Object: "wall_gate", Text: "Terrace"})
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedRepair, Object: "<b>wall</b>", Text: "<i>Fence</i>"})
	code, body, _ := e.get("/b/main/i/alpha/events")
	require.Equal(t, 200, code, body)
	require.Contains(t, body, "repaired wall_gate of Terrace", "the part and the type of a repair")
	require.Contains(t, body, `data-kind="repair"`)
	require.Contains(t, body, `data-group="building"`, "a repair is a base building event")
	require.Contains(t, body, "repaired &lt;b&gt;wall&lt;/b&gt; of &lt;i&gt;Fence&lt;/i&gt;", "a repair is escaped as ever")
	require.Contains(t, body, `class="fa fa-wrench"`, "the icon of a repair")
}

func TestEventsPageInputNeedsBroadcast(t *testing.T) {
	viewer := newEnv(t, api.RoleViewer)
	_, body, _ := viewer.get("/b/main/i/alpha/events")
	require.NotContains(t, body, `/b/main/i/alpha/message`, "a viewer has no input line")
	require.NotContains(t, body, `name="text"`)

	op := newEnv(t, api.RoleOperator)
	_, body, _ = op.get("/b/main/i/alpha/events")
	require.Contains(t, body, `hx-post="/b/main/i/alpha/message"`)
	require.Contains(t, body, `name="style" value="chat"`)
	require.Contains(t, body, `name="text"`)
}

func TestEventsPageUnknown(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	c, _, _ := e.get("/b/nope/i/alpha/events")
	require.Equal(t, 404, c)
	_, body, _ := e.get("/b/main/i/zzz/events")
	require.Contains(t, body, "unknown instance")
}

func TestFeedFragmentAfter(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	seedFeed(e)
	code, body, _ := e.get("/b/main/i/alpha/feed?after=2")
	require.Equal(t, 200, code)
	require.Contains(t, body, "Ghost")
	require.NotContains(t, body, "M4-A1", "only the events after id 2")
	require.NotContains(t, body, "<html", "a fragment")
	_, body, _ = e.get("/b/main/i/alpha/feed")
	require.Contains(t, body, "M4-A1", "without after: the newest events")
	for _, bad := range []string{"x", "-1", "1.5"} {
		code, _, _ = e.get("/b/main/i/alpha/feed?after=" + bad)
		require.Equal(t, 400, code, bad)
	}
	c, _, _ := e.get("/b/nope/i/alpha/feed")
	require.Equal(t, 404, c)
}

func TestEventsPageBacklogIsBounded(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	for i := 0; i < 250; i++ {
		e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Name: "Bob", Text: "line"})
	}
	_, body, _ := e.get("/b/main/i/alpha/events")
	require.Equal(t, 200, strings.Count(body, `data-kind="chat"`))
	require.Contains(t, body, `data-last="250"`)
}

func TestStreamOnlyPassed(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.web.URL+"/b/main/i/alpha/stream?only=feed", nil)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	done := make(chan struct{})
	go func() { // the relay connects to the API in the background: add events until one arrives
		defer close(done)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Text: "ping"})
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	var kinds []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
			kinds = append(kinds, v)
			break
		}
	}
	cancel()
	<-done
	require.Equal(t, []string{"feed"}, kinds, "no snapshot of players, vehicles, ...")

	code, _, _ := e.get("/b/main/i/alpha/stream?only=players")
	require.Equal(t, 400, code)
}

// firstEvents returns the kinds of the first n events of a stream.
func firstEvents(t *testing.T, url string, n int) (kinds []string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, 200, resp.StatusCode)
	sc := bufio.NewScanner(resp.Body)
	for len(kinds) < n && sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
			kinds = append(kinds, v)
		}
	}
	return kinds
}

func TestStreamOnlyFeedAndStatusPassed(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.SetRestart(jobs.State{Server: "active"})
	require.Equal(t, []string{"status"}, firstEvents(t, e.web.URL+"/b/main/i/alpha/stream?only=feed,status", 1))
}

// An older dzo serve knows only=feed alone: the events page keeps its feed.
func TestStreamOnlyFeedAndStatusOfAnOlderServe(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	var asked []string
	now, err := url.Parse(e.srv.backend("main").Client.Base)
	require.NoError(t, err)
	rest := httputil.NewSingleHostReverseProxy(now) // the login and the rights are asked there too
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/stream") {
			rest.ServeHTTP(w, r)
			return
		}
		only := r.URL.Query().Get("only")
		asked = append(asked, only)
		if only != "" && only != "feed" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"only must be feed"}`)
			return
		}
		_, _ = fmt.Fprint(w, "event: feed\ndata: {}\n\n")
	}))
	t.Cleanup(old.Close)
	e.srv.backend("main").Client.Base = old.URL
	require.Equal(t, []string{"feed"}, firstEvents(t, e.web.URL+"/b/main/i/alpha/stream?only=feed,status", 1))
	require.Equal(t, []string{"feed,status", "feed"}, asked)
}

// A destroyed base says which base went and how much of it; the name comes from the territory and is escaped
// like everything a player or the mod sends.
func TestEventsBaseDestroyed(t *testing.T) {
	e := newEnv(t, api.RoleViewer)
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedBaseDestroyed, Text: "Bob's Keep", Object: "42", HasPos: true, X: 7700, Z: 7700})
	e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedBaseDestroyed, Text: "<b>x</b>", Object: "3"})
	code, body, _ := e.get("/b/main/i/alpha/events")
	require.Equal(t, 200, code, body)
	require.Contains(t, body, "destroyed base Bob&#39;s Keep (42 objects)")
	require.Contains(t, body, "destroyed base &lt;b&gt;x&lt;/b&gt; (3 objects)")
	require.Contains(t, body, `data-kind="base_destroyed"`)
	require.Contains(t, body, `data-group="flags"`)
	require.Contains(t, body, `class="fa fa-bomb"`)
}
