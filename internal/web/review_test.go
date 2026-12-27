// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/jobs"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// reviewPath is where the settings page asks for its review.
const reviewPath = "/b/main/i/alpha/settings/review"

// savePath is where the dialog of the review saves.
const savePath = "/b/main/config/save"

// reviewEnv is an installation whose list can be changed, with a fake editor behind it.
func reviewEnv(t *testing.T) (*env, *papers) {
	t.Helper()
	e := newEnv(t, api.RoleAdmin)
	return e, e.settings(&papers{view: api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()}})
}

// switchedOff is the review of the first mod of the list, switched off.
func (e *env) switchedOff() (int, string) {
	e.t.Helper()
	return e.post(reviewPath, url.Values{"commit": {"9f2c41d"}, "mod": {"0:0", "1:0", "2:1", "3:1"}}, nil)
}

// aPreview is what the API answers about one changed list.
func aPreview() api.Preview {
	return api.Preview{
		Files: []api.FileDiff{{Path: "instances/alpha/instance.yaml", Instance: "alpha", Lines: []configedit.DiffLine{
			{Op: "-", Text: "  - {id: 2784067657}  # More DayZ"},
			{Op: "+", Text: "#  - {id: 2784067657}  # More DayZ"},
		}}},
		Effects:  []api.Scoped{{Instance: "alpha", Text: "at the next start, scheduled 18:00"}},
		Warnings: []api.Scoped{{Instance: "alpha", Text: "the items of More DayZ disappear from the world at the next start"}},
		AlsoIn: []api.AlsoIn{{Instance: "deerisle", Title: "More DayZ",
			Edit: configedit.Edit{Instance: "deerisle", Action: configedit.ModOff, Mod: "2784067657"}}},
		Along: []site.Commit{{ID: "c0ffee1", Author: "Rita", Subject: "Winter comes to Livonia",
			Time: time.Date(2026, 12, 24, 16, 40, 0, 0, time.Local), Files: []string{"site.yaml"}}},
		Message: "alpha: switch off More DayZ",
	}
}

// fieldIn is the value of the hidden field of a page that has this name, as the browser reads it.
func fieldIn(t *testing.T, body, name string) string {
	t.Helper()
	m := regexp.MustCompile(`name="` + name + `" value="([^"]*)"`).FindStringSubmatch(body)
	require.NotNil(t, m, "no field %s in: %s", name, body)
	return html.UnescapeString(m[1])
}

// textIn is the text of a textarea of a page, as the browser sends it.
func textIn(t *testing.T, body, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?s)<textarea name="` + name + `"[^>]*>(.*?)</textarea>`).FindStringSubmatch(body)
	require.NotNil(t, m, "no text field %s in: %s", name, body)
	return html.UnescapeString(m[1])
}

// fieldsIn2 is every value of the hidden fields of a page with this name.
func allFieldsIn(body, name string) []string {
	var out []string
	re := regexp.MustCompile(`name="` + name + `" value="([^"]*)"`)
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		out = append(out, html.UnescapeString(m[1]))
	}
	return out
}

// roundOf is the form that the dialog posts again: the body and the offers of the answer, with the boxes
// that are ticked, and the message as the page shows it.
func roundOf(t *testing.T, body string, ticked ...string) url.Values {
	t.Helper()
	form := url.Values{"body": {fieldIn(t, body, "body")}, "from": {fieldIn(t, body, "from")},
		"proposed": {fieldIn(t, body, "proposed")}, "message": {textIn(t, body, "message")}}
	for _, o := range allFieldsIn(body, "offer") {
		form.Add("offer", o)
	}
	for _, a := range ticked {
		form.Add("also", a)
	}
	return form
}

// A review of one change: what it does, when, the lines of the file, and the message that it proposes.
func TestReviewShowsWhatASaveWouldDo(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })

	code, body := e.switchedOff()
	require.Equal(t, 200, code, body)
	text := strip(body)

	// The title counts the changes of the page, and the dialog is no page of its own.
	assert.Contains(t, text, "Review 1 change")
	assert.NotContains(t, body, "<html")

	// What it does, and when.
	assert.Contains(t, text, "alpha: at the next start, scheduled 18:00")
	// Warnings first, and they are no error.
	assert.Less(t, strings.Index(body, "disappear from the world"), strings.Index(body, "at the next start, scheduled"),
		"the warning stands before what the change does")
	assert.Contains(t, body, `class="flash open"`)

	// The lines of the file, with a sign that is text.
	assert.Contains(t, text, "instances/alpha/instance.yaml")
	assert.Contains(t, body, `<span class="dl-line del"><span class="sign">-</span><span class="txt">  - {id: 2784067657}  # More DayZ</span></span>`)
	assert.Contains(t, body, `<span class="dl-line add"><span class="sign">&#43;</span><span class="txt">#  - {id: 2784067657}  # More DayZ</span></span>`)
	assert.Equal(t, 2, strings.Count(body, `<span class="sign">`))

	// The servers that the same change can be made on, with a box each.
	assert.Contains(t, text, "The same mod is also on:")
	assert.Contains(t, body, `name="also" value="0"`)
	assert.Contains(t, text, "deerisle")

	// The commits that come along.
	assert.Contains(t, text, "These commits come along:")
	assert.Contains(t, text, "Rita")
	assert.Contains(t, text, "Winter comes to Livonia")

	// The message and the button that saves it.
	assert.Contains(t, body, `<textarea name="message"`)
	assert.Equal(t, "alpha: switch off More DayZ", textIn(t, body, "message"))
	assert.Contains(t, body, "fa-save", "the button that saves")
	assert.Contains(t, text, "Back")

	// The body that the dialog sends again is the body of the page, and nothing else.
	var sent api.SaveBody
	require.NoError(t, json.Unmarshal([]byte(fieldIn(t, body, "body")), &sent))
	assert.Equal(t, "9f2c41d", sent.Base)
	assert.Equal(t, []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"}}, sent.Edits)
	assert.Empty(t, sent.Message, "the message is no part of the hidden body")

	previews, _ := p.asked()
	require.Len(t, previews, 1)
}

// The review plans the rows against the list of the page, never against a newer one: a page that somebody
// changed in the meantime keeps the reading of the person, and the answer of the API is what says that it is
// no longer the list of the repository.
func TestReviewOfAPageThatIsOlderThanTheList(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })
	_, page, _ := e.get("/b/main/i/alpha/settings")
	form := url.Values{"commit": {fieldIn(t, page, "commit")}, "mods": {fieldIn(t, page, "mods")},
		"mod": {"0:0", "1:0", "2:1", "3:1"}}

	// Somebody else committed the same change before the person asked for the review.
	p.with(func(p *papers) { p.view.Commit, p.view.Mods[0].On = "c0ffee12", false })

	code, body := e.post(reviewPath, form, nil)
	require.Equal(t, 200, code, body)
	previews, _ := p.asked()
	require.Len(t, previews, 1)
	assert.Equal(t, "9f2c41d", previews[0].Base, "the commit that the page was made from")
	assert.Equal(t, []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"}},
		previews[0].Edits, "the change of the person, as the page shows it")
}

// A ticked box adds the change of that server to the same save, and the box stays ticked.
func TestReviewAddsTheTickedServers(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })

	_, first := e.switchedOff()
	code, body := e.post(reviewPath, roundOf(t, first, "0"), nil)
	require.Equal(t, 200, code, body)

	previews, _ := p.asked()
	require.Len(t, previews, 2)
	assert.Equal(t, []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"},
		{Instance: "deerisle", Action: configedit.ModOff, Mod: "2784067657"},
	}, previews[1].Edits, "the ticked server is part of the review")

	// The offer stays an offer, so that the box can be cleared again.
	assert.Contains(t, body, `name="also" value="0" checked`)
	assert.Contains(t, strip(body), "Review 2 changes")

	// The boot of the dialog carries the same body of the page, and one offer.
	var sent api.SaveBody
	require.NoError(t, json.Unmarshal([]byte(fieldIn(t, body, "body")), &sent))
	assert.Len(t, sent.Edits, 1, "the body stays the one of the page")
	assert.Len(t, allFieldsIn(body, "offer"), 1)

	// Cleared again: only the change of the page stays.
	_, third := e.post(reviewPath, roundOf(t, body), nil)
	previews, _ = p.asked()
	require.Len(t, previews, 3)
	assert.Equal(t, []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"}}, previews[2].Edits)
	assert.NotContains(t, third, "checked")
}

// The message follows the proposal until somebody writes their own, and then it stays as they wrote it.
func TestReviewKeepsTheMessageThePersonWrote(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })

	_, first := e.switchedOff()
	assert.Equal(t, "alpha: switch off More DayZ", textIn(t, first, "message"))

	// A ticked box brings another proposal, and the message follows it.
	p.with(func(p *papers) {
		pv := aPreview()
		pv.Message = "alpha, deerisle: switch off More DayZ"
		p.preview = pv
	})
	_, second := e.post(reviewPath, roundOf(t, first, "0"), nil)
	assert.Equal(t, "alpha, deerisle: switch off More DayZ", textIn(t, second, "message"))
	assert.Equal(t, "alpha, deerisle: switch off More DayZ", fieldIn(t, second, "proposed"))

	// A message that somebody wrote is no proposal any more: it stays.
	form := roundOf(t, second, "0")
	form.Set("message", "Winter is over")
	_, third := e.post(reviewPath, form, nil)
	assert.Equal(t, "Winter is over", textIn(t, third, "message"))
	assert.Equal(t, "alpha, deerisle: switch off More DayZ", fieldIn(t, third, "proposed"))

	// And a box that is cleared does not take it away either.
	_, fourth := e.post(reviewPath, roundOf(t, third), nil)
	assert.Equal(t, "Winter is over", textIn(t, fourth, "message"))
}

// A refused edit names its row, so that the person finds it without a search.
func TestReviewAtTheRowThatWasRefused(t *testing.T) {
	e, p := reviewEnv(t)
	index := 0
	p.with(func(p *papers) {
		p.previewErr = &api.EditError{Status: http.StatusBadRequest, Text: "more_dayz is on already", Field: "edits[0]", Index: &index}
	})

	code, body := e.switchedOff()
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "more_dayz is on already")
	assert.Contains(t, body, `data-goto="2784067657"`)
	assert.Contains(t, text, "Go to More DayZ", "the button carries the name of the mod")
	assert.NotContains(t, body, "fa-save", "a refused change is no change to save")

	// The body of the page is still there: nothing that the person did is lost.
	var sent api.SaveBody
	require.NoError(t, json.Unmarshal([]byte(fieldIn(t, body, "body")), &sent))
	assert.Len(t, sent.Edits, 1)
	assert.Contains(t, text, "Back")
}

// Somebody else changed the same lines: who, when, both sides, and the way to the current state.
func TestReviewOfAConflict(t *testing.T) {
	e, p := reviewEnv(t)
	e.srv.now = func() time.Time { return time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local) }
	p.with(func(p *papers) {
		p.previewErr = &api.EditError{Status: http.StatusConflict, Text: "1 of the changes cannot be made",
			Conflicts: []savejob.Conflict{{
				Edit: configedit.Edit{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"},
				By: site.Commit{ID: "c0ffee1", Author: "Rita", Subject: "Winter comes to Livonia",
					Time: time.Date(2026, 12, 24, 16, 40, 0, 0, time.Local)},
				Theirs: []configedit.DiffLine{{Op: "-", Text: "#  - {id: 2784067657}"}},
				Yours:  []configedit.DiffLine{{Op: "+", Text: "- {id: 2784067657}"}},
			}}}
	})

	_, body := e.switchedOff()
	text := strip(body)
	assert.Contains(t, text, "Rita changed this list on 24 December, 16:40: Winter comes to Livonia")
	assert.Contains(t, text, "In the repository now")
	assert.Contains(t, text, "Your change")
	assert.Contains(t, body, `<span class="dl-line del"><span class="sign">-</span>`)
	assert.Contains(t, body, `<span class="dl-line add"><span class="sign">&#43;</span>`)
	// The page loads itself again, and says what that costs.
	assert.Contains(t, body, `href="/b/main/i/alpha/settings"`)
	assert.Contains(t, text, "Load the current state")
	assert.Contains(t, text, "The changes here are lost")
	assert.NotContains(t, body, "fa-save", "a conflict is no change to save")
}

// Another save runs: who began it, since when, and that the page is no place to save meanwhile.
func TestReviewWhileAnotherSaveRuns(t *testing.T) {
	e, p := reviewEnv(t)
	began := time.Date(2026, 12, 26, 18, 2, 0, 0, time.Local)
	e.srv.now = func() time.Time { return began.Add(5 * time.Minute) }
	p.with(func(p *papers) {
		p.previewErr = &api.EditError{Status: http.StatusConflict, Text: "a save is running",
			Save: &savejob.Record{Request: savejob.Request{ID: "abc", Actor: "web:76561198000000077"},
				Phase: savejob.PhaseDownloading, Began: began}}
	})

	_, body := e.switchedOff()
	text := strip(body)
	assert.Contains(t, text, "Fixture is saving since 18:02")
	assert.Contains(t, text, "You can go on editing and save after that.")
	assert.NotContains(t, body, "fa-save")
	// The changes stay on the page.
	assert.Contains(t, body, `name="body"`)
}

// A site that cannot be saved here says the same as the box of the page.
func TestReviewOfASiteThatCannotBeSaved(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) {
		p.previewErr = &api.EditError{Status: http.StatusConflict, Text: "the site cannot be saved from here",
			Blocked: api.BlockedDirty, Why: []string{"the checkout of the servers has changed files: `a.yaml`"}}
	})

	_, body := e.switchedOff()
	text := strip(body)
	assert.Contains(t, text, "The site on the host has changes that are not in git")
	assert.Contains(t, text, "the checkout of the servers has changed files: a.yaml")
	assert.Contains(t, body, "<code>a.yaml</code>")
	assert.NotContains(t, body, "fa-save")
}

// An answer that did not come can be asked for again.
func TestReviewThatCouldNotBeAnswered(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) {
		p.previewErr = &api.EditError{Status: http.StatusServiceUnavailable, Text: "the last save is being settled"}
	})

	_, body := e.switchedOff()
	text := strip(body)
	assert.Contains(t, text, "the last save is being settled")
	assert.Contains(t, text, "Try again")
	assert.Contains(t, body, `hx-post="/b/main/i/alpha/settings/review"`)
	assert.NotContains(t, body, "fa-save")
}

// A form that cannot be read is a sentence in the dialog, not a page of an error.
func TestReviewOfAFormThatCannotBeRead(t *testing.T) {
	e, _ := reviewEnv(t)
	code, body := e.post(reviewPath, url.Values{"commit": {"9f2c41d"}, "mod": {"7:1"}}, nil)
	require.Equal(t, 200, code, body)
	assert.Contains(t, strip(body), "not in the list")
	assert.Contains(t, body, `data-dialog-close`)
}

// Every post of the review needs the token of the session.
func TestReviewWithoutTheToken(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })
	for _, path := range []string{reviewPath, savePath} {
		code, body := e.postWithoutToken(path, url.Values{"body": {"{}"}})
		assert.Equal(t, http.StatusForbidden, code, path)
		assert.Contains(t, body, "CSRF")
	}
	previews, saves := p.asked()
	assert.Empty(t, previews)
	assert.Empty(t, saves)
}

// An operator reads the list, and has no review and no save.
func TestReviewNeedsConfigEdit(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	p := e.settings(&papers{view: api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()}})

	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	assert.NotContains(t, body, "/settings/review", "no Review button for an operator")
	assert.NotContains(t, body, `<dialog id="review"`)

	for _, path := range []string{reviewPath, savePath} {
		code, _ := e.post(path, url.Values{"body": {"{}"}}, nil)
		assert.Equal(t, http.StatusForbidden, code, path)
	}
	previews, saves := p.asked()
	assert.Empty(t, previews)
	assert.Empty(t, saves)
}

// Everything that comes from outside is text on the page: a subject of a commit, an error, a name.
func TestReviewEscapesWhatItPrints(t *testing.T) {
	e, p := reviewEnv(t)
	const evil = `<img src=x onerror="alert(1)">`
	p.with(func(p *papers) {
		pv := aPreview()
		pv.Along[0].Subject = evil
		pv.Along[0].Author = evil
		pv.Warnings = []api.Scoped{{Instance: "alpha", Text: evil}}
		pv.Files[0].Lines = []configedit.DiffLine{{Op: "+", Text: evil}}
		p.preview = pv
	})

	_, body := e.switchedOff()
	assert.NotContains(t, body, "<img src=x")
	assert.Contains(t, body, "&lt;img src=x onerror=&#34;alert(1)&#34;&gt;")

	// A refused edit names its mod, and that name is a title from Steam.
	p.with(func(p *papers) {
		index := 0
		p.previewErr = &api.EditError{Status: http.StatusBadRequest, Text: evil, Field: "edits[0]", Index: &index}
		p.view.Mods[0].Name = evil
	})
	_, body = e.switchedOff()
	assert.NotContains(t, body, "<img src=x")
	assert.Contains(t, body, "&lt;img src=x")
}

// A save that begins loads the page again, which is where its state stands.
func TestSaveStartsAndLoadsThePageAgain(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) {
		p.preview = aPreview()
		p.saveID = "1a2b3c4d"
	})

	_, first := e.switchedOff()
	form := roundOf(t, first, "0")
	form.Set("message", "Winter is over")
	code, body := e.post(savePath, form, nil)
	require.Equal(t, http.StatusNoContent, code, body)

	// The save carries both servers of the review, and the message of the person.
	_, saves := p.asked()
	require.Len(t, saves, 1)
	assert.Equal(t, []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"},
		{Instance: "deerisle", Action: configedit.ModOff, Mod: "2784067657"},
	}, saves[0].Edits)
	assert.Equal(t, "Winter is over", saves[0].Message)
	assert.Equal(t, "9f2c41d", saves[0].Base)
}

// The page that a save came from is the page of the server that the form names.
func TestSaveLoadsThePageOfItsForm(t *testing.T) {
	off := configedit.Edit{Action: configedit.ModOff, Mod: "1"}
	withInstance := func(instance string) []configedit.Edit {
		e := off
		e.Instance = instance
		return []configedit.Edit{e}
	}
	for _, tc := range []struct {
		name, from string
		noFrom     bool // the form names no page at all, as a save of a dialog does
		edits      []configedit.Edit
		want       string
	}{
		{"the server of the page", "alpha", false, withInstance("alpha"), "/b/main/i/alpha/settings"},
		{"the site defaults, named by an empty page", "", false, withInstance("beta"), "/b/main/settings"},
		{"no page in the form", "", true, withInstance("beta"), "/b/main/i/beta/settings"},
		{"no page and no server at all", "", true, nil, "/b/main/"},
		{"a path in the form", "../../etc", false, withInstance("beta"), "/b/main/i/beta/settings"},
		{"a host in the form", "//evil.example", false, nil, "/b/main/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			p.with(func(p *papers) { p.saveID = "1a2b3c4d" })
			form := url.Values{"body": {jsonOf(api.SaveBody{Base: "9f2c41d", Edits: tc.edits})}}
			if !tc.noFrom {
				form.Set("from", tc.from)
			}
			resp := e.send(t, savePath, form, e.csrf)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			assert.Equal(t, tc.want+"?saved=1a2b3c4d", resp.Header.Get("HX-Redirect"))
			_, saves := p.asked()
			assert.Len(t, saves, 1)
		})
	}
}

// send posts a form with a token, or without one, and answers the response for a test that looks at its
// headers.
func (e *env) send(t *testing.T, path string, form url.Values, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.web.URL+path, strings.NewReader(form.Encode()))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if token != "" {
		req.Header.Set("X-CSRF-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

// postWithoutToken posts a form as a page that carries no token of the session would.
func (e *env) postWithoutToken(path string, form url.Values) (int, string) {
	e.t.Helper()
	resp := e.send(e.t, path, form, "")
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// ---- the state of a save ----

// aSave is a save that runs, in this phase, begun by the fixture person two minutes ago.
func aSave(phase savejob.Phase) api.SaveState {
	return api.SaveState{
		Record: savejob.Record{Request: savejob.Request{ID: "1a2b3c4d", Actor: "web:76561198000000077", Base: "9f2c41d",
			Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"}}},
			Phase: phase, Began: hostToday(18, 2), Updated: hostToday(18, 2)},
		Running: true,
	}
}

// hostToday is a time of today, in the zone of this host.
func hostToday(hour, minute int) time.Time {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.Local)
}

// ended is a save that ended in this phase, and is pushed or not.
func ended(phase savejob.Phase, pushed bool) api.SaveState {
	rec := aSave(phase)
	rec.Running, rec.Phase, rec.Pushed, rec.Commit = false, phase, pushed, "1a2b3c4d5e6f7a8b"
	rec.Ended = time.Now()
	return rec
}

// A save that runs says what it does, who began it, and what can be done about it.
func TestTheStateOfASaveThatRuns(t *testing.T) {
	for _, tc := range []struct {
		name   string
		phase  savejob.Phase
		save   func(*api.SaveState)
		text   string
		cancel bool
	}{
		{"fetching", savejob.PhaseFetching, nil, "Fetching the repository", true},
		{"downloading", savejob.PhaseDownloading, func(st *api.SaveState) {
			st.Download = &savejob.Download{Mod: "3808737783", Title: "Winter Chernarus", Done: 1, Total: 3}
		}, "Downloading 2 of 3: Winter Chernarus", true},
		{"waiting for Steam", savejob.PhaseDownloading, func(st *api.SaveState) {
			st.Download = &savejob.Download{Mod: "3808737783", Title: "Winter Chernarus", Done: 1, Total: 3, Waiting: true}
		}, "Waiting for another Steam download, then 2 of 3: Winter Chernarus", true},
		{"checking", savejob.PhaseChecking, nil, "Checking the configuration of all servers", true},
		{"pushing", savejob.PhasePushing, nil, "Saving to the repository", false},
		{"applying", savejob.PhaseApplying, nil, "Bringing it to the servers", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			st := aSave(tc.phase)
			if tc.save != nil {
				tc.save(&st)
			}
			p.with(func(p *papers) { p.state = st })

			code, body, _ := e.get("/b/main/i/alpha/settings")
			require.Equal(t, 200, code, body)
			text := strip(body)
			assert.Contains(t, text, tc.text)
			assert.Contains(t, text, "Fixture, since 18:02")

			// Only a save that runs brings a timer to the page.
			assert.Contains(t, body, `id="savestate"`)
			assert.Contains(t, body, `hx-get="/b/main/config/save"`)
			assert.Contains(t, body, `hx-trigger="every 2s"`)
			assert.Contains(t, body, "data-live")
			assert.Contains(t, body, `aria-live="polite"`)

			// Cancel is there until the save pushes.
			assert.Equal(t, tc.cancel, strings.Contains(body, "/config/save/cancel"), "cancel in %s", tc.phase)
		})
	}
}

// A save that took a second try says so.
func TestTheStateOfASecondTry(t *testing.T) {
	e, p := reviewEnv(t)
	st := aSave(savejob.PhaseChecking)
	st.Round = 2
	p.with(func(p *papers) { p.state = st })
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, strip(body), "somebody else pushed in the meantime, second try")
}

// A save that ended says what came of it, and only what is true.
func TestTheStateOfASaveThatEnded(t *testing.T) {
	for _, tc := range []struct {
		name string
		save func(*api.SaveState)
		text string
		err  string
		bad  bool
	}{
		{"done", nil, "Saved as 1a2b3c4, and the servers have it", "", false},
		{"cancelled", func(st *api.SaveState) { st.Phase = savejob.PhaseCancelled },
			"The save was cancelled. Nothing was changed.", "", false},
		{"failed before the push", func(st *api.SaveState) {
			st.Phase, st.Error = savejob.PhaseFailed, "the download of 3808737783 failed"
		}, "The save failed. Nothing was changed.", "the download of 3808737783 failed", true},
		{"failed after the push", func(st *api.SaveState) {
			st.Phase, st.Pushed, st.Error = savejob.PhaseFailed, true, "the apply failed"
		}, "Saved as 1a2b3c4 in the repository, but the servers do not have it yet", "the apply failed", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			st := ended(savejob.PhaseDone, false)
			if tc.save != nil {
				tc.save(&st)
			}
			if st.Pushed { // the servers lack the commit, or the state would say nothing
				p.with(func(p *papers) {
					p.view.Behind = []site.Commit{{ID: "c0ffee1", Author: "Rita", Subject: "Winter"}}
				})
			}
			p.with(func(p *papers) { p.state = st })

			_, body, _ := e.get("/b/main/i/alpha/settings")
			text := strip(body)
			assert.Contains(t, text, tc.text)
			if tc.err != "" {
				assert.Contains(t, text, tc.err, "the reason")
			}
			assert.Equal(t, tc.bad, strings.Contains(body, "data-bad"), "marked as a failure")
			// An ended save brings no timer and no cancel any more.
			assert.NotContains(t, body, `hx-trigger="every 2s"`)
			assert.NotContains(t, body, "/config/save/cancel")
		})
	}
}

// The state of a save stays as long as it says something true.
func TestHowLongTheStateOfASaveStays(t *testing.T) {
	for _, tc := range []struct {
		name string
		save func(*api.SaveState)
		show bool
	}{
		{"done a minute ago", func(st *api.SaveState) { st.Ended = time.Now().Add(-time.Minute) }, true},
		{"done eleven minutes ago", func(st *api.SaveState) { st.Ended = time.Now().Add(-11 * time.Minute) }, false},
		{"cancelled eleven minutes ago", func(st *api.SaveState) {
			st.Phase, st.Ended = savejob.PhaseCancelled, time.Now().Add(-11*time.Minute)
		}, false},
		{"failed an hour ago", func(st *api.SaveState) {
			st.Phase, st.Ended = savejob.PhaseFailed, time.Now().Add(-time.Hour)
		}, true},
		{"failed a day and an hour ago", func(st *api.SaveState) {
			st.Phase, st.Ended = savejob.PhaseFailed, time.Now().Add(-25*time.Hour)
		}, false},
		{"failed after the push, an hour ago", func(st *api.SaveState) {
			st.Phase, st.Pushed, st.Ended = savejob.PhaseFailed, true, time.Now().Add(-time.Hour)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			st := ended(savejob.PhaseDone, false)
			tc.save(&st)
			p.with(func(p *papers) {
				p.state = st
				p.view.Behind = []site.Commit{{ID: "c0ffee1", Author: "Rita", Subject: "Winter"}}
			})
			_, body, _ := e.get("/b/main/i/alpha/settings")
			assert.Equal(t, tc.show, strings.Contains(body, `id="savestate"`), body)
		})
	}
}

// A save whose service ended without a result is not declared over.
func TestTheStateOfASaveWhoseServiceIsGone(t *testing.T) {
	e, p := reviewEnv(t)
	st := aSave(savejob.PhaseApplying)
	st.Running = false
	p.with(func(p *papers) { p.state = st })

	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, strip(body), "The service of this save ended without a result. dzo is looking at what came of it.")
	assert.Contains(t, body, `hx-trigger="every 2s"`, "it goes on asking")
	assert.NotContains(t, body, "/config/save/cancel", "there is nothing to cancel")
}

// The part of the state answers 200 while a save runs, and 286 when it ended: that stops the asking.
func TestTheStateOfASaveIsAskedForOnlyWhileItRuns(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.state = aSave(savejob.PhaseDownloading) })
	code, body, _ := e.get("/b/main/config/save")
	assert.Equal(t, 200, code)
	assert.Contains(t, strip(body), "Downloading the mods")
	assert.NotContains(t, body, "<html")

	p.with(func(p *papers) { p.state = ended(savejob.PhaseDone, false) })
	code, body, _ = e.get("/b/main/config/save")
	assert.Equal(t, 286, code, body)
	assert.Contains(t, strip(body), "Saved as 1a2b3c4, and the servers have it")
	assert.Contains(t, strip(body), "Load the page again to see the new state.")
	assert.NotContains(t, body, `hx-get=`, "no timer in an ended state")
}

// An operator has no state of a save, and no route for it.
func TestNoStateOfASaveWithoutConfigEdit(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	e.settings(&papers{view: api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()}, state: aSave(savejob.PhaseFetching)})

	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.NotContains(t, body, `id="savestate"`)
	assert.NotContains(t, body, "Fetching the repository")

	code, _, _ := e.get("/b/main/config/save")
	assert.Equal(t, http.StatusForbidden, code)
	code, _ = e.post("/b/main/config/save/cancel", url.Values{"id": {"1a2b3c4d"}}, nil)
	assert.Equal(t, http.StatusForbidden, code)
}

// Cancel ends the save of the id that the page shows.
func TestCancelTheSave(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.state = aSave(savejob.PhaseDownloading) })

	code, body := e.post("/b/main/config/save/cancel", url.Values{"id": {"1a2b3c4d"}}, nil)
	require.Equal(t, 200, code, body)
	assert.Equal(t, []string{"1a2b3c4d"}, p.cancels)
	assert.Contains(t, strip(body), "Downloading the mods")

	// A cancel that comes too late says what the save does now.
	p.with(func(p *papers) {
		st := aSave(savejob.PhasePushing)
		p.state = st
		p.saveErr = &api.EditError{Status: http.StatusConflict, Text: "it is too late to cancel"}
	})
	_, body = e.post("/b/main/config/save/cancel", url.Values{"id": {"1a2b3c4d"}}, nil)
	assert.Contains(t, strip(body), "Saving to the repository")
	assert.NotContains(t, body, "/config/save/cancel", "no cancel any more")
}

// The page of a failed save takes its changes over, and says what the list does not take over.
func TestTheChangesOfASaveAgain(t *testing.T) {
	e, p := reviewEnv(t)
	rec := ended(savejob.PhaseFailed, false)
	rec.Edits = []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"},
		{Instance: "deerisle", Action: configedit.ModOff, Mod: "2784067657"},
		{Instance: "alpha", Action: configedit.ModOn, Mod: "3346291656"},
		{Instance: "alpha", Action: configedit.ModOff, Mod: "1111111111"},
	}
	p.with(func(p *papers) { p.state = rec })

	_, body, _ := e.get("/b/main/i/alpha/settings?again=1a2b3c4d")
	text := strip(body)

	// The first row is off on the page, although the list has it on: that is the change of the save.
	assert.Contains(t, body, `data-was="0:1"`)
	assert.Contains(t, body, `<input type="hidden" name="mod" value="0:0">`)
	// The second row was off, and the save switches it on.
	assert.Contains(t, body, `<input type="hidden" name="mod" value="1:1">`)
	// A mod that the list does not have any more is named, not silently dropped.
	assert.Contains(t, text, "Not taken over, because the list changed: 1111111111.")
	// The change for the other server is no part of this page.
	assert.Contains(t, text, "The same change for deerisle can be ticked in the review again.")

	// The record is taken only while it is the last one.
	_, body, _ = e.get("/b/main/i/alpha/settings?again=other")
	assert.Contains(t, body, `<input type="hidden" name="mod" value="0:1">`)
	assert.NotContains(t, strip(body), "Not taken over")
}

// Changes in git that the servers do not have yet are listed, and one save brings them.
func TestTheChangesThatTheServersLack(t *testing.T) {
	e, p := reviewEnv(t)
	e.srv.now = func() time.Time { return time.Date(2026, 12, 25, 9, 0, 0, 0, time.Local) }
	commits := make([]site.Commit, 12)
	for i := range commits {
		commits[i] = site.Commit{ID: "c0ffee" + strconv.Itoa(i), Author: "Rita", Subject: "Winter " + strconv.Itoa(i),
			Time: time.Date(2026, 12, 24, 16, 40, 0, 0, time.Local)}
	}
	p.with(func(p *papers) { p.view.Behind = commits })

	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "12 changes in the repository are not on the servers yet")
	assert.Contains(t, text, "Rita, 24 December, 16:40: Winter 0")
	assert.Contains(t, text, "and 2 more")
	assert.Contains(t, body, `data-fetch`, "the button that brings them")
	assert.Contains(t, text, "Your save brings them along.")

	// It is a save without edits, on top of the commit of the page.
	var sent api.SaveBody
	require.NoError(t, json.Unmarshal([]byte(fieldIn(t, body, "body")), &sent))
	assert.Equal(t, "9f2c41d", sent.Base)
	assert.Empty(t, sent.Edits)
	code, _ := e.post("/b/main/config/save", url.Values{"body": {fieldIn(t, body, "body")}}, nil)
	assert.Equal(t, http.StatusNoContent, code)
	_, saves := p.asked()
	require.Len(t, saves, 1)
	assert.Empty(t, saves[0].Edits)

	// While a save runs, the box is no offer.
	p.with(func(p *papers) { p.state = aSave(savejob.PhaseDownloading) })
	_, body, _ = e.get("/b/main/i/alpha/settings")
	assert.NotContains(t, body, "data-fetch")
}

// After a save that is done, a new list needs a restart, and the page offers it.
func TestTheListCountsFromTheNextStart(t *testing.T) {
	e, p := reviewEnv(t)
	next := time.Now().Add(6 * time.Hour).Truncate(time.Hour)
	e.hub.SetRestart(jobs.State{Server: "active", Next: &next})
	p.with(func(p *papers) {
		p.state = ended(savejob.PhaseDone, false)
		p.view.Mods[2].Running = api.RunningStarts
	})

	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "The new list counts from the next start, at ")
	assert.Contains(t, text, next.Format("15:04"), "the time of the next restart")
	assert.Contains(t, body, `hx-get="/b/main/i/alpha/restart/form?kind=restart"`, "the way to the restart")
	assert.Contains(t, body, `<dialog id="ctl"`, "the dialog of a restart")
}

// A restart that counts down takes the new list at its own time, not at the time of the timer.
func TestTheListCountsAtTheRestartThatCountsDown(t *testing.T) {
	e, p := reviewEnv(t)
	now := time.Date(2026, 12, 24, 14, 48, 0, 0, time.Local)
	evening := time.Date(2026, 12, 24, 20, 0, 0, 0, time.Local)
	down := time.Date(2026, 12, 24, 15, 0, 0, 0, time.Local)
	e.srv.now = func() time.Time { return now }
	restart := jobs.Record{
		Request: jobs.Request{ID: "9f2c41d07be6a835", Kind: jobs.KindRestart, Reason: jobs.ReasonManual},
		Phase:   jobs.PhaseAnnouncing, DownAt: down,
	}
	e.hub.SetRestart(jobs.State{Server: "active", Next: &evening, Job: &restart})
	p.with(func(p *papers) {
		p.state = ended(savejob.PhaseDone, false)
		p.view.Mods[2].Running = api.RunningStarts
	})

	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "The new list counts from the next start, at 15:00", "the restart comes first")
	assert.NotContains(t, text, "at 20:00", "the time of the timer is not the next start")

	// A stop leaves the server down, so no start has a time to name.
	stop := restart
	stop.Kind = jobs.KindStop
	e.hub.SetRestart(jobs.State{Server: "active", Next: &evening, Job: &stop})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	text = strip(body)
	assert.Contains(t, text, "The new list counts from the next start.")
	assert.NotContains(t, text, "at 20:00")
	assert.NotContains(t, text, "at 15:00")
}

// A server that systemd gave up on gets a start, not a restart.
func TestTheNewListInAServerThatIsDown(t *testing.T) {
	e, p := reviewEnv(t)
	e.hub.SetRestart(jobs.State{Server: "failed"})
	p.with(func(p *papers) {
		p.state = ended(savejob.PhaseDone, false)
		p.view.Mods[2].Running = api.RunningStops
	})

	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, body, `hx-post="/b/main/i/alpha/start"`)
	assert.NotContains(t, body, "restart/form?kind=restart")
}

// A save that did not go through offers its changes again, and a save that was pushed does not.
func TestOpeningTheChangesAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		save api.SaveState
		link bool
	}{
		{"failed", ended(savejob.PhaseFailed, false), true},
		{"cancelled", ended(savejob.PhaseCancelled, false), true},
		{"pushed", ended(savejob.PhaseFailed, true), false},
		{"done", ended(savejob.PhaseDone, false), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			p.with(func(p *papers) {
				p.state = tc.save
				p.view.Behind = []site.Commit{{ID: "c0ffee1", Author: "Rita", Subject: "Winter"}}
			})
			_, body, _ := e.get("/b/main/i/alpha/settings")
			text := strip(body)
			assert.Equal(t, tc.link, strings.Contains(text, "Open these changes again"))
			if tc.link {
				assert.Contains(t, body, `href="/b/main/i/alpha/settings?again=1a2b3c4d"`)
			}
		})
	}
}

// A save for several servers names the others, each a link to its settings.
func TestTheOtherServersOfASave(t *testing.T) {
	e, p := reviewEnv(t)
	rec := ended(savejob.PhaseDone, false)
	rec.Edits = []configedit.Edit{
		{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"},
		{Instance: "deerisle", Action: configedit.ModOff, Mod: "2784067657"},
	}
	p.with(func(p *papers) { p.state = rec })

	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, strip(body), "The save was for other servers too: deerisle.")
	assert.Contains(t, body, `href="/b/main/i/deerisle/settings"`)
}

// The dashboard says that a save runs, and leads to the page that says the rest.
func TestTheDashboardSaysThatASaveRuns(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.state = aSave(savejob.PhaseDownloading) })
	code, body, _ := e.get("/b/main/config")
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "A save of the settings is running, begun by Fixture at 18:02.")
	assert.Contains(t, body, `href="/b/main/i/alpha/settings"`)

	// A save that is done is no news for the dashboard, and neither is one that failed before the push.
	p.with(func(p *papers) { p.state = ended(savejob.PhaseDone, true) })
	_, body, _ = e.get("/b/main/config")
	assert.NotContains(t, strip(body), "A save")

	p.with(func(p *papers) { p.state = ended(savejob.PhaseFailed, false) })
	_, body, _ = e.get("/b/main/config")
	assert.NotContains(t, strip(body), "A save")

	// A push that the servers did not get says so, but only while they really lack it.
	p.with(func(p *papers) {
		p.state = ended(savejob.PhaseFailed, true)
		p.view.Behind = []site.Commit{{ID: "c0ffee1", Author: "Rita", Subject: "Winter"}}
	})
	_, body, _ = e.get("/b/main/config")
	assert.Contains(t, strip(body), "A save is in the repository, but the servers do not have it yet.")

	p.with(func(p *papers) { p.view.Behind = nil })
	_, body, _ = e.get("/b/main/config")
	assert.NotContains(t, strip(body), "A save", "the servers have the commit: no news")
}

// The end of a poll says what came of the save, also when the servers do not have it: the page loads itself
// again for the rest.
func TestTheEndOfAPollSaysWhatCameOfTheSave(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.state = ended(savejob.PhaseFailed, true) })

	code, body, _ := e.get("/b/main/config/save")
	assert.Equal(t, statusStopAsking, code)
	text := strip(body)
	assert.Contains(t, text, "in the repository, but the servers do not have it yet")
	assert.Contains(t, body, "data-save-end", "the page loads itself again")

	// A save that is done says that, and asks no more.
	p.with(func(p *papers) { p.state = ended(savejob.PhaseDone, true) })
	code, body, _ = e.get("/b/main/config/save")
	assert.Equal(t, statusStopAsking, code)
	assert.Contains(t, strip(body), "and the servers have it")
	assert.Contains(t, body, "data-save-end")

	// Without a record the page is told that there is none, which is the end of its asking too.
	p.with(func(p *papers) { p.state = api.SaveState{} })
	code, body, _ = e.get("/b/main/config/save")
	assert.Equal(t, statusStopAsking, code)
	assert.Contains(t, strip(body), "There is no save.")
	assert.Contains(t, body, "data-save-end")
}

// What stands after a save belongs to an ended save whose state the page shows: a save that runs has no
// offer, and neither has one of last week.
func TestTheOfferAfterASaveIsForASaveThatThePageShows(t *testing.T) {
	e, p := reviewEnv(t)
	rec := ended(savejob.PhaseFailed, false)
	rec.Edits = []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"},
		{Instance: "deerisle", Action: configedit.ModOff, Mod: "2784067657"}}

	p.with(func(p *papers) { p.state = aSave(savejob.PhaseDownloading) })
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.NotContains(t, text, "Open these changes again")
	assert.NotContains(t, text, "The save was for other servers too")

	// A day later the state of a failed save is gone, and its offers with it.
	p.with(func(p *papers) {
		old := rec
		old.Ended = time.Now().Add(-48 * time.Hour)
		p.state = old
	})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	text = strip(body)
	assert.NotContains(t, text, "The save failed")
	assert.NotContains(t, text, "Open these changes again")

	// A save that the page shows offers its changes again.
	p.with(func(p *papers) { p.state = rec })
	_, body, _ = e.get("/b/main/i/alpha/settings")
	text = strip(body)
	assert.Contains(t, text, "Open these changes again")
	assert.Contains(t, text, "The save was for other servers too: deerisle.")
}

// A list that nobody may change shows the list of the repository, also when the address names the changes of
// a save that did not go through.
func TestTheChangesAgainOnlyOnAPageThatCanChangeThem(t *testing.T) {
	e, p := reviewEnv(t)
	rec := ended(savejob.PhaseFailed, false)
	rec.Edits = []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"}}
	p.with(func(p *papers) { p.state = rec })

	_, body, _ := e.get("/b/main/i/alpha/settings?again=" + rec.ID)
	assert.Equal(t, []string{"0:0", "1:0", "2:1", "3:1"}, fieldsIn(body), "the changes of the save")

	p.with(func(p *papers) { p.view.Blocked, p.view.Editable = api.BlockedAutoPush, false })
	_, body, _ = e.get("/b/main/i/alpha/settings?again=" + rec.ID)
	assert.Equal(t, []string{"0:1", "1:0", "2:1", "3:1"}, fieldsIn(body), "the list of the repository")
	assert.NotContains(t, strip(body), "Open these changes again")
}

// A mod that somebody else added in the meantime is no mod of the list for the page: the API says what came
// of it, with the lines of both sides.
func TestReviewOfAModThatSomebodyElseAdded(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })
	_, page, _ := e.get("/b/main/i/alpha/settings")
	added := `{"mod":"2821171992","title":"New DayZ mod"}`

	// The page adds a mod that the list of the repository has by now.
	p.with(func(p *papers) {
		p.view.Mods = append(p.view.Mods, api.ConfigEntry{Mod: "2821171992", ID: 2821171992, On: true, N: 4,
			Name: "New DayZ mod"})
	})
	form := url.Values{"commit": {fieldIn(t, page, "commit")}, "mods": {fieldIn(t, page, "mods")},
		"mod": {"0:1", "1:0", "2:1", "3:1", added}}

	code, body := e.post(reviewPath, form, nil)
	require.Equal(t, 200, code, body)
	previews, _ := p.asked()
	require.Len(t, previews, 1, "the change reached the API")
	require.Len(t, previews[0].Edits, 1)
	assert.Equal(t, configedit.ModAdd, previews[0].Edits[0].Action)
	assert.Equal(t, "2821171992", previews[0].Edits[0].Mod)
}

// A save carries the body of a review, and nothing else: a form without one is no save.
func TestSaveWithoutABody(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.saveID = "1a2b3c4d" })

	code, body := e.post(savePath, url.Values{"from": {"alpha"}}, nil)
	require.Equal(t, 200, code, body)
	assert.Contains(t, strip(body), "The change cannot be saved")
	assert.Contains(t, strip(body), "A save needs the changes of a review.")
	assert.NotContains(t, body, "fa-save", "there is nothing to save")
	assert.Contains(t, body, "Back")

	_, saves := p.asked()
	assert.Empty(t, saves, "no save was begun")
}

// The dialog says which page the save belongs to, so that a save loads the page of the person.
func TestTheReviewSaysWhichPageTheSaveHas(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })

	code, body := e.switchedOff()
	require.Equal(t, 200, code, body)
	assert.Equal(t, "alpha", fieldIn(t, body, "from"))

	// The round that ticks a box of another server keeps it.
	code, body = e.post(reviewPath, roundOf(t, body, "0"), nil)
	require.Equal(t, 200, code, body)
	assert.Equal(t, "alpha", fieldIn(t, body, "from"))
}

// The message of a save is a text of three lines, and the line endings that a form sends are no change of it.
func TestTheMessageIsATextOfThreeLines(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.preview = aPreview() })
	p.with(func(p *papers) { p.preview.Message = "alpha: switch off More DayZ\n\nMore dayz is off" })

	code, body := e.switchedOff()
	require.Equal(t, 200, code, body)
	assert.Contains(t, body, `<textarea name="message"`, "a message may have more lines")
	assert.Contains(t, body, `rows="3"`)
	assert.Contains(t, strip(body), "at most 2000 bytes")

	// A form sends CRLF, and that is the proposal of the API, not a message of the person.
	form := roundOf(t, body)
	form.Set("message", "alpha: switch off More DayZ\r\n\r\nMore dayz is off")
	form.Set("proposed", "alpha: switch off More DayZ\n\nMore dayz is off")
	code, body = e.post(reviewPath, form, nil)
	require.Equal(t, 200, code, body)
	previews, _ := p.asked()
	require.Len(t, previews, 2)
	assert.Empty(t, previews[1].Message, "the line endings of a proposal are no message of the person")
}

// A text about no server in particular stands alone: it is about the whole site.
func TestATextAboutNoServerStandsAlone(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) {
		p.preview = aPreview()
		p.preview.Warnings = []api.Scoped{{Text: "the site does not load, and the save fails unless this change repairs it: no site.yaml"}}
		p.preview.Effects = []api.Scoped{{Instance: "alpha", Text: "at the next start"}}
	})

	code, body := e.switchedOff()
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "the site does not load")
	assert.NotContains(t, text, "All servers: the site does not load")
	assert.Contains(t, text, "alpha: at the next start", "a text about one server names it")
}

// The icon of a save says what it does: a spinner while the page asks, a ban for a stopped save, a check for
// one that is done.
func TestTheIconOfASave(t *testing.T) {
	for _, tc := range []struct {
		name string
		save func(*papers)
		icon string
	}{
		{"running", func(p *papers) { p.state = aSave(savejob.PhasePushing) }, "fa-spinner fa-spin"},
		{"without a result", func(p *papers) {
			st := aSave(savejob.PhaseApplying)
			st.Running = false
			p.state = st
		}, "fa-spinner fa-spin"},
		{"done", func(p *papers) { p.state = ended(savejob.PhaseDone, true) }, "fa-check"},
		{"cancelled", func(p *papers) { p.state = ended(savejob.PhaseCancelled, false) }, "fa-ban"},
		{"failed", func(p *papers) { p.state = ended(savejob.PhaseFailed, false) }, "fa-exclamation-triangle"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			p.with(tc.save)
			_, body, _ := e.get("/b/main/i/alpha/settings")
			assert.Contains(t, body, `class="fa `+tc.icon+`"`)
		})
	}
}

// A save that failed says so also when the page asked for it again: the mark is in the inside, which is what
// the page replaces.
func TestAFailedSaveMarksTheBoxFromTheInside(t *testing.T) {
	e, p := reviewEnv(t)
	p.with(func(p *papers) { p.state = ended(savejob.PhaseFailed, false) })

	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, body, "data-bad", "the box says that it is a failure")
	assert.NotContains(t, body, `class="cfg bad"`, "the inside carries the mark")

	code, body, _ := e.get("/b/main/config/save")
	assert.Equal(t, statusStopAsking, code)
	assert.Contains(t, body, "data-bad")
}

// A save that the checkout of the servers took, and whose last step failed, says so with the reason: the
// servers lack no commit then, and nothing else on the page would tell it.
func TestAFailedLastStepOfASaveStaysOnThePage(t *testing.T) {
	e, p := reviewEnv(t)
	rec := ended(savejob.PhaseFailed, true)
	rec.Commit, rec.Error = "1a2b3c4d5e", "the units of alpha cannot be written"
	p.with(func(p *papers) { p.state, p.view.Behind = rec, nil })

	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "Saved as 1a2b3c4, but it could not be applied on the servers")
	assert.Contains(t, text, "the units of alpha cannot be written")
	assert.Contains(t, body, "data-bad")

	// A day later somebody has looked at it, or the next save has.
	p.with(func(p *papers) {
		old := rec
		old.Ended = time.Now().Add(-48 * time.Hour)
		p.state = old
	})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	assert.NotContains(t, strip(body), "Saved as")
}
