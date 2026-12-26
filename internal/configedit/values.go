// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Values is what a file says about the settings: Own for every setting that it
// holds, and Off for the commented-out quiet hours that it keeps.
func Values(file []byte, instance bool) (map[string]Value, error) {
	d, err := parseDoc(file)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Value, len(fields))
	for _, f := range fields {
		s, ok := d.at(append(basePath(instance), strings.Split(f.Path, ".")...))
		if !ok {
			continue
		}
		raw, err := nodeJSON(f, s.value)
		if err != nil {
			return nil, err
		}
		if raw != nil {
			out[f.Path] = Value{Own: raw}
		}
	}
	off, _, err := d.offQuietHours(instance)
	if err != nil {
		return nil, err
	}
	if off != nil {
		v := out[quietHours]
		v.Off = off
		out[quietHours] = v
	}
	return out, nil
}

// nodeJSON is the value of a node as Values reports the field, nil for a key that
// holds nothing.

// nodeJSON is the value of a node as Values reports the field, nil for a key that
// holds nothing.
func nodeJSON(f Field, n *yaml.Node) (json.RawMessage, error) {
	if n.Tag == "!!null" {
		return nil, nil
	}
	not := unsafe(f.Path + " is not " + kindName(f.Kind))
	switch f.Kind {
	case KindTimes, KindRanges:
		if n.Kind != yaml.SequenceNode {
			return nil, not
		}
		ls := make([]string, 0, len(n.Content))
		for _, c := range n.Content {
			if c.Tag != "!!str" {
				return nil, not
			}
			ls = append(ls, c.Value)
		}
		return json.Marshal(ls)
	case KindDuration:
		if n.Tag != "!!str" {
			return nil, not
		}
		d, err := parseDuration(n.Value)
		if err != nil {
			return nil, unsafe(f.Path + ": " + err.Error())
		}
		return json.Marshal(durationText(d))
	case KindMinutes, KindMinute:
		if n.Tag != "!!int" {
			return nil, not
		}
		var v int
		if err := n.Decode(&v); err != nil {
			return nil, not
		}
		return json.Marshal(v)
	case KindBool:
		if n.Tag != "!!bool" {
			return nil, not
		}
		var v bool
		if err := n.Decode(&v); err != nil {
			return nil, not
		}
		return json.Marshal(v)
	case KindText, KindPolicy:
		if n.Tag != "!!str" {
			return nil, not
		}
		return json.Marshal(n.Value)
	}
	return nil, unsafe(f.Path + " has a kind that this editor does not know")
}

// kindName is what a kind holds, for the message about a value of the wrong type.

// kindName is what a kind holds, for the message about a value of the wrong type.
func kindName(k Kind) string {
	switch k {
	case KindTimes:
		return "a list of times"
	case KindRanges:
		return "a list of ranges"
	case KindDuration:
		return "a duration"
	case KindMinutes:
		return "a number of minutes"
	case KindMinute:
		return "a minute of the hour"
	case KindBool:
		return "true or false"
	case KindText:
		return "a text"
	case KindPolicy:
		return "a policy"
	}
	return "a value of this kind"
}

// parseDuration reads a duration the way site reads one.

// parseDuration reads a duration the way site reads one.
func parseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration", s)
	}
	return d, nil
}

// offQuietHours is the value of the last commented-out quiet_hours line of the
// file's updates block, and the line of it; -1 when the file has none.

// offQuietHours is the value of the last commented-out quiet_hours line of the
// file's updates block, and the line of it; -1 when the file has none.
func (d *doc) offQuietHours(instance bool) (json.RawMessage, int, error) {
	full := append(basePath(instance), "updates")
	c := d.chain(full)
	if len(c) != len(full) {
		// A block that the file does not have keeps no quiet hours line either.
		return nil, -1, nil
	}
	var raw json.RawMessage
	at := -1
	for k := c[len(c)-1].key.Line; k < d.end(c, len(c)-1) && k < len(d.lines); k++ {
		v, ok, err := commentedQuietHours(d.lines[k].text)
		if err != nil {
			return nil, -1, err
		}
		if ok {
			raw, at = v, k
		}
	}
	return raw, at, nil
}

// commentedQuietHours reads a comment line as a switched-off quiet_hours setting.

// commentedQuietHours reads a comment line as a switched-off quiet_hours setting.
func commentedQuietHours(text string) (json.RawMessage, bool, error) {
	body := strings.TrimLeft(text, " ")
	if !strings.HasPrefix(body, "#") {
		return nil, false, nil
	}
	body = strings.TrimLeft(body[1:], " ")
	if !strings.HasPrefix(body, "quiet_hours:") {
		return nil, false, nil
	}
	root, err := document([]byte(body + "\n"))
	if err != nil || root == nil {
		return nil, false, nil
	}
	_, v, n := mappingKey(root, "quiet_hours")
	if n != 1 {
		return nil, false, nil
	}
	raw, err := nodeJSON(Field{Path: quietHours, Kind: KindRanges}, v)
	if err != nil || raw == nil {
		return nil, false, nil
	}
	return raw, true, nil
}

// editSetting applies one setting edit to a file. idx is the place of the edit in
// the list, def the values that the site defaults hold after this save.

// isEmptyList says whether a value is a list without entries, or nothing at all.
func isEmptyList(n *yaml.Node) bool {
	return n.Tag == "!!null" || n.Kind == yaml.SequenceNode && len(n.Content) == 0
}

// bytes is the file again, with the terminator of every line as the file has it.
