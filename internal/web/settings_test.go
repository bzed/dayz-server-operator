// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package web

import (
	"context"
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
)

// papers answers the routes of the settings as a test says. Its answers are what a dzo serve with an editor
// gives; the pages reach it through the API of the fixture, as they do for a real one.
type papers struct {
	mu   sync.Mutex
	view api.ConfigView
	item api.WorkshopItem
	err  error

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
	return api.ConfigView{}, p.err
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
