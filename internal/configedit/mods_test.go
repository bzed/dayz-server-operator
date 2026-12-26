// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// modsFile is an instance file in the owner's style: the mods of interest, a key
// below them, and a comment that is not an entry.
const modsFile = `mods:
  - {id: 1559212036}  # Community Framework
#  - {id: 3346291656}  # Early Winter
  # winter maps, only one of them
  - {id: 3846711709, server: true}  # LivoniaWinterOverhaul

updates:
`

func TestEntries(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		in   string
		want []Entry
	}{{
		name: "the owner's file: two on, one off, one comment that is no entry",
		in:   modsFile,
		want: []Entry{
			{Ref: site.ModRef{ID: 1559212036}, On: true, Note: "Community Framework"},
			{Ref: site.ModRef{ID: 3346291656}, On: false, Note: "Early Winter"},
			{Ref: site.ModRef{ID: 3846711709, Server: true}, On: true, Note: "LivoniaWinterOverhaul"},
		},
	}, {
		name: "a comment without indentation, with one space and with two are entries",
		in:   "mods:\n#- {id: 1}\n# - {id: 2}\n#  - {id: 3}\n",
		want: []Entry{
			{Ref: site.ModRef{ID: 1}},
			{Ref: site.ModRef{ID: 2}},
			{Ref: site.ModRef{ID: 3}},
		},
	}, {
		name: "a comment that is no entry, a mapping without a dash, and a line below the next key",
		in:   "mods:\n# - see the wiki\n# {id: 1}\nupdates:\n#  - {id: 2}\n",
		want: nil,
	}, {
		name: "an entry over several comment lines",
		in:   "mods:\n#- id: 1\n#  server: true  # Winter\n  - {id: 2}\n",
		want: []Entry{
			{Ref: site.ModRef{ID: 1, Server: true}, Note: "Winter"},
			{Ref: site.ModRef{ID: 2}, On: true},
		},
	}, {
		name: "a run does not take the line of the next entry through a key of its own",
		in:   "mods:\n#- id: 1\n#  0: \n  - id: 2\n",
		want: []Entry{
			{Ref: site.ModRef{ID: 1}, Note: ""},
			{Ref: site.ModRef{ID: 2}, On: true},
		},
	}, {
		name: "a comment line below a switched-off entry stays a comment",
		in:   "mods:\n#- {id: 1}\n##00\n",
		want: []Entry{{Ref: site.ModRef{ID: 1}}},
	}, {
		name: "a line that is only a # is no entry and belongs to none",
		in:   "mods:\n#\n#- {id: 1}\n0:\n",
		want: []Entry{{Ref: site.ModRef{ID: 1}}},
	}, {
		name: "an entry of one line and a comment below it",
		in:   "mods:\n# - {id: 1}\n#   see the wiki\n",
		want: []Entry{{Ref: site.ModRef{ID: 1}}},
	}, {
		name: "the same mod twice, on and off",
		in:   "mods:\n  - {id: 1}  # first\n#  - {id: 1}  # second\n",
		want: []Entry{
			{Ref: site.ModRef{ID: 1}, On: true, Note: "first", N: 0},
			{Ref: site.ModRef{ID: 1}, Note: "second", N: 1},
		},
	}, {
		name: "a block entry with the note on its last line",
		in:   "mods:\n  - id: 7\n    server: true  # Spawner\n",
		want: []Entry{{Ref: site.ModRef{ID: 7, Server: true}, On: true, Note: "Spawner"}},
	}, {
		name: "an empty list and no list at all",
		in:   "mods: []\n",
		want: nil,
	}, {
		name: "a bare key with a comment",
		in:   "mods:  # nothing yet\n",
		want: nil,
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got, err := Entries([]byte(c.in))
			require.NoError(t, err)
			require.Equal(t, c.want, got)
		})
	}
}

func TestEntriesRefused(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		in   string
	}{
		{name: "a list in one line", in: "mods: [{id: 1}]\n"},
		{name: "an anchor in the list", in: "mods:\n  - &a {id: 1}\n  - *a\n"},
		{name: "an anchored empty list", in: "mods:\n &0\n"},
		{name: "two documents", in: "mods: []\n---\nmods: []\n"},
		{name: "a tab indented list", in: "mods:\n\t- {id: 1}\n"},
		{name: "a duplicate mods key", in: "mods: []\nmods: []\n"},
		{name: "mods is no list", in: "mods: 3\n"},
		{name: "a duplicate key", in: "s:\ns:\n"},
		{name: "a key that is no name", in: "[]: \n"},
		{name: "a duplicate empty key", in: "?\n?\n"},
		{name: "a document that ends in the middle", in: "0:\n...\n"},
		{name: "an empty list over several lines", in: "mods: [\n]\n"},
		{name: "a value below the key that is no list", in: "mods:\n ! #0\n"},
		{name: "a null with a tag on the key line", in: "mods: !\n"},
		{name: "a null written out", in: "mods: ~\n"},
		{name: "a line of the list that is no entry", in: "mods:\n - #00\n  - id: 1\n"},
		{name: "a file with a NEL line separator", in: "mods:\n\u0085\n"},
		{name: "a second byte order mark", in: "\ufeff\ufeff"},
		{name: "a file with a line separator", in: "mods:\u2028\n"},
		{name: "a file in UTF-16", in: "\xfe\xff"},
		{name: "a file in UTF-16 with content", in: "\xff\xfe\x00m\x00o"},
		{name: "a file in flow style", in: "{}"},
		{name: "a file in flow style with keys", in: "{name: livonia, mods: []}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			_, err := Entries([]byte(c.in))
			var unsafe *UnsafeError
			require.ErrorAs(t, err, &unsafe)
		})
	}
}

func TestEditMods(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name     string
		in       string
		edits    []Edit
		want     string
		wantErr  string // a part of the error text, "" for success
		wantKind string // "unsafe" or "gone" for the type of the error
	}{{
		name:  "switch off a flow entry",
		in:    "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two\n",
		edits: []Edit{{Action: ModOff, Mod: "2"}},
		want:  "mods:\n  - {id: 1}  # One\n#  - {id: 2}  # Two\n",
	}, {
		name:  "switch off the first entry of the owner's file",
		in:    modsFile,
		edits: []Edit{{Action: ModOff, Mod: "1559212036"}},
		want: "mods:\n#  - {id: 1559212036}  # Community Framework\n#  - {id: 3346291656}  # Early Winter\n" +
			"  # winter maps, only one of them\n  - {id: 3846711709, server: true}  # LivoniaWinterOverhaul\n\nupdates:\n",
	}, {
		name:  "switch on takes the # away and aligns with the active entries",
		in:    "mods:\n  - {id: 1}  # One\n#- {id: 2}  # Two\n",
		edits: []Edit{{Action: ModOn, Mod: "2"}},
		want:  "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two\n",
	}, {
		name:  "switch on takes the # away and moves the dash back to the others",
		in:    "mods:\n    - {id: 1}  # One\n#  - {id: 2}  # Two\n",
		edits: []Edit{{Action: ModOn, Mod: "2"}},
		want:  "mods:\n    - {id: 1}  # One\n    - {id: 2}  # Two\n",
	}, {
		name:  "switch on removes spaces in front of the dash",
		in:    "mods:\n  - {id: 1}  # One\n#      - {id: 2}  # Two\n",
		edits: []Edit{{Action: ModOn, Mod: "2"}},
		want:  "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two\n",
	}, {
		name:  "switch on the only entry keeps the column it has without the #",
		in:    "mods:\n#- {id: 1}  # One\n",
		edits: []Edit{{Action: ModOn, Mod: "1"}},
		want:  "mods:\n- {id: 1}  # One\n",
	}, {
		name:  "switch on the only entry, indented two, keeps its two spaces",
		in:    "mods:\n#  - {id: 1}  # One\n",
		edits: []Edit{{Action: ModOn, Mod: "1"}},
		want:  "mods:\n  - {id: 1}  # One\n",
	}, {
		name:  "switch on a block entry over two lines",
		in:    "mods:\n#- id: 1\n#  server: true\n  - {id: 3}\n",
		edits: []Edit{{Action: ModOn, Mod: "1"}},
		want:  "mods:\n  - id: 1\n    server: true\n  - {id: 3}\n",
	}, {
		name:  "switch off a block entry over two lines",
		in:    "mods:\n  - id: 1\n    server: true  # note\n",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "mods:\n#  - id: 1\n#    server: true  # note\n",
	}, {
		name:  "remove an entry in the middle",
		in:    modsFile,
		edits: []Edit{{Action: ModRemove, Mod: "3346291656"}},
		want: "mods:\n  - {id: 1559212036}  # Community Framework\n" +
			"  # winter maps, only one of them\n  - {id: 3846711709, server: true}  # LivoniaWinterOverhaul\n\nupdates:\n",
	}, {
		name:  "remove the last entry of the file",
		in:    "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two\n",
		edits: []Edit{{Action: ModRemove, Mod: "2"}},
		want:  "mods:\n  - {id: 1}  # One\n",
	}, {
		name:  "move an entry down across a comment",
		in:    "mods:\n  - {id: 1}  # One\n  # keep an eye on this one\n  - {id: 2}  # Two\n",
		edits: []Edit{{Action: ModMove, Mod: "1", To: 1}},
		want:  "mods:\n  # keep an eye on this one\n  - {id: 2}  # Two\n  - {id: 1}  # One\n",
	}, {
		name:  "move an entry up",
		in:    "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two\n  - {id: 3}  # Three\n",
		edits: []Edit{{Action: ModMove, Mod: "3", To: 1}},
		want:  "mods:\n  - {id: 1}  # One\n  - {id: 3}  # Three\n  - {id: 2}  # Two\n",
	}, {
		name:  "move a block entry with its note",
		in:    "mods:\n  - id: 1\n    server: true  # Note\n  - {id: 2}\n",
		edits: []Edit{{Action: ModMove, Mod: "1", To: 1}},
		want:  "mods:\n  - {id: 2}\n  - id: 1\n    server: true  # Note\n",
	}, {
		name:  "move a switched off entry into the active ones",
		in:    "mods:\n  - {id: 1}\n#  - {id: 2}  # Two\n  - {id: 3}\n",
		edits: []Edit{{Action: ModMove, Mod: "2", To: 0}},
		want:  "mods:\n#  - {id: 2}  # Two\n  - {id: 1}\n  - {id: 3}\n",
	}, {
		name:  "add after the last active entry, before the switched off ones below",
		in:    "mods:\n  - {id: 1}  # One\n#  - {id: 9}  # Nine\n",
		edits: []Edit{{Action: ModAdd, Mod: "123", Server: true, Title: "New"}},
		want:  "mods:\n  - {id: 1}  # One\n  - {id: 123, server: true}  # New\n#  - {id: 9}  # Nine\n",
	}, {
		name:  "add in the column of the active entries, not of the switched off one above",
		in:    "mods:\n#- {id: 9}  # Nine\n  - {id: 1}  # One\n",
		edits: []Edit{{Action: ModAdd, Mod: "5"}},
		want:  "mods:\n#- {id: 9}  # Nine\n  - {id: 1}  # One\n  - {id: 5}\n",
	}, {
		name:  "add after the last active entry when a switched off one is above it",
		in:    "mods:\n#  - {id: 9}  # Nine\n  - {id: 1}  # One\n#  - {id: 8}  # Eight\n",
		edits: []Edit{{Action: ModAdd, Mod: "5"}},
		want:  "mods:\n#  - {id: 9}  # Nine\n  - {id: 1}  # One\n  - {id: 5}\n#  - {id: 8}  # Eight\n",
	}, {
		name:  "add a local mod",
		in:    "mods:\n  - {id: 1}\n",
		edits: []Edit{{Action: ModAdd, Mod: "dzo-admin", Local: true, Server: true, Title: "Admin"}},
		want:  "mods:\n  - {id: 1}\n  - {local: dzo-admin, server: true}  # Admin\n",
	}, {
		name:    "add a local mod without server",
		in:      "mods:\n  - {id: 1}\n",
		edits:   []Edit{{Action: ModAdd, Mod: "spawner", Local: true}},
		wantErr: "must set server: true",
	}, {
		name:  "add a local mod with server",
		in:    "mods:\n  - {id: 1}\n",
		edits: []Edit{{Action: ModAdd, Mod: "spawner", Local: true, Server: true}},
		want:  "mods:\n  - {id: 1}\n  - {local: spawner, server: true}\n",
	}, {
		name:  "add to an empty list in one line, which keeps its comment",
		in:    "mods: []  # nothing yet\n",
		edits: []Edit{{Action: ModAdd, Mod: "5"}},
		want:  "mods:  # nothing yet\n  - {id: 5}\n",
	}, {
		name:  "add to an empty list in one line with a space in the brackets",
		in:    "mods: [ ]\n",
		edits: []Edit{{Action: ModAdd, Mod: "5"}},
		want:  "mods:\n  - {id: 5}\n",
	}, {
		name:  "add keeps the one space of the key line in front of its comment",
		in:    "mods: # my list\n",
		edits: []Edit{{Action: ModAdd, Mod: "5"}},
		want:  "mods: # my list\n  - {id: 5}\n",
	}, {
		name:  "the last entry removed put [] in front of the comment",
		in:    "mods: # my list\n  - {id: 1}\n",
		edits: []Edit{{Action: ModRemove, Mod: "1"}},
		want:  "mods: [] # my list\n",
	}, {
		name:  "add to a bare key",
		in:    "mods:  # nothing yet\n",
		edits: []Edit{{Action: ModAdd, Mod: "5"}},
		want:  "mods:  # nothing yet\n  - {id: 5}\n",
	}, {
		name:  "add to a list with only switched off entries",
		in:    "mods:\n#  - {id: 9}  # Nine\n",
		edits: []Edit{{Action: ModAdd, Mod: "3"}},
		want:  "mods:\n  - {id: 3}\n#  - {id: 9}  # Nine\n",
	}, {
		name:  "add to a file without a mods key",
		in:    "updates:\n  auto: true\n",
		edits: []Edit{{Action: ModAdd, Mod: "7"}},
		want:  "updates:\n  auto: true\n\nmods:\n  - {id: 7}\n",
	}, {
		name:     "add to a file that ends with a block scalar",
		in:       "updates: >+\n  a b\n",
		edits:    []Edit{{Action: ModAdd, Mod: "7"}},
		wantErr:  "block scalar",
		wantKind: "unsafe",
	}, {
		name:  "add to a file with a defaults block, which stays as it is",
		in:    "defaults:\n  updates:\n    auto: true\n",
		edits: []Edit{{Action: ModAdd, Mod: "7"}},
		want:  "defaults:\n  updates:\n    auto: true\n\nmods:\n  - {id: 7}\n",
	}, {
		name:  "switch on into a list in one line makes the key bare",
		in:    "mods: []  # nothing yet\n#  - {id: 9}  # Nine\n",
		edits: []Edit{{Action: ModOn, Mod: "9"}},
		want:  "mods:  # nothing yet\n  - {id: 9}  # Nine\n",
	}, {
		name:  "switch off the last active entry, a comment stays below",
		in:    "mods:\n  - {id: 1}  # One\n#  - {id: 9}  # Nine\n",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "mods:\n#  - {id: 1}  # One\n#  - {id: 9}  # Nine\n",
	}, {
		name:  "remove the last active entry, nothing is left below",
		in:    "mods:\n  - {id: 1}  # One\n\nupdates:\n",
		edits: []Edit{{Action: ModRemove, Mod: "1"}},
		want:  "mods: []\n\nupdates:\n",
	}, {
		name:  "remove the last active entry, a comment stays below it",
		in:    "mods:\n  - {id: 1}  # One\n  # see the wiki\nupdates:\n",
		edits: []Edit{{Action: ModRemove, Mod: "1"}},
		want:  "mods:\n  # see the wiki\nupdates:\n",
	}, {
		name:  "remove the last entry of a list in one line",
		in:    "mods:\n  - {id: 1}  # One\n",
		edits: []Edit{{Action: ModRemove, Mod: "1"}},
		want:  "mods: []\n",
	}, {
		name:    "switch on a mod that is on in another entry of the list",
		in:      "mods:\n  - {id: 1}  # first\n#  - {id: 1}  # second\n",
		edits:   []Edit{{Action: ModOn, Mod: "1", N: 1}},
		wantErr: "in the list and on already",
	}, {
		name:    "add a mod that the list has on already",
		in:      "mods:\n  - {id: 1}  # One\n",
		edits:   []Edit{{Action: ModAdd, Mod: "1"}},
		wantErr: "in the list and on already",
	}, {
		name:  "add a mod that is only there switched off",
		in:    "mods:\n  - {id: 2}\n#  - {id: 1}  # One\n",
		edits: []Edit{{Action: ModAdd, Mod: "1", Title: "again"}},
		want:  "mods:\n  - {id: 2}\n  - {id: 1}  # again\n#  - {id: 1}  # One\n",
	}, {
		name:  "the same mod on and off: N picks the entry",
		in:    "mods:\n  - {id: 1}  # first\n#  - {id: 1}  # second\n",
		edits: []Edit{{Action: ModRemove, Mod: "1", N: 1}},
		want:  "mods:\n  - {id: 1}  # first\n",
	}, {
		name:  "the same mod twice off: N picks the second",
		in:    "mods:\n#  - {id: 1}  # first\n#  - {id: 1}  # second\n  - {id: 2}\n",
		edits: []Edit{{Action: ModRemove, Mod: "1", N: 1}},
		want:  "mods:\n#  - {id: 1}  # first\n  - {id: 2}\n",
	}, {
		name:    "switch on a mod that is on already",
		in:      "mods:\n  - {id: 1}\n",
		edits:   []Edit{{Action: ModOn, Mod: "1"}},
		wantErr: "is on already",
	}, {
		name:    "switch off a mod that is off already",
		in:      "mods:\n#  - {id: 1}\n",
		edits:   []Edit{{Action: ModOff, Mod: "1"}},
		wantErr: "is off already",
	}, {
		name:     "an entry that is not there",
		in:       "mods:\n  - {id: 1}\n",
		edits:    []Edit{{Action: ModRemove, Mod: "2"}},
		wantErr:  "2",
		wantKind: "gone",
	}, {
		name:     "an N that is out of range",
		in:       "mods:\n  - {id: 1}\n",
		edits:    []Edit{{Action: ModRemove, Mod: "1", N: 3}},
		wantErr:  "no entry",
		wantKind: "",
	}, {
		name:     "a place to move to that is out of range",
		in:       "mods:\n  - {id: 1}\n  - {id: 2}\n",
		edits:    []Edit{{Action: ModMove, Mod: "1", To: 5}},
		wantErr:  "cannot move",
		wantKind: "",
	}, {
		name:    "an add without a mod",
		in:      "mods:\n  - {id: 1}\n",
		edits:   []Edit{{Action: ModAdd}},
		wantErr: "without a mod",
	}, {
		name:    "an add with a mod that is no workshop id",
		in:      "mods:\n  - {id: 1}\n",
		edits:   []Edit{{Action: ModAdd, Mod: "early winter"}},
		wantErr: "workshop id",
	}, {
		name:    "an unknown action",
		in:      "mods:\n  - {id: 1}\n",
		edits:   []Edit{{Action: "mod_explode", Mod: "1"}},
		wantErr: "unknown action",
	}, {
		name:  "a title with a quote, a line break and a bidi override becomes one line",
		in:    "mods:\n  - {id: 1}\n",
		edits: []Edit{{Action: ModAdd, Mod: "5", Title: "Bad # \"quoted\"\nname\u202e\u0085x"}},
		want:  "mods:\n  - {id: 1}\n  - {id: 5}  # Bad # \"quoted\"namex\n",
	}, {
		name:  "a title of 300 characters is cut to 80",
		in:    "mods:\n  - {id: 1}\n",
		edits: []Edit{{Action: ModAdd, Mod: "5", Title: strings.Repeat("ä", 300)}},
		want:  "mods:\n  - {id: 1}\n  - {id: 5}  # " + strings.Repeat("ä", 80) + "\n",
	}, {
		name:  "a title of spaces gives no comment at all",
		in:    "mods:\n  - {id: 1}\n",
		edits: []Edit{{Action: ModAdd, Mod: "5", Title: "   "}},
		want:  "mods:\n  - {id: 1}\n  - {id: 5}\n",
	}, {
		name:  "a file with CRLF keeps CRLF, also for the new line",
		in:    "mods:\r\n  - {id: 1}  # One\r\n",
		edits: []Edit{{Action: ModAdd, Mod: "2", Title: "Two"}},
		want:  "mods:\r\n  - {id: 1}  # One\r\n  - {id: 2}  # Two\r\n",
	}, {
		name:  "a file with CRLF, switched off",
		in:    "mods:\r\n  - {id: 1}  # One\r\n",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "mods:\r\n#  - {id: 1}  # One\r\n",
	}, {
		name:  "a file with a lone carriage return keeps it",
		in:    "mods:\r  - {id: 1}  # One\r",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "mods:\r#  - {id: 1}  # One\r",
	}, {
		name:  "a byte order mark stays",
		in:    "\xef\xbb\xbfmods:\n  - {id: 1}  # One\n",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "\xef\xbb\xbfmods:\n#  - {id: 1}  # One\n",
	}, {
		name:  "a file without a newline at the end keeps it that way",
		in:    "mods:\n  - {id: 1}  # One",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "mods:\n#  - {id: 1}  # One",
	}, {
		name:  "a file without a newline at the end, an entry removed",
		in:    "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two",
		edits: []Edit{{Action: ModRemove, Mod: "2"}},
		want:  "mods:\n  - {id: 1}  # One",
	}, {
		name: "several edits count one after the other: the N of the second is the new one",
		in:   "mods:\n  - {id: 1}  # One\n  - {id: 2}  # Two\n  - {id: 3}  # Three\n",
		edits: []Edit{
			{Action: ModRemove, Mod: "1"},
			{Action: ModMove, Mod: "3", To: 0},
			{Action: ModOff, Mod: "2"},
		},
		want: "mods:\n  - {id: 3}  # Three\n#  - {id: 2}  # Two\n",
	}, {
		name:     "a list in one line",
		in:       "mods: [{id: 1}]\n",
		edits:    []Edit{{Action: ModOff, Mod: "1"}},
		wantErr:  "one line",
		wantKind: "unsafe",
	}, {
		name:     "an anchor in the list",
		in:       "mods:\n  - &a {id: 1}\n  - *a\n",
		edits:    []Edit{{Action: ModOff, Mod: "1"}},
		wantErr:  "anchor",
		wantKind: "unsafe",
	}, {
		name:     "an alias in the list",
		in:       "base: &b {id: 1}\nmods:\n  - *b\n",
		edits:    []Edit{{Action: ModOff, Mod: "1"}},
		wantErr:  "anchor",
		wantKind: "unsafe",
	}, {
		name:     "two documents",
		in:       "mods: []\n---\nmods: []\n",
		edits:    []Edit{{Action: ModAdd, Mod: "1"}},
		wantErr:  "document",
		wantKind: "unsafe",
	}, {
		name:     "a tab indented file",
		in:       "mods:\n\t- {id: 1}\n",
		edits:    []Edit{{Action: ModOff, Mod: "1"}},
		wantErr:  "YAML",
		wantKind: "unsafe",
	}, {
		name:     "a file in flow style",
		in:       "{name: livonia}",
		edits:    []Edit{{Action: ModAdd, Mod: "1"}},
		wantErr:  "flow style",
		wantKind: "unsafe",
	}, {
		name:     "a key that is no name",
		in:       "[]: \n",
		edits:    []Edit{{Action: ModAdd, Mod: "1"}},
		wantErr:  "not a name",
		wantKind: "unsafe",
	}, {
		name:     "a duplicate mods key",
		in:       "mods: []\nmods: []\n",
		edits:    []Edit{{Action: ModAdd, Mod: "1"}},
		wantErr:  "more than one \"mods\"",
		wantKind: "unsafe",
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			out, err := EditMods([]byte(c.in), c.edits)
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				require.Nil(t, out)
				var unsafeErr *UnsafeError
				var goneErr *GoneError
				switch c.wantKind {
				case "unsafe":
					require.ErrorAs(t, err, &unsafeErr)
				case "gone":
					require.ErrorAs(t, err, &goneErr)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.want, string(out))
		})
	}
}

// TestEditModsKeepsEveryOtherLine pins the whole file for the file of the owner's
// style: only the lines of the change may differ.
func TestEditModsKeepsEveryOtherLine(t *testing.T) {
	t.Parallel()

	in := "name: livonia\n" + modsFile + "restarts:\n  at: \"04:00\"\n"
	want := "name: livonia\n" +
		"mods:\n  - {id: 1559212036}  # Community Framework\n" +
		"  - {id: 3846711709, server: true}  # LivoniaWinterOverhaul\n" +
		"  - {id: 3346291656}  # Early Winter\n" +
		"  # winter maps, only one of them\n\nupdates:\nrestarts:\n  at: \"04:00\"\n"

	out, err := EditMods([]byte(in), []Edit{{Action: ModMove, Mod: "3846711709", To: 1}, {Action: ModOn, Mod: "3346291656"}})
	require.NoError(t, err)
	require.Equal(t, want, string(out))
}

func TestErrorText(t *testing.T) {
	t.Parallel()

	why := "this change has to be made in git"
	require.Equal(t, why, (&UnsafeError{Why: why}).Error())
	require.Equal(t, "a/b.yaml: "+why, (&UnsafeError{Path: "a/b.yaml", Why: why}).Error())

	var err error = &GoneError{Mod: "12"}
	require.Contains(t, err.Error(), "12")
	require.True(t, strings.HasPrefix(err.Error(), "mod 12"), err.Error())
}
