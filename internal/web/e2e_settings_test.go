// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/bzed/dayz-server-operator/internal/api"
)

// settingsE2E opens the Settings tab of alpha with these mods behind it, once the script has the form.
func settingsE2E(t *testing.T, view api.ConfigView) (*env, *papers, *browser) {
	t.Helper()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	p := e.settings(&papers{view: view})
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(1200, 800), chromedp.Navigate(e.url(alpha+"/settings")), chromedp.WaitVisible(".setform", chromedp.ByQuery))
	require.Eventually(t, func() bool { return b.truth(`!!document.querySelector('.setform.live')`) }, 10*time.Second, 20*time.Millisecond, "the script has the form")
	return e, p, b
}

// order is the names of the mods of the list, from the top.
func (b *browser) order() []string {
	var out []string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`Array.prototype.map.call(document.querySelectorAll('.mods .mod .title'), function (t) { return t.textContent.trim(); })`, &out))
	return out
}

// places is the load-order number of every row, as the page shows it.
func (b *browser) places() []string {
	var out []string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`Array.prototype.map.call(document.querySelectorAll('.mods .mod .place'), function (t) { return t.textContent.trim(); })`, &out))
	return out
}

// fields is the value of the form field of every row: what the page would send.
func (b *browser) fields() []string {
	var out []string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`Array.prototype.map.call(document.querySelectorAll('.mods .mod input[name=mod]'), function (i) { return i.value; })`, &out))
	return out
}

// scrollX is how far the page is scrolled sideways: at a phone width it has to stay 0.
func (b *browser) scrollX() int {
	var x int
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`Math.round(window.scrollX)`, &x))
	return x
}

func (b *browser) barHidden() bool {
	return b.truth(`document.querySelector('.setbar').hidden`)
}

func (b *browser) wantOrder(t *testing.T, want []string, why string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Join(b.order(), ",") == strings.Join(want, ",") }, 10*time.Second, 20*time.Millisecond,
		"%s: the order is %v", why, b.order())
}

// A row is dragged by its grip, and a second drag puts it back: that is no change at all.
func TestE2ESettingsDragsARow(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	before := b.order()
	require.Equal(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix"}, before)

	b.drag(t, ".mods .mod:nth-child(1) .grip", [][2]float64{{0, 60}}, 20)
	require.Eventually(t, func() bool { return b.order()[1] == "More DayZ" }, 10*time.Second, 20*time.Millisecond, "the row followed the pointer: %v", b.order())
	assert.False(t, b.barHidden(), "the bar names the change")
	assert.Contains(t, b.textOf(".setcount"), "change")

	b.drag(t, ".mods .mod:nth-child(2) .grip", [][2]float64{{0, -60}}, 20)
	b.wantOrder(t, before, "the same order again")
	require.Eventually(t, func() bool { return b.barHidden() }, 10*time.Second, 20*time.Millisecond, "a row that moved there and back is no change")
	assert.Equal(t, before, b.order())
	assert.Equal(t, []string{"0:1", "1:0", "2:1", "3:1"}, b.fields(), "the form has the places of the page")
}

// A drag ends where the pointer is released, also when that is above the list, and the list goes on working.
func TestE2ESettingsDragsBeyondTheList(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	b.drag(t, ".mods .mod:nth-child(3) .grip", [][2]float64{{0, -40}, {-30, -190}}, 10)
	b.wantOrder(t, []string{"LivoniaWinterOverhaul", "More DayZ", "Early Winter or Late Fall", "Spawner Bubaku 1.30 fix"}, "above the list is its top")
	require.Eventually(t, func() bool { return b.count(".mods .dragging") == 0 }, 10*time.Second, 20*time.Millisecond, "the drag is over")
	assert.True(t, b.truth(`document.querySelector('.mods .mod').style.transform === ''`))
	b.drag(t, ".mods .mod:nth-child(1) .grip", [][2]float64{{0, 40}, {30, 400}}, 10)
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "Spawner Bubaku 1.30 fix", "LivoniaWinterOverhaul"}, "below the list is its end")

	// Escape puts the row back.
	b.press(t, ".mods .mod:nth-child(4) .grip")
	b.moveBy(t, [][2]float64{{0, -100}}, 10)
	require.Eventually(t, func() bool { return b.order()[3] != "LivoniaWinterOverhaul" }, 10*time.Second, 20*time.Millisecond)
	b.key(t, kb.Escape)
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "Spawner Bubaku 1.30 fix", "LivoniaWinterOverhaul"}, "Escape")
	b.release(t)
}

// A hand that rests at the edge of the window goes on scrolling, so that a long list can be crossed in one drag.
func TestE2ESettingsDragScrolls(t *testing.T) {
	t.Parallel()
	view := api.ConfigView{Commit: "9f2c41d", Editable: true}
	for i := range 40 {
		view.Mods = append(view.Mods, api.ConfigEntry{Mod: strconv.Itoa(1000 + i), ID: uint64(1000 + i), Name: fmt.Sprintf("Mod %02d", i), On: true})
	}
	_, _, b := settingsE2E(t, view)
	b.press(t, ".mods .mod:nth-child(2) .grip")
	b.moveBy(t, [][2]float64{{0, 795 - b.pointer[1]}}, 10)
	require.Eventually(t, func() bool { return b.order()[39] == "Mod 01" }, 20*time.Second, 50*time.Millisecond, "the row reaches the end while the pointer rests")
	b.release(t)
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
}

// A session that is over leads to the login page. That is no answer about a mod.
func TestE2ESettingsLookupWithoutASession(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	b.run(t, chromedp.Evaluate(`window.fetch = function () {
		return Promise.resolve({ok: true, redirected: true, text: function () { return Promise.resolve('<h1>Log in to dzo</h1>'); }});
	}`, nil))
	b.lookUp(t, "3808737783")
	b.shows(t, "#add-err", "You are logged out.", "the dialog says what to do")
	assert.Empty(t, strings.TrimSpace(b.textOf("#addmod .found")))
}

// The buttons move a row without a pointer, and the focus stays where the hand left it.
func TestE2ESettingsMovesARowByKeyboard(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	require.True(t, b.truth(`document.querySelector('.mods .mod:nth-child(1) .up').disabled`), "the first row cannot go up")

	b.run(t, chromedp.Focus(".mods .mod:nth-child(1) .down", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.wantOrder(t, []string{"Early Winter or Late Fall", "More DayZ", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix"}, "one Enter")
	b.focusOn(t, `.mods .mod:nth-child(2) .down`, "the focus stays on the button that moved the row")

	// Down to the end: there the button is disabled, and the focus goes to the other one.
	b.key(t, kb.Enter)
	b.key(t, kb.Enter)
	b.wantOrder(t, []string{"Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix", "More DayZ"}, "three Enters")
	require.True(t, b.truth(`document.querySelector('.mods .mod:nth-child(4) .down').disabled`))
	b.focusOn(t, `.mods .mod:nth-child(4) .up`, "the other button has the focus when this one is disabled")
	// One move takes the row from the top to the bottom, as configedit counts it.
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))

	// Back up with the same keys, and the form has the places of the page again.
	b.key(t, kb.Enter)
	b.key(t, kb.Enter)
	b.key(t, kb.Enter)
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix"}, "the same order again")
	require.Eventually(t, func() bool { return b.barHidden() }, 10*time.Second, 20*time.Millisecond, "rows that moved and came back are no change")
	assert.Equal(t, []string{"0:1", "1:0", "2:1", "3:1"}, b.fields())
}

// A switch that is flipped writes the state of the row into the form, and the places count again.
func TestE2ESettingsSwitchesARow(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	b.click(t, ".mods .mod:nth-child(1) input[role=switch]")
	require.Eventually(t, func() bool { return b.fields()[0] == "0:0" }, 10*time.Second, 20*time.Millisecond, "the form says that the mod is off")
	assert.Contains(t, b.textOf(".mods .mod:nth-child(1)"), "Off")
	assert.Equal(t, "2 on, 2 off", b.textOf(".modcount"), "the heading counts along")
	assert.Equal(t, []string{"", "", "1", "2"}, b.places(), "only the mods that are on have a place")
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))

	// A mod that is off comes back with a place of its own, where it stands in the list.
	b.click(t, ".mods .mod:nth-child(2) input[role=switch]")
	require.Eventually(t, func() bool { return b.fields()[1] == "1:1" }, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, []string{"", "1", "2", "3"}, b.places(), "the mod that came back has the place of its row")
	assert.Equal(t, "2 changes, not saved", b.textOf(".setcount"))

	b.click(t, ".mods .mod:nth-child(1) input[role=switch]")
	b.click(t, ".mods .mod:nth-child(2) input[role=switch]")
	require.Eventually(t, func() bool { return b.barHidden() }, 10*time.Second, 20*time.Millisecond, "both are as the page has them again")
	assert.Equal(t, []string{"1", "", "2", "3"}, b.places())
}

// Removing a row keeps its place, and Undo gives the row back as it was.
func TestE2ESettingsRemovesARowAndUndoesIt(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	b.click(t, ".mods .mod:nth-child(2) .rm")
	require.Eventually(t, func() bool {
		return strings.Contains(b.textOf(".mods .mod:nth-child(2)"), "Early Winter or Late Fall will be removed")
	}, 10*time.Second, 20*time.Millisecond)
	b.focusOn(t, `.mods .mod:nth-child(2) .gone button`, "Undo has the focus")
	assert.False(t, b.barHidden())
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
	assert.Equal(t, []string{"1", "", "2", "3"}, b.places(), "a row that goes does not count")
	assert.Equal(t, "3 on", b.textOf(".modcount"))

	b.key(t, kb.Enter)
	b.focusOn(t, `.mods .mod:nth-child(2) .rm`, "the row is back, and its button has the focus")
	require.Eventually(t, func() bool { return b.barHidden() }, 10*time.Second, 20*time.Millisecond, "a row that is removed and undone is no change")
	assert.Equal(t, []string{"0:1", "1:0", "2:1", "3:1"}, b.fields())
	assert.Contains(t, b.textOf(".mods .mod:nth-child(2)"), "Early Winter or Late Fall")
}

// steamE2E answers the lookup of a workshop item as the fake editor, so that no network is needed.
func steamE2E(t *testing.T, p *papers, item api.WorkshopItem) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.item = item
}

func (b *browser) lookUp(t *testing.T, typed string) {
	t.Helper()
	b.click(t, "[data-dialog=addmod]")
	require.Eventually(t, func() bool { return b.truth(`!!document.querySelector('#addmod[open]')`) }, 10*time.Second, 20*time.Millisecond, "the dialog opens")
	b.focusOn(t, `#addmod input[name=q]`, "the field has the focus")
	b.run(t, chromedp.SendKeys(`#addmod input[name=q]`, typed, chromedp.ByQuery))
	b.key(t, kb.Enter)
}

// A mod is added by its ID and by a link, and a mod that the list has already goes to its row instead.
func TestE2ESettingsAddsAMod(t *testing.T) {
	t.Parallel()
	_, p, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	steamE2E(t, p, api.WorkshopItem{ID: 3808737783, Title: "HASHIMA AGG Halloween", Size: 1234567890,
		Updated: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), Listed: true})

	b.lookUp(t, "3808737783")
	b.shows(t, "#addmod .found", "HASHIMA AGG Halloween", "what Steam says about it")
	b.shows(t, "#addmod .found", "1.2 GB", "its size")
	b.shows(t, "#addmod .found", "updated 3 December 2026", "when it was updated")
	b.click(t, "#addmod .found [data-add] button")
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix", "HASHIMA AGG Halloween"}, "the new row is behind the last one that is on")
	require.False(t, b.truth(`!!document.querySelector('#addmod[open]')`), "the dialog is closed")
	b.focusOn(t, `.mods .mod:nth-child(5) input[role=switch]`, "the new row has the focus on its switch")
	// The form carries the mod that is added, and not the server of anybody.
	var added map[string]any
	require.NoError(t, json.Unmarshal([]byte(b.fields()[4]), &added))
	assert.Equal(t, "3808737783", added["mod"])
	assert.Equal(t, "HASHIMA AGG Halloween", added["title"])
	assert.Equal(t, true, added["on"])
	assert.NotContains(t, added, "instance")
	assert.Contains(t, b.textOf(".mods .mod:nth-child(5)"), "new")
	assert.Equal(t, "3808737783", b.textOf(".mods .mod:nth-child(5) .wid"))
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))

	// A link with other parameters around the ID does the same.
	steamE2E(t, p, api.WorkshopItem{ID: 111111, Title: "Winter Deer Isle", Listed: true})
	b.lookUp(t, "https://steamcommunity.com/sharedfiles/filedetails/?id=111111&searchtext=winter")
	b.shows(t, "#addmod .found", "Winter Deer Isle", "the link was read")
	b.click(t, "#addmod .found [data-add] button")
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix", "HASHIMA AGG Halloween", "Winter Deer Isle"}, "the second one is behind the first")

	// A mod that is in the list already is shown there, with no second entry.
	b.lookUp(t, "2784067657")
	require.Eventually(t, func() bool { return !b.truth(`!!document.querySelector('#addmod[open]')`) }, 10*time.Second, 20*time.Millisecond, "the dialog closes without a request")
	b.shows(t, ".sr", "More DayZ is in the list already", "the status says so")
	b.focusOn(t, `.mods .mod:nth-child(1) input[role=switch]`, "the row of the mod has the focus")
	assert.Equal(t, 6, b.count(".mods .mod"))

	// What is no link and no ID is refused at the field, without a request.
	b.click(t, "[data-dialog=addmod]")
	b.run(t, chromedp.SendKeys(`#addmod input[name=q]`, "https://example.com/mod", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.shows(t, "#add-err", "That is no workshop link and no ID.", "the field refuses it")
	require.True(t, b.truth(`!!document.querySelector('#addmod[open]')`), "the dialog stays")
	require.Equal(t, "https://example.com/mod", b.valueOf("#addmod input[name=q]"), "the field keeps its text")
	require.Len(t, p.items, 2, "nothing was asked for a text that is no link and no ID")
}

// A server without a mod gets its first one from the same dialog, into a list that the page did not render yet.
func TestE2ESettingsAddsTheFirstMod(t *testing.T) {
	t.Parallel()
	_, p, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true})
	assert.Equal(t, 0, b.count(".mods .mod"))
	b.shows(t, "main", "No mods yet.", "the page says so")
	steamE2E(t, p, api.WorkshopItem{ID: 3808737783, Title: "HASHIMA AGG Halloween", Listed: true})
	b.lookUp(t, "3808737783")
	b.click(t, "#addmod .found [data-add] button")
	b.wantOrder(t, []string{"HASHIMA AGG Halloween"}, "the first row of the list")
	assert.Equal(t, 0, b.count(".empty"), "the page does not say that there are no mods any more")
	assert.Equal(t, []string{"1"}, b.places())
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
}

// A title comes from Steam, from anybody: it is text in the row of the page too.
func TestE2ESettingsKeepsATitleText(t *testing.T) {
	t.Parallel()
	_, p, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	steamE2E(t, p, api.WorkshopItem{ID: 424242, Title: `<img src=x onerror="alert(1)"> Fresh`, Listed: true})
	b.lookUp(t, "424242")
	b.shows(t, "#addmod .found", "Fresh", "the title of the item")
	b.click(t, "#addmod .found [data-add] button")
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix", `<img src=x onerror="alert(1)"> Fresh`}, "the row")
	assert.Equal(t, 0, b.count(".mods .mod img"), "no markup of a title reaches the page")
	assert.Equal(t, 0, b.count(".mods .mod b"), "also not in the name of a mod")
}

// An item that Steam does not list is added all the same, with the name that the person types.
func TestE2ESettingsAddsAnItemThatSteamDoesNotList(t *testing.T) {
	t.Parallel()
	_, p, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	steamE2E(t, p, api.WorkshopItem{ID: 555555, Listed: false})
	b.lookUp(t, "555555")
	b.shows(t, "#addmod .found", "Steam does not list this item.", "the warning")
	b.run(t, chromedp.SendKeys(`#addmod .found input[name=title]`, "My own winter map", chromedp.ByQuery))
	b.click(t, "#addmod .found [data-add] button")
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix", "My own winter map"}, "the name that was typed")
	var added map[string]any
	require.NoError(t, json.Unmarshal([]byte(b.fields()[4]), &added))
	assert.Equal(t, "My own winter map", added["title"])
}

// A mod of the repository is added from the dialog too, and it is a server mod.
func TestE2ESettingsAddsAModOfTheRepository(t *testing.T) {
	t.Parallel()
	view := api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf(), Locals: []string{"namalsk", "dzo-admin"}}
	_, _, b := settingsE2E(t, view)
	b.click(t, "[data-dialog=addmod]")
	b.pick(t, "#addmod select[name=local]", "namalsk")
	b.click(t, "#addmod .localadd button")
	b.wantOrder(t, []string{"More DayZ", "Early Winter or Late Fall", "LivoniaWinterOverhaul", "Spawner Bubaku 1.30 fix", "namalsk"}, "the row of the local mod")
	assert.Contains(t, b.textOf(".mods .mod:nth-child(5)"), "in the repository")
	assert.Contains(t, b.textOf(".mods .mod:nth-child(5)"), "server only")
	var added map[string]any
	require.NoError(t, json.Unmarshal([]byte(b.fields()[4]), &added))
	assert.Equal(t, "namalsk", added["mod"])
	assert.Equal(t, true, added["local"])
	assert.Equal(t, true, added["server"])
}

// Discard loads the page again without a question; leaving with changes asks one.
func TestE2ESettingsDiscardsAndAsks(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf()})
	b.click(t, ".mods .mod:nth-child(2) .rm")
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "there is a change")

	// Leaving the page asks first: stay.
	b.dialogs <- false
	b.run(t, chromedp.Evaluate(`location.assign('/')`, nil))
	require.Never(t, func() bool { return b.truth(`!location.pathname.endsWith('/settings')`) }, 1500*time.Millisecond, 50*time.Millisecond, "the page kept the person")
	require.False(t, b.barHidden(), "the change is still there")

	// Discard loads the page again, without the question.
	b.click(t, ".setbar .discard")
	require.Eventually(t, func() bool {
		return b.truth(`document.readyState === 'complete' && !!document.querySelector('.setform.live')`)
	}, 15*time.Second, 50*time.Millisecond, "the page is there again")
	require.Eventually(t, func() bool { return b.barHidden() }, 10*time.Second, 20*time.Millisecond, "nothing is changed")
	assert.Equal(t, []string{"0:1", "1:0", "2:1", "3:1"}, b.fields())
}

// At 375 px the rows keep two lines and nothing scrolls sideways.
func TestE2ESettingsOnAPhone(t *testing.T) {
	t.Parallel()
	view := api.ConfigView{Commit: "9f2c41d", Editable: true, Mods: modsOf(),
		Locals: []string{"namalsk"}}
	_, _, b := settingsE2E(t, view)
	b.run(t, chromedp.EmulateViewport(375, 800))
	require.Eventually(t, func() bool { return b.truth(`window.innerWidth === 375`) }, 10*time.Second, 20*time.Millisecond)
	b.run(t, chromedp.Evaluate(`document.querySelector('.mods .mod').scrollIntoView({block: 'center'})`, nil))
	require.Equal(t, 0, b.scrollX(), "nothing scrolls sideways")
	require.True(t, b.truth(`document.documentElement.scrollWidth <= document.documentElement.clientWidth`), "the page is as wide as the window")
	// The name is on the first line, the ID and the controls on the second.
	require.Eventually(t, func() bool {
		return b.truth(`(function(){
		var row = document.querySelector('.mods .mod'),
			name = row.querySelector('.mname').getBoundingClientRect(),
			cmds = row.querySelector('.cmds').getBoundingClientRect();
		return cmds.top >= name.bottom - 1 && row.getBoundingClientRect().height > 3 * 16;
	})()`)
	}, 10*time.Second, 20*time.Millisecond, "two lines per row")
	b.click(t, ".mods .mod:nth-child(1) .rm")
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "the bar is there on a phone too")
	require.Equal(t, 0, b.scrollX(), "the bar does not widen the page")
}
