// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package admin is the operator side of the dzo-admin servermod (§C16): the
// versioned protocol the mod speaks, one Hub per instance (world state for the
// map, a command queue with timeouts and idempotent ids), the endpoint the mod
// calls, an audit log, and the limits on what admins may do. It knows nothing
// about HTTP APIs or web pages; internal/api and the CLI are thin adapters on
// top of Hub.
package admin

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ProtocolVersion is the dzo <-> dzo-admin protocol version; the mod sends
// its own in every sync (DZOADMIN_PROTOCOL_VERSION in the mod).
const ProtocolVersion = 1

// Flag is a boolean that also reads the 0/1 the mod's JsonSerializer writes
// for bool fields; it is written as true/false.
type Flag bool

// UnmarshalJSON accepts true, false, 0 and 1.
func (f *Flag) UnmarshalJSON(b []byte) error {
	switch string(b) {
	case "true", "1":
		*f = true
	case "false", "0", "null":
		*f = false
	default:
		return fmt.Errorf("admin: %s is not a boolean", b)
	}
	return nil
}

// The structs below mirror the mod's Proto.c field by field (the JSON keys
// are the Enforce field names), and double as the API's JSON for the map.

// Player is one online player. The Steam ID is the only identity (D27).
type Player struct {
	SteamID     string  `json:"steam_id"`
	Name        string  `json:"name"`
	Slot        int     `json:"slot"`
	Ping        int     `json:"ping"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Z           float64 `json:"z"`
	Yaw         float64 `json:"yaw"`
	Health      float64 `json:"health"`
	Blood       float64 `json:"blood"`
	Shock       float64 `json:"shock"`
	Alive       Flag    `json:"alive"`
	Unconscious Flag    `json:"unconscious"`
	// Vehicle is the id of the vehicle the player sits in, derived from the
	// vehicles' occupant lists.
	Vehicle string `json:"vehicle,omitempty"`
	// Country is the ISO country code of the address the player connected from, for the flag. The API
	// fills it in (internal/geoip); the mod does not send it.
	Country string `json:"country,omitempty"`
	// Faction is the Expansion AI faction of the player ("" for none). FactionSet tells that the mod
	// reported it (an older mod, or one without Expansion AI, sends neither).
	Faction    string `json:"faction"`
	FactionSet Flag   `json:"faction_set"`
	// Group and Territories are filled by the API (from the hub's parties and the base data); the mod
	// does not send them.
	Group       *PlayerGroup      `json:"group,omitempty"`
	Territories []PlayerTerritory `json:"territories,omitempty"`
}

// PlayerGroup is the Expansion party a player belongs to, as the API shows it.
type PlayerGroup struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Owner bool   `json:"owner"`
}

// PlayerTerritory is a territory a player belongs to, as the API shows it. Rank is owner, moderator or
// member (as in api.BaseMember).
type PlayerTerritory struct {
	Flag string `json:"flag"`
	Name string `json:"name"`
	Rank string `json:"rank"`
}

// Party is one Expansion party (group). Owner is the BI GUID of its owner.
type Party struct {
	ID      int           `json:"id"`
	Name    string        `json:"name"`
	Owner   string        `json:"owner"`
	Members []PartyMember `json:"members"`
}

// PartyMember is one member of a Party: the BI GUID and the name the party stores.
type PartyMember struct {
	GUID string `json:"guid"`
	Name string `json:"name"`
}

// Vehicle is one persistent vehicle.
type Vehicle struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"` // car, motorbike, boat, bicycle or helicopter (the last two the hub's); an older mod sends none and is taken as car
	Type        string   `json:"type"`
	X           float64  `json:"x"`
	Y           float64  `json:"y"`
	Z           float64  `json:"z"`
	Yaw         float64  `json:"yaw"`
	Health      float64  `json:"health"`
	Fuel        float64  `json:"fuel"`
	Ruined      Flag     `json:"ruined"`
	Engine      Flag     `json:"engine"`
	Occupants   []string `json:"occupants"`
	Underground Flag     `json:"underground,omitempty"`  // the mod found the vehicle more than 0.5 m below the ground surface; an older mod sends none
	Owner       string   `json:"owner,omitempty"`        // DayZ Expansion: the name on the key chain
	Covered     Flag     `json:"covered,omitempty"`      // DayZ Expansion: stored under a cover; only class and place are known
	Locked      Flag     `json:"locked,omitempty"`       // DayZ Expansion (feature vehicle_keys): the vehicle is locked
	Keyed       Flag     `json:"keyed,omitempty"`        // DayZ Expansion (feature vehicle_keys): a key is paired with it
	Stored      Flag     `json:"stored,omitempty"`       // DayZ Expansion: stored in the virtual garage, not in the world
	StoredBy    string   `json:"stored_by,omitempty"`    // DayZ Expansion: the BI GUID (the hashed Steam ID, PlayerIdentity.GetId()) of the player whose garage holds it
	TerritoryID int      `json:"territory_id,omitempty"` // DayZ Expansion: the territory of the garage (0 = none)
	Owners      []string `json:"owners,omitempty"`       // DayZ Expansion: the BI GUIDs of the players that may retrieve it
	Broken      Flag     `json:"broken,omitempty"`       // DayZ Expansion: a missing entity-storage file (it can never come back)

	// StoredBySteamID, StoredByName and ResolvedOwners are filled by the API from the player
	// database (a BI GUID is the SHA-256 of a Steam ID, so it can be looked up): the garage holder
	// and the owners as known players, so the interfaces show names and link to player pages
	// instead of the 44 characters of a GUID. They are empty when the player database knows nobody
	// with that GUID, and stay empty in everything the mod itself reads.
	StoredBySteamID string        `json:"stored_by_steam_id,omitempty"`
	StoredByName    string        `json:"stored_by_name,omitempty"`
	ResolvedOwners  []GarageOwner `json:"resolved_owners,omitempty"`

	// Driver, DriverName and DrivenAgo come from the mod (feature "driver"): the last player to take the
	// driver's seat and the seconds since. The hub drops all three when the drive is not plausible.
	Driver     string  `json:"driver,omitempty"`
	DriverName string  `json:"driver_name,omitempty"`
	DrivenAgo  float64 `json:"driven_ago,omitempty"`
	// DrivenAt is set by the hub from DrivenAgo (zero when there is no valid drive).
	DrivenAt time.Time `json:"-"`
	// LastDriver, LastDriverName, LastDriven and FirstSeen are filled by the API from the vehicle records.
	LastDriver     string     `json:"last_driver,omitempty"`
	LastDriverName string     `json:"last_driver_name,omitempty"`
	LastDriven     *time.Time `json:"last_driven,omitempty"`
	FirstSeen      *time.Time `json:"first_seen,omitempty"`
}

// FeatureDriver is the hello feature of a mod that reports the last driver of a vehicle.
const FeatureDriver = "driver"

// FeatureGarage is the hello feature of a mod that reports the vehicles stored in the Expansion virtual garage.
const FeatureGarage = "garage"

// FeatureVehicleKeys is the hello feature of a mod that reports the Expansion locks and keys of a
// vehicle and runs uncover, unlock and unregister-key on it. It is present only when DayZ Expansion
// Vehicles is loaded.
const FeatureVehicleKeys = "vehicle_keys"

// FeatureBuilders is the hello feature of a mod that sends the object ID (see FeedEvent.OID) of the builds
// and repairs it reports: without it, a build or a repair names no object and dzo records no builder.
const FeatureBuilders = "builders"

// FeatureBaseActions is the hello feature of a mod that carries the base actions: the codelock charge, the
// Expansion territory members and the batched base destroy. Charge and destroy work on every flag; the member
// kinds need an Expansion territory.
const FeatureBaseActions = "base_actions"

// FeatureGroups is the hello feature of a mod that reports the Expansion parties and sets a player's group.
const FeatureGroups = "expansion_groups"

// FeatureFactions is the hello feature of a mod that reports the Expansion AI factions and sets a
// player's faction.
const FeatureFactions = "expansion_factions"

// FeatureTerritoryOwner is the hello feature of a mod that changes the owner of an Expansion territory.
const FeatureTerritoryOwner = "territory_owner"

// GarageOwner is one owner of a garage-stored vehicle: the BI GUID the mod reports and, when a player
// with that GUID is known, their Steam ID and name. An owner who never connected to these servers has
// only the GUID.
type GarageOwner struct {
	GUID    string `json:"guid"`
	SteamID string `json:"steam_id,omitempty"`
	Name    string `json:"name,omitempty"`
}

// KV is one tooltip entry of a marker.
type KV struct {
	K string `json:"k"`
	V string `json:"v"`
}

// Point is a world position (x east, z north) of a polygon or polyline.
type Point struct {
	X float64 `json:"x"`
	Z float64 `json:"z"`
}

// Marker is one map marker (§C16): the same model in the script API, the
// file drop and the web UI.
type Marker struct {
	Layer      string  `json:"layer"`
	ID         string  `json:"id"`
	Shape      string  `json:"shape"` // point (default), circle, polygon, polyline
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	Z          float64 `json:"z"`
	Radius     float64 `json:"radius,omitempty"`
	Points     []Point `json:"points,omitempty"`
	Icon       string  `json:"icon,omitempty"`
	Color      string  `json:"color,omitempty"`
	Label      string  `json:"label,omitempty"`
	Props      []KV    `json:"props,omitempty"`
	TTL        int     `json:"ttl,omitempty"`
	Visibility string  `json:"visibility,omitempty"` // lowest role that sees it, default admin
	Source     string  `json:"source,omitempty"`     // api, tracked, watch, file, flags, territory, rebuilt, sandstorm
}

// Layer is the default style of a marker layer.
type Layer struct {
	Name       string `json:"name"`
	Icon       string `json:"icon,omitempty"`
	Color      string `json:"color,omitempty"`
	Visibility string `json:"visibility,omitempty"`
}

// Event is an active in-game event (effect areas, marker-API events).
type Event struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Category string  `json:"category"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Z        float64 `json:"z"`
	Radius   float64 `json:"radius"`
	Source   string  `json:"source"`
	// Icon, Color and Label come from the event style (dzo fills them in, the mod does not send them).
	Icon  string `json:"icon,omitempty"`
	Color string `json:"color,omitempty"`
	Label string `json:"label,omitempty"`
}

// TypesChunk is one piece of the spawnable class list.
type TypesChunk struct {
	Hash   string   `json:"hash"`
	Offset int      `json:"offset"`
	Total  int      `json:"total"`
	Names  []string `json:"names"`
}

// Quantity of a spawn_item command: a number is what the mod passes to SetQuantity (0 makes an item that is
// empty, or none at all when the class cannot exist empty), more than a stack holds makes more stacks. The two
// negative values are not numbers.
const (
	QuantityDefault = -1 // leave it at what the game makes of a new item
	QuantityMax     = -2 // one full stack, filled to the class's own GetQuantityMax()
)

// ParseQuantity reads a quantity given by a person: "default" (also an empty text and "-1"), "max" (also
// "-2") or a number of 0 or more.
func ParseQuantity(s string) (float64, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "default", "-1":
		return QuantityDefault, nil
	case "max", "-2":
		return QuantityMax, nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("quantity must be a number, default or max")
	}
	return f, nil
}

// Command kinds.
const (
	KindMessage               = "message"
	KindTeleport              = "teleport"
	KindPlayerKill            = "player_kill"
	KindPlayerHeal            = "player_heal"
	KindPlayerFixGear         = "player_fixgear"
	KindSpawnItem             = "spawn_item"
	KindSpawnVehicle          = "spawn_vehicle"
	KindVehicleRepair         = "vehicle_repair"
	KindVehicleFlip           = "vehicle_flip"
	KindVehicleMove           = "vehicle_move"
	KindVehicleDelete         = "vehicle_delete"
	KindVehicleUncover        = "vehicle_uncover"
	KindVehicleUnlock         = "vehicle_unlock"
	KindVehicleUnregisterKey  = "vehicle_unregister_key"
	KindStoredVehicleRetrieve = "storedvehicle_retrieve"
	KindStoredVehicleMove     = "storedvehicle_move"
	KindFlagRaise             = "flag_raise"
	KindFlagCharge            = "flag_charge"
	KindTerritoryMemberAdd    = "territory_member_add"
	KindTerritoryMemberRemove = "territory_member_remove"
	KindBaseDestroy           = "base_destroy"
	KindPlayerGroupSet        = "player_group_set"
	KindPlayerFactionSet      = "player_faction_set"
	KindTerritoryOwnerSet     = "territory_owner_set"
)

// Command is one action for the mod. All fields are always serialised (the
// mod's JSON reader keeps zero values for the ones a kind does not use).
type Command struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	SteamID   string `json:"steam_id"`
	ToSteamID string `json:"to_steam_id"`
	Text      string `json:"text"`
	Style     string `json:"style"`
	// NotifyType, Title and Seconds shape a notification message: the Expansion type (style
	// expansion), the heading and how long it stays on screen.
	NotifyType string  `json:"notify_type"`
	Title      string  `json:"title"`
	Seconds    int     `json:"seconds"`
	Type       string  `json:"type"`
	Quantity   float64 `json:"quantity"`
	Health     float64 `json:"health"`
	Target     string  `json:"target"`
	// Attachments asks for the item the way the game's own debug spawn makes it: with the kit it
	// needs to be used (a flashlight with its battery, a weapon with its parts).
	Attachments bool    `json:"attachments,omitempty"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Z           float64 `json:"z"`
	HasY        bool    `json:"has_y"`
	Vehicle     string  `json:"vehicle"`
	// Flag is the id of the territory flag (the id of its marker on the Flags layer) of the base actions.
	Flag string `json:"flag,omitempty"`
	// GUID is the BI GUID of the member a territory_member_add or territory_member_remove acts on: the hashed
	// Steam ID PlayerIdentity.GetId() reports, which is what Expansion keys a territory member by.
	GUID  string `json:"guid,omitempty"`
	Scope string `json:"scope"`
	// GroupID is the party a player_group_set moves the player to (-1 for none). Faction is the faction a
	// player_faction_set sets ("" for none). Expect is what the operator saw before the change (the group id
	// as text, the faction, or the BI GUID of the territory owner): the mod refuses when it differs.
	GroupID int    `json:"group_id"`
	Faction string `json:"faction,omitempty"`
	Expect  string `json:"expect,omitempty"`
	// Force stays in the protocol for the dzo-admin mod, which keeps the field for older dzo versions.
	// Nothing sets it: a vehicle with crew inside is never deleted, because the DayZ 1.30 server crashes
	// after the deletion of a vehicle a player sits in
	// (https://report.bistudio.com/issues/DZG-3111, to be fixed in DayZ).
	Force bool `json:"force"`
}

// Result is the mod's answer to a Command.
type Result struct {
	ID      string `json:"id"`
	OK      Flag   `json:"ok"`
	Message string `json:"message"`
}

// SyncRequest is one POST /mod/v1/sync body. Slices are nil when the mod did
// not send that part (a part that is due but empty is a non-nil empty slice).
type SyncRequest struct {
	Token      string `json:"token"`
	Proto      int    `json:"protocol"`
	ModVersion string `json:"mod_version"`
	World      string `json:"world"`
	Seq        int    `json:"seq"`
	Hello      Flag   `json:"hello"`
	// Features lists what the mod can do beyond the basics; "expansion" when Expansion is loaded.
	Features []string `json:"features"`
	// Factions lists the Expansion AI faction names (a hello part, with expansion_factions).
	Factions []string `json:"factions"`
	// Clock is the in-game time of day in minutes since midnight; it counts when Has lists "clock".
	Clock int `json:"clock"`
	// Has names the parts the mod included. Its JSON writer turns a missing
	// array into [], so an empty array alone does not mean "none".
	Has      []string    `json:"has"`
	Players  []Player    `json:"players"`
	Vehicles []Vehicle   `json:"vehicles"`
	Markers  []Marker    `json:"markers"`
	Layers   []Layer     `json:"layers"`
	Events   []Event     `json:"events"`
	Types    *TypesChunk `json:"types"` // {} (Total 0) when there is no chunk
	// VehicleTypes is the same for the vehicle classes the map can spawn.
	VehicleTypes *TypesChunk `json:"vehicle_types"`
	Results      []Result    `json:"results"`
	// Feed holds the game events since the last sync, numbered by Seq.
	Feed []FeedEvent `json:"feed"`
	// Parties are the Expansion parties; they count only when Has lists "parties" (the mod's JSON writer
	// sends [] for a missing array).
	Parties []Party `json:"parties"`
}

// SyncReply is the answer to a sync: the commands waiting for the mod.
type SyncReply struct {
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
	Proto    int       `json:"protocol"`
	Commands []Command `json:"commands"`
	// Hello asks the mod to send its hello again (with the world name): set while the hub
	// does not know the world, for example after dzo serve restarted under a running server.
	Hello bool `json:"hello,omitempty"`
	// ResendTypes asks the mod to send the class list again from the start: a chunk arrived that
	// does not follow the ones the hub has.
	ResendTypes bool `json:"resend_types,omitempty"`
}

// Normalise drops the parts a mod request lists as not included. A request
// without a Has list (from Go callers) is taken as it is.
func (r *SyncRequest) Normalise() {
	for i := range r.Vehicles {
		if r.Vehicles[i].Kind == "" {
			r.Vehicles[i].Kind = "car"
		}
	}
	if r.Has == nil {
		return
	}
	has := map[string]bool{}
	for _, h := range r.Has {
		has[h] = true
	}
	if !has["players"] {
		r.Players = nil
	}
	if !has["vehicles"] {
		r.Vehicles = nil
	}
	if !has["markers"] {
		r.Markers, r.Layers = nil, nil
	}
	if !has["events"] {
		r.Events = nil
	}
	if !has["feed"] {
		r.Feed = nil
	}
	if !has["parties"] {
		r.Parties = nil
	}
	if r.Types != nil && r.Types.Total == 0 {
		r.Types = nil
	}
	if r.VehicleTypes != nil && r.VehicleTypes.Total == 0 {
		r.VehicleTypes = nil
	}
}

// Most elements of each list one sync may carry. A real mod sends far fewer (players up to the slot
// count, at most 2000 markers, 256 feed events, 400 class names per chunk); the limits keep a
// request from making dzo hold millions of elements.
const (
	maxSyncPlayers  = 256
	maxSyncVehicles = 8192
	maxSyncMarkers  = 8192
	maxSyncLayers   = 256
	maxSyncEvents   = 4096
	maxSyncResults  = 1024
	maxSyncFeed     = 512
	maxSyncNames    = 2048
	maxSyncFeatures = 64
	maxSyncHas      = 64
	maxSyncParties  = 1024
	maxPartyMembers = 256
	maxSyncFactions = 256
)

// CheckCounts refuses a request that has more elements in one list than a mod ever sends.
func (r *SyncRequest) CheckCounts() error {
	for _, c := range []struct {
		name     string
		n, limit int
	}{
		{"players", len(r.Players), maxSyncPlayers},
		{"vehicles", len(r.Vehicles), maxSyncVehicles},
		{"markers", len(r.Markers), maxSyncMarkers},
		{"layers", len(r.Layers), maxSyncLayers},
		{"events", len(r.Events), maxSyncEvents},
		{"results", len(r.Results), maxSyncResults},
		{"feed", len(r.Feed), maxSyncFeed},
		{"features", len(r.Features), maxSyncFeatures},
		{"has", len(r.Has), maxSyncHas},
		{"parties", len(r.Parties), maxSyncParties},
		{"factions", len(r.Factions), maxSyncFactions},
	} {
		if c.n > c.limit {
			return fmt.Errorf("sync has %d %s, the limit is %d", c.n, c.name, c.limit)
		}
	}
	for _, party := range r.Parties {
		if len(party.Members) > maxPartyMembers {
			return fmt.Errorf("sync has a party with %d members, the limit is %d", len(party.Members), maxPartyMembers)
		}
	}
	for name, t := range map[string]*TypesChunk{"types": r.Types, "vehicle_types": r.VehicleTypes} {
		if t != nil && len(t.Names) > maxSyncNames {
			return fmt.Errorf("sync has %d %s names, the limit is %d", len(t.Names), name, maxSyncNames)
		}
	}
	return nil
}
