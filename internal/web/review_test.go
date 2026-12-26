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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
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
	form := url.Values{"body": {fieldIn(t, body, "body")}, "from": {"alpha"},
		"proposed": {fieldIn(t, body, "proposed")}, "message": {fieldIn(t, body, "message")}}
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
	assert.Contains(t, body, `class="del"><td class="sign">-</td><td class="txt">  - {id: 2784067657}  # More DayZ</td>`)
	assert.Contains(t, body, `class="add"><td class="sign">&#43;</td><td class="txt">#  - {id: 2784067657}  # More DayZ</td>`)
	assert.Equal(t, 2, strings.Count(body, `<td class="sign">`))

	// The servers that the same change can be made on, with a box each.
	assert.Contains(t, text, "The same mod is also on:")
	assert.Contains(t, body, `name="also" value="0"`)
	assert.Contains(t, text, "deerisle")

	// The commits that come along.
	assert.Contains(t, text, "These commits come along:")
	assert.Contains(t, text, "Rita")
	assert.Contains(t, text, "Winter comes to Livonia")

	// The message and the button that saves it.
	assert.Contains(t, body, `name="message"`)
	assert.Equal(t, "alpha: switch off More DayZ", fieldIn(t, body, "message"))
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
	assert.Equal(t, "alpha: switch off More DayZ", fieldIn(t, first, "message"))

	// A ticked box brings another proposal, and the message follows it.
	p.with(func(p *papers) {
		pv := aPreview()
		pv.Message = "alpha, deerisle: switch off More DayZ"
		p.preview = pv
	})
	_, second := e.post(reviewPath, roundOf(t, first, "0"), nil)
	assert.Equal(t, "alpha, deerisle: switch off More DayZ", fieldIn(t, second, "message"))
	assert.Equal(t, "alpha, deerisle: switch off More DayZ", fieldIn(t, second, "proposed"))

	// A message that somebody wrote is no proposal any more: it stays.
	form := roundOf(t, second, "0")
	form.Set("message", "Winter is over")
	_, third := e.post(reviewPath, form, nil)
	assert.Equal(t, "Winter is over", fieldIn(t, third, "message"))
	assert.Equal(t, "alpha, deerisle: switch off More DayZ", fieldIn(t, third, "proposed"))

	// And a box that is cleared does not take it away either.
	_, fourth := e.post(reviewPath, roundOf(t, third), nil)
	assert.Equal(t, "Winter is over", fieldIn(t, fourth, "message"))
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
	assert.Contains(t, body, `<tr class="del"><td class="sign">-</td>`)
	assert.Contains(t, body, `<tr class="add"><td class="sign">&#43;</td>`)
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
		edits      []configedit.Edit
		want       string
	}{
		{"the server of the page", "alpha", withInstance("alpha"), "/b/main/i/alpha/settings"},
		{"no server in the form", "", withInstance("beta"), "/b/main/i/beta/settings"},
		{"no server at all", "", nil, "/b/main/"},
		{"a path in the form", "../../etc", withInstance("beta"), "/b/main/i/beta/settings"},
		{"a host in the form", "//evil.example", nil, "/b/main/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := reviewEnv(t)
			form := url.Values{"body": {jsonOf(api.SaveBody{Base: "9f2c41d", Edits: tc.edits})}, "from": {tc.from}}
			resp := e.send(t, savePath, form, e.csrf)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
			assert.Equal(t, tc.want, resp.Header.Get("HX-Redirect"))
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
