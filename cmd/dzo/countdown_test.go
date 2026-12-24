// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// The text is also the reason of the kick, which there is without a countdown too.
func TestTheTextStaysWithoutACountdown(t *testing.T) {
	cfg, _, _ := renderSetup(t)
	writeFile(t, filepath.Join(filepath.Dir(cfg), "site", "site.yaml"), "defaults:\n  restarts: {announce: {minutes: 30, lock: 7, kick: 3, text: Configured}}\n")
	e := newCLIEnv(t, cfg)
	installBuild(t, e.data, "2")
	upgrade := []string{"instance", "upgrade", "x", "--build", "2", "--now"}
	for _, tc := range []struct {
		args []string
		text string
	}{
		{[]string{"restart", "x", "--now", "--text", "Emergency"}, "Emergency"},
		{[]string{"restart", "x", "--now"}, "Configured"},
		{[]string{"restart", "x", "--now", "--minutes", "5", "--lock", "9"}, "Configured"}, // the numbers are ignored
		{append(upgrade, "--text", "Emergency"), "Emergency"},
		{upgrade, "Configured"},
		{[]string{"stop", "x", "--minutes", "0", "--text", "Emergency"}, "Emergency"},
		{[]string{"stop", "x"}, ""}, // the configured text is that of a restart
	} {
		out, err := e.run(tc.args...)
		require.NoError(t, err, "%v: %s", tc.args, out)
		assert.Equal(t, jobs.Timeline{Text: tc.text}, e.request("x").Timeline, "%v", tc.args)
	}
}

func TestCountdownNumbersFit(t *testing.T) {
	for _, tc := range []struct {
		flags string
		want  jobs.Timeline
		err   string
	}{
		{flags: "--minutes 5", want: jobs.Timeline{Minutes: 5, Lock: 5, Kick: 3}},
		{flags: "--minutes 2", want: jobs.Timeline{Minutes: 2, Lock: 2, Kick: 2}},
		{flags: "--lock 1", want: jobs.Timeline{Minutes: 30, Lock: 1, Kick: 1}},
		{flags: "--kick 9", want: jobs.Timeline{Minutes: 30, Lock: 9, Kick: 9}},
		{flags: "--minutes 10 --lock 4 --kick 2 --text Bye", want: jobs.Timeline{Minutes: 10, Lock: 4, Kick: 2, Text: "Bye"}},
		{flags: "--minutes 5 --now", want: jobs.Timeline{}},
		{flags: "--minutes 5 --lock 6", err: "minutes 5, lock 6"},
		{flags: "--minutes -1", err: "minutes -1"},
		{flags: "--minutes 1441", err: "minutes 1441"},
	} {
		t.Run(tc.flags, func(t *testing.T) {
			e := newCLIEnv(t, announcingSite(t))
			out, err := e.run(append([]string{"restart", "x"}, strings.Fields(tc.flags)...)...)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err, out)
			assert.Equal(t, tc.want, e.request("x").Timeline)
		})
	}
}

// A text of the configuration that a job refuses must not end every scheduled restart.
func TestAConfiguredTextFits(t *testing.T) {
	cfg := announcingSite(t)
	yaml := filepath.Join(filepath.Dir(cfg), "site", "instances", "x", "instance.yaml")
	b, err := os.ReadFile(yaml)
	require.NoError(t, err)
	writeFile(t, yaml, string(b)+"restarts:\n  announce:\n    minutes: 5\n    lock: 2\n    kick: 1\n    text: |\n      Back\n      soon "+strings.Repeat("\u00e4", 300)+"\n")
	e := newCLIEnv(t, cfg)
	out, err := e.run("restart", "x")
	require.NoError(t, err, out)
	assert.True(t, strings.HasPrefix(e.request("x").Text, "Back soon \u00e4\u00e4"), e.request("x").Text)
}
