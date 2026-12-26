// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"bytes"
	"reflect"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// checkSetting is the net below a settings edit. It reads the old file and the
// result and requires the result to be the old file with exactly this setting
// changed, to hold the value that the edit wants, to keep every other setting and
// every line that does not belong to the setting as it was.
func checkSetting(old, next []byte, instance bool, path []string, want Value) error {
	oldDoc, err := decodeAny(old)
	if err != nil {
		return unsafe("the file cannot be read (" + err.Error() + ")")
	}
	newDoc, err := decodeAny(next)
	if err != nil {
		return unsafe("the change would leave a file that is not valid YAML (" + err.Error() + ")")
	}
	full := append(basePath(instance), path...)
	if !reflect.DeepEqual(prune(oldDoc, full), prune(newDoc, full)) {
		return unsafe("the change would touch another setting of the file")
	}
	newVals, err := Values(next, instance)
	if err != nil {
		return unsafe("the changed file cannot be read (" + err.Error() + ")")
	}
	setting := strings.Join(path, ".")
	if !bytes.Equal(newVals[setting].Own, want.Own) || !bytes.Equal(newVals[setting].Off, want.Off) {
		return unsafe("the change would not leave the value that was asked for")
	}
	return sameOtherSettingLines(old, next, instance, full)
}

// prune takes the value at path out of a parsed document and drops the mappings
// that nothing else is left in, so that the check can compare what is around it.

// prune takes the value at path out of a parsed document and drops the mappings
// that nothing else is left in, so that the check can compare what is around it.
func prune(v any, path []string) any {
	if len(path) == 0 {
		return v
	}
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(m))
	for k, val := range m {
		out[k] = val
	}
	if len(path) == 1 {
		delete(out, path[0])
		return out
	}
	child, ok := out[path[0]]
	if !ok {
		return out
	}
	if next := prune(child, path[1:]); emptyValue(next) {
		delete(out, path[0])
	} else {
		out[path[0]] = next
	}
	return out
}

// emptyValue says whether a parsed value holds nothing.

// emptyValue says whether a parsed value holds nothing.
func emptyValue(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(t) == 0
	case []any:
		return len(t) == 0
	}
	return false
}

// sameOtherSettingLines requires every line that does not belong to the setting to
// be the same, in the same order. A line belongs to it when it is a line of its key,
// of a parent key that the edit adds or removes, or a commented-out line of it.

// sameOtherSettingLines requires every line that does not belong to the setting to
// be the same, in the same order. A line belongs to it when it is a line of its key,
// of a parent key that the edit adds or removes, or a commented-out line of it.
func sameOtherSettingLines(old, next []byte, instance bool, full []string) error {
	oldP, err := parseDoc(old)
	if err != nil {
		return unsafe("the file cannot be read (" + err.Error() + ")")
	}
	newP, err := parseDoc(next)
	if err != nil {
		return unsafe("the changed file cannot be read (" + err.Error() + ")")
	}
	oldRest := linesLeft(oldP, oldP.touched(full, newP))
	newRest := linesLeft(newP, newP.touched(full, oldP))
	if !slices.Equal(oldRest, newRest) {
		return unsafe("the change would touch another line of the file")
	}
	if !endsBlankLines(oldP.lines) && !endsBlankLines(newP.lines) && oldP.trailingNL() != newP.trailingNL() {
		return unsafe("the change would add or drop the last line break of the file")
	}
	return nil
}

// linesLeft is the text of every line that is not one of touched.

// linesLeft is the text of every line that is not one of touched.
func linesLeft(d *doc, touched map[int]bool) []string {
	out := make([]string, 0, len(d.lines))
	for k, l := range d.lines {
		if touched[k] {
			continue
		}
		out = append(out, l.text)
	}
	for len(out) > 0 && blank(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	for len(out) > 0 && blank(out[0]) {
		out = out[1:]
	}
	return out
}

// touched is the lines that belong to the setting at path: its key and value, the
// parent keys that the other file does not have, and the commented-out lines of it.

// touched is the lines that belong to the setting at path: its key and value, the
// parent keys that the other file does not have, and the commented-out lines of it.
func (d *doc) touched(path []string, other *doc) map[int]bool {
	out := map[int]bool{}
	c := d.chain(path)
	for i := range c {
		// A key of a mapping in one line shares its line with the keys around it, so
		// that line belongs to the setting on both sides.
		oneLine := c[i].value.Kind == yaml.MappingNode && lastLine(c[i].value) == c[i].key.Line
		if i < len(path)-1 && !oneLine && other.has(path[:i+1]) {
			continue
		}
		end := lastLine(c[i].value)
		if oneLine || i < len(path)-1 {
			end = d.end(c, i)
		}
		for k := c[i].key.Line - 1; k < end; k++ {
			out[k] = true
		}
	}
	if len(path) == 0 {
		return out
	}
	// The keys of a setting may stand as comments: an edit takes such a line away or
	// brings it back.
	area := d.chain(path[:len(path)-1])
	start, end := 0, len(d.lines)
	if len(area) > 0 {
		start = area[len(area)-1].key.Line
		end = d.end(area, len(area)-1)
	}
	if path[len(path)-1] != "quiet_hours" {
		return out
	}
	for k := start; k < end && k < len(d.lines); k++ {
		if _, ok, err := commentedQuietHours(d.lines[k].text); ok && err == nil {
			out[k] = true
		}
	}
	return out
}

// endsBlankLines says whether a file ends with a line that holds nothing.

// endsBlankLines says whether a file ends with a line that holds nothing.
func endsBlankLines(ls []line) bool {
	return len(ls) == 0 || blank(ls[len(ls)-1].text)
}

// valueEnd is the index just behind the value that starts at col (1-based). In a
// flow mapping the value ends at the comma or the brace that follows it.
