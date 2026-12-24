// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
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
	t.Parallel()
	for _, tc := range []struct{ name, path, ready, sel string }{
		{"dashboard", "/", ".rows .rhead", ".rows .rhead"},
		{"overview", alpha, ".rhead", ".rhead"},
		{"the bar of the overview", alpha, ".rline", ".rline"},
		{"map", alpha + "/map", ".leaflet-container", ".rline"},
		{"events", alpha + "/events", "#evlog", ".rline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, api.RoleAdmin)
			useRealAssets(t, e.assets)
			b := newBrowser(t)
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
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.SetRestart(inMinutes(12))
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url(alpha+"/events")), chromedp.WaitVisible(".rline", chromedp.ByQuery))
	b.shows(t, ".rline", "in 12 min", "at first")
	require.Contains(t, b.titleOf(".rline .rtext"), "Your time: ")
	b.run(t, chromedp.Evaluate(`(function(){
		// no answer of the server comes in between, which would set the clock
		window.addEventListener('htmx:beforeSwap', function (e) { e.stopImmediatePropagation(); e.detail.shouldSwap = false; }, true);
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// During a countdown every answer of the server differs a little. The page touches only what a person can see
// change: the focus and a selected text stay, also when something else on the page changes.
func TestE2ERestartRefreshKeepsFocusAndSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, page, part, focus string
		most                    int // requests of all parts in four rounds
	}{
		{"overview", alpha, `[data-live][hx-get$="/restart/full"]`, ".rhist summary", 7},
		{"dashboard", "/", `[data-live][hx-get="/servers"]`, "#srv-alpha", 10}, // the configuration has a part of its own
		{"cancel on the overview", alpha, `[data-live][hx-get$="/restart/full"]`, "#ctl-alpha form button", 7},
		{"cancel on the dashboard", "/", `[data-live][hx-get="/servers"]`, "#ctl-alpha form button", 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t, api.RoleAdmin)
			useRealAssets(t, e.assets)
			e.api.Control = webControl{history: []jobs.Entry{{Time: time.Now(), Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "anna", Result: jobs.PhaseDone}}}
			b := newBrowserWithin(t, 120*time.Second)
			s := inMinutes(12)
			e.hub.SetRestart(s)
			b.run(t, chromedp.Navigate(e.url(tc.page)), chromedp.WaitVisible(".rhead", chromedp.ByQuery), chromedp.Focus(tc.focus, chromedp.ByQuery),
				chromedp.Evaluate(`(function(){
					var part = document.querySelector(`+jsString(tc.part)+`), why = part.querySelector('.rhead .rwhy');
					window.part = part; window.focused = document.activeElement; window.asked = 0; window.all = 0; window.touched = [];
					getSelection().selectAllChildren(why);
					document.addEventListener('htmx:afterRequest', function (e) { if (!e.detail.elt.hasAttribute('data-live')) { return; } window.all++; if (e.detail.elt === part) { window.asked++; } });
					new MutationObserver(function (l) { l.forEach(function (m) {
						var at = m.target.nodeType === 1 ? m.target : m.target.parentNode;
						if (at === part || !at || at.closest('.rfull, .rhist, .rctl') || !at.isConnected) { window.touched.push(m.type + ' in ' + (at && (at.className || at.nodeName))); }
					}); }).observe(part, { childList: true, characterData: true, subtree: true });
				})()`, nil))
			stays := func(when string) {
				assert.True(t, b.truth(`document.activeElement === focused && focused !== document.body && focused.isConnected`), "%s: the focus %s", tc.page, when)
				assert.True(t, b.truth(`getSelection().toString() === 'Mod update: RevGuns, VPP'`), "%s: the selection %s", tc.page, when)
			}
			require.Eventually(t, func() bool { return b.truth(`asked >= 4`) }, 40*time.Second, 100*time.Millisecond)
			stays("after four refreshes")
			assert.True(t, b.truth(`touched.length === 0`), "%s: nothing was put into the page again", tc.page)
			assert.True(t, b.truth(fmt.Sprintf(`all <= %d`, tc.most)), "%s: the parts do not make each other ask", tc.page)
			s.Waiting = []string{"CF"}
			e.hub.SetRestart(s)
			b.shows(t, ".rfull", "1 mod update waiting, this restart installs it", tc.page)
			stays("after a change beside it")
			s.Waiting = nil
			e.hub.SetRestart(s)
			require.Eventually(t, func() bool { return !strings.Contains(b.textOf(".rfull"), "waiting") }, 6*time.Second, 50*time.Millisecond, tc.page)
			stays("after it is gone again")
		})
	}
}

// When the clocks of the server and the page differ by a moment, the minutes do not jump to and fro.
func TestE2ERestartMinutesAreThoseOfThePage(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	s := inMinutes(12)
	e.hub.SetRestart(s)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url(alpha)), chromedp.WaitVisible(".rhead", chromedp.ByQuery), chromedp.Evaluate(`(function(){
		window.seen = []; window.asked = 0;
		document.addEventListener('htmx:beforeSwap', function (e) {
			if (e.detail.elt.id === 'restartbar' || !e.detail.elt.hasAttribute('data-live')) { return; }
			e.detail.serverResponse = e.detail.serverResponse.replace(/in 12 min/g, 'in 11 min');
			window.asked++;
		}, true);
		new MutationObserver(function (l) { l.forEach(function (m) { window.seen.push(m.target.textContent); }); })
			.observe(document.querySelector('.rhead'), { childList: true, characterData: true, subtree: true });
	})()`, nil))
	require.Eventually(t, func() bool { return b.truth(`asked >= 2`) }, 15*time.Second, 50*time.Millisecond)
	assert.True(t, b.truth(`seen.length === 0`))
	assert.Contains(t, b.textOf(".rhead"), "in 12 min")
}

// Every time on the countdown line is at its mark, at every width and also when the times are close together.
func TestE2ERestartCountdownLine(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowserWithin(t, 120*time.Second)
	for _, tc := range []struct{ minutes, lock, kick, marks int }{{30, 7, 3, 2}, {30, 2, 1, 2}, {30, 3, 3, 1}, {30, 5, 0, 1}, {30, 0, 0, 0}, {60, 59, 58, 2}, {15, 15, 1, 2}, {1, 1, 0, 1}} {
		s := inMinutes(tc.minutes)
		j := s.Job
		j.Timeline = jobs.Timeline{Minutes: tc.minutes, Lock: tc.lock, Kick: tc.kick}
		j.LockAt, j.KickAt = j.DownAt.Add(-time.Duration(tc.lock)*time.Minute), j.DownAt.Add(-time.Duration(tc.kick)*time.Minute)
		e.hub.SetRestart(s)
		for _, width := range []int64{320, 390, 1200} {
			for _, page := range []string{"/", alpha} {
				var wrong string
				b.run(t, chromedp.EmulateViewport(width, 800), chromedp.Navigate(e.url(page)), chromedp.WaitVisible(".cd", chromedp.ByQuery), chromedp.Evaluate(`(function(){
					var box = function (el) { return el.getBoundingClientRect(); }, cd = document.querySelector('.cd'), line = box(cd.querySelector('.cd-line'));
					var ticks = cd.querySelectorAll('.cd-tick'), keys = cd.querySelectorAll('.cd-key'), out = [];
					if (ticks.length !== `+strconv.Itoa(tc.marks)+` || keys.length !== ticks.length) { out.push(ticks.length + ' marks, ' + keys.length + ' names'); }
					keys.forEach(function (k, i) {
						var x = (box(ticks[i]).left + box(ticks[i]).right) / 2, r = box(k);
						if (x < r.left - 1.5 || x > r.right + 1.5) { out.push(k.textContent + ' is not at its mark: ' + x + ' of ' + r.left + '-' + r.right); }
						if (r.top < line.bottom && r.bottom > line.top) { out.push(k.textContent + ' is on the line'); }
						if ((r.top < line.top) !== (box(ticks[i]).top < line.top)) { out.push(k.textContent + ': the mark points to the other side'); }
					});
					var texts = Array.prototype.slice.call(cd.querySelectorAll('.cd-key, .cd-from, .cd-to')).concat([document.querySelector('.rhead')]);
					texts.forEach(function (a, i) {
						var r = box(a);
						if (i < texts.length - 1 && (r.left < box(cd).left - 1 || r.right > box(cd).right + 1 || r.right > innerWidth)) { out.push(a.textContent + ' sticks out'); }
						texts.slice(i + 1).forEach(function (o) { var q = box(o); if (r.left < q.right && q.left < r.right && r.top < q.bottom - 1 && q.top < r.bottom - 1) { out.push(a.textContent + ' is on ' + o.textContent); } });
					});
					if (line.width < box(cd).width / 2) { out.push('the line is only ' + line.width + ' wide'); }
					return out.join('; ');
				})()`, &wrong))
				assert.Empty(t, wrong, "%d minutes, lock %d, kick %d at %d px on %s", tc.minutes, tc.lock, tc.kick, width, page)
			}
		}
	}
}

// What a page asks for by itself says so, and what a person does does not.
func TestE2EPollsSayWhatTheyAre(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	var feeds atomic.Int64
	e.apiProxy(func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/feed") && r.Header.Get("X-Dzo-Poll") == "1" {
			feeds.Add(1)
		}
		return false
	})
	b := newBrowserWithin(t, 60*time.Second)
	e.hub.SetRestart(jobs.State{Server: "active"})
	b.run(t, chromedp.Navigate(e.url(alpha)), chromedp.WaitVisible("[data-rowpanel]", chromedp.ByQuery), chromedp.Evaluate(`(function(){
		window.wrong = []; window.polls = {}; window.clicks = 0;
		document.addEventListener('htmx:beforeSend', function (e) {
			var c = e.detail.requestConfig, el = e.detail.elt, poll = el.hasAttribute('data-poll') || el.hasAttribute('data-live');
			if (poll) { polls[c.path] = 1; } else { clicks++; }
			if ((c.headers['X-Dzo-Poll'] === '1') !== poll) { wrong.push(c.path); }
			if (poll && !(c.timeout > 0 && c.timeout <= 15000)) { wrong.push(c.path + ' waits ' + c.timeout); }
		});
	})()`, nil))
	require.Eventually(t, func() bool { return b.truth(`Object.keys(polls).length === 5`) }, 25*time.Second, 100*time.Millisecond)
	b.clickUntil(t, "[data-rowpanel]", func() bool { return b.truth(`clicks > 0`) }) // a poll replaces the table just now
	assert.True(t, b.truth(`wrong.length === 0`))

	b.run(t, chromedp.Navigate(e.url(alpha+"/events")), chromedp.WaitVisible("#evlog", chromedp.ByQuery))
	before := feeds.Load()
	require.Eventually(t, func() bool {
		e.hub.AddFeed(admin.FeedEvent{Kind: admin.FeedChat, Text: "hi"})
		return feeds.Load() > before
	}, 10*time.Second, 200*time.Millisecond)
}

// A stream that the browser gave up is opened again, but ever more seldom, and not while nobody looks.
func TestE2ERestartStreamBacksOff(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	var away atomic.Bool
	var asked atomic.Int64
	proxy := e.apiProxy(func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/stream") {
			return false
		}
		asked.Add(1)
		if away.Load() {
			http.Error(w, "away", http.StatusBadGateway)
		}
		return away.Load()
	})
	e.hub.SetRestart(jobs.State{Server: "active"})
	b := newBrowserWithin(t, 90*time.Second)
	b.expect("Failed to load resource")
	b.expect("ERR_INCOMPLETE_CHUNKED_ENCODING")
	b.expect("Response Status Error Code 502") // of a request that was under way when the connections were closed
	b.run(t, chromedp.Navigate(e.url(alpha+"/events")), chromedp.WaitVisible(".rline", chromedp.ByQuery), chromedp.Evaluate(`(function(){
		var real = window.setTimeout;
		window.waits = [];
		window.setTimeout = function (f, ms) { // htmx waits 15000
			if (ms >= 5000 && ms !== 15000) { waits.push(ms); ms /= 100; }
			return real.apply(window, [f, ms].concat(Array.prototype.slice.call(arguments, 2)));
		};
	})()`, nil))
	require.Eventually(t, func() bool { return asked.Load() == 1 }, 5*time.Second, 20*time.Millisecond)
	away.Store(true)
	proxy.CloseClientConnections()
	require.Eventually(t, func() bool { return b.truth(`waits.length >= 6`) }, 30*time.Second, 50*time.Millisecond)
	assert.True(t, b.truth(`waits.slice(0, 6).join() === '5000,10000,20000,40000,60000,60000'`))

	b.run(t, chromedp.Evaluate(`Object.defineProperty(document, 'hidden', { configurable: true, get: function () { return true; } })`, nil))
	quiet := func() bool { // one may be on its way
		n := asked.Load()
		return !assert.Eventually(discard{}, func() bool { return asked.Load() > n }, 1500*time.Millisecond, 50*time.Millisecond)
	}
	require.Eventually(t, quiet, 20*time.Second, 10*time.Millisecond, "a hidden page does not ask")
	away.Store(false)
	b.run(t, chromedp.Evaluate(`delete document.hidden; document.dispatchEvent(new Event('visibilitychange'))`, nil))
	require.Eventually(t, func() bool { return b.truth(`!document.querySelector('#restartbar').classList.contains('stale')`) }, 5*time.Second, 50*time.Millisecond, "and does at once when it shows again")
	away.Store(true)
	b.run(t, chromedp.Evaluate(`waits.length = 0`, nil))
	proxy.CloseClientConnections()
	require.Eventually(t, func() bool { return b.truth(`waits.length > 0`) }, 20*time.Second, 50*time.Millisecond)
	assert.True(t, b.truth(`waits[0] === 5000`), "after a stream that opened it starts anew")
}

// discard takes the failure of a check that is asked for its outcome.
type discard struct{}

func (discard) Errorf(string, ...any) {}

// While dzo serve is away the pages say that the time is not current, and then go on without a reload.
func TestE2ERestartIsMarkedAsNotCurrent(t *testing.T) {
	t.Parallel()
	for name, page := range map[string]string{"map": alpha + "/map", "events": alpha + "/events", "overview": alpha, "dashboard": "/"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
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
		})
	}
}

// A hidden page asks for nothing, and an answer that is the same leaves the page as it is.
func TestE2ERestartPollsLittle(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
