// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package moderation

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSeenFactionUpserts(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	t1, t2 := t0, t0.Add(time.Hour)
	require.NoError(t, s.SeenFaction(ctx, "a", steamA, "East", t1))
	got, err := s.Factions(ctx, steamA)
	require.NoError(t, err)
	require.Equal(t, []FactionSeen{{Instance: "a", Faction: "East", SeenAt: t1}}, got)
	require.NoError(t, s.SeenFaction(ctx, "a", steamA, "", t2))
	got, err = s.Factions(ctx, steamA)
	require.NoError(t, err)
	require.Equal(t, []FactionSeen{{Instance: "a", Faction: "", SeenAt: t2}}, got)
}

// TestSeenFactionKeepsTheDateOfAnUnchangedFaction: after a dzo restart the recorder writes every online
// player again; the date stays when the faction did not change, so "since" keeps its meaning.
func TestSeenFactionKeepsTheDateOfAnUnchangedFaction(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.SeenFaction(ctx, "a", steamA, "East", t0))
	require.NoError(t, s.SeenFaction(ctx, "a", steamA, "East", t0.Add(time.Hour)))
	got, err := s.Factions(ctx, steamA)
	require.NoError(t, err)
	require.Equal(t, []FactionSeen{{Instance: "a", Faction: "East", SeenAt: t0}}, got)
}

func TestSeenFactionRefusesBadInput(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.SeenFaction(ctx, "a", "nope", "East", t0))
	got, err := s.Factions(ctx, "nope")
	require.NoError(t, err)
	require.Empty(t, got)
	long := strings.Repeat("x", 200)
	require.NoError(t, s.SeenFaction(ctx, "a", steamA, long, t0))
	got, err = s.Factions(ctx, steamA)
	require.NoError(t, err)
	require.Len(t, got[0].Faction, 64)
}

func TestFactionsRemovedWithOrphanPlayer(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	old := t0.Add(-400 * day)
	require.NoError(t, s.PlayerJoined(ctx, "a", steamA, "orphan", old))
	require.NoError(t, s.PlayerLeft(ctx, "a", steamA, old.Add(time.Minute)))
	require.NoError(t, s.PlayerJoined(ctx, "a", steamB, "recent", t0))
	require.NoError(t, s.PlayerLeft(ctx, "a", steamB, t0.Add(time.Minute)))
	require.NoError(t, s.SeenFaction(ctx, "a", steamA, "East", old))
	require.NoError(t, s.SeenFaction(ctx, "a", steamB, "West", t0))
	_, err := s.PurgeSessions(ctx, t0.Add(-365*day))
	require.NoError(t, err)
	n, err := s.PurgeOrphanPlayers(ctx, t0.Add(-365*day))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	got, err := s.Factions(ctx, steamA)
	require.NoError(t, err)
	require.Empty(t, got)
	got, err = s.Factions(ctx, steamB)
	require.NoError(t, err)
	require.Len(t, got, 1)
}
