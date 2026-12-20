// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

const (
	affAlice = "76561198000000001" // online, in the group Wolves, faction East, member of Camp
	affDora  = "76561198000000003" // online, in no group
	affHome  = "f9.9.9.9"          // a second territory, which Alice is not in
)

var allAffFeatures = []string{admin.FeatureGroups, admin.FeatureFactions, admin.FeatureTerritoryOwner}

// affSync plays a mod with the given features: Alice (East, group Wolves, member of Camp, flag baseFlag), Dora,
// and the territory Home (flag affHome), owned by Dora's GUID.
func affSync(t *testing.T, e *env, features []string) {
	t.Helper()
	_, ga := memberSteam(t, affAlice)
	_, gd := memberSteam(t, affDora)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.11.0", World: "chernarusplus",
		Features: features, Factions: []string{"East", "West"}, Has: []string{"parties"},
		Players: []admin.Player{
			{SteamID: affAlice, Name: "Alice", Alive: true, Faction: "East", FactionSet: true},
			{SteamID: affDora, Name: "Dora", Alive: true, FactionSet: true},
		},
		Parties: []admin.Party{{ID: 7, Name: "Wolves", Owner: ga, Members: []admin.PartyMember{{GUID: ga, Name: "Alice"}}},
			{ID: 8, Name: "Bears", Owner: gd, Members: []admin.PartyMember{{GUID: gd, Name: "Dora"}}}},
		Markers: []admin.Marker{
			flagMarker(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Camp"}, admin.KV{K: "owner_id", V: gd}, admin.KV{K: "owner_name", V: "Dora"},
				memberProp(ga, 0, "Alice"), memberProp(gd, 2, "Dora")),
			flagMarker(affHome, 300, 400, 86000, admin.KV{K: "territory", V: "Home"}, admin.KV{K: "owner_id", V: gd}, admin.KV{K: "owner_name", V: "Dora"}, memberProp(gd, 2, "Dora")),
		},
	})
}

func TestPlayersTableAffiliationColumns(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	affSync(t, e, allAffFeatures)
	code, body, _ := e.get("/b/main/i/alpha/players")
	require.Equal(t, 200, code, body)
	for _, h := range []string{"<th>Group</th>", "<th>Faction</th>", "<th>Territories</th>"} {
		require.Contains(t, body, h)
	}
	require.Contains(t, body, "Wolves (owner)")
	require.Contains(t, body, "East")
	require.Contains(t, body, `hx-get="/b/main/i/alpha/bases/`+baseFlag+`/panel?cols=8"`, "the territory opens the base panel")
	require.Contains(t, body, ">Camp<")
}

func TestPlayersTableNoColumnsWithoutFeatures(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	affSync(t, e, nil)
	_, body, _ := e.get("/b/main/i/alpha/players")
	for _, h := range []string{"<th>Group</th>", "<th>Faction</th>", "<th>Territories</th>"} {
		require.NotContains(t, body, h)
	}
	e = newEnv(t, api.RoleOperator)
	affSync(t, e, []string{admin.FeatureFactions})
	_, body, _ = e.get("/b/main/i/alpha/players")
	require.Contains(t, body, "<th>Faction</th>")
	require.NotContains(t, body, "<th>Group</th>")
	require.NotContains(t, body, "<th>Territories</th>")
}

func TestPanelGroupFormCarriesExpect(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	affSync(t, e, allAffFeatures)
	code, body, _ := e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.Equal(t, 200, code, body)
	require.Contains(t, body, `hx-post="/b/main/i/alpha/players/`+affAlice+`/group"`)
	require.Regexp(t, `<select name="group_id"[^>]*>`, body)
	require.Contains(t, body, `<option value="7" selected>Wolves</option>`)
	require.Contains(t, body, `<option value="8">Bears</option>`)
	require.Contains(t, body, `<option value="-1">No group</option>`)
	require.Contains(t, body, `<input type="hidden" name="expect" value="7">`)
	require.Regexp(t, `<button[^>]*data-affil-submit[^>]*disabled`, body, "the button starts disabled")

	// The group of Dora is Bears; a player in no group starts on No group with expect -1.
	e.hub.Sync(admin.SyncRequest{Proto: 1, Has: []string{"parties"}, Parties: []admin.Party{}})
	_, body, _ = e.get("/b/main/i/alpha/players/" + affDora + "/panel")
	require.Contains(t, body, `<option value="-1" selected>No group</option>`)
	require.Contains(t, body, `<input type="hidden" name="expect" value="-1">`)
}

func TestPanelFactionForm(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	affSync(t, e, allAffFeatures)
	_, body, _ := e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.Contains(t, body, `hx-post="/b/main/i/alpha/players/`+affAlice+`/faction"`)
	require.Contains(t, body, `<option value="East" selected>East</option>`)
	require.Contains(t, body, `<option value="none">No faction</option>`)
	_, body, _ = e.get("/b/main/i/alpha/players/" + affDora + "/panel")
	require.Contains(t, body, `<option value="none" selected>No faction</option>`)
	require.Contains(t, body, `<input type="hidden" name="expect" value="">`)
}

func TestPanelAffiliationFormsByRoleAndFeature(t *testing.T) {
	e := newEnv(t, api.RoleViewer)
	affSync(t, e, allAffFeatures)
	_, body, _ := e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.NotContains(t, body, `name="group_id"`)
	require.NotContains(t, body, `/faction"`)
	e = newEnv(t, api.RoleOperator)
	affSync(t, e, nil)
	_, body, _ = e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.NotContains(t, body, `name="group_id"`)
	require.NotContains(t, body, `/faction"`)
	require.NotContains(t, body, "/members")
}

func TestActGroupMissingFieldNeverCalls(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	defer e.answerCommands(true, "ok")()
	affSync(t, e, allAffFeatures)
	for name, form := range map[string]url.Values{
		"no expect":   {"group_id": {"8"}},
		"no group_id": {"expect": {"7"}},
		"empty id":    {"group_id": {""}, "expect": {"7"}},
		"empty exp":   {"group_id": {"8"}, "expect": {""}},
		"nothing":     {},
	} {
		code, body := e.post("/b/main/i/alpha/players/"+affAlice+"/group", form, nil)
		require.Equal(t, 200, code, name)
		require.Contains(t, body, "missing", name)
		if name == "no expect" || name == "empty exp" {
			require.Contains(t, body, "missing expect", name)
		}
	}
	require.Zero(t, e.commandsOf(admin.KindPlayerGroupSet), "the mod saw no command")
}

func TestActGroupPostsTheChoice(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	defer e.answerCommands(true, "ok")()
	affSync(t, e, allAffFeatures)
	code, body := e.post("/b/main/i/alpha/players/"+affAlice+"/group", url.Values{"group_id": {"-1"}, "expect": {"7"}}, nil)
	require.Equal(t, 200, code, body)
	require.Contains(t, body, `role="status">ok</`, "the flash shows the message of the mod")
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindPlayerGroupSet) == 1 }, 10*time.Second, 20*time.Millisecond)
	cmd := e.commands()[0]
	require.Equal(t, -1, cmd.GroupID)
	require.Equal(t, "7", cmd.Expect)
	require.Equal(t, affAlice, cmd.SteamID)
}

func TestActFactionNoneMapsToEmpty(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	defer e.answerCommands(true, "ok")()
	affSync(t, e, allAffFeatures)
	code, body := e.post("/b/main/i/alpha/players/"+affAlice+"/faction", url.Values{"faction": {"none"}, "expect": {"East"}}, nil)
	require.Equal(t, 200, code, body)
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindPlayerFactionSet) == 1 }, 10*time.Second, 20*time.Millisecond)
	cmd := e.commands()[0]
	require.Empty(t, cmd.Faction, "none is no faction")
	require.Equal(t, "East", cmd.Expect)

	// An empty faction is a broken form, never "none"; so is a missing expect.
	for name, form := range map[string]url.Values{
		"empty": {"faction": {""}, "expect": {"East"}},
		"gone":  {"expect": {"East"}},
	} {
		_, body = e.post("/b/main/i/alpha/players/"+affAlice+"/faction", form, nil)
		require.Contains(t, body, "missing faction", name)
	}
	_, body = e.post("/b/main/i/alpha/players/"+affAlice+"/faction", url.Values{"faction": {"West"}}, nil)
	require.Contains(t, body, "missing expect")
	_, body = e.post("/b/main/i/alpha/players/"+affAlice+"/faction", url.Values{"faction": {"None"}, "expect": {"East"}}, nil)
	require.NotContains(t, body, "done", "only the exact value none is mapped; the hub refuses an unknown faction")
	require.Equal(t, 1, e.commandsOf(admin.KindPlayerFactionSet), "nothing else reached the mod")
}

func TestActOwnerMissingFieldNeverCalls(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	defer e.answerCommands(true, "ok")()
	affSync(t, e, allAffFeatures)
	_, body := e.post("/b/main/i/alpha/flags/"+baseFlag+"/owner", url.Values{"steam_id": {affAlice}}, nil)
	require.Contains(t, body, "missing expect")
	_, body = e.post("/b/main/i/alpha/flags/"+baseFlag+"/owner", url.Values{"expect": {"x"}}, nil)
	require.Contains(t, body, "missing steam_id")
	_, body = e.post("/b/main/i/alpha/flags/"+baseFlag+"/owner", url.Values{"steam_id": {""}, "expect": {"x"}}, nil)
	require.Contains(t, body, "missing steam_id")
	require.Zero(t, e.commandsOf(admin.KindTerritoryOwnerSet))
}

func TestBasePanelOwnerChange(t *testing.T) {
	_, gd := memberSteam(t, affDora)
	e := newEnv(t, api.RoleOperator)
	affSync(t, e, allAffFeatures)
	_, body, _ := e.get("/b/main/i/alpha/bases/" + baseFlag + "/panel")
	require.Contains(t, body, `hx-post="/b/main/i/alpha/flags/`+baseFlag+`/owner"`)
	require.Regexp(t, `<select name="steam_id"[^>]*>`, body)
	require.Contains(t, body, `<option value="`+affAlice+`">Alice</option>`, "the online players are the choice")
	require.Contains(t, body, `<input type="hidden" name="expect" value="`+gd+`">`, "expect is the GUID of the owner of the render")
	require.Regexp(t, `<button[^>]*data-affil-submit[^>]*disabled`, body)

	e = newEnv(t, api.RoleViewer)
	affSync(t, e, allAffFeatures)
	_, body, _ = e.get("/b/main/i/alpha/bases/" + baseFlag + "/panel")
	require.NotContains(t, body, `/owner"`, "a viewer has no form")

	e = newEnv(t, api.RoleOperator)
	affSync(t, e, []string{admin.FeatureGroups})
	_, body, _ = e.get("/b/main/i/alpha/bases/" + baseFlag + "/panel")
	require.NotContains(t, body, `/owner"`, "an old mod has no owner change")
}

func TestBasePanelOwnerPostsTheChoice(t *testing.T) {
	_, gd := memberSteam(t, affDora)
	e := newEnv(t, api.RoleOperator)
	defer e.answerCommands(true, "ok")()
	affSync(t, e, allAffFeatures)
	code, body := e.post("/b/main/i/alpha/flags/"+baseFlag+"/owner", url.Values{"steam_id": {affAlice}, "expect": {gd}}, nil)
	require.Equal(t, 200, code, body)
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindTerritoryOwnerSet) == 1 }, 10*time.Second, 20*time.Millisecond)
	cmd := e.commands()[0]
	require.Equal(t, baseFlag, cmd.Flag)
	require.Equal(t, gd, cmd.Expect)
}

func TestPanelTerritoryMemberships(t *testing.T) {
	_, ga := memberSteam(t, affAlice)
	e := newEnv(t, api.RoleOperator)
	affSync(t, e, allAffFeatures)
	_, body, _ := e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.Contains(t, body, "Camp (member)")
	require.Contains(t, body, `hx-post="/b/main/i/alpha/flags/`+baseFlag+`/members/`+ga+`/remove"`)

	// Dora owns Home and Camp: no Remove on an owned territory.
	_, body, _ = e.get("/b/main/i/alpha/players/" + affDora + "/panel")
	require.Contains(t, body, "Home (owner)")
	require.NotContains(t, body, "/members/"+mustGUID(t, affDora)+"/remove")

	// The Add select lists the other territories and posts steam_id.
	_, body, _ = e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.Contains(t, body, `data-action="/b/main/i/alpha/flags/`+affHome+`/members"`)
	require.NotContains(t, body, `data-action="/b/main/i/alpha/flags/`+baseFlag+`/members"`, "not the territory the player is in")
	require.Contains(t, body, `<input type="hidden" name="steam_id" value="`+affAlice+`">`)

	// A viewer neither removes nor adds.
	e = newEnv(t, api.RoleViewer)
	affSync(t, e, allAffFeatures)
	_, body, _ = e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.NotContains(t, body, "/members")
}

func mustGUID(t *testing.T, steamID string) string {
	t.Helper()
	_, g := memberSteam(t, steamID)
	return g
}

func TestPlayerPageAffiliations(t *testing.T) {
	e, st, _ := playerSetup(t, api.RoleModerator)
	e.grant(moderation.Grant{Instance: "*", Role: string(api.RoleOperator)})
	seedPlayer(t, st, affAlice, "Alice", time.Now())
	affSync(t, e, allAffFeatures)
	code, body, _ := e.get("/b/main/players/" + affAlice)
	require.Equal(t, http.StatusOK, code, body)
	require.Contains(t, body, "Wolves")
	require.Contains(t, body, "Camp (member)")
	require.Contains(t, body, "East")

	// Offline: the last faction dzo saw, with the date dzo first saw it.
	require.NoError(t, st.SeenFaction(t.Context(), "alpha", affAlice, "West", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)))
	e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{}})
	_, body, _ = e.get("/b/main/players/" + affAlice)
	require.Contains(t, body, "West, since 2026-12-01")
}

func TestAffiliationEscapesNames(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	_, ga := memberSteam(t, affAlice)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.11.0", Features: allAffFeatures,
		Factions: []string{"<i>East</i>"}, Has: []string{"parties"},
		Players: []admin.Player{{SteamID: affAlice, Name: "Alice", Alive: true, Faction: "<i>East</i>", FactionSet: true}},
		Parties: []admin.Party{{ID: 7, Name: "<b>Wolves</b>", Owner: ga, Members: []admin.PartyMember{{GUID: ga, Name: "Alice"}}}}})
	_, body, _ := e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.NotContains(t, body, "<b>Wolves</b>")
	require.NotContains(t, body, "<i>East</i>")
	_, body, _ = e.get("/b/main/i/alpha/players")
	require.NotRegexp(t, `<b>Wolves</b>|<i>East</i>`, body)
}

func TestPlayersTableTerritoriesNeedAFlagRole(t *testing.T) {
	e := newEnv(t, api.RoleViewer)
	affSync(t, e, allAffFeatures)
	_, body, _ := e.get("/b/main/i/alpha/players")
	require.Contains(t, body, "<th>Group</th>")
	require.Contains(t, body, "<th>Faction</th>")
	require.NotContains(t, body, "<th>Territories</th>", "a viewer does not see the flags")
	_, body, _ = e.get("/b/main/i/alpha/players/" + affAlice + "/panel")
	require.Contains(t, body, `<td colspan="7">`, "the panel spans the columns that show")

	e = newEnv(t, api.RoleOperator)
	affSync(t, e, allAffFeatures)
	_, body, _ = e.get("/b/main/i/alpha/players")
	require.Contains(t, body, "<th>Territories</th>")
}
