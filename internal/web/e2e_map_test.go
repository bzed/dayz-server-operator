// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build e2e

package web

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bzed/dayz-server-operator/internal/admin"
	"github.com/bzed/dayz-server-operator/internal/api"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/stretchr/testify/require"
)

// markerStyle is the inline style of the first Leaflet marker that matches sel: Leaflet positions a
// marker with a transform, so it changes when the marker moves.
func (b *browser) markerStyle(sel string) string {
	var s string
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(document.querySelector('`+sel+`')||{style:{}}).style.cssText||""`, &s))
	return s
}

func TestE2EMapShowsPlayersAndVehicles(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	require.Eventually(t, func() bool { return b.count(".pm-wrap") == 1 && b.count(".vm-wrap") == 5 }, 10*time.Second, 100*time.Millisecond,
		"one player and five vehicles are on the map (players %d, vehicles %d)", b.count(".pm-wrap"), b.count(".vm-wrap"))
	require.Contains(t, b.textOf(".pm-wrap .pm-l"), "<b>alice</b>")
	require.Zero(t, b.count(".pm-wrap b"), "the player name is text, not markup")
	require.Equal(t, 1, b.count(".vm.boat i.fa-ship"), "a boat has a ship marker")
	require.Zero(t, b.count(".vm.boat.dot"), "and not the plain diamond of an unknown icon")
}

func TestE2EMapFollowsTheStream(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	var before string
	require.Eventually(t, func() bool {
		before = b.markerStyle(".pm-wrap")
		return before != ""
	}, 10*time.Second, 100*time.Millisecond, "the player marker appears")

	e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{{SteamID: "7656", Name: "<b>alice</b>", Alive: true, X: 5000, Z: 5000}}})
	require.Eventually(t, func() bool { return b.markerStyle(".pm-wrap") != before }, 10*time.Second, 100*time.Millisecond, "the marker moves with the stream")
}

// nearCentre reports whether the first element that matches sel sits within 30 px of the middle of the map.
func (b *browser) nearCentre(sel string) bool {
	var ok bool
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(function(){var f=document.querySelector(`+jsString(sel)+`),m=document.getElementById('map');if(!f||!m){return false;}
var a=f.getBoundingClientRect(),r=m.getBoundingClientRect();return Math.abs(a.left+a.width/2-(r.left+r.width/2))<30&&Math.abs(a.top+a.height/2-(r.top+r.height/2))<30;})()`, &ok))
	return ok
}

// focusNearCentre reports whether the focus marker sits within 30 px of the middle of the map.
func (b *browser) focusNearCentre() bool { return b.nearCentre(".focus") }

// note reads the note of the map: whether it is shown, and its text.
func (b *browser) note() (shown bool, text string) {
	var n struct {
		Shown bool   `json:"shown"`
		Text  string `json:"text"`
	}
	_ = chromedp.Run(b.ctx, chromedp.Evaluate(`(function(){var n=document.getElementById('map-note');return n?{shown:!n.hidden,text:n.textContent}:{shown:false,text:""};})()`, &n))
	return n.Shown, n.Text
}

// panMap drags the map by the pixel offset by, from the point of the map at the share at of its width and
// height, which holds neither a marker nor a control.
func panMap(t *testing.T, b *browser, at, by [2]float64) {
	t.Helper()
	var r []float64
	b.run(t, chromedp.Evaluate(`(function(){var r=document.getElementById('map').getBoundingClientRect();return [r.left,r.top,r.width,r.height];})()`, &r))
	require.Len(t, r, 4)
	b.pointer = [2]float64{r[0] + r[2]*at[0], r[1] + r[3]*at[1]}
	b.run(t,
		input.DispatchMouseEvent(input.MouseMoved, b.pointer[0], b.pointer[1]),
		input.DispatchMouseEvent(input.MousePressed, b.pointer[0], b.pointer[1]).WithButton(input.Left).WithClickCount(1),
	)
	b.moveBy(t, [][2]float64{by}, 10)
	b.run(t, chromedp.Sleep(100*time.Millisecond)) // the hand rests a moment, as with b.drag
	b.release(t)
}

func TestE2EMapOpensOnALink(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map?x=7500&z=7600&label=Kill+of+Bob")), chromedp.WaitVisible(`.leaflet-container`))
	require.Eventually(t, func() bool { return b.count(".focus") == 1 && b.focusNearCentre() }, 10*time.Second, 100*time.Millisecond, "the place is marked and in the middle")
	require.Contains(t, b.textOf(".leaflet-tooltip"), "Kill of Bob", "the label is the tooltip")
	require.Zero(t, b.count(".far"), "the map is zoomed in, not fitted")
}

func TestE2EMapIgnoresABadLink(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	for _, q := range []string{"x=abc&z=1", "x=-5000&z=1", "x=1&z=99999", "x=&z=", "x=1"} {
		b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map?"+q)), chromedp.WaitVisible(`.leaflet-container`))
		require.Eventually(t, func() bool { return b.count(".far") == 1 }, 10*time.Second, 100*time.Millisecond, q)
		require.Zero(t, b.count(".focus"), q)
	}
}

// mapOnPlayer opens the map of alpha with the link of a player and waits for the map to be there.
func mapOnPlayer(t *testing.T, e *env, query string) *browser {
	t.Helper()
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map?"+query)), chromedp.WaitVisible(`.leaflet-container`))
	return b
}

// aliceOnly syncs one living player at 7500/7600, the corner the focus tests use.
func aliceOnly(e *env, alive admin.Flag, x, z float64) {
	e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{{SteamID: "7656", Name: "alice", Alive: alive, X: x, Z: z}}})
}

// The player link marks the player's marker and puts it in the middle of the map, and no note is needed.
func TestE2EMapZoomsToAPlayer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	aliceOnly(e, true, 7500, 7600)
	b := mapOnPlayer(t, e, "player=7656&name=alice")
	require.Eventually(t, func() bool { return b.count(".pm.target") == 1 && b.nearCentre(".pm-wrap") }, 10*time.Second, 100*time.Millisecond,
		"the wanted player is marked and in the middle (targets %d)", b.count(".pm.target"))
	shown, text := b.note()
	require.False(t, shown, "no note for a player on the map: %q", text)
}

// A player who walks keeps the map on them until the user pans.
func TestE2EMapFollowsTheWantedPlayer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	aliceOnly(e, true, 7500, 7600)
	b := mapOnPlayer(t, e, "player=7656&name=alice")
	require.Eventually(t, func() bool { return b.count(".pm.target") == 1 && b.nearCentre(".pm-wrap") }, 10*time.Second, 100*time.Millisecond)
	aliceOnly(e, true, 9000, 9100)
	require.Eventually(t, func() bool { return b.nearCentre(".pm-wrap") }, 10*time.Second, 100*time.Millisecond,
		"the map pans to the player with the stream")
}

// A map that gets larger while it shows the whole world must not animate: Leaflet drops every zoom during an
// animation, so the zoom to the player of a link was lost when the page got its last pixels late.
func TestE2EMapGrowsWithoutAnAnimation(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	var before float64
	b.run(t, chromedp.Evaluate(`(function(){var el=document.getElementById('map'),m=el._dzoMap;window._anims=0;
m.on('zoomanim',function(){window._anims++;});el.style.flex='none';el.style.height=(el.clientHeight+40)+'px';return m.getMinZoom();})()`, &before))
	var now struct {
		Zoom  float64 `json:"zoom"`
		Min   float64 `json:"min"`
		Anims int     `json:"anims"`
	}
	require.Eventually(t, func() bool {
		b.run(t, chromedp.Evaluate(`(function(){var m=document.getElementById('map')._dzoMap;return {zoom:m.getZoom(),min:m.getMinZoom(),anims:window._anims};})()`, &now))
		return now.Min > before
	}, 10*time.Second, 50*time.Millisecond, "the map fits the new size")
	require.InDelta(t, now.Min, now.Zoom, 0.001, "it still shows the whole world")
	require.Zero(t, now.Anims)
}

// A pan of the user stops the map from following, or the map would fight the hand on every sync.
func TestE2EMapStopsFollowingAfterADrag(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	aliceOnly(e, true, 7500, 7600)
	b := mapOnPlayer(t, e, "player=7656&name=alice")
	require.Eventually(t, func() bool { return b.count(".pm.target") == 1 && b.nearCentre(".pm-wrap") }, 10*time.Second, 100*time.Millisecond)
	// The middle of the map holds the player's icon, so the pan starts beside it.
	panMap(t, b, [2]float64{0.25, 0.4}, [2]float64{200, 40})
	before := b.markerStyle(".pm-wrap")
	aliceOnly(e, true, 9000, 9100)
	require.Eventually(t, func() bool { return b.markerStyle(".pm-wrap") != before }, 10*time.Second, 100*time.Millisecond, "the marker moves with the stream")
	require.False(t, b.nearCentre(".pm-wrap"), "the map stays where the user panned it")
}

// A player who is not in the list is respawning, loading in or gone: the map says so and zooms when they appear.
func TestE2EMapSaysAPlayerIsNotOnTheMap(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	b := mapOnPlayer(t, e, "player=76561198000000099&name=Ghost")
	require.Eventually(t, func() bool { shown, _ := b.note(); return shown }, 10*time.Second, 100*time.Millisecond, "the map says that the player is not on it")
	_, text := b.note()
	require.Equal(t, "Ghost is not on the map right now: respawning, still loading in, or no longer on the server. The map zooms to them when they appear.", text)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{
		{SteamID: "7656", Name: "<b>alice</b>", Alive: true, X: 1, Z: 2},
		{SteamID: "76561198000000099", Name: "Ghost", Alive: true, X: 7500, Z: 7600},
	}})
	require.Eventually(t, func() bool {
		shown, _ := b.note()
		return !shown && b.count(".pm.target") == 1 && b.nearCentre(".pm-wrap:has(.pm.target)")
	}, 10*time.Second, 100*time.Millisecond, "the note clears and the map zooms in when the player appears")
}

// A dead player who has not respawned keeps the body on the map: the map zooms to it and says that it is a body.
func TestE2EMapSaysAPlayerIsDead(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	aliceOnly(e, false, 7500, 7600)
	b := mapOnPlayer(t, e, "player=7656&name=alice")
	require.Eventually(t, func() bool {
		shown, text := b.note()
		return shown && text == "alice is dead and has not respawned yet. The marker shows the body."
	}, 10*time.Second, 100*time.Millisecond, "the map says that the player is dead")
	require.True(t, b.nearCentre(".pm-wrap"), "the map zooms to the body")
	aliceOnly(e, true, 9000, 9100)
	require.Eventually(t, func() bool {
		shown, _ := b.note()
		return !shown && b.nearCentre(".pm-wrap")
	}, 10*time.Second, 100*time.Millisecond, "the respawned player is marked without a note")
}

// The name comes from the URL: the note shows it as text and never as markup.
func TestE2EMapPlayerNoteEscapes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	b := mapOnPlayer(t, e, "player=76561198000000099&name="+url.QueryEscape("<img src=x onerror=alert(1)>"))
	require.Eventually(t, func() bool {
		shown, text := b.note()
		return shown && strings.HasPrefix(text, "<img src=x onerror=alert(1)> is not on the map")
	}, 10*time.Second, 100*time.Millisecond, "the note shows the name as text")
	require.Zero(t, b.count("#map-note img"), "the name is text, not markup")
}

// A player value that is not a steam id is ignored: no marker is marked, no note is shown.
func TestE2EMapIgnoresABadPlayerLink(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	for _, q := range []string{"player=abc", "player=", "player=123456789012345678901", "player=7656%27"} {
		b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map?"+q)), chromedp.WaitVisible(`.leaflet-container`))
		require.Eventually(t, func() bool { return b.count(".pm-wrap") == 1 }, 10*time.Second, 100*time.Millisecond, q)
		require.Zero(t, b.count(".pm.target"), q)
		shown, text := b.note()
		require.False(t, shown, "%s: no note: %q", q, text)
	}
}

// A player link and a place link in the same URL: both are marked, and the zoom to the player wins.
func TestE2EMapPlayerLinkWinsOverAPlace(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	aliceOnly(e, true, 7500, 7600)
	b := mapOnPlayer(t, e, "player=7656&name=alice&x=100&z=200")
	require.Eventually(t, func() bool { return b.count(".pm.target") == 1 && b.nearCentre(".pm-wrap") }, 10*time.Second, 100*time.Millisecond)
	require.Equal(t, 1, b.count(".focus"), "the place of the same link is marked too")
	require.False(t, b.focusNearCentre(), "the zoom stays on the player")
}

// A name with markup in the link shows in the note as text: there is no element made from it.
func TestE2EMapPlayerNoteShowsMarkupAsText(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	b := mapOnPlayer(t, e, "player=76561198000000099&name="+url.QueryEscape("<b>alice</b>"))
	require.Eventually(t, func() bool {
		shown, text := b.note()
		return shown && strings.HasPrefix(text, "<b>alice</b> is not on the map")
	}, 10*time.Second, 100*time.Millisecond, "the note shows the name as text")
	require.Zero(t, b.count("#map-note b"), "the name is text, not markup")
}

// A player who is on another instance is not in this list: the note says so and the map keeps its view.
func TestE2EMapDoesNotZoomToAPlayerOfAnotherInstance(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	aliceOnly(e, true, 1500, 1500) // far from the middle of the whole map
	b := mapOnPlayer(t, e, "player=76561198000000099&name=Ghost")
	require.Eventually(t, func() bool { shown, _ := b.note(); return shown }, 10*time.Second, 100*time.Millisecond, "the note is shown")
	require.Eventually(t, func() bool { return b.count(".pm-wrap") == 1 }, 10*time.Second, 100*time.Millisecond, "the other player is on the map")
	require.Zero(t, b.count(".pm.target"), "nobody is marked")
	require.False(t, b.nearCentre(".pm-wrap"), "the map does not zoom to another player")
}

// clickMenuItem clicks the item of the open menu whose label starts with text.
func (b *browser) clickMenuItem(t *testing.T, text string) {
	t.Helper()
	b.run(t, chromedp.Evaluate(`(function(){var it=document.querySelectorAll('.ctx [role=menuitem]');for(var i=0;i<it.length;i++){if(it[i].textContent.indexOf(`+jsString(text)+`)===0){it[i].click();return;}}throw new Error('no menu item: '+`+jsString(text)+`);})()`, nil))
}

// The map link of a stored vehicle (sv=<id>) draws one archive marker whose menu offers the two garage
// actions; both send the position through the same routes as the panel forms.
func TestE2EMapShowsAStoredVehicle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Hello: true, Features: []string{admin.FeatureGarage}})
	defer e.answerCommands(true, "done")()
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map?x=100&z=200&sv=g1.2.3.4&label=ExpansionOlga")), chromedp.WaitVisible(`.leaflet-container`))
	require.Eventually(t, func() bool { return b.count(".focus") == 1 && b.focusNearCentre() }, 10*time.Second, 100*time.Millisecond, "the garage is marked and in the middle")
	require.Equal(t, 1, b.count(".focus i.fa-archive"), "the marker is the garage's archive icon")
	require.Zero(t, b.count(".focus i.fa-crosshairs"), "not the crosshairs of a plain place link")
	b.run(t, chromedp.Click(`.focus-wrap`))
	require.Eventually(t, func() bool { return strings.Contains(b.menuText(), "Retrieve to coordinates…") }, 5*time.Second, 50*time.Millisecond, "the menu opens: %q", b.menuText())
	require.Contains(t, b.menuText(), "Move spawn point to coordinates…")
	require.Contains(t, b.menuText(), "Remove marker")
	for item, kind := range map[string]string{"Retrieve to coordinates": "storedvehicle_retrieve", "Move spawn point": "storedvehicle_move"} {
		b.run(t, chromedp.Click(`.focus-wrap`))
		b.clickMenuItem(t, item)
		b.run(t,
			chromedp.WaitVisible(`.ctx form input[name=x]`),
			chromedp.SetValue(`.ctx form input[name=x]`, "150", chromedp.ByQuery),
			chromedp.SetValue(`.ctx form input[name=z]`, "250", chromedp.ByQuery),
			chromedp.Click(`.ctx form button:not([type=button])`),
		)
		require.Eventually(t, func() bool { return e.commandsOf(kind) == 1 }, 10*time.Second, 50*time.Millisecond, "%s reached the mod", kind)
	}
}

// The Vehicles layer draws the vehicles in the world only: a vehicle in the Expansion garage is not in
// the world, and one that is stored while watched leaves the map.
func TestE2EMapSkipsStoredVehiclesInLayer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", X: 7500, Z: 7600},
		{ID: "g1.2.3.4", Kind: "car", Type: "ExpansionOlga", Stored: true, StoredBy: "F-bFI9I7fZCOna700tjPMHdAujllgWJwcr6VGoYrJvE=", X: 100, Z: 200},
	}})
	require.Eventually(t, func() bool { return b.count(".vm-wrap") == 1 }, 10*time.Second, 100*time.Millisecond, "only the vehicle in the world is drawn")
	require.Equal(t, 1, b.count(".vm.car"), "the live car is drawn")
	// The same vehicle stored while watched leaves the map: the layer removes the marker it had drawn,
	// which a skip placed after seen[v.id] would not.
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "1.2.3.4", Kind: "car", Type: "OffroadHatchback", Stored: true, X: 7500, Z: 7600},
	}})
	require.Eventually(t, func() bool { return b.count(".vm-wrap") == 0 }, 10*time.Second, 100*time.Millisecond, "the vehicle that went into the garage leaves the map")
}

// hover moves the pointer over the first element that matches sel.
func (b *browser) hover(t *testing.T, sel string) {
	t.Helper()
	var r []float64
	b.run(t, chromedp.Evaluate(`(function(){var r=document.querySelector('`+sel+`').getBoundingClientRect();return [r.left+r.width/2,r.top+r.height/2];})()`, &r))
	require.Len(t, r, 2)
	b.run(t, input.DispatchMouseEvent(input.MouseMoved, r[0]-5, r[1]-5), input.DispatchMouseEvent(input.MouseMoved, r[0], r[1]))
}

func TestE2ERebuiltHouseShowsItsDecay(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(1280, 800), chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	e.hub.Sync(admin.SyncRequest{Proto: 1,
		Layers: []admin.Layer{{Name: "Rebuilt houses", Icon: "home", Color: "#8f6f00", Visibility: "operator"}},
		Markers: []admin.Marker{{Layer: "Rebuilt houses", ID: "r1", Shape: "point", X: 6400, Z: 6400, Icon: "home", Label: "House", Source: "rebuilt", TTL: 7380, Visibility: "operator",
			Props: []admin.KV{{K: "parts", V: "3/12"}, {K: "weakest", V: "wall_1 64%"}}},
			// worn down already: no timer, not drawn
			{Layer: "Rebuilt houses", ID: "r2", Shape: "point", X: 6800, Z: 6800, Icon: "home", Label: "Old house", Source: "rebuilt", Visibility: "operator",
				Props: []admin.KV{{K: "decay", V: "worn down"}}}}})
	require.Eventually(t, func() bool { return b.count(".mi-wrap") == 1 }, 10*time.Second, 100*time.Millisecond)
	b.hover(t, ".mi-wrap")
	require.Eventually(t, func() bool { return strings.Contains(b.textOf(".leaflet-tooltip"), "worn down in 2h 3m") }, 5*time.Second, 50*time.Millisecond, "tooltip: %q", b.textOf(".leaflet-tooltip"))
	tip := b.textOf(".leaflet-tooltip")
	require.Contains(t, tip, "parts: 3/12")
	require.Contains(t, tip, "weakest: wall_1 64%")
	require.NotContains(t, tip, "goes down", "flags go down, a rebuilt house is worn down")
	require.Contains(t, b.textOf(".leaflet-control-layers"), "Rebuilt houses")
}

func TestE2ESandstormDrawsAQuietArea(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.EmulateViewport(1280, 800), chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	box := func(id, band string, from, to float64) admin.Marker {
		return admin.Marker{Layer: "Sandstorm", ID: id, Shape: "polygon", Source: "sandstorm", Visibility: "viewer", Color: "#c8a464",
			Points: []admin.Point{{X: from, Z: from}, {X: to, Z: from}, {X: to, Z: to}, {X: from, Z: to}}, Props: []admin.KV{{K: "band", V: band}}}
	}
	e.hub.Sync(admin.SyncRequest{Proto: 1,
		Layers: []admin.Layer{{Name: "Sandstorm", Icon: "asterisk", Color: "#c8a464", Visibility: "viewer"}},
		Markers: []admin.Marker{box("s0", "light", 4000, 9000), box("s1", "heavy", 5500, 7500),
			{Layer: "Sandstorm", ID: "storm", Shape: "point", X: 6400, Z: 6400, Icon: "asterisk", Label: "Sandstorm", Source: "sandstorm", Visibility: "viewer", TTL: 1500, Color: "#c8a464",
				Props: []admin.KV{{K: "heading", V: "NE (47°)"}, {K: "speed", V: "12 km/h"}, {K: "strength", V: "80%"}}}}})
	require.Eventually(t, func() bool { return b.count(".leaflet-sand-pane path") == 2 }, 10*time.Second, 100*time.Millisecond, "the two bands are drawn in the sand pane")
	require.Zero(t, b.count(".leaflet-sand-pane path.leaflet-interactive"), "the sand does not take clicks or hovers")
	b.hover(t, ".mi-wrap")
	require.Eventually(t, func() bool { return strings.Contains(b.textOf(".leaflet-tooltip"), "reaches its end in 25m") }, 5*time.Second, 50*time.Millisecond, "tooltip: %q", b.textOf(".leaflet-tooltip"))
	require.Contains(t, b.textOf(".leaflet-tooltip"), "heading: NE (47°)")
	var tr string
	b.run(t, chromedp.Evaluate(`document.querySelector('.mi-wrap .storm-dir').style.transform`, &tr))
	require.Equal(t, "rotate(47deg)", tr, "the arrow points the way the storm moves")
}

func TestE2EVehicleLinkOpensTheMap(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{{ID: "o1", Kind: "car", Type: "Offroad_02", Owner: "Bob", X: 7500, Z: 7600}}})
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha")))
	b.followLink(t, `a[href*="&x="][href*="/map?"]:not([href*="player="])`)
	b.run(t, chromedp.WaitVisible(`.leaflet-container`))
	require.Eventually(t, func() bool { return b.count(".focus") == 1 && b.focusNearCentre() }, 10*time.Second, 100*time.Millisecond, "the vehicle is marked and in the middle")
	require.Contains(t, b.textOf(".leaflet-tooltip"), "Offroad_02 (owner Bob)")
}

// "Open in vehicle list" in the vehicle menu opens the instance page at the vehicle's row: the list
// scrolls to the row, highlights it and opens its actions. The id holds dots, which a CSS selector
// reads as a class, so the row is found with getElementById, like the page finds it.
func TestE2EMapVehicleOpensItsActions(t *testing.T) {
	t.Parallel()
	e := newEnv(t, api.RoleAdmin)
	useRealAssets(t, e.assets)
	b := newBrowser(t)
	b.run(t, chromedp.Navigate(e.url("/b/main/i/alpha/map")), chromedp.WaitVisible(`.leaflet-container`))
	e.hub.Sync(admin.SyncRequest{Proto: 1, Vehicles: []admin.Vehicle{
		{ID: "n123.456", Kind: "car", Type: "OffroadHatchback", X: 7500, Z: 7600}}})
	require.Eventually(t, func() bool { return b.count(".vm-wrap") == 1 }, 10*time.Second, 100*time.Millisecond,
		"the vehicle is the only one on the map")
	b.run(t, chromedp.Click(`.vm-wrap`))
	require.Eventually(t, func() bool { return strings.Contains(b.menuText(), "Open in vehicle list") }, 5*time.Second, 50*time.Millisecond,
		"the menu opens: %q", b.menuText())
	b.clickMenuItem(t, "Open in vehicle list")
	require.Eventually(t, func() bool {
		found, hl, panel := vehicleRowState(t, b, "n123.456")
		var loc string
		_ = chromedp.Run(b.ctx, chromedp.Evaluate(`location.href`, &loc))
		return strings.HasSuffix(loc, "#vehicle-n123.456") && found && (hl || panel)
	}, 15*time.Second, 100*time.Millisecond, "the list opens at the row, highlighted with its actions open")
}
