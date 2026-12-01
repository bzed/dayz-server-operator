// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package moderation

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func work(t *testing.T, s *Store, inst string, w StructureWork, now time.Time) {
	t.Helper()
	require.NoError(t, s.RecordStructureWork(t.Context(), inst, w, now))
}

func syncS(t *testing.T, s *Store, inst string, now time.Time, seen ...StructureSeen) {
	t.Helper()
	if seen == nil {
		seen = []StructureSeen{}
	}
	require.NoError(t, s.SyncStructures(t.Context(), inst, seen, now))
}

func structRecords(t *testing.T, s *Store, inst string) map[string]StructureRecord {
	t.Helper()
	m, err := s.StructureRecords(t.Context(), inst)
	require.NoError(t, err)
	return m
}

// structIDs returns every structure id of an instance, hidden ones included, sorted.
func structIDs(t *testing.T, s *Store, inst string) []string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT structure_id FROM structures WHERE instance = ? ORDER BY structure_id`, inst)
	require.NoError(t, err)
	var ids []string
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Close())
	return ids
}

func TestRecordStructureWorkBuildSetsBuiltOnce(t *testing.T) {
	s, _ := newStore(t)
	t1 := t0.Add(time.Hour)
	work(t, s, "a", StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: "Ann", X: 1, Z: 2}, t0)
	work(t, s, "a", StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build", SteamID: steamB, Name: "Bo", X: 1, Z: 2}, t1)
	r := structRecords(t, s, "a")["f1.2.3.4"]
	require.Equal(t, "TerritoryFlag", r.Type)
	require.Equal(t, steamA, r.BuiltBy)
	require.Equal(t, "Ann", r.BuiltName)
	require.True(t, r.BuiltAt.Equal(t0))
	require.Equal(t, steamB, r.WorkBy)
	require.Equal(t, "Bo", r.WorkName)
	require.True(t, r.WorkAt.Equal(t1))
	require.Equal(t, "build", r.WorkKind)
}

func TestRecordStructureWorkRepairKeepsBuilt(t *testing.T) {
	s, _ := newStore(t)
	work(t, s, "a", StructureWork{ID: "r1.2.3.4", Type: "Land_House_1W01", Kind: "repair", SteamID: steamA, Name: "Ann"}, t0)
	r := structRecords(t, s, "a")["r1.2.3.4"]
	require.True(t, r.BuiltAt.IsZero())
	require.Empty(t, r.BuiltBy)
	require.Empty(t, r.BuiltName)
	require.Equal(t, steamA, r.WorkBy)
	require.Equal(t, "repair", r.WorkKind)
	require.True(t, r.WorkAt.Equal(t0))
	// A build after the repair fills the first build and stays the last work too.
	work(t, s, "a", StructureWork{ID: "r1.2.3.4", Type: "Land_House_1W01", Kind: "build", SteamID: steamB, Name: "Bo"}, t0.Add(time.Hour))
	r = structRecords(t, s, "a")["r1.2.3.4"]
	require.Equal(t, steamB, r.BuiltBy)
	require.True(t, r.BuiltAt.Equal(t0.Add(time.Hour)))
	require.Equal(t, "build", r.WorkKind)
}

func TestRecordStructureWorkRejects(t *testing.T) {
	s, _ := newStore(t)
	for _, w := range []StructureWork{
		{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build", SteamID: "nope", Name: "Ann"},
		{ID: "", Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: "Ann"},
		{ID: strings.Repeat("x", 65), Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: "Ann"},
		{ID: "f5.6.7.8", Type: "TerritoryFlag", Kind: "dismantle", SteamID: steamA, Name: "Ann"},
		{ID: "f5.6.7.9", Type: "TerritoryFlag", Kind: "", SteamID: steamA, Name: "Ann"},
	} {
		work(t, s, "a", w, t0)
	}
	require.Empty(t, structRecords(t, s, "a"))
	// A name from the game is untrusted and clipped, never refused.
	work(t, s, "a", StructureWork{ID: "f9.9.9.9", Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: strings.Repeat("n", 200)}, t0)
	require.Equal(t, clip(strings.Repeat("n", 200), maxName), structRecords(t, s, "a")["f9.9.9.9"].BuiltName)
	require.Len(t, structIDs(t, s, "a"), 1)
}

func TestSyncStructuresHidesAndForgets(t *testing.T) {
	s, _ := newStore(t)
	work(t, s, "a", StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: "Ann"}, t0)
	syncS(t, s, "a", t0, StructureSeen{ID: "f1.2.3.4", Type: "TerritoryFlag"})
	require.Contains(t, structRecords(t, s, "a"), "f1.2.3.4")
	// The marker is gone: the record is hidden, not deleted.
	syncS(t, s, "a", t0.Add(time.Hour))
	require.NotContains(t, structRecords(t, s, "a"), "f1.2.3.4")
	// The marker is back before the forget time: the record is visible again.
	syncS(t, s, "a", t0.Add(2*time.Hour), StructureSeen{ID: "f1.2.3.4", Type: "TerritoryFlag"})
	require.Contains(t, structRecords(t, s, "a"), "f1.2.3.4")
	// Gone again, then past the cutoff: forgotten.
	syncS(t, s, "a", t0.Add(3*time.Hour))
	n, err := s.ForgetStructures(t.Context(), "a", t0.Add(4*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Empty(t, structRecords(t, s, "a"))
	require.Empty(t, structIDs(t, s, "a"))
	// A row hidden at the cutoff is not forgotten yet: the cutoff is exclusive.
	work(t, s, "a", StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: "Ann"}, t0.Add(5*time.Hour))
	syncS(t, s, "a", t0.Add(5*time.Hour))
	n, err = s.ForgetStructures(t.Context(), "a", t0.Add(5*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 0, n)
	require.Len(t, structIDs(t, s, "a"), 1)
}

func TestSyncStructuresRekeysByPosition(t *testing.T) {
	s, _ := newStore(t)
	work(t, s, "a", StructureWork{ID: "fTerritoryFlag@100,200", Type: "TerritoryFlag", Kind: "build",
		SteamID: steamA, Name: "Ann", X: 100, Z: 200}, t0)
	syncS(t, s, "a", t0.Add(time.Hour), StructureSeen{ID: "f1.2.3.4", Type: "TerritoryFlag", X: 101, Z: 200.5})
	m := structRecords(t, s, "a")
	require.NotContains(t, m, "fTerritoryFlag@100,200")
	r := m["f1.2.3.4"]
	require.Equal(t, steamA, r.BuiltBy)
	require.Equal(t, "Ann", r.BuiltName)
	require.True(t, r.BuiltAt.Equal(t0))
	require.Equal(t, "TerritoryFlag", r.Type)
	require.Equal(t, []string{"f1.2.3.4"}, structIDs(t, s, "a"))
}

func TestSyncStructuresRekeyNeedsFreeNearMarker(t *testing.T) {
	newFlag := func(t *testing.T) *Store {
		t.Helper()
		s, _ := newStore(t)
		work(t, s, "a", StructureWork{ID: "fTerritoryFlag@0,0", Type: "TerritoryFlag", Kind: "build",
			SteamID: steamA, Name: "Ann", X: 0, Z: 0}, t0)
		return s
	}

	t.Run("too far", func(t *testing.T) {
		s := newFlag(t)
		syncS(t, s, "a", t0.Add(time.Hour), StructureSeen{ID: "f1.2.3.4", Type: "TerritoryFlag", X: 2.5, Z: 0})
		require.Empty(t, structRecords(t, s, "a"))
		require.Equal(t, []string{"fTerritoryFlag@0,0"}, structIDs(t, s, "a"))
	})
	t.Run("other type", func(t *testing.T) {
		s := newFlag(t)
		syncS(t, s, "a", t0.Add(time.Hour), StructureSeen{ID: "f1.2.3.4", Type: "Land_House_1W01", X: 0.5, Z: 0})
		require.Empty(t, structRecords(t, s, "a"))
		require.Equal(t, []string{"fTerritoryFlag@0,0"}, structIDs(t, s, "a"))
	})
	t.Run("empty marker id", func(t *testing.T) {
		s := newFlag(t)
		syncS(t, s, "a", t0.Add(time.Hour), StructureSeen{Type: "TerritoryFlag", X: 0.5, Z: 0})
		require.Empty(t, structRecords(t, s, "a"))
		require.Equal(t, []string{"fTerritoryFlag@0,0"}, structIDs(t, s, "a"),
			"a marker without an id is no key")
	})
	t.Run("marker has its own row", func(t *testing.T) {
		s := newFlag(t)
		work(t, s, "a", StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build",
			SteamID: steamB, Name: "Bo", X: 0.5, Z: 0}, t0)
		syncS(t, s, "a", t0.Add(time.Hour), StructureSeen{ID: "f1.2.3.4", Type: "TerritoryFlag", X: 0.5, Z: 0})
		m := structRecords(t, s, "a")
		require.Len(t, m, 1)
		require.Equal(t, steamB, m["f1.2.3.4"].BuiltBy)
		require.Equal(t, []string{"f1.2.3.4", "fTerritoryFlag@0,0"}, structIDs(t, s, "a"),
			"the old row stays, hidden")
	})
}

func TestSyncStructuresRekeyUsesAMarkerOnce(t *testing.T) {
	s, _ := newStore(t)
	work(t, s, "a", StructureWork{ID: "fleft@0,0", Type: "TerritoryFlag", Kind: "build",
		SteamID: steamA, Name: "Ann", X: 0, Z: 0}, t0)
	work(t, s, "a", StructureWork{ID: "fright@1,0", Type: "TerritoryFlag", Kind: "build",
		SteamID: steamB, Name: "Bo", X: 1, Z: 0}, t0)
	// One marker, two hidden rows in reach: the nearer row takes it, the other one stays hidden.
	syncS(t, s, "a", t0.Add(time.Hour), StructureSeen{ID: "f1.2.3.4", Type: "TerritoryFlag", X: 1.2, Z: 0})
	m := structRecords(t, s, "a")
	require.Len(t, m, 1)
	require.Equal(t, steamB, m["f1.2.3.4"].BuiltBy)
	require.Equal(t, []string{"f1.2.3.4", "fleft@0,0"}, structIDs(t, s, "a"))
}

func TestForgetRemovedInstancesCoversStructures(t *testing.T) {
	s, _ := newStore(t)
	work(t, s, "kept", StructureWork{ID: "f1.2.3.4", Type: "TerritoryFlag", Kind: "build", SteamID: steamA, Name: "Ann"}, t0)
	work(t, s, "gone", StructureWork{ID: "f5.6.7.8", Type: "TerritoryFlag", Kind: "build", SteamID: steamB, Name: "Bo"}, t0)
	count := func() int { return len(structIDs(t, s, "gone")) + len(structIDs(t, s, "kept")) }
	n, err := s.ForgetRemovedInstances(t.Context(), []string{"kept"}, t0, t0.Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Empty(t, structIDs(t, s, "gone"), "the record of the removed instance is forgotten")
	require.Len(t, structRecords(t, s, "kept"), 1, "the active instance keeps its record")
	require.Equal(t, 1, count())
}
