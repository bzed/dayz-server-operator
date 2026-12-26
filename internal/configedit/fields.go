// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bzed/dayz-server-operator/internal/product"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// Kind is the type of one setting: it says what the JSON of Value holds and what
// the file may say.
type Kind string

const (
	KindTimes    Kind = "times"    // ["00:30", "Mon,Thu 16:00"]: restarts.schedule
	KindRanges   Kind = "ranges"   // ["18:00-24:00"]: quiet_hours and window
	KindDuration Kind = "duration" // "1h30m"
	KindMinutes  Kind = "minutes"  // 30, a countdown in minutes
	KindMinute   Kind = "minute"   // 30, a minute of the hour
	KindBool     Kind = "bool"
	KindText     Kind = "text"
	KindPolicy   Kind = "policy" // auto, notify or manual
)

// The limits of one save.
const (
	maxEdits       = 200     // edits in one save
	maxList        = 48      // times or ranges in one setting
	maxMinutes     = 24 * 60 // the longest countdown, as jobs.Timeline takes it
	maxDuration    = 30 * 24 * time.Hour
	maxSettingText = 400 // bytes, as jobs.MaxText takes it
)

// Field is one setting that the web interface shows: where it is in the file, and
// what it holds.
type Field struct {
	Path string `json:"path"` // the key path below the settings, e.g. "updates.restart_announce.kick"
	Kind Kind   `json:"kind"`
	// Advanced marks the settings behind the details of the page.
	Advanced bool `json:"advanced,omitempty"`
}

// fields are the settings in the order of the page: the restarts first, then the
// update rules, then the countdown of an update restart.
var fields = []Field{
	{Path: "restarts.schedule", Kind: KindTimes},
	{Path: "restarts.announce.minutes", Kind: KindMinutes},
	{Path: "restarts.announce.lock", Kind: KindMinutes},
	{Path: "restarts.announce.kick", Kind: KindMinutes},
	{Path: "restarts.announce.text", Kind: KindText, Advanced: true},
	{Path: "updates.policy", Kind: KindPolicy},
	{Path: "updates.quiet_hours", Kind: KindRanges},
	{Path: "updates.min_restart_interval", Kind: KindDuration},
	{Path: "updates.window", Kind: KindRanges, Advanced: true},
	{Path: "updates.check_interval", Kind: KindDuration, Advanced: true},
	{Path: "updates.batch_delay", Kind: KindDuration, Advanced: true},
	{Path: "updates.max_delay", Kind: KindDuration, Advanced: true},
	{Path: "updates.restart_minute", Kind: KindMinute, Advanced: true},
	{Path: "updates.apply_with_scheduled_restart", Kind: KindBool, Advanced: true},
	{Path: "updates.restart_announce.minutes", Kind: KindMinutes},
	{Path: "updates.restart_announce.lock", Kind: KindMinutes},
	{Path: "updates.restart_announce.kick", Kind: KindMinutes},
	{Path: "updates.restart_announce.text", Kind: KindText, Advanced: true},
}

// Fields is the settings that a page shows, in the order of the page.
func Fields() []Field { return slices.Clone(fields) }

// fieldOf is the field with the path of an edit, false for an unknown setting.
func fieldOf(path string) (Field, bool) {
	for _, f := range fields {
		if f.Path == path {
			return f, true
		}
	}
	return Field{}, false
}

// quietHours is the setting that quiet_off and quiet_on change.
const quietHours = "updates.quiet_hours"

// settingNames are the names of the settings in a commit message.
var settingNames = map[string]string{
	"restarts.schedule":                    "restart schedule",
	"restarts.announce.minutes":            "restart announcement minutes",
	"restarts.announce.lock":               "restart announcement lock",
	"restarts.announce.kick":               "restart announcement kick",
	"restarts.announce.text":               "restart announcement text",
	"updates.policy":                       "update policy",
	"updates.quiet_hours":                  "quiet hours",
	"updates.min_restart_interval":         "minimum restart interval",
	"updates.window":                       "update window",
	"updates.check_interval":               "check interval",
	"updates.batch_delay":                  "batch delay",
	"updates.max_delay":                    "maximum delay",
	"updates.restart_minute":               "update restart minute",
	"updates.apply_with_scheduled_restart": "apply with a scheduled restart",
	"updates.restart_announce.minutes":     "update restart announcement minutes",
	"updates.restart_announce.lock":        "update restart announcement lock",
	"updates.restart_announce.kick":        "update restart announcement kick",
	"updates.restart_announce.text":        "update restart announcement text",
}

// settingName is how a commit message names a setting.
func settingName(path string) string {
	if name, ok := settingNames[path]; ok {
		return name
	}
	return path
}

// FieldError says that one edit of a save is not one that the files can take.
// Index is its place in the list of edits, from 0; Field is the setting or
// "instance".
type FieldError struct {
	Index int
	Field string
	Text  string
}

func (e *FieldError) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("edit %d: %s", e.Index+1, e.Text)
	}
	return fmt.Sprintf("edit %d: %s: %s", e.Index+1, e.Field, e.Text)
}

// MissingError says that the server an edit names is not in the site any more: the
// commit under review is older than the one that removed it.
type MissingError struct{ Name string }

func (e *MissingError) Error() string { return e.Name + " is not in the site any more" }

// Validate checks every edit alone: the number of edits, the form of the server
// name, the action and the value of the setting. It needs no file; the checks
// across the values of a file are in ApplyAll.
func Validate(edits []Edit) error {
	if len(edits) > maxEdits {
		return &FieldError{Index: maxEdits, Text: fmt.Sprintf("at most %d edits in one save, got %d", maxEdits, len(edits))}
	}
	for i, e := range edits {
		if err := validateEdit(i, e); err != nil {
			return err
		}
	}
	return nil
}

// validateEdit is Validate for one edit.
func validateEdit(i int, e Edit) error {
	if e.Instance != "" {
		if err := validName(e.Instance); err != nil {
			return &FieldError{Index: i, Field: "instance", Text: err.Error()}
		}
	}
	if e.isSetting() {
		return validateSetting(i, e)
	}
	switch e.Action {
	case ModAdd, ModRemove, ModOff, ModOn, ModMove:
	default:
		return &FieldError{Index: i, Field: "action", Text: fmt.Sprintf("unknown action %q", e.Action)}
	}
	if e.Instance == "" {
		return &FieldError{Index: i, Field: "instance", Text: "a mod edit needs a server"}
	}
	if e.N < 0 || e.To < 0 {
		return &FieldError{Index: i, Field: "n", Text: "an entry and a place start at 0"}
	}
	return nil
}

// validateSetting is validateEdit for an edit of a setting.
func validateSetting(i int, e Edit) error {
	switch e.Action {
	case QuietOff, QuietOn:
		if e.Setting != "" && e.Setting != quietHours {
			return &FieldError{Index: i, Field: e.Setting, Text: "only quiet hours can be switched off and on"}
		}
		return nil
	case Reset:
		if _, ok := fieldOf(e.Setting); !ok {
			return &FieldError{Index: i, Field: e.Setting, Text: "unknown setting"}
		}
		return nil
	default: // Set
		f, ok := fieldOf(e.Setting)
		if !ok {
			return &FieldError{Index: i, Field: e.Setting, Text: "unknown setting"}
		}
		if _, err := parseValue(f, e.Value); err != nil {
			return &FieldError{Index: i, Field: f.Path, Text: err.Error()}
		}
		return nil
	}
}

// validName says whether a name can be a server below instances/. The name becomes
// a path and a unit name, so it holds no path separator, does not start with a "."
// or a "-", and is none of the names that site keeps for its own units.
func validName(name string) error {
	switch {
	case name == "":
		return errors.New("a server needs a name")
	case strings.ContainsAny(name, `/\`):
		return fmt.Errorf("%q must not hold a path separator", name)
	case strings.HasPrefix(name, "."), strings.HasPrefix(name, "-"):
		return fmt.Errorf("%q must not start with %q", name, name[:1])
	case strings.HasPrefix(name, "job@"), strings.HasPrefix(name, "apply@"):
		return fmt.Errorf("%q must not start with %q", name, name[:4])
	case name == "watchdog":
		return fmt.Errorf("%q is the name of the watchdog unit", name)
	}
	return nil
}

// parseValue reads the JSON value of a set edit as the kind of its field, and
// refuses a value that the file could not hold or that site would not take.
func parseValue(f Field, raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, errors.New("the edit has no value")
	}
	switch f.Kind {
	case KindTimes, KindRanges:
		var ls []string
		if err := json.Unmarshal(raw, &ls); err != nil {
			return nil, errors.New(`want a list of strings, like ["18:00-24:00"]`)
		}
		if len(ls) > maxList {
			return nil, fmt.Errorf("at most %d of them, got %d", maxList, len(ls))
		}
		for _, s := range ls {
			if f.Kind == KindTimes {
				if _, err := site.ParseRestartTime(s); err != nil {
					return nil, err
				}
				continue
			}
			if _, _, err := product.ParseRange(s); err != nil {
				return nil, err
			}
		}
		return ls, nil
	case KindDuration:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New(`want a duration as a string, like "1h30m"`)
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("%q is not a duration, like \"1h30m\"", s)
		}
		if d < 0 || d > maxDuration {
			return nil, fmt.Errorf("%s is not between 0 and 30 days", d)
		}
		return d, nil
	case KindMinutes, KindMinute:
		var n int
		if err := json.Unmarshal(raw, &n); err != nil {
			return nil, errors.New("want a whole number")
		}
		limit := maxMinutes
		if f.Kind == KindMinute {
			limit = 59
		}
		if n < 0 || n > limit {
			return nil, fmt.Errorf("%d is not between 0 and %d", n, limit)
		}
		return n, nil
	case KindBool:
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return nil, errors.New("want true or false")
		}
		return b, nil
	case KindText:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New("want a text")
		}
		if err := validText(s); err != nil {
			return nil, err
		}
		return s, nil
	case KindPolicy:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, errors.New("want a policy as a string")
		}
		switch site.UpdatePolicy(s) {
		case "", site.PolicyAuto, site.PolicyNotify, site.PolicyManual:
			return s, nil
		}
		return nil, fmt.Errorf("%q is not a policy (auto, notify or manual)", s)
	}
	return nil, fmt.Errorf("unknown kind %q", f.Kind)
}

// validText checks a text the way jobs.Timeline.Validate checks a message: one
// line of printable characters, valid UTF-8, at most 400 bytes.
func validText(s string) error {
	if len(s) > maxSettingText {
		return fmt.Errorf("the text has %d bytes, at most %d", len(s), maxSettingText)
	}
	if !utf8.ValidString(s) {
		return errors.New("the text is not valid UTF-8")
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || !unicode.IsPrint(r) {
			return errors.New("the text has a control character or a line break")
		}
	}
	return nil
}

// valueText is a value as the file writes it: a list in flow style with double
// quotes, a duration as 1h30m, a text in double quotes, a policy as its word.
func valueText(kind Kind, v any) string {
	switch kind {
	case KindTimes, KindRanges:
		ls, _ := v.([]string)
		quoted := make([]string, len(ls))
		for i, s := range ls {
			quoted[i] = quote(s)
		}
		return "[" + strings.Join(quoted, ", ") + "]"
	case KindDuration:
		d, _ := v.(time.Duration)
		return durationText(d)
	case KindMinutes, KindMinute:
		n, _ := v.(int)
		return strconv.Itoa(n)
	case KindBool:
		return strconv.FormatBool(v == true)
	case KindText:
		s, _ := v.(string)
		return quote(s)
	case KindPolicy:
		s, _ := v.(string)
		if s == "" {
			return `""`
		}
		return s
	}
	return ""
}

// quote writes a string as a YAML double-quoted scalar that reads back as the same
// string: the two characters that a double-quoted scalar escapes.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// durationText writes a duration the way the files write it: 1h30m, 12h, 15m, 30s.
func durationText(d time.Duration) string {
	if d < 0 {
		// site reads a negative duration too: -5m is five minutes before now.
		return "-" + durationText(-d)
	}
	if d == 0 {
		return "0s"
	}
	var b strings.Builder
	if h := d / time.Hour; h > 0 {
		fmt.Fprintf(&b, "%dh", h)
		d -= h * time.Hour
	}
	if m := d / time.Minute; m > 0 {
		fmt.Fprintf(&b, "%dm", m)
		d -= m * time.Minute
	}
	if d > 0 {
		b.WriteString(d.String())
	}
	return b.String()
}

// ownJSON is a value as Values reports it, so that an edit can compare the value
// that the file holds with the one that it wants.
func ownJSON(kind Kind, v any) json.RawMessage {
	if kind == KindDuration {
		d, _ := v.(time.Duration)
		v = durationText(d)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		// A value from parseValue always marshals; a nil here would only hide that.
		return nil
	}
	return raw
}

// isZeroValue says whether a value counts as "not set" in the file: site fills a
// zero value of a server from the site defaults. restart_minute and the lists
// are the exceptions that fillZero does not read as "not set".
func isZeroValue(f Field, v any) bool {
	switch f.Kind {
	case KindBool:
		return v == false
	case KindMinutes:
		n, _ := v.(int)
		return n == 0
	case KindDuration:
		d, _ := v.(time.Duration)
		return d == 0
	case KindText, KindPolicy:
		s, _ := v.(string)
		return s == ""
	}
	return false
}
