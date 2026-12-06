// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

const (
	baseSteam = "76561198000000001"
	// baseFlag and baseHouse are the ids of dzo-admin: f<persistent id> for a flag, r<persistent id> for a
	// rebuilt building.
	baseFlag  = "f1.2.3.4"
	baseHouse = "r5.6.7.8"
)

type fakeStructures struct {
	recs map[string]moderation.StructureRecord
	err  error
}

func (f fakeStructures) StructureRecords(context.Context, string) (map[string]moderation.StructureRecord, error) {
	return f.recs, f.err
}

// flagMark is the marker of dzo-admin's Flags.c: the layer "Flags", the source "flags", a point, the label
// "Flag" and the refresher time as the ttl.
func flagMark(id string, x, z float64, ttl int, props ...admin.KV) admin.Marker {
	return admin.Marker{Layer: "Flags", ID: id, Source: "flags", Shape: "point", X: x, Y: 10, Z: z,
		Label: "Flag", TTL: ttl, Visibility: "operator", Props: props}
}

// territoryMark is the territory circle of dzo-admin's Flags.c: the layer "Territories", the source
// "territory", the id "t" and the flag's id, and the name of the territory as the label.
func territoryMark(flagID string, x, z, radius float64, name string) admin.Marker {
	return admin.Marker{Layer: "Territories", ID: "t" + flagID, Source: "territory", Shape: "circle",
		X: x, Y: 10, Z: z, Radius: radius, Label: name, Visibility: "operator"}
}

// houseMark is the marker of a rebuilt house in dzo-admin's Rebuilt.c: the layer "Rebuilt houses", the
// source "rebuilt" and the decay time as the ttl.
func houseMark(id string, x, z float64, ttl int, label string, props ...admin.KV) admin.Marker {
	return admin.Marker{Layer: "Rebuilt houses", ID: id, Source: "rebuilt", Shape: "point", X: x, Y: 10,
		Z: z, Label: label, TTL: ttl, Visibility: "operator", Props: props}
}

// syncBaseMarkers plays a mod that reports the given markers.
func syncBaseMarkers(e *env, ms ...admin.Marker) {
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.9.0", World: "chernarusplus", Markers: ms})
}

// baseStore is a player database that knows baseSteam as Robert on alpha.
func baseStore(t *testing.T, e *env) string {
	t.Helper()
	st, err := moderation.Open(t.Context(), filepath.Join(t.TempDir(), "dzo.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.PlayerJoined(t.Context(), "alpha", baseSteam, "Robert", time.Unix(1700000000, 0).UTC()))
	e.srv.Moderation = fakeModeration{st: st}
	guid, err := moderation.DeriveBIGUID(baseSteam)
	require.NoError(t, err)
	return guid
}

// basesOf reads the bases of alpha with the given token and returns them.
func basesOf(t *testing.T, e *env, tok string) (int, []byte, []Base) {
	t.Helper()
	c, b := e.do("GET", "/api/v1/instances/alpha/bases", tok, "")
	if c != 200 {
		return c, b, nil
	}
	var got []Base
	require.NoError(t, json.Unmarshal(b, &got), "%s", b)
	return c, b, got
}

// A flag with an Expansion territory takes the name of the territory, and the territory owner resolves to the
// player the database knows behind the BI GUID the mod reports.
func TestBasesFlagWithTerritory(t *testing.T) {
	e := newEnv(t)
	guid := baseStore(t, e)
	syncBaseMarkers(e,
		flagMark(baseFlag, 100, 200, 86000,
			admin.KV{K: "territory", V: "Bob's Keep"}, admin.KV{K: "owner_id", V: guid},
			admin.KV{K: "owner_name", V: "Bob"}),
		territoryMark(baseFlag, 100, 200, 50, "Bob's Keep"))
	c, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Equal(t, 200, c, "%s", b)
	require.Len(t, got, 1)
	base := got[0]
	require.Equal(t, baseFlag, base.ID)
	require.Equal(t, "flag", base.Kind)
	require.Equal(t, "Bob's Keep", base.Name)
	require.Equal(t, "Bob's Keep", base.Territory)
	require.Equal(t, "TerritoryFlag", base.Type)
	require.InDelta(t, 100.0, base.X, 1e-6)
	require.InDelta(t, 200.0, base.Z, 1e-6)
	require.Equal(t, 86000, base.TTL)
	require.False(t, base.Expired)
	require.Equal(t, &BasePlayer{GUID: guid, SteamID: baseSteam, Name: "Robert"}, base.Owner)
	require.Empty(t, base.Parts)
	require.Empty(t, base.Decay)
	require.Nil(t, base.BuiltBy)
	require.Nil(t, base.BuiltAt)
	require.Nil(t, base.WorkedBy)
	require.Nil(t, base.WorkedAt)
	require.Empty(t, base.WorkKind)
}

// The owner of a territory who never connected to these servers stays the BI GUID with the name the mod
// reports for them.
func TestBasesOwnerUnknown(t *testing.T) {
	e := newEnv(t)
	baseStore(t, e)
	stranger, err := moderation.DeriveBIGUID("76561198000000002")
	require.NoError(t, err)
	syncBaseMarkers(e,
		flagMark(baseFlag, 100, 200, 0,
			admin.KV{K: "territory", V: "Bob's Keep"}, admin.KV{K: "owner_id", V: stranger},
			admin.KV{K: "owner_name", V: "Bob"}),
		territoryMark(baseFlag, 100, 200, 50, "Bob's Keep"))
	_, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Len(t, got, 1, "%s", b)
	require.Equal(t, &BasePlayer{GUID: stranger, Name: "Bob"}, got[0].Owner)
	require.Empty(t, got[0].Owner.SteamID)
}

// A flag without a territory is a flag with its refresher state, a rebuilt house is a house with its parts and
// its decay state. A rebuilt well and a tunnel entrance are no bases.
func TestBasesPlainFlagAndHouse(t *testing.T) {
	e := newEnv(t)
	syncBaseMarkers(e,
		flagMark("f9.9.9.9", 900, 900, 0, admin.KV{K: "refresher", V: "expired"}),
		houseMark(baseHouse, 950, 950, 0, "House",
			admin.KV{K: "type", V: "Land_House_1W01"}, admin.KV{K: "parts", V: "3/7"},
			admin.KV{K: "decay", V: "worn down"}),
		admin.Marker{Layer: "Rebuilt wells", ID: "r7.7.7.7", Source: "rebuilt", Shape: "point", X: 960, Z: 960,
			Label: "Land_WaterWell_Brick", Visibility: "operator", Props: []admin.KV{{K: "parts", V: "1/2"}}},
		admin.Marker{Layer: "Tunnel entrances", ID: "r8.8.8.8", Source: "tunnel", Shape: "point", X: 970, Z: 970,
			Label: "Tunnel entrance", Visibility: "viewer", Props: []admin.KV{{K: "ladder", V: "none"}}})
	_, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Len(t, got, 2, "%s", b)
	// Sorted by name: "Flag" before "Land_House_1W01".
	flag, house := got[0], got[1]
	require.Equal(t, "f9.9.9.9", flag.ID)
	require.Equal(t, "flag", flag.Kind)
	require.Equal(t, "Flag", flag.Name)
	require.Empty(t, flag.Territory)
	require.Empty(t, flag.Owner)
	require.True(t, flag.Expired)
	require.Zero(t, flag.TTL)
	require.Equal(t, baseHouse, house.ID)
	require.Equal(t, "house", house.Kind)
	require.Equal(t, "Land_House_1W01", house.Name)
	require.Equal(t, "Land_House_1W01", house.Type)
	require.Equal(t, "3/7", house.Parts)
	require.Equal(t, "worn down", house.Decay)
	require.Zero(t, house.TTL)
}

// A flag marker carries the class of its flag, so a flag of a subclass shows that class. Without the prop the
// class of a flag is TerritoryFlag, as a mod before 0.9.0 sends it.
func TestBasesFlagNamesItsClass(t *testing.T) {
	e := newEnv(t)
	syncBaseMarkers(e,
		flagMark("f5.6.7.8", 900, 900, 86000, admin.KV{K: "type", V: "DayZed_TerritoryFlag"}))
	_, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Len(t, got, 1, "%s", b)
	require.Equal(t, "flag", got[0].Kind)
	require.Equal(t, "DayZed_TerritoryFlag", got[0].Type)
}

// A rebuilt house takes the name of the territory its centre lies in. Two overlapping territories: the
// nearer centre wins. Without a type prop the mod's label names the house.
func TestBasesHouseInsideTerritory(t *testing.T) {
	e := newEnv(t)
	syncBaseMarkers(e,
		flagMark("f1", 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}),
		territoryMark("f1", 100, 200, 50, "Bob's Keep"),
		flagMark("f2", 120, 200, 86000, admin.KV{K: "territory", V: "Alice's Yard"}),
		territoryMark("f2", 120, 200, 50, "Alice's Yard"),
		// 15 m from Bob's Keep, 5 m from Alice's Yard.
		houseMark("r1", 115, 200, 0, "Land_House_1W01", admin.KV{K: "parts", V: "3/7"}),
		// 40 m from Bob's Keep, 60 m from Alice's Yard.
		houseMark("r2", 60, 200, 0, "Land_House_2W02", admin.KV{K: "parts", V: "1/7"}),
		// 200 m from any territory.
		houseMark("r3", 100, 400, 0, "Land_House_1W02", admin.KV{K: "parts", V: "2/7"}))
	_, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Len(t, got, 5, "%s", b)
	byID := map[string]Base{}
	for _, base := range got {
		byID[base.ID] = base
	}
	require.Equal(t, "Alice's Yard", byID["r1"].Name, "the nearer centre wins")
	require.Equal(t, "Alice's Yard", byID["r1"].Territory)
	require.Equal(t, "Bob's Keep", byID["r2"].Name)
	require.Equal(t, "Bob's Keep", byID["r2"].Territory)
	require.Equal(t, "Land_House_1W02", byID["r3"].Name)
	require.Empty(t, byID["r3"].Territory)
}

// The records say who built the flag and who last worked on a house, and when.
func TestBasesRecordsJoined(t *testing.T) {
	e := newEnv(t)
	built, worked := time.Unix(1700000000, 0).UTC(), time.Unix(1700000500, 0).UTC()
	e.srv.Structures = fakeStructures{recs: map[string]moderation.StructureRecord{
		baseFlag: {ID: baseFlag, Type: "TerritoryFlag", BuiltBy: baseSteam, BuiltName: "alice", BuiltAt: built,
			WorkBy: baseSteam, WorkName: "alice", WorkAt: built, WorkKind: "build"},
		baseHouse: {ID: baseHouse, Type: "Land_House_1W01", WorkBy: baseSteam, WorkName: "alice",
			WorkAt: worked, WorkKind: "repair"},
	}}
	syncBaseMarkers(e,
		flagMark(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}),
		territoryMark(baseFlag, 100, 200, 50, "Bob's Keep"),
		houseMark(baseHouse, 900, 900, 3600, "Land_House_1W01", admin.KV{K: "parts", V: "3/7"}))
	_, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Len(t, got, 2, "%s", b)
	byID := map[string]Base{}
	for _, base := range got {
		byID[base.ID] = base
	}
	flag, house := byID[baseFlag], byID[baseHouse]
	require.Equal(t, &BasePlayer{SteamID: baseSteam, Name: "alice"}, flag.BuiltBy)
	require.NotNil(t, flag.BuiltAt)
	require.True(t, flag.BuiltAt.Equal(built))
	require.Equal(t, &BasePlayer{SteamID: baseSteam, Name: "alice"}, house.WorkedBy)
	require.NotNil(t, house.WorkedAt)
	require.True(t, house.WorkedAt.Equal(worked))
	require.Equal(t, "repair", house.WorkKind)
	require.Equal(t, 3600, house.TTL)
	require.Nil(t, house.BuiltBy, "the house has no recorded build")
	require.Nil(t, house.BuiltAt)
}

// A viewer does not see the operator markers, so dzo reports no bases: an empty list, not an error.
func TestBasesHiddenFromViewer(t *testing.T) {
	e := newEnv(t)
	syncBaseMarkers(e,
		flagMark(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}),
		territoryMark(baseFlag, 100, 200, 50, "Bob's Keep"),
		houseMark(baseHouse, 900, 900, 3600, "Land_House_1W01", admin.KV{K: "parts", V: "3/7"}))
	c, b := e.do("GET", "/api/v1/instances/alpha/bases", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	require.JSONEq(t, "[]", string(b), "the viewer gets an empty list, not null")
}

func TestBasesRecordError(t *testing.T) {
	e := newEnv(t)
	e.srv.Structures = fakeStructures{err: errors.New("disk")}
	syncBaseMarkers(e, flagMark(baseFlag, 100, 200, 86000))
	c, b := e.do("GET", "/api/v1/instances/alpha/bases", e.token(RoleOperator, nil, false), "")
	require.Equal(t, http.StatusInternalServerError, c)
	require.Contains(t, string(b), "the structure records could not be read")
}

// A player database that cannot answer leaves the owner unresolved, so the route fails instead of showing a
// base without its owner.
func TestBasesOwnerLookupError(t *testing.T) {
	e := newEnv(t)
	st, err := moderation.Open(t.Context(), filepath.Join(t.TempDir(), "dzo.sqlite"))
	require.NoError(t, err)
	require.NoError(t, st.Close())
	e.srv.Moderation = fakeModeration{st: st}
	guid, err := moderation.DeriveBIGUID(baseSteam)
	require.NoError(t, err)
	syncBaseMarkers(e, flagMark(baseFlag, 100, 200, 86000,
		admin.KV{K: "territory", V: "Bob's Keep"}, admin.KV{K: "owner_id", V: guid}))
	c, _ := e.do("GET", "/api/v1/instances/alpha/bases", e.token(RoleOperator, nil, false), "")
	require.Equal(t, http.StatusInternalServerError, c)
}

// The flag marker lists the members of its territory: the BI GUID, the rank (owner, moderator, member) and the
// name; a member a player of these servers is known behind gets their Steam ID. A malformed prop is skipped.
func TestBasesListMembers(t *testing.T) {
	e := newEnv(t)
	guidB := baseStore(t, e) // the database knows baseSteam as Robert
	guidA, err := moderation.DeriveBIGUID("76561198000000009")
	require.NoError(t, err)
	syncBaseMarkers(e,
		flagMark(baseFlag, 100, 200, 86000,
			admin.KV{K: "territory", V: "Bob's Keep"},
			admin.KV{K: "territory_id", V: "7"},
			admin.KV{K: "member", V: guidA + " 2 Bob"},
			admin.KV{K: "member", V: guidB + " 0 Al Ice"},
			admin.KV{K: "member", V: "onlyguid"}),
		territoryMark(baseFlag, 100, 200, 50, "Bob's Keep"))
	c, b, got := basesOf(t, e, e.token(RoleOperator, nil, false))
	require.Equal(t, 200, c, "%s", b)
	require.Len(t, got, 1)
	require.Equal(t, 7, got[0].TerritoryID)
	require.Equal(t, []BaseMember{
		{GUID: guidA, Name: "Bob", Rank: "owner"},
		{GUID: guidB, SteamID: baseSteam, Name: "Robert", Rank: "member"},
	}, got[0].Members)
}

// The base actions need a mod that reports them: without the hello feature every route answers 409.
func TestBaseActionsNeedFeature(t *testing.T) {
	e := newEnv(t)
	syncBaseMarkers(e, flagMark(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}))
	tok := e.token(RoleAdmin, nil, false)
	for _, rq := range []struct{ method, path, body string }{
		{"POST", "/api/v1/instances/alpha/flags/" + baseFlag + "/charge", ""},
		{"POST", "/api/v1/instances/alpha/flags/" + baseFlag + "/members", `{"steam_id":"` + baseSteam + `"}`},
		{"DELETE", "/api/v1/instances/alpha/flags/" + baseFlag + "/members/x", ""},
		{"POST", "/api/v1/instances/alpha/flags/" + baseFlag + "/destroy", `{"confirm":"Bob's Keep"}`},
	} {
		c, b := e.do(rq.method, rq.path, tok, rq.body)
		require.Equal(t, 409, c, "%s %s: %s", rq.method, rq.path, b)
		require.Contains(t, string(b), "does not report base actions", "%s", b)
	}
}

// The destroy is confirmed with the name of the territory, trimmed, and with the id of a flag that has no
// territory; a typo is refused before anything is queued.
func TestDestroyConfirm(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	syncBaseMarkers(e,
		flagMark(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}),
		flagMark("f9.9.9.9", 300, 400, 86000),
		territoryMark(baseFlag, 100, 200, 50, "Bob's Keep"))
	e.helloFeatures("base_actions")
	tok := e.token(RoleAdmin, nil, false)
	c, b := e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/destroy", tok, `{"confirm":"  Bob's Keep "}`)
	require.Equal(t, 200, c, "%s", b)
	require.Contains(t, string(b), `"ok":true`)
	cmd := e.lastCommand(t, admin.KindBaseDestroy)
	require.Equal(t, baseFlag, cmd.Flag)
	require.Equal(t, "Bob's Keep", cmd.Text, "the confirmation is trimmed")
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/destroy", tok, `{"confirm":"bob's keep"}`)
	require.Equal(t, 400, c)
	require.Contains(t, string(b), "confirm does not match the territory name", "%s", b)
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/f9.9.9.9/destroy", tok, `{"confirm":"f9.9.9.9"}`)
	require.Equal(t, 200, c, "%s", b)
	require.Equal(t, "f9.9.9.9", e.lastCommand(t, admin.KindBaseDestroy).Text)
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/f9.9.9.9/destroy", tok, `{"confirm":"Flag"}`)
	require.Equal(t, 400, c)
	require.Contains(t, string(b), "confirm does not match the flag id", "%s", b)
	c, _ = e.do("POST", "/api/v1/instances/alpha/flags/f0.0.0.0/destroy", tok, `{"confirm":"x"}`)
	require.Equal(t, 404, c)
}

// Adding a member takes the plain Steam ID: dzo derives the BI GUID Expansion keys a member by, and names the
// member with the name the player database knows (the Steam ID when it knows none).
func TestMemberAddDerivesGUID(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	baseStore(t, e)
	syncBaseMarkers(e, flagMark(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}))
	e.helloFeatures("base_actions")
	tok := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/members", tok, `{"steam_id":"`+baseSteam+`"}`)
	require.Equal(t, 200, c, "%s", b)
	cmd := e.lastCommand(t, admin.KindTerritoryMemberAdd)
	want, err := moderation.DeriveBIGUID(baseSteam)
	require.NoError(t, err)
	require.Equal(t, want, cmd.GUID)
	require.Equal(t, baseSteam, cmd.SteamID)
	require.Equal(t, "Robert", cmd.Text)
	// A Steam ID no player here has been seen with stays the name.
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/members", tok, `{"steam_id":"76561198000000042"}`)
	require.Equal(t, 200, c, "%s", b)
	require.Equal(t, "76561198000000042", e.lastCommand(t, admin.KindTerritoryMemberAdd).Text)
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/members", tok, `{"steam_id":"abc"}`)
	require.Equal(t, 400, c)
	require.Contains(t, string(b), "Steam ID", "%s", b)
}

// Charge and the member edits are for operators; destroying a base is for admins.
func TestBaseActionPermissions(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	syncBaseMarkers(e, flagMark(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}))
	e.helloFeatures("base_actions")
	op := e.token(RoleOperator, nil, false)
	c, _ := e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/destroy", op, `{"confirm":"Bob's Keep"}`)
	require.Equal(t, 403, c)
	c, b := e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/members", op, `{"steam_id":"`+baseSteam+`"}`)
	require.Equal(t, 200, c, "%s", b)
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/charge", op, "")
	require.Equal(t, 200, c, "%s", b)
	c, b = e.do("DELETE", "/api/v1/instances/alpha/flags/"+baseFlag+"/members/mF_Wg3Kb36jaNjTWf9B_iQQzAsqyHEXsppQOVEXBBWE=", op, "")
	require.Equal(t, 200, c, "%s", b)
	adm := e.token(RoleAdmin, nil, false)
	c, b = e.do("POST", "/api/v1/instances/alpha/flags/"+baseFlag+"/destroy", adm, `{"confirm":"Bob's Keep"}`)
	require.Equal(t, 200, c, "%s", b)
}
