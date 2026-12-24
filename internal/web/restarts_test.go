// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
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
