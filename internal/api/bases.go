// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// The marker sources and the layer dzo-admin marks base objects with (see its Flags.c and Rebuilt.c).
const (
	baseSourceFlags     = "flags"
	baseSourceTerritory = "territory"
	baseSourceRebuilt   = "rebuilt"
	// baseLayerHouses is where dzo-admin puts a rebuilt house. A rebuilt well is on "Rebuilt wells", and a
	// tunnel entrance is no house either.
	baseLayerHouses = "Rebuilt houses"
	// baseFlagClass is the class of a flag whose marker names none: a mod before 0.9.0 puts no type prop on a flag.
	baseFlagClass = "TerritoryFlag"
)

// StructureRecords reads dzo's record of who built or last worked on a base object.
type StructureRecords interface {
	StructureRecords(ctx context.Context, instance string) (map[string]moderation.StructureRecord, error)
}

// BasePlayer is one player behind a base: the builder, the last worker or the territory owner. GUID is the
// BI GUID of a territory owner (the hashed Steam ID the game reports), and it is the only field of an owner
// this dzo does not know.
type BasePlayer struct {
	GUID    string `json:"guid,omitempty"`
	SteamID string `json:"steam_id,omitempty"`
	Name    string `json:"name,omitempty"`
}

// Base is one base of an instance: a territory flag or a rebuilt house.
type Base struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"` // flag | house
	Name      string  `json:"name"`
	Territory string  `json:"territory,omitempty"` // the Expansion territory the base lies in
	Type      string  `json:"type"`
	X         float64 `json:"x"`
	Z         float64 `json:"z"`
	// TTL is the time left in seconds: the refresher time of a flag, the time until decay wears the first
	// part of a house down.
	TTL      int         `json:"ttl,omitempty"`
	Expired  bool        `json:"expired,omitempty"` // flag: the refresher expired
	Parts    string      `json:"parts,omitempty"`   // house: "built/total"
	Decay    string      `json:"decay,omitempty"`   // house: "off" or "worn down"
	Owner    *BasePlayer `json:"owner,omitempty"`   // territory owner
	BuiltBy  *BasePlayer `json:"built_by,omitempty"`
	BuiltAt  *time.Time  `json:"built_at,omitempty"`
	WorkedBy *BasePlayer `json:"worked_by,omitempty"`
	WorkedAt *time.Time  `json:"worked_at,omitempty"`
	WorkKind string      `json:"work_kind,omitempty"`
}

// territory is the circle dzo-admin reports for an Expansion territory: its centre on the ground, its
// radius in metres and the name of the flag's territory.
type territory struct {
	name         string
	x, z, radius float64
}

// bases lists the bases of an instance, with the player who built each and the one who last worked on it.
// It needs the view permission; a viewer sees no base, because dzo-admin marks them for operators only.
func (s *Server) bases(w http.ResponseWriter, r *http.Request, c *call) {
	list, err := s.basesOf(r.Context(), c)
	if err != nil {
		fail(w, http.StatusInternalServerError, "the structure records could not be read")
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) basesOf(ctx context.Context, c *call) ([]Base, error) {
	var records map[string]moderation.StructureRecord
	if s.Structures != nil {
		recs, err := s.Structures.StructureRecords(ctx, c.hub.Name)
		if err != nil {
			return nil, fmt.Errorf("structure records: %w", err)
		}
		records = recs
	}
	markers := filterMarkers(c.hub.Markers(""), c.role())
	territories := territoriesOf(markers)
	out := []Base{}
	var owners []string
	for _, m := range markers {
		var b Base
		switch {
		case m.Source == baseSourceFlags:
			b = flagBase(m, territories)
		case m.Source == baseSourceRebuilt && m.Layer == baseLayerHouses:
			b = houseBase(m, territories)
		default:
			continue
		}
		out = append(out, b)
		if b.Owner != nil {
			owners = append(owners, b.Owner.GUID)
		}
	}
	if err := s.resolveOwnerNames(ctx, out, owners); err != nil {
		return nil, err
	}
	for i := range out {
		if rec, ok := records[out[i].ID]; ok {
			out[i].joinRecord(rec)
		}
	}
	slices.SortFunc(out, func(a, b Base) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

// flagBase is the base of a flag marker: its name is the name of its Expansion territory, else "Flag".
func flagBase(m admin.Marker, ts map[string]territory) Base {
	b := Base{ID: m.ID, Kind: "flag", Type: cmp.Or(prop(m, "type"), baseFlagClass), X: m.X, Z: m.Z, TTL: m.TTL,
		Expired: prop(m, "refresher") == "expired"}
	if t, ok := ts[m.ID]; ok {
		b.Territory = t.name
	}
	if b.Territory == "" {
		b.Territory = prop(m, "territory")
	}
	b.Name = cmp.Or(b.Territory, m.Label, "Flag")
	if id, name := prop(m, "owner_id"), prop(m, "owner_name"); id != "" || name != "" {
		b.Owner = &BasePlayer{GUID: id, Name: name}
	}
	return b
}

// houseBase is the base of a rebuilt house: its name is the class of the building, or the territory it lies
// in. The mod puts the class in the type prop when it has one, else in the label of the marker.
func houseBase(m admin.Marker, ts map[string]territory) Base {
	b := Base{ID: m.ID, Kind: "house", Type: cmp.Or(prop(m, "type"), m.Label, "house"), X: m.X, Z: m.Z,
		TTL: m.TTL, Parts: prop(m, "parts"), Decay: prop(m, "decay")}
	b.Name = b.Type
	if name, ok := territoryOf(ts, m.X, m.Z); ok {
		b.Name, b.Territory = name, name
	}
	return b
}

// territoriesOf collects the territory circles by the id of the flag they belong to: "t" and the flag's id.
func territoriesOf(ms []admin.Marker) map[string]territory {
	out := map[string]territory{}
	for _, m := range ms {
		if m.Source == baseSourceTerritory {
			out[strings.TrimPrefix(m.ID, "t")] = territory{name: m.Label, x: m.X, z: m.Z, radius: m.Radius}
		}
	}
	return out
}

// territoryOf is the name of the territory a position on the ground lies in, and whether it lies in one. The
// nearer centre wins when two territories overlap; an id order decides a tie.
func territoryOf(ts map[string]territory, x, z float64) (string, bool) {
	var name string
	best := 0.0
	found := false
	for _, id := range slices.Sorted(maps.Keys(ts)) {
		t := ts[id]
		if d := math.Hypot(t.x-x, t.z-z); d <= t.radius && (!found || d < best) {
			name, best, found = t.name, d, true
		}
	}
	return name, found
}

// resolveOwnerNames looks the BI GUIDs of the territory owners up in the player database, so the interfaces
// can show the names and link to the player pages. Without the database, or for a player who never connected
// to these servers, the GUID stays the only known part of the owner, with the name the mod reported.
func (s *Server) resolveOwnerNames(ctx context.Context, list []Base, guids []string) error {
	if s.Moderation == nil || len(guids) == 0 {
		return nil
	}
	known, err := s.Moderation.Store().PlayersByBIGUIDs(ctx, guids)
	if err != nil {
		return fmt.Errorf("territory owners: %w", err)
	}
	for i := range list {
		if list[i].Owner == nil {
			continue
		}
		if p, ok := known[list[i].Owner.GUID]; ok {
			list[i].Owner.SteamID, list[i].Owner.Name = p.SteamID, p.Name
		}
	}
	return nil
}

// joinRecord fills the builder and the last worker of a base in from its record. A base without a record
// stays as the mod reported it.
func (b *Base) joinRecord(rec moderation.StructureRecord) {
	if rec.BuiltBy != "" {
		b.BuiltBy = &BasePlayer{SteamID: rec.BuiltBy, Name: rec.BuiltName}
	}
	if !rec.BuiltAt.IsZero() {
		t := rec.BuiltAt
		b.BuiltAt = &t
	}
	if rec.WorkBy != "" {
		b.WorkedBy = &BasePlayer{SteamID: rec.WorkBy, Name: rec.WorkName}
	}
	if !rec.WorkAt.IsZero() {
		t := rec.WorkAt
		b.WorkedAt = &t
	}
	b.WorkKind = rec.WorkKind
}

// prop is the value of one tooltip entry of a marker.
func prop(m admin.Marker, key string) string {
	for _, kv := range m.Props {
		if kv.K == key {
			return kv.V
		}
	}
	return ""
}
