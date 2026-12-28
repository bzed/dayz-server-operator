// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"fmt"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"
)

// serverPath is the file of the server "a" of the tests.
var serverPath = serverPathOf("a")

// serverPathOf is the path of a server's file below the site.
func serverPathOf(name string) string { return "instances/" + name + "/instance.yaml" }

// settingsFile is an instance file in the owner's style: the update rules with quiet
// hours on and off, and the schedule.
const settingsFile = `name: livonia
mods:
  - {id: 1559212036}  # Community Framework

updates:
  policy: auto
  #quiet_hours: ["18:00-24:00", "00:00-02:00"]
  quiet_hours: ["15:00-24:00", "00:00-02:00"]            # never restart for updates here
  restart_announce: {minutes: 30, lock: 5, kick: 2, text: "MOD UPDATE! Restart"}
restarts:
  schedule: ["00:30", "06:30"]
  announce:
    minutes: 5
`

// editFileOf runs ApplyAll for one file of the site and returns that file after the
// edits; site is the content of site.yaml, which is where a server's defaults come
// from.
func editFileOf(t *testing.T, siteFile, path, in string, edits []Edit) (string, error) {
	t.Helper()

	files := map[string]string{sitePath: siteFile, path: in}
	out, err := ApplyAll(func(p string) ([]byte, error) {
		b, ok := files[p]
		if !ok {
			return nil, fmt.Errorf("open %s: %w", p, fs.ErrNotExist)
		}
		return []byte(b), nil
	}, edits)
	if err != nil {
		return "", err
	}
	if b, ok := out[path]; ok {
		return string(b), nil
	}
	return in, nil
}

func TestFields(t *testing.T) {
	t.Parallel()

	require.Equal(t, []Field{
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
	}, Fields())
}

func TestSet(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name     string
		in       string
		site     string // the content of site.yaml, "" for none
		setting  string
		value    string // the JSON of the new value; ignored with reset
		action   Action
		defaults bool // the edit is for the site defaults
		want     string
		wantErr  string // a part of the error text
		unsafe   bool
		field    bool
	}{{
		name:    "replace the value on its line, the comment and its column kept",
		in:      "updates:\n  policy: auto  # set by hand\n",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "updates:\n  policy: notify  # set by hand\n",
	}, {
		name:    "a new key goes below a text that the file wraps",
		in:      "updates:\n  restart_announce:\n    text: Server restarts\n      now\n#  policy: auto\n",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "updates:\n  restart_announce:\n    text: Server restarts\n      now\n  policy: notify\n#  policy: auto\n",
	}, {
		name:    "a new key goes below a text block, whose # is no comment",
		in:      "updates:\n  restart_announce:\n    text: >\n      Server restarts\n\n      # now\n\nname: a\n",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "updates:\n  restart_announce:\n    text: >\n      Server restarts\n\n      # now\n  policy: notify\n\nname: a\n",
	}, {
		name:    "a new key goes below a quoted text that the file wraps",
		in:      "updates:\n  restart_announce:\n    text: \"Server restarts\n      now\"  # note\n",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "updates:\n  restart_announce:\n    text: \"Server restarts\n      now\"  # note\n  policy: notify\n",
	}, {
		name:    "replace a text that holds a quote",
		in:      "updates:\n  restart_announce:\n    text: \"Restart\"  # keep\n",
		setting: "updates.restart_announce.text",
		value:   `"MOD UPDATE!"`,
		want:    "updates:\n  restart_announce:\n    text: \"MOD UPDATE!\"  # keep\n",
	}, {
		name:    "replace a value inside a flow mapping",
		in:      "restarts:\n  announce: {minutes: 30, lock: 7, kick: 3}  # note\n",
		setting: "restarts.announce.lock",
		value:   `5`,
		want:    "restarts:\n  announce: {minutes: 30, lock: 5, kick: 3}  # note\n",
	}, {
		name:    "add a key inside a flow mapping",
		in:      "restarts:\n  announce: {minutes: 30, lock: 7, kick: 3}  # note\n",
		setting: "restarts.announce.text",
		value:   `"Restart"`,
		want:    "restarts:\n  announce: {minutes: 30, lock: 7, kick: 3, text: \"Restart\"}  # note\n",
	}, {
		name:    "the first key of a flow mapping",
		in:      "restarts:\n  announce: {lock: 7}\n",
		setting: "restarts.announce.minutes",
		value:   `30`,
		want:    "restarts:\n  announce: {lock: 7, minutes: 30}\n",
	}, {
		name:    "reset a key of a flow mapping",
		in:      "restarts:\n  announce: {minutes: 30, lock: 7}  # note\n",
		setting: "restarts.announce.lock",
		action:  Reset,
		want:    "restarts:\n  announce: {minutes: 30}  # note\n",
	}, {
		name:    "reset the last key of a flow mapping keeps the line with its comment",
		in:      "restarts:\n  announce: {minutes: 30}  # note\n",
		setting: "restarts.announce.minutes",
		action:  Reset,
		want:    "restarts:\n  announce: {}  # note\n",
	}, {
		name:    "reset the last key of a flow mapping removes the line without a comment",
		in:      "updates:\n  restart_announce: {minutes: 30}\n  policy: auto\n",
		setting: "updates.restart_announce.minutes",
		action:  Reset,
		want:    "updates:\n  policy: auto\n",
	}, {
		name:    "add a key behind the last key of a block, a comment below it stays below",
		in:      "updates:\n  policy: auto\n  #quiet_hours: [\"18:00-24:00\"]\n",
		setting: "updates.check_interval",
		value:   `"1h"`,
		want:    "updates:\n  policy: auto\n  check_interval: 1h\n  #quiet_hours: [\"18:00-24:00\"]\n",
	}, {
		name:    "add a key to a block that is empty",
		in:      "updates:\n",
		setting: "updates.batch_delay",
		value:   `"1h30m"`,
		want:    "updates:\n  batch_delay: 1h30m\n",
	}, {
		name:    "add a block that is not there at the end of the file",
		in:      "name: livonia\n",
		setting: "updates.quiet_hours",
		value:   `["18:00-24:00"]`,
		want:    "name: livonia\n\nupdates:\n  quiet_hours: [\"18:00-24:00\"]\n",
	}, {
		name:    "add a missing parent and its key inside a block",
		in:      "restarts:\n  schedule: [\"00:30\"]\n",
		setting: "restarts.announce.minutes",
		value:   `30`,
		want:    "restarts:\n  schedule: [\"00:30\"]\n  announce:\n    minutes: 30\n",
	}, {
		name:     "the site defaults get their key inside defaults:",
		in:       "image: x\ndefaults:\n  stop:\n    method: kill\n",
		site:     "image: x\ndefaults:\n  stop:\n    method: kill\n",
		setting:  "restarts.schedule",
		value:    `["00:30"]`,
		defaults: true,
		want:     "image: x\ndefaults:\n  stop:\n    method: kill\n  restarts:\n    schedule: [\"00:30\"]\n",
	}, {
		name:     "the site defaults get defaults: at the end when it is not there",
		in:       "image: x\n",
		site:     "image: x\n",
		setting:  "updates.policy",
		value:    `"notify"`,
		defaults: true,
		want:     "image: x\n\ndefaults:\n  updates:\n    policy: notify\n",
	}, {
		name:    "a list in block style becomes one line",
		in:      "restarts:\n  schedule:\n    - \"00:30\"\n    - \"06:30\"\n",
		setting: "restarts.schedule",
		value:   `["04:00", "Mon,Thu 16:00"]`,
		want:    "restarts:\n  schedule: [\"04:00\", \"Mon,Thu 16:00\"]\n",
	}, {
		name:    "a nested list in block style stays below its key line",
		in:      "updates:\n  quiet_hours:\n    - \"18:00-24:00\"\n  policy: auto\n",
		setting: "updates.quiet_hours",
		value:   `["20:00-23:00"]`,
		want:    "updates:\n  quiet_hours: [\"20:00-23:00\"]\n  policy: auto\n",
	}, {
		name:    "a flow list over several lines becomes one line",
		in:      "updates:\n  quiet_hours: [\"18:00-20:00\",\n    \"21:00-22:00\"]\n",
		setting: "updates.quiet_hours",
		value:   `["04:00-05:00"]`,
		want:    "updates:\n  quiet_hours: [\"04:00-05:00\"]\n",
	}, {
		name:    "a flow list over several lines is reset with all of its lines",
		in:      "name: a\nupdates:\n  quiet_hours: [\"18:00-20:00\",\n    \"21:00-22:00\"]\n",
		setting: "updates.quiet_hours",
		action:  Reset,
		want:    "name: a\n",
	}, {
		name:    "a comment inside a flow list over several lines is refused",
		in:      "updates:\n  quiet_hours: [\"18:00-20:00\",\n    # note\n    \"21:00-22:00\"]\n",
		setting: "updates.quiet_hours",
		value:   `["04:00-05:00"]`,
		wantErr: "comment",
		unsafe:  true,
	}, {
		name:    "a comment behind an entry of a block list is refused",
		in:      "restarts:\n  schedule:\n    - \"04:00\"  # after the backup\n    - \"16:00\"\n",
		setting: "restarts.schedule",
		value:   `["05:00"]`,
		wantErr: "comment",
		unsafe:  true,
	}, {
		name:    "a comment behind the last line of a flow list is refused",
		in:      "updates:\n  quiet_hours: [\"18:00-20:00\",\n    \"21:00-22:00\"]  # evening\n",
		setting: "updates.quiet_hours",
		value:   `["04:00-05:00"]`,
		wantErr: "comment",
		unsafe:  true,
	}, {
		name:    "reset in a mapping in one line inside a mapping in one line keeps the outer one",
		in:      "restarts: {schedule: [\"00:30\"], announce: {text: \"x\"}}\n",
		setting: "restarts.announce.text",
		action:  Reset,
		want:    "restarts: {schedule: [\"00:30\"], announce: {}}\n",
	}, {
		name:    "reset deletes the line of the setting",
		in:      "updates:\n  policy: auto\n  window: [\"02:00-04:00\"]\n",
		setting: "updates.window",
		action:  Reset,
		want:    "updates:\n  policy: auto\n",
	}, {
		name:    "reset deletes a block that is empty with it",
		in:      "name: livonia\nupdates:\n  window: [\"02:00-04:00\"]\n",
		setting: "updates.window",
		action:  Reset,
		want:    "name: livonia\n",
	}, {
		name:    "reset keeps a block that has a comment left below it",
		in:      "updates:\n  window: [\"02:00-04:00\"]\n  # a note\n",
		setting: "updates.window",
		action:  Reset,
		want:    "updates:\n  # a note\n",
	}, {
		name:    "reset of a setting that is not there changes nothing",
		in:      "updates:\n  policy: auto\n",
		setting: "updates.max_delay",
		action:  Reset,
		want:    "updates:\n  policy: auto\n",
	}, {
		name:    "set to the value that is there already changes nothing",
		in:      "updates:\n  policy: auto\n",
		setting: "updates.policy",
		value:   `"auto"`,
		want:    "updates:\n  policy: auto\n",
	}, {
		name:    "a duration is written as 1h30m",
		in:      "updates:\n  max_delay: 90m\n",
		setting: "updates.max_delay",
		value:   `"90m"`,
		want:    "updates:\n  max_delay: 90m\n",
	}, {
		name:    "a whole number of hours loses its minutes",
		in:      "updates:\n  max_delay: 90m\n",
		setting: "updates.max_delay",
		value:   `"12h"`,
		want:    "updates:\n  max_delay: 12h\n",
	}, {
		name:    "a text is written with double quotes, escaped",
		in:      "updates:\n  restart_announce:\n    text: \"Restart\"\n",
		setting: "updates.restart_announce.text",
		value:   `"say \"hi\" \\ bye"`,
		want:    "updates:\n  restart_announce:\n    text: \"say \\\"hi\\\" \\\\ bye\"\n",
	}, {
		name:    "a bool is written as true",
		in:      "updates:\n  policy: auto\n",
		setting: "updates.apply_with_scheduled_restart",
		value:   `true`,
		want:    "updates:\n  policy: auto\n  apply_with_scheduled_restart: true\n",
	}, {
		name:    "the restart minute is a number",
		in:      "updates:\n  policy: auto\n",
		setting: "updates.restart_minute",
		value:   `30`,
		want:    "updates:\n  policy: auto\n  restart_minute: 30\n",
	}, {
		name:    "an empty list is []",
		in:      "updates:\n  quiet_hours: [\"18:00-24:00\"]\n",
		setting: "updates.quiet_hours",
		value:   `[]`,
		want:    "updates:\n  quiet_hours: []\n",
	}, {
		name:    "a commented-out block is only a comment: the block goes to the end",
		in:      "#updates:\n#  policy: auto\n",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "#updates:\n#  policy: auto\n\nupdates:\n  policy: notify\n",
	}, {
		name:    "a file with CRLF keeps CRLF",
		in:      "updates:\r\n  policy: auto\r\n",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "updates:\r\n  policy: notify\r\n",
	}, {
		name:    "a file without a last line break keeps that",
		in:      "updates:\n  policy: auto",
		setting: "updates.policy",
		value:   `"notify"`,
		want:    "updates:\n  policy: notify",
	}, {
		name:    "a list in block style with a comment in it is refused",
		in:      "restarts:\n  schedule:\n    - \"00:30\"\n    # morning only\n    - \"06:30\"\n",
		setting: "restarts.schedule",
		value:   `["04:00"]`,
		wantErr: "comment",
		unsafe:  true,
	}, {
		name:    "a value with an anchor is refused",
		in:      "updates: &u\n  policy: auto\n",
		setting: "updates.policy",
		value:   `"notify"`,
		wantErr: "anchor",
		unsafe:  true,
	}, {
		name:    "a merge key is refused",
		in:      "updates:\n  <<: {policy: auto}\n",
		setting: "updates.policy",
		value:   `"notify"`,
		wantErr: "merge",
		unsafe:  true,
	}, {
		name:    "a flow mapping over several lines is refused",
		in:      "updates: {\n  policy: auto}\n",
		setting: "updates.policy",
		value:   `"notify"`,
		wantErr: "line",
		unsafe:  true,
	}, {
		name:    "two documents are refused",
		in:      "updates:\n  policy: auto\n---\nupdates:\n  policy: notify\n",
		setting: "updates.policy",
		value:   `"notify"`,
		wantErr: "document",
		unsafe:  true,
	}, {
		name:    "a duplicate key is refused",
		in:      "updates:\n  policy: auto\n  policy: notify\n",
		setting: "updates.policy",
		value:   `"notify"`,
		wantErr: "more than one",
		unsafe:  true,
	}, {
		name:    "a value that is not a policy is a FieldError",
		in:      "updates:\n  policy: auto\n",
		setting: "updates.policy",
		value:   `"sometimes"`,
		wantErr: "updates.policy",
		field:   true,
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			inst := "a"
			path := serverPath
			if c.defaults {
				inst, path = "", sitePath
			}
			edit := Edit{Instance: inst, Action: c.action, Setting: c.setting}
			if edit.Action == "" {
				edit.Action = Set
			}
			if edit.Action == Set {
				edit.Value = []byte(c.value)
			}
			out, err := editFileOf(t, c.site, path, c.in, []Edit{edit})
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				require.Empty(t, out)
				var unsafeErr *UnsafeError
				var fieldErr *FieldError
				switch {
				case c.unsafe:
					require.ErrorAs(t, err, &unsafeErr)
				case c.field:
					require.ErrorAs(t, err, &fieldErr)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.want, out)
		})
	}
}

func TestQuietHours(t *testing.T) {
	t.Parallel()

	siteQuiet := "defaults:\n  updates:\n    quiet_hours: [\"18:00-24:00\"]\n"
	own := "updates:\n  policy: auto\n  quiet_hours: [\"15:00-24:00\", \"00:00-02:00\"]\n"

	for _, c := range []struct {
		name    string
		in      string
		site    string
		action  Action
		site_   bool // the edit is for the site defaults
		want    string
		wantErr string
		gone    bool
		field   bool
		unsafe  bool
	}{{
		name:   "off comments the line out where it is",
		in:     own,
		action: QuietOff,
		want:   "updates:\n  policy: auto\n  #quiet_hours: [\"15:00-24:00\", \"00:00-02:00\"]\n",
	}, {
		name:   "off adds quiet_hours: [] when the site has quiet hours",
		in:     own,
		site:   siteQuiet,
		action: QuietOff,
		want:   "updates:\n  policy: auto\n  #quiet_hours: [\"15:00-24:00\", \"00:00-02:00\"]\n  quiet_hours: []\n",
	}, {
		name:   "off adds no quiet_hours: [] when the site has none",
		in:     own,
		site:   "defaults:\n  updates:\n    policy: auto\n",
		action: QuietOff,
		want:   "updates:\n  policy: auto\n  #quiet_hours: [\"15:00-24:00\", \"00:00-02:00\"]\n",
	}, {
		name:   "on takes the line back in and removes quiet_hours: []",
		in:     "updates:\n  policy: auto\n  #quiet_hours: [\"15:00-24:00\"]\n  quiet_hours: []\n",
		action: QuietOn,
		want:   "updates:\n  policy: auto\n  quiet_hours: [\"15:00-24:00\"]\n",
	}, {
		name:   "on aligns a line that was commented at column 0",
		in:     "updates:\n  policy: auto\n#quiet_hours: [\"15:00-24:00\"]\n",
		action: QuietOn,
		want:   "updates:\n  policy: auto\n  quiet_hours: [\"15:00-24:00\"]\n",
	}, {
		name:    "on without a commented line is gone",
		in:      "updates:\n  policy: auto\n  quiet_hours: []\n",
		action:  QuietOn,
		wantErr: "quiet_hours",
		gone:    true,
	}, {
		name:    "on while quiet hours are set is refused",
		in:      "updates:\n  quiet_hours: [\"15:00-24:00\"]\n  #quiet_hours: [\"18:00-24:00\"]\n",
		action:  QuietOn,
		wantErr: "set already",
		field:   true,
	}, {
		name:   "off of a server that inherits the quiet hours writes quiet_hours: []",
		in:     "updates:\n  policy: auto\n",
		site:   siteQuiet,
		action: QuietOff,
		want:   "updates:\n  policy: auto\n  quiet_hours: []\n",
	}, {
		name:   "off of a server whose own quiet hours are off already changes nothing",
		in:     "updates:\n  policy: auto\n  quiet_hours: []\n",
		site:   siteQuiet,
		action: QuietOff,
		want:   "updates:\n  policy: auto\n  quiet_hours: []\n",
	}, {
		name:    "off of quiet hours over several lines is refused with its reason",
		in:      "updates:\n  quiet_hours: [\"18:00-20:00\",\n    \"21:00-22:00\"]\n",
		action:  QuietOff,
		wantErr: "lines",
		unsafe:  true,
	}, {
		name:    "off without an active line is gone",
		in:      "updates:\n  policy: auto\n",
		action:  QuietOff,
		wantErr: "quiet_hours",
		gone:    true,
	}, {
		name:   "off of the site defaults only comments out",
		in:     siteQuiet,
		site:   siteQuiet,
		site_:  true,
		action: QuietOff,
		want:   "defaults:\n  updates:\n    #quiet_hours: [\"18:00-24:00\"]\n",
	}, {
		name:   "on of the site defaults takes the line back in",
		in:     "defaults:\n  updates:\n    #quiet_hours: [\"18:00-24:00\"]\n",
		site:   "defaults:\n  updates:\n    #quiet_hours: [\"18:00-24:00\"]\n",
		site_:  true,
		action: QuietOn,
		want:   "defaults:\n  updates:\n    quiet_hours: [\"18:00-24:00\"]\n",
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			inst, path := "a", serverPath
			if c.site_ {
				inst, path = "", sitePath
			}
			out, err := editFileOf(t, c.site, path, c.in, []Edit{{Instance: inst, Action: c.action}})
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				require.Empty(t, out)
				var goneErr *GoneError
				var fieldErr *FieldError
				var unsafeErr *UnsafeError
				switch {
				case c.gone:
					require.ErrorAs(t, err, &goneErr)
				case c.field:
					require.ErrorAs(t, err, &fieldErr)
				case c.unsafe:
					require.ErrorAs(t, err, &unsafeErr)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.want, out)
		})
	}
}

// TestQuietHoursInEveryOrder pins the edits quiet_off, set and quiet_on in any
// order: a commented-out line that an older edit left stays where it is, and the
// line that an edit switches off goes below it.
func TestQuietHoursInEveryOrder(t *testing.T) {
	t.Parallel()

	siteQuiet := "defaults:\n  updates:\n    quiet_hours: [\"18:00-24:00\"]\n"
	for _, c := range []struct {
		name string
		in   string
		site string
		// edits of the server "a"; the values are the JSON of the new value
		set   []string
		edits []Edit
		want  string
	}{{
		name: "off, set, off and on keep the older line and take the newer one back",
		in:   "updates:\n  policy: auto\n  quiet_hours: [\"15:00-16:00\"]\n",
		site: siteQuiet,
		edits: []Edit{
			{Action: QuietOff},
			{Action: Set, Setting: "updates.quiet_hours", Value: []byte(`["16:00-17:00"]`)},
			{Action: QuietOff},
			{Action: QuietOn},
		},
		want: "updates:\n  policy: auto\n  #quiet_hours: [\"15:00-16:00\"]\n  quiet_hours: [\"16:00-17:00\"]\n",
	}, {
		name: "off puts the line below a commented-out line that stands below the key",
		in:   "updates:\n  policy: auto\n  quiet_hours: [\"18:00-20:00\"]\nx: 1\n",
		edits: []Edit{
			{Action: QuietOff},
			{Action: Set, Setting: "updates.quiet_hours", Value: []byte(`["21:00-22:00"]`)},
			{Action: QuietOff},
		},
		want: "updates:\n  policy: auto\n  #quiet_hours: [\"18:00-20:00\"]\n  #quiet_hours: [\"21:00-22:00\"]\nx: 1\n",
	}, {
		name: "off twice in a row with the defaults' quiet hours: one line for it",
		in:   "updates:\n  policy: auto\n  quiet_hours: [\"18:00-20:00\"]\n",
		site: siteQuiet,
		edits: []Edit{
			{Action: QuietOff},
			{Action: Set, Setting: "updates.quiet_hours", Value: []byte(`["21:00-22:00"]`)},
			{Action: QuietOff},
			{Action: QuietOn},
			{Action: QuietOff},
		},
		want: "updates:\n  policy: auto\n  #quiet_hours: [\"18:00-20:00\"]\n  #quiet_hours: [\"21:00-22:00\"]\n  quiet_hours: []\n",
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			edits := make([]Edit, len(c.edits))
			for i, e := range c.edits {
				e.Instance = "a"
				edits[i] = e
			}
			out, err := editFileOf(t, c.site, serverPath, c.in, edits)
			require.NoError(t, err)
			require.Equal(t, c.want, out)
		})
	}
}

// TestQuietHoursOfTheSameSave pins that a server's quiet hours are switched off
// against the defaults that this save leaves, not the ones of the file on disk.
func TestQuietHoursOfTheSameSave(t *testing.T) {
	t.Parallel()

	files := map[string]string{
		sitePath:   "defaults:\n  updates:\n    policy: auto\n",
		serverPath: "updates:\n  quiet_hours: [\"15:00-24:00\"]\n",
	}
	out, err := ApplyAll(func(p string) ([]byte, error) {
		b, ok := files[p]
		if !ok {
			return nil, fmt.Errorf("open %s: %w", p, fs.ErrNotExist)
		}
		return []byte(b), nil
	}, []Edit{
		{Action: Set, Setting: "updates.quiet_hours", Value: []byte(`["18:00-24:00"]`)},
		{Instance: "a", Action: QuietOff},
	})
	require.NoError(t, err)
	require.Equal(t, "defaults:\n  updates:\n    policy: auto\n    quiet_hours: [\"18:00-24:00\"]\n",
		string(out[sitePath]))
	require.Equal(t, "updates:\n  #quiet_hours: [\"15:00-24:00\"]\n  quiet_hours: []\n",
		string(out[serverPath]))
}
