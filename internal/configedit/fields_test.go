// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidate(t *testing.T) {
	t.Parallel()

	many := make([]Edit, 201)
	for i := range many {
		many[i] = Edit{Instance: "a", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}
	}

	for _, c := range []struct {
		name  string
		edits []Edit
		want  string // a part of the error text
	}{{
		name:  "a time that site does not read",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "restarts.schedule", Value: []byte(`["25:00"]`)}},
		want:  "restarts.schedule",
	}, {
		name:  "a range that has no start and end",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.quiet_hours", Value: []byte(`["18-24"]`)}},
		want:  "18-24",
	}, {
		name:  "more than 1440 minutes",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "restarts.announce.minutes", Value: []byte(`1441`)}},
		want:  "restarts.announce.minutes",
	}, {
		name:  "a negative countdown",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "restarts.announce.lock", Value: []byte(`-1`)}},
		want:  "restarts.announce.lock",
	}, {
		name:  "a restart minute of 60",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.restart_minute", Value: []byte(`60`)}},
		want:  "updates.restart_minute",
	}, {
		name:  "a duration of 31 days",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.max_delay", Value: []byte(`"744h"`)}},
		want:  "updates.max_delay",
	}, {
		name:  "a duration that is no duration",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.check_interval", Value: []byte(`"often"`)}},
		want:  "updates.check_interval",
	}, {
		name:  "a text of 401 bytes",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "restarts.announce.text", Value: []byte(`"` + strings.Repeat("a", 401) + `"`)}},
		want:  "restarts.announce.text",
	}, {
		name:  "a text with a line break",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.restart_announce.text", Value: []byte(`"a\u000ab"`)}},
		want:  "updates.restart_announce.text",
	}, {
		name:  "a text with a control character",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.restart_announce.text", Value: []byte(`"a\u0007b"`)}},
		want:  "updates.restart_announce.text",
	}, {
		name:  "more than 48 times",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "restarts.schedule", Value: []byte(`[` + strings.TrimSuffix(strings.Repeat(`"00:30",`, 49), ",") + `]`)}},
		want:  "restarts.schedule",
	}, {
		name:  "a number where a list belongs",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.window", Value: []byte(`30`)}},
		want:  "updates.window",
	}, {
		name:  "a string where a number belongs",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.restart_minute", Value: []byte(`"30"`)}},
		want:  "updates.restart_minute",
	}, {
		name:  "an unknown setting",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.sometimes", Value: []byte(`true`)}},
		want:  "updates.sometimes",
	}, {
		name:  "an unknown name of a server",
		edits: []Edit{{Instance: "../x", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}},
		want:  "../x",
	}, {
		name:  "a server name that is a path",
		edits: []Edit{{Instance: "a/b", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}},
		want:  "a/b",
	}, {
		name:  "a server name that starts with a dot",
		edits: []Edit{{Instance: ".hidden", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}},
		want:  ".hidden",
	}, {
		name:  "a server name that starts with a dash",
		edits: []Edit{{Instance: "-x", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}},
		want:  "-x",
	}, {
		name:  "a server name of a job unit",
		edits: []Edit{{Instance: "job@x", Action: Set, Setting: "updates.policy", Value: []byte(`"auto"`)}},
		want:  "job@x",
	}, {
		name:  "a mod edit without a server",
		edits: []Edit{{Action: ModOff, Mod: "1"}},
		want:  "server",
	}, {
		name:  "an unknown action",
		edits: []Edit{{Instance: "a", Action: "set_all", Setting: "updates.policy"}},
		want:  "set_all",
	}, {
		name:  "more than 200 edits",
		edits: many,
		want:  "200",
	}, {
		name:  "a value that is not there",
		edits: []Edit{{Instance: "a", Action: Set, Setting: "updates.policy"}},
		want:  "value",
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := Validate(c.edits)
			require.Error(t, err)
			require.Contains(t, err.Error(), c.want)
			var fieldErr *FieldError
			require.ErrorAs(t, err, &fieldErr)
		})
	}

	require.NoError(t, Validate(nil))
	require.NoError(t, Validate([]Edit{
		{Instance: "a", Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)},
		{Instance: "a", Action: Reset, Setting: "updates.max_delay"},
		{Instance: "a", Action: QuietOff},
		{Instance: "", Action: QuietOn},
		{Instance: "a", Action: ModOff, Mod: "123"},
		{Instance: "a", Action: ModAdd, Mod: "dzo-admin", Local: true, Server: true},
	}))
}

// TestAValueThatCannotWin pins that a server cannot set 0, false or "" against a
// site default that is set, because that counts as "not set" and the default wins.
func TestAValueThatCannotWin(t *testing.T) {
	t.Parallel()

	siteFile := `defaults:
  updates:
    policy: auto
    check_interval: 1h
    apply_with_scheduled_restart: true
  restarts:
    announce:
      minutes: 30
      lock: 5
      text: "Restart"
`
	for _, c := range []struct {
		name    string
		setting string
		value   string
		wantErr string // "" when the value may win
	}{{
		name:    "a countdown of 0",
		setting: "restarts.announce.minutes",
		value:   `0`,
		wantErr: "the site default is 30, and a server cannot set 0 against it",
	}, {
		name:    "false against a default of true",
		setting: "updates.apply_with_scheduled_restart",
		value:   `false`,
		wantErr: "the site default is true, and a server cannot set false against it",
	}, {
		name:    "an empty text against a default",
		setting: "restarts.announce.text",
		value:   `""`,
		wantErr: `the site default is "Restart", and a server cannot set "" against it`,
	}, {
		name:    "a duration of 0 against a default",
		setting: "updates.check_interval",
		value:   `"0s"`,
		wantErr: "the site default is 1h, and a server cannot set 0s against it",
	}, {
		name:    "a policy of auto wins over nothing",
		setting: "updates.policy",
		value:   `"notify"`,
	}, {
		name:    "restart_minute 0 is a value, not an empty one",
		setting: "updates.restart_minute",
		value:   `0`,
	}, {
		name:    "an empty list is a value, not an empty one",
		setting: "updates.window",
		value:   `[]`,
	}, {
		name:    "0 against a default that is not set",
		setting: "updates.restart_announce.minutes",
		value:   `0`,
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			out, err := editFileOf(t, siteFile, serverPath, "name: a\n",
				[]Edit{{Instance: "a", Action: Set, Setting: c.setting, Value: []byte(c.value)}})
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				require.Empty(t, out)
				var fieldErr *FieldError
				require.ErrorAs(t, err, &fieldErr)
				require.Equal(t, c.setting, fieldErr.Field)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, out)
		})
	}
}

// TestCountdownAcrossValues pins the check across values: a countdown that an edit
// of this file changed has to hold minutes >= lock >= kick >= 0.
func TestCountdownAcrossValues(t *testing.T) {
	t.Parallel()

	siteFile := "defaults:\n  updates:\n    restart_announce:\n      minutes: 30\n      lock: 5\n"
	for _, c := range []struct {
		name    string
		server  string // the file of the server, the one below for ""
		edits   []Edit
		wantErr string
	}{{
		name: "a lock above the default minutes",
		edits: []Edit{
			{Instance: "a", Action: Set, Setting: "updates.restart_announce.lock", Value: []byte(`40`)},
		},
		wantErr: "updates.restart_announce",
	}, {
		name: "minutes and lock together hold",
		edits: []Edit{
			{Instance: "a", Action: Set, Setting: "updates.restart_announce.minutes", Value: []byte(`40`)},
			{Instance: "a", Action: Set, Setting: "updates.restart_announce.lock", Value: []byte(`40`)},
		},
	}, {
		name: "the defaults themselves are checked",
		edits: []Edit{
			{Action: Set, Setting: "updates.restart_announce.lock", Value: []byte(`40`)},
		},
		wantErr: "updates.restart_announce",
	}, {
		name: "a countdown that no edit changed is not checked",
		edits: []Edit{
			{Instance: "a", Action: Set, Setting: "updates.policy", Value: []byte(`"notify"`)},
		},
	}, {
		name:   "an own 0 counts as not set, so the default lock counts",
		server: "updates:\n  restart_announce:\n    lock: 0\n    kick: 3\n",
		edits: []Edit{
			{Instance: "a", Action: Set, Setting: "updates.restart_announce.kick", Value: []byte(`5`)},
		},
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			server := c.server
			if server == "" {
				server = "updates:\n  restart_announce:\n    kick: 3\n"
			}
			out, err := editFileOf(t, siteFile, serverPath, server, c.edits)
			if c.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), c.wantErr)
				require.Empty(t, out)
				var fieldErr *FieldError
				require.ErrorAs(t, err, &fieldErr)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, out)
		})
	}
}

// TestTheNetRefusesAWrongFile pins the net below an edit: a result that changes
// another setting, moves another line or does not hold the value that the edit wants
// is refused, whatever the lines of the edit say.
func TestTheNetRefusesAWrongFile(t *testing.T) {
	t.Parallel()

	in := "name: a\nupdates:\n  policy: auto\n  window: [\"02:00-04:00\"]\n"
	notify := Value{Own: []byte(`"notify"`)}
	flow := "restarts:\n  announce: {minutes: 30, lock: 5}  # note\n"

	for _, c := range []struct {
		name     string
		in       string
		next     string
		setting  string
		want     Value
		wantNice bool // the result is the one that the edit was after
	}{{
		name: "the value that the edit wants is not there",
		in:   in, next: in, setting: "updates.policy", want: notify,
	}, {
		name: "another setting changed with it",
		in:   in, next: "name: a\nupdates:\n  policy: notify\n  window: []\n",
		setting: "updates.policy", want: notify,
	}, {
		name: "another line gained a comment",
		in:   in, next: "name: a\nupdates:\n  policy: notify\n  window: [\"02:00-04:00\"]  # note\n",
		setting: "updates.policy", want: notify,
	}, {
		name: "a setting of the file is lost",
		in:   in, next: "name: a\nupdates:\n  policy: notify\n",
		setting: "updates.policy", want: notify,
	}, {
		name: "a key that is no setting changed",
		in:   in, next: "name: b\nupdates:\n  policy: notify\n  window: [\"02:00-04:00\"]\n",
		setting: "updates.policy", want: notify,
	}, {
		name: "another key of the line of the setting changed",
		in:   flow, next: "restarts:\n  announce: {minutes: 30, lock: 7}  # note\n",
		setting: "restarts.announce.minutes", want: Value{Own: []byte(`30`)},
	}, {
		name: "the value that the edit wants is there",
		in:   in, next: "name: a\nupdates:\n  policy: notify\n  window: [\"02:00-04:00\"]\n",
		setting: "updates.policy", want: notify, wantNice: true,
	}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			err := checkSetting([]byte(c.in), []byte(c.next), true, strings.Split(c.setting, "."), c.want)
			if c.wantNice {
				require.NoError(t, err)
				return
			}
			var unsafeErr *UnsafeError
			require.ErrorAs(t, err, &unsafeErr)
		})
	}
}
