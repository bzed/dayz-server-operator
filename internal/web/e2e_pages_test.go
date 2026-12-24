// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"net/url"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/bzed/dayz-server-operator/internal/moderation"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// allPages are the pages a person reaches from the navigation, a player and a ban of pagesEnv included.
var allPages = []string{
	"/", "/account", "/b/main/i/alpha", "/b/main/i/alpha/map", "/b/main/i/alpha/events", "/b/main/audit",
	"/b/main/players", "/b/main/players/" + webSteam, "/b/main/bans", "/b/main/bans/new", "/b/main/bans/1",
}

// pagesEnv is an admin's environment with the built-in assets, a known player and ban #1, so every page of
// allPages has content.
func pagesEnv(t *testing.T) *env {
	t.Helper()
	e, st, _ := playerSetup(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	seedPlayer(t, st, webSteam, "Fritz", time.Now().Add(-time.Hour))
	code, body := e.postForm("/b/main/bans", url.Values{"steam_id": {webSteam}, "reason": {"aimbot"}, "duration": {"permanent"}, "scope": {"global"}}, true)
	require.Equal(t, 200, code, "create: %s", body)
	return e
}

func TestE2EPagesLoadWithoutErrors(t *testing.T) {
	t.Parallel()
	e := pagesEnv(t)
	b := newBrowser(t)
	for _, p := range allPages {
		b.run(t, chromedp.Navigate(e.url(p)), chromedp.WaitReady("body"))
	}
	// the collector's cleanup fails the test on any console error, exception or CSP report
}

func TestE2EPlayerNameIsText(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	var who string
	var bold int
	b.run(t,
		chromedp.Navigate(e.url("/b/main/i/alpha")),
		// td.who is filled by the htmx "load" poll, and a later poll swaps the node again: wait and read in the
		// page, since a node id taken by WaitVisible/Text can be gone by the time it is used.
		chromedp.Poll(`document.querySelector("td.who") !== null && document.querySelector("td.who").textContent !== ""`, nil),
		chromedp.Evaluate(`document.querySelector("td.who").textContent`, &who),
		chromedp.Evaluate(`document.querySelectorAll("td.who b").length`, &bold),
	)
	require.Contains(t, who, "<b>alice</b>")
	require.Zero(t, bold)
}

func TestE2ESwitcherOpensAndReachesAnInstance(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	var open bool
	var path string
	b.run(t,
		chromedp.Navigate(e.url("/b/main/i/alpha/events")),
		chromedp.Click(`details.switch summary`),
		chromedp.Evaluate(`document.querySelector("details.switch").open`, &open),
	)
	require.True(t, open)
	b.run(t,
		chromedp.KeyEvent("\x1b"), // Escape
		chromedp.Evaluate(`document.querySelector("details.switch").open`, &open),
	)
	require.False(t, open, "Escape closes the switcher")
	b.run(t,
		chromedp.Click(`details.switch summary`),
		chromedp.Click(`.switchmenu a[href="/b/main/i/alpha"]`),
		chromedp.WaitVisible(`.instbar`),
		chromedp.Evaluate(`location.pathname`, &path),
	)
	require.Equal(t, "/b/main/i/alpha", path)
}

func TestE2ENoHorizontalScrollOnAPhone(t *testing.T) {
	t.Parallel()
	e := pagesEnv(t)
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(360, 740))
	for _, p := range allPages {
		var w int
		b.run(t, chromedp.Navigate(e.url(p)), chromedp.WaitReady("body"), chromedp.Evaluate(`document.documentElement.scrollWidth`, &w))
		require.LessOrEqual(t, w, 360, p)
	}
}

func TestE2EVehicleTableSortsByLastDriven(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	now := time.Now()
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "a", Kind: "car", Type: "Car5h"}, {ID: "b", Kind: "car", Type: "Car3d"},
		{ID: "c", Kind: "car", Type: "Car30m"}, {ID: "d", Kind: "car", Type: "CarNever"},
		{ID: "e", Kind: "car", Type: "CarNewNever"}}})
	seen := []moderation.VehicleSeen{
		{ID: "a", Type: "Car5h", Driver: "76561198000000001", DrivenAt: now.Add(-5*time.Hour - 2*time.Minute)},
		{ID: "b", Type: "Car3d", Driver: "76561198000000001", DrivenAt: now.Add(-72 * time.Hour)},
		{ID: "c", Type: "Car30m", Driver: "76561198000000001", DrivenAt: now.Add(-30 * time.Minute)},
		{ID: "d", Type: "CarNever"}}
	require.NoError(t, e.st.SyncVehicles(t.Context(), "alpha", seen, time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)))
	// CarNewNever turns up an hour ago and is never driven. It has not been driven at all, so it sorts as
	// older than every vehicle that was, not by the time dzo first saw it, between Car5h and Car30m.
	require.NoError(t, e.st.SyncVehicles(t.Context(), "alpha", append(seen, moderation.VehicleSeen{ID: "e", Type: "CarNewNever"}), now.Add(-time.Hour)))
	b := newBrowser(t)
	const order = `Array.from(document.querySelectorAll("table[data-sort-default] tbody tr")).map(function (r) { return r.cells[0].textContent.trim(); }).join(",")`
	var got string
	var posSort bool
	b.run(t,
		chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelectorAll("table[data-sort-default] tbody tr").length === 5`, nil),
		chromedp.Evaluate(`Array.from(document.querySelectorAll("table[data-sort-default] th")).some(function (h) { return h.textContent === "Position" && h.hasAttribute("data-sort"); })`, &posSort),
	)
	require.False(t, posSort, "the Position column has no single order")
	click := `Array.from(document.querySelectorAll("table[data-sort-default] th")).find(function (h) { return h.textContent === "Last driven"; }).click()`
	b.run(t, chromedp.Evaluate(click, nil), chromedp.Evaluate(order, &got))
	require.Equal(t, "CarNever,CarNewNever,Car3d,Car5h,Car30m", got, "ascending: never driven first (by first sighting), then by time, oldest first")
	b.run(t, chromedp.Evaluate(click, nil), chromedp.Evaluate(order, &got))
	require.Equal(t, "Car30m,Car5h,Car3d,CarNewNever,CarNever", got, "descending by time, never driven last")
}

// The table of the stored vehicles sorts by class before anyone clicks a header, and a click reverses
// it or sorts by another column. Its order stays its own: the live table in the same poll keeps its
// order and its own aria-sort, and a refresh of the fragment does not drop the chosen order.
func TestE2EStoredVehicleTableSorts(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "live1", Kind: "car", Type: "ZetaLive", Health: 0.5, Fuel: 0.5},
		{ID: "live2", Kind: "car", Type: "AlphaLive", Health: 0.5, Fuel: 0.5},
		// The class order (Alpha, Mid, Zed) differs from the position order (900/50, 1000/100,
		// 1000/200). A plain text sort of the positions gives a third, wrong order: "1000" sorts
		// before "900" as text.
		{ID: "g1", Type: "AlphaGarage", Stored: true, X: 1000, Z: 200},
		{ID: "g2", Type: "MidGarage", Stored: true, X: 900, Z: 50},
		{ID: "g3", Type: "ZedGarage", Stored: true, X: 1000, Z: 100},
	}})
	b := newBrowser(t)
	const poll = `[data-poll][hx-get$='/vehicles']`
	const stored = poll + ` table[data-sort-key='stored']`
	const live = poll + ` table[data-sort-default]`
	orderOf := func(sel string) string {
		return `Array.from(document.querySelectorAll("` + sel + ` tbody tr")).map(function (r) { return r.cells[0].textContent.trim(); }).join(",")`
	}
	ariaOf := func(sel, header string) string {
		return `Array.from(document.querySelectorAll("` + sel + ` thead th")).find(function (h) { return h.textContent === "` + header + `"; }).getAttribute("aria-sort")`
	}
	clickHeader := func(sel, header string) string {
		return `Array.from(document.querySelectorAll("` + sel + ` thead th")).find(function (h) { return h.textContent === "` + header + `"; }).click()`
	}
	var storedOrder, liveOrder, storedAria, liveAria string
	// Before a click: the stored table is in class order, its Class header marked ascending; the live
	// table is in class order too (its owner column is empty), with its Owner header marked.
	b.run(t,
		chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelectorAll("`+live+` tbody tr").length === 2 && document.querySelectorAll("`+stored+` tbody tr").length === 3 && document.querySelector("`+stored+` thead th").getAttribute("aria-sort") === "ascending"`, nil),
		chromedp.Evaluate(orderOf(stored), &storedOrder),
		chromedp.Evaluate(orderOf(live), &liveOrder),
		chromedp.Evaluate(ariaOf(live, "Owner"), &liveAria),
	)
	require.Equal(t, "AlphaGarage,MidGarage,ZedGarage", storedOrder, "the stored table is in class order before a click")
	require.Equal(t, "AlphaLive,ZetaLive", liveOrder, "the live table sorts by owner, then class")
	require.Equal(t, "ascending", liveAria, "the live table marks its own sorted column")
	// A click on the stored Class header reverses the stored table only.
	b.run(t,
		chromedp.Evaluate(clickHeader(stored, "Class"), nil),
		chromedp.Evaluate(orderOf(stored), &storedOrder),
		chromedp.Evaluate(orderOf(live), &liveOrder),
		chromedp.Evaluate(ariaOf(stored, "Class"), &storedAria),
		chromedp.Evaluate(ariaOf(live, "Owner"), &liveAria),
	)
	require.Equal(t, "ZedGarage,MidGarage,AlphaGarage", storedOrder, "a click reverses the class order")
	require.Equal(t, "descending", storedAria, "the reversed column is marked descending")
	require.Equal(t, "AlphaLive,ZetaLive", liveOrder, "the live table keeps its order")
	require.Equal(t, "ascending", liveAria, "the live table keeps its own aria-sort")
	// A click on the stored Position header sorts by X, then Z, as numbers.
	b.run(t,
		chromedp.Evaluate(clickHeader(stored, "Position"), nil),
		chromedp.Evaluate(orderOf(stored), &storedOrder),
		chromedp.Evaluate(orderOf(live), &liveOrder),
		chromedp.Evaluate(ariaOf(stored, "Position"), &storedAria),
		chromedp.Evaluate(ariaOf(live, "Owner"), &liveAria),
	)
	require.Equal(t, "MidGarage,ZedGarage,AlphaGarage", storedOrder, "Position sorts 900/50, 1000/100, 1000/200 as numbers")
	require.Equal(t, "ascending", storedAria)
	require.Equal(t, "AlphaLive,ZetaLive", liveOrder, "the live table keeps its order")
	require.Equal(t, "ascending", liveAria, "the live table keeps its own aria-sort")
	// A refresh of the fragment replaces both tables. The stored table keeps its Position order and
	// the live table its own. htmx.trigger(elt, "load") does nothing after the first load in htmx 2,
	// so the refresh goes through htmx.ajax with the polling element as source and target.
	b.run(t, chromedp.Evaluate(`document.querySelector("`+stored+`").dzoRefreshMark = true`, nil))
	refresh := `(function () {
		var elt = document.querySelector("` + poll + `");
		htmx.ajax("GET", elt.getAttribute("hx-get"), {source: elt, target: elt});
	})()`
	b.run(t, chromedp.Evaluate(refresh, nil))
	b.run(t, chromedp.Poll(`(function () {
		var t = document.querySelector("`+stored+`");
		if (!t || t.dzoRefreshMark) return false;
		return Array.from(t.tBodies[0].rows).map(function (r) { return r.cells[0].textContent.trim(); }).join(",") === "MidGarage,ZedGarage,AlphaGarage";
	})()`, nil))
	b.run(t,
		chromedp.Evaluate(orderOf(stored), &storedOrder),
		chromedp.Evaluate(orderOf(live), &liveOrder),
		chromedp.Evaluate(ariaOf(live, "Owner"), &liveAria),
	)
	require.Equal(t, "MidGarage,ZedGarage,AlphaGarage", storedOrder, "the stored table keeps its Position order after a refresh")
	require.Equal(t, "AlphaLive,ZetaLive", liveOrder, "the live table keeps its own order after a refresh")
	require.Equal(t, "ascending", liveAria, "the live table keeps its own aria-sort after a refresh")
}

// The base table sorts by the name of the base before anyone clicks a header, and a click reverses it.
func TestE2EBasesTableSortsByName(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	syncBases(e,
		flagMarker("f1", 100, 200, 86000, admin.KV{K: "territory", V: "Zulu"}),
		flagMarker("f2", 200, 200, 0, admin.KV{K: "territory", V: "alpha"}))
	b := newBrowser(t)
	const rows = `[data-poll][hx-get$='/bases'] table tbody tr`
	const order = `Array.from(document.querySelectorAll("` + rows + `")).map(function (r) { return r.cells[0].textContent.trim(); }).join(",")`
	var got string
	b.run(t,
		chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelectorAll("`+rows+`").length === 2 && document.querySelector("[data-poll][hx-get$='/bases'] table th").getAttribute("aria-sort") === "ascending"`, nil),
		chromedp.Evaluate(order, &got),
	)
	require.Equal(t, "alpha,Zulu", got, "A to Z before any click")
	click := `document.querySelector("[data-poll][hx-get$='/bases'] table th").click()`
	b.run(t, chromedp.Evaluate(click, nil), chromedp.Evaluate(order, &got))
	require.Equal(t, "Zulu,alpha", got, "a click reverses the name order")
}

func TestE2EPlayerTableSortsByTheBareName(t *testing.T) {
	t.Parallel()
	e, st, _ := playerSetup(t, api.RoleModerator)
	useRealAssets(t, e.assets)
	// "Al" has a BattlEye ban, so the cell text reads "Al flagged: BattlEye global ban", which sorts after
	// "Al b". The sort key is the bare name, so "Al" stays first.
	seedPlayer(t, st, webSteam, "Al", time.Now())
	g, _ := moderation.DeriveGUID(webSteam)
	require.NoError(t, st.SaveBEStatus(t.Context(), g, moderation.BEStatus{Game: moderation.BEDayZ, State: moderation.LookupOK, Banned: true, Reason: "x", CheckedAt: time.Now()}))
	e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{
		{SteamID: "3", Name: "Bo", Alive: true}, {SteamID: webSteam, Name: "Al", Alive: true}, {SteamID: "2", Name: "Al b", Alive: true}}})
	b := newBrowser(t)
	const order = `Array.from(document.querySelectorAll("table.players tbody tr")).map(function (r) { return r.id; }).join(",")`
	var got string
	b.run(t,
		chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelectorAll("table.players tbody tr").length === 3 && document.querySelector("table.players .flagged") !== null && document.querySelector("table.players th").getAttribute("aria-sort") === "ascending"`, nil),
	)
	b.run(t, chromedp.Evaluate(order, &got))
	require.Equal(t, "player-"+webSteam+",player-2,player-3", got, "A to Z by the name alone before any click")
	click := `document.querySelector("table.players th").click()`
	b.run(t, chromedp.Evaluate(click, nil), chromedp.Evaluate(order, &got))
	require.Equal(t, "player-3,player-2,player-"+webSteam, got, "a click on the sorted Name column reverses it")
	b.run(t, chromedp.Evaluate(click, nil), chromedp.Evaluate(order, &got))
	require.Equal(t, "player-"+webSteam+",player-2,player-3", got, "a second click restores A to Z")
}

// disabled reports whether the first element that matches sel is disabled.
func (b *browser) disabled(sel string) bool {
	var d bool
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(document.querySelector(`+jsString(sel)+`)||{}).disabled === true`, &d))
	return d
}

// The destroy of a base takes the name of the territory typed exactly: a near match, the same name in another
// case, keeps the submit disabled, and only the exact name enables it. The API and the mod check it again.
func TestE2EBaseDestroyButtonEnablesOnExactName(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	syncBases(e,
		flagMarker(baseFlag, 100, 200, 86000, admin.KV{K: "territory", V: "Bob's Keep"},
			admin.KV{K: "territory_id", V: "7"}, memberProp("guid", 2, "Robert")),
		territoryMarker(baseFlag, 100, 200, 50, "Bob's Keep"))
	b := newBrowser(t)
	const panel = `tr.rowpanel`
	const dialog = `tr.rowpanel dialog[open]`
	const field = `tr.rowpanel dialog input[name=confirm]`
	const submit = `tr.rowpanel dialog[open] button[data-confirm-submit]`
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")),
		chromedp.Poll(`document.querySelector("[data-poll][hx-get$='/bases'] button[data-rowpanel]") !== null`, nil))
	b.clickUntil(t, `[data-poll][hx-get$='/bases'] button[data-rowpanel]`, func() bool { return b.count(panel) == 1 })
	b.clickUntil(t, panel+` button[data-dialog]`, func() bool { return b.count(dialog) == 1 })
	require.True(t, b.disabled(submit), "the submit starts disabled")
	b.run(t, chromedp.SendKeys(field, "bob's keep"))
	require.True(t, b.disabled(submit), "the name in another case keeps the submit disabled")
	b.run(t, chromedp.Evaluate(`(document.querySelector("tr.rowpanel dialog input[name=confirm]")||{}).value = ""`, nil),
		chromedp.SendKeys(field, "Bob's Keep"))
	require.False(t, b.disabled(submit), "the exact name enables the submit")
}
