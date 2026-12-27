// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"
)

// settingValue is a value of the kind of a setting that a file can hold, and that holds
// with every other setting of the same file: a countdown of 60 minutes with a lock and a
// kick of 0 is one, in any order.
func settingValue(f Field) json.RawMessage {
	switch f.Kind {
	case KindTimes:
		return json.RawMessage(`["04:00"]`)
	case KindRanges:
		return json.RawMessage(`["18:00-24:00"]`)
	case KindDuration:
		return json.RawMessage(`"30m"`)
	case KindMinutes:
		if f.Path == "restarts.announce.minutes" || f.Path == "updates.restart_announce.minutes" {
			return json.RawMessage("60")
		}
		return json.RawMessage("0")
	case KindMinute:
		return json.RawMessage("30")
	case KindBool:
		return json.RawMessage("true")
	case KindText:
		return json.RawMessage(`"a text"`)
	case KindPolicy:
		return json.RawMessage(`"manual"`)
	}
	return json.RawMessage("null")
}

// TestEveryPairOfSettings sets every ordered pair of settings of an instance file, over the
// forms that a file may have around the block where a new key goes. No pair may tell the
// person to use git: a pair that a countdown cannot take is a *FieldError, and that is right.
func TestEveryPairOfSettings(t *testing.T) {
	const path = "instances/x/instance.yaml"
	forms := map[string]string{
		"no blank line":         "name: x\nupdates:\n  policy: auto\nmods: []\n",
		"a blank line":          "name: x\nupdates:\n  policy: auto\n\nmods: []\n",
		"a comment and a block": "name: x\nupdates:\n  policy: auto\n\n# what the owner wrote\ngroup:\n  key: 1\n",
		"no newline at the end": "name: x\nupdates:\n  policy: auto",
		"CRLF":                  "name: x\r\nupdates:\r\n  policy: auto\r\n\r\nmods: []\r\n",
	}
	fields := Fields()
	for name, file := range forms {
		t.Run(name, func(t *testing.T) {
			read := func(asked string) ([]byte, error) {
				if asked != path {
					return nil, fs.ErrNotExist
				}
				return []byte(file), nil
			}
			for _, first := range fields {
				for _, second := range fields {
					if first.Path == second.Path {
						continue
					}
					edits := []Edit{
						{Instance: "x", Action: Set, Setting: first.Path, Value: settingValue(first)},
						{Instance: "x", Action: Set, Setting: second.Path, Value: settingValue(second)},
					}
					if _, err := ApplyAll(read, edits); err != nil {
						var fieldErr *FieldError
						require.ErrorAs(t, err, &fieldErr, "%s then %s: %v", first.Path, second.Path, err)
					}
				}
			}
		})
	}
}
