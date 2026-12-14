// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package moderation

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJoinLeaveMakesASession(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	p, err := s.Player(ctx, steamA)
	require.NoError(t, err)
	assert.True(t, p.Online)
	assert.Equal(t, guidOf(t, steamA), p.GUID)
	assert.Equal(t, []string{"alpha"}, p.Instances)

	require.NoError(t, s.PlayerLeft(ctx, "alpha", steamA, t0.Add(90*time.Minute)))
	p, err = s.Player(ctx, steamA)
	require.NoError(t, err)
	assert.False(t, p.Online)
	require.Len(t, p.PerInstance, 1)
	assert.Equal(t, 90*time.Minute, p.PerInstance[0].Played)
	assert.Equal(t, 1, p.PerInstance[0].Sessions)
	assert.Equal(t, t0.Add(90*time.Minute), p.LastSeen)
	assert.Equal(t, t0, p.FirstSeen)
	require.Len(t, p.Sessions, 1)
	assert.NotNil(t, p.Sessions[0].End)
}

func TestPlayerUnknownIsNotFound(t *testing.T) {
	s, _ := newStore(t)
	_, err := s.Player(t.Context(), steamA)
	require.ErrorIs(t, err, ErrNotFound)
	require.Error(t, s.PlayerJoined(t.Context(), "alpha", "nope", "x", t0))
}

func TestRenameKeepsBothNames(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.PlayerLeft(ctx, "alpha", steamA, t0.Add(time.Hour)))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "xX_Fritz_Xx", t0.Add(48*time.Hour)))
	p, err := s.Player(ctx, steamA)
	require.NoError(t, err)
	assert.Equal(t, "xX_Fritz_Xx", p.Name)
	require.Len(t, p.Names, 2)
	assert.Equal(t, "xX_Fritz_Xx", p.Names[0].Name, "newest first")
	assert.Equal(t, "Fritz", p.Names[1].Name)
	assert.Equal(t, t0, p.Names[1].FirstSeen)
}

func TestJoinTwiceClosesTheOpenSession(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0.Add(time.Hour)))
	p, err := s.Player(ctx, steamA)
	require.NoError(t, err)
	require.Len(t, p.Sessions, 2)
	open := 0
	for _, x := range p.Sessions {
		if x.End == nil {
			open++
		}
	}
	assert.Equal(t, 1, open, "never two open sessions for the same player and instance")
}

func TestCloseSessionsClosesOnlyThatInstance(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.PlayerJoined(ctx, "beta", steamB, "Bob", t0))
	require.NoError(t, s.CloseSessions(ctx, "alpha", t0.Add(time.Hour)))
	a, _ := s.Player(ctx, steamA)
	b, _ := s.Player(ctx, steamB)
	assert.False(t, a.Online)
	assert.True(t, b.Online)
	assert.Equal(t, t0.Add(time.Hour), a.LastSeen)
}

func TestPlayersSearch(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Kater", t0.Add(time.Hour)))
	require.NoError(t, s.PlayerJoined(ctx, "beta", steamB, "100%_sure", t0.Add(2*time.Hour)))
	search := func(f PlayerFilter) []string {
		got, _, err := s.Players(ctx, f)
		require.NoError(t, err)
		var ids []string
		for _, p := range got {
			ids = append(ids, p.SteamID)
		}
		return ids
	}
	assert.Equal(t, []string{steamB, steamA}, search(PlayerFilter{}), "newest first")
	assert.Equal(t, []string{steamA}, search(PlayerFilter{Query: "kat"}), "current name")
	assert.Equal(t, []string{steamA}, search(PlayerFilter{Query: "fritz"}), "an old name")
	assert.Equal(t, []string{steamB}, search(PlayerFilter{Query: steamB}), "Steam ID")
	assert.Equal(t, []string{steamA}, search(PlayerFilter{Query: guidOf(t, steamA)}), "GUID")
	assert.Equal(t, []string{steamA}, search(PlayerFilter{Query: biOf(t, steamA)}), "BI GUID")
	assert.Equal(t, []string{steamB}, search(PlayerFilter{Query: "100%"}), "% is literal")
	assert.Empty(t, search(PlayerFilter{Query: "%zzz"}))
	assert.Equal(t, []string{steamB}, search(PlayerFilter{Instance: "beta"}))
	_, total, err := s.Players(ctx, PlayerFilter{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, 2, total, "the total ignores the page")
	page, _, _ := s.Players(ctx, PlayerFilter{Limit: 1, Offset: 1})
	require.Len(t, page, 1)
	assert.Equal(t, steamA, page[0].SteamID)
}

// The BI GUID is what the game and DayZ Expansion know players by: it is stored with the player, is
// part of the answers, finds the player in a search and resolves a garage owner to a name.
func TestBIGUID(t *testing.T) {
	s, path := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	want := biOf(t, steamA)

	var got string
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT bi_guid FROM players WHERE steam_id = ?`, steamA).Scan(&got))
	assert.Equal(t, want, got, "the row stores it")

	list, _, err := s.Players(ctx, PlayerFilter{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, want, list[0].BIGUID, "the list carries it")
	rec, err := s.Player(ctx, steamA)
	require.NoError(t, err)
	assert.Equal(t, want, rec.BIGUID, "the record carries it")

	by, err := s.PlayersByBIGUIDs(ctx, []string{want, "not-a-biguid", biOf(t, steamB)})
	require.NoError(t, err)
	p, ok := by[want]
	require.True(t, ok, "the known GUID resolves")
	assert.Equal(t, steamA, p.SteamID)
	assert.Equal(t, "Fritz", p.Name)
	assert.NotEmpty(t, p.BIGUID)
	_, ok = by[biOf(t, steamB)]
	assert.False(t, ok, "a GUID of a player who never connected")
	_, ok = by["not-a-biguid"]
	assert.False(t, ok, "an invalid GUID is not looked up")

	// A row from before the column existed (written by an older dzo) is backfilled on the next open.
	_, err = s.db.ExecContext(ctx, `UPDATE players SET bi_guid = ''`)
	require.NoError(t, err)
	require.NoError(t, s.Close())
	s, err = Open(ctx, path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT bi_guid FROM players WHERE steam_id = ?`, steamA).Scan(&got))
	assert.Equal(t, want, got, "the backfill filled it")
}

func TestPlayersOnlineFilter(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Anna", t0))
	require.NoError(t, s.PlayerJoined(ctx, "beta", steamB, "Bob", t0))
	require.NoError(t, s.PlayerLeft(ctx, "beta", steamB, t0.Add(time.Hour)))
	ids := func(f PlayerFilter) []string {
		got, total, err := s.Players(ctx, f)
		require.NoError(t, err)
		require.Equal(t, len(got), total)
		var out []string
		for _, p := range got {
			out = append(out, p.SteamID)
		}
		return out
	}
	assert.Equal(t, []string{steamA}, ids(PlayerFilter{Online: true}), "Bob left")
	assert.Equal(t, []string{steamA}, ids(PlayerFilter{Online: true, Instance: "alpha"}))
	assert.Empty(t, ids(PlayerFilter{Online: true, Instance: "beta"}), "online on beta, not only seen there")
	assert.Empty(t, ids(PlayerFilter{Online: true, Only: []string{"beta"}}), "a token for beta does not see who is online on alpha")
	assert.Len(t, ids(PlayerFilter{}), 2)
}

// OnlineOn names the instances whose session is still open, newest session first: the instances a
// player is on now, not every instance the player ever played on.
func TestPlayerSummaryOnlineOn(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Anna", t0))
	require.NoError(t, s.PlayerJoined(ctx, "beta", steamA, "Anna", t0.Add(time.Minute)))
	require.NoError(t, s.PlayerLeft(ctx, "beta", steamA, t0.Add(2*time.Minute)))
	require.NoError(t, s.PlayerJoined(ctx, "gamma", steamA, "Anna", t0.Add(3*time.Minute)))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamB, "Bob", t0))
	require.NoError(t, s.PlayerLeft(ctx, "alpha", steamB, t0.Add(time.Minute)))

	list, _, err := s.Players(ctx, PlayerFilter{})
	require.NoError(t, err)
	byID := map[string]PlayerSummary{}
	for _, p := range list {
		byID[p.SteamID] = p
	}
	require.Len(t, byID, 2)
	anna := byID[steamA]
	assert.Equal(t, []string{"gamma", "alpha"}, anna.OnlineOn, "the open sessions, newest first")
	assert.Equal(t, []string{"gamma", "beta", "alpha"}, anna.Instances, "beta ended, so it stays out")
	assert.True(t, anna.Online)
	bob := byID[steamB]
	assert.Nil(t, bob.OnlineOn, "a player who left is on no instance now")
	assert.False(t, bob.Online)

	rec, err := s.Player(ctx, steamA)
	require.NoError(t, err)
	assert.Equal(t, []string{"gamma", "alpha"}, rec.OnlineOn, "the record of one player carries it too")
}

func TestPlayersSort(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "zed", t0))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamB, "Anna", t0.Add(time.Hour)))
	order := func(f PlayerFilter) []string {
		got, _, err := s.Players(ctx, f)
		require.NoError(t, err)
		var ids []string
		for _, p := range got {
			ids = append(ids, p.SteamID)
		}
		return ids
	}
	assert.Equal(t, []string{steamB, steamA}, order(PlayerFilter{Sort: "name"}), "A to Z, regardless of case")
	assert.Equal(t, []string{steamA, steamB}, order(PlayerFilter{Sort: "name", Desc: true}))
	assert.Equal(t, []string{steamA, steamB}, order(PlayerFilter{Sort: "last"}), "oldest first")
	assert.Equal(t, []string{steamB, steamA}, order(PlayerFilter{Sort: "first", Desc: true}))
	for _, k := range []string{"be", "steam", "here"} {
		assert.Len(t, order(PlayerFilter{Sort: k, Desc: true}), 2, k)
	}
	_, _, err := s.Players(ctx, PlayerFilter{Sort: "name; DROP TABLE players"})
	require.ErrorContains(t, err, "unknown sort")
}

func TestPlayersSortLastSeenPutsOnlinePlayersFirst(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Anna", t0))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamB, "Bob", t0.Add(time.Hour)))
	require.NoError(t, s.PlayerLeft(ctx, "alpha", steamB, t0.Add(2*time.Hour)))
	got, _, err := s.Players(ctx, PlayerFilter{Sort: "last", Desc: true})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, steamA, got[0].SteamID, "online now, so newest although the stored date is older")
	got, _, err = s.Players(ctx, PlayerFilter{Sort: "last"})
	require.NoError(t, err)
	assert.Equal(t, steamA, got[1].SteamID, "and last when ascending")
}

func TestFlaggedFilter(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	ids := []string{"76561198000000001", "76561198000000002", "76561198000000003", "76561198000000004"}
	for _, id := range ids {
		require.NoError(t, s.PlayerJoined(ctx, "alpha", id, "p"+id[12:], t0))
	}
	require.NoError(t, s.SaveBEStatus(ctx, guidOf(t, ids[0]), BEStatus{Game: BEDayZ, State: LookupOK, Banned: true, Reason: "Global Ban #1", CheckedAt: t0}))
	require.NoError(t, s.SaveSteamInfo(ctx, ids[1], SteamInfo{State: LookupOK, CheckedAt: t0, VACBanned: true}))
	_, err := s.CreateBan(ctx, "admin", BanInput{SteamID: ids[2], Reason: "cheating", Scope: ScopeGlobal}, t0)
	require.NoError(t, err)
	got, total, err := s.Players(ctx, PlayerFilter{Flagged: true, Now: t0.Add(time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	flags := map[string][3]bool{}
	for _, p := range got {
		flags[p.SteamID] = [3]bool{p.BEBanned, p.SteamBanned, p.HasBan}
	}
	assert.Equal(t, map[string][3]bool{ids[0]: {true, false, false}, ids[1]: {false, true, false}, ids[2]: {false, false, true}}, flags)
}

func TestUnknownKeepsTheKnownAnswer(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	g := guidOf(t, steamA)
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.SaveBEStatus(ctx, g, BEStatus{Game: BEDayZ, State: LookupOK, Banned: true, Reason: "Global Ban #760490", CheckedAt: t0}))
	require.NoError(t, s.SaveBEStatus(ctx, g, BEStatus{Game: BEDayZ, State: LookupUnknown, CheckedAt: t0.Add(time.Hour)}))
	p, err := s.Player(ctx, steamA)
	require.NoError(t, err)
	require.Len(t, p.BE, 1)
	assert.True(t, p.BE[0].Banned, "an unanswered lookup does not clear a ban")
	assert.Equal(t, "Global Ban #760490", p.BE[0].Reason)
	assert.Equal(t, LookupUnknown, p.BE[0].State)
	assert.Equal(t, t0.Add(time.Hour), p.BE[0].CheckedAt)

	d := 5
	require.NoError(t, s.SaveSteamInfo(ctx, steamA, SteamInfo{State: LookupOK, CheckedAt: t0, Persona: "fritz", VACBanned: true, VACBans: &d, FriendIDs: []string{steamB}}))
	require.NoError(t, s.SaveSteamInfo(ctx, steamA, SteamInfo{State: LookupUnknown, CheckedAt: t0.Add(time.Hour)}))
	p, _ = s.Player(ctx, steamA)
	assert.Equal(t, "fritz", p.Steam.Persona)
	assert.True(t, p.SteamBanned)
	assert.Equal(t, LookupUnknown, p.Steam.State)
	assert.Equal(t, t0.Add(time.Hour), p.Steam.CheckedAt)
}

func TestBEStatusOrderAndOverwrite(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	g := guidOf(t, steamA)
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	for _, game := range []BEGame{BEArma2OA, BEDayZ, BEArma3} {
		require.NoError(t, s.SaveBEStatus(ctx, g, BEStatus{Game: game, State: LookupOK, CheckedAt: t0}))
	}
	p, _ := s.Player(ctx, steamA)
	var order []BEGame
	for _, b := range p.BE {
		order = append(order, b.Game)
	}
	assert.Equal(t, []BEGame{BEDayZ, BEArma3, BEArma2OA}, order)
	require.NoError(t, s.SaveBEStatus(ctx, g, BEStatus{Game: BEArma3, State: LookupOK, Banned: true, Reason: "x", CheckedAt: t0.Add(time.Hour)}))
	p, _ = s.Player(ctx, steamA)
	assert.True(t, p.BEBanned)
	assert.Len(t, p.BE, 3)
}

func TestBEReasonIsTruncated(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	long := make([]byte, 1024)
	for i := range long {
		long[i] = 'x'
	}
	require.NoError(t, s.SaveBEStatus(ctx, guidOf(t, steamA), BEStatus{Game: BEDayZ, State: LookupOK, Banned: true, Reason: string(long), CheckedAt: t0}))
	p, _ := s.Player(ctx, steamA)
	assert.Len(t, p.BE[0].Reason, 256)
}

func TestDueLookups(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	fresh, stale, never, old := "76561198000000001", "76561198000000002", "76561198000000003", "76561198000000004"
	for _, id := range []string{fresh, stale, never} {
		require.NoError(t, s.PlayerJoined(ctx, "alpha", id, "p", t0))
	}
	require.NoError(t, s.PlayerJoined(ctx, "alpha", old, "p", t0.Add(-100*24*time.Hour)))
	for _, g := range []BEGame{BEDayZ, BEArma3, BEArma2OA} {
		require.NoError(t, s.SaveBEStatus(ctx, guidOf(t, fresh), BEStatus{Game: g, State: LookupOK, CheckedAt: t0}))
		require.NoError(t, s.SaveBEStatus(ctx, guidOf(t, stale), BEStatus{Game: g, State: LookupOK, CheckedAt: t0.Add(-10 * 24 * time.Hour)}))
	}
	require.NoError(t, s.SaveSteamInfo(ctx, fresh, SteamInfo{State: LookupOK, CheckedAt: t0}))
	require.NoError(t, s.SaveSteamInfo(ctx, stale, SteamInfo{State: LookupOK, CheckedAt: t0.Add(-48 * time.Hour)}))

	be, err := s.DueLookups(ctx, "be", t0.Add(-7*24*time.Hour), t0.Add(-30*24*time.Hour), 10)
	require.NoError(t, err)
	assert.Equal(t, []string{guidOf(t, never), guidOf(t, stale)}, be, "never asked first, then stale; fresh and long-gone players are not due")
	st, err := s.DueLookups(ctx, "steam", t0.Add(-24*time.Hour), t0.Add(-30*24*time.Hour), 10)
	require.NoError(t, err)
	assert.Equal(t, []string{never, stale}, st)
	one, _ := s.DueLookups(ctx, "steam", t0.Add(-24*time.Hour), t0.Add(-30*24*time.Hour), 1)
	assert.Len(t, one, 1, "limit")
	_, err = s.DueLookups(ctx, "x", t0, t0, 1)
	require.Error(t, err)
}

func TestFriendsSeen(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamB, "Bob", t0))
	got, err := s.FriendsSeen(ctx, []string{steamB, "76561198000000009"})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, steamB, got[0].SteamID)
	got, err = s.FriendsSeen(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestSteamFriendsAreReplaced(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamB, "Bob", t0))
	require.NoError(t, s.SaveSteamInfo(ctx, steamA, SteamInfo{State: LookupOK, CheckedAt: t0, FriendIDs: []string{steamB}}))
	p, _ := s.Player(ctx, steamA)
	assert.Equal(t, []string{steamB}, p.Steam.FriendIDs)
	require.NoError(t, s.SaveSteamInfo(ctx, steamA, SteamInfo{State: LookupOK, CheckedAt: t0.Add(time.Hour)}))
	p, _ = s.Player(ctx, steamA)
	assert.Empty(t, p.Steam.FriendIDs, "a friend list that turned private is cleared")
}

func TestPurgeSessionsKeepsNamesAndFirstSeen(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0))
	require.NoError(t, s.PlayerLeft(ctx, "alpha", steamA, t0.Add(time.Hour)))
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "Fritz", t0.Add(400*24*time.Hour)))
	n, err := s.PurgeSessions(ctx, t0.Add(200*24*time.Hour))
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "the old closed session goes, the open one stays")
	p, _ := s.Player(ctx, steamA)
	assert.Len(t, p.Sessions, 1)
	assert.Equal(t, t0, p.FirstSeen)
	assert.Len(t, p.Names, 1)
}

func TestNamesAreTruncated(t *testing.T) {
	s, _ := newStore(t)
	long := make([]byte, 300)
	for i := range long {
		long[i] = 'n'
	}
	require.NoError(t, s.PlayerJoined(t.Context(), "alpha", steamA, string(long), t0))
	p, _ := s.Player(t.Context(), steamA)
	assert.Len(t, p.Name, 128)
}

func TestPlayersOnlySeenOnTheGivenInstances(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	require.NoError(t, s.PlayerJoined(ctx, "alpha", steamA, "A", t0))
	require.NoError(t, s.PlayerJoined(ctx, "beta", steamB, "B", t0))
	got, total, err := s.Players(ctx, PlayerFilter{Only: []string{"alpha"}})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, 1, total)
	assert.Equal(t, steamA, got[0].SteamID)
	assert.Equal(t, []string{"alpha"}, got[0].Instances)
	got, _, _ = s.Players(ctx, PlayerFilter{Only: []string{"alpha", "beta"}})
	assert.Len(t, got, 2)
	got, _, _ = s.Players(ctx, PlayerFilter{Only: []string{}})
	assert.Len(t, got, 2, "no restriction")
}

func TestPurgeOrphanPlayers(t *testing.T) {
	s, _ := newStore(t)
	ctx := t.Context()
	old := t0.Add(-400 * day)
	ids := map[string]string{}
	for _, name := range []string{"orphan", "session", "ban", "evidence", "account", "recent"} {
		ids[name] = fmt.Sprintf("7656119800000%04d", len(ids)+1)
	}
	join := func(name string, at time.Time) {
		require.NoError(t, s.PlayerJoined(ctx, "alpha", ids[name], name, at))
		require.NoError(t, s.PlayerLeft(ctx, "alpha", ids[name], at.Add(time.Minute)))
	}
	for _, name := range []string{"orphan", "session", "ban", "evidence", "account"} {
		join(name, old)
	}
	join("recent", t0)
	// The sessions of the ones that are meant to go are purged first, as the upkeep does.
	_, err := s.db.ExecContext(ctx, `DELETE FROM player_sessions WHERE steam_id <> ?`, ids["session"])
	require.NoError(t, err)
	_, err = s.CreateBan(ctx, "a", BanInput{SteamID: ids["ban"], Reason: "x", Scope: ScopeGlobal}, t0)
	require.NoError(t, err)
	_, err = s.AddEvidence(ctx, "test", EvidenceInput{SteamID: ids["evidence"], Instance: "alpha", Kind: EvidenceNote, Body: "n"}, nil, t0)
	require.NoError(t, err)
	require.NoError(t, s.PutPerson(ctx, Person{SteamID: ids["account"]}, t0))
	_, err = s.db.ExecContext(ctx, `INSERT INTO steam_info (steam_id, state, data, checked_at) VALUES (?, 'ok', '{}', 1)`, ids["orphan"])
	require.NoError(t, err)

	n, err := s.PurgeOrphanPlayers(ctx, t0.Add(-365*day))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	for name, id := range ids {
		_, err := s.Player(ctx, id)
		if name == "orphan" {
			require.ErrorIs(t, err, ErrNotFound)
		} else {
			require.NoError(t, err, name)
		}
	}
	var rows int
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM player_names WHERE steam_id = ?`, ids["orphan"]).Scan(&rows))
	require.Zero(t, rows)
	require.NoError(t, s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM steam_info WHERE steam_id = ?`, ids["orphan"]).Scan(&rows))
	require.Zero(t, rows)
}
