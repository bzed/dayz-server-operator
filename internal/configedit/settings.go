// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Value is what a file says about one setting. Own is the value of the setting in
// the file, nil when it holds none; Off is the value of a commented-out line, which
// quiet hours have and no other setting.
type Value struct {
	Own json.RawMessage
	Off json.RawMessage
}

// setting is one edit of a setting, parsed.

// setting is one edit of a setting, parsed.
type setting struct {
	field Field
	val   any             // the value in the form the document holds it
	text  string          // the value as the file writes it
	own   json.RawMessage // the value as Values reports it
}

// parseEdits parses the values of the set edits of a save; every other edit is nil.

// parseEdits parses the values of the set edits of a save; every other edit is nil.
func parseEdits(edits []Edit) ([]*setting, error) {
	out := make([]*setting, len(edits))
	for i, e := range edits {
		if !e.isSetting() || e.Action != Set {
			continue
		}
		f, ok := fieldOf(e.Setting)
		if !ok {
			return nil, &FieldError{Index: i, Field: e.Setting, Text: "unknown setting"}
		}
		v, err := parseValue(f, e.Value)
		if err != nil {
			return nil, &FieldError{Index: i, Field: f.Path, Text: err.Error()}
		}
		out[i] = &setting{field: f, val: v, text: valueText(f.Kind, v), own: ownJSON(f.Kind, v)}
	}
	return out, nil
}

// doc is a file of settings: its lines and the YAML mapping that they hold.

// doc is a file of settings: its lines and the YAML mapping that they hold.
type doc struct {
	bom   string
	lines []line
	root  *yaml.Node // nil for a file without content
}

// basePath is where the settings of a file live: below defaults: in site.yaml, at
// the top of an instance file.

// basePath is where the settings of a file live: below defaults: in site.yaml, at
// the top of an instance file.
func basePath(instance bool) []string {
	if instance {
		return nil
	}
	return []string{"defaults"}
}

// parseDoc reads a file and the settings in it. It refuses a file whose lines an
// edit of one setting cannot keep: one that no YAML reads, one with a value that
// an edit could not carry, and one with two documents or a key twice.

// parseDoc reads a file and the settings in it. It refuses a file whose lines an
// edit of one setting cannot keep: one that no YAML reads, one with a value that
// an edit could not carry, and one with two documents or a key twice.
func parseDoc(file []byte) (*doc, error) {
	bom, lines, err := plainLines(file)
	if err != nil {
		return nil, err
	}
	root, err := document(file)
	if err != nil {
		return nil, err
	}
	if root != nil {
		switch {
		case root.Kind != yaml.MappingNode:
			return nil, unsafe("the file is not a mapping of settings")
		case root.Style&yaml.FlowStyle != 0:
			return nil, unsafe("the file is written in flow style")
		case !scalarKeys(root):
			return nil, unsafe("the file has a key that is not a name")
		}
		if dup, ok := dupKey(root); ok {
			return nil, unsafe("the file has more than one " + strconv.Quote(dup) + " key")
		}
		if err := plainValues(root); err != nil {
			return nil, err
		}
	}
	return &doc{bom: bom, lines: lines, root: root}, nil
}

// plainValues refuses a value that an edit of one setting cannot keep in place: an
// anchor or an alias, a merge key, and a flow mapping over several lines.

// plainValues refuses a value that an edit of one setting cannot keep in place: an
// anchor or an alias, a merge key, and a flow mapping over several lines.
func plainValues(n *yaml.Node) error {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return unsafe("the file has an anchor or an alias")
	}
	switch n.Kind {
	case yaml.MappingNode:
		if n.Style&yaml.FlowStyle != 0 && lastLine(n) != n.Line {
			return unsafe("a flow mapping goes over several lines")
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Kind == yaml.ScalarNode && n.Content[i].Value == "<<" {
				return unsafe("the file has a merge key")
			}
		}
	}
	for _, c := range n.Content {
		if err := plainValues(c); err != nil {
			return err
		}
	}
	return nil
}

// step is one key of a path with the mapping that holds it and the value that the
// file gives it.

// step is one key of a path with the mapping that holds it and the value that the
// file gives it.
type step struct{ parent, key, value *yaml.Node }

// chain is the step of every prefix of path that the file has.

// chain is the step of every prefix of path that the file has.
func (d *doc) chain(path []string) []step {
	if d.root == nil {
		return nil
	}
	var out []step
	m := d.root
	for _, name := range path {
		k, v, n := mappingKey(m, name)
		if n != 1 {
			return out
		}
		out = append(out, step{parent: m, key: k, value: v})
		if v.Kind != yaml.MappingNode {
			return out
		}
		m = v
	}
	return out
}

// at is the step of path, false when the file does not have the whole of it.

// at is the step of path, false when the file does not have the whole of it.
func (d *doc) at(path []string) (step, bool) {
	c := d.chain(path)
	if len(c) != len(path) {
		return step{}, false
	}
	return c[len(c)-1], true
}

// has says whether the file has the whole of path.

// has says whether the file has the whole of path.
func (d *doc) has(path []string) bool {
	_, ok := d.at(path)
	return ok
}

// nextKeyLine is the line (0-based) of the key that follows the key of s in its
// mapping, false when s is the last key of it.

// nextKeyLine is the line (0-based) of the key that follows the key of s in its
// mapping, false when s is the last key of it.
func nextKeyLine(s step) (int, bool) {
	for i := 0; i+1 < len(s.parent.Content); i += 2 {
		if s.parent.Content[i] == s.key && i+3 < len(s.parent.Content) {
			return s.parent.Content[i+2].Line - 1, true
		}
	}
	return 0, false
}

// end is the line (0-based, exclusive) where the block below the key of c[i] ends:
// at the next key of the same mapping, or where the block of its parent ends.

// end is the line (0-based, exclusive) where the block below the key of c[i] ends:
// at the next key of the same mapping, or where the block of its parent ends.
func (d *doc) end(c []step, i int) int {
	start := c[i].key.Line - 1
	if next, ok := nextKeyLine(c[i]); ok {
		if next > start {
			return next
		}
		// The key below it is on the same line: a mapping in one line, and the block
		// of a key of it is that line.
		return start + 1
	}
	if i == 0 {
		return len(d.lines)
	}
	return d.end(c, i-1)
}

// childIndent is the indentation of the keys in the block below the key of c[i]; a
// block that holds nothing takes two spaces more than its key.

// childIndent is the indentation of the keys in the block below the key of c[i]; a
// block that holds nothing takes two spaces more than its key.
func (d *doc) childIndent(c []step, i int) int {
	if v := c[i].value; v.Kind == yaml.MappingNode && len(v.Content) > 0 {
		return indentOf(d.lines[v.Content[0].Line-1].text)
	}
	return indentOf(d.lines[c[i].key.Line-1].text) + 2
}

// Values is what a file says about the settings: Own for every setting that it
// holds, and Off for the commented-out quiet hours that it keeps.

// editSetting applies one setting edit to a file. idx is the place of the edit in
// the list, def the values that the site defaults hold after this save.
func editSetting(old []byte, instance bool, idx int, e Edit, s *setting, def map[string]Value) ([]byte, error) {
	d, err := parseDoc(old)
	if err != nil {
		return nil, err
	}
	cur, err := Values(old, instance)
	if err != nil {
		return nil, err
	}
	setting := e.Setting
	if setting == "" {
		setting = quietHours
	}
	var ls []line
	want := Value{Off: cur[setting].Off}
	switch e.Action {
	case Set:
		if s == nil {
			return nil, errors.New("configedit: the edit has no value")
		}
		if bytes.Equal(cur[s.field.Path].Own, s.own) {
			// The value is in the file already: nothing changes, and nothing fails.
			return old, nil
		}
		if e.Instance != "" && isZeroValue(s.field, s.val) {
			if err := cannotWin(idx, s, def); err != nil {
				return nil, err
			}
		}
		if ls, err = d.setValue(append(basePath(instance), strings.Split(s.field.Path, ".")...), s.text); err != nil {
			return nil, err
		}
		want.Own = s.own
	case Reset:
		if cur[setting].Own == nil {
			return old, nil
		}
		if ls, err = d.resetValue(append(basePath(instance), strings.Split(setting, ".")...)); err != nil {
			return nil, err
		}
	case QuietOff:
		if ls, err = d.quietOff(instance, def); err != nil {
			return nil, err
		}
		want.Own = nil
		if instance && quietHoursSet(def) {
			want.Own = json.RawMessage("[]")
		}
		want.Off = cur[quietHours].Own
	case QuietOn:
		off, at, err := d.offQuietHours(instance)
		if err != nil {
			return nil, err
		}
		if at < 0 || off == nil {
			return nil, &GoneError{Setting: quietHours}
		}
		if ls, err = d.quietOn(instance, at, idx); err != nil {
			return nil, err
		}
		want.Own, want.Off = off, nil
	}
	next := d.bytes(ls)
	if err := checkSetting(old, next, instance, strings.Split(setting, "."), want); err != nil {
		return nil, err
	}
	return next, nil
}

// cannotWin refuses a value that site reads as "not set" while the site default of
// the setting is set: the default would win and the person's change would be lost
// (G7). restart_minute and the lists are no such values.

// cannotWin refuses a value that site reads as "not set" while the site default of
// the setting is set: the default would win and the person's change would be lost
// (G7). restart_minute and the lists are no such values.
func cannotWin(idx int, s *setting, def map[string]Value) error {
	raw := def[s.field.Path].Own
	if len(raw) == 0 {
		return nil
	}
	other, err := parseValue(s.field, raw)
	if err != nil || isZeroValue(s.field, other) {
		return nil
	}
	return &FieldError{Index: idx, Field: s.field.Path, Text: fmt.Sprintf(
		"the site default is %s, and a server cannot set %s against it",
		valueWord(s.field, raw), valueWord(s.field, s.own))}
}

// valueWord is a value as a person reads it in an error: a duration as 1h30m, a text
// in the quotes of the file, a number as it is.

// valueWord is a value as a person reads it in an error: a duration as 1h30m, a text
// in the quotes of the file, a number as it is.
func valueWord(f Field, raw json.RawMessage) string {
	if f.Kind == KindDuration {
		if v, err := parseValue(f, raw); err == nil {
			d, _ := v.(time.Duration)
			return durationText(d)
		}
	}
	return strings.TrimSpace(string(raw))
}

// quietHoursSet says whether the site defaults hold quiet hours that count, so that
// a server that switches its own off has to say so.

// quietHoursSet says whether the site defaults hold quiet hours that count, so that
// a server that switches its own off has to say so.
func quietHoursSet(def map[string]Value) bool {
	raw := def[quietHours].Own
	if len(raw) == 0 {
		return false
	}
	var ls []string
	if err := json.Unmarshal(raw, &ls); err != nil {
		return false
	}
	return len(ls) > 0
}

// setValue writes a new value for one setting.

// bytes is the file again, with the terminator of every line as the file has it.
func (d *doc) bytes(ls []line) []byte {
	if len(ls) > 0 {
		for i := 0; i < len(ls)-1; i++ {
			if ls[i].eol == "" {
				ls[i].eol = d.eol()
			}
		}
		last := len(ls) - 1
		switch {
		case !d.trailingNL() && ls[last].text != "":
			ls[last].eol = ""
		case ls[last].eol == "":
			ls[last].eol = d.eol()
		}
	}
	return joinLines(d.bom, ls)
}

// trailingNL says whether the file ends with a line terminator; a new file does.

// trailingNL says whether the file ends with a line terminator; a new file does.
func (d *doc) trailingNL() bool {
	if len(d.lines) == 0 {
		return true
	}
	return d.lines[len(d.lines)-1].eol != ""
}

// eol is the line terminator that the file uses.

// eol is the line terminator that the file uses.
func (d *doc) eol() string {
	for _, l := range d.lines {
		if l.eol != "" {
			return l.eol
		}
	}
	return lf
}

// checkSetting is the net below a settings edit. It reads the old file and the
// result and requires the result to be the old file with exactly this setting
// changed, to hold the value that the edit wants, to keep every other setting and
// every line that does not belong to the setting as it was.
