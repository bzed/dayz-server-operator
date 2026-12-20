// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package apiclient_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setup(t testing.TB) (*apiclient.Client, *admin.Hub, *api.Server) {
	t.Helper()
	dir := t.TempDir()
	hubs := admin.NewRegistry(dir)
	hub := hubs.Add(admin.NewHub("alpha"))
	srv := api.New("site", "v0", hubs, api.NewTokenStore(filepath.Join(dir, "t.json")), admin.NewAudit(filepath.Join(dir, "a.jsonl")))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	secret, _, err := srv.Tokens.Create("admin", api.RoleAdmin, nil, true, false, time.Hour)
	require.NoError(t, err)
	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Players: []admin.Player{{SteamID: "1"}}, Vehicles: []admin.Vehicle{{ID: "v"}},
		Markers: []admin.Marker{{Layer: "l", ID: "m"},
			{Layer: "l", ID: "f1", Source: "flags", Label: "Flag", Visibility: "operator"}}, Layers: []admin.Layer{{Name: "l"}}, Events: []admin.Event{{ID: "e"}},
		Types: &admin.TypesChunk{Hash: "h", Total: 1, Names: []string{"AKM"}}})
	return apiclient.New(ts.URL+"/", secret).WithActor("alice", "web"), hub, srv
}

func answer(t testing.TB, hub *admin.Hub, ok bool) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			var res []admin.Result
			for _, c := range hub.Sync(admin.SyncRequest{Proto: 1}).Commands {
				res = append(res, admin.Result{ID: c.ID, OK: admin.Flag(ok), Message: map[bool]string{true: "", false: "refused"}[ok]})
			}
			if len(res) > 0 {
				hub.Sync(admin.SyncRequest{Proto: 1, Results: res})
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

func TestReads(t *testing.T) {
	c, _, _ := setup(t)
	ctx := t.Context()
	info, err := c.Info(ctx)
	require.NoError(t, err)
	require.Equal(t, "site", info.Installation)
	list, err := c.Instances(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	st, _ := c.Status(ctx, "alpha")
	pl, _ := c.Players(ctx, "alpha")
	ve, _ := c.Vehicles(ctx, "alpha")
	ev, _ := c.Events(ctx, "alpha")
	la, _ := c.Layers(ctx, "alpha")
	ty, _ := c.Types(ctx, "alpha", "ak", 5)
	require.True(t, st.Connected, "status %+v", st)
	require.Len(t, pl, 1)
	require.Len(t, ve, 1)
	require.Len(t, ev, 1)
	require.Len(t, la, 1)
	require.Len(t, ty, 1)
	_, err = c.Markers(ctx, "alpha", "l")
	require.NoError(t, err)
	ba, err := c.Bases(ctx, "alpha")
	require.NoError(t, err)
	require.Len(t, ba, 1)
	require.Equal(t, "Flag", ba[0].Name)
	_, err = c.Status(ctx, "nope")
	var ae *apiclient.Error
	require.ErrorAs(t, err, &ae)
	require.Equal(t, 404, ae.Status)
	_, err = apiclient.New("http://127.0.0.1:1", "x").Info(ctx)
	require.Error(t, err, "unreachable server must fail")
}

func TestActions(t *testing.T) {
	c, hub, srv := setup(t)
	defer answer(t, hub, true)()
	ctx := t.Context()
	for name, f := range map[string]func() (api.ActionResult, error){
		"broadcast": func() (api.ActionResult, error) { return c.Message(ctx, "alpha", "", api.MessageBody{Text: "hi"}) },
		"message": func() (api.ActionResult, error) {
			return c.Message(ctx, "alpha", "1", api.MessageBody{Text: "hi", Style: "important"})
		},
		"tp":        func() (api.ActionResult, error) { return c.Teleport(ctx, "alpha", "1", 10, 20, "") },
		"tp-player": func() (api.ActionResult, error) { return c.Teleport(ctx, "alpha", "1", 0, 0, "2") },
		"heal":      func() (api.ActionResult, error) { return c.Heal(ctx, "alpha", "1") },
		"fixgear":   func() (api.ActionResult, error) { return c.FixGear(ctx, "alpha", "1") },
		"kill":      func() (api.ActionResult, error) { return c.Kill(ctx, "alpha", "1") },
		"give":      func() (api.ActionResult, error) { return c.Give(ctx, "alpha", "1", "AKM", 1, 1, "hands", true) },
		"spawn":     func() (api.ActionResult, error) { return c.Spawn(ctx, "alpha", "AKM", 20, 1, 10, 20, false) },
		"spawn-veh": func() (api.ActionResult, error) { return c.SpawnVehicle(ctx, "alpha", "AKM", 10, 20) },
		"repair":    func() (api.ActionResult, error) { return c.Repair(ctx, "alpha", "v", "") },
		"delete":    func() (api.ActionResult, error) { return c.DeleteVehicle(ctx, "alpha", "v") },
	} {
		r, err := f()
		require.NoError(t, err, name)
		assert.True(t, r.OK, "%s: %+v", name, r)
	}
	entries, err := c.Audit(ctx, "alpha", 1)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "admin:alice", entries[0].Actor)
	require.Equal(t, "web", entries[0].Source)
	// A validation error is an Error, not a result.
	_, err = c.Give(ctx, "alpha", "1", "bad class", 1, 1, "", false)
	require.Error(t, err, "bad class must fail")
	_ = srv
}

func TestActionRefused(t *testing.T) {
	c, hub, _ := setup(t)
	defer answer(t, hub, false)()
	r, err := c.Message(t.Context(), "alpha", "1", api.MessageBody{Text: "x"})
	require.NoError(t, err)
	require.False(t, r.OK)
	require.Equal(t, "refused", r.Message)
}

// The garage actions of the vehicle panel and the map: both post the position to the retrieve and
// spawnmove routes of a mod that reports the garage.
func TestStoredVehicleActions(t *testing.T) {
	c, hub, _ := setup(t)
	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureGarage}})
	defer answer(t, hub, true)()
	ctx := t.Context()
	for name, f := range map[string]func() (api.ActionResult, error){
		"retrieve":  func() (api.ActionResult, error) { return c.Retrieve(ctx, "alpha", "v", 10, 20) },
		"spawnmove": func() (api.ActionResult, error) { return c.SpawnMove(ctx, "alpha", "v", 10, 20) },
	} {
		r, err := f()
		require.NoError(t, err, name)
		assert.True(t, r.OK, "%s: %+v", name, r)
	}
}

// The three Expansion key actions: they post to the uncover, unlock and unregister-key routes of
// a mod that reports vehicle_keys. A wrong path or method answers an error, so the check below
// covers path and method.
func TestVehicleKeyActions(t *testing.T) {
	c, hub, _ := setup(t)
	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}})
	defer answer(t, hub, true)()
	ctx := t.Context()
	for name, f := range map[string]func() (api.ActionResult, error){
		"uncover":        func() (api.ActionResult, error) { return c.Uncover(ctx, "alpha", "n1.2") },
		"unlock":         func() (api.ActionResult, error) { return c.Unlock(ctx, "alpha", "n1.2") },
		"unregister-key": func() (api.ActionResult, error) { return c.UnregisterKey(ctx, "alpha", "n1.2") },
	} {
		r, err := f()
		require.NoError(t, err, name)
		assert.True(t, r.OK, "%s: %+v", name, r)
	}
}

func TestStream(t *testing.T) {
	c, hub, _ := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	seen := map[string]bool{}
	err := c.Stream(ctx, "alpha", func(kind string, data json.RawMessage) {
		seen[kind] = true
		if kind == "events" {
			hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{{SteamID: "2"}}})
		}
		if kind == "players" && len(seen) > 4 && string(data) != "" && json.Valid(data) {
			var p []admin.Player
			_ = json.Unmarshal(data, &p)
			if len(p) == 1 && p[0].SteamID == "2" {
				cancel()
			}
		}
	})
	require.ErrorIs(t, err, context.Canceled, "seen %v", seen)
	bad := apiclient.New(c.Base, "wrong")
	err = bad.Stream(t.Context(), "alpha", func(string, json.RawMessage) {})
	require.Error(t, err, "bad token must fail the stream")
}

func TestTileRejectsABadPathAndRelaysTheAnswer(t *testing.T) {
	c, _, _ := setup(t)
	bad, err := c.Tile(t.Context(), "../x", "metadata.json")
	if bad != nil {
		_ = bad.Body.Close()
	}
	require.Error(t, err, "a bad tile path must not be sent")
	resp, err := c.Tile(t.Context(), "chernarusplus", "metadata.json")
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.NotEqual(t, 200, resp.StatusCode)
}

func TestErrorText(t *testing.T) {
	got := (&apiclient.Error{Status: 404, Message: "no such instance"}).Error()
	assert.Equal(t, "api: 404 no such instance", got)
}

func TestMessageSendsTheWholeBody(t *testing.T) {
	c, hub, _ := setup(t)
	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, World: "w", Features: []string{"expansion"}})
	stop := answer(t, hub, true)
	defer stop()
	r, err := c.Message(t.Context(), "alpha", "", api.MessageBody{Text: "x", Style: "expansion", NotifyType: "market", Title: "T", Seconds: 7})
	require.NoError(t, err)
	require.True(t, r.OK, "Message = %+v", r)
	_, err = c.Message(t.Context(), "alpha", "1", api.MessageBody{Text: "x", Style: "expansion", NotifyType: "popup"})
	assert.Error(t, err, "an unknown type was accepted")
}

func TestFeedAndStreamOnly(t *testing.T) {
	c, hub, _ := setup(t)
	hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Text: "one"})
	hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Text: "two"})
	got, err := c.Feed(t.Context(), "alpha", 1, 0)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "two", got[0].Text)
	_, err = c.Feed(t.Context(), "nope", 0, 0)
	require.Error(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The stream has no snapshot to wait for, so add events until one arrives.
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Text: "three"})
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	var kinds []string
	err = c.StreamOnly(ctx, "alpha", "feed", func(kind string, _ json.RawMessage) {
		kinds = append(kinds, kind)
		cancel()
	})
	<-done
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, "feed", kinds[0])
	require.NotContains(t, kinds, "players")
}

func TestUnusedAndCleanupVehicles(t *testing.T) {
	c, hub, _ := setup(t)
	ctx := t.Context()
	// The mod of setup does not report drivers: both calls are refused with 409.
	_, err := c.UnusedVehicles(ctx, "alpha", 30, "")
	var e *apiclient.Error
	require.ErrorAs(t, err, &e)
	require.Equal(t, 409, e.Status)
	_, err = c.CleanupVehicles(ctx, "alpha", 30, "", []string{"v"})
	require.ErrorAs(t, err, &e)
	require.Equal(t, 409, e.Status)

	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureDriver}, Vehicles: []admin.Vehicle{{ID: "v"}}})
	u, err := c.UnusedVehicles(ctx, "alpha", 30, "")
	require.NoError(t, err)
	require.Equal(t, 30, u.Days)
	require.Equal(t, "all", u.Owner)
	require.Empty(t, u.Vehicles) // no records without a database: nothing is known to be unused
	u, err = c.UnusedVehicles(ctx, "alpha", 30, "unowned")
	require.NoError(t, err)
	require.Equal(t, "unowned", u.Owner)
	_, err = c.UnusedVehicles(ctx, "alpha", 30, "x")
	require.ErrorAs(t, err, &e)
	require.Equal(t, 400, e.Status, "the owner value reaches the API")
	r, err := c.CleanupVehicles(ctx, "alpha", 30, "", []string{"v", "gone"})
	require.NoError(t, err)
	require.Empty(t, r.Deleted)
	require.Len(t, r.Skipped, 2)
}

// The base actions: the charge and the destroy post, the member routes take the Steam ID and the member GUID.
// The paths and bodies are what the API expects; the destroy carries the confirmation unchanged.
func TestBaseActions(t *testing.T) {
	c, hub, _ := setup(t)
	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureBaseActions},
		Markers: []admin.Marker{{Layer: "Flags", ID: "f1.2.3.4", Source: "flags", Visibility: "operator",
			Props: []admin.KV{{K: "territory", V: "Bob's Keep"}}}}})
	defer answer(t, hub, true)()
	ctx := t.Context()
	for name, f := range map[string]func() (api.ActionResult, error){
		"charge": func() (api.ActionResult, error) { return c.ChargeFlag(ctx, "alpha", "f1.2.3.4") },
		"add": func() (api.ActionResult, error) {
			return c.AddTerritoryMember(ctx, "alpha", "f1.2.3.4", "76561198000000001")
		},
		"remove": func() (api.ActionResult, error) {
			return c.RemoveTerritoryMember(ctx, "alpha", "f1.2.3.4", "mF_Wg3Kb36jaNjTWf9B_iQQzAsqyHEXsppQOVEXBBWE=")
		},
		"destroy": func() (api.ActionResult, error) { return c.DestroyBase(ctx, "alpha", "f1.2.3.4", "Bob's Keep") },
	} {
		r, err := f()
		require.NoError(t, err, name)
		require.True(t, r.OK, "%s: %+v", name, r)
	}
}

// A destroy that names the wrong territory is refused by the API, and the client reports its message.
func TestDestroyBaseRefused(t *testing.T) {
	c, hub, _ := setup(t)
	hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureBaseActions},
		Markers: []admin.Marker{{Layer: "Flags", ID: "f1", Source: "flags", Visibility: "operator",
			Props: []admin.KV{{K: "territory", V: "Bob's Keep"}}}}})
	defer answer(t, hub, true)()
	_, err := c.DestroyBase(t.Context(), "alpha", "f1", "bob's keep")
	require.Error(t, err)
	require.Contains(t, err.Error(), "confirm does not match the territory name")
}

// The group body carries the id and the expected group as the API reads them: -1 and "7" are values, not gaps.
func TestSetPlayerGroupSendsBody(t *testing.T) {
	var path string
	var body map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"id":"c1","ok":true}`))
	}))
	defer ts.Close()
	c := apiclient.New(ts.URL, "tok")
	r, err := c.SetPlayerGroup(t.Context(), "alpha", "76561198000000001", -1, "7")
	require.NoError(t, err)
	require.True(t, r.OK)
	require.Equal(t, "/api/v1/instances/alpha/players/76561198000000001/group", path)
	require.Equal(t, map[string]any{"group_id": float64(-1), "expect": "7"}, body)
	_, err = c.SetPlayerFaction(t.Context(), "alpha", "76561198000000001", "", "East")
	require.NoError(t, err)
	require.Equal(t, map[string]any{"faction": "", "expect": "East"}, body, "an empty faction is sent, it means none")
	_, err = c.SetTerritoryOwner(t.Context(), "alpha", "f1", "76561198000000002", "guid")
	require.NoError(t, err)
	require.Equal(t, "/api/v1/instances/alpha/flags/f1/owner", path)
	require.Equal(t, map[string]any{"steam_id": "76561198000000002", "expect": "guid"}, body)
}
