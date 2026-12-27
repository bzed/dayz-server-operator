// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// replayable is what Replay has to give back of a wanted list: its rows in their order, with the mod
// that a row adds, and without the parts of an edit that Plan fills in.
type replayable struct {
	From       int
	On         bool
	Mod        string
	Local      bool
	Server     bool
	Title      string
	IsAddition bool
}

func rowsOfWanted(want []Wanted) []replayable {
	out := make([]replayable, len(want))
	for i, w := range want {
		out[i] = replayable{From: w.From, On: w.On}
		if w.Add != nil {
			out[i].IsAddition = true
			out[i].Mod, out[i].Local, out[i].Server, out[i].Title = w.Add.Mod, w.Add.Local, w.Add.Server, w.Add.Title
		}
	}
	return out
}

func TestReplay(t *testing.T) {
	t.Parallel()

	was := []Entry{
		{Ref: site.ModRef{ID: 1}, On: true, Note: "One"},
		{Ref: site.ModRef{ID: 2}, Note: "Two"},
		{Ref: site.ModRef{ID: 3}, On: true, Note: "Three"},
	}

	t.Run("no edit leaves the list as it is", func(t *testing.T) {
		t.Parallel()

		want, left := Replay("a", was, nil)
		require.Empty(t, left)
		require.Equal(t, rowsOfWanted([]Wanted{{From: 0, On: true}, {From: 1}, {From: 2, On: true}}), rowsOfWanted(want))
	})

	t.Run("a switch off is a row that is off", func(t *testing.T) {
		t.Parallel()

		want, left := Replay("a", was, []Edit{{Instance: "a", Action: ModOff, Mod: "1"}})
		require.Empty(t, left)
		require.Equal(t, rowsOfWanted([]Wanted{{From: 0}, {From: 1}, {From: 2, On: true}}), rowsOfWanted(want))
		require.False(t, want[0].On)
	})

	t.Run("a removed row is no row any more", func(t *testing.T) {
		t.Parallel()

		want, left := Replay("a", was, []Edit{{Instance: "a", Action: ModRemove, Mod: "2"}})
		require.Empty(t, left)
		require.Equal(t, []replayable{{From: 0, On: true}, {From: 2, On: true}}, rowsOfWanted(want))
	})

	t.Run("a moved row is at its new place, with the place that it had", func(t *testing.T) {
		t.Parallel()

		want, left := Replay("a", was, []Edit{{Instance: "a", Action: ModMove, Mod: "3", To: 0}})
		require.Empty(t, left)
		require.Equal(t, []replayable{{From: 2, On: true}, {From: 0, On: true}, {From: 1}}, rowsOfWanted(want))
	})

	t.Run("an added row carries its edit", func(t *testing.T) {
		t.Parallel()

		want, left := Replay("a", was, []Edit{
			{Instance: "a", Action: ModAdd, Mod: "9", Title: "Nine"},
			{Instance: "a", Action: ModOff, Mod: "9"},
		})
		require.Empty(t, left)
		require.Equal(t, []replayable{
			{From: 0, On: true}, {From: 1}, {From: 2, On: true},
			{From: -1, IsAddition: true, Mod: "9", Title: "Nine"},
		}, rowsOfWanted(want))
	})

	t.Run("an edit that does not fit any more is left out, the others go on", func(t *testing.T) {
		t.Parallel()

		want, left := Replay("a", was, []Edit{
			{Instance: "a", Action: ModOff, Mod: "1", N: 7},
			{Instance: "a", Action: ModOff, Mod: "2"}, // it is off already
			{Instance: "a", Action: ModMove, Mod: "3", To: 3},
			{Instance: "a", Action: ModRemove, Mod: "3"},
		})
		require.Equal(t, []Edit{
			{Instance: "a", Action: ModOff, Mod: "1", N: 7},
			{Instance: "a", Action: ModOff, Mod: "2"},
			{Instance: "a", Action: ModMove, Mod: "3", To: 3},
		}, left)
		require.Equal(t, []replayable{{From: 0, On: true}, {From: 1}}, rowsOfWanted(want))
	})

	t.Run("an edit of another server, and one of a setting, are no row", func(t *testing.T) {
		t.Parallel()

		_, left := Replay("a", was, []Edit{
			{Instance: "b", Action: ModOff, Mod: "1"},
			{Instance: "a", Action: Reset, Setting: "restart.interval"},
		})
		require.Len(t, left, 2)
	})

	t.Run("the edits of a plan give the list that was planned", func(t *testing.T) {
		t.Parallel()

		r := rand.New(rand.NewPCG(20261226, 1017))
		for n := 0; n < 2000; n++ {
			was := randomEntries(r)
			want := randomWant(r, was)
			got, left := Replay("a", was, Plan("a", was, want))
			require.Empty(t, left, "case %d: was %v, want %v", n, was, want)
			require.Equal(t, rowsOfWanted(want), rowsOfWanted(got), "case %d: was %v, want %v", n, was, want)
		}
	})
}
