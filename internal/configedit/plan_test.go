// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// listOf is an instance file with the mods list of es, in the owner's style.
func listOf(es []Entry) string {
	var b strings.Builder
	b.WriteString("mods:\n")
	for _, e := range es {
		text := "{id: " + fmt.Sprint(e.Ref.ID) + "}"
		if e.Ref.Local != "" {
			text = "{local: " + e.Ref.Local + ", server: true}"
		} else if e.Ref.Server {
			text = "{id: " + fmt.Sprint(e.Ref.ID) + ", server: true}"
		}
		prefix := "  - "
		if !e.On {
			prefix = "#  - "
		}
		fmt.Fprintf(&b, "%s%s  # %s\n", prefix, text, e.Note)
	}
	return b.String()
}

// wantEntries is the entries that a wanted list asks for, in its order, on slices
// only: the model that Plan has to reach.
func wantEntries(was []Entry, want []Wanted) []Entry {
	var out []Entry
	for _, w := range want {
		if w.From >= 0 {
			e := was[w.From]
			e.On = w.On
			out = append(out, e)
			continue
		}
		ref := site.ModRef{Local: w.Add.Mod, Server: w.Add.Server}
		if !w.Add.Local {
			// The test draws ids only, so the error cannot happen.
			id, err := strconv.ParseUint(w.Add.Mod, 10, 64)
			if err == nil {
				ref = site.ModRef{ID: id, Server: w.Add.Server}
			}
		}
		out = append(out, Entry{Ref: ref, On: w.On, Note: notePlain(w.Add.Title)})
	}
	renumberPlain(out)
	return out
}

func TestPlan(t *testing.T) {
	t.Parallel()

	was := []Entry{
		{Ref: site.ModRef{ID: 1}, On: true, Note: "One"},
		{Ref: site.ModRef{ID: 2}, Note: "Two"},
		{Ref: site.ModRef{ID: 3}, On: true, Note: "Three"},
	}

	t.Run("an unchanged list gives no edits", func(t *testing.T) {
		t.Parallel()

		want := []Wanted{{From: 0, On: true}, {From: 1, On: false}, {From: 2, On: true}}
		require.Empty(t, Plan("a", was, want))

		out, err := EditMods([]byte(listOf(was)), Plan("a", was, want))
		require.NoError(t, err)
		require.Equal(t, listOf(was), string(out))
	})

	t.Run("one dragged row gives one move", func(t *testing.T) {
		t.Parallel()

		want := []Wanted{{From: 0, On: true}, {From: 2, On: true}, {From: 1, On: false}}
		edits := Plan("a", was, want)
		require.Len(t, edits, 1)
		require.Equal(t, ModMove, edits[0].Action)

		out, err := EditMods([]byte(listOf(was)), edits)
		require.NoError(t, err)
		require.Equal(t, listOf(wantEntries(was, want)), string(out))
	})

	t.Run("a row dragged to the end takes one move", func(t *testing.T) {
		t.Parallel()

		// The rows that are still in order stay where they are: only the row after
		// them moves, not every row of the run.
		want := []Wanted{{From: 1, On: false}, {From: 2, On: true}, {From: 0, On: true}}
		edits := Plan("a", was, want)
		require.Len(t, edits, 1)
		require.Equal(t, Edit{Instance: "a", Action: ModMove, Mod: "1", N: 0, To: 2}, edits[0])

		out, err := EditMods([]byte(listOf(was)), edits)
		require.NoError(t, err)
		require.Equal(t, listOf(wantEntries(was, want)), string(out))
	})

	t.Run("a swap is two edits on one mod's entry", func(t *testing.T) {
		t.Parallel()

		want := []Wanted{{From: 0, On: false}, {From: 1, On: true}, {From: 2, On: true}}
		edits := Plan("a", was, want)
		require.Len(t, edits, 2)
		require.Equal(t, ModOff, edits[0].Action)
		require.Equal(t, ModOn, edits[1].Action)

		out, err := EditMods([]byte(listOf(was)), edits)
		require.NoError(t, err)
		require.Equal(t, listOf(wantEntries(was, want)), string(out))
	})

	t.Run("an added row goes in and is moved to its place", func(t *testing.T) {
		t.Parallel()

		want := []Wanted{
			{From: 0, On: true},
			{From: -1, On: true, Add: &Edit{Mod: "9", Title: "Nine"}},
			{From: 2, On: true},
			{From: 1, On: false},
		}
		edits := Plan("a", was, want)
		require.Contains(t, actionsOf(edits), ModAdd)
		require.Contains(t, actionsOf(edits), ModMove)

		out, err := EditMods([]byte(listOf(was)), edits)
		require.NoError(t, err)
		require.Equal(t, listOf(wantEntries(was, want)), string(out))
	})

	t.Run("an added row that is off is added and switched off", func(t *testing.T) {
		t.Parallel()

		want := []Wanted{
			{From: 0, On: true},
			{From: 1, On: false},
			{From: 2, On: true},
			{From: -1, On: false, Add: &Edit{Mod: "9", Title: "Nine"}},
		}
		edits := Plan("a", was, want)
		require.Equal(t, []Action{ModAdd, ModOff}, actionsOf(edits))

		out, err := EditMods([]byte(listOf(was)), edits)
		require.NoError(t, err)
		require.Equal(t, listOf(wantEntries(was, want)), string(out))
	})

	t.Run("the same mod twice: one entry removed and the other one moved", func(t *testing.T) {
		t.Parallel()

		twice := []Entry{
			{Ref: site.ModRef{ID: 1}, On: true, Note: "first"},
			{Ref: site.ModRef{ID: 1}, Note: "second"},
			{Ref: site.ModRef{ID: 2}, On: true, Note: "two"},
		}
		want := []Wanted{{From: 2, On: true}, {From: 1, On: false}}
		edits := Plan("a", twice, want)

		out, err := EditMods([]byte(listOf(twice)), edits)
		require.NoError(t, err)
		require.Equal(t, listOf(wantEntries(twice, want)), string(out))
	})

	t.Run("random lists", func(t *testing.T) {
		t.Parallel()

		r := rand.New(rand.NewPCG(20261225, 1017))
		for n := 0; n < 2000; n++ {
			was := randomEntries(r)
			want := randomWant(r, was)
			edits := Plan("a", was, want)
			out, err := EditMods([]byte(listOf(was)), edits)
			require.NoError(t, err, "case %d: was %v, want %v", n, was, want)
			got, err := Entries(out)
			require.NoError(t, err)
			require.Equal(t, wantEntries(was, want), got, "case %d: was %v, want %v", n, was, want)
			require.Equal(t, edits, Plan("a", was, want), "case %d: Plan is not repeatable", n)
		}
	})
}

func actionsOf(edits []Edit) []Action {
	out := make([]Action, len(edits))
	for i, e := range edits {
		out[i] = e.Action
	}
	return out
}

// randomEntries draws a small mods list with the same mods in it more than once.
func randomEntries(r *rand.Rand) []Entry {
	n := r.IntN(6)
	out := make([]Entry, 0, n)
	for i := 0; i < n; i++ {
		ref := site.ModRef{ID: uint64(r.IntN(4) + 1), Server: r.IntN(4) == 0} //nolint:gosec // a small test number
		out = append(out, Entry{Ref: ref, On: r.IntN(4) != 0, Note: fmt.Sprintf("note %d", i)})
	}
	renumberPlain(out)
	return out
}

// randomWant draws a wanted list: some entries of was in another order and on or
// off as it likes, and up to two new ones. A mod is on in one entry at most, as site
// reads the list.
func randomWant(r *rand.Rand, was []Entry) []Wanted {
	keep := make([]int, 0, len(was))
	for i := range was {
		if r.IntN(5) != 0 {
			keep = append(keep, i)
		}
	}
	r.Shuffle(len(keep), func(i, j int) { keep[i], keep[j] = keep[j], keep[i] })
	on := map[string]bool{}
	var out []Wanted
	for _, i := range keep {
		state := r.IntN(3) != 0
		if state && on[was[i].Ref.Key()] {
			state = false
		}
		on[was[i].Ref.Key()] = on[was[i].Ref.Key()] || state
		out = append(out, Wanted{From: i, On: state})
	}
	next := 100
	for k := r.IntN(3); k > 0; k-- {
		var add *Edit
		state := r.IntN(3) != 0
		if key := "dzo-admin"; r.IntN(4) == 0 && !on[key] {
			add = &Edit{Mod: key, Local: true, Server: true, Title: "Admin"}
			on[key] = true
		} else {
			key := strconv.Itoa(next)
			next++
			add = &Edit{Mod: key, Title: "New"}
			on[key] = true
		}
		at := r.IntN(len(out) + 1)
		out = append(out, Wanted{})
		copy(out[at+1:], out[at:])
		out[at] = Wanted{From: -1, On: state, Add: add}
	}
	return out
}

func TestMessage(t *testing.T) {
	t.Parallel()

	titles := map[string]string{
		"3346291656": "Early Winter",
		"3846711709": "LivoniaWinterOverhaul",
		"123":        "",
	}
	title := func(instance, mod string) string { return titles[mod] }

	require.Equal(t, "livonia: switch off Early Winter, switch on LivoniaWinterOverhaul",
		Message([]Edit{
			{Instance: "livonia", Action: ModOff, Mod: "3346291656"},
			{Instance: "livonia", Action: ModOn, Mod: "3846711709"},
		}, title))

	require.Equal(t, "a: remove Early Winter; b: add 123, move LivoniaWinterOverhaul",
		Message([]Edit{
			{Instance: "a", Action: ModRemove, Mod: "3346291656"},
			{Instance: "b", Action: ModAdd, Mod: "123"},
			{Instance: "b", Action: ModMove, Mod: "3846711709"},
		}, title))

	require.Equal(t, "site defaults: set quiet hours to 18:00-24:00, 00:00-02:00; livonia: quiet hours off",
		Message([]Edit{
			{Action: Set, Setting: "updates.quiet_hours", Value: []byte(`["18:00-24:00", "00:00-02:00"]`)},
			{Instance: "livonia", Action: QuietOff},
		}, title))

	require.Equal(t, "livonia: set restart schedule to 00:30, Mon,Thu 16:00, set check interval to 1h30m; "+
		"a: quiet hours to the default, set update restart announcement text to MOD UPDATE!",
		Message([]Edit{
			{Instance: "livonia", Action: Set, Setting: "restarts.schedule", Value: []byte(`["00:30", "Mon,Thu 16:00"]`)},
			{Instance: "livonia", Action: Set, Setting: "updates.check_interval", Value: []byte(`"90m"`)},
			{Instance: "a", Action: Reset, Setting: "updates.quiet_hours"},
			{Instance: "a", Action: Set, Setting: "updates.restart_announce.text", Value: []byte(`"MOD UPDATE!"`)},
		}, title))

	require.Equal(t, "a: set apply with a scheduled restart to on",
		Message([]Edit{
			{Instance: "a", Action: Set, Setting: "updates.apply_with_scheduled_restart", Value: []byte(`true`)},
		}, title))

	// A long value and a long name are cut, so that one change still says what it is.
	longText := strings.Repeat("x", 400)
	got := Message([]Edit{
		{Instance: "a", Action: Set, Setting: "updates.restart_announce.text", Value: []byte(`"` + longText + `"`)},
	}, title)
	require.Equal(t, "a: set update restart announcement text to "+strings.Repeat("x", 79)+"…", got)
	require.NotContains(t, got, "more change")

	longName := strings.Repeat("y", 120)
	got = Message([]Edit{{Instance: "a", Action: ModOff, Mod: "m"}},
		func(instance, mod string) string { return longName })
	require.Equal(t, "a: switch off "+strings.Repeat("y", 79)+"…", got)
	require.NotContains(t, got, "more change")

	// One line, at most 200 characters, the rest counted.
	long := strings.Repeat("x", 80)
	edits := []Edit{
		{Instance: "a", Action: ModOff, Mod: "m1"},
		{Instance: "b", Action: ModOff, Mod: "m2"},
		{Instance: "c", Action: ModOff, Mod: "m3"},
		{Instance: "d", Action: ModOff, Mod: "m4"},
	}
	longTitle := func(instance, mod string) string { return long }
	got = Message(edits, longTitle)
	require.LessOrEqual(t, len(got), 200)
	require.Equal(t, "a: switch off "+long+" … and 3 more changes", got)
	require.NotContains(t, got, "\n")
}

func TestLines(t *testing.T) {
	t.Parallel()

	require.Empty(t, Lines([]byte("a\nb\n"), []byte("a\nb\n")))
	require.Equal(t, []DiffLine{{Op: "-", Text: "b"}, {Op: "+", Text: "c"}},
		Lines([]byte("a\nb\n"), []byte("a\nc\n")))
	require.Equal(t, []DiffLine{{Op: "+", Text: "b"}}, Lines([]byte("a\n"), []byte("a\nb\n")))
	require.Equal(t, []DiffLine{{Op: "-", Text: "b"}}, Lines([]byte("a\nb\n"), []byte("a\n")))

	// Only the middle differs: the common beginning and end are cut, and the lines
	// of the change stay in the order of the file.
	body := strings.Repeat("same line\n", 500)
	require.Equal(t, []DiffLine{{Op: "-", Text: "old"}, {Op: "+", Text: "new"}, {Op: "+", Text: "more"}},
		Lines([]byte(body+"old\n"+body), []byte(body+"new\nmore\n"+body)))

	require.Equal(t, []DiffLine{{Op: "-", Text: "a"}, {Op: "+", Text: "b"}},
		Lines([]byte("a"), []byte("b")))
	require.Empty(t, Lines(nil, nil))
	require.Equal(t, []DiffLine{{Op: "+", Text: "x"}}, Lines(nil, []byte("x\n")))
}
