// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

const alpha = "/b/main/i/alpha"

// inMinutes is a restart whose server goes down in so many minutes, a little less than full ones.
func inMinutes(n int) jobs.State {
	down := time.Now().Add(time.Duration(n)*time.Minute - 10*time.Second)
	return jobs.State{Server: "active", Job: &jobs.Record{
		Request: jobs.Request{ID: "9f2c41d07be6a835", Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: []string{"RevGuns", "VPP"},
			Timeline: jobs.Timeline{Minutes: 30, Lock: 7, Kick: 3}},
		Began: down.Add(-30 * time.Minute), LockAt: down.Add(-7 * time.Minute), KickAt: down.Add(-3 * time.Minute), DownAt: down, Phase: jobs.PhaseAnnouncing,
	}}
}

// shows waits for a text of the first element that matches sel. liveWithin is what the pages promise.
func (b *browser) shows(t *testing.T, sel, text, why string) {
	t.Helper()
	const liveWithin = 6 * time.Second
	require.Eventually(t, func() bool { return strings.Contains(b.textOf(sel), text) }, liveWithin, 50*time.Millisecond, "%s: %q in %s, which has %q", why, text, sel, b.textOf(sel))
}

func (b *browser) truth(js string) bool {
	var ok bool
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(js, &ok))
	return ok
}

func TestE2ERestartShowsUpLive(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowserWithin(t, 90*time.Second)
	for _, tc := range []struct{ name, path, ready, sel string }{
		{"dashboard", "/", ".rows .rhead", ".rows .rhead"},
		{"overview", alpha, ".rhead", ".rhead"},
		{"the bar of the overview", alpha, ".rline", ".rline"},
		{"map", alpha + "/map", ".leaflet-container", ".rline"},
		{"events", alpha + "/events", "#evlog", ".rline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e.hub.SetRestart(jobs.State{Server: "active"})
			b.run(t, chromedp.EmulateViewport(1200, 800), chromedp.Navigate(e.url(tc.path)), chromedp.WaitVisible(tc.ready, chromedp.ByQuery), chromedp.Evaluate(`window.samePage = true`, nil))
			b.shows(t, tc.sel, "no restart scheduled", "before")
			e.hub.SetRestart(inMinutes(12))
			b.shows(t, tc.sel, ", in 12 min", "the countdown")
			b.shows(t, tc.sel, "od update", "and its reason")
			started := inMinutes(0)
			started.Job.Phase, started.Job.Updated = jobs.PhaseStarting, time.Now().Add(-200*time.Second)
			e.hub.SetRestart(started)
			b.shows(t, tc.sel, "starting, since 3 min", "the start")
			require.True(t, b.truth(`window.samePage === true`), "without a reload")
		})
	}
}

// Between two refreshes the page counts by itself, with the clock of the host.
func TestE2ERestartCountsDown(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.SetRestart(inMinutes(12))
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url(alpha+"/events")), chromedp.WaitVisible(".rline", chromedp.ByQuery))
	b.shows(t, ".rline", "in 12 min", "at first")
	require.Contains(t, b.titleOf(".rline .rtext"), "Your time: ")
	b.run(t, chromedp.Evaluate(`(function(){
		var real = Date.now;
		Date.now = function () { return real() + 5 * 60000; };
	})()`, nil))
	b.shows(t, ".rline", "in 7 min", "five minutes later")
}

func (b *browser) titleOf(sel string) string {
	var s string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`document.querySelector(`+jsString(sel)+`).title`, &s))
	return s
}

func TestE2ERestartBarOnAPhone(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	failed := inMinutes(12)
	failed.Job.Phase, failed.Job.Error = jobs.PhaseFailed, strings.Repeat("a long error of the start ", 20)
	busy := inMinutes(12)
	busy.Job.Reason, busy.Job.Actor = jobs.ReasonManual, "somebody with quite a long name for a phone"
	since := time.Date(2026, 9, 30, 14, 10, 0, 0, time.Local)
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(390, 844))
	for name, s := range map[string]jobs.State{
		"countdown": busy, "failed": failed, "maintenance": {Server: "inactive", Maintenance: &jobs.Mark{Since: since, By: busy.Job.Actor}},
	} {
		for _, page := range []string{alpha + "/map", alpha + "/events", alpha, "/"} {
			e.hub.SetRestart(s)
			var w int
			b.run(t, chromedp.Navigate(e.url(page)), chromedp.WaitVisible(".rtext", chromedp.ByQuery), chromedp.Evaluate(`document.documentElement.scrollWidth`, &w))
			require.LessOrEqual(t, w, 390, "%s: %s has a horizontal scroll", name, page)
			if page == "/" {
				continue
			}
			assert.True(t, b.truth(`(function(){
				var line = document.querySelector('.rline'), text = line.querySelector('.rtext'), r = text.getBoundingClientRect();
				return line.getBoundingClientRect().height < 1.8 * parseFloat(getComputedStyle(line).fontSize) && r.left >= 0 && r.right <= innerWidth && text.scrollWidth <= text.clientWidth + 1;
			})()`), "%s: the time is whole, on one line, on %s", name, page)
		}
	}
}

// The list of the last restarts is not cut off on a phone.
func TestE2ERestartListOnAPhone(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.api.Control = webControl{history: []jobs.Entry{{
		Time: time.Now().AddDate(0, 0, -1), Kind: jobs.KindRestart, Reason: jobs.ReasonUpdate, Mods: []string{"RevGuns", "VPP"},
		Result: jobs.PhaseFailed, Error: strings.Repeat("a long error of the start ", 8),
	}}}
	e.hub.SetRestart(inMinutes(12))
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(390, 844), chromedp.Navigate(e.url(alpha)), chromedp.WaitVisible(".rhist summary", chromedp.ByQuery),
		chromedp.Click(".rhist summary", chromedp.ByQuery), chromedp.WaitVisible(".rh", chromedp.ByQuery))
	require.True(t, b.truth(`(function(){ var s = document.querySelector('.rhist .scroll'); return s.scrollWidth <= s.clientWidth; })()`))
}

// What a person does on the page survives the refresh: the focus, an open list, an open menu.
func TestE2ERestartRefreshDisturbsNobody(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	last := jobs.Entry{Time: time.Now(), Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "anna", Result: jobs.PhaseDone}
	e.api.Control = webControl{history: []jobs.Entry{last}}
	e.hub.SetRestart(jobs.State{Server: "active", Last: &last})
	b := newBrowserWithin(t, 60*time.Second)
	b.run(t, chromedp.Navigate(e.url(alpha)), chromedp.WaitVisible(".rhist summary", chromedp.ByQuery),
		chromedp.Click(".rhist summary", chromedp.ByQuery), chromedp.WaitVisible(".rhist table", chromedp.ByQuery),
		chromedp.Focus(`main form input[name=text]`, chromedp.ByQuery), chromedp.SendKeys(`main form input[name=text]`, "half a mess", chromedp.ByQuery))
	e.hub.SetRestart(inMinutes(12))
	b.shows(t, ".rhead", "in 12 min", "the overview")
	require.True(t, b.truth(`document.querySelector('.rhist').open`), "the list stays open")
	require.True(t, b.truth(`document.activeElement === document.querySelector('main form input[name=text]') && document.activeElement.value === 'half a mess'`), "the form keeps its focus and its text")
	require.Zero(t, b.count(".rhist th[aria-sort]"), "nobody sorts the list")

	b.run(t, chromedp.Navigate(e.url("/")), chromedp.WaitVisible(".rows .rhead", chromedp.ByQuery), chromedp.Focus(`#srv-alpha`, chromedp.ByQuery), chromedp.Evaluate(`document.querySelector('details.switch').open = true`, nil))
	e.hub.SetRestart(inMinutes(9))
	b.shows(t, ".rows .rhead", "in 9 min", "the dashboard")
	require.True(t, b.truth(`document.activeElement.id === 'srv-alpha'`), "the focus stays on the link")
	require.True(t, b.truth(`document.querySelector('details.switch').open`), "the menu stays open")
	require.Zero(t, b.count(".rows th[aria-sort]"))
}

// While dzo serve is away the pages say that the time is not current, and then go on without a reload.
func TestE2ERestartIsMarkedAsNotCurrent(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	var away atomic.Bool
	proxy := e.apiProxy(func(w http.ResponseWriter, _ *http.Request) bool {
		if away.Load() {
			http.Error(w, "away", http.StatusBadGateway)
		}
		return away.Load()
	})
	b := newBrowserWithin(t, 90*time.Second)
	b.expect("Failed to load resource")
	b.expect("ERR_INCOMPLETE_CHUNKED_ENCODING")
	b.expect("Response Status Error Code 502") // htmx says it too
	for _, page := range []string{alpha + "/map", alpha + "/events", alpha, "/"} {
		sel := ".rline .rstale"
		if page == "/" {
			sel = ".rhead .rstale"
		}
		visible := func() bool { return b.truth(`document.querySelector('` + sel + `').checkVisibility()`) }
		e.hub.SetRestart(inMinutes(12))
		b.run(t, chromedp.Navigate(e.url(page)), chromedp.WaitVisible(".rtext", chromedp.ByQuery))
		require.Never(t, visible, 300*time.Millisecond, 100*time.Millisecond, page)
		away.Store(true)
		proxy.CloseClientConnections()
		require.Eventually(t, visible, 20*time.Second, 100*time.Millisecond, "%s: marked as not current", page)
		require.Contains(t, b.textOf(".rtext"), "in 12 min", "it still shows what it knew: "+page)
		away.Store(false)
		e.hub.SetRestart(inMinutes(5))
		require.Eventually(t, func() bool { return !visible() && strings.Contains(b.textOf(".rtext"), "in 5 min") }, 20*time.Second, 100*time.Millisecond, "%s: current again", page)
	}
}

// A hidden page asks for nothing, and an answer that is the same leaves the page as it is.
func TestE2ERestartPollsLittle(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.SetRestart(jobs.State{Server: "active"})
	b := newBrowserWithin(t, 60*time.Second)
	b.run(t, chromedp.Navigate(e.url("/")), chromedp.WaitVisible(".rows .rhead", chromedp.ByQuery), chromedp.Evaluate(`(function(){
		window.asked = 0; window.swapped = 0;
		document.addEventListener('htmx:afterRequest', function () { window.asked++; });
		document.addEventListener('htmx:afterSwap', function () { window.swapped++; });
	})()`, nil))
	require.Eventually(t, func() bool { return b.truth(`window.asked >= 3`) }, 25*time.Second, 100*time.Millisecond)
	require.True(t, b.truth(`window.swapped < window.asked`), "the same answer is not put into the page again")
	b.run(t, chromedp.Evaluate(`(function(){
		Object.defineProperty(document, 'hidden', { configurable: true, get: function () { return true; } });
		window.asked = 0;
	})()`, nil))
	require.Never(t, func() bool { return b.truth(`window.asked > 1`) }, 12*time.Second, 500*time.Millisecond, "a hidden page is quiet")
	e.hub.SetRestart(inMinutes(12))
	b.run(t, chromedp.Evaluate(`(function(){
		delete document.hidden;
		document.dispatchEvent(new Event('visibilitychange'));
	})()`, nil))
	require.Eventually(t, func() bool { return strings.Contains(b.textOf(".rhead"), "in 12 min") }, 2*time.Second, 50*time.Millisecond, "and up to date at once when it shows again")
}

func TestE2ERestartPagesOfAnOlderServe(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	next := time.Now().Add(47*time.Minute + 30*time.Second)
	e.hub.SetRestart(jobs.State{Next: &next})
	e.olderServe()
	b := newBrowser(t)
	for page, sel := range map[string]string{"/": ".rhead", alpha: ".rhead", alpha + "/map": ".rline", alpha + "/events": ".rline"} {
		b.run(t, chromedp.Navigate(e.url(page)), chromedp.WaitVisible(sel, chromedp.ByQuery))
		b.shows(t, sel, "restart in 47m", page)
	}
}

// apiProxy puts a proxy between the pages and the API. first may answer itself.
func (e *env) apiProxy(first func(http.ResponseWriter, *http.Request) bool) *httptest.Server {
	e.t.Helper()
	rest := e.toAPI()
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !first(w, r) {
			rest.ServeHTTP(w, r)
		}
	}))
	e.t.Cleanup(p.Close)
	e.srv.backend("main").Client.Base = p.URL
	return p
}
