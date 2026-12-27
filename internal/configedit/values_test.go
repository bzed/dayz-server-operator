// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package configedit

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/bzed/dayz-server-operator/internal/site"
)

// scalarsOfAFile are the values that a file may hold for a setting: the ones that
// dzo reads, and the ones that it cannot.
var scalarsOfAFile = []string{
	"0", "-5m", "1h", "90m", "1h30m", "yes", "no", "on", "off", "true", "false",
	`"1h30m"`, "5", `"5"`, "1.5", "0x10", "07", "auto", "notify", "sometimes",
	`""`, "~", "[]", `["a", "b"]`, "[18:00-20:00]", "[0, 1]", "hello", "30", "1440",
}

// TestValuesReadsWhatSiteReads pins that Values takes every value that dzo itself
// reads, and refuses only what site refuses: the settings editor must not block a
// file that the server loads.
func TestValuesReadsWhatSiteReads(t *testing.T) {
	t.Parallel()

	for _, f := range Fields() {
		for _, scalar := range scalarsOfAFile {
			file := fileOfSetting(f.Path, scalar)
			got, err := Values([]byte(file), true)

			var inst site.Instance
			if siteErr := yaml.Unmarshal([]byte(file), &inst); siteErr != nil {
				require.Error(t, err, "%s: site refuses %q, so Values has to refuse it too", f.Path, scalar)
				continue
			}
			require.NoError(t, err, "%s: site reads %q", f.Path, scalar)
			require.Equal(t, string(zeroOf(t, f, valueOf(t, inst, f.Path))), string(zeroOf(t, f, got[f.Path].Own)),
				"%s: %q is read as site reads it", f.Path, scalar)
		}
	}
}

// zeroOf is a value as this test compares it: site fills a zero value of a server from
// the site defaults, so 0, false, the empty text and an empty list count as absent on
// both sides.
func zeroOf(t *testing.T, f Field, raw json.RawMessage) json.RawMessage {
	t.Helper()

	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	v, err := parseValue(f, raw)
	if err != nil {
		return raw // a value outside the range of an edit is compared as it is
	}
	if isZeroValue(f, v) {
		return nil
	}
	return raw
}

// fileOfSetting writes one setting with a scalar of the test, indented as a file has
// it.
func fileOfSetting(path, scalar string) string {
	parts := strings.Split(path, ".")
	var b strings.Builder
	for i, p := range parts[:len(parts)-1] {
		b.WriteString(strings.Repeat("  ", i) + p + ":\n")
	}
	b.WriteString(strings.Repeat("  ", len(parts)-1) + parts[len(parts)-1] + ": " + scalar + "\n")
	return b.String()
}

// valueOf is the value that site read for a setting, in the form that Values reports
// it, nil for a setting that holds nothing.
func valueOf(t *testing.T, i site.Instance, path string) json.RawMessage {
	t.Helper()

	var v any
	switch path {
	case "restarts.schedule":
		v = i.Restarts.Schedule
	case "restarts.announce.minutes":
		v = i.Restarts.Announce.Minutes
	case "restarts.announce.lock":
		v = i.Restarts.Announce.Lock
	case "restarts.announce.kick":
		v = i.Restarts.Announce.Kick
	case "restarts.announce.text":
		v = i.Restarts.Announce.Text
	case "updates.policy":
		v = string(i.Updates.Policy)
	case "updates.quiet_hours":
		v = i.Updates.QuietHours
	case "updates.min_restart_interval":
		v = durationText(i.Updates.MinRestartInterval.Std())
	case "updates.window":
		v = i.Updates.Window
	case "updates.check_interval":
		v = durationText(i.Updates.CheckInterval.Std())
	case "updates.batch_delay":
		v = durationText(i.Updates.BatchDelay.Std())
	case "updates.max_delay":
		v = durationText(i.Updates.MaxDelay.Std())
	case "updates.restart_minute":
		if i.Updates.RestartMinute != nil {
			v = *i.Updates.RestartMinute
		}
	case "updates.apply_with_scheduled_restart":
		v = i.Updates.ApplyWithScheduledRestart
	case "updates.restart_announce.minutes":
		v = i.Updates.RestartAnnounce.Minutes
	case "updates.restart_announce.lock":
		v = i.Updates.RestartAnnounce.Lock
	case "updates.restart_announce.kick":
		v = i.Updates.RestartAnnounce.Kick
	case "updates.restart_announce.text":
		v = i.Updates.RestartAnnounce.Text
	default:
		require.Failf(t, "the test has no value for this setting", "path %s", path)
		return nil
	}
	return rawOf(t, v)
}

// rawOf is a value of the test as the JSON of a setting, nil for a value that site
// reads as "not set".
func rawOf(t *testing.T, v any) json.RawMessage {
	t.Helper()

	if v == nil || (reflect.ValueOf(v).Kind() == reflect.Slice && reflect.ValueOf(v).IsNil()) {
		return nil
	}
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
