// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"strings"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// vehiclePanel is the action row of the fixture's OffroadHatchback.
const vehiclePanel = `tr.rowpanel`

// openVehiclePanel opens the Actions row under the OffroadHatchback (1.2.3.4) of the vehicle table.
func (b *browser) openVehiclePanel(t *testing.T, e *env) {
	t.Helper()
	const btn = `button[hx-get$="/vehicles/1.2.3.4/panel"]`
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelector(`+jsString(btn)+`) !== null`, nil))
	b.clickUntil(t, btn, func() bool { return b.count(vehiclePanel) == 1 })
	require.Equal(t, 1, b.count(vehiclePanel+` button[hx-post$="/vehicles/1.2.3.4/flip"]`), "the panel is the OffroadHatchback's")
}

func TestE2EVehicleRepairAndFlipSendTheCommands(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	defer e.answerCommands(true, "done")()
	b := newBrowser(t)
	b.openVehiclePanel(t, e)

	b.clickUntil(t, vehiclePanel+` button[hx-post$="/repair"][hx-vals*="fluids"]`, func() bool { return e.commandsOf(admin.KindVehicleRepair) == 1 })
	b.clickUntil(t, vehiclePanel+` button[hx-post$="/flip"]`, func() bool { return e.commandsOf(admin.KindVehicleFlip) == 1 })
	require.Eventually(t, func() bool { return b.textOf("#panel-flash") != "" }, 10*time.Second, 50*time.Millisecond, "the result shows in the panel")

	var repair, flip admin.Command
	for _, c := range e.commands() {
		switch c.Kind {
		case admin.KindVehicleRepair:
			repair = c
		case admin.KindVehicleFlip:
			flip = c
		}
	}
	require.Equal(t, "1.2.3.4", repair.Vehicle)
	require.Equal(t, "fluids", repair.Scope, "the Refuel button repairs the fluids only")
	require.Equal(t, "1.2.3.4", flip.Vehicle)
}

func TestE2EVehicleDeleteAsksForConfirmation(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	defer e.answerCommands(true, "deleted")()
	b := newBrowser(t)
	b.openVehiclePanel(t, e)
	del := vehiclePanel + ` button[hx-post$="/delete"]`
	answered := func() bool { return len(b.dialogs) == 0 }

	b.dialogs <- false
	b.clickUntil(t, del, answered)
	require.Never(t, func() bool { return e.commandsOf(admin.KindVehicleDelete) > 0 }, 300*time.Millisecond, 20*time.Millisecond, "dismissing the confirmation deletes nothing")

	b.dialogs <- true
	b.clickUntil(t, del, answered)
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindVehicleDelete) == 1 }, 10*time.Second, 50*time.Millisecond)
}

// A vehicle with a player inside cannot be deleted (DayZ 1.30 crashes the server after it, DZG-3111): its
// Delete button is disabled and the panel says why.
func TestE2EVehicleWithCrewCannotBeDeleted(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Occupants: []string{"7656"}}}})
	b := newBrowser(t)
	b.openVehiclePanel(t, e)
	require.Zero(t, b.count(vehiclePanel+` button[hx-post$="/delete"]`), "no Delete button that posts")
	require.True(t, b.disabled(vehiclePanel+` button.danger`), "the Delete button is disabled")
	require.Contains(t, b.textOf(vehiclePanel+` strong.warn`), "1 player inside")
}

// A vehicle under the map is listed in the warning above the vehicle table. Its Flip upright button asks
// first: only the accepted dialog sends the command, and the result shows on the page.
func TestE2EUndergroundVehicleWarningFlips(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback"},
		{ID: "u1.2.3.4", Kind: "car", Type: "jmc_atv_Red", Underground: true, X: 3400, Z: 5600}}})
	defer e.answerCommands(true, "done")()
	b := newBrowser(t)

	const btn = `#underground button[hx-post$="/vehicles/u1.2.3.4/flip"]`
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelector(`+jsString(btn)+`) !== null`, nil))
	require.Contains(t, b.textOf("#underground"), "jmc_atv_Red", "the warning names the vehicle")

	// Dismissing the confirmation lifts nothing.
	b.dialogs <- false
	b.clickUntil(t, btn, func() bool { return len(b.dialogs) == 0 })
	require.Never(t, func() bool { return e.commandsOf(admin.KindVehicleFlip) > 0 }, 300*time.Millisecond, 20*time.Millisecond,
		"dismissing the confirmation flips nothing")

	b.dialogs <- true
	b.clickUntil(t, btn, func() bool { return len(b.dialogs) == 0 })
	require.Eventually(t, func() bool { return e.commandsOf(admin.KindVehicleFlip) == 1 }, 10*time.Second, 50*time.Millisecond)
	cmds := e.commands()
	require.Len(t, cmds, 1, "one command: %+v", cmds)
	require.Equal(t, admin.KindVehicleFlip, cmds[0].Kind)
	require.Equal(t, "u1.2.3.4", cmds[0].Vehicle)
	require.Eventually(t, func() bool { return b.textOf("#flash") != "" }, 10*time.Second, 50*time.Millisecond, "the result shows on the page")
}

// armOpen reports whether the details element of the arm at sel is open.
func (b *browser) armOpen(sel string) bool {
	var open bool
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(document.querySelector(`+jsString(sel)+`)||{}).open === true`, &open))
	return open
}

// noCommandOf checks for a short time that no command of a kind went to the mod: the arm step must not send
// anything before its danger button.
func noCommandOf(t *testing.T, e *env, kind string) {
	t.Helper()
	require.Never(t, func() bool { return e.commandsOf(kind) > 0 }, 300*time.Millisecond, 20*time.Millisecond,
		"the arm step sends a %s command before its danger button", kind)
}

// The unlock of a locked vehicle is not one click: "Unlock…" opens a box that names the owner and the
// consequence, and only "Unlock now" sends the command. "Keep locked" closes the box and sends nothing.
func TestE2EVehicleUnlockNeedsTheArmStep(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Owner: "Bob", Locked: admin.Flag(true), Keyed: admin.Flag(true)}}})
	defer e.answerCommands(true, "done")()
	b := newBrowser(t)
	b.openVehiclePanel(t, e)
	arm := vehiclePanel + ` details.arm:not(.final)`

	// "Unlock…" opens the box; the open box names the owner, and no command goes out.
	b.clickUntil(t, arm+` summary`, func() bool { return b.armOpen(arm) })
	require.Contains(t, b.textOf(arm), "Bob", "the open box names the owner")
	noCommandOf(t, e, admin.KindVehicleUnlock)

	// "Keep locked" closes the box; still no command.
	b.clickUntil(t, arm+` button[data-disarm]`, func() bool { return !b.armOpen(arm) })
	noCommandOf(t, e, admin.KindVehicleUnlock)

	// Opening it again and clicking "Unlock now" sends exactly one command, for this vehicle.
	b.clickUntil(t, arm+` summary`, func() bool { return b.armOpen(arm) })
	b.clickUntil(t, arm+` button[hx-post$="/unlock"]`, func() bool { return e.commandsOf(admin.KindVehicleUnlock) == 1 })
	require.Eventually(t, func() bool { return b.textOf("#panel-flash") != "" }, 10*time.Second, 50*time.Millisecond, "the result shows in the panel")
	var unlocks []admin.Command
	for _, c := range e.commands() {
		if c.Kind == admin.KindVehicleUnlock {
			unlocks = append(unlocks, c)
		}
	}
	require.Len(t, unlocks, 1, "exactly one unlock command: %+v", e.commands())
	require.Equal(t, "1.2.3.4", unlocks[0].Vehicle)
}

// The unregister of the key needs the arm step too, and its box says that it cannot be undone.
func TestE2EVehicleUnregisterKeyNeedsTheArmStep(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Owner: "Bob", Locked: admin.Flag(true), Keyed: admin.Flag(true)}}})
	defer e.answerCommands(true, "done")()
	b := newBrowser(t)
	b.openVehiclePanel(t, e)
	arm := vehiclePanel + ` details.arm.final`

	b.clickUntil(t, arm+` summary`, func() bool { return b.armOpen(arm) })
	require.Contains(t, b.textOf(arm), "This cannot be undone.", "the box says what it takes away")
	noCommandOf(t, e, admin.KindVehicleUnregisterKey)

	b.clickUntil(t, arm+` button[data-disarm]`, func() bool { return !b.armOpen(arm) })
	noCommandOf(t, e, admin.KindVehicleUnregisterKey)

	b.clickUntil(t, arm+` summary`, func() bool { return b.armOpen(arm) })
	b.clickUntil(t, arm+` button[hx-post$="/unregister-key"]`, func() bool { return e.commandsOf(admin.KindVehicleUnregisterKey) == 1 })
	var unregisters []admin.Command
	for _, c := range e.commands() {
		if c.Kind == admin.KindVehicleUnregisterKey {
			unregisters = append(unregisters, c)
		}
	}
	require.Len(t, unregisters, 1, "exactly one unregister command: %+v", e.commands())
	require.Equal(t, "1.2.3.4", unregisters[0].Vehicle)
}

// vehicleRowState reports what a #vehicle-<id> link does to the row: the row exists (found with
// getElementById, because vehicle ids hold dots, which a CSS selector reads as a class), it is
// highlighted, and the actions panel sits right under it and names the vehicle.
func vehicleRowState(t *testing.T, b *browser, id string) (found, hl, panel bool) {
	t.Helper()
	var r struct {
		Found bool `json:"found"`
		HL    bool `json:"hl"`
		Panel bool `json:"panel"`
	}
	js := `(function(){
		var r=document.getElementById(` + jsString("vehicle-"+id) + `);
		var n=r&&r.nextElementSibling;
		return {found:!!r,hl:!!(r&&r.classList.contains('hl')),
			panel:!!(n&&n.classList.contains('rowpanel')&&n.textContent.indexOf(` + jsString(id) + `)>=0)};
	})()`
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(js, &r))
	return r.Found, r.HL, r.Panel
}

// vehicleNote reads the note above the vehicle list: whether it is shown, and its text.
func vehicleNote(t *testing.T, b *browser) (shown bool, text string) {
	t.Helper()
	var n struct {
		Shown bool   `json:"shown"`
		Text  string `json:"text"`
	}
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(function(){var n=document.getElementById('vehicle-note');return n?{shown:!n.hidden,text:n.textContent}:{shown:false,text:""};})()`, &n))
	return n.Shown, n.Text
}

// A link to a vehicle the list no longer reports (deleted, uncovered, despawned by the time the list
// loads) says so, instead of doing nothing.
func TestE2EVehicleLinkToAGoneVehicleSaysSo(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha#vehicle-gone")))
	require.Eventually(t, func() bool {
		shown, text := vehicleNote(t, b)
		return shown && text == "This vehicle is no longer reported."
	}, 10*time.Second, 100*time.Millisecond, "the note says the vehicle is gone")
}

// The link works without the map: the instance page opens at the vehicle's row, highlights it and
// opens its actions.
func TestE2EVehicleLinkOpensTheActions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "n123.456", Kind: "car", Type: "OffroadHatchback", X: 7500, Z: 7600}}})
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha#vehicle-n123.456")))
	require.Eventually(t, func() bool {
		found, hl, panel := vehicleRowState(t, b, "n123.456")
		return found && (hl || panel)
	}, 15*time.Second, 100*time.Millisecond, "the row is highlighted and its actions open")
}

// The covered vehicle of the list has its Actions button; its panel offers only Uncover. An uncover that went
// through closes the panel, whose vehicle is gone with its id, and brings the list up to date at once: the open
// panel would hold the next poll back, and the covered row with it. The flash names the new id.
func TestE2EVehicleUncoverUpdatesTheList(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "c1.2.3", Kind: "car", Type: "Sedan_02", Covered: admin.Flag(true)}}})
	defer e.answerCommandsWith(true, "uncovered as n9.9", []admin.Vehicle{{ID: "n9.9", Kind: "car", Type: "Sedan_02"}})()
	b := newBrowser(t)
	b.openCoveredPanel(t, e)
	require.Contains(t, b.textOf(vehiclePanel), "The cover holds a Sedan_02", "the panel names the cover")
	require.Zero(t, b.count(vehiclePanel+` button[hx-post$="/flip"]`), "a covered vehicle is not flipped")

	b.clickUntil(t, vehiclePanel+` button[hx-post$="/uncover"]`, func() bool { return e.commandsOf(admin.KindVehicleUncover) == 1 })
	// Well below the 15 s of the poll: the list must not wait for it.
	require.Eventually(t, func() bool {
		return b.count(`button[hx-get$="/vehicles/n9.9/panel"]`) == 1 && b.count(`button[hx-get$="/vehicles/c1.2.3/panel"]`) == 0
	}, 5*time.Second, 50*time.Millisecond, "the list shows the uncovered vehicle instead of the cover")
	require.Zero(t, b.count(vehiclePanel), "the panel of the cover is closed")
	require.Contains(t, b.textOf("#flash"), "uncovered as n9.9", "the flash of the page names the new id")
	cmds := e.commands()
	require.Len(t, cmds, 1, "one command: %+v", cmds)
	require.Equal(t, admin.KindVehicleUncover, cmds[0].Kind)
	require.Equal(t, "c1.2.3", cmds[0].Vehicle)
}

// A refused uncover leaves the panel open, with the reason in it.
func TestE2EVehicleUncoverRefusedKeepsThePanel(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureVehicleKeys}, Vehicles: []admin.Vehicle{
		{ID: "c1.2.3", Kind: "car", Type: "Sedan_02", Covered: admin.Flag(true)}}})
	defer e.answerCommands(false, "the cover could not be restored")()
	b := newBrowser(t)
	b.openCoveredPanel(t, e)

	b.clickUntil(t, vehiclePanel+` button[hx-post$="/uncover"]`, func() bool { return e.commandsOf(admin.KindVehicleUncover) == 1 })
	require.Eventually(t, func() bool { return strings.Contains(b.textOf("#panel-flash"), "the cover could not be restored") }, 10*time.Second, 50*time.Millisecond, "the panel says why")
	require.Equal(t, 1, b.count(vehiclePanel), "the panel stays open")
}

// openCoveredPanel opens the Actions row under the covered Sedan_02 (c1.2.3) of the vehicle table.
func (b *browser) openCoveredPanel(t *testing.T, e *env) {
	t.Helper()
	const btn = `button[hx-get$="/vehicles/c1.2.3/panel"]`
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelector(`+jsString(btn)+`) !== null`, nil))
	b.clickUntil(t, btn, func() bool { return b.count(vehiclePanel) == 1 })
}
