// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// field is the field with this path, for the tests of the form of a value.
func field(t *testing.T, path string) Field {
	t.Helper()
	f, ok := fieldOf(path)
	require.True(t, ok, "the test names a setting that the page has: %s", path)
	return f
}

func TestTextsOfAValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		raw  string
		want []string
	}{
		{"restarts.schedule", `["00:00","Mon,Thu 16:00"]`, []string{"00:00", "Mon,Thu 16:00"}},
		{"updates.quiet_hours", `["18:00-24:00"]`, []string{"18:00-24:00"}},
		{"updates.quiet_hours", `[]`, nil},
		{"updates.min_restart_interval", `"1h30m"`, []string{"1h30m"}},
		{"updates.min_restart_interval", `"90m"`, []string{"1h30m"}},
		{"updates.batch_delay", `"0s"`, []string{"0s"}},
		{"restarts.announce.minutes", `30`, []string{"30"}},
		{"updates.restart_minute", `0`, []string{"0"}},
		{"updates.apply_with_scheduled_restart", `true`, []string{"true"}},
		{"restarts.announce.text", `"Restart"`, []string{"Restart"}},
		{"restarts.announce.text", `""`, []string{""}},
		{"updates.policy", `"notify"`, []string{"notify"}},
	} {
		t.Run(tc.path+" "+tc.raw, func(t *testing.T) {
			got, problem := Texts(field(t, tc.path), json.RawMessage(tc.raw))
			require.Empty(t, problem)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A value that its kind cannot hold is the text that the file says, with the reason: the
// page shows it as it is, and nothing is sent for it until somebody edits it.
func TestTextsOfAValueThatItsKindCannotHold(t *testing.T) {
	t.Parallel()
	got, problem := Texts(field(t, "updates.check_interval"), json.RawMessage(`"banana"`))
	assert.Equal(t, []string{"banana"}, got)
	assert.Contains(t, problem, "updates.check_interval")
	assert.Contains(t, problem, "duration")

	got, problem = Texts(field(t, "restarts.announce.minutes"), json.RawMessage(`"soon"`))
	assert.Equal(t, []string{"soon"}, got)
	assert.Contains(t, problem, "minutes")
}

func TestFromTextsOfTheForm(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		path  string
		lines []string
		want  string
		err   string
	}{
		{"a schedule", "restarts.schedule", []string{" 00:00 ", "", "Mon,Thu 16:00"}, `["00:00","Mon,Thu 16:00"]`, ""},
		{"a schedule without an entry", "restarts.schedule", nil, `[]`, ""},
		{"a time with days", "restarts.schedule", []string{"Mon,Thu 16:00"}, `["Mon,Thu 16:00"]`, ""},
		{"a bad time", "restarts.schedule", []string{"25:00"}, "", "restarts.schedule"},
		{"ranges", "updates.quiet_hours", []string{" 18:00-24:00 ", "00:00-02:00"}, `["18:00-24:00","00:00-02:00"]`, ""},
		{"a bad range", "updates.quiet_hours", []string{"18-24"}, "", "18-24"},
		{"a duration", "updates.min_restart_interval", []string{"90m"}, `"1h30m"`, ""},
		{"no duration", "updates.min_restart_interval", nil, "", "1h30m"},
		{"a bad duration", "updates.min_restart_interval", []string{"banana"}, "", "banana"},
		{"minutes", "restarts.announce.minutes", []string{"30"}, `30`, ""},
		{"no minutes", "restarts.announce.minutes", []string{""}, "", "number"},
		{"a minute of the hour", "updates.restart_minute", []string{"30"}, `30`, ""},
		{"a minute that is no minute", "updates.restart_minute", []string{"60"}, "", "59"},
		{"a boolean", "updates.apply_with_scheduled_restart", []string{"true"}, `true`, ""},
		{"a boolean that is not there", "updates.apply_with_scheduled_restart", nil, `false`, ""},
		{"a text", "restarts.announce.text", []string{"Restart soon"}, `"Restart soon"`, ""},
		{"no text", "restarts.announce.text", nil, `""`, ""},
		{"a policy", "updates.policy", []string{"notify"}, `"notify"`, ""},
		{"no policy", "updates.policy", []string{"sometimes"}, "", "sometimes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := FromTexts(field(t, tc.path), tc.lines)
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}

// SameValue compares values, not the way that the file or a person writes them: 90m and
// 1h30m are one value, and so are ranges with spaces around them.
func TestSameValue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		path string
		a, b string
		same bool
	}{
		{"a duration in another form", "updates.min_restart_interval", `"90m"`, `"1h30m"`, true},
		{"another duration", "updates.min_restart_interval", `"1h"`, `"2h"`, false},
		{"ranges with spaces", "updates.quiet_hours", `[" 18:00-24:00 "]`, `["18:00-24:00"]`, true},
		{"another range", "updates.quiet_hours", `["18:00-24:00"]`, `["18:00-23:00"]`, false},
		{"another order", "updates.quiet_hours", `["18:00-24:00","00:00-02:00"]`, `["00:00-02:00","18:00-24:00"]`, false},
		{"an empty list", "updates.quiet_hours", `[]`, `[]`, true},
		{"a list against nothing", "updates.quiet_hours", `[]`, ``, false},
		{"a schedule", "restarts.schedule", `["00:00","12:00"]`, `["00:00","12:00"]`, true},
		{"a number", "restarts.announce.minutes", `30`, `30`, true},
		{"another number", "restarts.announce.minutes", `30`, `45`, false},
		{"a text with a space", "restarts.announce.text", `"Restart"`, `"Restart "`, false},
		{"two values that no parser reads", "updates.check_interval", `"banana"`, `"banana"`, true},
		{"a value that no parser reads and one that it does", "updates.check_interval", `"banana"`, `"1h"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.same, SameValue(field(t, tc.path), json.RawMessage(tc.a), json.RawMessage(tc.b)))
		})
	}
}

// The page shows the value of a file as the file writes it, also one that its kind cannot
// hold: that one is no reason to refuse the whole file, which the editor still does.
func TestSettingsShowsAValueThatNoKindCanRead(t *testing.T) {
	t.Parallel()
	file := []byte("updates:\n  check_interval: banana\n  max_delay: 2h\n")

	got, err := Settings(file, true)
	require.NoError(t, err)
	assert.Equal(t, `"banana"`, string(got["updates.check_interval"].Own))
	assert.Equal(t, `"2h"`, string(got["updates.max_delay"].Own))

	_, err = Values(file, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "check_interval")
}
