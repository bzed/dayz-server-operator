// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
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
	// The tables above load by polling and push the rows down, so a click at the coordinates of the button can
	// land on another vehicle's row: click the element itself, until htmx has bound it.
	require.Eventually(t, func() bool {
		if b.count(vehiclePanel) == 1 {
			return true
		}
		_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(document.querySelector(`+jsString(btn)+`)||{click:function(){}}).click()`, nil))
		return false
	}, 15*time.Second, 300*time.Millisecond, "the vehicle panel opens")
	require.Equal(t, 1, b.count(vehiclePanel+` button[hx-post$="/vehicles/1.2.3.4/flip"]`), "the panel is the OffroadHatchback's")
}

func TestE2EVehicleRepairAndFlipSendTheCommands(t *testing.T) {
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
