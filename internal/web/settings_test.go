// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/configedit"
	"github.com/bzed/dayz-server-operator/internal/savejob"
	"github.com/bzed/dayz-server-operator/internal/site"
)

// papers answers the routes of the settings as a test says. Its answers are what a dzo serve with an editor
// gives; the pages reach it through the API of the fixture, as they do for a real one.
type papers struct {
	mu   sync.Mutex
	view api.ConfigView
	// defaults is the page of the site defaults.
	defaults api.ConfigView
	item     api.WorkshopItem
	err      error

	items []uint64

	// The answers of the review and of a save, and what they were asked for.
	preview    api.Preview
	previewErr error
	previews   []api.SaveBody
	saveErr    error
	saves      []api.SaveBody
	saveID     string
	state      api.SaveState
	stateErr   error
	cancels    []string
}

func (p *papers) InstanceConfig(context.Context, string) (api.ConfigView, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.view, p.err
}

func (p *papers) DefaultsConfig(context.Context) (api.ConfigView, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.defaults, p.err
}

func (p *papers) WorkshopItem(_ context.Context, id uint64) (api.WorkshopItem, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.items = append(p.items, id)
	return p.item, p.err
}

func (p *papers) Preview(_ context.Context, b api.SaveBody) (api.Preview, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.previews = append(p.previews, b)
	return p.preview, p.previewErr
}

func (p *papers) Save(_ context.Context, b api.SaveBody, _, _ string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.saves = append(p.saves, b)
	return p.saveID, p.saveErr
}

func (p *papers) SaveState(context.Context) (api.SaveState, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state, p.stateErr
}

func (p *papers) CancelSave(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancels = append(p.cancels, id)
	return p.saveErr
}

// asked is what the reviews and the saves asked the API for, in order.
func (p *papers) asked() (previews, saves []api.SaveBody) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]api.SaveBody(nil), p.previews...), append([]api.SaveBody(nil), p.saves...)
}

// with sets fields of the fake editor under its lock, for a test that runs beside others.
func (p *papers) with(set func(*papers)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	set(p)
}

// (e *env) settings puts an editor behind the API of the fixture, so that dzo serve offers the settings.
func (e *env) settings(p *papers) *papers {
	e.t.Helper()
	e.api.Editor = p
	e.srv.forgetInfo(e.session)
	return p
}

// modsOf is a mods list as the page of an installation shows it.
func modsOf() []api.ConfigEntry {
	return []api.ConfigEntry{
		{Mod: "2784067657", ID: 2784067657, On: true, N: 0, Name: "More DayZ"},
		{Mod: "3346291656", ID: 3346291656, On: false, N: 0, Name: "Early Winter or Late Fall", Running: api.RunningStarts},
		{Mod: "3846711709", ID: 3846711709, On: true, N: 0, Name: "LivoniaWinterOverhaul", Running: api.RunningStops},
		{Mod: "3822268740", ID: 3822268740, On: true, N: 0, Name: "Spawner Bubaku 1.30 fix", Server: true},
	}
}

// placesIn is the text of the load-order numbers of the rows of the list of a page.
func placesIn(body string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`<span class="place">([^<]*)</span>`).FindAllStringSubmatch(listIn(body), -1) {
		out = append(out, m[1])
	}
	return out
}

// listIn is the part of a page that holds the rows of the mods list, empty without one.
func listIn(body string) string {
	_, rest, ok := strings.Cut(body, `<ol class="mods`)
	if !ok {
		return ""
	}
	list, _, _ := strings.Cut(rest, "</ol>")
	return list
}

// fieldsIn is the value of the form field of every row of the list of a page.
func fieldsIn(body string) []string {
	list := listIn(body)
	var out []string
	for _, m := range regexp.MustCompile(`<input type="hidden" name="mod" value="([^"]*)"`).FindAllStringSubmatch(list, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestSettingsPage(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()}})

	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	require.NotContains(t, body, "template error")
	text := strip(body)

	assert.Contains(t, text, "3 on, 1 off")
	// The ID is a link to the workshop, and its accessible name says where it goes.
	assert.Contains(t, body, `href="https://steamcommunity.com/sharedfiles/filedetails/?id=2784067657"`)
	assert.Contains(t, body, `target="_blank"`)
	assert.Contains(t, body, `rel="noopener noreferrer"`)
	assert.Contains(t, body, `aria-label="More DayZ in the workshop, opens in a new tab"`)
	// What a row says about the server beside the list.
	assert.Contains(t, text, "server only")
	assert.Contains(t, text, "from the next start")
	assert.Contains(t, text, "still loaded until the next start")
	// Only the mods that are on have a place in the load order, and it counts again around them.
	assert.Equal(t, []string{"1", "", "2", "3"}, placesIn(body))
	// The state of the page is the form: every row carries its place in the list that the page shows.
	assert.Equal(t, []string{"0:1", "1:0", "2:1", "3:1"}, fieldsIn(body))
	assert.Contains(t, body, `<input type="hidden" name="commit" value="9f2c41d">`)
	// The controls need config.edit, and they are there for the script to show.
	assert.Contains(t, body, `data-dialog="addmod"`)
	assert.Contains(t, body, `aria-label="Move More DayZ up"`)
	assert.Contains(t, body, `aria-label="Move Spawner Bubaku 1.30 fix down"`)
	assert.Contains(t, body, `aria-label="Remove More DayZ"`)
	assert.Contains(t, body, `role="switch"`)
	assert.Contains(t, body, `class="grip" aria-hidden="true"`)
	// The first row cannot go up, the last one cannot go down.
	assert.Contains(t, body, `aria-label="Move More DayZ up" disabled`)
	assert.Contains(t, body, `aria-label="Move Spawner Bubaku 1.30 fix down" disabled`)
	// The bar is there for the script, without a change yet.
	assert.Contains(t, body, `class="setbar" hidden`)
	// The status for screen readers is empty until something changes.
	assert.Contains(t, body, `class="sr" role="status"`)
	// The add dialog, with the empty list of local mods.
	assert.Contains(t, body, `<dialog id="addmod"`)
	assert.Contains(t, body, "Workshop link or ID")
	assert.NotContains(t, body, "Or from the repository")
}

// A title comes from Steam, from anybody: it is text, never markup.
func TestSettingsEscapesWhatItPrints(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Editable: true, Mods: []api.ConfigEntry{
		{Mod: "3822268740", ID: 3822268740, On: true, Name: `<img src=x onerror="alert(1)">`},
	}}})

	_, body, _ := e.get("/b/main/i/alpha/settings")
	require.NotContains(t, body, "template error")
	assert.NotContains(t, body, "<img src=x")
	assert.Contains(t, body, `&lt;img src=x onerror=&#34;alert(1)&#34;&gt;`)
	// The name is the accessible name of the controls too, and it stays inside the attribute.
	assert.Contains(t, body, `aria-label="Remove &lt;img src=x onerror=&#34;alert(1)&#34;&gt;"`)
}

// The name of a mod that is the key of its entry is printed once.
func TestSettingsPrintsANameThatIsTheKeyOnce(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Editable: true, Mods: []api.ConfigEntry{
		{Mod: "2784067657", ID: 2784067657, On: true, Name: "2784067657"},
	}}})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Equal(t, 1, strings.Count(strip(body), "2784067657"), "the ID of the mod\n%s", body)
}

// A local mod is in the repository: no link, and its row says so.
func TestSettingsShowsALocalMod(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Editable: true, Locals: []string{"dzo-admin", "namalsk"},
		Mods: []api.ConfigEntry{{Mod: "dzo-admin", On: true, Server: true, Name: "dzo-admin"},
			{Mod: "dzo-debug", On: false, DebugClient: true, Name: "dzo-debug"}}}})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "in the repository")
	assert.NotContains(t, body, "steamcommunity.com/sharedfiles/filedetails/?id=0")
	assert.Contains(t, text, "debug client")
	assert.Contains(t, body, `<select name="local">`)
	assert.Contains(t, body, `<option value="namalsk">namalsk</option>`)
}

// An empty list says so, and offers the first mod to those who may edit.
func TestSettingsOfAnEmptyList(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Editable: true}})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "No mods yet.")
	assert.Contains(t, text, "Add the first one.")
	assert.NotContains(t, body, `<ol class="mods`)
}

// Everything that the API says about why the list cannot be changed here, in words for a person.
func TestSettingsSaysWhyItCannotBeEdited(t *testing.T) {
	for _, tc := range []struct{ blocked, title string }{
		{api.BlockedAutoPush, "Editing is switched off"},
		{api.BlockedRemote, "This installation has no site repository to save to"},
		{api.BlockedDirty, "The site on the host has changes that are not in git"},
		{api.BlockedAhead, "The site on the host has commits that are not pushed"},
		{api.BlockedSplit, "The site on the host and the repository went separate ways"},
		{api.BlockedUnreachable, "The repository does not answer"},
		{"something from a newer dzo", "The settings cannot be changed here at the moment"},
	} {
		t.Run(tc.blocked, func(t *testing.T) {
			e := newEnv(t, api.RoleAdmin)
			e.settings(&papers{view: api.ConfigView{Blocked: tc.blocked, Why: []string{"The files have `mods` in them."}}})
			_, body, _ := e.get("/b/main/i/alpha/settings")
			text := strip(body)
			assert.Contains(t, text, tc.title)
			assert.Contains(t, text, "The files have mods in them.")
			assert.Contains(t, body, "<code>mods</code>")
			// Nothing to change, so no controls and no bar.
			assert.NotContains(t, body, `role="switch"`)
			assert.NotContains(t, body, `data-dialog="addmod"`)
		})
	}
}

// A page that can be edited in part still says what could not be read.
func TestSettingsWarnsAboutWhatItCouldNotRead(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Editable: true, Why: []string{"The settings of `quiet_hours` cannot be read."}, Mods: modsOf()}})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "Not everything could be read")
	assert.Contains(t, text, "The settings of quiet_hours cannot be read.")
	assert.Contains(t, body, `role="switch"`, "the list can still be changed")
}

// The reason of the API is text: a backquote makes code, and HTML in it stays text.
func TestSettingsEscapesTheReasons(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Blocked: api.BlockedDirty, Why: []string{"`<b>x</b>` is no file of the site."}}})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, body, "<code>&lt;b&gt;x&lt;/b&gt;</code> is no file of the site.")
	assert.NotContains(t, body, "<b>x</b>")
}

// A list that the file writes in a way that an edit cannot carry is read, not changed.
func TestSettingsWithAListThatCannotBeChanged(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: api.ConfigView{Editable: true, ModsWhy: "the mods of this server are in one line", Mods: modsOf()}})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	assert.Contains(t, text, "This list can only be changed in git: the mods of this server are in one line")
	assert.NotContains(t, body, `role="switch"`)
	assert.NotContains(t, body, `data-dialog="addmod"`)
	// The list is still there to read.
	assert.Equal(t, []string{"1", "", "2", "3"}, placesIn(body))
}

// An operator sees the list, and no control, and who could change it.
func TestSettingsOfAnOperator(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	e.settings(&papers{view: api.ConfigView{Editable: true, Mods: modsOf()}})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "Only an admin of all servers can change this list.")
	assert.NotContains(t, body, `role="switch"`)
	assert.NotContains(t, body, `data-dialog="addmod"`)
	assert.NotContains(t, body, `class="grip"`)
	assert.NotContains(t, body, "Add mod")
	assert.NotContains(t, body, "setbar", "no bar for somebody who cannot change anything")
	assert.NotContains(t, body, "Discard")
	assert.Equal(t, []string{"1", "", "2", "3"}, placesIn(body))
}

// Below the rank of an operator the settings are not for the person at all.
func TestSettingsBelowOperator(t *testing.T) {
	for _, role := range []api.Role{api.RoleViewer, api.RoleModerator} {
		e := newEnv(t, role)
		e.settings(&papers{view: api.ConfigView{Editable: true, Mods: modsOf()}})
		code, body, _ := e.get("/b/main/i/alpha/settings")
		assert.Equal(t, http.StatusForbidden, code, string(role))
		assert.NotContains(t, body, "More DayZ")
	}
}

// The tab is for the ranks that see the settings, and only when dzo serve offers them.
func TestTheSettingsTab(t *testing.T) {
	for _, tc := range []struct {
		role api.Role
		want bool
	}{
		{api.RoleViewer, false},
		{api.RoleModerator, false},
		{api.RoleOperator, true},
		{api.RoleAdmin, true},
	} {
		e := newEnv(t, tc.role)
		e.settings(&papers{})
		_, body, _ := e.get("/b/main/i/alpha")
		assert.Equal(t, tc.want, strings.Contains(body, `href="/b/main/i/alpha/settings"`), string(tc.role))
	}
	// A dzo serve from before the settings does not send the field: no tab.
	e := newEnv(t, api.RoleAdmin)
	_, body, _ := e.get("/b/main/i/alpha")
	assert.NotContains(t, body, "/settings")
}

// An older dzo serve has no routes of the settings.
func TestSettingsOfAnOlderServe(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{err: &api.EditError{Status: http.StatusNotFound, Text: "no such route"}})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, strip(body), "This dzo serve does not offer the settings.")

	// A dzo serve without an editor answers its text, which is the same page.
	e = newEnv(t, api.RoleAdmin)
	e.settings(&papers{err: &api.EditError{Status: http.StatusServiceUnavailable, Text: api.NoEditor}})
	code, body, _ = e.get("/b/main/i/alpha/settings")
	assert.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, strip(body), "This dzo serve does not offer the settings.")
}

// A failure that is no answer about the settings leaves a page with the bar and the error.
func TestSettingsWhenTheApiFails(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{err: http.ErrHandlerTimeout})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Equal(t, http.StatusBadGateway, code)
	assert.NotContains(t, body, "template error")
	assert.Contains(t, body, `class="flash err"`)
	assert.Contains(t, body, "cannot be read")
	assert.Contains(t, body, `class="instbar"`)
	assert.Contains(t, body, `href="/b/main/i/alpha"`, "the tabs are there")
}

// The part of the add dialog: what Steam says about one item.
func TestTheModPartOfTheDialog(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{item: api.WorkshopItem{ID: 3808737783, Title: "HASHIMA AGG Halloween", Size: 1234567890,
		Updated: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), Listed: true}})
	code, body, _ := e.get("/b/main/config/mods/3808737783")
	require.Equal(t, 200, code, body)
	assert.Equal(t, []uint64{3808737783}, p.items)
	text := strip(body)
	assert.Contains(t, text, "HASHIMA AGG Halloween")
	assert.Contains(t, text, "1.2 GB")
	assert.Contains(t, text, "updated 3 December 2026")
	assert.Contains(t, text, "Players need it too")
	assert.Contains(t, text, "Server only")
	assert.Contains(t, text, "Players do not download it. Only for mods that say so.")
	assert.NotContains(t, text, "Steam does not list this item")
	assert.Contains(t, body, `data-id="3808737783"`)

	// An item that Steam does not list can be added all the same, with its name typed in.
	e = newEnv(t, api.RoleAdmin)
	e.settings(&papers{item: api.WorkshopItem{ID: 3808737783, Listed: false}})
	_, body, _ = e.get("/b/main/config/mods/3808737783")
	assert.Contains(t, strip(body), "Steam does not list this item. It can be hidden, or the ID is wrong. You can add it all the same.")
	assert.Contains(t, body, `<input name="title"`)
}

func TestTheModPartNeedsAPermissionAndANumber(t *testing.T) {
	// An operator reads the list but adds nothing.
	e := newEnv(t, api.RoleOperator)
	e.settings(&papers{})
	code, _, _ := e.get("/b/main/config/mods/3808737783")
	assert.Equal(t, http.StatusForbidden, code)

	e = newEnv(t, api.RoleAdmin)
	e.settings(&papers{})
	for _, id := range []string{"abc", "0", "-1", "1e3"} {
		code, _, _ := e.get("/b/main/config/mods/" + id)
		assert.Equal(t, http.StatusBadRequest, code, id)
	}
	code, body, _ := e.get("/b/main/config/mods/3808737783")
	assert.Equal(t, 200, code, body)
}

// A lookup that fails says why, and it is no part of the dialog.
func TestTheModPartThatFails(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{err: &api.EditError{Status: http.StatusBadGateway, Text: "Steam does not answer"}})
	code, body, _ := e.get("/b/main/config/mods/3808737783")
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Contains(t, body, "Steam does not answer")
	assert.NotContains(t, body, "Players need it too")
}

// editsOf reads the rows of the page in their order, and makes the edits that bring the list there.
func TestEditsOf(t *testing.T) {
	view := api.ConfigView{Commit: "9f2c41d", Mods: []api.ConfigEntry{
		{Mod: "1", ID: 1, On: true, N: 0, Name: "One"},
		{Mod: "2", ID: 2, On: true, N: 0, Name: "Two"},
		{Mod: "3", ID: 3, On: true, N: 0, Name: "Three"},
	}}
	for _, tc := range []struct {
		name string
		rows []string
		want []configedit.Edit
	}{
		{"nothing changed", []string{"0:1", "1:1", "2:1"}, nil},
		{"one switched off", []string{"0:1", "1:0", "2:1"},
			[]configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2", N: 0}}},
		{"one removed", []string{"0:1", "2:1"},
			[]configedit.Edit{{Instance: "alpha", Action: configedit.ModRemove, Mod: "2", N: 0}}},
		{"moved up", []string{"1:1", "0:1", "2:1"},
			[]configedit.Edit{{Instance: "alpha", Action: configedit.ModMove, Mod: "1", N: 0, To: 1}}},
		{"the other way round", []string{"2:1", "1:1", "0:1"},
			[]configedit.Edit{
				{Instance: "alpha", Action: configedit.ModMove, Mod: "2", N: 0, To: 2},
				{Instance: "alpha", Action: configedit.ModMove, Mod: "1", N: 0, To: 2},
			}},
		{"an empty list", nil, []configedit.Edit{
			{Instance: "alpha", Action: configedit.ModRemove, Mod: "3", N: 0},
			{Instance: "alpha", Action: configedit.ModRemove, Mod: "2", N: 0},
			{Instance: "alpha", Action: configedit.ModRemove, Mod: "1", N: 0},
		}},
		{"a mod that is added", []string{"0:1", "1:1", "2:1", `{"action":"mod_add","mod":"4","title":"Four"}`},
			[]configedit.Edit{{Instance: "alpha", Action: configedit.ModAdd, Mod: "4", Title: "Four"}}},
		{"a mod that is added off", []string{"0:1", "1:1", "2:1", `{"action":"mod_add","mod":"4","title":"Four","on":false}`},
			[]configedit.Edit{
				{Instance: "alpha", Action: configedit.ModAdd, Mod: "4", Title: "Four"},
				{Instance: "alpha", Action: configedit.ModOff, Mod: "4"},
			}},
		// The instance of the form is never taken: the edit is about the server of the page.
		{"an instance in the form", []string{"0:1", "1:1", "2:1", `{"instance":"beta","action":"mod_add","mod":"4","title":"Four"}`},
			[]configedit.Edit{{Instance: "alpha", Action: configedit.ModAdd, Mod: "4", Title: "Four"}}},
		{"a server-only mod", []string{"0:1", "1:1", "2:1", `{"mod":"4","title":"Four","server":true}`},
			[]configedit.Edit{{Instance: "alpha", Action: configedit.ModAdd, Mod: "4", Title: "Four", Server: true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form := url.Values{"commit": {"9f2c41d"}}
			for _, r := range tc.rows {
				form.Add("mod", r)
			}
			got, err := editsOf(form, view, "alpha")
			require.NoError(t, err)
			assert.Equal(t, "9f2c41d", got.Base)
			assert.Equal(t, tc.want, got.Edits)
		})
	}
}

// A row that cannot be read is refused, with a sentence for the person and no edit at all.
func TestEditsOfRefusesBadRows(t *testing.T) {
	view := api.ConfigView{Mods: []api.ConfigEntry{
		{Mod: "1", ID: 1, On: true},
		{Mod: "2", ID: 2, On: true},
		{Mod: "dzo-admin", On: false, Server: true},
	}}
	for _, tc := range []struct {
		name string
		rows []string
		text string
	}{
		{"a place outside the list", []string{"3:1"}, "not in the list"},
		{"a place that no row has", []string{"9:0"}, "not in the list"},
		{"a row twice", []string{"0:1", "0:1"}, "twice"},
		{"a state that is neither on nor off", []string{"0:2"}, "cannot be read"},
		{"no place at all", []string{"x"}, "cannot be read"},
		{"an empty row", []string{""}, "cannot be read"},
		{"a number alone", []string{"17"}, "cannot be read"},
		{"a mod that is in the list", []string{`{"mod":"1","title":"One"}`}, "is in the list already"},
		{"a mod that is off already", []string{`{"mod":"dzo-admin","local":true,"server":true}`}, "is in the list already"},
		{"a local mod without a name", []string{`{"local":true,"server":true}`}, "needs an ID"},
		{"what is no workshop ID", []string{`{"mod":"not-an-id"}`}, "cannot be added"},
		{"a local mod that is no server mod", []string{`{"mod":"found","local":true}`}, "cannot be added"},
		{"a list of mods in one row", []string{`[{"mod":"4"}]`}, "cannot be read"},
		{"a row that is too long", []string{`{"mod":"4","title":"` + strings.Repeat("x", maxAddLen) + `"}`}, "cannot be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form := url.Values{"mod": tc.rows}
			got, err := editsOf(form, view, "alpha")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.text)
			assert.Empty(t, got.Edits)
		})
	}

	// The same mod added twice is no list either.
	form := url.Values{"mod": {`{"mod":"4","title":"Four"}`, `{"mod":"4","title":"Four again"}`}}
	_, err := editsOf(form, view, "alpha")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "twice")

	// And more rows than a server can have.
	form = url.Values{}
	for range maxModRows + 1 {
		form.Add("mod", "0:1")
	}
	_, err = editsOf(form, view, "alpha")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at most")
}

// The response of a page that cannot be changed is a page, never an empty one.
func TestSettingsPageKeepsTheBar(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{err: &api.EditError{Status: http.StatusInternalServerError, Text: "the settings could not be changed"}})
	code, body, hdr := e.get("/b/main/i/alpha/settings")
	assert.Equal(t, http.StatusBadGateway, code)
	assert.Equal(t, "no-store", hdr.Get("Cache-Control"))
	assert.Contains(t, body, "<html")
	assert.Contains(t, strip(body), "alpha", "the instance bar names the server")
}

// settingsOfPage is the settings of a page as dzo serve sends them: the values of the file,
// and the values that count when it says nothing. from says where the defaults come from.
func settingsOfPage(own, def map[string]string, from string) []api.ConfigSetting {
	fields := configedit.Fields()
	out := make([]api.ConfigSetting, 0, len(fields))
	for _, f := range fields {
		s := api.ConfigSetting{Field: f, Default: json.RawMessage("null")}
		if v, ok := own[f.Path]; ok {
			s.Own = json.RawMessage(v)
		}
		if v, ok := def[f.Path]; ok {
			s.Default, s.DefaultFrom = json.RawMessage(v), from
		}
		out = append(out, s)
	}
	return out
}

// timePage is a Settings tab with the times of a server and no mods.
func timePage(own, def map[string]string) api.ConfigView {
	return api.ConfigView{Commit: "9f2c41d", Editable: true, Zone: "Europe/Berlin (CET)",
		Ways: []string{"chat", "notification"}, Settings: settingsOfPage(own, def, "dzo")}
}

// stateOf is what a page of this view carries of its settings, as its form sends it.
func stateOf(view api.ConfigView) string { return jsonOf(carriedSettings(view.Settings)) }

// setIn is the part of a page that holds one setting, empty without one.
func setIn(body, path string) string {
	_, rest, ok := strings.Cut(body, `data-path="`+path+`"`)
	if !ok {
		return ""
	}
	part, _, _ := strings.Cut(rest, `data-path="`)
	return part
}

// carriedOf is the state that the page rendered of its settings, as the form of it sends it back.
func carriedOf(t *testing.T, body string) string {
	t.Helper()
	_, rest, ok := strings.Cut(body, `name="settings" value="`)
	require.True(t, ok, "the page carries what it rendered")
	raw, _, _ := strings.Cut(rest, `"`)
	return html.UnescapeString(raw)
}

// The page carries what it rendered of every setting, so that a review plans the settings
// against that, not against the state of the repository now.
func TestThePageCarriesWhatItRendered(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"updates.min_restart_interval": `"1h30m"`},
		map[string]string{"updates.policy": `"auto"`})})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)

	var got map[string]struct {
		Use string          `json:"use"`
		Own json.RawMessage `json:"own"`
	}
	require.NoError(t, json.Unmarshal([]byte(carriedOf(t, body)), &got))
	require.NotEmpty(t, got)
	assert.Equal(t, "own", got["updates.min_restart_interval"].Use)
	assert.JSONEq(t, `"1h30m"`, string(got["updates.min_restart_interval"].Own))
	assert.Equal(t, "default", got["updates.policy"].Use)
	assert.Empty(t, got["updates.policy"].Own)
}

// A setting that nobody touched gives no edit, also when somebody else changed the same lines
// since the page was made: the review plans against what the page showed.
func TestAnUntouchedSettingIsNoEditWhenSomebodyElseChangedIt(t *testing.T) {
	page := timePage(map[string]string{"restarts.schedule": `["18:00"]`, "updates.policy": `"notify"`},
		map[string]string{"updates.min_restart_interval": `"1h"`})
	cases := []struct {
		name  string
		now   api.ConfigView
		forms map[string][]string
	}{{
		name:  "the value of the server changed in the meantime",
		now:   timePage(map[string]string{"restarts.schedule": `["20:00"]`, "updates.policy": `"notify"`}, nil),
		forms: map[string][]string{"use.restarts.schedule": {"own"}, "set.restarts.schedule": {"18:00"}},
	}, {
		name:  "the value of the server is gone in the meantime",
		now:   timePage(map[string]string{"updates.policy": `"notify"`}, nil),
		forms: map[string][]string{"use.restarts.schedule": {"own"}, "set.restarts.schedule": {"18:00"}},
	}, {
		name: "the value of the server came in the meantime",
		now: timePage(map[string]string{"restarts.schedule": `["18:00"]`, "updates.policy": `"notify"`,
			"updates.min_restart_interval": `"4h"`}, nil),
		forms: map[string][]string{"use.updates.min_restart_interval": {"default"},
			"set.updates.min_restart_interval": {"1h"}},
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t, api.RoleAdmin)
			e.settings(&papers{view: page})
			_, body, _ := e.get("/b/main/i/alpha/settings")
			form := url.Values{"settings": {carriedOf(t, body)}}
			for name, values := range tc.forms {
				for _, v := range values {
					form.Add(name, v)
				}
			}
			got, err := editsOf(form, tc.now, "alpha")
			require.NoError(t, err)
			assert.Empty(t, got.Edits, "a setting that nobody touched is no edit")
		})
	}
}

// What the person changes is an edit, also when somebody else changed the same lines.
func TestATouchedSettingIsAnEditWhenSomebodyElseChangedIt(t *testing.T) {
	page := timePage(map[string]string{"updates.min_restart_interval": `"1h"`}, nil)
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: page})
	_, body, _ := e.get("/b/main/i/alpha/settings")

	now := timePage(map[string]string{"updates.min_restart_interval": `"4h"`}, nil)
	form := url.Values{"settings": {carriedOf(t, body)},
		"use.updates.min_restart_interval": {"own"}, "set.updates.min_restart_interval": {"2h30m"}}
	got, err := editsOf(form, now, "alpha")
	require.NoError(t, err)
	require.Len(t, got.Edits, 1)
	assert.Equal(t, configedit.Set, got.Edits[0].Action)
	assert.JSONEq(t, `"2h30m"`, string(got.Edits[0].Value))
}

// What the page does not carry is no page of the settings: the form says which setting it is
// about, and only the settings of a page are taken.
func TestACarriedStateThatIsNoPage(t *testing.T) {
	view := timePage(nil, nil)
	for _, raw := range []string{`{"updates.policy":{"use":"own"}}`, `not json`, `[]`,
		`{"updates.policy":{"use":"maybe","own":"auto"}}`, `{"updates.policy":{"use":"own","own":"auto"},"x":1}`} {
		form := url.Values{"settings": {raw}}
		_, err := editsOf(form, view, "alpha")
		require.Error(t, err, raw)
	}
	// A setting that the page does not show is no setting of the form.
	form := url.Values{"settings": {`{"updates.policy":{"use":"own","own":"notify"}}`},
		"use.updates.max_delay": {"own"}, "set.updates.max_delay": {"12h"}}
	_, err := editsOf(form, view, "alpha")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "updates.max_delay")
	// And a state that is bigger than the page ever sends is refused.
	big := `{"updates.policy":{"use":"own","own":"` + strings.Repeat("x", 256*1024) + `"}}`
	_, err = editsOf(url.Values{"settings": {big}}, view, "alpha")
	require.Error(t, err)
}

// wholeBlock is the whole block of one setting, a countdown with all of its numbers.
func wholeBlock(body, path string) string {
	_, rest, ok := strings.Cut(body, `data-path="`+path+`"`)
	if !ok {
		return ""
	}
	end := len(rest)
	for _, mark := range []string{"\n<div class=\"set ", "<details", "</section>"} {
		if i := strings.Index(rest, mark); i >= 0 && i < end {
			end = i
		}
	}
	return rest[:end]
}

func TestSettingsShowsTheTimesOfAServer(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"restarts.schedule": `["00:00","Mon,Thu 16:00"]`},
		map[string]string{"updates.min_restart_interval": `"1h"`, "updates.policy": `"auto"`})})

	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	require.NotContains(t, body, "template error")
	text := strip(body)

	// The times count in the zone of the host, and the page says which one it is.
	assert.Contains(t, text, "Times are those of the host, Europe/Berlin (CET).")
	// Every setting has a label and one sentence that says what it does.
	assert.Contains(t, text, "Restarts at")
	assert.Contains(t, text, "Time between two restarts")
	assert.Contains(t, text, "An update that comes in this time installs at the next restart.")
	// Where the value comes from is on the page: its own, the site defaults, or dzo.
	assert.Contains(t, wholeBlock(body, "restarts.schedule"), `data-use="own"`)
	assert.Contains(t, wholeBlock(body, "updates.min_restart_interval"), `data-use="default"`)
	assert.Contains(t, text, "1h, the default of dzo")
	// The value that counts is in the field, so that a click on Change needs no second step.
	assert.Contains(t, body, `name="set.updates.min_restart_interval" value="1h"`)
	// An entry of the schedule with days stands in the page and can be typed.
	assert.Contains(t, body, `name="set.restarts.schedule" value="Mon,Thu 16:00"`)
	assert.Contains(t, body, `placeholder="18:00"`)
	// The ways of a countdown are named, not edited.
	assert.Contains(t, text, "Players see the countdown in: chat, notification.")
	assert.Contains(t, text, "The ways are set in git.")
	// The three groups of the part.
	assert.Contains(t, body, `<h3>Scheduled restarts</h3>`)
	assert.Contains(t, body, `<h3>Restarts for mod updates</h3>`)
	// The countdown of a restart is one line of three numbers.
	assert.Contains(t, body, `class="setctl cdnums"`)
}

// The advanced settings are behind a summary, and open when one of them has a value of its own.
func TestSettingsFoldsTheAdvancedSettings(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(nil, nil)})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	_, rest, ok := strings.Cut(body, `<details class="setgroup setmore"`)
	require.True(t, ok, "the page folds the advanced settings")
	folded, _, _ := strings.Cut(rest, "</details>")
	assert.NotContains(t, folded, " open", "nothing of them has a value of its own")
	assert.Contains(t, folded, `data-path="updates.check_interval"`)
	assert.Contains(t, strip(folded), "More settings")

	// A value of its own opens them: it is not folded away from the person.
	e.settings(&papers{view: timePage(map[string]string{"updates.max_delay": `"12h"`}, nil)})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	require.Contains(t, body, `<details class="setgroup setmore" open>`)
}

// The way back to the defaults of the site is one of the three choices, also when they are none:
// the page of a server says so, and the page of the defaults themselves has nothing above it.
func TestSettingsShowsTheWayBackToTheSiteDefaults(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"updates.quiet_hours": `["18:00-24:00"]`}, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.NotContains(t, body, `value="default"> As the site defaults`, "the site defaults have none")

	e.settings(&papers{view: timePage(map[string]string{"updates.quiet_hours": `["18:00-24:00"]`},
		map[string]string{"updates.quiet_hours": `["20:00-23:00"]`})})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	assert.Contains(t, strip(body), "As the site defaults: 20:00-23:00")
	assert.Equal(t, `value="default"`, strings.TrimSpace(radioIn(body, "default")), "the choice is not the one of the page")
}

// "No quiet hours", "own ranges" and "as the site defaults" are three different things.
func TestSettingsShowsTheThreeQuietHoursChoices(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	view := timePage(nil, map[string]string{"updates.quiet_hours": `["18:00-24:00"]`})
	e.settings(&papers{view: view})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)

	assert.Contains(t, text, "No update restarts at these times")
	assert.Contains(t, text, "No quiet hours")
	assert.Contains(t, text, "As the site defaults: 18:00-24:00")
	// The file says nothing of its own, so the site defaults count and the page says so.
	assert.Equal(t, `value="default" checked`, strings.TrimSpace(radioIn(body, "default")))
	assert.Contains(t, body, `name="use.updates.quiet_hours"`)
	// The page of the site defaults itself has two choices: it is where the defaults are.
	e.settings(&papers{defaults: api.ConfigView{Commit: "9f2c41d", Editable: true,
		Settings: settingsOfPage(nil, nil, "dzo")}})
	code, body, _ := e.get("/b/main/settings")
	require.Equal(t, 200, code, body)
	assert.NotContains(t, strip(body), "As the site defaults")
}

// radioIn is the radio of the quiet hours of a page with this value, and whether it is checked.
func radioIn(body, value string) string {
	_, rest, ok := strings.Cut(body, `name="use.updates.quiet_hours" value="`+value+`"`)
	if !ok {
		return ""
	}
	if strings.HasPrefix(rest, " checked") {
		return `value="` + value + `" checked`
	}
	return `value="` + value + `"`
}

// A switched-off line of quiet hours comes back byte for byte, and the page offers to take it
// back in.
func TestSettingsOffersTheSwitchedOffQuietHoursBack(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	view := timePage(nil, nil)
	for i, s := range view.Settings {
		if s.Field.Path == "updates.quiet_hours" {
			view.Settings[i].Off = json.RawMessage(`["18:00-24:00"]`)
		}
	}
	e.settings(&papers{view: view})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)

	assert.Contains(t, text, "Switched off: 18:00-24:00")
	assert.Contains(t, text, "Switch on again")
	assert.Contains(t, body, `data-off="[&#34;18:00-24:00&#34;]"`, "the page has the ranges that the button puts back")
	// Nothing of its own: the radio says "no quiet hours".
	assert.Equal(t, `value="off" checked`, strings.TrimSpace(radioIn(body, "off")))
}

// A value of the file is text, never markup.
func TestSettingsEscapesAValueThatTheFileHolds(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"restarts.announce.text": `"\"><img src=x onerror=alert(1)>"`}, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.NotContains(t, body, "<img src=x")
	assert.Contains(t, body, "&lt;img src=x")
}

// A value that its kind cannot hold is shown as the file says it, with the reason, and it does
// not keep the person from changing the settings beside it.
func TestSettingsShowsAValueThatNoKindCanRead(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"updates.check_interval": `"banana"`}, nil)})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)

	assert.Contains(t, body, `name="set.updates.check_interval" value="banana"`)
	part := setIn(body, "updates.check_interval")
	assert.Contains(t, part, `aria-invalid="true"`)
	assert.Contains(t, html.UnescapeString(strip(part)), `"banana" is not a duration. It stays`)
	assert.Contains(t, part, "aria-describedby=")
	// The page is not refused over it, and the advanced settings are open for it.
	require.Contains(t, body, `<details class="setgroup setmore" open>`)
	assert.Contains(t, body, `data-path="updates.max_delay"`)
}

// A radio or a number field cannot hold a value of the file that is none of its kind: the form sends nothing
// for it. The value of the file stays then, and a save of another setting does not write over it.
func TestAnUnreadableValueOfTheFileStays(t *testing.T) {
	view := timePage(map[string]string{
		"updates.policy": `"sometimes"`, "updates.restart_minute": `99`, "updates.max_delay": `"12h"`,
	}, nil)
	form := url.Values{"settings": {stateOf(view)},
		"use.updates.policy":         {"own"},
		"use.updates.restart_minute": {"own"}, "set.updates.restart_minute": {""},
		"use.updates.max_delay": {"own"}, "set.updates.max_delay": {"6h"}}
	edits, err := settingEdits(form, view, "alpha")
	require.NoError(t, err)
	require.Len(t, edits, 1, "%+v", edits)
	assert.Equal(t, "updates.max_delay", edits[0].Setting)

	// A person who asks for a rule of their own and picks none is told so.
	view = timePage(nil, nil)
	_, err = settingEdits(url.Values{"settings": {stateOf(view)}, "use.updates.policy": {"own"}}, view, "alpha")
	require.ErrorContains(t, err, "pick one of the rules")

	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"updates.policy": `"sometimes"`}, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, html.UnescapeString(strip(setIn(body, "updates.policy"))), `"sometimes" is not a policy. It stays`)
}

// Every setting of configedit.Fields has its text, and the page has no text for another one.
func TestEverySettingHasAText(t *testing.T) {
	for _, f := range configedit.Fields() {
		text, ok := settingTexts[f.Path]
		require.True(t, ok, "the page has no text for %s", f.Path)
		assert.NotEmpty(t, text.Label, f.Path)
		assert.NotEmpty(t, text.Text, f.Path)
	}
	known := map[string]bool{}
	for _, f := range configedit.Fields() {
		known[f.Path] = true
	}
	for path := range settingTexts {
		assert.True(t, known[path], "the page has a text for %s, which is no setting", path)
	}
}

// The site defaults have a page of their own, for the people who may change the site.
func TestTheSiteDefaultsPage(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{defaults: api.ConfigView{Commit: "9f2c41d", Editable: true, Zone: "Europe/Berlin (CET)",
		Settings: settingsOfPage(map[string]string{"updates.min_restart_interval": `"2h"`},
			map[string]string{"updates.min_restart_interval": `"1h"`, "updates.policy": `"auto"`}, "dzo")}})
	code, body, _ := e.get("/b/main/settings")
	require.Equal(t, 200, code, body)
	text := strip(body)

	assert.Contains(t, text, "Site defaults")
	assert.Contains(t, text, "These count for every server that does not say something else itself.")
	assert.Contains(t, text, "2h, own value")
	assert.Contains(t, text, "auto, the default of dzo")
	// No mods on that page, and no instance bar: there is no server.
	assert.NotContains(t, body, `name="mods"`)
	assert.NotContains(t, body, `class="instbar"`)
	assert.Contains(t, body, `action="/b/main/settings"`)
	assert.Contains(t, body, `hx-post="/b/main/settings/review"`)

	// Others may not see it.
	e2 := newEnv(t, api.RoleOperator)
	e2.settings(&papers{})
	code, _, _ = e2.get("/b/main/settings")
	assert.Equal(t, http.StatusForbidden, code)
}

// The page of the site defaults is linked where a person who may change them looks.
func TestTheSiteDefaultsAreLinked(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(nil, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, body, `href="/b/main/settings"`)

	_, dash, _ := e.get("/")
	assert.Contains(t, dash, `href="/b/main/settings"`)

	// An operator changes nothing and gets no link.
	e2 := newEnv(t, api.RoleOperator)
	e2.settings(&papers{view: timePage(nil, nil)})
	_, body, _ = e2.get("/b/main/i/alpha/settings")
	assert.NotContains(t, body, `href="/b/main/settings"`)
	_, dash, _ = e2.get("/")
	assert.NotContains(t, dash, `href="/b/main/settings"`)
}

// editsOf reads the settings of the form beside the mods: the value of a field that has its
// own, or the way back to the default, or the three choices of quiet hours.
func TestEditsOfTheSettings(t *testing.T) {
	off := map[string]string{"updates.quiet_hours": `["18:00-24:00"]`}
	for _, tc := range []struct {
		name string
		own  map[string]string
		def  map[string]string
		form url.Values
		off  json.RawMessage
		want []configedit.Edit
		bad  string
	}{
		{
			name: "nothing changed",
			own:  map[string]string{"restarts.schedule": `["00:00"]`},
			def:  map[string]string{"updates.min_restart_interval": `"1h"`},
			form: url.Values{"use.restarts.schedule": {"own"}, "set.restarts.schedule": {"00:00"},
				"use.updates.min_restart_interval": {"default"}, "set.updates.min_restart_interval": {"1h"}},
			want: nil,
		},
		{
			name: "a schedule with days",
			form: url.Values{"use.restarts.schedule": {"own"}, "set.restarts.schedule": {"00:00", "Mon,Thu 16:00"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "restarts.schedule",
				Value: json.RawMessage(`["00:00","Mon,Thu 16:00"]`)}},
		},
		{
			name: "an entry that is typed with spaces around it",
			form: url.Values{"use.restarts.schedule": {"own"}, "set.restarts.schedule": {" 00:00 ", "", "  "}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "restarts.schedule",
				Value: json.RawMessage(`["00:00"]`)}},
		},
		{
			name: "a list that is emptied",
			own:  map[string]string{"restarts.schedule": `["00:00"]`},
			form: url.Values{"use.restarts.schedule": {"own"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "restarts.schedule",
				Value: json.RawMessage(`[]`)}},
		},
		{
			name: "back to the default",
			own:  map[string]string{"updates.min_restart_interval": `"2h"`},
			def:  map[string]string{"updates.min_restart_interval": `"1h"`},
			form: url.Values{"use.updates.min_restart_interval": {"default"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Reset, Setting: "updates.min_restart_interval"}},
		},
		{
			name: "a duration in the form of a person",
			own:  map[string]string{"updates.min_restart_interval": `"1h30m"`},
			form: url.Values{"use.updates.min_restart_interval": {"own"}, "set.updates.min_restart_interval": {"90m"}},
			want: nil,
		},
		{
			name: "a new duration",
			form: url.Values{"use.updates.min_restart_interval": {"own"}, "set.updates.min_restart_interval": {"90m"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.min_restart_interval",
				Value: json.RawMessage(`"1h30m"`)}},
		},
		{
			name: "a policy",
			def:  map[string]string{"updates.policy": `"auto"`},
			form: url.Values{"use.updates.policy": {"own"}, "set.updates.policy": {"notify"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.policy",
				Value: json.RawMessage(`"notify"`)}},
		},
		{
			name: "a number",
			form: url.Values{"use.restarts.announce.minutes": {"own"}, "set.restarts.announce.minutes": {"30"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "restarts.announce.minutes",
				Value: json.RawMessage(`30`)}},
		},
		{
			name: "a countdown without a number",
			form: url.Values{"use.restarts.announce.minutes": {"own"}, "set.restarts.announce.minutes": {""}},
			want: nil, // an error, which the next test has
		},
		{
			name: "a checkbox that is off",
			form: url.Values{"use.updates.apply_with_scheduled_restart": {"own"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.apply_with_scheduled_restart",
				Value: json.RawMessage(`false`)}},
		},
		{
			name: "quiet hours off with own ranges",
			own:  off,
			form: url.Values{"use.updates.quiet_hours": {"off"}, "set.updates.quiet_hours": {"18:00-24:00"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.QuietOff, Setting: "updates.quiet_hours"}},
		},
		{
			name: "quiet hours off with a range that no field reads",
			own:  off,
			form: url.Values{"use.updates.quiet_hours": {"off"}, "set.updates.quiet_hours": {"18-24"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.QuietOff, Setting: "updates.quiet_hours"}},
		},
		{
			name: "the ranges of the site defaults with a range that no field reads",
			own:  off,
			def:  map[string]string{"updates.quiet_hours": `["20:00-23:00"]`},
			form: url.Values{"use.updates.quiet_hours": {"default"}, "set.updates.quiet_hours": {"18-24"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Reset, Setting: "updates.quiet_hours"}},
		},
		{
			name: "quiet hours off against a site default",
			def:  off,
			form: url.Values{"use.updates.quiet_hours": {"off"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.quiet_hours",
				Value: json.RawMessage(`[]`)}},
		},
		{
			name: "quiet hours off without a site default",
			form: url.Values{"use.updates.quiet_hours": {"off"}},
			want: nil,
		},
		{
			name: "quiet hours on again",
			form: url.Values{"use.updates.quiet_hours": {"own"}, "set.updates.quiet_hours": {"18:00-24:00"}},
			off:  json.RawMessage(`["18:00-24:00"]`),
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.QuietOn, Setting: "updates.quiet_hours"}},
		},
		{
			name: "quiet hours that a person typed",
			form: url.Values{"use.updates.quiet_hours": {"own"}, "set.updates.quiet_hours": {"18:00-23:00"}},
			off:  json.RawMessage(`["18:00-24:00"]`),
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.quiet_hours",
				Value: json.RawMessage(`["18:00-23:00"]`)}},
		},
		{
			name: "quiet hours that a person emptied",
			own:  off,
			form: url.Values{"use.updates.quiet_hours": {"own"}},
			want: []configedit.Edit{{Instance: "alpha", Action: configedit.QuietOff, Setting: "updates.quiet_hours"}},
		},
		{
			name: "a field of the form that is no setting",
			form: url.Values{"use.updates.nonsense": {"own"}},
			bad:  "nonsense",
		},
		{
			name: "a value that the kind does not take",
			form: url.Values{"use.updates.min_restart_interval": {"own"}, "set.updates.min_restart_interval": {"banana"}},
			bad:  "banana",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := api.ConfigView{Commit: "9f2c41d", Settings: settingsOfPage(tc.own, tc.def, "dzo")}
			for i, s := range view.Settings {
				if s.Field.Path == "updates.quiet_hours" && tc.off != nil {
					view.Settings[i].Off = tc.off
				}
			}
			form := url.Values{"commit": {"9f2c41d"}, "settings": {stateOf(view)}}
			for k, v := range tc.form {
				form[k] = v
			}
			got, err := editsOf(form, view, "alpha")
			if tc.bad != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.bad)
				return
			}
			if tc.name == "a countdown without a number" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "9f2c41d", got.Base)
			assert.Equal(t, tc.want, got.Edits)
		})
	}
}

// An untouched setting gives no edit, also when the file or the person writes its value in
// another form.
func TestEditsOfKeepsAnUntouchedSetting(t *testing.T) {
	view := api.ConfigView{Settings: settingsOfPage(map[string]string{
		"updates.min_restart_interval": `"1h30m"`,
		"updates.quiet_hours":          `["18:00-24:00","00:00-02:00"]`,
		"updates.check_interval":       `"banana"`,
	}, nil, "dzo")}
	form := url.Values{"settings": {stateOf(view)},
		"use.updates.min_restart_interval": {"own"}, "set.updates.min_restart_interval": {"90m"},
		"use.updates.quiet_hours": {"own"},
		"set.updates.quiet_hours": {" 18:00-24:00 ", "", "00:00-02:00"},
		// A value that no kind can read goes away as it came in.
		"use.updates.check_interval": {"own"}, "set.updates.check_interval": {"banana"},
	}
	got, err := editsOf(form, view, "alpha")
	require.NoError(t, err)
	assert.Empty(t, got.Edits)
}

// More entries of a list than dzo takes is an error of the form, before anything is sent.
func TestEditsOfRefusesTooManyEntries(t *testing.T) {
	view := api.ConfigView{Settings: settingsOfPage(nil, nil, "dzo")}
	form := url.Values{"settings": {stateOf(view)}, "use.restarts.schedule": {"own"}}
	for i := range 49 {
		form.Add("set.restarts.schedule", fmt.Sprintf("%02d:00", i))
	}
	_, err := editsOf(form, view, "alpha")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "48")
}

// Quiet hours that are switched off and on again give the file back, byte for byte.
func TestQuietHoursOffAndOnAgain(t *testing.T) {
	file := []byte("name: alpha\nupdates:\n  policy: auto\n  quiet_hours: [\"18:00-24:00\", \"00:00-02:00\"]\n")
	now := map[string][]byte{"instances/alpha/instance.yaml": file}
	read := func(path string) ([]byte, error) {
		b, ok := now[path]
		if !ok {
			return nil, fs.ErrNotExist
		}
		return b, nil
	}
	quiet := []configedit.Edit{{Instance: "alpha", Action: configedit.QuietOff, Setting: "updates.quiet_hours"}}

	out, err := configedit.ApplyAll(read, quiet)
	require.NoError(t, err)
	require.Contains(t, string(out["instances/alpha/instance.yaml"]), "#quiet_hours:")
	now["instances/alpha/instance.yaml"] = out["instances/alpha/instance.yaml"]

	quiet[0].Action = configedit.QuietOn
	out, err = configedit.ApplyAll(read, quiet)
	require.NoError(t, err)
	assert.Equal(t, string(file), string(out["instances/alpha/instance.yaml"]))
}

// A value that the page cannot read is a fault at its field: the dialog says what is wrong,
// and the page marks the field, so that the person finds it after the dialog.
func TestAReviewAtASettingThatCannotBeRead(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{view: timePage(map[string]string{"updates.min_restart_interval": `"1h"`}, nil)})
	code, body := e.post("/b/main/i/alpha/settings/review", url.Values{
		"commit":                           {"9f2c41d"},
		"settings":                         {stateOf(p.view)},
		"use.updates.min_restart_interval": {"own"},
		"set.updates.min_restart_interval": {"banana"},
	}, nil)
	require.Equal(t, 200, code, body)
	text := strip(body)

	assert.Contains(t, text, "The change cannot be saved")
	assert.Contains(t, text, "banana")
	assert.Contains(t, body, `data-field="updates.min_restart_interval"`, "the dialog names the field")
	assert.Contains(t, text, "Go to Time between two restarts", "the way from the dialog to the field")
	// No Save: nothing was lost, and nothing will be sent.
	assert.NotContains(t, text, "Saving. This takes as long as the downloads.")
	// What the API was asked for is nothing: the form was refused before that.
	previews, _ := p.asked()
	assert.Empty(t, previews)
}

// A setting that changed in git says that the file changed, not the list.
func TestAConflictAtASetting(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{view: timePage(nil, nil)})
	p.with(func(p *papers) {
		p.previewErr = &api.EditError{Status: http.StatusConflict, Text: "the file changed in the meantime",
			Conflicts: []savejob.Conflict{{
				Edit:   configedit.Edit{Instance: "alpha", Action: configedit.Set, Setting: "updates.policy"},
				By:     site.Commit{Author: "Rita", Subject: "winter", Time: time.Date(2026, 12, 24, 17, 40, 0, 0, time.UTC)},
				Theirs: []configedit.DiffLine{{Op: "+", Text: "  policy: notify"}},
				Yours:  []configedit.DiffLine{{Op: "+", Text: "  policy: manual"}},
			}}}
	})
	code, body := e.post("/b/main/i/alpha/settings/review", url.Values{
		"commit": {"9f2c41d"}, "settings": {stateOf(p.view)},
		"use.updates.policy": {"own"}, "set.updates.policy": {"manual"},
	}, nil)
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "Rita changed this file")
	assert.NotContains(t, text, "changed this list")
}

// A save of the times says nothing about a next start: the times count as the file says.
func TestTheSaveOfASettingSaysNothingAboutTheNextStart(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	view := timePage(nil, nil)
	view.Mods = modsOf()
	p := e.settings(&papers{view: view})
	p.with(func(p *papers) {
		p.state = api.SaveState{Record: savejob.Record{ID: "s1", Phase: savejob.PhaseDone, Pushed: true,
			Ended: time.Now(), Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.policy"}}}}
	})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.NotContains(t, strip(body), "The new list counts from the next start",
		"a change of the times is no new list")

	// A save of the list does say it.
	p.with(func(p *papers) {
		p.state.Edits = []configedit.Edit{{Instance: "alpha", Action: configedit.ModOff, Mod: "2784067657"}}
	})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	assert.Contains(t, strip(body), "The new list counts from the next start")
}

// A save of the site defaults that is in git and not on the servers is on the dashboard too,
// with the page that holds it.
func TestTheDashboardSaysThatTheDefaultsAreNotOnTheServers(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{defaults: api.ConfigView{Commit: "9f2c41d", Editable: true,
		Behind:   []site.Commit{{Author: "Rita", Subject: "winter"}},
		Settings: settingsOfPage(nil, nil, "dzo")}})
	p.with(func(p *papers) {
		p.state = api.SaveState{Record: savejob.Record{ID: "s1", Phase: savejob.PhaseFailed, Pushed: true, Ended: time.Now(),
			Edits: []configedit.Edit{{Instance: "", Action: configedit.Set, Setting: "updates.policy"}}}}
	})
	// The dashboard asks for the notice of the configuration beside its table.
	_, body, _ := e.get("/b/main/config")
	text := strip(body)
	assert.Contains(t, text, "A save is in the repository, but the servers do not have it yet.")
	assert.Contains(t, body, `href="/b/main/settings"`)
}

// The review of the site defaults is about the servers that an own value of theirs cannot win
// against, and the API says which.
func TestTheReviewOfTheDefaultsNamesTheServers(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{defaults: api.ConfigView{Commit: "9f2c41d", Editable: true,
		Settings: settingsOfPage(nil, map[string]string{"updates.quiet_hours": `["18:00-24:00"]`}, "dzo")}})
	p.with(func(p *papers) {
		p.preview = api.Preview{Message: "site defaults: set quiet hours",
			Warnings: []api.Scoped{{Instance: "alpha", Text: "its own 0 does not count against the new default 30"}}}
	})
	code, body := e.post("/b/main/settings/review", url.Values{
		"commit": {"9f2c41d"}, "settings": {stateOf(p.defaults)},
		"use.updates.quiet_hours": {"own"}, "set.updates.quiet_hours": {"18:00-23:00"},
	}, nil)
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "alpha: its own 0 does not count against the new default 30")
	assert.Contains(t, text, "Review 1 change")

	previews, _ := p.asked()
	require.Len(t, previews, 1)
	assert.Empty(t, previews[0].Edits[0].Instance, "an edit of the site defaults has no server")
}

// The changes of a save that ended without a push come back on the page, also the times.
func TestTheChangesOfASaveAgainIncludeTheSettings(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{view: timePage(nil, nil)})
	p.with(func(p *papers) {
		p.state = api.SaveState{Record: savejob.Record{ID: "s1", Phase: savejob.PhaseFailed, Ended: time.Now(),
			Edits: []configedit.Edit{{Instance: "alpha", Action: configedit.Set, Setting: "updates.min_restart_interval",
				Value: json.RawMessage(`"2h30m"`)}}}}
	})
	_, body, _ := e.get("/b/main/i/alpha/settings?again=s1")
	assert.Contains(t, body, `name="set.updates.min_restart_interval" value="2h30m"`)
	assert.Contains(t, strip(body), "2h30m, own value")
}

// The countdown of a restart is one setting for a person: one label, one value, one Change
// and one way back to the default.
func TestTheCountdownIsOneSetting(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{
		"restarts.announce.minutes": `30`, "restarts.announce.lock": `10`, "restarts.announce.kick": `1`,
	}, nil)})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)

	block := wholeBlock(body, "restarts.announce.minutes")
	require.NotEmpty(t, block)
	assert.Contains(t, block, `class="setctl cdnums"`)
	for _, path := range []string{"restarts.announce.minutes", "restarts.announce.lock", "restarts.announce.kick"} {
		assert.Contains(t, block, `name="set.`+path+`"`, "the field of %s", path)
		assert.Contains(t, block, `name="use.`+path+`"`, "the way of %s", path)
	}
	// One change, one default for the whole line.
	assert.Equal(t, 1, strings.Count(block, `class="quiet setchange"`))
	assert.Equal(t, 1, strings.Count(block, `class="quiet setreset"`))
	// The value is one sentence for a person, not three numbers.
	assert.Contains(t, strip(block), "30 minutes, nobody can join from 10, players leave at 1, own value")
	assert.Contains(t, strip(block), "Players are told this many minutes before the restart. From Lock on nobody can join, and at Kick everybody has to leave.")
	// Beside the numbers their own short names stand: the name of the line is above them.
	for _, short := range []string{`>Countdown</span>`, `>Lock</span>`, `>Kick</span>`} {
		assert.Contains(t, block, short, "the short name of a number")
	}
	assert.Equal(t, 1, strings.Count(block, `>Countdown, scheduled restarts</span>`), "the name of the line, once")
	// The way back is the default of the whole line, not the default of one number.
	assert.Contains(t, block, `>Use the default</button>`)
}

// A dzo serve that does not send all three numbers is no panic: the line shows what it sends.
func TestTheCountdownWithoutTwoOfThree(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	view := timePage(nil, nil)
	kept := view.Settings[:0]
	for _, s := range view.Settings {
		if s.Field.Path != "restarts.announce.lock" && s.Field.Path != "restarts.announce.kick" &&
			s.Field.Path != "updates.restart_announce.lock" && s.Field.Path != "updates.restart_announce.kick" {
			kept = append(kept, s)
		}
	}
	view.Settings = kept
	e.settings(&papers{view: view})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	require.NotContains(t, body, "template error")
	block := wholeBlock(body, "restarts.announce.minutes")
	require.NotEmpty(t, block)
	assert.Contains(t, block, `name="set.restarts.announce.minutes"`)
	assert.NotContains(t, block, "restarts.announce.lock")
	assert.Contains(t, strip(body), "none, the default of dzo")
}

// What the page calls a setting.
func TestTheLabelsOfTheSettings(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(nil, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	for _, label := range []string{"Restarts at", "Countdown", "Quiet hours", "Time between two restarts",
		"Update restarts only at", "Longest wait", "Minute of the hour", "Wait for the scheduled restart",
		"Message, scheduled restarts", "Message, update restarts", "When an update comes"} {
		assert.Contains(t, text, label)
	}
	assert.NotContains(t, text, "Update restarts at night", "quiet hours can be at noon")
	assert.NotContains(t, text, "planned", "the schedule is the scheduled restart")
}

// What the page says that a setting does.
func TestTheSentencesOfTheSettings(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(nil, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	text := strip(body)
	// A restart has a countdown, and the sentence says so.
	assert.Contains(t, text, "The server restarts at these times, and installs the mod updates that wait.")
	// One sentence for the countdown of a restart and of an update.
	assert.Equal(t, 2, strings.Count(text, "Players are told this many minutes before the restart. From Lock on nobody can join, and at Kick everybody has to leave."))
	// What notify and manual do, as the code does it.
	assert.Contains(t, text, "dzo tells the people who watch the server, and installs the update at the next restart.")
	assert.Contains(t, text, "dzo only records the update; the next restart installs it.")
	// The minute of the restart counts only for a restart that dzo starts by itself.
	assert.Contains(t, text, "It counts only with auto.")
	// Yes and no are words for a person, true and false are not.
	const box = "updates.apply_with_scheduled_restart"
	e.settings(&papers{view: timePage(nil, map[string]string{box: `false`})})
	_, body, _ = e.get("/b/main/i/alpha/settings")
	assert.Contains(t, strip(wholeBlock(body, box)), "no, the default of dzo")
	assert.Contains(t, body, "Use the default (no)")
}

// A fault of the form names the setting first, so that a person knows which line it is about.
func TestAnErrorNamesTheSetting(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{view: timePage(nil, nil)})
	for _, tc := range []struct{ path, value, want string }{
		{"updates.max_delay", "banana", "Longest wait: "},
		{"updates.restart_announce.minutes", "x", "Countdown, update restarts: "},
	} {
		code, body := e.post("/b/main/i/alpha/settings/review", url.Values{
			"commit": {"9f2c41d"}, "settings": {stateOf(p.view)},
			"use." + tc.path: {"own"}, "set." + tc.path: {tc.value},
		}, nil)
		require.Equal(t, 200, code, body)
		assert.Contains(t, strip(body), tc.want)
	}
}

// A form whose value is the value of the page is no change: a review of it says so, and
// nothing is sent to the API.
func TestAReviewWithNothingToSave(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	p := e.settings(&papers{view: timePage(map[string]string{"updates.min_restart_interval": `"1h30m"`}, nil)})
	code, body := e.post("/b/main/i/alpha/settings/review", url.Values{
		"commit": {"9f2c41d"}, "settings": {stateOf(p.view)},
		"use.updates.min_restart_interval": {"own"}, "set.updates.min_restart_interval": {"90m"},
	}, nil)
	require.Equal(t, 200, code, body)
	text := strip(body)
	assert.Contains(t, text, "There is nothing to save: the page says the same as the repository.")
	assert.Contains(t, body, "data-dialog-close", "the way back to the page")
	assert.NotContains(t, text, "Saving. This takes as long as the downloads.")
	previews, _ := p.asked()
	assert.Empty(t, previews, "a review of no change asks the API nothing")
}

// A save that began on the page of the site defaults comes back there, also one that writes
// nothing of its own.
func TestThePageAfterASaveOnTheDefaults(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{defaults: api.ConfigView{Commit: "9f2c41d", Editable: true,
		Settings: settingsOfPage(nil, nil, "dzo")}})
	code, _, hdr := e.postAnswer("/b/main/config/save", url.Values{"from": {""}, "body": {`{"base":"9f2c41d","edits":[]}`}})
	require.Equal(t, http.StatusNoContent, code)
	assert.True(t, strings.HasPrefix(hdr.Get("HX-Redirect"), "/b/main/settings?saved="),
		"the page of the site defaults is where the person goes back to, not the dashboard")
}

// The changes of a save that ended without a push come back on the page of the first edit,
// also when that is the site defaults.
func TestThePageOfTheFirstEditOfASaveAgain(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	view := timePage(nil, nil)
	view.Mods = modsOf()
	p := e.settings(&papers{view: view})
	p.with(func(p *papers) {
		p.state = api.SaveState{Record: savejob.Record{ID: "s1", Phase: savejob.PhaseFailed, Ended: time.Now(),
			Edits: []configedit.Edit{{Instance: "", Action: configedit.Set, Setting: "updates.policy"}}}}
	})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	assert.Contains(t, body, `href="/b/main/settings?again=s1"`)
}

// A person who may not change the times sees the value, and no choice that does nothing.
func TestTheQuietHoursOfAPersonWhoCannotChangeThem(t *testing.T) {
	e := newEnv(t, api.RoleOperator)
	e.settings(&papers{view: api.ConfigView{Commit: "9f2c41d", Editable: true, Zone: "Europe/Berlin (CET)",
		Settings: settingsOfPage(nil, map[string]string{"updates.quiet_hours": `["18:00-24:00"]`}, "site")}})
	code, body, _ := e.get("/b/main/i/alpha/settings")
	require.Equal(t, 200, code, body)
	block := setIn(body, "updates.quiet_hours")
	require.NotEmpty(t, block)
	assert.NotContains(t, block, `type="radio"`)
	assert.Contains(t, strip(block), "18:00-24:00, from the site defaults")
	assert.Contains(t, strip(block), "An update that comes in this time installs at the next restart.")
}

// The clock of the host is below the heading that it is about.
func TestTheClockOfTheHostStandsBelowTheHeading(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(nil, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	heading := strings.Index(body, "<h2>Restarts and updates</h2>")
	clock := strings.Index(body, "Times are those of the host")
	require.Positive(t, heading)
	require.Positive(t, clock)
	assert.Less(t, heading, clock)
}

// Every field of a setting has a name, and every button says which setting it is about.
func TestTheNamesForScreenReaders(t *testing.T) {
	e := newEnv(t, api.RoleAdmin)
	e.settings(&papers{view: timePage(map[string]string{"updates.min_restart_interval": `"4h"`}, nil)})
	_, body, _ := e.get("/b/main/i/alpha/settings")
	// A label with an id, and the field points at it.
	assert.Contains(t, body, `id="l-updates.min_restart_interval"`)
	assert.Contains(t, body, `aria-labelledby="l-updates.min_restart_interval"`)
	assert.Contains(t, body, `aria-label="Countdown, scheduled restarts"`)
	// The two choices of a list have their own legend.
	assert.Contains(t, body, `<legend class="sr">When an update comes</legend>`)
	assert.Contains(t, body, `<legend class="sr">Quiet hours</legend>`)
	// The buttons name the setting that they change.
	assert.Contains(t, body, `aria-label="Change: Time between two restarts"`)
	assert.Contains(t, body, `aria-label="Use the default: Time between two restarts"`)
	// A box says what it is.
	assert.Contains(t, body, `aria-labelledby="l-updates.apply_with_scheduled_restart"`)
}
