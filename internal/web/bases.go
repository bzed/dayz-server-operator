// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// basesView is the base list of an instance: its territory flags and its rebuilt houses, with the player who
// built each and the one who last worked on it.
type basesView struct {
	Backend, Instance string
	Items             []api.Base
	Err               string
	Now               time.Time // for "3 d ago"
}

// basesFragment is the polled base list of the instance page. A viewer asks in vain: the API hands out no
// operator marker, so the list stays empty.
func (s *Server) basesFragment(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := basesView{Backend: b.Name, Instance: inst, Now: s.now()}
	var err error
	if v.Items, err = c.Bases(r.Context(), inst); err != nil {
		v.Err = err.Error()
	}
	s.render(w, "bases", v)
}

// basePanelView is the action panel of one territory flag: its members, the fields of the member form, what the
// destroy dialog asks for and the radius the actions reach.
type basePanelView struct {
	Backend, Instance string
	Base              api.Base
	Online            []admin.Player // the online players, as the pick list of the member form
	Err               string
	Can               can
	Cols              int // the columns of the table the panel opens in: the base table, or the player table
	// OwnerForm is set when the person may change the owner and the mod reports it: OwnerGUID is the owner of the
	// render (the expect field), OwnerName the name shown, and Candidates the online players but the owner.
	OwnerForm            bool
	OwnerGUID, OwnerName string
	Candidates           []admin.Player
}

// basePanel is the action block for one territory flag, shown under its row of the base table. It is loaded on
// demand, so the polled table does not reset an open form or dialog. A flag dzo-admin does not report as one
// (a house, a flag that went away) is refused.
func (s *Server) basePanel(w http.ResponseWriter, r *http.Request) {
	b, c, inst, ok := s.target(w, r)
	if !ok {
		return
	}
	v := basePanelView{Backend: b.Name, Instance: inst, Can: canOn(r, inst), Cols: panelCols(r)}
	bases, err := c.Bases(r.Context(), inst)
	if err != nil {
		v.Err = err.Error()
	}
	for _, x := range bases {
		if x.ID == r.PathValue("id") && x.Kind == "flag" {
			v.Base = x
		}
	}
	if v.Base.ID == "" && v.Err == "" {
		v.Err = "flag not found"
	}
	if v.Base.ID != "" {
		out, err := c.Players(r.Context(), inst)
		if err != nil {
			v.Err = err.Error()
		}
		v.Online = out
		if st, err := c.Status(r.Context(), inst); err == nil && affilOf(st, v.Can).HasTerritories && v.Can.TerritoryEdit &&
			v.Base.Territory != "" && v.Base.Owner != nil && v.Base.Owner.GUID != "" {
			v.OwnerForm, v.OwnerGUID, v.OwnerName = true, v.Base.Owner.GUID, v.Base.Owner.Name
			if v.OwnerName == "" {
				v.OwnerName = v.Base.Owner.GUID
			}
			for _, p := range out {
				if g, err := moderation.DeriveBIGUID(p.SteamID); err != nil || g != v.Base.Owner.GUID {
					v.Candidates = append(v.Candidates, p)
				}
			}
		}
	}
	s.render(w, "bpanel", v)
}

// baseConfirm is what the destroy of a base is confirmed with: the name of its territory, or the id of the flag
// when it has none (vanilla has no territories). The API and the mod check the same text.
func baseConfirm(b api.Base) string {
	if b.Territory != "" {
		return b.Territory
	}
	return b.ID
}

// basePlayer is one player of the base table: the name, the page it links to, the tooltip and how the person
// relates to the base (" (owner)", " (built)", " (repaired)" or nothing).
type basePlayerCell struct {
	Name, Href, Title, Label string
}

// baseWho picks the player of a base row: the territory owner first, then the builder of a flag, then the last
// worker with what that was. A house never shows its builder: the When column of a house is its last work, and
// the Player column has to agree. A player with a Steam ID links to the player page, as everywhere else. An
// owner dzo does not know stays the name the mod reported, with the BI GUID as the tooltip. The result is nil
// when dzo knows nobody, and the row reads "unknown" then.
func baseWho(backend string, b api.Base) *basePlayerCell {
	p, label := b.Owner, " (owner)"
	if p == nil && b.Kind == "flag" {
		p, label = b.BuiltBy, ""
	}
	if p == nil && b.WorkedBy != nil {
		p, label = b.WorkedBy, " (built)"
		if b.WorkKind == "repair" {
			label = " (repaired)"
		}
	}
	if p == nil || (p.Name == "" && p.SteamID == "") {
		return nil
	}
	c := &basePlayerCell{Name: p.Name, Title: p.GUID, Label: label}
	if c.Name == "" {
		c.Name = p.SteamID
	}
	if c.Title == "" {
		c.Title = p.SteamID
	}
	if p.SteamID != "" {
		c.Href = "/b/" + url.PathEscape(backend) + "/players/" + url.PathEscape(p.SteamID)
	}
	return c
}

// baseState is what the State column says: the objects of a running destroy that are left and the refresher
// time a flag has left, or the parts of a house and the time until decay wears the first of them down.
func baseState(b api.Base) string {
	if b.Kind == "flag" {
		var parts []string
		if b.Destroying > 0 {
			parts = append(parts, "destroying, "+strconv.Itoa(b.Destroying)+" left")
		}
		switch {
		case b.Expired:
			parts = append(parts, "refresher expired")
		case b.TTL > 0:
			parts = append(parts, "refresher "+span(time.Duration(b.TTL)*time.Second))
		}
		if len(parts) == 0 {
			return "-"
		}
		return strings.Join(parts, ", ")
	}
	var parts []string
	if b.Parts != "" {
		parts = append(parts, "parts "+b.Parts)
	}
	switch {
	case b.Decay == "off":
		parts = append(parts, "decay off")
	case b.Decay == "worn down":
		parts = append(parts, "worn down")
	case b.TTL > 0:
		parts = append(parts, "decays in "+span(time.Duration(b.TTL)*time.Second))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

// baseMap is the link from a base row to the map, with the name of the base as the label of the mark.
func baseMap(backend, instance string, b api.Base) string {
	q := mapQuery(b.X, b.Z)
	q.Set("label", b.Name)
	return mapHref(backend, instance, q)
}
