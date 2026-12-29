// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// The vehicle list keeps the vehicles of the Expansion virtual garage apart from the ones in the
// world: they are not on the map, and their panel offers the garage actions instead.
func TestVehiclesFragmentListsStoredVehiclesApart(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	require.NoError(t, e.st.PlayerJoined(t.Context(), "alpha", "76561198000000001", "alice", time.Now()))
	guid, err := moderation.DeriveBIGUID("76561198000000001")
	require.NoError(t, err)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Health: 0.5, Fuel: 0.25},
		{ID: "g1.2.3.4", Type: "ExpansionOlga", Stored: true, StoredBy: guid,
			Owners: []string{guid}, X: 100.4, Z: 200.6},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	live := strings.Index(body, "OffroadHatchback")
	at := strings.Index(body, "Stored in the Expansion garage")
	stored := strings.Index(body, "ExpansionOlga")
	require.Greater(t, at, -1, "no stored section: %s", body)
	require.Greater(t, stored, at, "the stored vehicle is not in its own section: %s", body)
	require.Greater(t, live, -1, "no live row: %s", body)
	require.Less(t, live, at, "the live table must come before the stored section")
	// The stored-by and the owners cells show the player the GUID resolved to, and link their page.
	require.Equal(t, 2, strings.Count(body, `href="/b/main/players/76561198000000001"`),
		"stored by and owners must link the player page: %s", body)
	require.Equal(t, 2, strings.Count(body, ">alice</a>"), "both cells show the name: %s", body)
	require.Equal(t, 2, strings.Count(body, `title="`+guid+`"`), "the GUID is the tooltip: %s", body)
	// The position link opens the map on the stored vehicle (which the map does not draw otherwise).
	require.Contains(t, body, `sv=g1.2.3.4`, "the position link does not name the stored vehicle")
	require.Contains(t, body, `label=ExpansionOlga&#43;%28stored&#43;by&#43;alice%29`)
	require.Contains(t, body, ">100 / 201</a>")
	// The live table keeps its columns and its panel button.
	require.Contains(t, body, `<th data-sort="num">Health</th>`)
	require.Contains(t, body, `/vehicles/1.2.3.4/panel`)
	// The stored table sorts by a click like the live one: its headers carry data-sort, and the table
	// has its own sort key, so the order of the two tables stays apart.
	garage := body[at:]
	require.Contains(t, garage, `<table data-sort-key="stored">`, "the stored table needs its own sort key: %s", body)
	for _, h := range []string{"Class", "Position", "Stored by", "Owners", "Note"} {
		require.Contains(t, garage, `<th data-sort="text">`+h+`</th>`, "the %s header of the stored table must sort: %s", h, body)
	}
}

// A garage owner who never connected to these servers cannot be resolved: the GUID stays, as
// "unknown" with the GUID in the tooltip.
func TestVehiclesFragmentUnknownGarageOwner(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	stranger, err := moderation.DeriveBIGUID("76561198000000002")
	require.NoError(t, err)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "g1.2.3.4", Type: "ExpansionOlga", Stored: true, StoredBy: stranger, Owners: []string{stranger}},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	require.Equal(t, 2, strings.Count(body, ">unknown</span>"), "both cells say unknown: %s", body)
	require.Equal(t, 2, strings.Count(body, `title="`+stranger+`"`), "the GUID is the tooltip: %s", body)
	require.NotContains(t, body, `href="/b/main/players/`, "no link without a known player: %s", body)
}

func TestVehiclesFragmentNotesABrokenStoredVehicle(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "g1.2.3.4", Type: "ExpansionOlga", Stored: true, StoredBy: "F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE=", Broken: true},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	require.Contains(t, body, "no storage file", "a broken stored vehicle cannot come back: %s", body)
}

func TestVehiclesFragmentShowsTheTerritoryOfAGarage(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "g9.9.9.9", Type: "ExpansionOlga", Stored: true, TerritoryID: 3},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	require.Contains(t, body, "territory #3", body)
	require.Contains(t, body, "<td>-</td>", "no stored-by player and no owners")
}

func TestVehiclesFragmentWithoutStoredVehicles(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Health: 0.5, Fuel: 0.25},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	require.NotContains(t, body, "Stored in the Expansion garage")
	require.Contains(t, body, `<th data-sort="num">Health</th>`, "the live table keeps its columns")
	require.Contains(t, body, `/vehicles/1.2.3.4/panel`, "the live table keeps its panel button")
}

// A vehicle under the map is listed in a warning above the vehicle table, with its crew, a map link and a
// confirmed Flip upright button. It stays in the table, marked. A covered or garage-stored vehicle is not
// listed: where Expansion put it is where it belongs, not under the map.
func TestVehiclesFragmentWarnsAboutUndergroundVehicles(t *testing.T) {
	underground := []admin.Vehicle{
		{ID: "n1.2.3.4", Kind: "car", Type: "OffroadHatchback", X: 100, Z: 200},
		{ID: "u1.2.3.4", Kind: "car", Type: "jmc_atv_Red", Underground: true, Occupants: []string{"76561198000000001"}, X: 3400.4, Z: 5600.6},
		{ID: "c1.2.3.4", Kind: "car", Type: "Sedan_02", Underground: true, Covered: true},
		{ID: "g1.2.3.4", Type: "ExpansionOlga", Underground: true, Stored: true},
	}

	e := newEnv(t, api.RoleOperator)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: underground})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	warn := strings.Index(body, "vehicle is under the map")
	require.Greater(t, warn, -1, "no warning block: %s", body)
	require.Less(t, warn, strings.Index(body, `<th data-sort="text">Class</th>`), "the warning comes before the table: %s", body)
	require.Contains(t, body, `<strong class="warn"><i class="fa fa-exclamation-triangle" aria-hidden="true"></i>1 vehicle is under the map</strong>`, body)
	require.Contains(t, body, "Vehicles in an underground bunker or cave are also listed here.", "the caveat: %s", body)
	// Only the vehicle in the world is listed, with its crew and a map link on its position.
	require.Equal(t, 1, strings.Count(body, "(1 inside)"), "the list names the crew: %s", body)
	require.Contains(t, body, "map?label=jmc_atv_Red", "the position opens the map: %s", body)
	require.Contains(t, body, ">3400 / 5601</a>", "the link shows whole metres: %s", body)
	// It offers Flip upright, with the confirmation that says what the lift does in a bunker or cave.
	require.Contains(t, body, `hx-post="/b/main/i/alpha/vehicles/u1.2.3.4/flip"`, "no Flip upright: %s", body)
	require.Contains(t, body, `hx-target="#flash"`, "the result flashes on the page, not in a row panel: %s", body)
	require.Contains(t, body, `hx-confirm="Lift this jmc_atv_Red to the surface? If it is parked in a bunker or cave, it will be moved above ground."`, body)
	// A covered vehicle and a garage-stored one are not under the map: the warning leaves them out.
	end := strings.Index(body[warn:], "</ul>")
	require.Greater(t, end, 0, "the list of the warning is not closed: %s", body)
	warning := body[warn : warn+end]
	require.NotContains(t, warning, "Sedan_02", "a covered vehicle is not under the map: %s", warning)
	require.NotContains(t, warning, "ExpansionOlga", "a garage-stored vehicle is not under the map: %s", warning)
	// The list items are no rows: #vehicle-<id> still lands on the row of the table, which stays, marked.
	require.Equal(t, 1, strings.Count(body, `id="vehicle-u1.2.3.4"`), "one row per vehicle: %s", body)
	require.Contains(t, body, `<em class="warn">(under ground)</em>`, "the row of the vehicle is marked: %s", body)
	require.Equal(t, 1, strings.Count(body, `<em class="warn">(under ground)</em>`), "only the vehicle under the map is marked: %s", body)

	// A viewer sees the warning and the vehicle, but no Flip upright.
	v := newEnv(t, api.RoleViewer)
	v.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: underground})
	_, body, _ = v.get("/b/main/i/alpha/vehicles")
	require.Contains(t, body, "vehicle is under the map", "a viewer sees the warning: %s", body)
	require.Contains(t, body, "jmc_atv_Red", body)
	require.NotContains(t, body, "/flip", "a viewer cannot flip: %s", body)

	// Nobody is under the map: no warning and no mark.
	n := newEnv(t, api.RoleAdmin)
	n.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{{ID: "n1.2.3.4", Kind: "car", Type: "OffroadHatchback"}}})
	_, body, _ = n.get("/b/main/i/alpha/vehicles")
	require.NotContains(t, body, "under the map", "no warning without an underground vehicle: %s", body)
	require.NotContains(t, body, "(under ground)", "no mark without an underground vehicle: %s", body)
}

// Two vehicles under the map read in the plural.
func TestVehiclesFragmentCountsTheUndergroundVehicles(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "u1", Kind: "car", Type: "Sedan_02", Underground: true},
		{ID: "u2", Kind: "motorbike", Type: "Motorbike_01_Red", Underground: true},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	require.Contains(t, body, "2 vehicles are under the map", body)
}

func TestVehiclesPanelOffersTheGarageActionsForAStoredVehicle(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "g1.2.3.4", Type: "ExpansionOlga", Stored: true, StoredBy: "F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE="},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/g1.2.3.4/panel")
	for _, want := range []string{
		`hx-post="/b/main/i/alpha/vehicles/g1.2.3.4/retrieve"`,
		`hx-post="/b/main/i/alpha/vehicles/g1.2.3.4/spawnmove"`,
	} {
		require.Contains(t, body, want, "no garage action: %s", body)
	}
	assert.Equal(t, 2, strings.Count(body, `name="x"`), "both forms take a position: %s", body)
	assert.Equal(t, 2, strings.Count(body, `name="z"`), "both forms take a position: %s", body)
	assert.Equal(t, 2, strings.Count(body, `hx-target="#panel-flash"`), "both actions flash into the panel: %s", body)
	// A stored vehicle has no health, fuel or parts: the actions on a vehicle in the world make no sense.
	for _, no := range []string{"/repair", "/flip", "/delete"} {
		assert.NotContains(t, body, no, "the panel of a stored vehicle offers %s", no)
	}
}

func TestVehiclesPanelKeepsTheLiveActions(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback"},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/1.2.3.4/panel")
	require.Contains(t, body, `hx-post="/b/main/i/alpha/vehicles/1.2.3.4/repair"`, "panel: %s", body)
	require.Contains(t, body, `hx-post="/b/main/i/alpha/vehicles/1.2.3.4/flip"`, "panel: %s", body)
	require.NotContains(t, body, "/retrieve", "a vehicle in the world is not in the garage")
	require.NotContains(t, body, "/spawnmove", "a vehicle in the world has no garage spawn point")
}

// A vehicle with crew inside is never deleted (the DayZ 1.30 server crashes afterwards), so the panel does not
// offer a Delete button for one and says why.
func TestVehiclesPanelRefusesToDeleteWithCrew(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Occupants: []string{"7656", "7657"}},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/1.2.3.4/panel")
	require.Contains(t, body, "2 players inside: a vehicle with crew cannot be deleted", "panel: %s", body)
	require.NotContains(t, body, `hx-post="/b/main/i/alpha/vehicles/1.2.3.4/delete"`, "no Delete action: %s", body)
	require.NotContains(t, body, `name="force"`, "no force field: %s", body)
}

// One player inside reads in the singular.
func TestVehiclesPanelNamesOnePlayerInside(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Occupants: []string{"7656"}},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/1.2.3.4/panel")
	require.Contains(t, body, "1 player inside: a vehicle with crew cannot be deleted", "panel: %s", body)
}

// The delete route ignores a force an old page or a hand-made request still sends: the mod never gets one.
func TestDeleteVehicleNeverForces(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Occupants: []string{"7656"}},
	}})
	defer e.answerCommands(true, "")()
	code, body := e.post("/b/main/i/alpha/vehicles/1.2.3.4/delete", url.Values{"force": {"1"}}, nil)
	require.Equal(t, 200, code, body)
	cmds := e.commands()
	require.Len(t, cmds, 1, "one command: %+v", cmds)
	require.Equal(t, admin.KindVehicleDelete, cmds[0].Kind)
	require.False(t, cmds[0].Force, "the mod must never be told to delete a vehicle with crew inside")
}

func TestVehiclesPanelGarageActionsNeedTheTeleportPermission(t *testing.T) {
	e := newEnv(t, api.RoleViewer)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "g1.2.3.4", Type: "ExpansionOlga", Stored: true, StoredBy: "F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE="},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/g1.2.3.4/panel")
	require.NotContains(t, body, "/retrieve")
	require.NotContains(t, body, "/spawnmove")
	require.Contains(t, body, "no actions", "the panel says why there is nothing to do: %s", body)
}

// The panel forms and the map menu post to the same two routes: they reach the mod as
// storedvehicle_retrieve and storedvehicle_move.
func TestVehicleGarageActionsReachTheAPI(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureGarage}})
	defer e.answerCommands(true, "done")()
	for _, path := range []string{
		"/b/main/i/alpha/vehicles/g1.2.3.4/retrieve",
		"/b/main/i/alpha/vehicles/g1.2.3.4/spawnmove",
	} {
		code, body := e.post(path, url.Values{"x": {"100"}, "z": {"200"}}, nil)
		require.Equal(t, 200, code, "%s: %s", path, body)
		require.Contains(t, body, "flash ok", path)
	}
	require.Equal(t, 1, e.commandsOf("storedvehicle_retrieve"), "the retrieve reached the mod")
	require.Equal(t, 1, e.commandsOf("storedvehicle_move"), "the spawn move reached the mod")
}

func TestVehicleGarageActionsNeedTheTeleportPermission(t *testing.T) {
	e := newEnv(t, api.RoleViewer)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureGarage}})
	for _, path := range []string{
		"/b/main/i/alpha/vehicles/g1.2.3.4/retrieve",
		"/b/main/i/alpha/vehicles/g1.2.3.4/spawnmove",
	} {
		_, body := e.post(path, url.Values{"x": {"100"}, "z": {"200"}}, nil)
		require.Contains(t, body, "flash err", path)
		require.Contains(t, body, "lacks", path)
	}
}

// The rows of both vehicle tables carry their id as an anchor (the map links to them), and every row has
// the Actions button, also a covered one: its panel offers Uncover.
func TestVehicleRowsHaveAnchorsAndActionsForCoveredVehicles(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "n1.2.3", Kind: "car", Type: "OffroadHatchback"},
		{ID: "c1.2.3", Kind: "car", Type: "Sedan_02", Covered: admin.Flag(true)},
		{ID: "g1.2.3", Type: "ExpansionOlga", Stored: true},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	for _, want := range []string{
		`<tr id="vehicle-n1.2.3"`,
		`<tr id="vehicle-c1.2.3"`,
		`<tr id="vehicle-g1.2.3"`,
		`hx-get="/b/main/i/alpha/vehicles/c1.2.3/panel"`,
	} {
		require.Contains(t, body, want, "vehicles: %s", body)
	}
}

// A locked vehicle is marked in the table: a lock icon with the tooltip "Locked" after the owner's name.
// An unlocked vehicle has no mark.
func TestVehicleRowShowsTheLock(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "n1", Kind: "car", Type: "Sedan_02", Owner: "Bob", Locked: admin.Flag(true)},
		{ID: "n2", Kind: "car", Type: "Sedan_02", Owner: "Rita", Keyed: admin.Flag(true)},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles")
	require.Contains(t, body, `<i class="fa fa-lock" aria-hidden="true" title="Locked"></i><span class="sr">locked</span>`, "the locked row: %s", body)
	locked := strings.Index(body, "Bob")
	icon := strings.Index(body, `title="Locked"`)
	require.Greater(t, locked, -1)
	require.Greater(t, icon, locked, "the lock follows the owner's name")
	require.Equal(t, 1, strings.Count(body, `title="Locked"`), "only the locked row is marked")
}

// The panel of a covered vehicle offers one action: Uncover, for those who may repair and when the mod
// reports vehicle keys. It names the class under the cover. No repair, flip or delete.
func TestVehicleCoveredPanelOffersOnlyUncover(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "c1.2.3", Kind: "car", Type: "Sedan_02", Covered: admin.Flag(true)},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/c1.2.3/panel")
	require.Contains(t, body, "The cover holds a Sedan_02. Uncover it to repair, unlock or move it.", "panel: %s", body)
	require.Contains(t, body, `hx-post="/b/main/i/alpha/vehicles/c1.2.3/uncover"`, "panel: %s", body)
	require.Contains(t, body, "title=\"Take the cover off; the vehicle gets a new id\"", "panel: %s", body)
	for _, no := range []string{"Flip upright", "/repair", "/flip", "/delete"} {
		require.NotContains(t, body, no, "the panel of a covered vehicle offers %s", no)
	}
}

// A live vehicle with a lock and a key shows the Key group: the state line and, for those who may delete
// vehicles, the two arms. The arm boxes name the owner and say what happens.
func TestVehiclePanelKeyGroupForALockedKeyedCar(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "n1.2", Kind: "car", Type: "CivilianSedan", Owner: "Bob", Locked: admin.Flag(true), Keyed: admin.Flag(true)},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/n1.2/panel")
	for _, want := range []string{
		`class="gname">Key`,
		"Locked, key paired",
		"Unlock…",
		"Unregister key…",
		"Anyone can open and drive this CivilianSedan of Bob. The key still locks it again.",
		"The key of Bob no longer opens this CivilianSedan, and the lock goes. This cannot be undone.",
		`hx-post="/b/main/i/alpha/vehicles/n1.2/unlock"`,
		`hx-post="/b/main/i/alpha/vehicles/n1.2/unregister-key"`,
		"Unlock now",
		"Keep locked",
		"Unregister key now",
		"Keep the key",
	} {
		require.Contains(t, body, want, "panel: %s", body)
	}
	// The arms send without a browser dialog: the arm box is the confirmation.
	require.Contains(t, body, `<button class="danger" hx-post="/b/main/i/alpha/vehicles/n1.2/unlock" hx-target="#panel-flash">Unlock now</button>`)
	require.Contains(t, body, `<button class="danger" hx-post="/b/main/i/alpha/vehicles/n1.2/unregister-key" hx-target="#panel-flash">Unregister key now</button>`)
}

// A vehicle without the lock but with a key: the state says "Unlocked, key paired" and only the
// unregister arm is offered.
func TestVehiclePanelKeyGroupForAnUnlockedCar(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "n1.2", Kind: "car", Type: "CivilianSedan", Owner: "Bob", Keyed: admin.Flag(true)},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/n1.2/panel")
	require.Contains(t, body, "Unlocked, key paired", "panel: %s", body)
	require.Contains(t, body, "Unregister key…", "panel: %s", body)
	require.NotContains(t, body, "Unlock…", "an unlocked vehicle is not unlocked again: %s", body)
	require.NotContains(t, body, "/unlock\"", "panel: %s", body)
}

// A vehicle with an owner but no lock and no key: the state line says so and no arm is offered.
func TestVehiclePanelKeyGroupWithoutALockOrKey(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "n1.2", Kind: "car", Type: "CivilianSedan", Owner: "Bob"},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/n1.2/panel")
	require.Contains(t, body, "Unlocked, no key", "panel: %s", body)
	require.NotContains(t, body, "<details", "no arm: %s", body)
}

// An older mod without the vehicle_keys feature: no Key group and no Uncover, even when the vehicle
// carries the lock data.
func TestVehiclePanelWithoutTheKeysFeature(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Vehicles: []admin.Vehicle{
		{ID: "n1.2", Kind: "car", Type: "CivilianSedan", Owner: "Bob", Locked: admin.Flag(true), Keyed: admin.Flag(true), Covered: admin.Flag(true)},
	}})
	_, body, _ := e.get("/b/main/i/alpha/vehicles/n1.2/panel")
	require.NotContains(t, body, `class="gname">Key`, "no Key group: %s", body)
	require.NotContains(t, body, "/uncover", "no Uncover: %s", body)
	require.NotContains(t, body, "key paired", "no state line: %s", body)
}

// A role that can repair but not delete vehicles: the Key group shows the state, but offers no arm.
func TestVehicleKeyArmsNeedTheDeletePermission(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	var out strings.Builder
	require.NoError(t, e.srv.tmpl.ExecuteTemplate(&out, "vpanel", vpanelView{
		Backend: "main", Instance: "alpha", Keys: true,
		Vehicle: admin.Vehicle{ID: "n1.2", Kind: "car", Type: "CivilianSedan", Owner: "Bob", Locked: admin.Flag(true), Keyed: admin.Flag(true)},
		Can:     can{Repair: true},
	}))
	body := out.String()
	require.Contains(t, body, "Locked, key paired", "panel: %s", body)
	require.NotContains(t, body, "Unlock…", "panel: %s", body)
	require.NotContains(t, body, "Unregister key…", "panel: %s", body)
	require.NotContains(t, body, "/unlock", "panel: %s", body)
	require.NotContains(t, body, "/unregister-key", "panel: %s", body)
}

// The three new routes reach the mod as vehicle_uncover, vehicle_unlock and vehicle_unregister_key with
// the id of the vehicle from the path.
func TestVehicleKeyActionsReachTheMod(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}})
	defer e.answerCommands(true, "")()
	// The three routes and the kind each must reach the mod as.
	for path := range map[string]string{
		"/b/main/i/alpha/vehicles/n1.2/uncover":        admin.KindVehicleUncover,
		"/b/main/i/alpha/vehicles/n1.2/unlock":         admin.KindVehicleUnlock,
		"/b/main/i/alpha/vehicles/n1.2/unregister-key": admin.KindVehicleUnregisterKey,
	} {
		code, body := e.post(path, nil, nil)
		require.Equal(t, 200, code, "%s: %s", path, body)
		require.Contains(t, body, "flash ok", path)
	}
	cmds := e.commands()
	require.Len(t, cmds, 3, "one command per route: %+v", cmds)
	kinds := map[string]bool{}
	for _, c := range cmds {
		kinds[c.Kind] = true
		require.Equal(t, "n1.2", c.Vehicle, "the command carries the vehicle id: %+v", c)
	}
	for _, kind := range []string{admin.KindVehicleUncover, admin.KindVehicleUnlock, admin.KindVehicleUnregisterKey} {
		require.True(t, kinds[kind], "no %s command reached the mod", kind)
	}
}

// Uncover answers with the new id of the vehicle; the flash shows it, so the admin knows what to look for.
func TestVehicleUncoverShowsTheNewID(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}})
	defer e.answerCommands(true, "uncovered as n9.9")()
	code, body := e.post("/b/main/i/alpha/vehicles/c1.2.3/uncover", nil, nil)
	require.Equal(t, 200, code, body)
	require.Contains(t, body, "flash ok", body)
	require.Contains(t, body, "uncovered as n9.9", "the flash names the new id: %s", body)
}

func TestVehiclesMapLinkForStoredVehicles(t *testing.T) {
	query := func(v admin.Vehicle) url.Values {
		u, err := url.Parse(mapLink("main", "alpha", v))
		require.NoError(t, err)
		return u.Query()
	}
	got := query(admin.Vehicle{ID: "g1.2.3.4", Type: "ExpansionOlga", Stored: true,
		StoredBy: "F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE=", StoredBySteamID: "76561198000000001", StoredByName: "alice"})
	require.Equal(t, "g1.2.3.4", got.Get("sv"), "the map needs sv to draw the one stored vehicle")
	require.Equal(t, "ExpansionOlga (stored by alice)", got.Get("label"))
	// Without a known player the label falls back to the GUID.
	got = query(admin.Vehicle{ID: "g2.2.2.2", Type: "ExpansionOlga", Stored: true, StoredBy: "F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE="})
	require.Equal(t, "ExpansionOlga (stored by F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE=)", got.Get("label"))
	// A garage of a territory has no player to name.
	got = query(admin.Vehicle{ID: "g9.9.9.9", Type: "ExpansionOlga", Stored: true, TerritoryID: 3})
	require.Equal(t, "ExpansionOlga", got.Get("label"))
	require.Equal(t, "g9.9.9.9", got.Get("sv"))
	// A vehicle in the world is not a stored one.
	got = query(admin.Vehicle{ID: "1.2.3.4", Type: "Sedan_02"})
	require.Empty(t, got.Get("sv"))
	require.Equal(t, "Sedan_02", got.Get("label"))
}
