// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

const (
	affS1   = "76561198000000001"
	affS2   = "76561198000000002"
	affBase = "/api/v1/instances/alpha"
)

func affGUID(t *testing.T, steamID string) string {
	t.Helper()
	g, err := moderation.DeriveBIGUID(steamID)
	require.NoError(t, err)
	return g
}

// affSync plays a mod with the three affiliation features, the players S1 (and S2 when both is true), the
// party 7 owned by S1, a flag with S1 as a member of the territory Camp and the factions East and West.
func affSync(t *testing.T, e *env, features []string, onlyS1 bool) {
	t.Helper()
	g1 := affGUID(t, affS1)
	players := []admin.Player{{SteamID: affS1, Name: "alice", Faction: "East", FactionSet: true}}
	if !onlyS1 {
		players = append(players, admin.Player{SteamID: affS2, Name: "bob"})
	}
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.11.0", World: "chernarusplus",
		Features: features, Factions: []string{"East", "West"}, Has: []string{"parties"},
		Players: players,
		Parties: []admin.Party{{ID: 7, Name: "Wolves", Owner: g1, Members: []admin.PartyMember{{GUID: g1, Name: "alice"}}}},
		Markers: []admin.Marker{flagMark(baseFlag, 100, 200, 86000,
			admin.KV{K: "territory", V: "Camp"}, admin.KV{K: "member", V: g1 + " 0 bob"})},
	})
}

var allAffFeatures = []string{admin.FeatureGroups, admin.FeatureFactions, admin.FeatureTerritoryOwner}

func TestPlayersCarryAffiliations(t *testing.T) {
	e := newEnv(t)
	affSync(t, e, allAffFeatures, true)
	c, b := e.do("GET", affBase+"/players", e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var got []admin.Player
	require.NoError(t, json.Unmarshal(b, &got))
	require.Len(t, got, 1)
	require.Equal(t, &admin.PlayerGroup{ID: 7, Name: "Wolves", Owner: true}, got[0].Group)
	require.Equal(t, []admin.PlayerTerritory{{Flag: baseFlag, Name: "Camp", Rank: "member"}}, got[0].Territories)
}

func TestPlayersWithoutFeatureHaveNoGroup(t *testing.T) {
	e := newEnv(t)
	affSync(t, e, nil, true)
	c, b := e.do("GET", affBase+"/players", e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	require.NotContains(t, string(b), `"group"`)
	// A viewer sees the group but no territory: the flags are for operators.
	affSync(t, e, allAffFeatures, true)
	c, b = e.do("GET", affBase+"/players", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	require.Contains(t, string(b), `"group"`)
	require.NotContains(t, string(b), `"territories"`)
}

func TestGroupSetNeedsEveryField(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, allAffFeatures, true)
	tok := e.token(RoleOperator, nil, false)
	for _, body := range []string{`{}`, `{"group_id":3}`, `{"expect":"-1"}`, `{"group_id":null,"expect":"7"}`} {
		c, b := e.do("POST", affBase+"/players/"+affS1+"/group", tok, body)
		require.Equal(t, 400, c, "%s: %s", body, b)
	}
	c, b := e.do("POST", affBase+"/players/"+affS1+"/group", tok, `{"expect":"7"}`)
	require.Equal(t, 400, c)
	require.Contains(t, string(b), "missing group_id")
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, cmd := range e.cmds {
		require.NotEqual(t, admin.KindPlayerGroupSet, cmd.Kind, "nothing is queued")
	}
}

func TestGroupSetPassesExpect(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, allAffFeatures, true)
	c, b := e.do("POST", affBase+"/players/"+affS1+"/group", e.token(RoleOperator, nil, false), `{"group_id":-1,"expect":"7"}`)
	require.Equal(t, 200, c, "%s", b)
	cmd := e.lastCommand(t, admin.KindPlayerGroupSet)
	require.Equal(t, affS1, cmd.SteamID)
	require.Equal(t, -1, cmd.GroupID)
	require.Equal(t, "7", cmd.Expect)
}

func TestFactionSetEmptyMeansNone(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, allAffFeatures, true)
	tok := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", affBase+"/players/"+affS1+"/faction", tok, `{"faction":"","expect":"East"}`)
	require.Equal(t, 200, c, "%s", b)
	cmd := e.lastCommand(t, admin.KindPlayerFactionSet)
	require.Empty(t, cmd.Faction)
	require.Equal(t, "East", cmd.Expect)
	c, b = e.do("POST", affBase+"/players/"+affS1+"/faction", tok, `{"expect":"East"}`)
	require.Equal(t, 400, c, "%s", b)
	require.Contains(t, string(b), "missing faction")
	c, b = e.do("POST", affBase+"/players/"+affS1+"/faction", tok, `{"faction":"West"}`)
	require.Equal(t, 400, c, "%s", b)
	require.Contains(t, string(b), "missing expect")
}

func TestAffiliationEditsNeedOnlinePlayer(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, allAffFeatures, true)
	tok := e.token(RoleOperator, nil, false)
	g1 := affGUID(t, affS1)
	for _, rq := range []struct{ path, body string }{
		{"/players/" + affS2 + "/group", `{"group_id":-1,"expect":"7"}`},
		{"/players/" + affS2 + "/faction", `{"faction":"West","expect":"East"}`},
		{"/flags/" + baseFlag + "/owner", `{"steam_id":"` + affS2 + `","expect":"` + g1 + `"}`},
	} {
		c, b := e.do("POST", affBase+rq.path, tok, rq.body)
		require.Equal(t, 409, c, "%s: %s", rq.path, b)
		require.Contains(t, string(b), "not online")
	}
}

func TestAffiliationEditsNeedFeature(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, nil, false)
	tok := e.token(RoleOperator, nil, false)
	g1 := affGUID(t, affS1)
	for _, rq := range []struct{ method, path, body string }{
		{"GET", "/groups", ""},
		{"POST", "/players/" + affS1 + "/group", `{"group_id":-1,"expect":"7"}`},
		{"POST", "/players/" + affS1 + "/faction", `{"faction":"West","expect":"East"}`},
		{"POST", "/flags/" + baseFlag + "/owner", `{"steam_id":"` + affS2 + `","expect":"` + g1 + `"}`},
	} {
		c, b := e.do(rq.method, affBase+rq.path, tok, rq.body)
		require.Equal(t, 409, c, "%s: %s", rq.path, b)
		require.Contains(t, string(b), "does not report")
	}
}

func TestAffiliationPermissions(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, allAffFeatures, false)
	g1 := affGUID(t, affS1)
	rqs := []struct{ path, body string }{
		{"/players/" + affS1 + "/group", `{"group_id":-1,"expect":"7"}`},
		{"/players/" + affS1 + "/faction", `{"faction":"West","expect":"East"}`},
		{"/flags/" + baseFlag + "/owner", `{"steam_id":"` + affS2 + `","expect":"` + g1 + `"}`},
	}
	mod := e.token(RoleModerator, nil, false)
	for _, rq := range rqs {
		c, b := e.do("POST", affBase+rq.path, mod, rq.body)
		require.Equal(t, 403, c, "%s: %s", rq.path, b)
	}
	op := e.token(RoleOperator, nil, false)
	for _, rq := range rqs {
		c, b := e.do("POST", affBase+rq.path, op, rq.body)
		require.Equal(t, 200, c, "%s: %s", rq.path, b)
	}
}

func TestOwnerSetDerivesGUID(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	affSync(t, e, allAffFeatures, false)
	g1 := affGUID(t, affS1)
	tok := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", affBase+"/flags/"+baseFlag+"/owner", tok, `{"steam_id":"`+affS2+`","expect":"`+g1+`"}`)
	require.Equal(t, 200, c, "%s", b)
	cmd := e.lastCommand(t, admin.KindTerritoryOwnerSet)
	require.Equal(t, baseFlag, cmd.Flag)
	require.Equal(t, affGUID(t, affS2), cmd.GUID)
	require.Equal(t, g1, cmd.Expect)
	for _, body := range []string{`{"expect":"` + g1 + `"}`, `{"steam_id":"` + affS2 + `"}`, `{"steam_id":"abc","expect":"` + g1 + `"}`} {
		c, b = e.do("POST", affBase+"/flags/"+baseFlag+"/owner", tok, body)
		require.Equal(t, 400, c, "%s: %s", body, b)
	}
}

func TestGroupsList(t *testing.T) {
	e := newEnv(t)
	affSync(t, e, allAffFeatures, true)
	c, b := e.do("GET", affBase+"/groups", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 403, c, "%s", b)
	c, b = e.do("GET", affBase+"/groups", e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var got []Group
	require.NoError(t, json.Unmarshal(b, &got))
	g1 := affGUID(t, affS1)
	require.Equal(t, []Group{{ID: 7, Name: "Wolves", Owner: g1, Members: []BaseMember{{GUID: g1, Name: "alice", Rank: "owner"}}}}, got)
}

func TestPlayerDetailAffiliationsOffline(t *testing.T) {
	e, m, _ := playerEnv(t)
	g1 := affGUID(t, steamA)
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.11.0", World: "chernarusplus",
		Features: allAffFeatures, Factions: []string{"East", "West"}, Has: []string{"parties"},
		Parties: []admin.Party{{ID: 7, Name: "Wolves", Owner: "x", Members: []admin.PartyMember{{GUID: g1, Name: "Alice"}}}},
		Markers: []admin.Marker{flagMark(baseFlag, 1, 2, 3, admin.KV{K: "territory", V: "Camp"}, admin.KV{K: "member", V: g1 + " 1 Alice"})},
	})
	seen := time.Unix(1700000000, 0).UTC()
	require.NoError(t, m.st.SeenFaction(t.Context(), "alpha", steamA, "West", seen))
	c, b := e.do("GET", "/api/v1/players/"+steamA, e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var d PlayerDetail
	require.NoError(t, json.Unmarshal(b, &d))
	require.Len(t, d.Affiliations, 1, "%s", b)
	a := d.Affiliations[0]
	require.Equal(t, "alpha", a.Instance)
	require.Equal(t, &admin.PlayerGroup{ID: 7, Name: "Wolves"}, a.Group)
	require.Equal(t, []admin.PlayerTerritory{{Flag: baseFlag, Name: "Camp", Rank: "moderator"}}, a.Territories)
	require.NotNil(t, a.Faction)
	require.Equal(t, "West", *a.Faction)
	require.NotNil(t, a.FactionSeen)
	require.True(t, seen.Equal(*a.FactionSeen))
}

func TestPlayerDetailFactionNeedsFeature(t *testing.T) {
	e, m, _ := playerEnv(t)
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.11.0", World: "chernarusplus",
		Features: []string{admin.FeatureGroups}, Has: []string{"parties"},
		Parties: []admin.Party{{ID: 7, Name: "Wolves", Owner: "x", Members: []admin.PartyMember{{GUID: affGUID(t, steamA), Name: "Alice"}}}}})
	require.NoError(t, m.st.SeenFaction(t.Context(), "alpha", steamA, "West", time.Unix(1700000000, 0).UTC()))
	c, b := e.do("GET", "/api/v1/players/"+steamA, e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var d PlayerDetail
	require.NoError(t, json.Unmarshal(b, &d))
	require.Len(t, d.Affiliations, 1)
	require.NotNil(t, d.Affiliations[0].Group)
	require.Nil(t, d.Affiliations[0].Faction)
	require.Nil(t, d.Affiliations[0].FactionSeen)
}
