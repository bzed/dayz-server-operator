// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/apiclient"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// playerCols is the number of columns of the player table without the affiliation columns.
const playerCols = 5

// affilFeatures is what the mod of an instance reports about Expansion groups, factions and territories. The
// players table shows a column and the panels show a control only for what is reported.
type affilFeatures struct {
	HasGroups, HasFactions, HasTerritories bool
	Factions                               []string
}

// affilOf reads the features of the status. The territories count only for a role that sees the flags.
func affilOf(st admin.Status, c can) affilFeatures {
	f := affilFeatures{
		HasGroups:      st.Hello.Has(admin.FeatureGroups),
		HasFactions:    st.Hello.Has(admin.FeatureFactions),
		HasTerritories: st.Hello.Has(admin.FeatureTerritoryOwner) && c.SeeTerritories,
	}
	if f.HasFactions && st.Hello != nil {
		f.Factions = slices.Sorted(slices.Values(st.Hello.Factions))
	}
	return f
}

// Cols is the number of columns of the player table with these features.
func (f affilFeatures) Cols() int {
	n := playerCols
	for _, has := range []bool{f.HasGroups, f.HasFactions, f.HasTerritories} {
		if has {
			n++
		}
	}
	return n
}

// panelCols reads the number of columns of the table a base panel opens in (?cols=), 7 for the base table.
func panelCols(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("cols"))
	if err != nil || n < 1 || n > 12 {
		return 7
	}
	return n
}

// groupChoices is the pick list of the group form: the groups by name, and the group of the player when the list
// lacks it (it changed between the two requests). The select starts on the group of the render.
func groupChoices(groups []api.Group, cur *admin.PlayerGroup) []api.Group {
	out := slices.Clone(groups)
	if cur != nil && !slices.ContainsFunc(out, func(g api.Group) bool { return g.ID == cur.ID }) {
		out = append(out, api.Group{ID: cur.ID, Name: cur.Name})
	}
	slices.SortFunc(out, func(a, b api.Group) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// factionChoices is the pick list of the faction form: the factions of the instance by name, with the faction of
// the player when the list lacks it.
func factionChoices(factions []string, cur string) []string {
	out := slices.Clone(factions)
	if cur != "" && !slices.Contains(out, cur) {
		out = append(out, cur)
		slices.Sort(out)
	}
	return out
}

// groupExpect is the expect field of the group form: the id of the group of the render, -1 for none.
func groupExpect(g *admin.PlayerGroup) string {
	if g == nil {
		return "-1"
	}
	return strconv.Itoa(g.ID)
}

// formValue reads a field of a posted form. A form that does not carry the field at all is refused: it is a
// forged or broken request, and nothing may change by accident. allowEmpty says that an empty value is a real
// value of the field (the expect of a player without a faction).
func formValue(r *http.Request, name string, allowEmpty bool) (string, error) {
	v, ok := r.PostForm[name]
	if !ok || len(v) == 0 || (!allowEmpty && v[0] == "") {
		return "", errors.New("missing " + name)
	}
	return v[0], nil
}

// actGroup moves a player into a group, or out of every group with the group -1. The expect field is the
// group the page showed.
func actGroup(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	gid, err := formValue(r, "group_id", false)
	if err != nil {
		return api.ActionResult{}, err
	}
	expect, err := formValue(r, "expect", false)
	if err != nil {
		return api.ActionResult{}, err
	}
	id, err := strconv.Atoi(gid)
	if err != nil {
		return api.ActionResult{}, errors.New("bad group_id")
	}
	return c.SetPlayerGroup(r.Context(), inst, r.PathValue("steamid"), id, expect)
}

// actFaction sets the faction of a player. The value none (exactly) means no faction; an empty value is a broken
// form and refused. The expect field is the faction the page showed, "" for none.
func actFaction(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	faction, err := formValue(r, "faction", false)
	if err != nil {
		return api.ActionResult{}, err
	}
	expect, err := formValue(r, "expect", true)
	if err != nil {
		return api.ActionResult{}, err
	}
	if faction == "none" {
		faction = ""
	}
	return c.SetPlayerFaction(r.Context(), inst, r.PathValue("steamid"), faction, expect)
}

// actOwner makes an online player the owner of a territory. The expect field is the BI GUID of the owner the
// page showed.
func actOwner(r *http.Request, c *apiclient.Client, inst string) (api.ActionResult, error) {
	steamID, err := formValue(r, "steam_id", false)
	if err != nil {
		return api.ActionResult{}, err
	}
	expect, err := formValue(r, "expect", false)
	if err != nil {
		return api.ActionResult{}, err
	}
	return c.SetTerritoryOwner(r.Context(), inst, r.PathValue("id"), strings.TrimSpace(steamID), expect)
}

// affilRow is what one instance says about a player on the player page.
type affilRow struct {
	Instance, Group, Territories, Faction string
}

// affilRows are the rows of the player page: the group, the territories and the faction per instance. An
// offline player shows the last faction dzo saw and since when.
func affilRows(as []api.Affiliation) []affilRow {
	var out []affilRow
	for _, a := range as {
		row := affilRow{Instance: a.Instance, Group: "-", Territories: "-", Faction: "-"}
		if a.Group != nil {
			row.Group = a.Group.Name
			if a.Group.Owner {
				row.Group += " (owner)"
			}
		}
		var ts []string
		for _, t := range a.Territories {
			name := t.Name
			if name == "" {
				name = t.Flag
			}
			ts = append(ts, name+" ("+t.Rank+")")
		}
		if len(ts) > 0 {
			row.Territories = strings.Join(ts, ", ")
		}
		if a.Faction != nil {
			row.Faction = *a.Faction
			if row.Faction == "" {
				row.Faction = "no faction"
			}
			if a.FactionSeen != nil {
				row.Faction += ", since " + a.FactionSeen.UTC().Format(time.DateOnly)
			}
		}
		out = append(out, row)
	}
	return out
}

// affiliationForms fills what the player panel needs for the group form, the faction form and the territories:
// only for what the person may edit and the mod reports. A list that cannot be read leaves its form out.
func (s *Server) affiliationForms(r *http.Request, c *apiclient.Client, inst string, v *panelView) {
	p := v.Player
	if v.HasGroups && v.Can.GroupEdit {
		if groups, err := c.Groups(r.Context(), inst); err == nil {
			v.GroupForm = true
			v.Groups = groupChoices(groups, p.Group)
			v.GroupExpect = groupExpect(p.Group)
		}
	}
	if v.HasFactions && v.Can.FactionEdit && bool(p.FactionSet) {
		v.FactionForm = true
		v.FactionList = factionChoices(v.Factions, p.Faction)
	}
	if v.HasTerritories {
		if guid, err := moderation.DeriveBIGUID(p.SteamID); err == nil {
			v.GUID = guid
		}
		if v.Can.TerritoryEdit {
			if bases, err := c.Bases(r.Context(), inst); err == nil {
				for _, b := range bases {
					in := slices.ContainsFunc(p.Territories, func(t admin.PlayerTerritory) bool { return t.Flag == b.ID })
					if b.Kind == "flag" && b.Territory != "" && !in {
						v.Flags = append(v.Flags, b)
					}
				}
			}
		}
	}
}
