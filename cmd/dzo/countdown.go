// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"slices"

	"github.com/spf13/cobra"

	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/site"
)

const maxAnnounceText = 400 // bytes, see jobs.Timeline

// countdownFlags are the flags of a countdown. What is not given comes from the configuration.
type countdownFlags struct {
	minutes, lock, kick int
	text                string
	now                 bool // --now, of a command that has it: no countdown
}

// add adds the flags; what names the end of the countdown.
func (f *countdownFlags) add(cmd *cobra.Command, what, defaultText string) {
	cmd.Flags().IntVar(&f.minutes, "minutes", 0, "start the countdown this many minutes before the "+what+" (default: restarts.announce.minutes)")
	cmd.Flags().IntVar(&f.lock, "lock", 0, "lock the server this many minutes before the "+what+" (default: restarts.announce.lock, lowered to fit)")
	cmd.Flags().IntVar(&f.kick, "kick", 0, "kick the players this many minutes before the "+what+" (default: restarts.announce.kick, lowered to fit)")
	cmd.Flags().StringVar(&f.text, "text", "", "announcement text (default: "+defaultText+")")
}

// given reports whether any of the flags was used.
func (f *countdownFlags) given(cmd *cobra.Command) bool {
	return slices.ContainsFunc([]string{"minutes", "lock", "kick"}, cmd.Flags().Changed) || f.text != ""
}

// timeline is the countdown of a job: a, with the given numbers in place of its own, and with text unless
// another one was given. The text is also the reason of the kick, so it stays without a countdown.
func (f *countdownFlags) timeline(cmd *cobra.Command, a site.Announce, text string) jobs.Timeline {
	minutes, lock, kick := cmd.Flags().Changed("minutes"), cmd.Flags().Changed("lock"), cmd.Flags().Changed("kick")
	t := configuredTimeline(a.Minutes, a.Lock, a.Kick, text)
	if minutes {
		t.Minutes = f.minutes
	}
	if lock {
		t.Lock = f.lock
	}
	if kick {
		t.Kick = f.kick
	}
	if f.text != "" {
		t.Text = f.text
	}
	if f.now {
		return jobs.Timeline{Text: t.Text}
	}
	return fitted(t, lock, kick)
}

// configuredTimeline is a countdown of the configuration, in the form that a job takes.
func configuredTimeline(minutes, lock, kick int, text string) jobs.Timeline {
	return fitted(jobs.Timeline{Minutes: minutes, Lock: lock, Kick: kick, Text: oneLine(text, maxAnnounceText)}, false, false)
}

// fitted lowers the lock and the kick to the other numbers, unless they were given. The lock is never
// later than the kick, which locks the server too.
func fitted(t jobs.Timeline, lockGiven, kickGiven bool) jobs.Timeline {
	if !kickGiven {
		t.Kick = min(t.Kick, t.Minutes)
		if lockGiven {
			t.Kick = min(t.Kick, t.Lock)
		}
	}
	if !lockGiven {
		t.Lock = max(min(t.Lock, t.Minutes), t.Kick)
	}
	return t
}
