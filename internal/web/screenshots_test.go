// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e && screenshots

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/auth"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/geoip/geoiptest"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// The screenshots of README.md and docs/ (make screenshots): the real web interface and API over an
// invented installation. Every person, address and event in it is made up: the names are not those of
// players, the Steam IDs are at the end of the range, the addresses are from the documentation networks.
//
//	DZO_SCREENSHOT_DIR    where the images go (required)
//	DZO_SCREENSHOT_TILES  a tiles directory (paths.cache/maptiles) for the satellite imagery of the map; without
//	                      it the map shows the plain grid. The imagery is Bohemia Interactive's artwork: the
//	                      images show it scaled down, never at its original resolution.

const (
	demoInst  = "chernarus"
	demoBase  = "/b/home/i/" + demoInst
	demoWorld = "chernarusplus"
)

// demoPlayer is an invented player: n makes the Steam ID.
type demoPlayer struct {
	n             int
	name, ip      string
	x, z, health  float64
	ping          int
	faction       string
	online, uncon bool
}

func (p demoPlayer) id() string { return fmt.Sprintf("765611999999990%02d", p.n) }

func (p demoPlayer) biguid(t *testing.T) string {
	t.Helper()
	g, err := moderation.DeriveBIGUID(p.id())
	require.NoError(t, err)
	return g
}

var demoPlayers = []demoPlayer{
	{1, "Mossback", "198.51.100.14", 6480, 7930, 92, 34, "West", true, false},
	{2, "Tin Kettle", "198.51.100.77", 6455, 7890, 71, 41, "West", true, false},
	{3, "Old Lantern", "203.0.113.9", 10180, 2350, 38, 58, "", true, false},
	{4, "Birchbark", "192.0.2.33", 12050, 9120, 100, 27, "East", true, false},
	{5, "Fogwalker", "203.0.113.61", 4420, 10240, 55, 63, "", true, false},
	{6, "Canned Peaches", "192.0.2.180", 2720, 5230, 84, 19, "Civilian", true, false},
	{7, "Rusty Hinge", "198.51.100.203", 7880, 12640, 12, 88, "", true, true},
	{8, "Night Heron", "192.0.2.7", 13390, 6240, 97, 45, "East", true, false},
	{9, "Paper Crow", "203.0.113.140", 0, 0, 0, 0, "", false, false},
	{10, "Wet Matches", "203.0.113.222", 0, 0, 0, 0, "", false, false},
}

// demoSync is what the invented mod reports.
func demoSync(t *testing.T) admin.SyncRequest {
	t.Helper()
	p := demoPlayers
	r := admin.SyncRequest{Proto: 1, ModVersion: "0.12.0", World: demoWorld, Clock: 14*60 + 25,
		Features: []string{"expansion", admin.FeatureDriver, admin.FeatureGarage, admin.FeatureVehicleKeys, admin.FeatureBuilders,
			admin.FeatureBaseActions, admin.FeatureGroups, admin.FeatureFactions, admin.FeatureTerritoryOwner},
		Factions: []string{"Civilian", "East", "West"},
		Has:      []string{"players", "vehicles", "markers", "events", "clock", "parties"},
	}
	for _, d := range p {
		if !d.online {
			continue
		}
		r.Players = append(r.Players, admin.Player{SteamID: d.id(), Name: d.name, Ping: d.ping, X: d.x, Z: d.z, Health: d.health,
			Blood: 5000, Shock: 100, Alive: true, Unconscious: admin.Flag(d.uncon), Faction: d.faction, FactionSet: true})
	}
	hour := 3600.0
	r.Vehicles = []admin.Vehicle{
		{ID: "18.4.11.2", Kind: "car", Type: "OffroadHatchback", X: 6502, Z: 7951, Health: 0.82, Fuel: 0.64, Owner: p[0].name, Locked: true, Keyed: true, Driver: p[0].id(), DriverName: p[0].name, DrivenAgo: 0.4 * hour},
		{ID: "18.4.11.9", Kind: "car", Type: "Truck_01_Covered", X: 11960, Z: 9050, Health: 0.47, Fuel: 0.31, Owner: p[3].name, Keyed: true, Driver: p[3].id(), DriverName: p[3].name, DrivenAgo: 5 * hour},
		{ID: "18.4.12.5", Kind: "car", Type: "Sedan_02", X: 3710, Z: 8860, Health: 0.23, Fuel: 0.05, Driver: p[8].id(), DriverName: p[8].name, DrivenAgo: 41 * 24 * hour},
		{ID: "18.4.13.1", Kind: "motorbike", Type: "Motorbike_01", X: 9630, Z: 8790, Health: 0.91, Fuel: 0.77, Driver: p[4].id(), DriverName: p[4].name, DrivenAgo: 26 * hour},
		{ID: "18.4.14.8", Kind: "boat", Type: "Boat_01_Orange", X: 13850, Z: 5980, Health: 0.68, Fuel: 0.52, Driver: p[7].id(), DriverName: p[7].name, DrivenAgo: 2 * hour},
		{ID: "18.4.15.3", Kind: "car", Type: "Hatchback_02", X: 5310, Z: 2310, Health: 0.36, Fuel: 0, Driver: p[9].id(), DriverName: p[9].name, DrivenAgo: 63 * 24 * hour},
		{ID: "g18.4.16.6", Kind: "car", Type: "ExpansionUAZ", X: 6430, Z: 7905, Stored: true, StoredBy: p[1].biguid(t), Owners: []string{p[0].biguid(t), p[1].biguid(t)}},
	}
	r.Layers = []admin.Layer{
		{Name: "Flags", Icon: "flag", Color: "#2f6fb5", Visibility: "operator"},
		{Name: "Territories", Icon: "flag", Color: "#2f6fb5", Visibility: "operator"},
		{Name: "Rebuilt houses", Icon: "home", Color: "#8f6f00", Visibility: "operator"},
		{Name: "Helicopter crashes", Icon: "helicopter", Color: "#d9822b", Visibility: "viewer"},
		{Name: "Police cars", Icon: "car", Color: "#2f6fb5", Visibility: "viewer"},
		{Name: "Trains", Icon: "train", Color: "#6b6b6b", Visibility: "viewer"},
	}
	flag := func(id, name string, owner demoPlayer, x, z float64, ttl int, members ...demoPlayer) {
		props := []admin.KV{{K: "territory", V: name}, {K: "owner_id", V: owner.biguid(t)}, {K: "owner_name", V: owner.name}, memberProp(owner.biguid(t), 2, owner.name)}
		for _, m := range members {
			props = append(props, memberProp(m.biguid(t), 0, m.name))
		}
		r.Markers = append(r.Markers, flagMarker(id, x, z, ttl, props...), territoryMarker(id, x, z, 150, name))
	}
	flag("f21.7.3.1", "Sawmill Yard", p[0], 6440, 7900, 4*86400+7200, p[1])
	flag("f21.7.3.2", "Harbour Watch", p[3], 12080, 9160, 86400+11000, p[7])
	flag("f21.7.3.3", "Hilltop Camp", p[8], 3650, 8800, 5400)
	r.Markers = append(r.Markers,
		houseMarker("r21.8.1.4", 6475, 7870, 2*86400+9000, "Land_House_1W01", admin.KV{K: "parts", V: "5/7"}),
		houseMarker("r21.8.1.7", 9702, 8840, 86400, "Land_House_2W02", admin.KV{K: "parts", V: "3/9"}),
		admin.Marker{Layer: "Helicopter crashes", ID: "h1", Shape: "point", X: 8240, Z: 10120, Icon: "helicopter", Label: "Helicopter crash", Visibility: "viewer", Source: "watch"},
		admin.Marker{Layer: "Helicopter crashes", ID: "h2", Shape: "point", X: 4850, Z: 6420, Icon: "helicopter", Label: "Helicopter crash", Visibility: "viewer", Source: "watch"},
		admin.Marker{Layer: "Police cars", ID: "c1", Shape: "point", X: 9180, Z: 3980, Icon: "car", Label: "Police car", Visibility: "viewer", Source: "watch"},
		admin.Marker{Layer: "Trains", ID: "t1", Shape: "point", X: 11320, Z: 12210, Icon: "train", Label: "Train", Visibility: "viewer", Source: "watch"},
	)
	r.Events = []admin.Event{{ID: "e1", Name: "effect_area", Category: "effect_area", X: 1650, Z: 13980, Radius: 420, Source: "game"}}
	return r
}

// demoFeed is the feed of the last hour, as dzo serve would load it from its log.
func demoFeed(t *testing.T, path string, now time.Time) {
	t.Helper()
	p := demoPlayers
	at := func(e admin.FeedEvent, who demoPlayer) admin.FeedEvent {
		e.SteamID, e.Name = who.id(), who.name
		if e.Kind != admin.FeedChat && e.Kind != admin.FeedConnect && e.Kind != admin.FeedDisconnect && who.x > 0 {
			e.HasPos, e.X, e.Z = true, who.x, who.z
		}
		return e
	}
	kill := at(admin.FeedEvent{Kind: admin.FeedKill, TargetName: p[9].name, TargetSteamID: p[9].id(), Weapon: "Mosin 91/30", Distance: 312}, p[4])
	aiKill := at(admin.FeedEvent{Kind: admin.FeedKill, TargetName: "AI (East)", TargetAI: true, Weapon: "KA-M", Distance: 64}, p[1])
	evs := []admin.FeedEvent{
		at(admin.FeedEvent{Kind: admin.FeedConnect}, p[0]),
		at(admin.FeedEvent{Kind: admin.FeedConnect}, p[1]),
		at(admin.FeedEvent{Kind: admin.FeedChat, Channel: "Global", Text: "anyone near Stary? I have spare plugs"}, p[0]),
		at(admin.FeedEvent{Kind: admin.FeedChat, Channel: "Global", Text: "on my way, bringing beans"}, p[1]),
		at(admin.FeedEvent{Kind: admin.FeedBuild, Object: "Fence"}, p[0]),
		at(admin.FeedEvent{Kind: admin.FeedBuild, Object: "Watchtower"}, p[1]),
		at(admin.FeedEvent{Kind: admin.FeedFlagRaised, Text: "Flag_Chernarus"}, p[3]),
		aiKill,
		at(admin.FeedEvent{Kind: admin.FeedConnect}, p[4]),
		kill,
		at(admin.FeedEvent{Kind: admin.FeedDisconnect}, p[9]),
		at(admin.FeedEvent{Kind: admin.FeedStashBuried, Object: "Wooden crate"}, p[5]),
		at(admin.FeedEvent{Kind: admin.FeedRepair, Object: "Fence"}, p[0]),
		{Kind: admin.FeedDeath, TargetSteamID: p[2].id(), TargetName: p[2].name, Cause: "infected", HasPos: true, X: 10420, Z: 2290},
		at(admin.FeedEvent{Kind: admin.FeedChat, Channel: "Global", Text: "heli went down south of Severograd"}, p[6]),
	}
	var b strings.Builder
	for i, e := range evs {
		e.ID, e.Time = int64(i+1), now.Add(-time.Duration(len(evs)-i)*227*time.Second)
		line, err := json.Marshal(e)
		require.NoError(t, err)
		b.Write(line)
		b.WriteByte('\n')
	}
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o600))
}

// demoStore fills the database: the history of the players, two verdicts, bans and a note.
func demoStore(t *testing.T, st *moderation.Store, now time.Time) {
	t.Helper()
	ctx := t.Context()
	day := 24 * time.Hour
	i := func(n int) *int { return &n }
	for k, p := range demoPlayers {
		guid, err := moderation.DeriveGUID(p.id())
		require.NoError(t, err)
		for d := 20 - k; d > 0; d -= 3 {
			on := now.Add(-time.Duration(d)*day - time.Duration((k*53+d*37)%300)*time.Minute)
			require.NoError(t, st.PlayerJoined(ctx, demoInst, p.id(), p.name, on))
			require.NoError(t, st.PlayerLeft(ctx, demoInst, p.id(), on.Add(time.Duration(70+11*k)*time.Minute)))
		}
		require.NoError(t, st.Seen(ctx, demoInst, guid, p.ip, p.name, now.Add(-10*day)))
		if p.online {
			require.NoError(t, st.PlayerJoined(ctx, demoInst, p.id(), p.name, now.Add(-time.Duration(20+7*k)*time.Minute)))
			require.NoError(t, st.Seen(ctx, demoInst, guid, p.ip, p.name, now))
		}
		require.NoError(t, st.SaveBEStatus(ctx, guid, moderation.BEStatus{Game: moderation.BEDayZ, State: moderation.LookupOK, CheckedAt: now.Add(-3 * time.Hour)}))
		hours, made := float64(140+97*k), now.Add(-time.Duration(1500+120*k)*day)
		require.NoError(t, st.SaveSteamInfo(ctx, p.id(), moderation.SteamInfo{State: moderation.LookupOK, Source: "api", CheckedAt: now.Add(-3 * time.Hour),
			Persona: p.name, Privacy: "public", Created: &made, Level: i(8 + k), DayZHours: &hours, VACBans: i(0), GameBans: i(0)}))
	}
	require.NoError(t, st.PlayerJoined(ctx, demoInst, demoPlayers[9].id(), demoPlayers[9].name, now.Add(-70*time.Minute)))
	require.NoError(t, st.PlayerLeft(ctx, demoInst, demoPlayers[9].id(), now.Add(-20*time.Minute)))
	// Paper Crow is the player with a story: another name, a BattlEye ban, a ban of ours with evidence.
	crow := demoPlayers[8]
	require.NoError(t, st.PlayerJoined(ctx, demoInst, crow.id(), "Definitely Not Crow", now.Add(-2*day)))
	require.NoError(t, st.PlayerLeft(ctx, demoInst, crow.id(), now.Add(-2*day+95*time.Minute)))
	guid, err := moderation.DeriveGUID(crow.id())
	require.NoError(t, err)
	require.NoError(t, st.SaveBEStatus(ctx, guid, moderation.BEStatus{Game: moderation.BEDayZ, State: moderation.LookupOK, Banned: true, Reason: "Global Ban #a1b2c3", CheckedAt: now.Add(-time.Hour)}))
	ev, err := st.AddEvidence(ctx, "mara", moderation.EvidenceInput{SteamID: crow.id(), Instance: demoInst, Kind: moderation.EvidenceNote,
		Body: "Seen inside the locked vault of Sawmill Yard with no breached wall. Two witnesses."}, nil, now.Add(-30*time.Hour))
	require.NoError(t, err)
	_, err = st.CreateBan(ctx, "mara", moderation.BanInput{SteamID: crow.id(), Reason: "Glitching into bases", Scope: moderation.ScopeGlobal, Evidence: []int64{ev.ID}}, now.Add(-29*time.Hour))
	require.NoError(t, err)
	week := now.Add(5 * day)
	_, err = st.CreateBan(ctx, "jonas", moderation.BanInput{SteamID: demoPlayers[9].id(), Reason: "Insults in global chat after two warnings", ExpiresAt: &week, Scope: moderation.ScopeInstances, Instances: []string{"livonia"}}, now.Add(-2*day))
	require.NoError(t, err)
	old, err := st.CreateBan(ctx, "jonas", moderation.BanInput{SteamID: demoPlayers[6].id(), Reason: "Combat logging", Scope: moderation.ScopeGlobal}, now.Add(-9*day))
	require.NoError(t, err)
	_, err = st.RevokeBan(ctx, old.ID, "mara", "It was a power cut, see ticket", now.Add(-8*day))
	require.NoError(t, err)
}

// demoStructures is who built the bases.
func demoStructures(now time.Time) baseStructures {
	rec := func(id, typ string, p demoPlayer, days int, kind string) moderation.StructureRecord {
		at := now.Add(-time.Duration(days)*24*time.Hour - 3*time.Hour)
		return moderation.StructureRecord{ID: id, Type: typ, BuiltBy: p.id(), BuiltName: p.name, BuiltAt: at, WorkBy: p.id(), WorkName: p.name, WorkAt: at, WorkKind: kind}
	}
	p := demoPlayers
	return baseStructures{
		"f21.7.3.1": rec("f21.7.3.1", "TerritoryFlag", p[0], 16, "build"),
		"f21.7.3.2": rec("f21.7.3.2", "TerritoryFlag", p[3], 9, "build"),
		"f21.7.3.3": rec("f21.7.3.3", "TerritoryFlag", p[8], 12, "build"),
		"r21.8.1.4": rec("r21.8.1.4", "Land_House_1W01", p[1], 1, "repair"),
		"r21.8.1.7": rec("r21.8.1.7", "Land_House_2W02", p[4], 4, "build"),
	}
}

// demoAnnounce is the countdown that the servers are configured with.
var demoAnnounce = jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3, Text: "Restart"}

// demoNext is the next scheduled restart, on a full hour.
func demoNext(now time.Time) time.Time { return now.Truncate(time.Hour).Add(2 * time.Hour) }

// demoCountdown is a server that counts down to a restart for two mod updates.
func demoCountdown(now time.Time) jobs.State {
	next, mods := demoNext(now), []string{"Better Lanterns", "Quiet Rivers"}
	began := now.Add(-3*time.Minute - 20*time.Second)
	at := func(minutes int) time.Time { return began.Add(time.Duration(minutes) * time.Minute) }
	return jobs.State{
		Server: "active", Announce: demoAnnounce, Next: &next, Waiting: mods, Last: &demoHistory(now)[0],
		Job: &jobs.Record{
			Request: jobs.Request{ID: "9f2c41d07be6a835", Instance: demoInst, Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: mods,
				Source: "cli", Timeline: jobs.Timeline{Minutes: 15, Lock: 6, Kick: 2, Text: "Update of the mods"}},
			Began: began, LockAt: at(9), KickAt: at(13), DownAt: at(15), Phase: jobs.PhaseAnnouncing, Updated: began,
		},
	}
}

// demoWaiting is a server whose mod update waits for the scheduled restart.
func demoWaiting(now time.Time) jobs.State {
	next := demoNext(now)
	return jobs.State{Server: "active", Announce: demoAnnounce, Next: &next, Waiting: []string{"Quiet Rivers"}, WaitingAt: &next}
}

// demoHistory is what the overview lists under "Last restarts".
func demoHistory(now time.Time) []jobs.Entry {
	at := func(days, hour, minute int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()-days, hour, minute, 12, 0, now.Location())
	}
	return []jobs.Entry{
		{Time: at(1, 22, 1), Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled, Result: jobs.PhaseDone, Seconds: 1892},
		{Time: at(1, 17, 40), Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "jonas", Result: jobs.PhaseCancelled, EndedBy: "mara", Seconds: 312},
		{Time: at(1, 10, 1), Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: []string{"Sawmill Tools"}, Result: jobs.PhaseDone, Seconds: 988},
		{Time: at(2, 22, 1), Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled, Result: jobs.PhaseDone, Seconds: 1890},
	}
}

// demoControl serves the restart history and a mutable configuration notice for the screenshots.
type demoControl struct {
	api.Control
	history []jobs.Entry
	mu      sync.Mutex
	cfg     api.ConfigState
}

func (c *demoControl) History(_ string, limit int) ([]jobs.Entry, error) {
	return c.history[:min(limit, len(c.history))], nil
}

func (c *demoControl) ConfigState(context.Context) (api.ConfigState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.cfg
	st.Changed = slices.Clone(st.Changed)
	return st, nil
}

func (c *demoControl) setConfig(st api.ConfigState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st.Changed = slices.Clone(st.Changed)
	c.cfg = st
}

// demoEditor serves the invented settings, site defaults, and review preview for the screenshots.
type demoEditor struct {
	instance api.ConfigView
	defaults api.ConfigView
	preview  api.Preview
}

func (e *demoEditor) InstanceConfig(context.Context, string) (api.ConfigView, error) {
	return e.instance, nil
}

func (e *demoEditor) DefaultsConfig(context.Context) (api.ConfigView, error) {
	return e.defaults, nil
}

func (e *demoEditor) WorkshopItem(_ context.Context, id uint64) (api.WorkshopItem, error) {
	return api.WorkshopItem{ID: id, Listed: true}, nil
}

func (e *demoEditor) Preview(context.Context, api.SaveBody) (api.Preview, error) {
	return e.preview, nil
}

func (e *demoEditor) Save(context.Context, api.SaveBody, string, string) (string, error) {
	return "demo", nil
}

func (e *demoEditor) SaveState(context.Context) (api.SaveState, error) {
	return api.SaveState{}, nil
}

func (e *demoEditor) CancelSave(context.Context, string) error {
	return nil
}

func demoSettings(own, siteDef map[string]string) []api.ConfigSetting {
	dzoDef := map[string]string{
		"updates.policy":                       `"auto"`,
		"updates.check_interval":               `"1h"`,
		"updates.apply_with_scheduled_restart": `false`,
		"restarts.announce.minutes":            `0`,
		"restarts.announce.lock":               `0`,
		"restarts.announce.kick":               `0`,
		"updates.restart_announce.minutes":     `0`,
		"updates.restart_announce.lock":        `0`,
		"updates.restart_announce.kick":        `0`,
	}
	fields := configedit.Fields()
	out := make([]api.ConfigSetting, 0, len(fields))
	for _, f := range fields {
		s := api.ConfigSetting{Field: f, Default: json.RawMessage("null")}
		if v, ok := own[f.Path]; ok {
			s.Own = json.RawMessage(v)
		}
		if v, ok := siteDef[f.Path]; ok {
			s.Default, s.DefaultFrom = json.RawMessage(v), "site"
		} else if v, ok := dzoDef[f.Path]; ok {
			s.Default, s.DefaultFrom = json.RawMessage(v), "dzo"
		}
		out = append(out, s)
	}
	return out
}

func newDemoEditor(now time.Time) *demoEditor {
	siteOwn := map[string]string{
		"restarts.schedule":                `["04:00","16:00"]`,
		"restarts.announce.minutes":        `30`,
		"restarts.announce.lock":           `7`,
		"restarts.announce.kick":           `3`,
		"updates.quiet_hours":              `["19:00-23:00"]`,
		"updates.min_restart_interval":     `"2h"`,
		"updates.restart_announce.minutes": `15`,
		"updates.restart_announce.lock":    `5`,
		"updates.restart_announce.kick":    `2`,
	}
	instOwn := map[string]string{
		"restarts.schedule":   `["06:00","18:00"]`,
		"updates.quiet_hours": `["20:00-23:00"]`,
	}
	return &demoEditor{
		instance: api.ConfigView{
			Commit:   "9f2c41d",
			Editable: true,
			Zone:     "Europe/Berlin (CET)",
			Ways:     []string{"chat", "notification"},
			Mods: []api.ConfigEntry{
				{Mod: "1559212036", ID: 1559212036, On: true, Name: "Community Framework"},
				{Mod: "2900000001", ID: 2900000001, On: true, Name: "Better Lanterns"},
				{Mod: "2900000002", ID: 2900000002, On: false, Name: "Quiet Rivers"},
				{Mod: "dzo-admin", On: true, Server: true, Name: "dzo-admin"},
			},
			Settings: demoSettings(instOwn, siteOwn),
		},
		defaults: api.ConfigView{
			Commit:   "9f2c41d",
			Editable: true,
			Zone:     "Europe/Berlin (CET)",
			Ways:     []string{"chat", "notification"},
			Servers:  []string{demoInst, "livonia", "sakhal-test"},
			Settings: demoSettings(siteOwn, nil),
		},
		preview: api.Preview{
			Files: []api.FileDiff{{
				Path:     "instances/" + demoInst + "/instance.yaml",
				Instance: demoInst,
				Lines: []configedit.DiffLine{
					{Op: "-", Text: "#  - {id: 2900000002}  # Quiet Rivers"},
					{Op: "+", Text: "  - {id: 2900000002}  # Quiet Rivers"},
				},
			}},
			Effects: []api.Scoped{
				{Text: "downloads 84 MB first (1 mod)"},
				{Instance: demoInst, Text: "at the next start, scheduled " + demoNext(now).Format("15:04")},
			},
			AlsoIn: []api.AlsoIn{{
				Instance: "livonia",
				Title:    "Quiet Rivers",
				Edit:     configedit.Edit{Instance: "livonia", Action: configedit.ModOn, Mod: "2900000002"},
			}},
			Message: demoInst + ": switch on Quiet Rivers",
		},
	}
}

// demoEnv is the invented installation "home" with three instances and an admin called mara logged in.
func demoEnv(t *testing.T) (url string, ctl *demoControl) {
	t.Helper()
	dir, now, ctx := t.TempDir(), time.Now(), t.Context()
	hubs := admin.NewRegistry(dir)
	audit := admin.NewAudit(filepath.Join(dir, "audit.jsonl"))
	apiSrv := api.New("home", "0.12.0", hubs, api.NewTokenStore(filepath.Join(dir, "tokens.json")), audit)
	st, err := moderation.Open(ctx, filepath.Join(dir, "dzo.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	demoStore(t, st, now)
	apiSrv.Moderation, apiSrv.Accounts, apiSrv.Vehicles, apiSrv.Structures = webMod{st}, st, st, demoStructures(now)
	apiSrv.GeoIP = geoiptest.Legacy(t, map[string]string{"198.51.100.0/24": "DE", "203.0.113.0/24": "CZ", "192.0.2.0/24": "SE"})
	apiSrv.TilesDir = os.Getenv("DZO_SCREENSHOT_TILES")

	ctl = &demoControl{history: demoHistory(now)}
	apiSrv.Control = ctl
	apiSrv.Editor = newDemoEditor(now)
	main := hubs.Add(admin.NewHub(demoInst))
	main.SetRestart(demoCountdown(now))
	demoFeed(t, filepath.Join(dir, "feed.jsonl"), now)
	require.NoError(t, main.UseFeedLog(&admin.FeedLog{Path: filepath.Join(dir, "feed.jsonl")}))
	livonia := hubs.Add(admin.NewHub("livonia"))
	livonia.SetRestart(demoWaiting(now))
	hubs.Add(admin.NewHub("sakhal-test")).SetRestart(jobs.State{Server: "inactive", Announce: demoAnnounce,
		Maintenance: &jobs.Mark{Since: now.Add(-47 * time.Minute), By: "mara", StartAfterReboot: true}})

	first := demoSync(t)
	hello := first
	hello.Hello = true
	hello.Types = &admin.TypesChunk{Hash: "h", Total: 4, Names: []string{"AKM", "BandageDressing", "Mosin9130", "TacticalBaconCan"}}
	hello.Parties = demoParties(t)
	main.Sync(hello)
	second := admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.12.0", World: "enoch", Clock: 21*60 + 40, Has: []string{"players", "vehicles", "clock"},
		Players:  []admin.Player{{SteamID: "76561199999999051", Name: "Damp Sock", Alive: true, Health: 80, X: 6000, Z: 6000}, {SteamID: "76561199999999052", Name: "Ferryman", Alive: true, Health: 66, X: 4000, Z: 9000}},
		Vehicles: []admin.Vehicle{{ID: "1.1.1.1", Kind: "car", Type: "Offroad_02"}}}
	livonia.Sync(second)
	// The uptime counts from the hello; this mod has been connected for a while.
	main.Status().Hello.Since = now.Add(-253 * time.Minute)
	livonia.Status().Hello.Since = now.Add(-190 * time.Minute)
	seen := []moderation.VehicleSeen{}
	for _, v := range main.Vehicles() {
		if !v.Stored {
			seen = append(seen, moderation.VehicleSeen{ID: v.ID, Type: v.Type, Driver: v.Driver, DriverName: v.DriverName, DrivenAt: v.DrivenAt})
		}
	}
	require.NoError(t, st.SyncVehicles(ctx, demoInst, seen, now.Add(-90*24*time.Hour)))

	// A mod that stops reporting counts as disconnected after a few seconds: keep both alive.
	stop, wg := make(chan struct{}), sync.WaitGroup{}
	wg.Go(func() {
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				main.Sync(admin.SyncRequest{Proto: 1})
				livonia.Sync(admin.SyncRequest{Proto: 1})
			}
		}
	})
	t.Cleanup(func() { close(stop); wg.Wait() })

	for i, a := range []admin.AuditEntry{
		{Actor: "web:76561199999999091", Source: "web", Client: "192.0.2.20", Action: "message", Detail: "Restart in two hours", OK: true, Result: "sent"},
		{Actor: "web:76561199999999090", Source: "web", Client: "192.0.2.21", Action: "player_heal", Target: demoPlayers[2].id(), OK: true, Result: "healed"},
		{Actor: "web:76561199999999090", Source: "web", Client: "192.0.2.21", Action: "vehicle_repair", Target: "18.4.11.9", Detail: "wheels", OK: true, Result: "repaired"},
		{Actor: "nightly", Source: "cli", Action: "vehicle_delete", Target: "18.4.9.7", Detail: "cleanup: not driven for 60 days", OK: true, Result: "deleted"},
	} {
		a.Instance, a.Time = demoInst, now.Add(-time.Duration(80-17*i)*time.Minute).UTC()
		require.NoError(t, audit.Log(a))
	}

	ats := httptest.NewServer(apiSrv.Handler())
	t.Cleanup(ats.Close)
	token, _, err := apiSrv.Tokens.Create("web", api.RoleAdmin, nil, false, true, time.Hour)
	require.NoError(t, err)
	const (
		mara  = "76561199999999090"
		jonas = "76561199999999091"
		elena = "76561199999999092"
	)
	require.NoError(t, st.PutPerson(ctx, moderation.Person{SteamID: mara, Name: "mara", Username: "mara", Grants: []moderation.Grant{{Instance: "*", Role: string(api.RoleAdmin)}}}, now))
	require.NoError(t, st.PutPerson(ctx, moderation.Person{SteamID: jonas, Name: "jonas", Username: "jonas", Grants: []moderation.Grant{{Instance: demoInst, Role: string(api.RoleOperator)}, {Instance: "livonia", Role: string(api.RoleModerator)}}}, now))
	require.NoError(t, st.PutPerson(ctx, moderation.Person{SteamID: elena, Name: "elena", Username: "elena", Grants: []moderation.Grant{{Instance: "*", Role: string(api.RoleViewer)}}}, now))
	require.NoError(t, st.SetTOTP(ctx, mara, []byte("12345678901234567890")))
	_, recoveryHashes, err := auth.NewRecoveryCodes()
	require.NoError(t, err)
	require.NoError(t, st.SetRecoveryCodes(ctx, mara, recoveryHashes))
	session, hash, err := auth.NewSecret("dzs_")
	require.NoError(t, err)
	require.NoError(t, st.CreateSession(ctx, hash, mara, "", now))
	assets := t.TempDir()
	useRealAssets(t, assets)
	srv, err := New(&Backend{Name: "home", Client: apiclient.New(ats.URL, token)}, Options{Version: "0.12.0", Assets: assets})
	require.NoError(t, err)
	ws := httptest.NewServer(withSession(srv.Handler(), session))
	t.Cleanup(ws.Close)
	apiSrv.Login = api.LoginSettings{WebURL: ws.URL}
	return ws.URL, ctl
}

func demoParties(t *testing.T) []admin.Party {
	t.Helper()
	p := demoPlayers
	return []admin.Party{
		{ID: 3, Name: "Sawmill Crew", Owner: p[0].biguid(t), Members: []admin.PartyMember{{GUID: p[0].biguid(t), Name: p[0].name}, {GUID: p[1].biguid(t), Name: p[1].name}}},
		{ID: 5, Name: "Harbour", Owner: p[3].biguid(t), Members: []admin.PartyMember{{GUID: p[3].biguid(t), Name: p[3].name}, {GUID: p[7].biguid(t), Name: p[7].name}}},
	}
}

// shoot writes the part of the page from the top of sel (the top of the page when empty) down to height CSS
// pixels, or to the end of sel when height is 0, as docs/images/<name>.webp. Without sel it is the window as it
// is: a capture beyond the viewport resizes the page, which moves a map and the end of the event log.
func (b *browser) shoot(t *testing.T, name, sel string, height float64) {
	t.Helper()
	var r []float64
	js := `[0,0,innerWidth,innerHeight]`
	if sel != "" {
		js = `(function(){var r=document.querySelector(` + strconv.Quote(sel) + `).getBoundingClientRect();return [Math.max(0,r.left+scrollX-16),Math.max(0,r.top+scrollY-12),Math.min(innerWidth,r.width+32),r.height+24];})()`
	}
	b.run(t, chromedp.Evaluate(`document.fonts.ready.then(function(){return true})`, nil), chromedp.Sleep(400*time.Millisecond), chromedp.Evaluate(js, &r))
	require.Len(t, r, 4)
	if height > 0 {
		r[3] = height
	}
	var img []byte
	b.run(t, chromedp.ActionFunc(func(ctx context.Context) (err error) {
		img, err = cdppage.CaptureScreenshot().WithFormat(cdppage.CaptureScreenshotFormatWebp).WithQuality(85).WithCaptureBeyondViewport(sel != "").
			WithClip(&cdppage.Viewport{X: r[0], Y: r[1], Width: r[2], Height: r[3], Scale: 1}).Do(ctx)
		return err
	}))
	require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("DZO_SCREENSHOT_DIR"), name+".webp"), img, 0o644)) //nolint:gosec // published documentation
}

func TestScreenshots(t *testing.T) {
	require.NotEmpty(t, os.Getenv("DZO_SCREENSHOT_DIR"), "run make screenshots")
	base, ctl := demoEnv(t)
	b := newBrowserWithin(t, 3*time.Minute)
	size := func(w, h int64) chromedp.Action { return chromedp.EmulateViewport(w, h, chromedp.EmulateScale(1.5)) }
	open := func(path, wait string) {
		t.Helper()
		b.run(t, chromedp.Navigate(base+path), chromedp.WaitVisible(wait, chromedp.ByQuery))
	}
	p := demoPlayers

	b.run(t, size(1200, 650))
	open("/", "#restart-livonia")
	b.shoot(t, "dashboard", "", 0)
	b.clickUntil(t, "#restart-livonia", func() bool { return b.count("#ctl[open] .cdform") == 1 })
	b.shoot(t, "restart-form", "", 0)

	ctl.setConfig(api.ConfigState{
		Changed:  []string{"dzo-restart-chernarus.timer", "instances/chernarus/instance.yaml", "site.yaml"},
		Announce: demoAnnounce,
	})
	open("/", "#apply-home")
	b.shoot(t, "config-notice", "section.cfg", 0)
	ctl.setConfig(api.ConfigState{})

	b.run(t, size(1200, 900))
	open(demoBase, "#rhist summary")
	b.clickUntil(t, "#rhist summary", func() bool { return b.count("#rhist[open]") == 1 })
	b.shoot(t, "restarts", "section:has(#rhist)", 0)
	open(demoBase, "#player-"+p[0].id()+" button[data-rowpanel]")
	b.run(t, chromedp.WaitVisible("a[href*='label=']", chromedp.ByQuery))
	b.shoot(t, "vehicles", "section:has([hx-get$='/vehicles'])", 0)
	b.clickUntil(t, "#player-"+p[0].id()+" button[data-rowpanel]", func() bool { return b.count("tr.rowpanel") == 1 })
	b.shoot(t, "players", "section:has([hx-get$='/players'])", 0)

	open(demoBase, "[hx-get$='/bases/f21.7.3.1/panel']")
	b.clickUntil(t, "[data-poll][hx-get$='/bases'] [hx-get*='/bases/f21.7.3.1/panel']", func() bool { return b.count("tr.rowpanel") == 1 })
	b.shoot(t, "bases", "section:has([data-poll][hx-get$='/bases'])", 0)

	b.run(t, size(1200, 620))
	open(demoBase+"/events", "#evlog li")
	b.shoot(t, "events", "", 0)

	b.run(t, size(1200, 710))
	open("/b/home/players", "table")
	b.shoot(t, "player-database", "", 0)
	b.run(t, size(1200, 620))
	open("/b/home/players/"+p[8].id(), ".verdict")
	b.shoot(t, "player", "", 0)
	b.run(t, size(1200, 390))
	open("/b/home/bans", "table")
	b.shoot(t, "bans", "", 0)
	b.run(t, size(1200, 960))
	open("/b/home/bans/1", "main h1")
	b.shoot(t, "ban", "", 0)
	b.run(t, size(1200, 450))
	open("/b/home/audit", "table")
	b.shoot(t, "audit", "", 0)

	b.run(t, size(1200, 760))
	open(demoBase+"/map", ".leaflet-container")
	require.Eventually(t, func() bool { return b.count(".pm-wrap") == 8 && b.count(".mi-wrap") >= 8 }, 10*time.Second, 100*time.Millisecond)
	b.run(t, chromedp.Sleep(time.Second)) // the tiles fade in
	b.shoot(t, "map", "", 0)
	open(demoBase+"/map?player="+p[0].id()+"&name=Mossback", ".leaflet-tooltip")
	// The link zooms to 2 px/m. The imagery has 1 px/m; show it at half of that.
	var zoom float64
	b.run(t, chromedp.Evaluate(`document.getElementById('map')._dzoMap.getZoom()`, &zoom))
	b.mapZoom(t, zoom-2)
	b.clickUntil(t, `[aria-label^="Player Mossback"]`, func() bool { return b.count(".ctx [role=menuitem]") > 0 })
	b.run(t, chromedp.Sleep(time.Second))
	b.shoot(t, "map-player", "", 0)

	b.run(t, size(1200, 1400))
	open("/b/home/settings", ".setform.live")
	var defaultsEnd float64
	b.run(t, chromedp.Evaluate(`Math.ceil(document.querySelector('.setpart').getBoundingClientRect().bottom + scrollY + 24)`, &defaultsEnd))
	b.shoot(t, "site-defaults", "", defaultsEnd)

	open("/users", "form[action='/users']")
	var peopleEnd float64
	b.run(t, chromedp.Evaluate(`Math.ceil(document.querySelector('main').getBoundingClientRect().bottom + scrollY + 20)`, &peopleEnd))
	b.shoot(t, "people", "", peopleEnd)

	open("/account", "form[action='/account/sessions/delete']")
	var accountEnd float64
	b.run(t, chromedp.Evaluate(`Math.ceil(document.querySelector('main').getBoundingClientRect().bottom + scrollY + 20)`, &accountEnd))
	b.shoot(t, "account", "", accountEnd)

	b.run(t, size(1200, 720))
	open(demoBase+"/settings", ".setform.live")
	var modsEnd float64
	b.run(t, chromedp.Evaluate(`Math.ceil(document.querySelector('.mods').getBoundingClientRect().bottom + scrollY + 20)`, &modsEnd))
	b.shoot(t, "settings-mods", "", modsEnd)
	b.shoot(t, "settings-times", ".setpart", 0)
	b.clickUntil(t, `input[role=switch][aria-label="Quiet Rivers"]`, func() bool { return !b.truth(`document.querySelector('.setbar').hidden`) })
	b.clickUntil(t, ".setbar .review", func() bool { return b.count("#review[open] .rvform") == 1 })
	b.run(t, chromedp.Evaluate(`window.scrollTo(0, 0)`, nil))
	b.shoot(t, "settings-review", "", 0)
}
