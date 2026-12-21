// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

type fakeRecords struct {
	recs map[string]moderation.VehicleRecord
	err  error
}

func (f fakeRecords) VehicleRecords(context.Context, string) (map[string]moderation.VehicleRecord, error) {
	return f.recs, f.err
}

func syncVehicles(e *env) {
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.1.0", World: "chernarusplus",
		Vehicles: []admin.Vehicle{{ID: "v1", Type: "OffroadHatchback"}, {ID: "v2", Type: "Sedan_02"}}})
}

func TestVehicleListHasTheLastDriver(t *testing.T) {
	e := newEnv(t)
	syncVehicles(e)
	driven := time.Unix(1700000000, 0).UTC()
	first := time.Unix(1690000000, 0).UTC()
	e.srv.Vehicles = fakeRecords{recs: map[string]moderation.VehicleRecord{
		"v1": {ID: "v1", Driver: "76561198000000001", DriverName: "alice", DrivenAt: driven, FirstSeen: first},
		"v2": {ID: "v2", FirstSeen: first},
	}}
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var got []admin.Vehicle
	require.NoError(t, json.Unmarshal(b, &got))
	require.Len(t, got, 2)
	byID := map[string]admin.Vehicle{got[0].ID: got[0], got[1].ID: got[1]}
	v1, v2 := byID["v1"], byID["v2"]
	require.Equal(t, "76561198000000001", v1.LastDriver)
	require.Equal(t, "alice", v1.LastDriverName)
	require.NotNil(t, v1.LastDriven)
	require.True(t, v1.LastDriven.Equal(driven))
	require.NotNil(t, v1.FirstSeen)
	require.True(t, v1.FirstSeen.Equal(first))
	require.Empty(t, v2.LastDriver)
	require.Nil(t, v2.LastDriven)
	require.NotNil(t, v2.FirstSeen)
}

func TestVehicleListWithoutRecords(t *testing.T) {
	e := newEnv(t)
	syncVehicles(e)
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var got []admin.Vehicle
	require.NoError(t, json.Unmarshal(b, &got))
	require.Len(t, got, 2)
	for _, v := range got {
		require.Empty(t, v.LastDriver)
		require.Nil(t, v.LastDriven)
		require.Nil(t, v.FirstSeen)
	}
}

func TestVehicleListRecordError(t *testing.T) {
	e := newEnv(t)
	syncVehicles(e)
	e.srv.Vehicles = fakeRecords{err: errors.New("disk")}
	c, _ := e.do("GET", "/api/v1/instances/alpha/vehicles", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 500, c)
}

// syncGarage plays a mod that reports the garage feature (Expansion virtual garage).
func syncGarage(e *env) {
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.1.0", World: "chernarusplus",
		Features: []string{admin.FeatureGarage}})
}

func TestStoredVehicleRetrieve(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	syncGarage(e)
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/g1.2.3.4/retrieve", op, `{"x":100,"z":200}`)
	var r ActionResult
	require.NoError(t, json.Unmarshal(b, &r), "%d %s", c, b)
	require.Equal(t, 200, c, "%d %s", c, b)
	require.True(t, r.OK, "%d %s", c, b)
	entries, err := e.srv.Audit.Tail("alpha", 100)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	last := entries[len(entries)-1]
	require.Equal(t, "storedvehicle_retrieve", last.Action)
	require.Equal(t, "g1.2.3.4 to 100/200", last.Target)
	require.True(t, last.OK, "audit = %+v", last)
	// The hub refuses a command without a position, as it does for vehicle_move.
	c, b = e.do("POST", "/api/v1/instances/alpha/vehicles/g1.2.3.4/retrieve", op, `{"x":0,"z":0}`)
	require.Equal(t, 400, c, "%d %s", c, b)
	require.Contains(t, string(b), "storedvehicle_retrieve needs a position", "%d %s", c, b)
}

func TestStoredVehicleSpawnMove(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	syncGarage(e)
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/g1.2.3.4/spawnmove", op, `{"x":100,"z":200}`)
	var r ActionResult
	require.NoError(t, json.Unmarshal(b, &r), "%d %s", c, b)
	require.Equal(t, 200, c, "%d %s", c, b)
	require.True(t, r.OK, "%d %s", c, b)
	entries, err := e.srv.Audit.Tail("alpha", 100)
	require.NoError(t, err)
	require.NotEmpty(t, entries)
	last := entries[len(entries)-1]
	require.Equal(t, "storedvehicle_move", last.Action)
	require.Equal(t, "g1.2.3.4 to 100/200", last.Target)
	require.True(t, last.OK, "audit = %+v", last)
}

func TestStoredVehicleActionsNeedGarageFeature(t *testing.T) {
	e := newEnv(t)
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true}) // connected, but no garage feature
	op := e.token(RoleOperator, nil, false)
	for _, path := range []string{
		"/api/v1/instances/alpha/vehicles/g1.2.3.4/retrieve",
		"/api/v1/instances/alpha/vehicles/g1.2.3.4/spawnmove",
	} {
		c, b := e.do("POST", path, op, `{"x":100,"z":200}`)
		require.Equal(t, http.StatusConflict, c, "%s: %s", path, b)
		require.Contains(t, string(b), "the dzo-admin mod of this instance does not report the garage; update it", "%s: %s", path, b)
	}
}

func TestStoredVehicleActionsAreTeleportPerm(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	syncGarage(e)
	view := e.token(RoleViewer, nil, false)
	for _, path := range []string{
		"/api/v1/instances/alpha/vehicles/g1.2.3.4/retrieve",
		"/api/v1/instances/alpha/vehicles/g1.2.3.4/spawnmove",
	} {
		c, _ := e.do("POST", path, view, `{"x":100,"z":200}`)
		require.Equal(t, http.StatusForbidden, c, path)
	}
}

// The three Expansion key actions of a vehicle: uncover, unlock and unregister-key.
func TestVehicleKeyActionsSendTheCommands(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	e.helloFeatures(admin.FeatureVehicleKeys)
	tok := e.token(RoleOperator, nil, false)
	for _, tc := range []struct{ action, kind string }{
		{"uncover", "vehicle_uncover"},
		{"unlock", "vehicle_unlock"},
		{"unregister-key", "vehicle_unregister_key"},
	} {
		path := "/api/v1/instances/alpha/vehicles/n1.2/" + tc.action
		c, b := e.do("POST", path, tok, ``)
		var r ActionResult
		require.NoError(t, json.Unmarshal(b, &r), "%s: %d %s", path, c, b)
		require.Equal(t, 200, c, "%s: %d %s", path, c, b)
		require.True(t, r.OK, "%s: %d %s", path, c, b)
		// The mod got the command of the route's kind, with the id of the path.
		require.Equal(t, "n1.2", e.lastCommand(t, tc.kind).Vehicle, tc.action)
	}
	// The audit holds one entry per route, newest first.
	entries, err := e.srv.Audit.Tail("alpha", 100)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	require.Equal(t, "vehicle_unregister_key", entries[0].Action)
	require.Equal(t, "vehicle_unlock", entries[1].Action)
	require.Equal(t, "vehicle_uncover", entries[2].Action)
	for _, entry := range entries {
		require.Equal(t, "n1.2", entry.Target, "audit = %+v", entry)
		require.True(t, entry.OK, "audit = %+v", entry)
	}
}

func TestVehicleKeyActionsNeedTheFeature(t *testing.T) {
	e := newEnv(t)
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true}) // connected, but no vehicle_keys feature
	tok := e.token(RoleOperator, nil, false)
	for _, action := range []string{"uncover", "unlock", "unregister-key"} {
		path := "/api/v1/instances/alpha/vehicles/n1.2/" + action
		c, b := e.do("POST", path, tok, ``)
		require.Equal(t, http.StatusConflict, c, "%s: %s", path, b)
		require.Contains(t, string(b), "does not report vehicle keys; update it", "%s", b)
	}
	// With the mod offline the routes answer what the garage routes answer.
	off := newEnv(t)
	offTok := off.token(RoleOperator, nil, false)
	cg, _ := off.do("POST", "/api/v1/instances/alpha/vehicles/g1.2.3.4/retrieve", offTok, `{"x":100,"z":200}`)
	require.Equal(t, http.StatusServiceUnavailable, cg, "the garage route offline")
	for _, action := range []string{"uncover", "unlock", "unregister-key"} {
		c, b := off.do("POST", "/api/v1/instances/alpha/vehicles/n1.2/"+action, offTok, ``)
		require.Equal(t, cg, c, "%s: %s", action, b)
	}
}

func TestVehicleKeyActionsPermissions(t *testing.T) {
	e := newEnv(t)
	defer e.modAnswers("")()
	e.helloFeatures(admin.FeatureVehicleKeys)
	// No built-in role has vehicle.repair without vehicle.delete: the test narrows the operator
	// for its own run and puts the permissions back after.
	saved := rolePerms[RoleOperator]
	rolePerms[RoleOperator] = []string{PermView, PermRepair}
	t.Cleanup(func() { rolePerms[RoleOperator] = saved })
	tok := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/n1.2/uncover", tok, ``)
	require.NotEqual(t, http.StatusForbidden, c, "uncover needs only vehicle.repair: %s", b)
	require.Equal(t, 200, c, "%s", b)
	for _, action := range []string{"unlock", "unregister-key"} {
		c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/n1.2/"+action, tok, ``)
		require.Equal(t, http.StatusForbidden, c, "%s: %s", action, b)
	}
}

type fakeModeration struct {
	st *moderation.Store
}

func (f fakeModeration) Store() *moderation.Store { return f.st }

func (f fakeModeration) Changed(context.Context, moderation.Ban, *moderation.Ban) map[string]string {
	return nil
}

func (f fakeModeration) Kick(context.Context, string, string, string) error { return nil }

// The garage reports players as BI GUIDs; the vehicle list resolves them to the players the database
// knows, so the interfaces can show names. A GUID of a player who never connected stays a GUID.
func TestVehicleListResolvesGarageOwners(t *testing.T) {
	e := newEnv(t)
	st, err := moderation.Open(t.Context(), filepath.Join(t.TempDir(), "dzo.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	const alice, bob = "76561198000000001", "76561198000000002"
	require.NoError(t, st.PlayerJoined(t.Context(), "alpha", alice, "alice", time.Unix(1700000000, 0).UTC()))
	known, err := moderation.DeriveBIGUID(alice)
	require.NoError(t, err)
	stranger, err := moderation.DeriveBIGUID(bob)
	require.NoError(t, err)
	e.srv.Moderation = fakeModeration{st: st}
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.1.0", World: "chernarusplus",
		Vehicles: []admin.Vehicle{{ID: "g1.1", Type: "ExpansionOlga", Stored: true, StoredBy: known,
			Owners: []string{known, stranger}}}})
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles", e.token(RoleViewer, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var got []admin.Vehicle
	require.NoError(t, json.Unmarshal(b, &got))
	require.Len(t, got, 1)
	v := got[0]
	require.Equal(t, alice, v.StoredBySteamID)
	require.Equal(t, "alice", v.StoredByName)
	require.Len(t, v.ResolvedOwners, 2)
	require.Equal(t, known, v.ResolvedOwners[0].GUID)
	require.Equal(t, alice, v.ResolvedOwners[0].SteamID)
	require.Equal(t, "alice", v.ResolvedOwners[0].Name)
	require.Equal(t, stranger, v.ResolvedOwners[1].GUID)
	require.Empty(t, v.ResolvedOwners[1].SteamID, "a player who never connected stays a GUID")
	require.Empty(t, v.ResolvedOwners[1].Name)
}

// TestDeleteVehicleIgnoresForce: an older client may still send ?force=1, but the mod is never told to force
// a delete. DayZ 1.30 crashes the server about 19 seconds after it deletes a vehicle with crew inside.
func TestDeleteVehicleIgnoresForce(t *testing.T) {
	e := newEnv(t)
	syncVehicles(e)
	op := e.token(RoleOperator, nil, false)
	c, b := e.do(http.MethodDelete, "/api/v1/instances/alpha/vehicles/v1?force=1&wait=0", op, "")
	require.Equal(t, http.StatusAccepted, c, "%s", b)
	cmds := e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands
	require.Len(t, cmds, 1)
	require.Equal(t, admin.KindVehicleDelete, cmds[0].Kind)
	require.Equal(t, "v1", cmds[0].Vehicle)
	require.False(t, cmds[0].Force, "the mod must never be told to delete a vehicle with crew inside")
}
