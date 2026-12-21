// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"fmt"
	"net/url"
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

// memberProp is one member of a territory as dzo-admin reports them: a `member` prop of
// "<BI GUID> <rank int> <name>". The rank is the Expansion rank: 2 owner, 1 moderator, 0 member.
func memberProp(guid string, rank int, name string) admin.KV {
	return admin.KV{K: "member", V: fmt.Sprintf("%s %d %s", guid, rank, name)}
}

// memberSteam is a Steam ID whose BI GUID is only made of URL-safe base64 characters, as all GUIDs of the
// fixture players are: the remove button of a member carries it in the path of its form.
func memberSteam(t *testing.T, steamID string) (string, string) {
	t.Helper()
	guid, err := moderation.DeriveBIGUID(steamID)
	require.NoError(t, err)
	return steamID, guid
}

func TestBasePanelListsMembers(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	require.NoError(t, e.st.PlayerJoined(t.Context(), "alpha", baseSteam, "Robert", time.Unix(1700000000, 0).UTC()))
	_, owner := memberSteam(t, baseSteam)
	stranger := "76561198000000002" // never connected: dzo knows the GUID the mod reports, not the player
	_, other := memberSteam(t, stranger)
	syncBases(e,
		flagMarker(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"},
			admin.KV{K: "territory_id", V: "7"}, memberProp(owner, 2, "Robert"), memberProp(other, 0, "Stranger")),
		territoryMarker(baseFlag, 100, 200, 50, "Bob's Keep"))

	code, body, _ := e.get("/b/main/i/alpha/bases/" + baseFlag + "/panel")
	require.Equal(t, 200, code, body)
	require.Contains(t, body, `<tr class="rowpanel">`, "the panel opens as a row under its flag")
	// A member dzo knows links to the player page; one it does not keeps the name the mod reported, with the
	// BI GUID as the tooltip and no link.
	require.Contains(t, body, `<a href="/b/main/players/`+baseSteam+`" title="`+owner+`">Robert</a>`,
		"a known member links to the player page")
	require.Contains(t, body, `<span title="`+other+`">Stranger</span>`, "an unknown member has no link")
	// The rank of every member is shown.
	require.Contains(t, body, "<td>owner</td>", "the rank of the owner")
	require.Contains(t, body, "<td>member</td>", "the rank of a member")
	// Every member but the owner may be removed, by their BI GUID: Expansion's member key.
	require.Contains(t, body, `/members/`+other+`/remove`, "the remove button of a member")
	require.NotContains(t, body, `/members/`+owner+`/remove`, "the owner cannot be removed")
}

func TestBasePanelActionsByRole(t *testing.T) {
	for role, asAdmin := range map[api.Role]bool{api.RoleAdmin: true, api.RoleOperator: false} {
		e := newEnv(t, role)
		_, owner := memberSteam(t, baseSteam)
		syncBases(e,
			flagMarker(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"},
				admin.KV{K: "territory_id", V: "7"}, memberProp(owner, 2, "Robert")),
			territoryMarker(baseFlag, 100, 200, 50, "Bob's Keep"),
			territoryMarker("f2.0.0.0", 300, 400, 30, "second"))
		_, body, _ := e.get("/b/main/i/alpha/bases/" + baseFlag + "/panel")
		require.Contains(t, body, "/flags/"+baseFlag+"/raise", "%s raises the flag", role)
		require.Contains(t, body, "/flags/"+baseFlag+"/charge", "%s charges the codelocks", role)
		require.Contains(t, body, `name="steam_id"`, "%s adds a member", role)
		if asAdmin {
			require.Contains(t, body, `data-dialog="destroy-`+baseFlag+`"`, "an admin sees Destroy")
			require.Contains(t, body, `data-confirm-name="Bob&#39;s Keep"`,
				"the dialog asks for the name of the territory, escaped")
			require.Contains(t, body, "data-confirm-submit disabled", "the submit of the dialog starts disabled")
		} else {
			require.NotContains(t, body, "Destroy", "an operator does not see Destroy")
		}
	}
}

func TestBasePanelNoTerritory(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	syncBases(e, flagMarker(baseFlag, 100, 200, 0))
	_, body, _ := e.get("/b/main/i/alpha/bases/" + baseFlag + "/panel")
	// Without an Expansion territory the vanilla refresher radius is the scope of the actions.
	require.Contains(t, body, "/flags/"+baseFlag+"/raise", "Raise works on every flag")
	require.Contains(t, body, "/flags/"+baseFlag+"/charge", "Charge works on every flag")
	require.Contains(t, body, "60 m", "the radius of a flag without a territory")
	// Vanilla has no members, so the panel has no member list and no member form.
	require.NotContains(t, body, `name="steam_id"`, "no add form")
	require.NotContains(t, body, "/members", "no member edits")
	// The destroy is confirmed with the id of the flag, which the dialog shows.
	require.Contains(t, body, `data-confirm-name="`+baseFlag+`"`, "the dialog asks for the flag id")
	require.Contains(t, body, ">"+baseFlag+"<", "the panel shows the id it asks for")
}

func TestBasesStateDestroying(t *testing.T) {
	require.Equal(t, "destroying, 37 left", baseState(api.Base{Kind: "flag", Destroying: 37}),
		"a running destroy is the state of the flag")
	require.Equal(t, "destroying, 37 left, refresher 23h 53m",
		baseState(api.Base{Kind: "flag", Destroying: 37, TTL: 86000}), "the refresher time stays")
	e := newEnv(t, api.RoleOperator)
	syncBases(e, flagMarker(baseFlag, 100, 200, 0, admin.KV{K: "destroying", V: "37"}))
	_, body, _ := e.get("/b/main/i/alpha/bases")
	require.Contains(t, body, "destroying, 37 left", "the State column counts the objects down")
}

func TestDestroyPostsConfirm(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	defer e.answerCommands(true, "destroying 3 objects")()
	syncBases(e, flagMarker(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"}))
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{"expansion", "base_actions"}})
	code, body := e.post("/b/main/i/alpha/flags/"+baseFlag+"/destroy", url.Values{"confirm": {"Bob's Keep"}}, nil)
	require.Equal(t, 200, code, body)
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindBaseDestroy) == 1 }, 10*time.Second, 20*time.Millisecond)
	cmd := e.commands()[0]
	require.Equal(t, baseFlag, cmd.Flag)
	require.Equal(t, "Bob's Keep", cmd.Text, "the confirmation reaches the API as it was typed")
	// The button that sent it answers with the flash box of the panel: the message of the mod names what it is doing.
	require.Contains(t, body, "destroying 3 objects", "the panel reports the command")
}
