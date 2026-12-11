// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// Group is one Expansion party (group) of an instance. Owner is the BI GUID of its owner; the members are
// keyed by BI GUID like the members of a territory, with the rank owner or member.
type Group struct {
	ID      int          `json:"id"`
	Name    string       `json:"name"`
	Owner   string       `json:"owner"`
	Members []BaseMember `json:"members"`
}

// Affiliation is what one instance knows about a player's Expansion group, territories and AI faction.
// Faction is the live faction of an online player, else the last one dzo saw; FactionSeen is when dzo first saw
// the player with that faction and is empty for a live one.
type Affiliation struct {
	Instance    string                  `json:"instance"`
	Group       *admin.PlayerGroup      `json:"group,omitempty"`
	Territories []admin.PlayerTerritory `json:"territories,omitempty"`
	Faction     *string                 `json:"faction,omitempty"`
	FactionSeen *time.Time              `json:"faction_seen,omitempty"`
}

// affiliate fills Group and Territories of the players: the party whose members hold the BI GUID of the
// player (Owner when it is the party owner) and the flags whose member props hold it. Without parties
// (hasParties false) no player gets a group.
func affiliate(ps []admin.Player, parties []admin.Party, hasParties bool, flags []admin.Marker) []admin.Player {
	type tmember struct{ flag, name, rank string }
	byGUID := map[string][]tmember{}
	for _, m := range flags {
		if m.Source != baseSourceFlags {
			continue
		}
		for _, mem := range baseMembers(m) {
			byGUID[mem.GUID] = append(byGUID[mem.GUID], tmember{m.ID, prop(m, "territory"), mem.Rank})
		}
	}
	groups := map[string]admin.PlayerGroup{}
	if hasParties {
		for _, p := range parties {
			for _, mem := range p.Members {
				if _, dup := groups[mem.GUID]; !dup {
					groups[mem.GUID] = admin.PlayerGroup{ID: p.ID, Name: p.Name, Owner: mem.GUID == p.Owner}
				}
			}
		}
	}
	for i := range ps {
		guid, err := moderation.DeriveBIGUID(ps[i].SteamID)
		if err != nil {
			continue
		}
		if g, ok := groups[guid]; ok {
			ps[i].Group = &g
		}
		for _, t := range byGUID[guid] {
			ps[i].Territories = append(ps[i].Territories, admin.PlayerTerritory{Flag: t.flag, Name: t.name, Rank: t.rank})
		}
	}
	return ps
}

// affiliated is the hub's players with their group and territories. The groups need the expansion_groups
// feature and the territories the flag markers the caller's role may see.
func affiliated(c *call, ps []admin.Player) []admin.Player {
	return affiliateHub(c.hub, c.role(), ps)
}

func affiliateHub(h *admin.Hub, role Role, ps []admin.Player) []admin.Player {
	parties, has := h.Parties()
	if st := h.Status(); st.Hello == nil || !st.Hello.Has(admin.FeatureGroups) {
		has = false
	}
	return affiliate(ps, parties, has, filterMarkers(h.Markers(""), role))
}

// reports tells whether the mod of the hub announced a hello feature.
func reports(h *admin.Hub, feature string) bool {
	return h.Status().Hello.Has(feature)
}

// featureReady refuses an edit on an instance whose mod does not report the feature: 503 offline, 409 an old
// mod or one without the Expansion module.
func featureReady(w http.ResponseWriter, c *call, feature, what string) bool {
	st := c.hub.Status()
	if !st.Connected {
		fail(w, statusFor(admin.ErrOffline), "%v", admin.ErrOffline)
		return false
	}
	if !st.Hello.Has(feature) {
		fail(w, http.StatusConflict, "the dzo-admin mod of this instance does not report %s; update it or load the Expansion module", what)
		return false
	}
	return true
}

// online tells whether the Steam ID is a player of the hub right now.
func online(h *admin.Hub, steamID string) bool {
	return slices.ContainsFunc(h.Players(), func(p admin.Player) bool { return p.SteamID == steamID })
}

// pathSteamID reads and checks the Steam ID of the route.
func pathSteamID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("steamid")
	if !moderation.ValidSteamID(id) {
		fail(w, http.StatusBadRequest, "invalid Steam ID %q", id)
		return "", false
	}
	return id, true
}

// groupBody is the body of the group route. Every field is a pointer: a missing one is a 400, never a zero
// (group 0 is a real group, and nothing may change by accident).
type groupBody struct {
	GroupID *int    `json:"group_id"`
	Expect  *string `json:"expect"`
}

// setPlayerGroup moves an online player into a group, or out of every group with group_id -1. expect is the
// group the operator saw (-1 for none): the mod refuses when the player is somewhere else by now.
func (s *Server) setPlayerGroup(w http.ResponseWriter, r *http.Request, c *call) {
	var b groupBody
	if !decode(w, r, &b) {
		return
	}
	switch {
	case b.GroupID == nil:
		fail(w, http.StatusBadRequest, "missing group_id")
		return
	case b.Expect == nil:
		fail(w, http.StatusBadRequest, "missing expect")
		return
	}
	steamID, ok := pathSteamID(w, r)
	if !ok || !featureReady(w, c, admin.FeatureGroups, "Expansion groups") {
		return
	}
	if !online(c.hub, steamID) {
		fail(w, http.StatusConflict, "player not online")
		return
	}
	cmd := admin.Command{Kind: admin.KindPlayerGroupSet, SteamID: steamID, GroupID: *b.GroupID, Expect: *b.Expect}
	s.run(w, r, c, cmd, "player.group", fmt.Sprintf("%s: %s -> %d", steamID, *b.Expect, *b.GroupID))
}

// factionBody is the body of the faction route. "faction": "" is the explicit "none".
type factionBody struct {
	Faction *string `json:"faction"`
	Expect  *string `json:"expect"`
}

// setPlayerFaction sets the Expansion AI faction of an online player; "" removes it. expect is the faction
// the operator saw.
func (s *Server) setPlayerFaction(w http.ResponseWriter, r *http.Request, c *call) {
	var b factionBody
	if !decode(w, r, &b) {
		return
	}
	switch {
	case b.Faction == nil:
		fail(w, http.StatusBadRequest, "missing faction")
		return
	case b.Expect == nil:
		fail(w, http.StatusBadRequest, "missing expect")
		return
	}
	steamID, ok := pathSteamID(w, r)
	if !ok || !featureReady(w, c, admin.FeatureFactions, "Expansion factions") {
		return
	}
	if !online(c.hub, steamID) {
		fail(w, http.StatusConflict, "player not online")
		return
	}
	cmd := admin.Command{Kind: admin.KindPlayerFactionSet, SteamID: steamID, Faction: *b.Faction, Expect: *b.Expect}
	s.run(w, r, c, cmd, "player.faction", fmt.Sprintf("%s: %s -> %s", steamID, *b.Expect, *b.Faction))
}

// ownerBody is the body of the owner route: the Steam ID of the new owner and the BI GUID of the owner the
// operator saw.
type ownerBody struct {
	SteamID *string `json:"steam_id"`
	Expect  *string `json:"expect"`
}

// setTerritoryOwner makes an online player the owner of a territory. dzo derives the BI GUID from the Steam
// ID. The old owner becomes a plain member.
func (s *Server) setTerritoryOwner(w http.ResponseWriter, r *http.Request, c *call) {
	var b ownerBody
	if !decode(w, r, &b) {
		return
	}
	switch {
	case b.SteamID == nil:
		fail(w, http.StatusBadRequest, "missing steam_id")
		return
	case b.Expect == nil:
		fail(w, http.StatusBadRequest, "missing expect")
		return
	}
	steamID := strings.TrimSpace(*b.SteamID)
	if !moderation.ValidSteamID(steamID) {
		fail(w, http.StatusBadRequest, "invalid Steam ID %q", *b.SteamID)
		return
	}
	guid, err := moderation.DeriveBIGUID(steamID)
	if err != nil {
		fail(w, http.StatusBadRequest, "%v", err)
		return
	}
	if !featureReady(w, c, admin.FeatureTerritoryOwner, "territory owners") {
		return
	}
	if !online(c.hub, steamID) {
		fail(w, http.StatusConflict, "player not online")
		return
	}
	cmd := admin.Command{Kind: admin.KindTerritoryOwnerSet, Flag: r.PathValue("id"), GUID: guid, Expect: *b.Expect}
	s.run(w, r, c, cmd, "territory.owner", fmt.Sprintf("%s: %s -> %s", cmd.Flag, *b.Expect, guid))
}

// groups lists the Expansion parties of an instance with their members.
func (s *Server) groups(w http.ResponseWriter, _ *http.Request, c *call) {
	if !featureReady(w, c, admin.FeatureGroups, "Expansion groups") {
		return
	}
	parties, _ := c.hub.Parties()
	out := make([]Group, 0, len(parties))
	for _, p := range parties {
		g := Group{ID: p.ID, Name: p.Name, Owner: p.Owner, Members: []BaseMember{}}
		for _, m := range p.Members {
			rank := "member"
			if m.GUID == p.Owner {
				rank = "owner"
			}
			g.Members = append(g.Members, BaseMember{GUID: m.GUID, Name: m.Name, Rank: rank})
		}
		out = append(out, g)
	}
	slices.SortFunc(out, func(a, b Group) int { return a.ID - b.ID })
	writeJSON(w, http.StatusOK, out)
}

// affiliations is what every instance the caller may view says about the player: only instances whose mod
// reports groups, factions or territory owners count. An online player is read live; an offline one by the
// BI GUID, with the last faction dzo saw.
func (s *Server) affiliations(r *http.Request, c *call, steamID string) ([]Affiliation, error) {
	out := []Affiliation{}
	var seen []moderation.FactionSeen
	if s.Moderation != nil {
		var err error
		if seen, err = s.Moderation.Store().Factions(r.Context(), steamID); err != nil {
			return nil, fmt.Errorf("factions: %w", err)
		}
	}
	for _, name := range s.Hubs.Names() {
		hub, ok := s.Hubs.Hub(name)
		if !ok || !c.who.Can(name, PermView) {
			continue
		}
		if !reports(hub, admin.FeatureGroups) && !reports(hub, admin.FeatureFactions) && !reports(hub, admin.FeatureTerritoryOwner) {
			continue
		}
		p := admin.Player{SteamID: steamID}
		live := false
		for _, lp := range hub.Players() {
			if lp.SteamID == steamID {
				p, live = lp, true
			}
		}
		p = affiliateHub(hub, c.who.RoleOn(name), []admin.Player{p})[0]
		a := Affiliation{Instance: name, Group: p.Group, Territories: p.Territories}
		if !reports(hub, admin.FeatureFactions) {
			// The mod reports no factions here: neither a live nor a stored one means anything.
		} else if live && bool(p.FactionSet) {
			f := p.Faction
			a.Faction = &f
		} else if i := slices.IndexFunc(seen, func(f moderation.FactionSeen) bool { return f.Instance == name }); i >= 0 {
			f, at := seen[i].Faction, seen[i].SeenAt
			a.Faction, a.FactionSeen = &f, &at
		}
		out = append(out, a)
	}
	return out, nil
}
