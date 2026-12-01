// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

var cleanupNow = time.Unix(1_800_000_000, 0).UTC()

func daysAgo(d int) time.Time { return cleanupNow.Add(-time.Duration(d) * 24 * time.Hour) }

// cleanupEnv has a mod with five vehicles: old (driven 40 d ago), recent (10 d), never (never driven,
// first seen 41 d ago), crewed (40 d, occupant) and covered (40 d, Expansion cover).
func cleanupEnv(t *testing.T, features ...string) *env {
	t.Helper()
	e := newEnv(t)
	e.srv.now = func() time.Time { return cleanupNow }
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.8.0", World: "chernarusplus", Features: features,
		Vehicles: []admin.Vehicle{
			{ID: "old", Type: "Sedan_02"}, {ID: "recent", Type: "Sedan_02"}, {ID: "never", Type: "Sedan_02"},
			{ID: "crewed", Type: "Sedan_02", Occupants: []string{"alice"}}, {ID: "covered", Type: "Sedan_02", Covered: true},
		}})
	e.srv.Vehicles = fakeRecords{recs: map[string]moderation.VehicleRecord{
		"old":     {ID: "old", Driver: "76561198000000001", DriverName: "alice", DrivenAt: daysAgo(40), FirstSeen: daysAgo(90)},
		"recent":  {ID: "recent", Driver: "76561198000000001", DriverName: "alice", DrivenAt: daysAgo(10), FirstSeen: daysAgo(90)},
		"never":   {ID: "never", FirstSeen: daysAgo(41)},
		"crewed":  {ID: "crewed", FirstSeen: daysAgo(40)},
		"covered": {ID: "covered", FirstSeen: daysAgo(40)},
	}}
	return e
}

// modDeletes answers the vehicle_delete commands of alpha like the mod: refuse maps a vehicle id to the reason
// the mod refuses it with, silent ones get no answer, all others are deleted.
func modDeletes(e *env, refuse map[string]string, silent ...string) {
	ctx, cancel := context.WithCancel(e.t.Context())
	e.t.Cleanup(cancel)
	go func() {
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			var res []admin.Result
			for _, c := range e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands {
				if slices.Contains(silent, c.Vehicle) {
					continue
				}
				reason := refuse[c.Vehicle]
				res = append(res, admin.Result{ID: c.ID, OK: reason == "", Message: reason})
			}
			if len(res) > 0 {
				e.alpha.Sync(admin.SyncRequest{Proto: 1, Results: res})
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}

func ids(vs []admin.Vehicle) []string {
	out := []string{}
	for _, v := range vs {
		out = append(out, v.ID)
	}
	return out
}

func TestUnusedListsOnlyOldEmptyVehicles(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30", e.token(RoleOperator, nil, false), "")
	require.Equal(t, 200, c, "%s", b)
	var got UnusedVehicles
	require.NoError(t, json.Unmarshal(b, &got))
	require.Equal(t, 30, got.Days)
	require.Equal(t, []string{"never", "old"}, ids(got.Vehicles)) // oldest use first: never (41 d), old (40 d)
	require.NotNil(t, got.Since)
	require.True(t, got.Since.Equal(daysAgo(90)))
}

func TestUnusedRefusesBadDays(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	for _, q := range []string{"", "?days=0", "?days=3651", "?days=abc"} {
		c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused"+q, e.token(RoleOperator, nil, false), "")
		require.Equal(t, 400, c, "%q", q)
		require.Contains(t, string(b), "days must be a whole number from 1 to 3650")
	}
}

func TestUnusedRefusesAnOldMod(t *testing.T) {
	e := cleanupEnv(t)
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30", op, "")
	require.Equal(t, 409, c)
	require.Contains(t, string(b), "the dzo-admin mod of this instance does not report drivers; update it to 0.8.0")
	c, b = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"ids":["old"]}`)
	require.Equal(t, 409, c)
	require.Contains(t, string(b), "does not report drivers")
	require.Empty(t, e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands)
}

func TestCleanupDeletesAndSkips(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	modDeletes(e, nil)
	// crewed: boarded since the preview; recent: driven since; ghost: gone.
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", e.token(RoleOperator, nil, false),
		`{"days":30,"ids":["old","crewed","recent","ghost","covered"]}`)
	require.Equal(t, 200, c, "%s", b)
	var got CleanupResult
	require.NoError(t, json.Unmarshal(b, &got))
	require.Equal(t, []string{"old"}, got.Deleted)
	reasons := map[string]string{}
	for _, s := range got.Skipped {
		reasons[s.ID] = s.Reason
	}
	require.Equal(t, map[string]string{
		"crewed": "crew inside", "recent": "used since the preview", "ghost": "not on the map", "covered": "covered by Expansion",
	}, reasons)
}

func TestCleanupSendsOnlyUnforcedDeletes(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	e.srv.cleanupWait = 50 * time.Millisecond
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", e.token(RoleOperator, nil, false),
		`{"days":30,"ids":["old","crewed"]}`)
	require.Equal(t, 200, c, "%s", b)
	cmds := e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands
	require.Len(t, cmds, 1)
	require.Equal(t, admin.KindVehicleDelete, cmds[0].Kind)
	require.Equal(t, "old", cmds[0].Vehicle)
	require.False(t, cmds[0].Force)
}

func TestCleanupReportsTheModsAnswer(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	e.srv.cleanupWait = 300 * time.Millisecond
	modDeletes(e, map[string]string{"never": "vehicle is in use"}, "silent")
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{{ID: "old", Type: "Sedan_02"}, {ID: "never", Type: "Sedan_02"}, {ID: "silent", Type: "Sedan_02"}}})
	e.srv.Vehicles = fakeRecords{recs: map[string]moderation.VehicleRecord{
		"old": {ID: "old", DrivenAt: daysAgo(40), FirstSeen: daysAgo(90)}, "never": {ID: "never", FirstSeen: daysAgo(41)},
		"silent": {ID: "silent", FirstSeen: daysAgo(41)},
	}}
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", e.token(RoleOperator, nil, false),
		`{"days":30,"ids":["old","never","silent"]}`)
	require.Equal(t, 200, c, "%s", b)
	var got CleanupResult
	require.NoError(t, json.Unmarshal(b, &got))
	require.Equal(t, []string{"old"}, got.Deleted)
	require.Equal(t, []CleanupSkipped{{ID: "never", Reason: "vehicle is in use"}}, got.Skipped)
	require.Len(t, got.Pending, 1, "a vehicle without an answer is neither deleted nor skipped")
	require.Equal(t, "silent", got.Pending[0].ID)
	require.NotEmpty(t, got.Pending[0].Command)
	_, done, err := e.alpha.Result(got.Pending[0].Command)
	require.NoError(t, err, "the command can still be looked up")
	require.False(t, done)
	entries, err := e.srv.Audit.Tail("alpha", 10)
	require.NoError(t, err)
	require.Len(t, entries, 3)
	by := map[string]admin.AuditEntry{}
	for _, en := range entries {
		by[en.Target] = en
	}
	require.True(t, by["old"].OK)
	require.Equal(t, "cleanup: not driven for 30 days", by["old"].Detail)
	require.False(t, by["never"].OK)
	require.Equal(t, "vehicle is in use", by["never"].Result)
	require.Equal(t, "cleanup: not driven for 30 days", by["never"].Detail)
	require.False(t, by["silent"].OK)
	require.Equal(t, "no answer yet, the mod may still delete it (command "+got.Pending[0].Command+")", by["silent"].Result)
}

func TestCleanupRateLimitIsAudited(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	e.srv.actions = admin.NewLimiter(1, time.Minute)
	e.srv.cleanupWait = 50 * time.Millisecond
	op := e.token(RoleOperator, nil, false)
	c, _ := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"ids":["old"]}`)
	require.Equal(t, 200, c)
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"ids":["old","never"]}`)
	require.Equal(t, 429, c, "%s", b)
	entries, err := e.srv.Audit.Tail("alpha", 10)
	require.NoError(t, err)
	last := entries[len(entries)-1]
	if entries[0].Result == "rate limit reached, try again in a minute" {
		last = entries[0]
	}
	require.Equal(t, "vehicle_delete", last.Action)
	require.False(t, last.OK)
	require.Equal(t, "rate limit reached, try again in a minute", last.Result)
	require.Equal(t, "cleanup: not driven for 30 days", last.Detail)
}

func TestCleanupFailedRecordsReadIs500(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	e.srv.Vehicles = fakeRecords{err: errors.New("db down")}
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", e.token(RoleOperator, nil, false), `{"days":30,"ids":["old"]}`)
	require.Equal(t, 500, c, "%s", b)
	require.Contains(t, string(b), "the vehicle records could not be read")
}

func TestCleanupAudit(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	modDeletes(e, nil)
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", e.token(RoleOperator, nil, false),
		`{"days":30,"ids":["old","crewed"]}`)
	require.Equal(t, 200, c, "%s", b)
	entries, err := e.srv.Audit.Tail("alpha", 10)
	require.NoError(t, err)
	require.Len(t, entries, 2)
	byTarget := map[string]admin.AuditEntry{entries[0].Target: entries[0], entries[1].Target: entries[1]}
	old := byTarget["old"]
	require.Equal(t, "vehicle_delete", old.Action)
	require.Equal(t, "cleanup: not driven for 30 days", old.Detail)
	require.True(t, old.OK)
	crewed := byTarget["crewed"]
	require.Equal(t, "vehicle_delete", crewed.Action)
	require.False(t, crewed.OK)
	require.Equal(t, "crew inside", crewed.Result)
}

func TestCleanupLimits(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	op := e.token(RoleOperator, nil, false)
	many := make([]string, 501)
	for i := range many {
		many[i] = fmt.Sprintf("v%d", i)
	}
	body, _ := json.Marshal(CleanupRequest{Days: 30, IDs: many})
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, string(body))
	require.Equal(t, 400, c)
	require.Contains(t, string(b), "at most 500 vehicles per cleanup")
	c, _ = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"ids":[]}`)
	require.Equal(t, 400, c)
	c, b = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":0,"ids":["old"]}`)
	require.Equal(t, 400, c)
	require.Contains(t, string(b), "days must be a whole number from 1 to 3650")
	viewer := e.token(RoleViewer, nil, false)
	c, _ = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", viewer, `{"days":30,"ids":["old"]}`)
	require.Equal(t, 403, c)
	c, _ = e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30", viewer, "")
	require.Equal(t, 403, c)
}

func TestCleanupOfflineMod(t *testing.T) {
	e := newEnv(t)
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"ids":["old"]}`)
	require.Equal(t, 503, c, "%s", b)
	c, _ = e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30", op, "")
	require.Equal(t, 503, c)
}

// ownerEnv is a cleanup with two old vehicles: "mine" has an Expansion key-chain owner, "free" has none.
func ownerEnv(t *testing.T) *env {
	t.Helper()
	e := cleanupEnv(t, admin.FeatureDriver)
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "mine", Type: "Sedan_02", Owner: "Bob"},
		{ID: "free", Type: "Sedan_02"},
	}})
	e.srv.Vehicles = fakeRecords{recs: map[string]moderation.VehicleRecord{
		"mine": {ID: "mine", DrivenAt: daysAgo(40), FirstSeen: daysAgo(90)},
		"free": {ID: "free", FirstSeen: daysAgo(41)},
	}}
	return e
}

func TestUnusedOwnerFilter(t *testing.T) {
	e := ownerEnv(t)
	op := e.token(RoleOperator, nil, false)
	for _, tc := range []struct {
		query, owner string
		want         []string
	}{
		{"", "all", []string{"free", "mine"}},
		{"&owner=all", "all", []string{"free", "mine"}},
		{"&owner=owned", "owned", []string{"mine"}},
		{"&owner=unowned", "unowned", []string{"free"}},
	} {
		c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30"+tc.query, op, "")
		require.Equal(t, 200, c, "%q: %s", tc.query, b)
		var got UnusedVehicles
		require.NoError(t, json.Unmarshal(b, &got))
		require.Equal(t, tc.owner, got.Owner, "%q", tc.query)
		require.Equal(t, tc.want, ids(got.Vehicles), "%q", tc.query)
	}
}

func TestUnusedBadOwner(t *testing.T) {
	e := ownerEnv(t)
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30&owner=x", op, "")
	require.Equal(t, 400, c, "%s", b)
	require.Contains(t, string(b), "owner must be all, owned or unowned")
	c, b = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"owner":"x","ids":["mine"]}`)
	require.Equal(t, 400, c, "%s", b)
	require.Contains(t, string(b), "owner must be all, owned or unowned")
	require.Empty(t, e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands)
}

func TestCleanupSkipsOwnerChange(t *testing.T) {
	e := ownerEnv(t)
	e.srv.cleanupWait = 50 * time.Millisecond
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=30&owner=unowned", op, "")
	require.Equal(t, 200, c, "%s", b)
	// Between the preview and the confirm, the vehicle gets an owner.
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "mine", Type: "Sedan_02", Owner: "Bob"},
		{ID: "free", Type: "Sedan_02", Owner: "Bob"},
	}})
	c, b = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":30,"owner":"unowned","ids":["free"]}`)
	require.Equal(t, 200, c, "%s", b)
	var got CleanupResult
	require.NoError(t, json.Unmarshal(b, &got))
	require.Empty(t, got.Deleted)
	require.Equal(t, []CleanupSkipped{{ID: "free", Reason: "owner changed"}}, got.Skipped)
	require.Empty(t, e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands)
}

func TestUnusedOf(t *testing.T) {
	first := daysAgo(40)
	vs := []admin.Vehicle{{ID: "nofirst"}, {ID: "a", FirstSeen: &first}}
	require.Equal(t, []string{"a"}, ids(unusedOf(vs, 30, cleanupNow)))
	require.Empty(t, unusedOf(vs, 40, cleanupNow), "exactly 40 days is not more than 40")
}

func TestUnusedVehiclesSkipsStored(t *testing.T) {
	first := daysAgo(365)
	vs := []admin.Vehicle{
		{ID: "garage", FirstSeen: &first, Stored: true},
		{ID: "live", FirstSeen: &first},
	}
	require.Equal(t, []string{"live"}, ids(unusedOf(vs, 30, cleanupNow)),
		"only the stored flag matters: both vehicles are equally old")
}

func TestCleanupSkipsStoredVehicles(t *testing.T) {
	e := cleanupEnv(t, admin.FeatureDriver)
	e.srv.cleanupWait = 50 * time.Millisecond
	e.alpha.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{{ID: "garage", Type: "Sedan_02", Stored: true}}})
	e.srv.Vehicles = fakeRecords{recs: map[string]moderation.VehicleRecord{
		"garage": {ID: "garage", FirstSeen: daysAgo(365)},
	}}
	op := e.token(RoleOperator, nil, false)
	c, b := e.do("GET", "/api/v1/instances/alpha/vehicles/unused?days=1", op, "")
	require.Equal(t, 200, c, "%s", b)
	var unused UnusedVehicles
	require.NoError(t, json.Unmarshal(b, &unused))
	require.Empty(t, ids(unused.Vehicles), "a stored vehicle is not in the world, so it is never unused")
	c, b = e.do("POST", "/api/v1/instances/alpha/vehicles/cleanup", op, `{"days":1,"ids":["garage"]}`)
	require.Equal(t, 200, c, "%s", b)
	var got CleanupResult
	require.NoError(t, json.Unmarshal(b, &got))
	require.Empty(t, got.Deleted)
	require.Equal(t, []CleanupSkipped{{ID: "garage", Reason: "stored in the Expansion garage"}}, got.Skipped)
	require.Empty(t, e.alpha.Sync(admin.SyncRequest{Proto: 1}).Commands, "nothing may be enqueued for a stored vehicle")
}
