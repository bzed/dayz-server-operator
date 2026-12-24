// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/jobs"
)

// controlE2E is an env whose Control does what it is asked to do: the servers show it a moment later, as with a real
// dzo serve.
func controlE2E(t *testing.T) (*env, *doer) {
	t.Helper()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	d := &doer{}
	d.launch = func(r jobs.Request) error {
		h, _ := e.api.Hubs.Hub(r.Instance)
		time.AfterFunc(300*time.Millisecond, func() { h.SetRestart(stateAfter(r)) })
		return nil
	}
	e.api.Control = d
	e.hub.SetRestart(running())
	return e, d
}

func stateAfter(r jobs.Request) jobs.State {
	s := running()
	if r.Kind == jobs.KindStart {
		return s
	}
	down := time.Now().Add(time.Duration(r.Minutes)*time.Minute - time.Second)
	s.Job = &jobs.Record{Request: r, Phase: jobs.PhaseAnnouncing, DownAt: down, LockAt: down.Add(-time.Duration(r.Lock) * time.Minute), KickAt: down.Add(-time.Duration(r.Kick) * time.Minute)}
	s.Job.ID = "job-of-" + r.Instance
	return s
}

func (d *doer) cancelled() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.cancels)
}

func (b *browser) focusOn(t *testing.T, js, why string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return b.truth(`!!document.activeElement && document.activeElement.matches(` + jsString(js) + `)`)
	}, 5*time.Second, 20*time.Millisecond, "%s: the focus is on %s", why, js)
}

// key presses a key where the focus is.
func (b *browser) key(t *testing.T, keys string) {
	t.Helper()
	b.run(t, chromedp.KeyEvent(keys))
}

// ready waits until htmx has a page under control.
func (b *browser) ready(t *testing.T, e *env, page, sel string) {
	t.Helper()
	b.run(t, chromedp.Navigate(e.url(page)), chromedp.WaitVisible(sel, chromedp.ByQuery))
	require.Eventually(t, func() bool { return b.truth(`document.readyState === 'complete' && !!window.htmx`) }, 10*time.Second, 20*time.Millisecond)
}

// All of it without a mouse.
func TestE2ERestartAndCancel(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	b := newBrowser(t)
	b.ready(t, e, "/", "#restart-alpha")
	b.run(t, chromedp.Focus("#restart-alpha", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, `#ctl:modal input[name=minutes]`, "the form opens")
	b.key(t, kb.Escape)
	b.focusOn(t, `#restart-alpha`, "Escape closes it")
	b.key(t, kb.Enter)
	b.focusOn(t, `#ctl:modal input[name=minutes]`, "the form opens again")

	b.run(t, chromedp.Evaluate(`document.activeElement.select()`, nil))
	b.key(t, "5")
	b.key(t, kb.Enter)
	b.shows(t, "#cd-err", "Lock cannot be more than Countdown (5), it is 7.", "a lock before the countdown is refused beside the fields")
	require.True(t, b.truth(`document.querySelector('#ctl input[name=minutes]').value === '5' && document.querySelector('#ctl input[name=text]').value === 'Back "soon"'`), "what was typed stays")
	b.focusOn(t, `#ctl input[name=minutes]`, "after the refusal")
	b.key(t, kb.Tab)
	b.key(t, "2")
	require.Empty(t, b.textOf("#cd-err"), "the error goes with the first change")
	b.key(t, kb.Tab)
	b.key(t, "1")
	b.key(t, kb.Enter)
	b.shows(t, "#flash", "alpha restarts in 5 min", "the answer")
	require.False(t, b.truth(`document.querySelector('#ctl').open`))
	b.shows(t, ".rows .rhead", "in 5 min", "the countdown")
	got := d.asked()
	require.Len(t, got, 1)
	require.Equal(t, jobs.Timeline{Minutes: 5, Lock: 2, Kick: 1, Text: `Back "soon"`}, got[0].Timeline)
	b.focusOn(t, `#ctl-alpha`, "the button is gone, its group has the focus")

	b.key(t, kb.Tab)
	b.focusOn(t, `#job-job-of-alpha button`, "the next one")
	d.set(func(d *doer) {
		now := time.Now()
		d.history = []jobs.Entry{{Time: now, Kind: jobs.KindRestart, Reason: jobs.ReasonManual, Actor: "anna", Result: jobs.PhaseCancelled, EndedBy: "bob"}}
	})
	b.key(t, kb.Enter)
	b.shows(t, "#flash", "being cancelled", "one key cancels")
	assert.Equal(t, []string{"alpha job-of-alpha"}, d.cancelled())
	e.hub.SetRestart(running())
	b.shows(t, ".rows .rhead", "no restart scheduled", "the line")
	b.focusOn(t, `#ctl-alpha`, "Cancel is gone")
	b.ready(t, e, alpha, ".rhist")
	b.shows(t, ".rhist", "cancelled by bob", "the list of the overview")
}

func TestE2ERestartNowAsks(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	b := newBrowser(t)
	b.ready(t, e, alpha, "#stop-alpha")
	b.clickUntil(t, "#stop-alpha", func() bool { return b.truth(`document.querySelector('#ctl').open`) })
	b.run(t, chromedp.WaitVisible("#ctl button.danger", chromedp.ByQuery))
	require.Contains(t, b.textOf("#ctl"), "Stop now")
	b.dialogs <- false
	b.run(t, chromedp.Click("#ctl button.danger", chromedp.ByQuery))
	require.True(t, b.truth(`document.querySelector('#ctl').open && !document.querySelector('.cdform.htmx-request')`), "nothing was sent")
	require.Empty(t, d.asked())
	b.run(t, chromedp.SetValue(`#ctl input[name=minutes]`, "", chromedp.ByQuery)) // it does not matter
	b.dialogs <- true
	b.run(t, chromedp.Click("#ctl button.danger", chromedp.ByQuery))
	b.shows(t, "#flash", "alpha stops now", "the answer")
	got := d.asked()
	require.Len(t, got, 1)
	assert.Equal(t, jobs.Timeline{}, got[0].Timeline)
	assert.True(t, got[0].StartAfterReboot)
}

// offline breaks the connection between the browser and dzo web, or repairs it.
func (b *browser) offline(t *testing.T, yes bool) {
	t.Helper()
	b.expect("ERR_INTERNET_DISCONNECTED")
	b.expect("htmx:sendError")
	b.expect("htmx:afterRequest") // htmx logs it as an error when the connection breaks
	b.run(t, network.Enable(), network.EmulateNetworkConditions(yes, 0, -1, -1))
}

const unanswered = "There was no answer, so the outcome is open"

// Without an answer to a form nobody knows what came of it. The form stays and can be sent again.
func TestE2EFormWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	b := newBrowser(t)
	b.ready(t, e, "/", "#restart-alpha")
	b.offline(t, true)
	b.run(t, chromedp.Click("#restart-alpha", chromedp.ByQuery))
	b.shows(t, "#flash .err", "The state of the server cannot be read.", "a form that does not open")
	b.offline(t, false)
	b.clickUntil(t, "#restart-alpha", func() bool { return b.truth(`document.querySelector('#ctl').open`) })
	b.run(t, chromedp.WaitVisible("#ctl form", chromedp.ByQuery), chromedp.SetValue("#ctl input[name=text]", "half a mess", chromedp.ByQuery))
	b.offline(t, true)
	b.run(t, chromedp.Click("#ctl .btns button", chromedp.ByQuery))
	b.shows(t, "#cd-err .open", unanswered, "the form")
	require.True(t, b.truth(`document.querySelector('#ctl').open && !document.querySelector('#ctl fieldset').disabled && document.querySelector('#ctl input[name=text]').value === 'half a mess'`))
	require.Empty(t, d.asked())
	b.offline(t, false)
	b.run(t, chromedp.Click("#ctl .btns button", chromedp.ByQuery))
	b.shows(t, "#flash .ok", "alpha restarts in 30 min", "sent again")
	require.Len(t, d.asked(), 1)
}

func TestE2ECancelWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	e.hub.SetRestart(inMinutes(12))
	b := newBrowser(t)
	b.ready(t, e, "/", "#ctl-alpha form button")
	b.offline(t, true)
	b.run(t, chromedp.Click("#ctl-alpha form button", chromedp.ByQuery))
	b.shows(t, "#flash .open", unanswered, "Cancel")
	require.False(t, b.disabled("#ctl-alpha form button"))
	b.focusOn(t, "#ctl-alpha form button", "it can be sent again")
	require.Never(t, func() bool { return b.count("#flash .open") == 0 }, 9*time.Second, 500*time.Millisecond, "it stays longer than a success")
	b.offline(t, false)
	b.run(t, chromedp.Click("#ctl-alpha form button", chromedp.ByQuery))
	b.shows(t, "#flash .ok", "being cancelled", "sent again")
	require.Len(t, d.cancelled(), 1)
}

// An open form asks again who is online. If that fails, it keeps its button and says that the names are old.
func TestE2EFormAfterAFailedRefresh(t *testing.T) {
	t.Parallel()
	e, _ := controlE2E(t)
	var away atomic.Bool
	e.between(func(w http.ResponseWriter, r *http.Request) bool {
		if !away.Load() {
			return false
		}
		answerWith(504, "text/html", gatewayPage)(w, r)
		return true
	})
	b := newBrowser(t)
	b.expect("Failed to load resource")
	b.expect("Response Status Error Code")
	b.ready(t, e, "/", "#restart-alpha")
	b.clickUntil(t, "#restart-alpha", func() bool { return b.truth(`document.querySelector('#ctl').open`) })
	b.run(t, chromedp.WaitVisible("#ctl .cdnow button", chromedp.ByQuery))
	refresh := chromedp.Evaluate(`htmx.trigger(document.querySelector('.cdnow'), 'dzo:look')`, nil)
	old := `document.querySelector('.cdnow .rstale').checkVisibility()`
	require.False(t, b.truth(old))
	away.Store(true)
	b.run(t, refresh)
	require.Eventually(t, func() bool { return b.truth(old) }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, 1, b.count("#ctl .cdnow button.danger"))
	require.Equal(t, 1, b.count("#ctl h2"))
	require.Equal(t, 1, b.count("#ctl [data-dialog-close]"))
	require.NotContains(t, b.textOf("#ctl"), "outcome")
	away.Store(false)
	b.run(t, refresh)
	require.Eventually(t, func() bool { return !b.truth(old) }, 5*time.Second, 20*time.Millisecond)
}

func TestE2EStopAll(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	e.api.Hubs.Add(admin.NewHub("beta")).SetRestart(inMinutes(12))
	d.config.Announce = jobs.Timeline{Minutes: 30, Lock: 5, Kick: 2}
	b := newBrowser(t)
	b.ready(t, e, "/", "#stop-all-main")
	b.followLink(t, "#stop-all-main")
	b.run(t, chromedp.WaitVisible("#stopall form", chromedp.ByQuery))
	require.Contains(t, b.textOf("#all-beta"), "its restart is replaced")
	b.run(t, chromedp.SetValue(`#stopall input[name=minutes]`, "20", chromedp.ByQuery), chromedp.Click(`#stopall .btns button`, chromedp.ByQuery))
	b.shows(t, "#stopall", "All servers stop in 20 min", "the result of each")
	require.Contains(t, b.textOf("#stopall .results"), "beta the stop is sent")
	b.focusOn(t, `#stopall h2`, "the results")
	require.Zero(t, b.count("#stopall form"), "it cannot be sent twice")
	for _, name := range []string{"alpha", "beta"} {
		b.shows(t, "#all-"+name, "in 20 min", "the list")
	}
	require.Len(t, d.asked(), 2)
	b.ready(t, e, "/", "#row-beta .rhead")
	for _, name := range []string{"alpha", "beta"} {
		require.Contains(t, b.textOf("#row-"+name+" .rhead"), "stop", name)
	}
}

// Cancel is for the countdown that the page shows. After the next refresh it is for the next one.
func TestE2ECancelIsForTheCountdownShown(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	first, second := inMinutes(12), inMinutes(9)
	first.Job.ID, second.Job.ID = "aaaa", "bbbb"
	e.hub.SetRestart(first)
	b := newBrowser(t)
	b.ready(t, e, "/", "#job-aaaa button")
	d.set(func(d *doer) { d.cancelErr = jobs.ErrStaleJob })
	// No refresh until the click: the answer of one that is under way is dropped too.
	b.run(t, chromedp.Evaluate(`(function(){
		window.stop = function (e) { if (e.detail.elt.hasAttribute('data-live')) { e.preventDefault(); } };
		document.addEventListener('htmx:beforeRequest', stop, true);
		document.addEventListener('htmx:beforeSwap', stop, true);
	})()`, nil))
	e.hub.SetRestart(second)
	b.run(t, chromedp.Click("#job-aaaa button", chromedp.ByQuery))
	b.shows(t, "#flash", "This countdown is over.", "the answer")
	require.Equal(t, []string{"alpha aaaa"}, d.cancelled())
	d.set(func(d *doer) { d.cancelErr = nil })
	b.run(t, chromedp.Evaluate(`document.removeEventListener('htmx:beforeRequest', stop, true); document.removeEventListener('htmx:beforeSwap', stop, true)`, nil))
	b.run(t, chromedp.WaitVisible("#job-bbbb button", chromedp.ByQuery))
	require.Zero(t, b.count("#job-aaaa"))
	b.run(t, chromedp.Click("#job-bbbb button", chromedp.ByQuery))
	b.shows(t, "#flash", "being cancelled", "the answer")
	require.Equal(t, []string{"alpha aaaa", "alpha bbbb"}, d.cancelled())
}

// From the click to the answer the button is disabled, whatever a refresh in between says. A double click is one.
func TestE2ERefreshBetweenClickAndAnswer(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	e.api.Control = downDoer{d}
	e.hub.SetRestart(inMaintenance(true))
	answer := make(chan struct{})
	d.launch = func(jobs.Request) error { <-answer; return nil }
	b := newBrowser(t)
	b.ready(t, e, "/", "#start-alpha")
	b.run(t, chromedp.DoubleClick("#start-alpha", chromedp.ByQuery))
	busy := `document.querySelector('#start-alpha').disabled`
	require.True(t, b.truth(busy))
	other := inMinutes(12)
	e.hub.SetRestart(other)
	b.run(t, chromedp.Evaluate(`htmx.trigger(document.querySelector('[hx-get="/servers"]'), 'dzo:look')`, nil))
	b.shows(t, "#row-alpha .rhead", "in 12 min", "the line goes on")
	require.True(t, b.truth(busy), "the button waits for its answer")
	require.Zero(t, b.count("#ctl-alpha form"), "and no other one is there")
	close(answer)
	b.shows(t, "#flash", "alpha starts", "the answer")
	b.run(t, chromedp.WaitVisible("#ctl-alpha form button", chromedp.ByQuery))
	require.Zero(t, b.count("#start-alpha"))
	require.Len(t, d.asked(), 1)
}

// A form waits for its answer. A refresh of the page behind it does nothing to it.
func TestE2EFormWaitsForItsAnswer(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	answer := make(chan struct{})
	d.launch = func(jobs.Request) error { <-answer; return &jobs.BusyError{Record: *inMinutes(3).Job} }
	b := newBrowser(t)
	b.ready(t, e, "/", "#restart-alpha")
	b.clickUntil(t, "#restart-alpha", func() bool { return b.truth(`document.querySelector('#ctl').open`) })
	b.run(t, chromedp.WaitVisible("#ctl form", chromedp.ByQuery), chromedp.SetValue("#ctl input[name=text]", "half a mess", chromedp.ByQuery))
	e.hub.SetRestart(inMinutes(12))
	b.shows(t, ".rows .rhead", "in 12 min", "the page behind the form")
	require.True(t, b.truth(`document.querySelector('#ctl').open && document.querySelector('#ctl input[name=text]').value === 'half a mess'`))
	b.run(t, chromedp.Click("#ctl .btns button", chromedp.ByQuery))
	require.Eventually(t, func() bool { return b.truth(`!!document.querySelector('#ctl fieldset[disabled]')`) }, 5*time.Second, 20*time.Millisecond)
	require.Contains(t, b.textOf("#ctl .cdwait"), "Sending")
	b.key(t, kb.Escape)
	require.True(t, b.truth(`document.querySelector('#ctl').open`))
	close(answer)
	b.shows(t, "#cd-err", "is running (announcing", "the answer")
	require.True(t, b.truth(`!document.querySelector('#ctl fieldset').disabled && document.querySelector('#ctl input[name=text]').value === 'half a mess'`))
	require.Len(t, d.asked(), 1)
	b.run(t, chromedp.Click("#ctl [data-dialog-close]", chromedp.ByQuery))
	b.focusOn(t, "#ctl-alpha", "Restart… is gone meanwhile")
}

func TestE2EMaintenanceAndApply(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	e.hub.SetRestart(inMaintenance(true))
	d.config = api.ConfigState{Changed: []string{"site.yaml"}}
	b := newBrowser(t)
	b.ready(t, e, "/", "#reboot-alpha input")
	b.run(t, chromedp.Click("#reboot-alpha input", chromedp.ByQuery))
	b.shows(t, "#flash", "stays down after a host reboot", "the answer")
	require.False(t, b.truth(`document.querySelector('#reboot-alpha input').checked`))
	b.shows(t, "#ctl-alpha", "Start", "the group")
	require.Eventually(t, func() bool { return b.truth(`document.querySelector('#reboot-alpha input').checked`) }, 10*time.Second, 50*time.Millisecond, "what the server says counts, also after a click")

	b.run(t, chromedp.WaitVisible("#apply-main", chromedp.ByQuery), chromedp.Click("#apply-main", chromedp.ByQuery))
	b.shows(t, "#flash", "being applied", "the answer")
	d.set(func(d *doer) { d.config.Applying = true })
	b.shows(t, ".cfghead", "The configuration is being applied", "the notice")
	require.True(t, b.truth(`document.querySelector('#apply-main').disabled`))
	d.set(func(d *doer) { d.config = api.ConfigState{} })
	require.Eventually(t, func() bool { return b.count(".cfg") == 0 }, 8*time.Second, 50*time.Millisecond, "the notice goes when all is applied")
}

func TestE2EControlsOnAPhone(t *testing.T) {
	t.Parallel()
	e, d := controlE2E(t)
	e.api.Hubs.Add(admin.NewHub("beta")).SetRestart(inMaintenance(true))
	d.config = api.ConfigState{Changed: []string{"instances/a-server-with-quite-a-long-name/instance.yaml"}, Announce: jobs.Timeline{Minutes: 30, Lock: 5, Kick: 2}}
	busy := inMinutes(12)
	busy.Job.Reason, busy.Job.Actor = jobs.ReasonManual, "somebody with quite a long name for a phone"
	e.hub.SetRestart(busy)
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(390, 844))
	fits := func(page string) {
		t.Helper()
		assert.True(t, b.truth(`document.documentElement.scrollWidth <= 390`), "%s has no horizontal scroll", page)
		assert.True(t, b.truth(`Array.prototype.every.call(document.querySelectorAll('.rctl button, .rctl a, .rctl label, dialog[open] button, dialog[open] input, .cdform input'), function (el) {
			var r = el.getBoundingClientRect(); return !el.checkVisibility() || (r.left >= 0 && r.right <= 390); })`), "%s: every control is in view", page)
	}
	b.ready(t, e, "/", "#apply-main")
	fits("dashboard")
	b.ready(t, e, "/b/main/stop-all", "#stopall form")
	fits("stop all")
	for _, page := range []string{alpha, alpha + "/map", alpha + "/events"} {
		b.ready(t, e, page, "#ctlbar button")
		fits(page)
		assert.True(t, b.truth(`(function(){
			var line = document.querySelector('.rline').getBoundingClientRect(), text = document.querySelector('.rline .rtext'), t = text.getBoundingClientRect(), c = document.querySelector('#ctlbar button').getBoundingClientRect();
			return line.height < 30 && text.scrollWidth <= text.clientWidth + 1 && t.right <= c.left && c.bottom <= line.bottom + 1;
		})()`), "%s: the time and Cancel are whole, on one line", page)
	}
	b.clickUntil(t, "#ctlbar button", func() bool { return len(d.cancelled()) > 0 }) // on the events page
	b.shows(t, "#flash", "being cancelled", "from the bar")
	b.ready(t, e, alpha, "#stop-alpha")
	b.clickUntil(t, "#stop-alpha", func() bool { return b.truth(`document.querySelector('#ctl').open`) })
	b.run(t, chromedp.WaitVisible("#ctl form", chromedp.ByQuery))
	fits("the form")
}
