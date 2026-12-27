// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/moderation"
)

// The clock of the tests about restarts: 17:48 in the zone of the host, which is not that of the tests.
var (
	hostZone = time.FixedZone("", 5*3600+1800)
	at1748   = time.Date(2026, 12, 24, 17, 48, 0, 0, hostZone)
)

func hostTime(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, hostZone)
}

// countdown is a job that takes the server down at 18:00, with a lock at 17:53 and a kick at 17:57.
func countdown(kind jobs.Kind, reason jobs.Reason, mods ...string) *jobs.Record {
	r := jobs.Record{
		Request: jobs.Request{ID: "9f2c41d07be6a835", Kind: kind, Reason: reason, Mods: mods, Timeline: jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3}},
		Began:   hostTime(24, 17, 29), LockAt: hostTime(24, 17, 53), KickAt: hostTime(24, 17, 57), DownAt: hostTime(24, 18, 0),
		Phase: jobs.PhaseAnnouncing, Updated: hostTime(24, 17, 30),
	}
	if reason == jobs.ReasonManual {
		r.Actor = "anna"
	}
	return &r
}

func inPhase(p jobs.Phase, r *jobs.Record) *jobs.Record {
	r.Phase = p
	return r
}

func TestRestartOf(t *testing.T) {
	ptr := func(at time.Time) *time.Time { return &at }
	evening, two := ptr(hostTime(24, 20, 0)), []string{"RevGuns", "VPP"}
	starting := inPhase(jobs.PhaseStarting, countdown(jobs.KindStart, jobs.ReasonManual))
	starting.Updated = hostTime(24, 17, 45)
	queued := inPhase(jobs.PhaseDeploying, countdown(jobs.KindRestart, jobs.ReasonUpdate, two...))
	queued.Queued = true
	failed := inPhase(jobs.PhaseFailed, countdown(jobs.KindRestart, jobs.ReasonManual))
	failed.Error = "the start failed: exit status 1"
	stopFailed := inPhase(jobs.PhaseFailed, countdown(jobs.KindStop, jobs.ReasonManual))
	stopFailed.Error = "the stop failed: timeout"
	hidden := inPhase(jobs.PhaseInterrupted, countdown(jobs.KindRestart, jobs.ReasonManual))
	upgrade := countdown(jobs.KindRestart, jobs.ReasonUpgrade)
	upgrade.Actor, upgrade.Build = "anna", "17"
	web := countdown(jobs.KindRestart, jobs.ReasonManual)
	web.Actor = "web:76561198000000001"
	overdue := inPhase(jobs.PhaseKicked, countdown(jobs.KindRestart, jobs.ReasonScheduled))
	overdue.DownAt = hostTime(24, 17, 47)
	far := countdown(jobs.KindRestart, jobs.ReasonScheduled)
	far.DownAt = hostTime(25, 0, 53)
	mark := func(m jobs.Mark) *jobs.Mark { return &m }
	anna := mark(jobs.Mark{Since: hostTime(24, 14, 10), By: "anna"})

	for name, tc := range map[string]struct {
		state jobs.State
		want  restartView // Text, Short and what is set beside them
	}{
		"update":            {jobs.State{Server: "active", Job: countdown(jobs.KindRestart, jobs.ReasonUpdate, two...)}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "mod update", Long: "Mod update: RevGuns, VPP", JobID: "9f2c41d07be6a835"}},
		"manual":            {jobs.State{Server: "active", Job: countdown(jobs.KindRestart, jobs.ReasonManual, two...)}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "by anna", Long: "By anna", JobID: "9f2c41d07be6a835"}},
		"by a web person":   {jobs.State{Server: "active", Job: web}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "by 76561198000000001", Long: "By 76561198000000001", JobID: web.ID}},
		"scheduled":         {jobs.State{Server: "active", Job: countdown(jobs.KindRestart, jobs.ReasonScheduled, two...)}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "scheduled", Long: "Scheduled", JobID: "9f2c41d07be6a835"}},
		"upgrade":           {jobs.State{Server: "active", Job: upgrade}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "server update", Long: "Server update to build 17, by anna", JobID: upgrade.ID}},
		"stop":              {jobs.State{Server: "active", Job: countdown(jobs.KindStop, jobs.ReasonManual)}, restartView{Tone: "soon", Text: "stop 18:00, in 12 min", Short: "by anna", Long: "By anna", JobID: "9f2c41d07be6a835"}},
		"locked":            {jobs.State{Server: "active", Job: inPhase(jobs.PhaseLocked, countdown(jobs.KindRestart, jobs.ReasonScheduled))}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "scheduled", Long: "Scheduled", JobID: "9f2c41d07be6a835"}},
		"overdue":           {jobs.State{Server: "active", Job: overdue}, restartView{Tone: "soon", Text: "restart 17:47, now", Short: "scheduled", Long: "Scheduled", JobID: overdue.ID}},
		"hours away":        {jobs.State{Server: "active", Job: far}, restartView{Tone: "soon", Text: "restart tomorrow 00:53, in 7 h 5 min", Short: "scheduled", Long: "Scheduled", JobID: far.ID}},
		"with other mods":   {jobs.State{Server: "active", Job: countdown(jobs.KindRestart, jobs.ReasonScheduled), Next: evening, Waiting: two, WaitingAt: evening}, restartView{Tone: "soon", Text: "restart 18:00, in 12 min", Short: "scheduled, installs 2 mod updates", Long: "Scheduled", JobID: "9f2c41d07be6a835", Waiting: "2 mod updates waiting, this restart installs them", Mods: two}},
		"next":              {jobs.State{Server: "active", Next: evening, Waiting: two, WaitingAt: evening, WaitingWhy: "a restart was cancelled"}, restartView{Text: "next restart 20:00", Short: "scheduled, installs 2 mod updates", Long: "Scheduled", Waiting: "2 mod updates waiting, install at 20:00", Mods: two, Why: "a restart was cancelled"}},
		"next tomorrow":     {jobs.State{Server: "active", Next: ptr(hostTime(25, 4, 0)), Waiting: two[:1], WaitingAt: ptr(hostTime(25, 4, 0))}, restartView{Text: "next restart tomorrow 04:00", Short: "scheduled, installs 1 mod update", Long: "Scheduled", Waiting: "1 mod update waiting, installs tomorrow 04:00", Mods: two[:1]}},
		"only next":         {jobs.State{Server: "active", Next: ptr(hostTime(25, 4, 0))}, restartView{Text: "next restart tomorrow 04:00", Short: "scheduled", Long: "Scheduled"}},
		"next year":         {jobs.State{Server: "active", Next: ptr(hostTime(33, 4, 0))}, restartView{Text: "next restart 2 Jan 04:00", Short: "scheduled", Long: "Scheduled"}},
		"next is over":      {jobs.State{Server: "active", Next: ptr(hostTime(24, 17, 0))}, restartView{Tone: "stale", Text: "restart was due 17:00", Short: "scheduled", Long: "Scheduled"}},
		"no answer":         {jobs.State{NextUnknown: true, WaitingUnknown: true}, restartView{Tone: "stale", Text: "restart time unknown", Short: "systemd does not answer", Long: "Systemd does not answer", Waiting: "it is not known which mod updates wait"}},
		"unreadable":        {jobs.State{Server: "active", NextUnknown: true}, restartView{Tone: "stale", Text: "restart time unknown", Short: "the timer or a record cannot be read", Long: "The timer or a record cannot be read"}},
		"no schedule":       {jobs.State{Server: "active", Waiting: two[:1]}, restartView{Text: "no restart scheduled", Short: "1 mod update waiting", Waiting: "1 mod update waiting, installs at the next start", Mods: two[:1]}},
		"nothing":           {jobs.State{Server: "active"}, restartView{Text: "no restart scheduled"}},
		"maintenance":       {jobs.State{Server: "inactive", Maintenance: anna}, restartView{Tone: "down", Text: "in maintenance since 14:10", Short: "stopped by anna", Long: "Stopped by anna"}},
		"since yesterday":   {jobs.State{Server: "failed", Maintenance: mark(jobs.Mark{Since: hostTime(23, 14, 10), By: jobs.AnAdmin})}, restartView{Tone: "down", Text: "in maintenance since yesterday 14:10", Short: "stopped by an admin", Long: "Stopped by an admin"}},
		"unreadable mark":   {jobs.State{Server: "inactive", Maintenance: mark(jobs.Mark{})}, restartView{Tone: "down", Text: "in maintenance"}},
		"mark, no answer":   {jobs.State{Maintenance: anna, NextUnknown: true}, restartView{Tone: "stale", Text: "in maintenance since 14:10", Short: "systemd does not answer", Long: "Systemd does not answer"}},
		"down":              {jobs.State{Server: "failed", Next: evening}, restartView{Tone: "down", Text: "server is down", Short: "not in maintenance", Long: "Not in maintenance, next restart 20:00"}},
		"inactive":          {jobs.State{Server: "inactive"}, restartView{Tone: "down", Text: "server is down", Short: "not in maintenance", Long: "Not in maintenance"}},
		"down, unreadable":  {jobs.State{Server: "inactive", NextUnknown: true}, restartView{Tone: "down", Text: "server is down", Short: "the state of its restart cannot be read", Long: "The state of its restart cannot be read"}},
		"systemd starts it": {jobs.State{Server: "activating", Next: evening}, restartView{Text: "starting"}},
		"systemd stops it":  {jobs.State{Server: "deactivating", Next: evening}, restartView{Text: "stopping"}},
		"queued":            {jobs.State{Server: "queued", Next: evening}, restartView{Text: "waiting for systemd"}},
		"checking":          {jobs.State{Server: "active", Job: inPhase(jobs.PhaseChecking, countdown(jobs.KindRestart, jobs.ReasonManual))}, restartView{Text: "checking the configuration", Short: "by anna", Long: "By anna", JobID: "9f2c41d07be6a835"}},
		"stopping":          {jobs.State{Server: "deactivating", Job: inPhase(jobs.PhaseStopping, countdown(jobs.KindRestart, jobs.ReasonUpdate, two...))}, restartView{Text: "stopping", Short: "mod update", Long: "Mod update: RevGuns, VPP"}},
		"deploying":         {jobs.State{Server: "inactive", Job: inPhase(jobs.PhaseDeploying, countdown(jobs.KindRestart, jobs.ReasonUpdate, two...))}, restartView{Text: "installing 2 mod updates", Short: "mod update", Long: "Mod update: RevGuns, VPP"}},
		"deploying others":  {jobs.State{Server: "inactive", Waiting: two[:1], Job: inPhase(jobs.PhaseDeploying, countdown(jobs.KindRestart, jobs.ReasonScheduled))}, restartView{Text: "installing 1 mod update", Short: "scheduled", Long: "Scheduled"}},
		"deploying both":    {jobs.State{Server: "inactive", Waiting: []string{"VPP", "CF"}, Job: inPhase(jobs.PhaseDeploying, countdown(jobs.KindRestart, jobs.ReasonUpdate, two...))}, restartView{Text: "installing 3 mod updates", Short: "mod update", Long: "Mod update: RevGuns, VPP"}},
		"deploying a build": {jobs.State{Server: "inactive", Job: inPhase(jobs.PhaseDeploying, countdown(jobs.KindRestart, jobs.ReasonUpgrade))}, restartView{Text: "installing the server update", Short: "server update", Long: "Server update"}},
		"deploying nothing": {jobs.State{Server: "inactive", Job: inPhase(jobs.PhaseDeploying, countdown(jobs.KindRestart, jobs.ReasonScheduled))}, restartView{Text: "preparing the start", Short: "scheduled", Long: "Scheduled"}},
		"starting":          {jobs.State{Server: "activating", Job: starting}, restartView{Text: "starting, since 3 min", Short: "by anna", Long: "By anna"}},
		"its turn":          {jobs.State{Server: "inactive", Job: queued}, restartView{Text: "waiting for its turn to start", Short: "mod update", Long: "Mod update: RevGuns, VPP"}},
		"after a reboot":    {jobs.State{Server: "activating", Job: inPhase(jobs.PhaseStopping, countdown(jobs.KindStart, jobs.ReasonReboot))}, restartView{Text: "stopping", Short: "after a host reboot", Long: "After a host reboot"}},
		"another phase":     {jobs.State{Server: "active", Job: inPhase("tidying", countdown(jobs.KindRestart, "whim"))}, restartView{Text: "restart is running", Short: "whim", Long: "Whim"}},
		"failed":            {jobs.State{Server: "active", Job: failed, Next: evening}, restartView{Text: "next restart 20:00", Short: "scheduled", Long: "Scheduled", Failed: "the restart failed: the start failed: exit status 1"}},
		"failed and down":   {jobs.State{Server: "failed", Job: stopFailed}, restartView{Tone: "down", Text: "server is down", Short: "not in maintenance", Long: "Not in maintenance", Failed: "the stop failed: timeout"}},
		"a hidden error":    {jobs.State{Server: "active", Job: hidden}, restartView{Text: "no restart scheduled", Failed: "the restart was interrupted"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := restartOf(admin.Status{Restart: &tc.state}, at1748)
			got = restartView{Tone: got.Tone, Text: got.Text, Short: got.Short, Long: got.Long, JobID: got.JobID, Waiting: got.Waiting, Mods: got.Mods, Why: got.Why, Failed: got.Failed}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestRestartOfTheCountdownLine(t *testing.T) {
	r := countdown(jobs.KindRestart, jobs.ReasonUpdate)
	v := restartOf(admin.Status{Restart: &jobs.State{Server: "active", Job: r}}, at1748)
	assert.Equal(t, r.DownAt, v.At)
	assert.Equal(t, hostTime(24, 17, 30), v.Begin, "the countdown, not the check before it")
	assert.Equal(t, []time.Time{r.LockAt, r.KickAt, r.DownAt}, []time.Time{v.Lock, v.Kick, v.Down})
	assert.InDelta(t, 0.6, v.Part, 0.001)

	for name, r := range map[string]*jobs.Record{
		"before it": inPhase(jobs.PhaseChecking, countdown(jobs.KindRestart, jobs.ReasonUpdate)),
		"after it":  inPhase(jobs.PhaseStopping, countdown(jobs.KindRestart, jobs.ReasonUpdate)),
		"none":      {Request: jobs.Request{Kind: jobs.KindRestart}, Phase: jobs.PhaseAnnouncing, DownAt: hostTime(24, 18, 0)},
	} {
		assert.Zero(t, restartOf(admin.Status{Restart: &jobs.State{Job: r}}, at1748).Down, name)
	}
	r = countdown(jobs.KindRestart, jobs.ReasonUpdate)
	late := restartOf(admin.Status{Restart: &jobs.State{Job: r}}, hostTime(24, 18, 5))
	assert.InDelta(t, 1, late.Part, 0, "never beyond its end")
}

// The marks of the countdown line: the lock is named above it and the kick below, so that they never meet.
func TestRestartKeys(t *testing.T) {
	at := func(hour, minute int) time.Time { return hostTime(24, hour, minute) }
	for name, tc := range map[string]struct {
		lock, kick time.Time
		want       []cdKey
	}{
		"both":         {at(17, 53), at(17, 57), []cdKey{{"lock", "17:53", "76.7%", true}, {"kick", "17:57", "90.0%", false}}},
		"same time":    {at(17, 57), at(17, 57), []cdKey{{"lock and kick", "17:57", "90.0%", true}}},
		"no kick":      {at(17, 53), at(18, 0), []cdKey{{"lock", "17:53", "76.7%", true}}},
		"no lock":      {at(18, 0), at(17, 57), []cdKey{{"kick", "17:57", "90.0%", false}}},
		"none":         {at(18, 0), at(18, 0), nil},
		"at the start": {at(17, 30), at(18, 0), []cdKey{{"lock", "17:30", "0.0%", true}}},
	} {
		v := restartView{Begin: at(17, 30), Lock: tc.lock, Kick: tc.kick, Down: at(18, 0)}
		assert.Equal(t, tc.want, v.Keys(), name)
	}
}

// The tooltip of the bar has everything that can be cut off, once.
func TestRestartTitle(t *testing.T) {
	for _, tc := range []struct{ short, long, want string }{
		{"scheduled, installs 5 mod updates", "Scheduled", "Scheduled, installs 5 mod updates"},
		{"mod update", "Mod update: RevGuns, VPP", "Mod update: RevGuns, VPP"},
		{"server update, installs 2 mod updates", "Server update to build 17, by anna", "Server update, installs 2 mod updates. Server update to build 17, by anna"},
		{"1 mod update waiting", "", "1 mod update waiting"},
		{"by anna", "By anna", "By anna"},
	} {
		assert.Equal(t, tc.want, restartView{Short: tc.short, Long: tc.long}.Title())
	}
}

// A minute that has begun counts: at 17:48:30 the restart at 18:00 is 12 minutes away.
func TestRestartOfRoundsUp(t *testing.T) {
	s := admin.Status{Restart: &jobs.State{Job: countdown(jobs.KindRestart, jobs.ReasonUpdate)}}
	assert.Equal(t, "restart 18:00, in 12 min", restartOf(s, at1748.Add(30*time.Second)).Text)
	assert.Equal(t, "restart 18:00, in 1 min", restartOf(s, hostTime(24, 17, 59).Add(59*time.Second)).Text)
	assert.Equal(t, "restart 18:00, now", restartOf(s, hostTime(24, 18, 0)).Text)
}

// The status of a dzo serve from before the restart jobs has only the time.
func TestRestartOfAnOlderServe(t *testing.T) {
	next := at1748.Add(12*time.Minute + 20*time.Second)
	assert.Equal(t, restartView{Text: "restart in 12m", At: next, stem: "restart ", left: "in 12m", short: true}, restartOf(admin.Status{NextRestart: &next}, at1748))
	assert.Equal(t, "restart now", restartOf(admin.Status{NextRestart: &next}, next).Text)
	assert.Empty(t, restartOf(admin.Status{}, at1748).Text)
}

// webControl has a history. The pages of this file ask for nothing else.
type webControl struct {
	api.Control
	history []jobs.Entry
	err     error
}

func (c webControl) History(_ string, limit int) ([]jobs.Entry, error) {
	return c.history[:min(limit, len(c.history))], c.err
}

func (c webControl) ConfigState(context.Context) (api.ConfigState, error) {
	return api.ConfigState{}, nil
}

func restartEnv(t *testing.T, role api.Role) *env {
	t.Helper()
	e := newEnv(t, role)
	e.srv.now = func() time.Time { return at1748 }
	return e
}

func TestRestartPages(t *testing.T) {
	e := restartEnv(t, api.RoleOperator)
	last := jobs.Entry{Time: hostTime(23, 4, 1), Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: []string{"<b>CF</b>"}, Result: jobs.PhaseDone, Seconds: 95}
	h := []jobs.Entry{last}
	for i := range 14 {
		h = append(h, jobs.Entry{Time: hostTime(20-i, 4, 0), Kind: jobs.KindRestart, Reason: jobs.ReasonScheduled, Result: jobs.PhaseDone})
	}
	h[1] = jobs.Entry{Time: hostTime(22, 12, 0), Kind: jobs.KindStop, Reason: jobs.ReasonManual, Actor: "<i>eve</i>", Result: jobs.PhaseCancelled, EndedBy: "bob"}
	h[2] = jobs.Entry{Time: hostTime(21, 12, 0), Kind: jobs.KindStart, Reason: jobs.ReasonManual, Actor: "web:" + fixturePerson, Result: jobs.PhaseFailed, Error: "<u>no</u> disk"}
	e.api.Control = webControl{history: h}
	job := countdown(jobs.KindRestart, jobs.ReasonUpdate, "<b>RevGuns</b>")
	job.Actor = "<b>anna</b>"
	e.hub.SetRestart(jobs.State{Server: "active", Job: job, Waiting: []string{"<b>VPP</b>"}, Last: &last})

	const base = "/b/main/i/alpha"
	for _, path := range []string{base, base + "/map", base + "/events", base + "/restart/bar", base + "/restart/full", "/", "/servers"} {
		code, body, _ := e.get(path)
		require.Equal(t, 200, code, path)
		assert.NotContains(t, body, "template error", path)
		assert.NotContains(t, body, "ZgotmplZ", path)
		assert.Contains(t, strip(body), "restart 18:00, in 12 min", path)
		for _, tag := range []string{"<b>RevGuns", "<b>VPP", "<b>anna", "<b>CF", "<i>eve", "<u>no"} {
			assert.NotContains(t, body, tag, path)
		}
	}
	for _, path := range []string{base, base + "/map", base + "/events"} {
		_, body, _ := e.get(path)
		assert.Contains(t, body, `hx-get="/b/main/i/alpha/restart/bar"`, path)
		assert.Contains(t, body, `dzo:restart from:body, every 15s`, path)
		assert.Contains(t, body, `class="st-players"`, "the other facts stay: "+path)
	}
	_, body, _ := e.get(base + "/events")
	assert.Contains(t, body, "/stream?only=feed,status")

	for _, path := range []string{base + "/restart/bar", base + "/restart/full", "/servers"} {
		_, body, hdr := e.get(path)
		assert.NotContains(t, body, "<html", path)
		assert.NotContains(t, body, "<header", path)
		assert.Equal(t, "no-store", hdr.Get("Cache-Control"), path)
	}
	_, body, _ = e.get("/servers")
	assert.Contains(t, body, `href="/b/main/i/alpha"`)
	assert.Contains(t, body, `role="img"`)
	assert.Contains(t, strip(body), "lock 17:53")
	assert.Contains(t, body, "from 17:30, the server is locked at 17:53, the players are kicked at 17:57, restart at 18:00")

	for _, path := range []string{base, base + "/restart/full"} {
		_, body, _ := e.get(path)
		text := strip(body)
		assert.Contains(t, text, "yesterday 04:01", path)
		assert.Contains(t, text, "mod update: &lt;b&gt;CF&lt;/b&gt;", path)
		assert.Contains(t, text, "done in 1 min 35 s", path)
		assert.Contains(t, text, "cancelled by bob", path)
		assert.Contains(t, text, "by &lt;i&gt;eve&lt;/i&gt;", path)
		assert.Contains(t, text, "by Fixture", "the person who looks is called by name: "+path)
		assert.Contains(t, text, "failed: &lt;u&gt;no&lt;/u&gt; disk", path)
		assert.Contains(t, text, "&lt;b&gt;VPP&lt;/b&gt;", "the waiting mods: "+path)
		assert.Equal(t, 10, strings.Count(body, `<tr class="rh"`), path)
	}
}

// The note of a restart is shown beside its result, escaped, and it does not make the row a failure.
func TestTheHistoryShowsTheNote(t *testing.T) {
	e := restartEnv(t, api.RoleOperator)
	h := []jobs.Entry{{Time: hostTime(23, 4, 1), Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "anna",
		Result: jobs.PhaseDone, Note: "no snapshot before the changed mod list: <b>no</b> space"}}
	e.api.Control = webControl{history: h}
	e.hub.SetRestart(jobs.State{Server: "active"})
	for _, path := range []string{"/b/main/i/alpha", "/b/main/i/alpha/restart/full"} {
		code, body, _ := e.get(path)
		require.Equal(t, 200, code, path)
		assert.NotContains(t, body, "template error", path)
		assert.Contains(t, body, "no snapshot before the changed mod list: &lt;b&gt;no&lt;/b&gt; space", path)
		assert.NotContains(t, body, "<b>no</b>", path)
		assert.NotContains(t, body, "rfailed", "the note is no failure: "+path)
	}
}

// A page that was made while dzo serve did not answer shows the restarts later, without a reload.
func TestRestartPagesMadeWithoutAStatus(t *testing.T) {
	e := restartEnv(t, api.RoleAdmin)
	e.hub.SetRestart(jobs.State{Server: "active"})
	rest := e.toAPI()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/instances/alpha") {
			http.Error(w, "away", http.StatusBadGateway)
			return
		}
		rest.ServeHTTP(w, r)
	}))
	t.Cleanup(broken.Close)
	e.srv.backend("main").Client.Base = broken.URL
	for _, page := range []string{"", "/map", "/events"} {
		_, body, _ := e.get("/b/main/i/alpha" + page)
		assert.Contains(t, body, `hx-get="/b/main/i/alpha/restart/bar"`, page)
		assert.NotContains(t, body, "template error", page)
	}
}

// A poll of the pages does not wait long for a dzo serve that hangs, and does not count as a use of the session.
func TestPollsOfThePages(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.srv.pollWait = 50 * time.Millisecond
	rest := e.toAPI()
	var hang atomic.Bool
	var polls, others atomic.Int64
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Dzo-Poll") == "1" {
			polls.Add(1)
		} else {
			others.Add(1)
		}
		if hang.Load() {
			<-r.Context().Done()
			return
		}
		rest.ServeHTTP(w, r)
	}))
	t.Cleanup(between.Close)
	e.srv.backend("main").Client.Base = between.URL
	e.get("/") // the pages ask once whether there are logins, which has nothing to do with a session
	polls.Store(0)
	others.Store(0)
	ask := func(path string, hdr map[string]string) int {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.web.URL+path, nil)
		require.NoError(t, err)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	poll := map[string]string{"X-Dzo-Poll": "1", "HX-Request": "true"}
	parts := []string{"/servers", "/b/main/i/alpha/restart/bar", "/b/main/i/alpha/restart/full"}
	for _, path := range parts {
		e.srv.forgetInfo(e.session)
		require.Equal(t, 200, ask(path, poll), path)
	}
	assert.Zero(t, others.Load(), "every request for a poll says so")
	n := polls.Load()
	e.srv.forgetInfo(e.session)
	require.Equal(t, 200, ask("/", nil))
	assert.Equal(t, n, polls.Load(), "a page is no poll")

	hang.Store(true)
	for _, path := range parts {
		e.srv.forgetInfo(e.session) // the check of the session hangs too
		assert.Equal(t, 502, ask(path, poll), path)
	}
}

// The stream of a page is open for as long as the page is, and the map asks for tiles also when it follows a
// player. Neither is a use of the session. What only has such a name is one.
func TestTheStreamAndTheTilesAreNoUse(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	for _, name := range []string{"stream", "tiles"} {
		e.api.Hubs.Add(admin.NewHub(name))
	}
	rest := e.toAPI()
	asked := make(chan string, 20)
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Header.Get("X-Dzo-Poll")
		rest.ServeHTTP(w, r)
	}))
	t.Cleanup(between.Close)
	e.get("/")
	e.srv.backend("main").Client.Base = between.URL
	e.srv.pollWait = time.Nanosecond // is not for these
	for _, tc := range []struct {
		path string
		poll string
	}{
		{"/b/main/i/alpha/stream?only=feed,status", "1"},
		{"/b/main/i/stream/stream?only=feed,status", "1"},
		{"/b/main/tiles/enoch/metadata.json", "1"},
		{"/b/main/i/stream", ""},
		{"/b/main/i/tiles", ""},
	} {
		e.srv.forgetInfo(e.session)
		ctx, cancel := context.WithCancel(t.Context())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.web.URL+tc.path, nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		cancel()
		_ = resp.Body.Close()
		assert.Equal(t, tc.poll, <-asked, "%s: the check of the session", tc.path)
		assert.Equal(t, tc.poll, <-asked, "%s: the request itself", tc.path)
		for len(asked) > 0 {
			<-asked
		}
	}
}

// strip is the text of a page, with single spaces.
func strip(body string) string {
	var b strings.Builder
	in := false
	for _, r := range body {
		switch {
		case r == '<':
			in = true
		case r == '>' && in:
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Below operator the API leaves out who did it and what went wrong. The pages still read well.
func TestRestartPagesOfAViewer(t *testing.T) {
	e := restartEnv(t, api.RoleViewer)
	e.api.Control = webControl{history: []jobs.Entry{{Time: hostTime(24, 12, 0), Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "anna", Result: jobs.PhaseFailed, Error: "secret path"}}}
	failed := inPhase(jobs.PhaseFailed, countdown(jobs.KindRestart, jobs.ReasonManual))
	failed.Error = "secret path"
	e.hub.SetRestart(jobs.State{Server: "active", Job: failed, Last: &jobs.Entry{}})
	_, body, _ := e.get("/b/main/i/alpha")
	text := strip(body)
	assert.Contains(t, text, "the restart failed")
	assert.NotContains(t, text, "the restart failed:")
	assert.Contains(t, text, "by an admin")
	assert.NotContains(t, body, "secret path")
	assert.NotContains(t, body, "anna")

	e.hub.SetRestart(jobs.State{Server: "active", Job: countdown(jobs.KindRestart, jobs.ReasonManual)})
	for _, path := range []string{"/", "/b/main/i/alpha", "/b/main/i/alpha/map"} {
		_, body, _ := e.get(path)
		assert.NotContains(t, strings.ToLower(strip(body)), "cancel", path)
	}
}

func TestRestartHistoryThatCannotBeRead(t *testing.T) {
	e := restartEnv(t, api.RoleViewer)
	e.api.Control = webControl{err: errors.New("disk")}
	e.hub.SetRestart(jobs.State{Server: "active", LastUnknown: true})
	_, body, _ := e.get("/b/main/i/alpha/restart/full")
	assert.Contains(t, strip(body), "The history of the restarts cannot be read.")
	e.api.Control = webControl{}
	e.hub.SetRestart(jobs.State{Server: "active"})
	_, body, _ = e.get("/b/main/i/alpha/restart/full")
	assert.NotContains(t, strip(body), "cannot be read")
	assert.Contains(t, strip(body), "No restart is recorded yet.")
}

// toAPI passes requests on to the API of the pages.
func (e *env) toAPI() *httputil.ReverseProxy {
	e.t.Helper()
	now, err := url.Parse(e.srv.backend("main").Client.Base)
	require.NoError(e.t, err)
	p := httputil.NewSingleHostReverseProxy(now)
	p.FlushInterval = -1 // for the stream
	return p
}

// olderServe puts a dzo serve from before the restart jobs in front of the API.
func (e *env) olderServe() {
	e.t.Helper()
	rest := e.toAPI()
	rest.ModifyResponse = func(r *http.Response) error {
		if !strings.Contains(r.Request.URL.Path, "/instances") || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") || r.StatusCode != 200 {
			return nil
		}
		defer func() { _ = r.Body.Close() }()
		var v any
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			return err
		}
		list, ok := v.([]any)
		if !ok {
			list = []any{v}
		}
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				delete(m, "restart")
			}
		}
		b, err := json.Marshal(v)
		rec := httptest.NewRecorder()
		_, _ = rec.Write(b)
		r.Body, r.ContentLength = rec.Result().Body, int64(len(b))
		r.Header.Set("Content-Length", fmt.Sprint(len(b)))
		return err
	}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/restarts") {
			http.NotFound(w, r)
			return
		}
		if only := r.URL.Query().Get("only"); only != "" && only != "feed" {
			http.Error(w, `{"error":"only must be feed"}`, http.StatusBadRequest)
			return
		}
		rest.ServeHTTP(w, r)
	}))
	e.t.Cleanup(old.Close)
	e.srv.backend("main").Client.Base = old.URL
}

func TestRestartPagesOfAnOlderServe(t *testing.T) {
	e := restartEnv(t, api.RoleAdmin)
	next := at1748.Add(47*time.Minute + 30*time.Second)
	e.hub.SetRestart(jobs.State{Next: &next})
	e.olderServe()
	for _, path := range []string{"/", "/servers", "/b/main/i/alpha", "/b/main/i/alpha/map", "/b/main/i/alpha/events", "/b/main/i/alpha/restart/bar", "/b/main/i/alpha/restart/full"} {
		code, body, _ := e.get(path)
		require.Equal(t, 200, code, path)
		assert.Contains(t, strip(body), "restart in 47m", path)
		assert.NotContains(t, strip(body), "404", path) // the CSRF token can have these digits
		assert.NotContains(t, body, "history of the restarts", path)
	}
}

// A dzo serve can know the state of the restarts and have no route for the history.
func TestRestartPagesWithoutTheHistory(t *testing.T) {
	e := restartEnv(t, api.RoleAdmin)
	e.hub.SetRestart(jobs.State{Server: "active"})
	rest := e.toAPI()
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/restarts") {
			http.NotFound(w, r)
			return
		}
		rest.ServeHTTP(w, r)
	}))
	t.Cleanup(old.Close)
	e.srv.backend("main").Client.Base = old.URL
	code, body, _ := e.get("/b/main/i/alpha/restart/full")
	require.Equal(t, 200, code)
	assert.Contains(t, strip(body), "no restart scheduled")
	assert.NotContains(t, body, "history of the restarts")
	assert.NotContains(t, body, "rhist")
}

// A part of a page that the API did not answer is an error: the page keeps what it shows, and marks it.
func TestRestartPartsSayWhenTheyAreNotCurrent(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	for _, path := range []string{"/b/main/i/nope/restart/bar", "/b/main/i/nope/restart/full", "/b/nope/i/alpha/restart/bar", "/b/nope/i/alpha/restart/full"} {
		code, _, _ := e.get(path)
		assert.Equal(t, 404, code, path)
	}
	code, _, _ := e.get("/servers") // which also makes the session known for the next seconds
	require.Equal(t, 200, code)
	e.srv.backend("main").Client.Base = "http://127.0.0.1:1"
	for _, path := range []string{"/servers", "/b/main/i/alpha/restart/bar", "/b/main/i/alpha/restart/full"} {
		code, _, _ := e.get(path)
		assert.Equal(t, 502, code, path)
	}
}

// doer is a Control that notes what it is asked to do.
type doer struct {
	webControl
	launch func(jobs.Request) error // nil means that it works

	mu                                      sync.Mutex
	config                                  api.ConfigState
	configErr, cancelErr, markErr, applyErr error
	requests                                []jobs.Request
	cancels, marks, applied                 []string
}

func (d *doer) ConfigState(context.Context) (api.ConfigState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.config, d.configErr
}

func (d *doer) Launch(_ context.Context, r jobs.Request) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, r)
	if d.launch != nil {
		if err := d.launch(r); err != nil {
			return "", err
		}
	}
	return "job-of-" + r.Instance, nil
}

func (d *doer) Cancel(_ context.Context, name, id, _ string) (jobs.Record, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cancels = append(d.cancels, name+" "+id)
	return jobs.Record{Request: jobs.Request{ID: id, Instance: name}}, d.cancelErr
}

func (d *doer) SetStartAfterReboot(_ context.Context, name string, v bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.marks = append(d.marks, fmt.Sprint(name, " ", v))
	return d.markErr
}

func (d *doer) Apply(_ context.Context, actor string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.applied = append(d.applied, actor)
	return d.applyErr
}

func (d *doer) NotLaunched(jobs.Request, string) error { return nil }

func (d *doer) State(context.Context, string) (jobs.State, error) {
	return jobs.State{Server: "active"}, nil
}

// asked returns the launches so far, by server, and forgets them.
func (d *doer) asked() []jobs.Request {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.requests
	d.requests = nil
	slices.SortFunc(out, func(a, b jobs.Request) int { return strings.Compare(a.Instance, b.Instance) })
	return out
}

func (d *doer) set(f func(*doer)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

// doerEnv is an env with the server alpha, which runs, and a Control that can do everything.
func doerEnv(t *testing.T, role api.Role) (*env, *doer) {
	t.Helper()
	e := restartEnv(t, role)
	d := &doer{}
	e.api.Control = d
	e.hub.SetRestart(running())
	return e, d
}

func running() jobs.State {
	return jobs.State{Server: "active", Announce: jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3, Text: `Back "soon"`}}
}

func counting(kind jobs.Kind) jobs.State {
	s := running()
	s.Job = countdown(kind, jobs.ReasonManual)
	return s
}

func inMaintenance(reboot bool) jobs.State {
	s := running()
	s.Server, s.Maintenance = "inactive", &jobs.Mark{Since: hostTime(24, 14, 10), By: "anna", StartAfterReboot: reboot}
	return s
}

// online makes the mod of alpha report these players.
func (e *env) online(names ...string) {
	e.t.Helper()
	req := admin.SyncRequest{Proto: 1, Hello: true, ModVersion: "0.1.0", World: "enoch", Players: []admin.Player{}}
	for i, n := range names {
		req.Players = append(req.Players, admin.Player{SteamID: fmt.Sprint(76561198000000100 + i), Name: n, Alive: true})
	}
	e.hub.Sync(req)
}

// field is the tag of the input with a name.
func field(t *testing.T, body, name string) string {
	t.Helper()
	i := strings.Index(body, ` name="`+name+`"`)
	require.GreaterOrEqual(t, i, 0, "no field %s in %s", name, body)
	return body[strings.LastIndex(body[:i], "<") : i+strings.Index(body[i:], ">")+1]
}

const restartForm = "/b/main/i/alpha/restart/form?kind=restart"
const stopForm = "/b/main/i/alpha/restart/form?kind=stop"

func TestRestartFormIsPrefilled(t *testing.T) {
	e, _ := doerEnv(t, api.RoleOperator)
	code, body, _ := e.get(restartForm)
	require.Equal(t, 200, code)
	for name, value := range map[string]string{"minutes": "30", "lock": "7", "kick": "3", "text": "Back &#34;soon&#34;"} {
		assert.Contains(t, field(t, body, name), ` value="`+value+`"`)
	}
	assert.Contains(t, body, `hx-post="/b/main/i/alpha/restart"`)
	assert.NotContains(t, body, "host reboot", "that is for a stop")
	assert.NotContains(t, body, "<html")

	// Without the settings nothing is guessed.
	e.hub.SetRestart(jobs.State{Server: "active", AnnounceUnknown: true})
	_, body, _ = e.get(restartForm)
	assert.Contains(t, strip(body), "The countdown in the settings of alpha is not known")
	for _, name := range []string{"minutes", "lock", "kick"} {
		assert.NotContains(t, field(t, body, name), "value=")
		assert.Contains(t, field(t, body, name), "required")
	}

	for _, path := range []string{"/b/main/i/alpha/restart/form?kind=start", "/b/main/i/alpha/restart/form", "/b/nope/i/alpha/restart/form?kind=stop"} {
		code, _, _ = e.get(path)
		assert.Equal(t, 404, code, path)
	}
	code, body, _ = e.get("/b/main/i/nope/restart/form?kind=stop")
	assert.Equal(t, 200, code, "the form shows why there is none")
	assert.Contains(t, body, "flash err")
	assert.NotContains(t, body, "hx-post")
}

func TestRestartNowNamesThePlayersOnline(t *testing.T) {
	e, _ := doerEnv(t, api.RoleOperator)
	confirm := func(path string) string {
		_, body, _ := e.get(path)
		_, rest, ok := strings.Cut(body, `data-confirm="`)
		require.True(t, ok, body)
		text, _, _ := strings.Cut(rest, `"`)
		return text
	}
	e.online("Bob", "Eve")
	assert.Equal(t, "Restart alpha now? 2 players are online: Bob, Eve.", confirm(restartForm))
	assert.Equal(t, "Stop alpha now? 2 players are online: Bob, Eve.", confirm(stopForm))
	assert.Equal(t, "Restart alpha now? 2 players are online: Bob, Eve.", confirm(restartForm+"&part=now"), "an open form refreshes it")
	e.online("Bob")
	assert.Equal(t, "Restart alpha now? 1 player is online: Bob.", confirm(restartForm))
	e.online()
	assert.Equal(t, "Restart alpha now? Nobody is online.", confirm(restartForm))
	e.online(`<b>"Bob"</b>`)
	assert.Contains(t, confirm(restartForm), "&lt;b&gt;&#34;Bob&#34;&lt;/b&gt;")
	var many []string
	for i := range 15 {
		many = append(many, fmt.Sprintf("P%d", i+1))
	}
	e.online(many...)
	assert.Equal(t, "Restart alpha now? 15 players are online: P1, P2, P3, P4, P5, P6, P7, P8, P9, P10 and 5 more.", confirm(restartForm))
	e.api.Hubs.Add(admin.NewHub("beta")).SetRestart(running())
	e.srv.forgetInfo(e.session)
	assert.Equal(t, "Restart beta now? It is not known who is online.", confirm("/b/main/i/beta/restart/form?kind=restart"))
}

func TestStopFormOffersTheRebootOption(t *testing.T) {
	e, d := doerEnv(t, api.RoleOperator)
	_, body, _ := e.get(stopForm)
	assert.Contains(t, strip(body), "Start again after a host reboot")
	assert.Contains(t, field(t, body, "reboot"), " checked")
	assert.NotContains(t, field(t, body, "text"), "value=", "the message of the settings speaks of a restart")
	assert.Contains(t, field(t, body, "text"), `placeholder="Server shutdown"`, "what the players see without a text")
	assert.Contains(t, field(t, body, "minutes"), ` value="30"`)

	e.hub.SetRestart(counting(jobs.KindRestart))
	_, body, _ = e.get(stopForm)
	assert.Contains(t, strip(body), "Its restart at 18:00 is replaced.")

	numbers := func(more ...string) url.Values {
		v := url.Values{"minutes": {"5"}, "lock": {"2"}, "kick": {"1"}, "text": {""}}
		for _, m := range more {
			v.Set(m, "1")
		}
		return v
	}
	_, body = e.post("/b/main/i/alpha/stop", numbers("reboot"), nil)
	assert.Contains(t, body, "flash ok")
	assert.Contains(t, strip(body), "alpha stops in 5 min")
	_, body = e.post("/b/main/i/alpha/stop", numbers("now"), nil)
	assert.Contains(t, strip(body), "alpha stops now")
	got := d.asked()
	require.Len(t, got, 2)
	assert.Equal(t, jobs.Timeline{Minutes: 5, Lock: 2, Kick: 1}, got[0].Timeline)
	assert.True(t, got[0].StartAfterReboot)
	assert.Equal(t, jobs.Timeline{}, got[1].Timeline, "now does not send the numbers of the form")
	assert.False(t, got[1].StartAfterReboot)
}

// What cannot be sent is told beside the fields, and the page keeps the form.
func TestRestartFormErrors(t *testing.T) {
	e, d := doerEnv(t, api.RoleOperator)
	for _, tc := range []struct{ minutes, lock, kick, text, want string }{
		{"5", "9", "1", "", "Lock cannot be more than Countdown (5), it is 9."},
		{"5", "2", "3", "", "Kick cannot be more than Lock (2), it is 3."},
		{"1441", "2", "1", "", "Countdown must be from 0 to 1440 minutes, it is 1441."},
		{"5", "2", "-1", "", "Kick must be from 0 to 1440 minutes, it is -1."},
		{"5", "", "1", "", "Countdown, Lock and Kick must be whole numbers of minutes."},
		{"five", "2", "1", "", "whole numbers"},
		{"0", "0", "0", "", "use Restart now"},
		{"5", "2", "1", strings.Repeat("ä", 201), "at most 400"},
	} {
		code, body, hdr := e.postAnswer("/b/main/i/alpha/restart", url.Values{"minutes": {tc.minutes}, "lock": {tc.lock}, "kick": {tc.kick}, "text": {tc.text}})
		assert.Equal(t, 200, code)
		assert.Contains(t, body, "flash err")
		assert.Contains(t, body, tc.want)
		assert.Empty(t, hdr.Get("HX-Retarget"), "it goes beside the fields")
		assert.NotContains(t, hdr.Get("HX-Trigger"), "dzo:close")
	}
	assert.Empty(t, d.asked())
	require.NoError(t, jobs.Timeline{Minutes: maxCountdown}.Validate())
	require.Error(t, jobs.Timeline{Minutes: maxCountdown + 1}.Validate(), "the limit of the form is that of a job")

	d.set(func(d *doer) {
		d.launch = func(jobs.Request) error {
			return &jobs.BusyError{Record: *countdown(jobs.KindRestart, jobs.ReasonManual)}
		}
	})
	form := url.Values{"minutes": {"5"}, "lock": {"2"}, "kick": {"1"}}
	_, body, hdr := e.postAnswer("/b/main/i/alpha/restart", form)
	assert.Contains(t, body, "flash err")
	assert.Contains(t, body, "by anna")
	assert.NotContains(t, body, "api: 409")
	assert.Equal(t, "dzo:refused", hdr.Get("HX-Trigger"), "the page looks at the server again")
	d.set(func(d *doer) { d.launch = nil })
	_, _, hdr = e.postAnswer("/b/main/i/alpha/restart", form)
	assert.Equal(t, "#flash", hdr.Get("HX-Retarget"))
	assert.Equal(t, "dzo:acted, dzo:close", hdr.Get("HX-Trigger"))
}

// between puts something between dzo web and the API: it answers what answer writes, and lets through what answer
// returns false for.
func (e *env) between(answer func(w http.ResponseWriter, r *http.Request) bool) {
	e.t.Helper()
	e.get("/")
	rest := e.toAPI()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !answer(w, r) {
			rest.ServeHTTP(w, r)
		}
	}))
	e.t.Cleanup(ts.Close)
	e.srv.backend("main").Client.Base = ts.URL
}

func answerWith(code int, contentType, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}
}

const gatewayPage = "<html><head><title>504 Gateway Time-out</title></head></html>"

// An outcome that is open is told as that, neither as done nor as failed.
func TestRestartWithAnOpenOutcome(t *testing.T) {
	e, _ := doerEnv(t, api.RoleAdmin)
	var now atomic.Value // of http.HandlerFunc
	e.between(func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet {
			return false
		}
		now.Load().(http.HandlerFunc)(w, r)
		return true
	})
	form := url.Values{"minutes": {"5"}, "lock": {"2"}, "kick": {"1"}, "id": {"x"}}
	const isOpen, isError = `class="flash open"`, `class="flash err"`
	const asJSON = "application/json"
	one := []string{"/i/alpha/restart", "/i/alpha/stop", "/i/alpha/start", "/i/alpha/job/cancel"}
	all := append([]string{"/i/alpha/maintenance", "/stop-all", "/start-all", "/apply"}, one...)
	for name, tc := range map[string]struct {
		answer            http.HandlerFunc
		on                []string
		class, text, does string
	}{
		"pending":                   {answerWith(202, asJSON, `{"instance":"alpha","pending":true}`), one, isOpen, "the outcome is open: dzo goes on with it", "dzo:acted, dzo:close"},
		"pending mark":              {answerWith(504, asJSON, `{"error":"it takes long, look at the state of the server later"}`), all[:1], isOpen, "the outcome is open: dzo goes on with it", "dzo:acted, dzo:close"},
		"no answer":                 {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, all, isOpen, "There was no answer, so the outcome is open", "dzo:acted"},
		"gateway":                   {answerWith(504, "text/html", gatewayPage), all, isOpen, "so the outcome is open: look at the state before you try again. (504 Gateway Timeout)", "dzo:acted"},
		"gateway without a body":    {answerWith(502, "text/plain", ""), all, isOpen, "(502 Bad Gateway)", "dzo:acted"},
		"refused by the gateway":    {answerWith(413, "text/html", "<html>too large</html>"), all, isError, "It was refused: 413 Request Entity Too Large.", "dzo:refused"},
		"refused by the API":        {answerWith(503, asJSON, `{"error":"dzo serve is shutting down"}`), all, isError, "Dzo serve is shutting down.", "dzo:refused"},
		"systemd does not answer":   {answerWith(504, asJSON, `{"error":"systemd-run: deadline"}`), one, isError, "Systemd-run: deadline.", "dzo:refused"},
		"an answer that is no JSON": {answerWith(200, "text/html", "<html>hello</html>"), all, isOpen, "outcome is open", "dzo:acted"},
	} {
		now.Store(tc.answer)
		for _, what := range tc.on {
			if what == "/apply" && name == "an answer that is no JSON" {
				continue // it reads no body
			}
			code, body, hdr := e.postAnswer("/b/main"+what, form)
			assert.Equal(t, 200, code, "%s: %s", name, what)
			assert.Contains(t, body, tc.class, "%s: %s", name, what)
			assert.Contains(t, strip(body), tc.text, "%s: %s", name, what)
			assert.NotContains(t, body, "html&gt;", "%s: %s", name, what)
			assert.Equal(t, tc.does, hdr.Get("HX-Trigger"), "%s: %s", name, what)
			assert.Equal(t, strings.Contains(tc.does, "close"), hdr.Get("HX-Retarget") == "#flash", "%s: %s: only what is done with the form leaves it", name, what)
		}
	}

	const done, open, bad = `{"instance":"a"}`, `{"instance":"b","pending":true}`, `{"instance":"c","error":"no disk"}`
	for _, tc := range []struct {
		results        []string
		heading, after string
		checks         int
	}{
		{[]string{done, done}, "All servers stop in 5 min", "The list above", 2},
		{[]string{open, open}, "The outcome is open for 2 of 2 servers", "dzo goes on with it. Look at the list above before you try again.", 0},
		{[]string{done, open, open, done}, "The outcome is open for 2 of 4 servers", "The others stop in 5 min.", 2},
		{[]string{done, bad}, "There was an error for 1 of 2 servers", "The other one stops in 5 min.", 1},
		{[]string{bad, bad}, "There was an error for 2 of 2 servers", "The list above", 0},
		{[]string{done, bad, open, open, done}, "There was an error for 1 of 5 servers, and the outcome is open for 2", "The others stop in 5 min.", 2},
		{[]string{bad, open}, "There was an error for 1 of 2 servers, and the outcome is open for 1", "dzo goes on with it.", 0},
	} {
		now.Store(answerWith(200, asJSON, "["+strings.Join(tc.results, ",")+"]"))
		_, body, _ := e.postAnswer("/b/main/stop-all", form)
		text := strip(body)
		assert.True(t, strings.HasPrefix(text, tc.heading+" "), "%v: %s", tc.results, text)
		assert.Contains(t, text, tc.after, "%v", tc.results)
		assert.Equal(t, tc.checks, strings.Count(body, "fa-check"), "%v: an open outcome is no success", tc.results)
		assert.Equal(t, tc.checks > 0, strings.Contains(text, "in 5 min"), "%v: %s", tc.results, text)
	}
	for _, tc := range []struct{ results, class, text string }{
		{done + "," + open, isOpen, "1 server starts. The outcome is open for b: dzo goes on with it."},
		{open + "," + bad, isError, "The outcome is open for b: dzo goes on with it. c: no disk."},
	} {
		now.Store(answerWith(200, asJSON, "["+tc.results+"]"))
		_, body, hdr := e.postAnswer("/b/main/start-all", nil)
		assert.Contains(t, body, tc.class, tc.results)
		assert.Contains(t, strip(body), tc.text)
		assert.Contains(t, hdr.Get("HX-Trigger"), "dzo:acted", "the page looks at what the others do")
	}
}

// Who only looked changed nothing: that it failed says nothing about an outcome.
func TestFailedReadsAreNoOutcome(t *testing.T) {
	e, _ := doerEnv(t, api.RoleAdmin)
	var now atomic.Value // of http.HandlerFunc
	e.between(func(w http.ResponseWriter, r *http.Request) bool {
		now.Load().(http.HandlerFunc)(w, r)
		return true
	})
	for name, tc := range map[string]struct {
		answer http.HandlerFunc
		why    string
	}{
		"no answer": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, "cannot be read: Get "},
		"gateway":   {answerWith(504, "text/html", gatewayPage), "cannot be read: 504 Gateway Timeout."},
		"API":       {answerWith(503, "application/json", `{"error":"dzo serve is shutting down"}`), "cannot be read: dzo serve is shutting down."},
	} {
		now.Store(tc.answer)
		for path, what := range map[string]string{restartForm: "The state of the server ", stopForm: "The state of the server ", "/b/main/stop-all": "The state of the servers "} {
			code, body, _ := e.get(path)
			assert.Equal(t, 200, code, "%s: %s", name, path)
			assert.Contains(t, body, `class="flash err"`, "%s: %s", name, path)
			assert.Contains(t, strip(body), what+tc.why, "%s: %s", name, path)
			assert.NotContains(t, body, "outcome", "%s: %s", name, path)
			assert.NotContains(t, body, "html&gt;", "%s: %s", name, path)
			assert.NotContains(t, body, "hx-post=\"/b/", "%s: %s", name, path)
		}
		for _, part := range []string{restartForm + "&part=now", stopForm + "&part=now", "/b/main/stop-all?part=now", "/b/main/stop-all?part=servers"} {
			code, body, _ := e.get(part)
			assert.Equal(t, 502, code, "%s: %s: an open form keeps what it has", name, part)
			assert.NotContains(t, body, "<h2", "%s: %s", name, part)
		}
	}
}

func TestStopAllListsEveryServer(t *testing.T) {
	e, d := doerEnv(t, api.RoleAdmin)
	e.online("Bob", "Eve")
	add := func(name string, s jobs.State) { e.api.Hubs.Add(admin.NewHub(name)).SetRestart(s) }
	add("beta", counting(jobs.KindRestart))
	add("gamma", jobs.State{Server: "failed"})
	add("delta", inMaintenance(true))
	add("epsilon", counting(jobs.KindStop))
	d.config.Announce = jobs.Timeline{Minutes: 20, Lock: 6, Kick: 2, Text: "Restart"}

	code, body, _ := e.get("/b/main/stop-all")
	require.Equal(t, 200, code)
	assert.NotContains(t, body, "template error")
	row := func(name string) string {
		_, rest, ok := strings.Cut(body, `id="all-`+name+`"`)
		require.True(t, ok, name)
		tr, _, _ := strings.Cut(rest, "</tr>")
		return strip("<" + tr)
	}
	assert.Contains(t, row("alpha"), "runs, 2 players, no restart scheduled")
	assert.Contains(t, row("beta"), "restart 18:00, in 12 min")
	assert.Contains(t, row("beta"), "its restart is replaced")
	assert.Contains(t, row("gamma"), "server is down")
	assert.Contains(t, row("gamma"), "gets the mark too")
	assert.Contains(t, row("delta"), "in maintenance since 14:10")
	assert.Contains(t, row("delta"), "stays in maintenance")
	assert.Contains(t, row("epsilon"), "its stop is replaced")
	for name, value := range map[string]string{"minutes": "20", "lock": "6", "kick": "2"} {
		assert.Contains(t, field(t, body, name), ` value="`+value+`"`)
	}
	assert.NotContains(t, field(t, body, "text"), "value=")
	assert.Contains(t, field(t, body, "text"), `placeholder="Server shutdown"`, "what the players see without a text")
	assert.Contains(t, field(t, body, "reboot"), " checked")
	assert.Contains(t, body, `data-confirm="Stop all 5 servers now? 2 players are online: Bob, Eve. It is not known who is online on beta, delta, epsilon, gamma.`)
	_, part, _ := e.get("/b/main/stop-all?part=servers")
	assert.Contains(t, part, `id="all-beta"`)
	assert.NotContains(t, part, "<form")

	d.set(func(d *doer) {
		d.launch = func(r jobs.Request) error {
			if r.Instance == "gamma" {
				return errors.New("<b>no</b> disk")
			}
			return nil
		}
	})
	_, body, hdr := e.postAnswer("/b/main/stop-all", url.Values{"minutes": {"10"}, "lock": {"5"}, "kick": {"1"}, "text": {"Bye"}, "reboot": {"1"}})
	assert.Equal(t, "#stopall", hdr.Get("HX-Retarget"))
	text := strip(body)
	assert.Contains(t, text, "There was an error for 1 of 5 servers") // no claim that all of them stop
	assert.NotContains(t, text, "All servers stop")
	assert.Contains(t, text, "alpha the stop is sent")
	assert.Contains(t, text, "gamma &lt;b&gt;no&lt;/b&gt; disk")
	got := d.asked()
	require.Len(t, got, 5)
	for _, r := range got {
		assert.Equal(t, jobs.Timeline{Minutes: 10, Lock: 5, Kick: 1, Text: "Bye"}, r.Timeline, r.Instance)
		assert.True(t, r.StartAfterReboot, r.Instance)
	}
	_, body, hdr = e.postAnswer("/b/main/stop-all", url.Values{"minutes": {"10"}, "lock": {"11"}, "kick": {"1"}})
	assert.Contains(t, body, "flash err")
	assert.Empty(t, hdr.Get("HX-Retarget"))

	d.set(func(d *doer) { d.configErr = errors.New("away") })
	_, body, _ = e.get("/b/main/stop-all")
	assert.Contains(t, strip(body), "The countdown in the settings of the site is not known")
	assert.NotContains(t, field(t, body, "minutes"), "value=")
}

// Which buttons a server has follows what it does.
func TestControlsFollowTheState(t *testing.T) {
	e, _ := doerEnv(t, api.RoleOperator)
	starting := counting(jobs.KindStart)
	starting.Server, starting.Job.Phase = "activating", jobs.PhaseStarting
	deploying := counting(jobs.KindRestart)
	deploying.Server, deploying.Job.Phase = "inactive", jobs.PhaseDeploying
	stopping := counting(jobs.KindStop)
	stopping.Job.Phase = jobs.PhaseStopping
	failed := running()
	failed.Job = inPhase(jobs.PhaseFailed, countdown(jobs.KindRestart, jobs.ReasonManual))
	for name, tc := range map[string]struct {
		state jobs.State
		want  string
	}{
		"runs":             {running(), "restart stop"},
		"failed before":    {failed, "restart stop"},
		"systemd is mute":  {jobs.State{NextUnknown: true}, "restart stop"},
		"counts down":      {counting(jobs.KindRestart), "cancel stop"},
		"counts to a stop": {counting(jobs.KindStop), "cancel stop"},
		"deploying":        {deploying, "stop"},
		"starting":         {starting, "stop"},
		"systemd starts":   {jobs.State{Server: "activating"}, "stop"},
		"stopping":         {stopping, ""},
		"systemd stops":    {jobs.State{Server: "deactivating"}, ""},
		"maintenance":      {inMaintenance(true), "start reboot"},
		"down":             {jobs.State{Server: "failed"}, "start"},
	} {
		e.hub.SetRestart(tc.state)
		for _, path := range []string{"/", "/b/main/i/alpha/restart/full"} {
			_, body, _ := e.get(path)
			assert.Equal(t, tc.want, strings.Join(controlsIn(body, "alpha"), " "), "%s: %s", name, path)
		}
		_, body, _ := e.get("/b/main/i/alpha/restart/bar")
		want := ""
		if strings.Contains(tc.want, "cancel") {
			want = "cancel"
		}
		assert.Equal(t, want, strings.Join(controlsIn(body, "alpha"), " "), "%s: the bar", name)
	}
	e.hub.SetRestart(counting(jobs.KindRestart))
	_, body, _ := e.get("/b/main/i/alpha/restart/bar")
	assert.Contains(t, field(t, body, "id"), ` value="9f2c41d07be6a835"`, "the countdown that the page shows")
	e.hub.SetRestart(inMaintenance(false))
	_, body, _ = e.get("/servers")
	assert.NotContains(t, field(t, body, "reboot"), " checked")
	e.hub.SetRestart(inMaintenance(true))
	_, body, _ = e.get("/servers")
	assert.Contains(t, field(t, body, "reboot"), " checked")
}

// controlsIn is what a page offers for a server.
func controlsIn(body, name string) (out []string) {
	base := `"/b/main/i/` + name
	for _, c := range []struct{ name, tag string }{
		{"cancel", "hx-post=" + base + `/job/cancel"`}, {"restart", "hx-get=" + base + `/restart/form?kind=restart"`}, {"stop", "hx-get=" + base + `/restart/form?kind=stop"`},
		{"start", "hx-post=" + base + `/start"`}, {"reboot", "hx-post=" + base + `/maintenance"`},
	} {
		if strings.Contains(body, c.tag) {
			out = append(out, c.name)
		}
	}
	return out
}

func TestControlsFollowTheRole(t *testing.T) {
	e, d := doerEnv(t, api.RoleViewer)
	e.api.Hubs.Add(admin.NewHub("beta")).SetRestart(counting(jobs.KindRestart))
	d.config = api.ConfigState{Changed: []string{"site.yaml"}, Announce: jobs.Timeline{Minutes: 20}}
	both := []string{"stop", "restart"}
	for name, tc := range map[string]struct {
		grants      []moderation.Grant
		alpha, beta bool
		all         bool
	}{
		"viewer":            {[]moderation.Grant{{Instance: "*", Role: "viewer"}}, false, false, false},
		"operator on alpha": {[]moderation.Grant{{Instance: "*", Role: "viewer"}, {Instance: "alpha", Role: "operator"}}, true, false, false},
		"admin on both":     {[]moderation.Grant{{Instance: "alpha", Role: "admin"}, {Instance: "beta", Role: "admin"}}, true, true, false},
		"operator on all":   {[]moderation.Grant{{Instance: "*", Role: "operator"}}, true, true, false},
		"admin":             {[]moderation.Grant{{Instance: "*", Role: "admin"}}, true, true, true},
	} {
		e.grant(tc.grants...)
		_, body, _ := e.get("/")
		assert.Equal(t, tc.alpha, len(controlsIn(body, "alpha")) > 0, "%s: alpha", name)
		assert.Equal(t, tc.beta, len(controlsIn(body, "beta")) > 0, "%s: beta", name)
		assert.Equal(t, tc.all, strings.Contains(body, `href="/b/main/stop-all"`), "%s: stop all", name)
		_, body, _ = e.get("/b/main/config")
		assert.Contains(t, body, "Configuration changed, not applied yet", "%s: everybody sees the notice", name)
		assert.Equal(t, tc.all, strings.Contains(body, `hx-post="/b/main/apply"`), "%s: apply", name)
		_, body, _ = e.get("/b/main/i/beta/map")
		assert.Equal(t, tc.beta, len(controlsIn(body, "beta")) > 0, "%s: the bar of beta", name)
		for inst, may := range map[string]bool{"alpha": tc.alpha, "beta": tc.beta} {
			for _, kind := range both {
				code, _, _ := e.get("/b/main/i/" + inst + "/restart/form?kind=" + kind)
				assert.Equal(t, may, code == 200, "%s: the form of %s", name, inst)
			}
		}
		code, _, _ := e.get("/b/main/stop-all")
		assert.Equal(t, tc.all, code == 200, "%s: the page to stop all", name)
	}
	// The pages of a role that lost its rights a moment ago still have the buttons. The API decides.
	e.grant(moderation.Grant{Instance: "*", Role: "viewer"})
	for _, path := range []string{"/b/main/i/alpha/start", "/b/main/i/alpha/stop", "/b/main/stop-all", "/b/main/start-all", "/b/main/apply"} {
		_, body := e.post(path, url.Values{"now": {"1"}}, nil)
		assert.Contains(t, body, "flash err", path)
	}
	assert.Empty(t, d.asked())
	assert.Empty(t, d.applied)
}

var controlPosts = []string{"/b/main/i/alpha/restart", "/b/main/i/alpha/stop", "/b/main/i/alpha/start", "/b/main/i/alpha/job/cancel", "/b/main/i/alpha/maintenance", "/b/main/stop-all", "/b/main/start-all", "/b/main/apply"}

func TestControlPostsNeedTheCSRFToken(t *testing.T) {
	e, d := doerEnv(t, api.RoleAdmin)
	form := url.Values{"now": {"1"}, "id": {"x"}}
	for _, path := range controlPosts {
		code, _ := e.postForm(path, form, false)
		assert.Equal(t, 403, code, path)
		code, _ = e.post(path, form, map[string]string{"X-CSRF-Token": "wrong"})
		assert.Equal(t, 403, code, path)
		code, _, _ = e.get(path)
		if path != "/b/main/stop-all" {
			assert.NotEqual(t, 200, code, "%s is only a POST", path)
		}
		code, _ = e.post(strings.Replace(path, "/main/", "/nope/", 1), form, nil)
		assert.Equal(t, 404, code, path)
	}
	assert.Empty(t, d.asked())
	assert.Empty(t, d.cancels)
	assert.Empty(t, d.marks)
	assert.Empty(t, d.applied)
}

func TestCancelOfAFinishedCountdown(t *testing.T) {
	e, d := doerEnv(t, api.RoleOperator)
	id := url.Values{"id": {"9f2c41d07be6a835"}}
	_, body, hdr := e.postAnswer("/b/main/i/alpha/job/cancel", id)
	assert.Contains(t, body, "flash ok")
	assert.Contains(t, body, "cancelled")
	assert.Contains(t, hdr.Get("HX-Trigger"), "dzo:acted")
	assert.Equal(t, []string{"alpha 9f2c41d07be6a835"}, d.cancels)

	d.set(func(d *doer) { d.cancelErr = jobs.ErrStaleJob })
	code, body, hdr := e.postAnswer("/b/main/i/alpha/job/cancel", id)
	assert.Equal(t, 200, code, "else htmx does not show it")
	assert.Contains(t, body, "flash err")
	assert.Contains(t, strip(body), "This countdown is over.")
	assert.Equal(t, "dzo:refused", hdr.Get("HX-Trigger"), "the line refreshes")

	d.set(func(d *doer) { d.cancelErr = fmt.Errorf("%w: gone", jobs.ErrTooLate) })
	_, body, _ = e.postAnswer("/b/main/i/alpha/job/cancel", id)
	assert.Contains(t, strip(body), "Too late to cancel.")
}

func TestStartAndMaintenance(t *testing.T) {
	e, d := doerEnv(t, api.RoleOperator)
	d.launch = nil
	_, body := e.post("/b/main/i/alpha/maintenance", url.Values{"reboot": {"1"}}, nil)
	assert.Contains(t, strip(body), "alpha starts again after a host reboot")
	_, body = e.post("/b/main/i/alpha/maintenance", nil, nil)
	assert.Contains(t, strip(body), "alpha stays down after a host reboot")
	assert.Equal(t, []string{"alpha true", "alpha false"}, d.marks)
	d.set(func(d *doer) { d.markErr = api.ErrNotInMaintenance })
	_, body = e.post("/b/main/i/alpha/maintenance", nil, nil)
	assert.Contains(t, strip(body), "The server is not in maintenance.")

	_, body = e.post("/b/main/i/alpha/start", nil, nil)
	assert.Contains(t, strip(body), "alpha is running already.", "the state that the fake gives")
	e.api.Control = downDoer{d}
	_, body = e.post("/b/main/i/alpha/start", nil, nil)
	assert.Contains(t, strip(body), "alpha starts")
	got := d.asked()
	require.Len(t, got, 1)
	assert.Equal(t, jobs.KindStart, got[0].Kind)
}

// downDoer is a doer whose servers are down.
type downDoer struct{ *doer }

func (downDoer) State(context.Context, string) (jobs.State, error) {
	return jobs.State{Server: "inactive"}, nil
}

func TestStartAllShowsOnlyInMaintenance(t *testing.T) {
	e, d := doerEnv(t, api.RoleAdmin)
	e.api.Hubs.Add(admin.NewHub("beta")).SetRestart(running())
	const button = `hx-post="/b/main/start-all"`
	for name, tc := range map[string]struct {
		state jobs.State
		want  bool
	}{"runs": {running(), false}, "down": {jobs.State{Server: "failed"}, false}, "maintenance": {inMaintenance(true), true}} {
		e.hub.SetRestart(tc.state)
		_, body, _ := e.get("/servers")
		assert.Equal(t, tc.want, strings.Contains(body, button), name)
	}
	_, body := e.post("/b/main/start-all", nil, nil)
	assert.Contains(t, strip(body), "Every server runs already.")
	e.api.Control = downDoer{d}
	_, body = e.post("/b/main/start-all", nil, nil)
	assert.Contains(t, body, "flash ok")
	assert.Contains(t, strip(body), "2 servers start")
	require.Len(t, d.asked(), 2)
	d.set(func(d *doer) {
		d.launch = func(r jobs.Request) error {
			if r.Instance == "beta" {
				return errors.New("<i>disk</i>")
			}
			return nil
		}
	})
	_, body = e.post("/b/main/start-all", nil, nil)
	assert.Contains(t, body, "flash err")
	assert.Contains(t, strip(body), "1 server starts. beta: &lt;i&gt;disk&lt;/i&gt;")
	e.grant(moderation.Grant{Instance: "*", Role: "operator"})
	_, page, _ := e.get("/servers")
	assert.NotContains(t, page, button)
}

func TestApplyNotice(t *testing.T) {
	e, d := doerEnv(t, api.RoleAdmin)
	notice := func() (string, string) {
		t.Helper()
		code, body, _ := e.get("/b/main/config")
		require.Equal(t, 200, code)
		require.NotContains(t, body, "template error")
		return body, strip(body)
	}
	const button = `hx-post="/b/main/apply"`
	off := func(body string) bool {
		_, tag, ok := strings.Cut(body, button)
		require.True(t, ok, body)
		tag, _, _ = strings.Cut(tag, ">")
		return strings.Contains(tag, " disabled")
	}
	_, body, _ := e.get("/")
	assert.Contains(t, body, `hx-get="/b/main/config"`)
	_, text := notice()
	assert.Empty(t, text, "nothing has changed")

	d.set(func(d *doer) {
		d.config = api.ConfigState{Changed: []string{"instances/alpha/instance.yaml", "<b>x</b>.yaml"}, More: true, Last: &api.ApplyResult{Time: at1748.Add(-time.Hour), OK: true, Output: "fine"}}
	})
	body, text = notice()
	assert.Contains(t, text, "Configuration changed, not applied yet")
	assert.Contains(t, text, "instances/alpha/instance.yaml")
	assert.Contains(t, text, "&lt;b&gt;x&lt;/b&gt;.yaml")
	assert.Contains(t, text, "and others")
	assert.NotContains(t, text, "fine")
	assert.False(t, off(body))

	d.set(func(d *doer) { d.config.Error = "site.yaml: <b>line 3</b>" })
	body, text = notice()
	assert.Contains(t, text, "site.yaml: &lt;b&gt;line 3&lt;/b&gt;")
	assert.True(t, off(body), "a site that does not load cannot be applied")

	d.set(func(d *doer) {
		d.config.Error, d.config.Last = "", &api.ApplyResult{Time: hostTime(24, 17, 40), Output: "enable: <script>x</script>\nsecond line", Actor: "anna"}
	})
	body, text = notice()
	assert.Contains(t, text, "The last apply failed, 17:40, by anna")
	assert.Contains(t, body, "enable: &lt;script&gt;x&lt;/script&gt;\nsecond line")
	assert.False(t, off(body))

	d.set(func(d *doer) { d.config.Applying = true })
	body, text = notice()
	assert.Contains(t, text, "being applied")
	assert.NotContains(t, text, "The last apply failed")
	assert.True(t, off(body))

	d.set(func(d *doer) { d.config = api.ConfigState{Changed: strings.Fields(strings.Repeat("f.yaml ", 20))} })
	_, text = notice()
	assert.Contains(t, text, "12 more")

	_, answer, hdr := e.postAnswer("/b/main/apply", nil)
	assert.Contains(t, strip(answer), "The configuration is being applied")
	assert.Contains(t, hdr.Get("HX-Trigger"), "dzo:acted")
	assert.Len(t, d.applied, 1)
	d.set(func(d *doer) { d.applyErr = api.ErrApplying })
	_, answer, _ = e.postAnswer("/b/main/apply", nil)
	assert.Contains(t, answer, "flash err")

	// An older dzo serve, or one that cannot do it, has no notice. One that does not answer is not current.
	e.api.Control = nil
	_, text = notice()
	assert.Empty(t, text)
	e.api.Control = d
	d.set(func(d *doer) { d.configErr = errors.New("away") })
	code, _, _ := e.get("/b/main/config")
	assert.Equal(t, 502, code)
	d.set(func(d *doer) { d.configErr = context.Canceled }) // it stops: a 503 too
	code, _, _ = e.get("/b/main/config")
	assert.Equal(t, 502, code)
	d.set(func(d *doer) { d.configErr = nil })
	code, _, _ = e.get("/b/nope/config")
	assert.Equal(t, 404, code)
	e.between(func(w http.ResponseWriter, r *http.Request) bool {
		answerWith(503, "text/html", "<html>away</html>")(w, r)
		return true
	})
	code, _, _ = e.get("/b/main/config")
	assert.Equal(t, 502, code, "a proxy")
}

func TestTextIsSentLiterally(t *testing.T) {
	e, d := doerEnv(t, api.RoleAdmin)
	const text = " ${HOME} <b>\"%n "
	form := url.Values{"minutes": {"5"}, "lock": {"2"}, "kick": {"1"}, "text": {text}}
	for _, path := range []string{"/b/main/i/alpha/restart", "/b/main/i/alpha/stop", "/b/main/stop-all"} {
		_, body := e.post(path, form, nil)
		got := d.asked()
		require.Len(t, got, 1, "%s: %s", path, body)
		assert.Equal(t, text, got[0].Text, path)
		assert.NotContains(t, body, "<b>", path)
	}
	s := running()
	s.Announce.Text = text
	s.Job = countdown(jobs.KindRestart, jobs.ReasonManual)
	s.Job.Text = text
	e.hub.SetRestart(s)
	d.set(func(d *doer) { d.config.Announce = jobs.Timeline{Minutes: 5, Text: text} })
	for _, path := range []string{"/", "/b/main/i/alpha", "/b/main/i/alpha/map", restartForm, stopForm, "/b/main/stop-all"} {
		_, body, _ := e.get(path)
		assert.NotContains(t, body, `<b>"`, path)
		assert.NotContains(t, body, "template error", path)
	}
	_, body, _ := e.get(restartForm)
	assert.Contains(t, field(t, body, "text"), ` value=" ${HOME} &lt;b&gt;&#34;%n "`)
}

// The pages of an older dzo serve have no controls: it has no routes for them.
func TestNoControlsForAnOlderServe(t *testing.T) {
	e, _ := doerEnv(t, api.RoleAdmin)
	next := at1748.Add(47 * time.Minute)
	e.hub.SetRestart(jobs.State{Next: &next})
	e.olderServe()
	for _, path := range []string{"/", "/b/main/i/alpha", "/b/main/i/alpha/map"} {
		_, body, _ := e.get(path)
		assert.Empty(t, controlsIn(body, "alpha"), path)
		assert.NotContains(t, body, `href="/b/main/stop-all"`, path)
	}
}

// postAnswer is post with the headers of the answer.
func (e *env) postAnswer(path string, form url.Values) (int, string, http.Header) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.t.Context(), http.MethodPost, e.web.URL+path, strings.NewReader(form.Encode()))
	require.NoError(e.t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", e.csrf)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, string(b), resp.Header
}
