// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// Values is what a file says about the settings: Own for every setting that it
// holds, and Off for the commented-out quiet hours that it keeps. A value that its
// kind cannot hold is an error, because an edit of the file has to keep what the
// file says.
func Values(file []byte, instance bool) (map[string]Value, error) {
	return settings(file, instance, false)
}

// Settings is Values for a page: a value that its kind cannot hold is the text that
// the file says, so that the page shows it as it is instead of refusing the file.
func Settings(file []byte, instance bool) (map[string]Value, error) {
	return settings(file, instance, true)
}

// settings is Values and Settings: lenient reports a value that its kind cannot hold
// as the text of the file instead of refusing it.
func settings(file []byte, instance, lenient bool) (map[string]Value, error) {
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
		raw, err := valueJSON(f, s.value, lenient)
		if err != nil {
			return nil, err
		}
		if raw != nil {
			out[f.Path] = Value{Own: raw}
		}
	}
	vals, _, err := d.offQuietHours(instance)
	if err != nil {
		return nil, err
	}
	if off := lastOff(vals); off != nil {
		v := out[quietHours]
		v.Off = off
		out[quietHours] = v
	}
	return out, nil
}

// valueJSON is nodeJSON, with the text of the file for a value that its kind cannot
// hold when the page is lenient about it.
func valueJSON(f Field, n *yaml.Node, lenient bool) (json.RawMessage, error) {
	raw, err := nodeJSON(f, n)
	if err == nil || !lenient || n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return raw, err
	}
	return json.Marshal(n.Value)
}

// nodeJSON is the value of a node as Values reports the field, nil for a key that
// holds nothing. It decodes the node into the type that dzo reads it as, so that a
// file that dzo loads never blocks an edit of another setting of the file.
func nodeJSON(f Field, n *yaml.Node) (json.RawMessage, error) {
	if n.Tag == "!!null" {
		return nil, nil
	}
	not := unsafe(f.Path + " is not " + kindName(f.Kind))
	switch f.Kind {
	case KindTimes, KindRanges:
		var ls []string
		if err := n.Decode(&ls); err != nil {
			return nil, not
		}
		return json.Marshal(ls)
	case KindDuration:
		var d site.Duration
		if err := n.Decode(&d); err != nil {
			return nil, unsafe(f.Path + ": " + strings.TrimPrefix(err.Error(), "site: "))
		}
		return json.Marshal(durationText(d.Std()))
	case KindMinutes, KindMinute:
		var v int
		if err := n.Decode(&v); err != nil {
			return nil, not
		}
		return json.Marshal(v)
	case KindBool:
		var v bool
		if err := n.Decode(&v); err != nil {
			return nil, not
		}
		return json.Marshal(v)
	case KindText, KindPolicy:
		var v string
		if err := n.Decode(&v); err != nil {
			return nil, not
		}
		return json.Marshal(v)
	}
	return nil, unsafe(f.Path + " has a kind that this editor does not know")
}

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

// offQuietHours are the values of the commented-out quiet_hours lines of the file's
// updates block, and the line of each, in the order of the file.
func (d *doc) offQuietHours(instance bool) ([]json.RawMessage, []int, error) {
	full := append(basePath(instance), "updates")
	c := d.chain(full)
	if len(c) != len(full) {
		// A block that the file does not have keeps no quiet hours line either.
		return nil, nil, nil
	}
	var vals []json.RawMessage
	var at []int
	for k := c[len(c)-1].key.Line; k < d.end(c, len(c)-1) && k < len(d.lines); k++ {
		v, ok, err := commentedQuietHours(d.lines[k].text)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			vals, at = append(vals, v), append(at, k)
		}
	}
	return vals, at, nil
}

// lastOff is the value of the last of these commented-out quiet hours, nil without one.
func lastOff(vals []json.RawMessage) json.RawMessage {
	if len(vals) == 0 {
		return nil
	}
	return vals[len(vals)-1]
}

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

// isEmptyList says whether a value is a list without entries, or nothing at all.
func isEmptyList(n *yaml.Node) bool {
	return n.Tag == "!!null" || n.Kind == yaml.SequenceNode && len(n.Content) == 0
}
