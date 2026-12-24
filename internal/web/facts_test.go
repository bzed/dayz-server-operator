// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

func TestSpanMatchesTheMap(t *testing.T) {
	for in, want := range map[time.Duration]string{
		0:                                "<1m",
		59 * time.Second:                 "<1m",
		12 * time.Minute:                 "12m",
		3*time.Hour + 12*time.Minute:     "3h 12m",
		50 * time.Hour:                   "2d 2h",
		-5 * time.Minute:                 "<1m",
		24*time.Hour + 30*time.Minute:    "1d 0h",
		2*time.Hour + 59*time.Second + 1: "2h 0m",
	} {
		assert.Equal(t, want, span(in), in.String())
	}
}

func TestFactsOfAConnectedInstance(t *testing.T) {
	now := time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)
	f := factsOf(admin.Status{
		Connected: true, Players: 12, GameTime: "14:05",
		Hello: &admin.Hello{World: "chernarusplus", ModVersion: "0.6.0", Since: now.Add(-3*time.Hour - 12*time.Minute)},
	}, now)
	assert.Equal(t, factsView{Connected: true, World: "chernarusplus", Mod: "0.6.0", Clock: "14:05", Day: true, Players: 12, Up: "up 3h 12m"}, f)
}

func TestFactsAtNightAndWithoutAClock(t *testing.T) {
	now := time.Now()
	assert.False(t, factsOf(admin.Status{Connected: true, GameTime: "23:10", Hello: &admin.Hello{}}, now).Day)
	assert.Empty(t, factsOf(admin.Status{Connected: true, Hello: &admin.Hello{}}, now).Clock)
}

func TestFactsWithoutTheMod(t *testing.T) {
	now := time.Now()
	f := factsOf(admin.Status{Connected: false, GameTime: "14:05"}, now)
	assert.False(t, f.Connected)
	assert.Empty(t, f.Up)
	assert.Empty(t, f.Clock)
}

func TestDashboardShowsTheFacts(t *testing.T) {
	e := newEnv(t, "admin")
	next := time.Now().Add(47 * time.Minute)
	e.hub.SetRestart(jobs.State{Next: &next})
	e.hub.Sync(admin.SyncRequest{Proto: 1, Has: []string{"clock"}, Clock: 14*60 + 5, Players: []admin.Player{{SteamID: "1", Name: "a"}}})
	_, body, _ := e.get("/")
	for _, want := range []string{"enoch", "14:05", "next restart ", next.Format("15:04"), "0.1.0", "up &lt;1m"} {
		assert.Contains(t, body, want)
	}
}
