// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Texts is a value of a setting as the fields of the form show it: one line for every
// entry of a list, and one for the other kinds. A value that its kind cannot hold is the
// text that the file says, with the reason why it is no value: the page shows it as it
// is, and nobody's edit of another setting is lost over it.
func Texts(f Field, raw json.RawMessage) (lines []string, problem string) {
	if len(raw) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, "" // the setting says nothing
	}
	v, err := parseValue(f, raw)
	if err != nil {
		return []string{plainText(raw)}, f.Path + " is not " + kindName(f.Kind)
	}
	switch f.Kind {
	case KindTimes, KindRanges:
		ls, _ := v.([]string)
		if len(ls) == 0 {
			return nil, ""
		}
		return ls, ""
	case KindDuration:
		d, _ := v.(time.Duration)
		return []string{durationText(d)}, ""
	case KindMinutes, KindMinute:
		n, _ := v.(int)
		return []string{strconv.Itoa(n)}, ""
	case KindBool:
		return []string{strconv.FormatBool(v == true)}, ""
	case KindText, KindPolicy:
		s, _ := v.(string)
		return []string{s}, ""
	}
	return nil, ""
}

// plainText is a value that its kind cannot hold as the file or the page writes it.
func plainText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// FromTexts makes the value of a setting out of what a person typed into the fields of
// the form: one text per entry of a list, and one for the other kinds. It reads them with
// the same parser as an edit, so that what the page sends is a value of the kind.
func FromTexts(f Field, texts []string) (json.RawMessage, error) {
	raw, err := jsonOfTexts(f, texts)
	if err != nil {
		return nil, err
	}
	v, err := parseValue(f, raw)
	if err != nil {
		return nil, err
	}
	return ownJSON(f.Kind, v), nil
}

// jsonOfTexts is the JSON of a kind out of what the form sent for it, before the checks
// of the kind.
func jsonOfTexts(f Field, texts []string) (json.RawMessage, error) {
	if f.Kind == KindTimes || f.Kind == KindRanges {
		ls := make([]string, 0, len(texts))
		for _, t := range texts {
			if t = strings.TrimSpace(t); t != "" {
				ls = append(ls, t)
			}
		}
		if len(ls) > maxList {
			return nil, fmt.Errorf("at most %d of them, got %d", maxList, len(ls))
		}
		return json.Marshal(ls)
	}
	var text string
	if len(texts) > 0 {
		text = texts[0]
	}
	switch f.Kind {
	case KindMinutes, KindMinute:
		n, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil {
			return nil, errors.New("want a whole number")
		}
		return json.Marshal(n)
	case KindBool:
		switch strings.TrimSpace(text) {
		case "true", "on", "1", "yes":
			return json.Marshal(true)
		}
		return json.Marshal(false)
	case KindText:
		return json.Marshal(text) // a text keeps its spaces: they are its own
	}
	return json.Marshal(strings.TrimSpace(text))
}

// SameValue says whether two values of a setting are the same value, also when the file or
// a person writes it another way: 90m and 1h30m are one value, and so are ranges with
// spaces around them. A value that its kind cannot hold is compared as the text it is.
func SameValue(f Field, a, b json.RawMessage) bool {
	if f.Kind == KindTimes || f.Kind == KindRanges {
		return sameList(a, b)
	}
	av, aerr := parseValue(f, a)
	bv, berr := parseValue(f, b)
	if aerr != nil || berr != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return string(ownJSON(f.Kind, av)) == string(ownJSON(f.Kind, bv))
}

// sameList says whether two values of a list hold the same entries, whatever the spaces
// around them are. An entry that no parser reads is compared as it stands.
func sameList(a, b json.RawMessage) bool {
	var al, bl []string
	if json.Unmarshal(a, &al) != nil || json.Unmarshal(b, &bl) != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return slices.Equal(trimmed(al), trimmed(bl))
}

// trimmed is a list of times or ranges without the spaces around its entries, nil when it
// has no entry.
func trimmed(ls []string) []string {
	var out []string
	for _, s := range ls {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
