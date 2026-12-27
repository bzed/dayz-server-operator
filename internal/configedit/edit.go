// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package configedit changes the files of the site config repo line by line, so
// that an edit from the web interface leaves a diff of the lines it changed: the
// owner's layout, comments and blank lines stay as they are.
package configedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// Entry is a line (or several) of the mods list, switched on or off.
type Entry struct {
	Ref  site.ModRef
	On   bool
	N    int    // which of the entries with the same Ref.Key(), 0 is the first
	Note string // the comment at its end, without "#", "" without one
}

// Action names what an edit does: to a mod list, or to one setting.
type Action string

const (
	ModAdd    Action = "mod_add"
	ModRemove Action = "mod_remove"
	ModOff    Action = "mod_off"
	ModOn     Action = "mod_on"
	ModMove   Action = "mod_move"
)

// The edits of a setting. Instance "" makes them edits of the site defaults.
const (
	Set      Action = "set"       // Setting and Value
	Reset    Action = "reset"     // Setting: back to the default, the line goes
	QuietOff Action = "quiet_off" // comment the line out
	QuietOn  Action = "quiet_on"  // take it back in
)

// maxNote is how many characters of a title the comment of an entry keeps.
const maxNote = 80

// Edit is one change. The edits of a file count one after the other: N and To mean
// the file with those before.
type Edit struct {
	Instance string          `json:"instance,omitempty"` // "" for the site defaults
	Action   Action          `json:"action"`
	Mod      string          `json:"mod,omitempty"` // site.ModRef.Key()
	N        int             `json:"n,omitempty"`
	To       int             `json:"to,omitempty"`    // mod_move: its place among all entries afterwards, on or off
	Local    bool            `json:"local,omitempty"` // mod_add
	Server   bool            `json:"server,omitempty"`
	Title    string          `json:"title,omitempty"`   // mod_add
	Setting  string          `json:"setting,omitempty"` // set, reset, quiet_off, quiet_on: the path from Fields()
	Value    json.RawMessage `json:"value,omitempty"`   // set: the new value, in the JSON form of its Kind
}

// isSetting says whether the edit changes a setting instead of a mod list.
func (e Edit) isSetting() bool {
	switch e.Action {
	case Set, Reset, QuietOff, QuietOn:
		return true
	}
	return false
}

// UnsafeError says that the editor will not make a change: the file is written in
// a way that an edit cannot carry, or the result would not be the wanted one.
// Path is empty here; the caller names the file.
type UnsafeError struct{ Path, Why string }

func (e *UnsafeError) Error() string {
	if e.Path == "" {
		return e.Why
	}
	return e.Path + ": " + e.Why
}

// GoneError says that the entry or the setting an edit names is not in the file.
type GoneError struct {
	Mod     string
	Setting string
}

func (e *GoneError) Error() string {
	if e.Setting != "" {
		return e.Setting + " is not in the file"
	}
	return fmt.Sprintf("mod %s is not in the mods list", e.Mod)
}

// unsafe is the error for a file that the editor must not touch; the page tells
// the owner to make the change in git.
func unsafe(reason string) *UnsafeError {
	return &UnsafeError{Why: reason + ", so this change has to be made in git"}
}

// EditMods applies edits to the mods list of a file and returns the file with them.
// Only the lines that the edits change differ; every check that the result is the
// wanted one runs before anything is returned, so an edit either holds or fails.
func EditMods(file []byte, edits []Edit) ([]byte, error) {
	cur := bytes.Clone(file)
	for _, e := range edits {
		next, err := editModLine(cur, e)
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

// editModLine applies one edit to the mods list of a file and returns the file with
// it: the entries of the model behind it, and the net below it.
func editModLine(file []byte, e Edit) ([]byte, error) {
	es, err := Entries(file)
	if err != nil {
		return nil, err
	}
	want, err := modelEdit(es, e)
	if err != nil {
		return nil, err
	}
	cands, err := editLines(file, e)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, cand := range cands {
		if lastErr = check(file, cand, want); lastErr == nil {
			return cand, nil
		}
	}
	return nil, lastErr
}

// modelEdit is one edit as a change of the entries alone: the model that the lines
// have to match. It is the only place that says what an edit means.
func modelEdit(es []Entry, e Edit) ([]Entry, error) {
	out := slices.Clone(es)
	i, err := target(out, e)
	if err != nil {
		return nil, err
	}
	switch e.Action {
	case ModAdd:
		// The same ref that target checked, to write it.
		ref, err := addRef(e)
		if err != nil {
			return nil, err
		}
		out = slices.Insert(out, i, Entry{Ref: ref, On: true, Note: title(e.Title)})
	case ModRemove:
		out = slices.Delete(out, i, i+1)
	case ModOff, ModOn:
		out[i].On = e.Action == ModOn
	default: // mod_move, its place is checked by target
		moved := out[i]
		out = slices.Delete(out, i, i+1)
		out = slices.Insert(out, e.To, moved)
	}
	renumber(out)
	return out, nil
}

// target is the index of the entry an edit names, or, for mod_add, the place the
// new entry gets: behind the last entry that is on. It refuses an edit that the
// entries cannot take: a mod that would be on twice, one that is on or off already,
// a place that is out of range, an entry that is not there.
func target(es []Entry, e Edit) (int, error) {
	switch e.Action {
	case ModAdd:
		// A mod that the list has on already would be loaded twice.
		ref, err := addRef(e)
		if err != nil {
			return 0, err
		}
		if err := notOnTwice(es, ref.Key(), -1); err != nil {
			return 0, err
		}
		at := 0
		for k := range es {
			if es[k].On {
				at = k + 1
			}
		}
		return at, nil
	case ModRemove, ModOff, ModOn, ModMove:
		if e.Mod == "" {
			return 0, errors.New("configedit: the edit names no mod")
		}
		if e.N < 0 || e.N >= len(es) {
			return 0, fmt.Errorf("configedit: no entry %d in the mods list", e.N)
		}
		i := findEntry(es, e.Mod, e.N)
		if i < 0 {
			return 0, &GoneError{Mod: e.Mod}
		}
		switch e.Action {
		case ModOff:
			if !es[i].On {
				return 0, fmt.Errorf("configedit: mod %s is off already", e.Mod)
			}
		case ModOn:
			if es[i].On {
				return 0, fmt.Errorf("configedit: mod %s is on already", e.Mod)
			}
			if err := notOnTwice(es, e.Mod, i); err != nil {
				return 0, err
			}
		case ModMove:
			if e.To < 0 || e.To >= len(es) {
				return 0, fmt.Errorf("configedit: cannot move mod %s to %d, the list has %d entries",
					e.Mod, e.To, len(es))
			}
		}
		return i, nil
	}
	return 0, fmt.Errorf("configedit: unknown action %q", e.Action)
}

// notOnTwice refuses an edit that would leave a mod on while the list has it on in
// another entry: the same mod twice in -mod= is not what the owner means. except is
// the entry that the edit changes, -1 for a new one.
func notOnTwice(es []Entry, key string, except int) error {
	for i, e := range es {
		if i != except && e.On && e.Ref.Key() == key {
			return fmt.Errorf("configedit: mod %s is in the list and on already", key)
		}
	}
	return nil
}

// findEntry is the index of the entry of mod that N selects, -1 without one.
func findEntry(es []Entry, mod string, n int) int {
	for i, e := range es {
		if e.Ref.Key() == mod && e.N == n {
			return i
		}
	}
	return -1
}

// addRef is the entry that mod_add writes: a workshop mod by id, or a local one.
// site has the rule for what an entry may hold, and the site does not load a line
// that it refuses, so the ref is checked here and never written as it is.
func addRef(e Edit) (site.ModRef, error) {
	if e.Mod == "" {
		return site.ModRef{}, errors.New("configedit: add without a mod")
	}
	ref := site.ModRef{Server: e.Server}
	if e.Local {
		ref.Local = e.Mod
	} else {
		id, err := strconv.ParseUint(e.Mod, 10, 64)
		if err != nil || id == 0 {
			return site.ModRef{}, fmt.Errorf("configedit: %q is not a workshop id", e.Mod)
		}
		ref.ID = id
	}
	if err := ref.Validate(); err != nil {
		return site.ModRef{}, fmt.Errorf("configedit: %w", err)
	}
	return ref, nil
}

// title is the comment of a new entry. A title comes from Steam and is untrusted:
// it must stay one line of at most 80 printable characters, so that a line break
// or a bidi override in it cannot reach the file.
func title(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if !unicode.IsPrint(r) {
			continue
		}
		if n == maxNote {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}
