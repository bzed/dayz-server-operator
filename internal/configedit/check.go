// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// check is the net below an edit. It reads the old file and the result with the
// YAML parser and requires the result to be the old file with exactly the entries
// of the model: the other settings, the list that is on, the entries and every
// line that belongs to no entry. It does not use the line ranges that the edit
// worked with, so a wrong file ends here as an UnsafeError instead of on disk.
func check(old, next []byte, want []Entry) error {
	oldDoc, err := decodeAny(old)
	if err != nil {
		return unsafe("the file cannot be read (" + err.Error() + ")")
	}
	newDoc, err := decodeAny(next)
	if err != nil {
		return unsafe("the change would leave a file that is not valid YAML (" + err.Error() + ")")
	}
	if !reflect.DeepEqual(withoutMods(oldDoc), withoutMods(newDoc)) {
		return unsafe("the change would touch other settings of the file")
	}
	got, err := refsOf(next)
	if err != nil {
		return unsafe("the changed file cannot be read (" + err.Error() + ")")
	}
	if !slices.Equal(got, refsOn(want)) {
		return unsafe("the change would leave another mods list than the one wanted")
	}
	if err := sameEntries(next, want); err != nil {
		return err
	}
	return sameLines(old, next)
}

// sameKeyLine says whether two mods key lines differ at most by the empty list on
// one of them: with the [] taken away the rest of the line is the same, spaces
// aside. Without a [] on either of them the lines have to be the same.
func sameKeyLine(a, b string) bool {
	if a == b {
		return true
	}
	ra, hasA := cutEmptyFlow(keyRest(a))
	rb, hasB := cutEmptyFlow(keyRest(b))
	if !hasA && !hasB || keyHead(a) != keyHead(b) {
		return false
	}
	return strings.TrimSpace(ra) == strings.TrimSpace(rb)
}

// sameEntries reads a result back and requires the entries that the model has.
func sameEntries(next []byte, want []Entry) error {
	got, err := Entries(next)
	if err != nil {
		return unsafe("the changed file cannot be read (" + err.Error() + ")")
	}
	same := func(a, b Entry) bool {
		return a.Ref == b.Ref && a.On == b.On && a.N == b.N && a.Note == b.Note
	}
	if !slices.EqualFunc(got, want, same) {
		return unsafe("the change would leave other entries than the ones wanted")
	}
	return nil
}

// sameLines requires the mods key line and every line that belongs to no entry to
// be what they were, in the same order. Only the empty list on the key line may come
// or go; the rest of the line, the comment included, is the owner's.
func sameLines(old, next []byte) error {
	oldP, err := parse(old)
	if err != nil {
		return unsafe("the file cannot be read (" + err.Error() + ")")
	}
	newP, err := parse(next)
	if err != nil {
		return unsafe("the changed file cannot be read (" + err.Error() + ")")
	}
	if oldP.key >= 0 && newP.key >= 0 &&
		!sameKeyLine(oldP.lines[oldP.key].text, newP.lines[newP.key].text) {
		return unsafe("the change would rewrite the mods line")
	}
	oldLines, newLines := trimTrailingBlank(otherLinesOf(oldP)), trimTrailingBlank(otherLinesOf(newP))
	if len(oldLines) != len(newLines) {
		return unsafe("the change would add or lose lines of the file")
	}
	for i := range oldLines {
		if oldLines[i].text != newLines[i].text {
			return unsafe("the change would touch another line of the file")
		}
		// Every line keeps its own ending. Only the last one takes the ending the
		// file ends with, which stays what it was.
		if i < len(oldLines)-1 && oldLines[i].eol != newLines[i].eol {
			return unsafe("the change would rewrite the line ends of the file")
		}
	}
	// A file that ends with a blank line takes what the line work makes of it.
	if !endsBlank(old) && !endsBlank(next) && endsWithBreak(old) != endsWithBreak(next) {
		return unsafe("the change would add or drop the last line break of the file")
	}
	return nil
}

// endsBlank says whether a file ends with a line that holds nothing.
func endsBlank(file []byte) bool {
	p, err := parse(file)
	if err != nil || len(p.lines) == 0 {
		return true
	}
	return blank(p.lines[len(p.lines)-1].text)
}

// endsWithBreak says whether a file ends with a line break; the editor keeps that.
func endsWithBreak(file []byte) bool {
	if len(file) == 0 {
		return true
	}
	return file[len(file)-1] == '\n' || file[len(file)-1] == '\r'
}

// otherLines is every line of a file that belongs to no entry and is not the mods
// key line.
func otherLines(file []byte) ([]line, error) {
	p, err := parse(file)
	if err != nil {
		return nil, err
	}
	return otherLinesOf(p), nil
}

// otherLinesOf is otherLines for a file that is already parsed.
func otherLinesOf(p *parsed) []line {
	inEntry := make([]bool, len(p.lines))
	for _, s := range p.spans {
		for i := max(s.first, 0); i <= s.last && i < len(inEntry); i++ {
			inEntry[i] = true
		}
	}
	out := make([]line, 0, len(p.lines))
	for i, l := range p.lines {
		if i == p.key || inEntry[i] {
			continue
		}
		out = append(out, l)
	}
	return out
}

// trimTrailingBlank drops the blank lines at the end: a new mods block at the end
// of the file starts behind one.
func trimTrailingBlank(ls []line) []line {
	end := len(ls)
	for end > 0 && blank(ls[end-1].text) {
		end--
	}
	return ls[:end]
}

// decodeAny parses a file the way site reads its values later. A file without a
// document is the empty mapping, so that an edit may add the first key to it.
func decodeAny(file []byte) (any, error) {
	var v any
	if err := yaml.Unmarshal(file, &v); err != nil {
		return nil, err
	}
	if v == nil {
		return map[string]any{}, nil
	}
	return v, nil
}

// withoutMods is the parsed file with the mods list at its top taken out. Every
// other key, a nested one named mods included, stays and is compared as it is.
func withoutMods(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if k == "mods" {
				continue
			}
			out[k] = val
		}
		return out
	case map[any]any:
		// yaml gives this map for a file with a key that is not a string.
		out := make(map[any]any, len(t))
		for k, val := range t {
			if s, ok := k.(string); ok && s == "mods" {
				continue
			}
			out[k] = val
		}
		return out
	}
	return v
}

// refsOf is the mods list at the top of a file, read as site reads it: a local name
// keeps the characters it has, so it is not read through the generic values above.
func refsOf(file []byte) ([]site.ModRef, error) {
	var doc struct {
		Mods []site.ModRef `yaml:"mods"`
	}
	if err := yaml.Unmarshal(file, &doc); err != nil {
		return nil, err
	}
	return doc.Mods, nil
}

// refsOn is the list of the entries that are on.
func refsOn(es []Entry) []site.ModRef {
	var refs []site.ModRef
	for _, e := range es {
		if e.On {
			refs = append(refs, e.Ref)
		}
	}
	return refs
}
