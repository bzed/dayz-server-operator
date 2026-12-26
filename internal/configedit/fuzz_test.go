// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// fuzzFiles are the files the fuzzer starts from: the shapes the owner writes,
// a byte order mark, CRLF, no newline at the end, a block entry, a comment that
// is no entry, and the empty file.
var fuzzFiles = []string{
	modsFile,
	"mods: []\n",
	"mods:\n",
	"mods:  # nothing yet\n",
	"updates:\n  auto: true\n",
	"mods:\n  - {id: 1}  # One",
	"mods:\r\n  - {id: 1}  # One\r\n#  - {id: 2}\r\n",
	"\xef\xbb\xbfmods:\n  - {id: 1}\n#  - {id: 2}\n#  - {id: 1}\n",
	"mods:\n#- id: 1\n#  server: true\n  - id: 2\n    server: true  # Two\n",
	"mods:\n  - {local: dzo-admin, server: true}  # Admin\n#  - {id: 9}\n\nupdates:\n",
	"mods:\n  - {id: 1}\n# - see the wiki\n#  - {id: 2}\n  - {id: 3}\n",
	"",
}

var fuzzTitles = []string{
	"", "Title", "with # hash", "line\nbreak", "\u202e bidi \u0085",
	strings.Repeat("long ", 60), "  padded  ", "\ttab", "\"quoted\"",
}

var fuzzActions = []Action{ModAdd, ModRemove, ModOff, ModOn, ModMove}

// FuzzEdits holds the net of the editor: an edit either fails and writes
// nothing, or it writes the old file with exactly the entries of the model
// changed and no other line touched.
func FuzzEdits(f *testing.F) {
	for i, file := range fuzzFiles {
		for seed := 0; seed < 4; seed++ {
			f.Add([]byte(file), uint64(i*100+seed)) //nolint:gosec // a test seed, not a secret
		}
	}
	f.Fuzz(func(t *testing.T, file []byte, seed uint64) {
		fuzzEdits(t, file, seed)
	})
}

func fuzzEdits(t *testing.T, file []byte, seed uint64) {
	t.Helper()

	before, err := Entries(file)
	if err != nil {
		// A file the editor does not understand: it refuses every edit and writes nothing.
		out, err := EditMods(file, []Edit{{Action: ModOff, Mod: "1"}})
		require.Error(t, err)
		require.Nil(t, out)
		return
	}

	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	want, edits, modelErr := fuzzModel(r, before)

	out, err := EditMods(file, edits)
	if err != nil {
		// Nothing is written. Where the model says that the edit holds, only a
		// refusal that tells the owner to make the change in git is allowed: a file
		// that no line can carry is not an error of the edit.
		require.Nil(t, out)
		if modelErr == nil {
			var unsafeErr *UnsafeError
			require.ErrorAs(t, err, &unsafeErr)
		}
		return
	}
	require.NoError(t, modelErr)

	got, err := Entries(out)
	require.NoError(t, err)
	require.Len(t, got, len(want))
	for i := range want {
		require.Equal(t, want[i], got[i])
	}

	sameUntouchedLines(t, file, out)
}

// fuzzModel draws one to three edits and applies them to the entries with the
// plain model below. It stops at the first edit the model refuses.
func fuzzModel(r *rand.Rand, es []Entry) ([]Entry, []Edit, error) {
	var edits []Edit
	for n := 1 + r.IntN(3); n > 0; n-- {
		e := fuzzEdit(r, es)
		edits = append(edits, e)
		next, err := modelEditPlain(es, e)
		if err != nil {
			return es, edits, err
		}
		es = next
	}
	return es, edits, nil
}

func fuzzEdit(r *rand.Rand, es []Entry) Edit {
	e := Edit{Action: fuzzActions[r.IntN(len(fuzzActions))]}
	if len(es) > 0 && r.IntN(8) > 0 {
		e.Mod = es[r.IntN(len(es))].Ref.Key()
	} else {
		e.Mod = strconv.FormatUint(uint64(r.IntN(3)+1)*1000, 10) //nolint:gosec // a small test number
	}
	e.N = r.IntN(3)
	if len(es) > 0 {
		e.To = r.IntN(len(es))
	}
	e.Local = r.IntN(4) == 0
	e.Server = r.IntN(2) == 0
	e.Title = fuzzTitles[r.IntN(len(fuzzTitles))]
	return e
}

// modelEditPlain is the plain model of one edit: a copy of the entries with
// exactly the change the edit asks for. It is written out here, on slices only,
// so that a bug in the package cannot decide what the package has to write.
func modelEditPlain(es []Entry, e Edit) ([]Entry, error) {
	out := slices.Clone(es)
	if e.Action == ModAdd {
		ref, err := addRefPlain(e)
		if err != nil {
			return nil, err
		}
		// A mod that is on in an entry may not come to the list again.
		for _, en := range out {
			if en.On && en.Ref.Key() == ref.Key() {
				return nil, errors.New("on twice")
			}
		}
		at := 0
		for k := range out {
			if out[k].On {
				at = k + 1
			}
		}
		out = slices.Insert(out, at, Entry{Ref: ref, On: true, Note: notePlain(e.Title)})
		renumberPlain(out)
		return out, nil
	}
	i := -1
	switch e.Action {
	case ModRemove, ModOff, ModOn, ModMove:
		if e.N < 0 || e.N >= len(out) {
			return nil, errors.New("no such entry")
		}
		for k := range out {
			if out[k].Ref.Key() == e.Mod && out[k].N == e.N {
				i = k
				break
			}
		}
		if i < 0 {
			return nil, errors.New("no such entry")
		}
	default:
		return nil, errors.New("unknown action")
	}

	switch e.Action {
	case ModRemove:
		out = slices.Delete(out, i, i+1)
	case ModOff, ModOn:
		if out[i].On == (e.Action == ModOn) {
			return nil, errors.New("wrong state")
		}
		// Switching an entry on may not make its mod on in two entries.
		if e.Action == ModOn {
			for k := range out {
				if k != i && out[k].On && out[k].Ref.Key() == e.Mod {
					return nil, errors.New("on twice")
				}
			}
		}
		out[i].On = e.Action == ModOn
	case ModMove:
		if e.To < 0 || e.To >= len(out) {
			return nil, errors.New("no such place")
		}
		moved := out[i]
		out = slices.Delete(out, i, i+1)
		out = slices.Insert(out, e.To, moved)
	}
	renumberPlain(out)
	return out, nil
}

func addRefPlain(e Edit) (site.ModRef, error) {
	if e.Mod == "" {
		return site.ModRef{}, errors.New("no mod")
	}
	ref := site.ModRef{Server: e.Server}
	if e.Local {
		ref.Local = e.Mod
	} else {
		id, err := strconv.ParseUint(e.Mod, 10, 64)
		if err != nil || id == 0 {
			return site.ModRef{}, errors.New("no workshop id")
		}
		ref.ID = id
	}
	// site does not load a line that it refuses, so the package may not write one.
	if ref.Validate() != nil {
		return site.ModRef{}, errors.New("no entry that site reads")
	}
	return ref, nil
}

// notePlain is the rule for the comment of an entry: one line, at most 80
// printable characters, without leading or trailing space.
func notePlain(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if !unicode.IsPrint(r) {
			continue
		}
		if n == 80 {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func renumberPlain(es []Entry) {
	seen := map[string]int{}
	for i := range es {
		es[i].N = seen[es[i].Ref.Key()]
		seen[es[i].Ref.Key()]++
	}
}

// sameUntouchedLines requires every line that no entry covers to be the same, in the
// same order, in both files. A line that the change pushed a neighbour in front
// of may gain the ending of the file.
func sameUntouchedLines(t *testing.T, in, out []byte) {
	t.Helper()

	oldLines, err := otherLines(in)
	require.NoError(t, err)
	newLines, err := otherLines(out)
	require.NoError(t, err)

	oldLines = trimTrailingBlank(oldLines)
	newLines = trimTrailingBlank(newLines)
	require.Len(t, newLines, len(oldLines))
	for i := range oldLines {
		require.Equal(t, oldLines[i].text, newLines[i].text)
		if i < len(oldLines)-1 {
			require.Equal(t, oldLines[i].eol, newLines[i].eol)
		}
	}
	if !endsBlank(in) && !endsBlank(out) {
		require.Equal(t, endsWithBreak(in), endsWithBreak(out))
	}
}
