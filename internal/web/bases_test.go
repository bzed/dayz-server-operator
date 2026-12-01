// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

const (
	baseSteam = "76561198000000001" // Robert, known to the player database of the test
	baseOther = "76561198000000003" // Dora, known by the record only
	baseFlag  = "f1.2.3.4"
	baseHouse = "r5.6.7.8"
)

// baseStructures is the record of who built or worked on a base, as the API server reads it.
type baseStructures map[string]moderation.StructureRecord

func (s baseStructures) StructureRecords(context.Context, string) (map[string]moderation.StructureRecord, error) {
	return s, nil
}

// flagMarker is the marker of dzo-admin's Flags.c: the layer "Flags", the source "flags", a point, the label
// "Flag" and the refresher time as the ttl.
func flagMarker(id string, x, z float64, ttl int, props ...admin.KV) admin.Marker {
	return admin.Marker{Layer: "Flags", ID: id, Source: "flags", Shape: "point", X: x, Y: 10, Z: z,
		Label: "Flag", TTL: ttl, Visibility: "operator", Props: props}
}

// territoryMarker is the circle of dzo-admin's Flags.c: the layer "Territories", the source "territory", the
// id "t" and the flag's id, and the name of the territory as the label.
func territoryMarker(flagID string, x, z, radius float64, name string) admin.Marker {
	return admin.Marker{Layer: "Territories", ID: "t" + flagID, Source: "territory", Shape: "circle",
		X: x, Y: 10, Z: z, Radius: radius, Label: name, Visibility: "operator"}
}

// houseMarker is the marker of a rebuilt house in dzo-admin's Rebuilt.c: the layer "Rebuilt houses", the
// source "rebuilt" and the decay time as the ttl.
func houseMarker(id string, x, z float64, ttl int, label string, props ...admin.KV) admin.Marker {
	return admin.Marker{Layer: "Rebuilt houses", ID: id, Source: "rebuilt", Shape: "point", X: x, Y: 10,
		Z: z, Label: label, TTL: ttl, Visibility: "operator", Props: props}
}

// syncBases plays a mod that reports the given base markers.
func syncBases(e *env, ms ...admin.Marker) {
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.9.0", World: "chernarusplus", Markers: ms})
}

func TestBasesFragment(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	require.NoError(t, e.st.PlayerJoined(t.Context(), "alpha", baseSteam, "Robert", time.Unix(1700000000, 0).UTC()))
	owner, err := moderation.DeriveBIGUID(baseSteam)
	require.NoError(t, err)
	stranger, err := moderation.DeriveBIGUID("76561198000000002")
	require.NoError(t, err)
	built := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	repaired := time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)
	e.api.Structures = baseStructures{
		baseFlag: {ID: baseFlag, Type: "TerritoryFlag", BuiltBy: baseSteam, BuiltName: "Robert", BuiltAt: built,
			WorkBy: baseSteam, WorkName: "Robert", WorkAt: built, WorkKind: "build"},
		"f2.0.0.0": {ID: "f2.0.0.0", Type: "TerritoryFlag", BuiltBy: baseSteam, BuiltName: "Robert", BuiltAt: built,
			WorkBy: baseSteam, WorkName: "Robert", WorkAt: built, WorkKind: "build"},
		baseHouse: {ID: baseHouse, Type: "Land_House_1W01", WorkBy: baseOther, WorkName: "Dora",
			WorkAt: repaired, WorkKind: "repair"},
	}
	syncBases(e,
		flagMarker(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}, admin.KV{K: "owner_id", V: owner}),
		territoryMarker(baseFlag, 100, 200, 50, "Bob's Keep"),
		flagMarker("f2.0.0.0", 300, 400, 0),
		houseMarker(baseHouse, 900, 900, 3600, "Land_House_1W01", admin.KV{K: "parts", V: "3/7"}),
		houseMarker("r6.6.6.6", 950, 950, 0, "Land_House_2W01"),
		flagMarker("f3.0.0.0", 500, 500, 0, admin.KV{K: "territory", V: "Bob's <Keep>"},
			admin.KV{K: "owner_id", V: stranger}, admin.KV{K: "owner_name", V: "Bob <b>"}))

	code, body, _ := e.get("/b/main/i/alpha/bases")
	require.Equal(t, 200, code, body)
	// The table has the six columns of the section and sorts by the name before anyone clicks a header.
	for _, want := range []string{`data-sort-default="0"`, `<th data-sort="text">Name</th>`, ">Player</th>", `<th data-sort="num">When</th>`,
		">Kind</th>", ">Position</th>", ">State</th>"} {
		require.Contains(t, body, want, "bases table")
	}
	// The territory flag shows its territory owner, linked to the player page of the database.
	require.Contains(t, body, `<a href="/b/main/players/`+baseSteam+`" title="`+owner+`">Robert</a> (owner)`,
		"the owner of the territory")
	require.Contains(t, body, "Bob&#39;s Keep", "the name of the territory")
	require.Contains(t, body, "refresher 23h 53m", "the refresher time left")
	// A plain flag shows the builder, without a label, and no state without a refresher.
	require.Contains(t, body, `<a href="/b/main/players/`+baseSteam+`" title="`+baseSteam+`">Robert</a></td>`, "the builder of the flag")
	require.Contains(t, body, `<td>-</td>`, "a flag without a refresher has no state")
	// The house shows the last worker with what they did, its parts and the time until it decays.
	require.Contains(t, body, `<a href="/b/main/players/`+baseOther+`" title="`+baseOther+`">Dora</a> (repaired)`, "the last worker")
	require.Contains(t, body, "parts 3/7", "the parts of the house")
	require.Contains(t, body, "decays in 1h 0m", "the time until the house decays")
	// A base nobody worked on reads unknown.
	require.Contains(t, body, `<span class="mute">unknown</span>`, "a base without a record")
	// An owner dzo does not know keeps the name the mod reported, without a link, with the GUID as the title.
	require.Contains(t, body, `<span title="`+stranger+`">Bob &lt;b&gt;</span>`, "an unknown owner")
	require.NotContains(t, body, `<span title="`+stranger+`"><a`, "an unknown owner has no link")
	// Names from the game are escaped.
	require.Contains(t, body, "Bob&#39;s &lt;Keep&gt;", "an untrusted name")
	require.NotContains(t, body, "<Keep>", "an untrusted name")
	// A position links to the map, as the vehicle rows do.
	require.Contains(t, body, `<a href="/b/main/i/alpha/map?`, "the map link of a base")
	require.Contains(t, body, "100 / 200</a>", "the map link of a base")
	// The time is the build for a flag and the last work for a house, sortable as the time itself.
	require.Contains(t, body, `data-sort="`+strconv.FormatInt(built.Unix(), 10)+`" title="`+built.UTC().Format("2006-01-02 15:04")+`"`,
		"the build of a flag")
	require.Contains(t, body, `data-sort="`+strconv.FormatInt(repaired.Unix(), 10)+`" title="`+repaired.UTC().Format("2006-01-02 15:04")+`"`,
		"the repair of a house")
	// The kind of a base has an icon.
	require.Contains(t, body, `class="fa fa-flag"`, "the icon of a flag")
	require.Contains(t, body, `class="fa fa-home"`, "the icon of a house")
}

func TestBasesFragmentEmpty(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	code, body, _ := e.get("/b/main/i/alpha/bases")
	require.Equal(t, 200, code, body)
	require.Contains(t, body, "<p>No bases reported.</p>")
}

// The section shows only to the roles that see the operator markers, and the API hands a viewer no base.
func TestInstancePageBasesForOperators(t *testing.T) {
	for role, want := range map[api.Role]bool{
		api.RoleOperator: true, api.RoleAdmin: true, api.RoleModerator: false, api.RoleViewer: false,
	} {
		e := newEnv(t, role)
		syncBases(e, flagMarker(baseFlag, 100, 200, 86000))
		_, body, _ := e.get("/b/main/i/alpha")
		if want {
			require.Contains(t, body, `hx-get="/b/main/i/alpha/bases"`, "%s sees the section", role)
			require.Contains(t, body, "fa-flag", "%s sees the section", role)
		} else {
			require.NotContains(t, body, "/b/main/i/alpha/bases", "%s sees no section", role)
		}
		_, body, _ = e.get("/b/main/i/alpha/bases")
		if want {
			require.Contains(t, body, "100 / 200", "%s sees the bases", role)
		} else {
			require.Contains(t, body, "<p>No bases reported.</p>", "%s sees no base", role)
		}
	}
}

func TestBasesFragmentError(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	code, _, _ := e.get("/b/nope/i/alpha/bases")
	require.Equal(t, 404, code, "unknown backend")
}

func TestBaseState(t *testing.T) {
	for _, c := range []struct {
		base api.Base
		want string
	}{
		{api.Base{Kind: "flag", TTL: 86000}, "refresher 23h 53m"},
		{api.Base{Kind: "flag", Expired: true}, "refresher expired"},
		{api.Base{Kind: "flag"}, "-"},
		{api.Base{Kind: "house", Parts: "3/7", TTL: 3600}, "parts 3/7, decays in 1h 0m"},
		{api.Base{Kind: "house", Parts: "3/7", Decay: "off"}, "parts 3/7, decay off"},
		{api.Base{Kind: "house", Parts: "5/7", Decay: "worn down"}, "parts 5/7, worn down"},
		{api.Base{Kind: "house"}, "-"},
	} {
		require.Equal(t, c.want, baseState(c.base), "%+v", c.base)
	}
}

func TestBaseWho(t *testing.T) {
	player := func(steamID, name string) *api.BasePlayer { return &api.BasePlayer{SteamID: steamID, Name: name} }
	require.Nil(t, baseWho("main", api.Base{Kind: "flag"}), "nobody known")
	require.Equal(t, &basePlayerCell{Name: "Dora", Title: baseOther, Href: "/b/main/players/" + baseOther, Label: " (repaired)"},
		baseWho("main", api.Base{Kind: "house", WorkedBy: player(baseOther, "Dora"), WorkKind: "repair"}), "the last worker")
	require.Equal(t, " (built)",
		baseWho("main", api.Base{Kind: "house", WorkedBy: player(baseOther, "Dora"), WorkKind: "build"}).Label, "a build")
	require.Equal(t, &basePlayerCell{Name: "Robert", Title: baseSteam, Href: "/b/main/players/" + baseSteam, Label: " (owner)"},
		baseWho("main", api.Base{Kind: "flag", Owner: player(baseSteam, "Robert"), BuiltBy: player(baseOther, "Dora")}),
		"the owner comes before the builder")
	require.Equal(t, &basePlayerCell{Name: "Robert", Title: baseSteam, Href: "/b/main/players/" + baseSteam},
		baseWho("main", api.Base{Kind: "flag", BuiltBy: player(baseSteam, "Robert")}), "the builder without a label")
	// A house shows the player who last worked on it, never the one who built it: the When column is the
	// time of that work, so the two columns agree.
	require.Equal(t, &basePlayerCell{Name: "Bo", Title: baseOther, Href: "/b/main/players/" + baseOther, Label: " (repaired)"},
		baseWho("main", api.Base{Kind: "house", BuiltBy: player(baseSteam, "Ann"), WorkedBy: player(baseOther, "Bo"),
			WorkKind: "repair"}), "a house shows its last worker, not its builder")
	require.Nil(t, baseWho("main", api.Base{Kind: "house", BuiltBy: player(baseSteam, "Ann")}),
		"a house nobody worked on yet shows nobody")
	require.Equal(t, &basePlayerCell{Name: "Bob", Title: "GUID", Label: " (owner)"},
		baseWho("main", api.Base{Kind: "flag", Owner: &api.BasePlayer{GUID: "GUID", Name: "Bob"}}), "an unknown owner")
	require.Equal(t, "7656", baseWho("main", api.Base{Kind: "flag", BuiltBy: player("7656", "")}).Name,
		"a player without a name is named by the Steam ID")
	require.Nil(t, baseWho("main", api.Base{Kind: "flag", Owner: &api.BasePlayer{GUID: "GUID"}}),
		"an owner without a name reads unknown")
}
