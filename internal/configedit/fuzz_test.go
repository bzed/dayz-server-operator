// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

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

// fuzzSettingFiles are the settings files that the fuzzer starts from: the shapes the
// owner writes, one in flow style, one with CRLF and a byte order mark, a commented
// block, and the empty file.
var fuzzSettingFiles = []string{
	settingsFile,
	"updates:\n  policy: auto\n  quiet_hours: [\"18:00-24:00\"]\n  #quiet_hours: [\"04:00-06:00\"]\n" +
		"restarts:\n  schedule: [\"00:30\"]\n  announce: {minutes: 30, lock: 5, kick: 2, text: \"Restart\"}\n",
	"updates:\n",
	"",
	"\xef\xbb\xbfupdates:\r\n  policy: auto\r\n",
	"#updates:\n#  policy: auto\nname: a\n",
	"defaults:\n  updates:\n    policy: notify\n",
	"updates:\n  quiet_hours:\n    - \"18:00-24:00\"\n  policy: auto\n",
	"restarts:\n  announce: {minutes: 30}  # note\nupdates:\n  policy: auto\n",
	"updates: &u\n  policy: auto\n",
	"updates:\n  <<: {policy: auto}\n",
}

// fuzzSettingValues are the values that the fuzzer sets: what a page sends.
var fuzzSettingValues = map[Kind][]string{
	KindTimes:    {`[]`, `["00:30"]`, `["04:00", "Mon,Thu 16:00"]`, `["00:00", "23:59"]`},
	KindRanges:   {`[]`, `["18:00-24:00"]`, `["22:00-02:00", "04:00-05:00"]`},
	KindDuration: {`"0s"`, `"1h"`, `"1h30m"`, `"30m"`, `"720h"`},
	KindMinutes:  {`0`, `5`, `30`, `1440`},
	KindMinute:   {`0`, `15`, `59`},
	KindBool:     {`true`, `false`},
	KindText:     {`"Restart"`, `""`, `"a \"b\" \\ c"`, `"MOD UPDATE! Restart"`, `"# not a comment"`},
	KindPolicy:   {`"auto"`, `"notify"`, `"manual"`, `""`},
}

// FuzzSettings holds the net of the settings editor: an edit either fails and writes
// nothing, or the file holds exactly the values that were asked for, every other
// setting keeps its value, and it reads the same way twice.
func FuzzSettings(f *testing.F) {
	for i, file := range fuzzSettingFiles {
		for seed := 0; seed < 3; seed++ {
			f.Add([]byte(file), uint64(i*100+seed)) //nolint:gosec // a test seed, not a secret
		}
	}
	f.Fuzz(func(t *testing.T, file []byte, seed uint64) {
		fuzzSettings(t, file, seed)
	})
}

func fuzzSettings(t *testing.T, file []byte, seed uint64) {
	t.Helper()

	// site.yaml holds its settings below defaults:, an instance file at its top.
	instance := seed%3 != 0
	path := "instances/a/instance.yaml"
	if !instance {
		path = sitePath
	}
	read := func(p string) ([]byte, error) {
		if p == path {
			return file, nil
		}
		// The other file of the site is not there: no defaults, no other server.
		return nil, fmt.Errorf("open %s: %w", p, fs.ErrNotExist)
	}

	before, err := Values(file, instance)
	if err != nil {
		// A file that the settings editor does not read: it refuses every edit.
		out, err := ApplyAll(read, []Edit{{Instance: instOf(instance), Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}})
		require.Error(t, err)
		require.Nil(t, out)
		return
	}

	r := rand.New(rand.NewPCG(seed, seed^0x2545f4914f6cdd1d))
	edits, changed, wanted := fuzzSettingEdits(r, instance)

	out, err := ApplyAll(read, edits)
	if err != nil {
		require.Nil(t, out)
		var unsafeErr *UnsafeError
		var goneErr *GoneError
		var fieldErr *FieldError
		require.True(t, errors.As(err, &unsafeErr) || errors.As(err, &goneErr) || errors.As(err, &fieldErr),
			"an unexpected error: %v", err)
		return
	}
	next := file
	if b, ok := out[path]; ok {
		next = b
	}
	after, err := Values(next, instance)
	require.NoError(t, err)

	// Another setting keeps its value, and the edited one holds what was asked for.
	for _, f := range Fields() {
		if changed[f.Path] {
			continue
		}
		require.Equal(t, string(before[f.Path].Own), string(after[f.Path].Own), "setting %s", f.Path)
	}
	for path, want := range wanted {
		require.Equal(t, string(want), string(after[path].Own), "setting %s", path)
	}

	// The same edits again change nothing more: a set that holds already and a reset
	// that has nothing to take away write no line.
	if again, err := ApplyAll(read, edits); err == nil {
		same := again[path]
		if same == nil {
			same = next
		}
		require.Equal(t, string(next), string(same), "the second run of the same edits")
	}

	fuzzQuietChain(t, read, path, next, instance)
}

// fuzzQuietChain pins that the quiet hours edits work in every order: a file that
// takes a set of the quiet hours takes the quiet_off behind it, the next set, and the
// quiet_on that takes the newest commented-out line back.
func fuzzQuietChain(t *testing.T, read func(string) ([]byte, error), path string, file []byte, instance bool) {
	t.Helper()

	inst := instOf(instance)
	cur := file
	run := func(e Edit) error {
		reader := func(p string) ([]byte, error) {
			if p == path {
				return cur, nil
			}
			return read(p)
		}
		out, err := ApplyAll(reader, []Edit{e})
		if err != nil {
			return err
		}
		if b, ok := out[path]; ok {
			cur = b
		}
		return nil
	}

	// Two values, because a set of the value that the file holds already keeps its lines.
	for _, v := range []string{`["01:02-03:04"]`, `["18:00-24:00"]`} {
		if err := run(Edit{Instance: inst, Action: Set, Setting: quietHours, Value: []byte(v)}); err != nil {
			return // the file cannot hold quiet hours, or the editor refuses its lines
		}
	}
	d, err := parseDoc(cur)
	require.NoError(t, err)
	at, ok := d.at(append(basePath(instance), "updates", "quiet_hours"))
	require.True(t, ok, "the set before wrote the setting")
	// Only a line of its own, in a block that is not in one line, is one that quiet_off
	// can comment out and read back as a comment.
	line := strings.TrimLeft(d.lines[at.key.Line-1].text, " ")
	if at.parent.Style&yaml.FlowStyle != 0 || !strings.HasPrefix(line, "quiet_hours:") {
		return
	}
	steps := []Edit{
		{Instance: inst, Action: QuietOff},
		{Instance: inst, Action: Set, Setting: quietHours, Value: []byte(`["20:00-22:00"]`)},
		{Instance: inst, Action: QuietOff},
		{Instance: inst, Action: QuietOn},
	}
	for _, e := range steps {
		require.NoError(t, run(e), "the %s behind the edits before it", e.Action)
	}
}

// instOf is the instance of an edit for a file that is site.yaml or an instance's.
func instOf(instance bool) string {
	if instance {
		return "a"
	}
	return ""
}

// fuzzSettingEdits draws one to four edits, quiet_off, set and quiet_on mixed.
// changed is every setting that they name, want the value that the last set of a
// setting leaves in it.
func fuzzSettingEdits(r *rand.Rand, instance bool) ([]Edit, map[string]bool, map[string]json.RawMessage) {
	fields := Fields()
	var edits []Edit
	changed := map[string]bool{}
	want := map[string]json.RawMessage{}
	for n := 1 + r.IntN(4); n > 0; n-- {
		f := fields[r.IntN(len(fields))]
		e := Edit{Instance: instOf(instance), Setting: f.Path}
		switch r.IntN(5) {
		case 0:
			e.Action = Reset
			changed[f.Path] = true
			want[f.Path] = nil
		case 1:
			e.Action = QuietOff
			e.Setting = quietHours
			changed[quietHours] = true
			delete(want, quietHours)
		case 2:
			e.Action = QuietOn
			e.Setting = quietHours
			changed[quietHours] = true
			delete(want, quietHours)
		default:
			e.Action = Set
			values := fuzzSettingValues[f.Kind]
			e.Value = []byte(values[r.IntN(len(values))])
			v, err := parseValue(f, e.Value)
			if err != nil {
				continue
			}
			changed[f.Path] = true
			want[f.Path] = ownJSON(f.Kind, v)
		}
		edits = append(edits, e)
	}
	return edits, changed, want
}
