// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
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

// quietSite is the site of a save whose server has quiet hours: the page switches them off and on
// again, and the file has to come back as it was.
func quietSite() map[string]string {
	files := make(map[string]string, len(saveSite))
	for name, content := range saveSite {
		files[name] = content
	}
	files["instances/alpha/instance.yaml"] = strings.Replace(files["instances/alpha/instance.yaml"],
		"network: host\n", "network: host\nupdates:\n  quiet_hours: [\"18:00-24:00\"]\n", 1)
	return files
}

// file is one file of the branch that the save pushed to.
func (s *saves) file(t *testing.T, path string) string {
	t.Helper()
	return s.remote.git(t, s.remote.bare, "show", "main:"+path)
}

// read is file for a condition that runs again and again: it does not fail the test itself.
func (s *saves) read(t *testing.T, path string) func() (string, bool) {
	t.Helper()
	return func() (string, bool) {
		cmd := exec.CommandContext(t.Context(), "git", "show", "main:"+path)
		cmd.Dir, cmd.Env = s.remote.bare, s.remote.env
		out, err := cmd.Output()
		return string(out), err == nil
	}
}

// radioOf clicks the radio of the quiet hours with this value.
func (b *browser) radioOf(t *testing.T, value string) {
	t.Helper()
	b.run(t, chromedp.Focus(`input[type=radio][name="use.updates.quiet_hours"][value="`+value+`"]`, chromedp.ByQuery))
	b.key(t, " ")
}

// "No quiet hours" and "the ranges of the site defaults" are two choices, and switching the line off
// and on again gives the file back as it was.
func TestE2ESettingsSwitchesQuietHoursOffAndOn(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")
	before := s.file(t, "instances/alpha/instance.yaml")
	require.Contains(t, before, `quiet_hours: ["18:00-24:00"]`)

	// A file with quiet hours of its own: the page says so. The site defaults are a choice only
	// when they have quiet hours: without them it would be "No quiet hours" twice.
	b.shows(t, `[data-path="updates.quiet_hours"] .setval`, "18:00-24:00, own value", "the value of the file")
	assert.Equal(t, 0, b.count(`[data-path="updates.quiet_hours"] input[value="default"]`), "no choice for no defaults")

	s.saver.steps.let() // a save of the times downloads nothing
	b.radioOf(t, "off")
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "a change waits")
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))

	// The review says which line goes, and the save writes it.
	s.review(t, b)
	b.shows(t, "#review", "#quiet_hours", "the line that goes off")
	b.run(t, chromedp.Focus(`#review textarea[name=message]`, chromedp.ByQuery))
	b.key(t, "No updates at night")
	b.key(t, kb.Tab)
	b.focusOn(t, `#review:modal button[type=submit]`, "the focus goes on to Save")
	b.key(t, kb.Enter)
	b.shows(t, "#savestate", "and the servers have it", "what came of the save")
	off := s.read(t, "instances/alpha/instance.yaml")
	require.Eventually(t, func() bool {
		text, ok := off()
		return ok && strings.Contains(text, `  #quiet_hours: ["18:00-24:00"]`)
	}, 20*time.Second, 100*time.Millisecond, "the line of the file is switched off, not gone")

	// The page of that file offers the ranges back, and takes them in again.
	b.run(t, chromedp.Navigate(s.env.url(alpha+"/settings")))
	require.Eventually(t, func() bool {
		return b.truth(`document.readyState === 'complete' && !!document.querySelector('.setform.live')`)
	}, 20*time.Second, 50*time.Millisecond, "the script has the form")
	b.shows(t, ".setswitched", "Switched off: 18:00-24:00", "the line that is off")
	assert.Equal(t, 0, b.count(`[data-path="updates.quiet_hours"][data-use="own"]`), "the file has no ranges of its own")

	s.saver.steps.let()
	b.click(t, ".setswitched .setswitchon")
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "a change waits")
	assert.Equal(t, "18:00-24:00", b.valueOf(`[data-path="updates.quiet_hours"] input[name="set.updates.quiet_hours"]`),
		"the ranges come back into the field")

	s.review(t, b)
	b.shows(t, "#review", "quiet hours on", "the change that the review says")
	b.run(t, chromedp.Focus(`#review textarea[name=message]`, chromedp.ByQuery))
	b.key(t, "Updates at night again")
	b.key(t, kb.Tab)
	b.focusOn(t, `#review:modal button[type=submit]`, "the focus goes on to Save")
	b.key(t, kb.Enter)
	now := s.read(t, "instances/alpha/instance.yaml")
	require.Eventually(t, func() bool {
		text, ok := now()
		return ok && text == before
	}, 20*time.Second, 100*time.Millisecond, "the file is as it was")
}

// A time that dzo cannot read is a fault at its field: the review says it, and the page marks the field,
// so that the person finds it after the dialog.
func TestE2ESettingsABadTimeAtItsField(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")

	b.click(t, `[data-path="restarts.schedule"] .setchange`)
	require.Eventually(t, func() bool {
		return b.count(`[data-path="restarts.schedule"] input[name="set.restarts.schedule"]`) == 1
	},
		10*time.Second, 20*time.Millisecond, "the field of the schedule is there")
	b.run(t, chromedp.SendKeys(`[data-path="restarts.schedule"] input[name="set.restarts.schedule"]`, "26:00", chromedp.ByQuery))
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "a change waits")

	s.review(t, b)
	b.shows(t, "#review", "26:00", "the time that the review refuses")
	b.shows(t, "#review", "The change cannot be saved", "the title of the dialog")
	assert.Equal(t, 0, b.count("#review button[type=submit]"), "a fault of the form offers no Save")

	// The dialog closes, and the focus is at the field that the fault is about.
	b.key(t, kb.Escape)
	b.focusOn(t, `[data-path="restarts.schedule"] input[name="set.restarts.schedule"]`, "the focus is at the field")
	assert.Equal(t, "true", b.attr(`[data-path="restarts.schedule"] input[name="set.restarts.schedule"]`, "aria-invalid"))
	require.True(t, b.truth(`!document.querySelector('[data-path="restarts.schedule"] .seterr').hidden`),
		"the fault stands under the field")
	assert.False(t, b.barHidden(), "the change stays on the page")
}

// A list of times is written by keyboard alone: Change, type, one more, type, and take one away again.
func TestE2ESettingsWritesATimeByKeyboard(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")
	const block = `[data-path="restarts.schedule"]`

	b.run(t, chromedp.Focus(block+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, block+" input[name=\"set.restarts.schedule\"]", "the field of the new value has the focus")
	b.key(t, "03:00")

	b.run(t, chromedp.Focus(block+" .setadd", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, block+" .setone:nth-child(2) input", "the second field has the focus")
	b.key(t, "06:00")
	assert.Equal(t, 2, b.count(block+" .setone"), "two entries")

	// The bin takes one away, and the focus goes to the entry that follows it.
	b.run(t, chromedp.Focus(block+" .setone:nth-child(1) .setrm", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, block+" input[name=\"set.restarts.schedule\"]", "the entry that is left has the focus")
	assert.Equal(t, "06:00", b.valueOf(block+" input[name=\"set.restarts.schedule\"]"))
	assert.Equal(t, 1, b.count(block+" .setone"), "one entry is left")
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
}

// At 375 px a setting keeps its label above the value, and nothing scrolls sideways.
func TestE2ESettingsTimesOnAPhone(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")
	b.run(t, chromedp.EmulateViewport(375, 800))
	require.Eventually(t, func() bool { return b.truth(`window.innerWidth === 375`) }, 10*time.Second, 20*time.Millisecond)
	b.run(t, chromedp.Evaluate(`document.querySelector('[data-path="updates.quiet_hours"]').scrollIntoView({block: 'center'})`, nil))
	require.Equal(t, 0, b.scrollX(), "nothing scrolls sideways")
	require.True(t, b.truth(`document.documentElement.scrollWidth <= document.documentElement.clientWidth`),
		"the page is as wide as the window")
	require.Eventually(t, func() bool {
		return b.truth(`(function(){
			var block = document.querySelector('[data-path="updates.quiet_hours"]'),
				label = block.querySelector('.setlabel').getBoundingClientRect(),
				body = block.querySelector('.setbody').getBoundingClientRect();
			return body.top >= label.bottom - 1;
		})()`)
	}, 10*time.Second, 20*time.Millisecond, "the label stands above the value")
	b.click(t, `[data-path="updates.quiet_hours"] input[value="off"]`)
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "the bar is there")
	require.Equal(t, 0, b.scrollX(), "the field of the ranges does not widen the page")
}

// The changes of a save of the times that failed come back on the page, and count as changes
// again: a save of a time and of "No quiet hours" is not lost.
func TestE2ESettingsOpensTheChangesOfAFailedSave(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	s.saver.steps.let() // nothing waits
	s.saver.steps.checkErr = errors.New("the render of alpha failed")
	b := s.settingsReady(t, alpha+"/settings")

	// One time of the server, and the quiet hours switched off.
	const block = `[data-path="restarts.schedule"]`
	b.run(t, chromedp.Focus(block+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.key(t, "06:00")
	b.radioOf(t, "off")
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "the changes wait")
	assert.Equal(t, "2 changes, not saved", b.textOf(".setcount"))

	s.review(t, b)
	b.run(t, chromedp.Focus("#review button[type=submit]", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.shows(t, "#savestate", "The save failed. Nothing was changed.", "what came of it")

	// The changes of the save come back, and the page counts them again.
	b.click(t, afterBox+" a[href*='again=']")
	require.Eventually(t, func() bool { return b.truth(`location.search.indexOf("again=") >= 0`) },
		10*time.Second, 20*time.Millisecond, "the page that holds the changes")
	require.Eventually(t, func() bool {
		return b.truth(`document.readyState === 'complete' && !!document.querySelector('.setform.live')`)
	}, 20*time.Second, 50*time.Millisecond, "the script has the form")
	require.Eventually(t, func() bool { return !b.barHidden() }, 15*time.Second, 50*time.Millisecond,
		"the changes are on the page again")
	assert.Equal(t, "2 changes, not saved", b.textOf(".setcount"))
	assert.Equal(t, "off", b.valueOf(`input[type=radio][name="use.updates.quiet_hours"]:checked`), "the choice of the save")
	assert.Equal(t, 1, b.count(block+" .setone"), "the entry of the save")

	// The review holds exactly these two changes.
	s.review(t, b)
	assert.Contains(t, b.textOf("#review"), "Review 2 changes", "both changes of the save")
	assert.Contains(t, b.textOf("#review"), "06:00")
}

// A countdown is one setting: one Change shows its three numbers, and a number that a person
// types is a change of that number only.
func TestE2ESettingsEditsTheCountdownAtOnce(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")
	const block = `[data-path="restarts.announce.minutes"]`

	assert.Equal(t, 1, b.count(block+" .setchange"), "one Change for the whole countdown")
	assert.Equal(t, 0, b.count(block+" .setctl[style*='display: block']"), "the numbers are closed")
	b.run(t, chromedp.Focus(block+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, block+` input[name="set.restarts.announce.minutes"]`, "the first number has the focus")
	assert.Equal(t, 3, b.count(block+" input[type=number]"), "three numbers")
	assert.True(t, b.truth(`(function(){
	  var t = Array.prototype.map.call(document.querySelectorAll('`+block+` input[type=number]'), function (i) {
	    return Math.round(i.getBoundingClientRect().top); });
	  return t.length === 3 && t[0] === t[1] && t[1] === t[2];
	})()`), "the three numbers stand in one row")

	b.key(t, "30")
	require.Eventually(t, func() bool { return !b.barHidden() }, 10*time.Second, 20*time.Millisecond, "a change waits")
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"), "the countdown counts once")

	// The review sends the one number, not three.
	s.review(t, b)
	assert.Contains(t, b.textOf("#review"), "Review 1 change")
	assert.Contains(t, b.textOf("#review"), "announce:")
}

// A value that was refused is marked at its field, and the mark goes with the next answer or
// with the next letter that the person types.
func TestE2ESettingsForgetsAMark(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")
	const block = `[data-path="updates.min_restart_interval"]`

	b.run(t, chromedp.Focus(block+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.key(t, "banana")
	s.review(t, b)
	b.shows(t, "#review", "is not a duration", "what is wrong with the value")
	b.click(t, "#review [data-goto-field]")
	require.Eventually(t, func() bool {
		return b.truth(`document.querySelector('[data-path="updates.min_restart_interval"] input[name="set.updates.min_restart_interval"]').getAttribute('aria-invalid') === 'true'`)
	}, 10*time.Second, 20*time.Millisecond, "the field of the refused value is marked")

	// A letter that the person types takes the mark away: the value is being corrected.
	b.run(t, chromedp.Focus(block+` input[name="set.updates.min_restart_interval"]`, chromedp.ByQuery),
		chromedp.Evaluate(`document.activeElement.select()`, nil))
	b.key(t, "1h")
	require.Eventually(t, func() bool {
		return b.truth(`!document.querySelector('[data-path="updates.min_restart_interval"] input[name="set.updates.min_restart_interval"]').hasAttribute('aria-invalid')`)
	}, 10*time.Second, 20*time.Millisecond, "the mark is gone with the correction")

	// A good review with Back leaves no mark and no error for the next one.
	s.review(t, b)
	b.shows(t, "#review", "Review 1 change", "a change that can be saved")
	b.key(t, kb.Escape)
	require.Eventually(t, func() bool { return b.truth(`!document.querySelector('#review').open`) },
		10*time.Second, 20*time.Millisecond, "the dialog is closed")
	assert.True(t, b.truth(`!document.querySelector('.setprob') &&
		!document.querySelector('[data-path="updates.min_restart_interval"] input[aria-invalid]')`),
		"no mark and no error of an answer before")
}

// The text of the value stands only while the fields are away: with a value of its own the page
// shows the fields, and the way back to the default says that it is one.
func TestE2ESettingsHidesTheValueThatItShows(t *testing.T) {
	t.Parallel()
	s := newSavesAt(t, quietSite())
	b := s.settingsReady(t, alpha+"/settings")
	const block = `[data-path="updates.min_restart_interval"]`

	// The value of the default as text, the fields away, no way back to a default that counts.
	assert.True(t, b.truth(shownAt(block, ".setval")), "the text of the value")
	was := strings.TrimSpace(b.textOf(block + " .setval"))
	require.NotEmpty(t, was, "the text of the value says something")
	assert.False(t, b.truth(shownAt(block, ".setreset")), "no way back without a value of its own")
	assert.False(t, b.truth(`document.querySelector('`+block+`').hasAttribute('data-open')`), "the fields are away")

	// A value of its own: the fields stand there, the text of the value is away, and the way back
	// to the default says that it is one.
	b.run(t, chromedp.Focus(block+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.key(t, "1h")
	require.Eventually(t, func() bool {
		return b.truth(`document.querySelector('` + block + `').hasAttribute('data-open')`)
	}, 10*time.Second, 20*time.Millisecond, "the fields of the value of its own")
	assert.False(t, b.truth(shownAt(block, ".setval")), "no text of the value beside the fields")
	assert.True(t, b.truth(shownAt(block, ".setreset")), "the way back to the default")

	// Back at the default, the text of the value stands there instead.
	b.run(t, chromedp.Focus(block+" .setreset", chromedp.ByQuery))
	b.key(t, kb.Enter)
	require.Eventually(t, func() bool {
		return b.truth(shownAt(block, ".setval")) && !b.truth(`document.querySelector('`+block+`').hasAttribute('data-open')`)
	}, 10*time.Second, 20*time.Millisecond, "the value of the default as text")
	assert.Equal(t, was, strings.TrimSpace(b.textOf(block+" .setval")), "the text of the value, as it stood")
	assert.True(t, b.barHidden(), "the value that the page showed is back")
}

// The ranges of the quiet hours stand while they are the value of the server; the way back to
// the defaults of the site takes them away again, and the page says which choice that is.
func TestE2ESettingsTakesTheQuietHoursBackToTheSiteDefaults(t *testing.T) {
	t.Parallel()
	files := quietSite()
	files["site.yaml"] += "defaults:\n  updates:\n    quiet_hours: [\"20:00-23:00\"]\n"
	s := newSavesAt(t, files)
	b := s.settingsReady(t, alpha+"/settings")
	const block = `[data-path="updates.quiet_hours"]`

	require.True(t, b.truth(`document.querySelector('`+block+`').hasAttribute('data-open')`),
		"a value of its own shows its fields")
	b.shows(t, block, "As the site defaults: 20:00-23:00", "the choice names them")
	assert.Equal(t, 0, b.count(block+" .setreset"), "the choice is the way back, and there is no second one")
	b.radioOf(t, "default")
	require.Eventually(t, func() bool {
		return b.truth(`!document.querySelector('` + block + `').hasAttribute('data-open')`)
	}, 10*time.Second, 20*time.Millisecond, "the ranges are away")
	assert.Equal(t, "default", b.valueOf(`input[type=radio][name="use.updates.quiet_hours"]:checked`),
		"the choice of the defaults of the site")
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"), "the way back is a change")

	// The review takes the line away, and the site defaults count again.
	s.review(t, b)
	assert.Contains(t, b.textOf("#review"), "Review 1 change")
	assert.Contains(t, b.textOf("#review"), "quiet_hours")
}

// shownAt is script that says whether the element of a setting is on the page and shown.
func shownAt(block, sel string) string {
	return `(function(){ var e = document.querySelector('` + block + ` ` + sel + `'); return !!(e && e.offsetParent); })()`
}

// The way back to the default says what counts then, and Change brings back what the person had. What the
// fields show is what the form sends.
func TestE2ESettingsTheWayBackSaysWhatCounts(t *testing.T) {
	t.Parallel()
	files := quietSite()
	files["instances/alpha/instance.yaml"] = strings.Replace(files["instances/alpha/instance.yaml"],
		"updates:\n", "updates:\n  check_interval: 4h\n", 1)
	s := newSavesAt(t, files)
	b := s.settingsReady(t, alpha+"/settings")

	// One value: the text of the line is the default, not the value that the file still has.
	const every = `[data-path="updates.check_interval"]`
	b.run(t, chromedp.Focus(every+" .setreset", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.shows(t, every+" .setval", "1h, the default of dzo", "what counts without the value of the server")
	b.focusOn(t, every+" .setchange", "the button that takes its place has the focus")
	b.key(t, kb.Enter)
	assert.Equal(t, "4h", b.valueOf(every+` input[type=text]`), "the value that the person had")
	assert.True(t, b.barHidden(), "it is the value of the file again")

	// A countdown: its numbers come back with their ways.
	const count = `[data-path="restarts.announce.minutes"]`
	const number = `input[name="set.restarts.announce.minutes"]`
	b.run(t, chromedp.Focus(count+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, number, "the first number")
	b.key(t, kb.Backspace)
	b.key(t, kb.Delete)
	b.key(t, "30")
	require.Equal(t, "30", b.valueOf(number))
	b.run(t, chromedp.Focus(count+" .setreset", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.shows(t, count+" .setval", "none, the default of dzo", "what counts without the numbers")
	assert.True(t, b.barHidden(), "nothing is changed")
	b.run(t, chromedp.Focus(count+" .setchange", chromedp.ByQuery))
	b.key(t, kb.Enter)
	b.focusOn(t, number, "the first number")
	assert.Equal(t, "30", b.valueOf(number), "the number that the person had")
	assert.Equal(t, "own", b.valueOf(`input[name="use.restarts.announce.minutes"]`), "and it is what the form sends")
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
}

// A server with a value of its own for every setting: the page that nobody touched has no change, whatever
// the kind of the field is.
func TestE2ESettingsAnUntouchedPageHasNoChange(t *testing.T) {
	t.Parallel()
	files := quietSite()
	files["instances/alpha/instance.yaml"] = strings.Replace(files["instances/alpha/instance.yaml"], "updates:\n",
		`restarts:
  schedule: ["06:00", "Mon,Thu 16:00"]
  announce: {minutes: 30, lock: 10, kick: 1, text: "Restart of the server"}
updates:
  policy: notify
  window: ["01:00-05:00"]
  min_restart_interval: 90m
  check_interval: 2h
  batch_delay: 20m
  max_delay: 12h
  restart_minute: 0
  apply_with_scheduled_restart: false
  restart_announce: {minutes: 20, lock: 5, kick: 1, text: "Mod update"}
`, 1)
	s := newSavesAt(t, files)
	b := s.settingsReady(t, alpha+"/settings")
	assert.True(t, b.barHidden(), "nobody touched the page, and it says %q", b.textOf(".setcount"))

	// A choice of the update rule counts, and the way back to it counts no more.
	pick := func(value string) {
		b.run(t, chromedp.Evaluate(`document.querySelector('input[name="set.updates.policy"][value=`+value+`]').click()`, nil))
	}
	pick("auto")
	assert.False(t, b.barHidden(), "another rule is a change")
	pick("notify")
	assert.True(t, b.barHidden(), "the rule of the file is none")

	// So does a box.
	const box = `[data-path="updates.apply_with_scheduled_restart"] input[type=checkbox]`
	b.run(t, chromedp.Evaluate(`document.querySelector('`+box+`').click()`, nil))
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
	b.run(t, chromedp.Evaluate(`document.querySelector('`+box+`').click()`, nil))
	assert.True(t, b.barHidden(), "the box is as the file says it")
}

// Neither does a page with values that dzo cannot read: a radio and a number field show nothing for them.
func TestE2ESettingsAnUnreadableValueIsNoChange(t *testing.T) {
	t.Parallel()
	_, _, b := settingsE2E(t, timePage(map[string]string{"updates.policy": `"sometimes"`, "updates.restart_minute": `"soon"`}, nil))
	assert.True(t, b.barHidden(), "nobody touched the page, and it says %q", b.textOf(".setcount"))
	b.run(t, chromedp.Evaluate(`document.querySelector('input[name="set.updates.policy"][value=notify]').click()`, nil))
	assert.Equal(t, "1 change, not saved", b.textOf(".setcount"))
}
