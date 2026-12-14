<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Player Map Focus Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Online players on the instance page and in the global player list get a link that opens the map
zoomed on that player. The map says so when the player is connected but not on the map, or is dead.

**Architecture:** The map page takes a new query `?player=<steam id>&name=<name>`. `map.js` waits for the
first `players` stream event, zooms to the player's live marker, marks it, and follows it until the user
drags the map. When the player is not in the list, or is dead, a persistent note on the map says so. The
note clears and the map zooms in when the player appears. The global list learns on which instances a
player is online through a new `online_on` field of `moderation.PlayerSummary`. A Go helper builds the
links for all templates.

**Tech Stack:** Go (net/http, html/template, SQLite via `internal/moderation`), vanilla JS + Leaflet in
`internal/web/static/map.js`, chromedp e2e tests (`-tags e2e`), Sphinx docs.

**Spec:** the user's request of 2026-12-01 (no separate spec document): "On the server and also on the
global player list (for logged in players), add some way to zoom in on the player on the map. For
connected players that are not on the map right now (you can die and not respawn), show an appropriate
message."

**Facts this plan relies on (checked in the code):**

- dzo-admin reports every `PlayerBase` with an identity (`servermods/dzo-admin/.../World.c` `CollectPlayers`).
  A dead player who has not respawned keeps the body and stays in the list with `alive: false`
  (`scripts/test-client.sh` line 1032 waits for exactly that). The map draws that body with a dashed ring.
  Between the respawn and the new character, and while a player loads in, the player is in no list.
- The session history (`player_sessions`, "online" in the global list) is written by `internal/presence`
  from the same mod list. "Online" in the global list can therefore lag a few seconds behind the map.
- No mod change is needed. `make test-client` is not required (no player or vehicle action changes).

## Global Constraints

- `make check` passes before every push (fmt, vet, golangci-lint v2.14.0, reuse, licenses, vulncheck, test-race, e2e, fuzz, coverage ≥ 85%).
- Test first: each task's tests fail before its code exists. No `time.Sleep`; use `require.Eventually`.
- Everything from the URL is untrusted: the map shows `name` only through `textContent`, never `innerHTML`, cut to 80 characters.
- `player` is accepted only when it matches `/^[0-9]{1,20}$/` (the e2e fakes use the short ID `7656`, so do not require 17 digits). A bad value makes the map ignore the parameter: no note, no marker change.
- When `player` is present, the `x`/`z` place link of the same URL is ignored.
- Docs follow ASD-STE100 (short sentences, active voice, present tense); behaviour changes go into the docs in the same commit.
- No new dependency. No configuration option is added.
- Commit prefixes: `web:` (Tasks 1 and 3), `api:` (Task 2). Each commit message ends with
  `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` plus the implementer's own attribution line if their harness adds one.

## Review Focus

1. **The player in a corner of the world**: Leaflet's bounds can stop the map from centring there. The zoom must still put the marker in view. The e2e tests place the player at 7500/7600, as the existing focus tests do, so that the "near centre" check is meaningful (Task 1).
2. **The user pans away while the map follows**: following must stop at the first user drag of the map, or the map fights the user every 5 s (Task 1, `TestE2EMapStopsFollowingAfterADrag`).
3. **The player is dragged (teleport) while followed**: the follow pan must only move the view for an icon in the `idle` state. It must never move the marker or reset a pending drop (Task 1, step 3 rule).
4. **A hostile `name`** (`<img src=x onerror=...>`): it must appear as text in the note and the tooltip (Task 1, `TestE2EMapPlayerNoteEscapes`).
5. **A token scoped to some instances**: `online_on` must not name an instance the token may not see, or the list leaks where a player is (Task 2, `TestPlayersOnlineOnOfARestrictedToken`).

---

### Task 1: The map zooms to a player from a link

**Files:**
- Modify: `internal/web/static/map.js` (new IIFE beside `focusFromLink`, ~line 981; hook in `onPlayers`, ~line 705; `playerIcon`, ~line 599)
- Modify: `internal/web/templates/map.html` (the note element)
- Modify: `internal/web/static/app.css` (`#map-note`, `.pm.target`)
- Modify: `docs/admin-map.rst` (new subsection "Links to a player" after "Links to a place")
- Test: `internal/web/e2e_map_test.go`

**Interfaces:**
- Consumes: the existing `pm` map (steam id → `{m, data, state, ...}`), `ll(p)`, `a`, `still`, `map`, `bindTip`.
- Produces: the URL contract `/b/<backend>/i/<instance>/map?player=<steam id>&name=<name>`, used by Task 3. A DOM element `#map-note` (`<p id="map-note" class="flash err" role="status" hidden></p>`) and the CSS class `target` on the `.pm` root of the wanted player.

**Behaviour (exact copy; `<name>` is the `name` parameter, else `Player <id>`):**

| Situation, judged at every `players` event | Map | Note |
|---|---|---|
| Player in the list, `alive` | zoom in (first time: no animation, zoom `max(getZoom(), log2(2/a))`, as `focusFromLink` does), open its tooltip; later events pan to it while following | hidden |
| Player in the list, not `alive` | zoom to the body, as above | `<name> is dead and has not respawned yet. The marker shows the body.` |
| Player not in the list | unchanged | `<name> is not on the map right now: respawning, still loading in, or no longer on the server. The map zooms to them when they appear.` |

- Nothing is judged before the first `players` event.
- When the player appears after a "not in the list" state, or turns from dead to alive, the map zooms to them again (animated unless `still`). It also starts following again.
- Following: on each `players` event, while following and while the wanted player's entry has `state === 'idle'`, `map.panTo(ll(p), { animate: !still })`. A `dragstart` on the map (a user pan) stops following for the rest of the page's life, except for the re-zoom rule above.
- `playerIcon(p)` adds the class `target` to the `.pm` root when `p.steam_id` is the wanted id. The wanted id is fixed at page load, so the `key` logic of `apply` needs no change.
- `.pm.target .pm-dot` gets a visible ring (for example `box-shadow: 0 0 0 3px var(--flare), 0 0 0 5px var(--edge-dark)`). `#map-note` sits at the bottom centre of the map (`position: absolute; z-index: 1100; bottom: 24px; left: 50%; transform: translateX(-50%); width: min(30rem, calc(100% - 20px))`). It must not use the top position of `#flash`, so a toast never hides it.

- [ ] **Step 1: Write the failing e2e tests** in `internal/web/e2e_map_test.go`

  Generalise `focusNearCentre` to `func (b *browser) nearCentre(sel string) bool` (same 30 px rule) and keep `focusNearCentre` as `return b.nearCentre(".focus")`. Add the helper `func (b *browser) note() (shown bool, text string)`, which reads `#map-note`'s `hidden` and `textContent`.

  - `TestE2EMapZoomsToAPlayer`: `e.hub.Sync(admin.SyncRequest{Proto: 1, Players: []admin.Player{{SteamID: "7656", Name: "alice", Alive: true, X: 7500, Z: 7600}}})`, then navigate to `/b/main/i/alpha/map?player=7656&name=alice`. `require.Eventually`: `b.count(".pm.target") == 1 && b.nearCentre(".pm-wrap")`. The note is not shown.
  - `TestE2EMapFollowsTheWantedPlayer`: as above, then sync alice to `X: 9000, Z: 9100`. `require.Eventually` `b.nearCentre(".pm-wrap")`.
  - `TestE2EMapStopsFollowingAfterADrag`: as above, then drag the empty map with `b.drag(t, ".leaflet-container", ...)` by about 200 px, then sync alice to `X: 9000, Z: 9100`. Wait until the marker's style changes (`b.markerStyle(".pm-wrap")`). Then `require.False(t, b.nearCentre(".pm-wrap"))`.
  - `TestE2EMapSaysAPlayerIsNotOnTheMap`: navigate to `?player=76561198000000099&name=Ghost` (alice is the only player). `require.Eventually` the note is shown, and the text is exactly `Ghost is not on the map right now: respawning, still loading in, or no longer on the server. The map zooms to them when they appear.`. Then sync the players alice plus `{SteamID: "76561198000000099", Name: "Ghost", Alive: true, X: 7500, Z: 7600}`. `require.Eventually`: the note is hidden, `b.count(".pm.target") == 1`, and the target's wrap is near the centre (use the selector `.pm-wrap:has(.pm.target)`).
  - `TestE2EMapSaysAPlayerIsDead`: sync alice `Alive: false, X: 7500, Z: 7600`, navigate `?player=7656&name=alice`. `require.Eventually` the note text is `alice is dead and has not respawned yet. The marker shows the body.` and `b.nearCentre(".pm-wrap")`. Then sync alice `Alive: true, X: 9000, Z: 9100`. `require.Eventually` the note is hidden and `b.nearCentre(".pm-wrap")`.
  - `TestE2EMapPlayerNoteEscapes`: navigate `?player=76561198000000099&name=` + `url.QueryEscape("<img src=x onerror=alert(1)>")`. `require.Eventually` the note text starts with `<img src=x onerror=alert(1)> is not on the map`, and `b.count("#map-note img") == 0`.
  - `TestE2EMapIgnoresABadPlayerLink`: for `player=abc`, `player=`, `player=123456789012345678901` (21 digits) and `player=7656%27`: after `.pm-wrap` appears, `b.count(".pm.target") == 0` and the note is not shown.
  - `TestE2EMapPlayerLinkWinsOverAPlace`: navigate `?player=7656&name=alice&x=100&z=200` (alice at 7500/7600). `require.Eventually` `b.count(".pm.target") == 1`, and `b.count(".focus") == 0`.

- [ ] **Step 2: Run them and see them fail**

  Run: `go test -tags e2e -count=1 -run 'TestE2EMap(ZoomsToAPlayer|FollowsTheWantedPlayer|StopsFollowingAfterADrag|SaysAPlayer|PlayerNoteEscapes|IgnoresABadPlayerLink|PlayerLinkWinsOverAPlace)' ./internal/web/`
  Expected: FAIL (no `.pm.target`, no `#map-note`).

- [ ] **Step 3: Implement** the note element in `map.html` (after `<div id="flash"></div>`), the CSS, and in `map.js` an IIFE `playerFromLink()` that sets a closure variable `want = { id, name, seen: false, follow: true, last: null }` (`last` is `'missing' | 'dead' | 'alive'`), plus a function `seekWanted()` that `onPlayers` calls at its end. `focusFromLink` returns early when the URL has a valid `player` value. A bad `player` value leaves a valid place link working. Add a comment block above the new code in the style of the `focusFromLink` comment that describes the link and the three cases.

- [ ] **Step 4: Run the new tests and the existing map tests**

  Run: `go test -tags e2e -count=1 -race -run '^TestE2EMap' ./internal/web/`
  Expected: PASS, all of them (the old focus tests too).

- [ ] **Step 5: Document** in `docs/admin-map.rst`, after "Links to a place", a subsection "Links to a player". It covers the URL and both parameters, the three cases with the exact note texts, following and how a drag stops it, the reappearance rule, that a bad `player` is ignored, that `player` wins over `x`/`z`, and that the link needs the `view` role like the map. Run `make docs`. Expected: build succeeds without warnings.

- [ ] **Step 6: Commit**

  ```bash
  git add internal/web/static/map.js internal/web/static/app.css internal/web/templates/map.html internal/web/e2e_map_test.go docs/admin-map.rst
  git commit -m "web: the map zooms to a player from a link"
  ```

---

### Task 2: The player list says on which instances a player is online

**Files:**
- Modify: `internal/moderation/players.go` (`PlayerSummary`, `fillSummary`)
- Modify: `internal/api/players.go` (`restrict`)
- Modify: `docs/api.rst` (the `GET /players?...` row, ~line 531)
- Test: `internal/moderation/players_test.go`, `internal/api/players_test.go`

**Interfaces:**
- Produces: `moderation.PlayerSummary.OnlineOn []string` with the JSON tag `online_on,omitempty`. It lists the instances with an open session, most recent session start first (the order of the existing `fillSummary` query). `Online` stays as it is. Because the field is in the embedded `PlayerSummary`, the web client (`apiclient`) and `PlayerRecord` get it without other changes.

- [ ] **Step 1: Write the failing tests**

  - `internal/moderation/players_test.go` `TestPlayerSummaryOnlineOn`: `PlayerJoined` steamA on `alpha` at `t0`, on `beta` at `t0+1m`, `PlayerLeft` beta at `t0+2m`, `PlayerJoined` steamA on `gamma` at `t0+3m`. `Players(ctx, PlayerFilter{})` gives steamA with `OnlineOn == []string{"gamma", "alpha"}` and `Instances == []string{"gamma", "beta", "alpha"}`. A player with no open session has `OnlineOn == nil`.
  - `internal/api/players_test.go` `TestPlayersOnlineOnOfARestrictedToken`: use `playerEnv`, and make steamA also join `beta` through the store (`m.st.PlayerJoined`). A token `e.token(RoleModerator, []string{"alpha"}, false)` gets steamA with `OnlineOn == []string{"alpha"}`, and an all-instances moderator token gets both. Read `playerEnv` first, to know which sessions it already opens, and adjust the expected slices to them.

- [ ] **Step 2: Run them and see them fail**

  Run: `go test ./internal/moderation ./internal/api -run 'TestPlayerSummaryOnlineOn|TestPlayersOnlineOnOfARestrictedToken' -count=1`
  Expected: FAIL to compile (`OnlineOn` undefined).

- [ ] **Step 3: Implement**: append `inst` to `p.OnlineOn` in `fillSummary` when `open`. In `restrict`, filter `p.OnlineOn` with the same predicate as `p.Instances` (clone first, as the code does now).

- [ ] **Step 4: Run the package tests**

  Run: `go test -race ./internal/moderation ./internal/api -count=1`
  Expected: PASS.

- [ ] **Step 5: Document** `online_on` in the `GET /players` row of `docs/api.rst`. Say that it lists the instances the player is on now, newest session first. Say that it names only instances the token may see, and that it is absent for a player who is offline. Run `make docs`.

- [ ] **Step 6: Commit**

  ```bash
  git add internal/moderation/players.go internal/moderation/players_test.go internal/api/players.go internal/api/players_test.go docs/api.rst
  git commit -m "api: the player list names the instances a player is online on"
  ```

---

### Task 3: Links to the player on the map

**Files:**
- Modify: `internal/web/handlers.go` (new func beside `mapLink`, ~line 107), `internal/web/server.go:79` (FuncMap)
- Modify: `internal/web/templates/fragments.html` (`players` define), `internal/web/templates/playerdb.html` (`playerdb` and `player` defines)
- Modify: `docs/web.rst` (the instance page's player table paragraph, ~line 385, and "Players", ~line 447)
- Test: `internal/web/web_test.go`, `internal/web/players_test.go`

**Interfaces:**
- Consumes: the URL contract of Task 1; `PlayerSummary.OnlineOn` of Task 2 (in `playerListView.Players`); `playerView.OnlineOn` (exists).
- Produces: `func playerMapLink(backend, instance, steamID, name string) string` → `"/b/" + url.PathEscape(backend) + "/i/" + url.PathEscape(instance) + "/map?" + url.Values{"player": {steamID}, "name": {name}}.Encode()`. It is registered in the FuncMap as `"playerMapLink"`.

**Markup (Fork Awesome icon `fa-map-marker`):**
- Instance player table (`players` define): the Position cell becomes `<a href="{{playerMapLink $.Backend $.Instance .SteamID .Name}}">x / z</a>`. The last cell gets, before the Actions button, `<a class="btn quiet" href="…same…" title="Show on the map" aria-label="Show {{.Name}} on the map"><i class="fa fa-map-marker" aria-hidden="true"></i></a>`. Phones hide the Position column, so the button is needed. Do not change the column count (the panels use `colspan="5"`).
- Global list (`playerdb` define), "Last seen" cell of an online player: `online` and then, when `.OnlineOn` is not empty, ` on ` and one link per instance, separated by `, `. Each link has the instance name as text, followed by the marker icon, and `title="Show on the map of <instance>"`. Bind `{{$p := .}}` in the `range .Players` so the inner range can reach `$p.SteamID`/`$p.Name`.
- Player page (`player` define), `pstatus` line: after each instance link of "online on", add ` <a href="{{playerMapLink $.Backend $x $d.SteamID $d.Name}}" title="Show on the map" aria-label="Show on the map of {{$x}}"><i class="fa fa-map-marker" aria-hidden="true"></i></a>`.

- [ ] **Step 1: Write the failing tests**

  - `internal/web/web_test.go` `TestPlayerMapLink`: `u, err := url.Parse(playerMapLink("main", "al pha", "76561198000000001", "Fritz <b>&"))`, then `u.Path == "/b/main/i/al%20pha/map"` (use `u.EscapedPath()`), `u.Query().Get("player") == "76561198000000001"`, and `u.Query().Get("name") == "Fritz <b>&"`.
  - `internal/web/web_test.go` `TestPlayersRowsLinkTheMap`: `newEnv(t, api.RoleAdmin)`, `e.get("/b/main/i/alpha/players")`. The body contains `href="/b/main/i/alpha/map?name=%3Cb%3Ealice%3C%2Fb%3E&amp;player=7656"` twice (Position and button; check with `strings.Count`), plus `aria-label="Show &lt;b&gt;alice&lt;/b&gt; on the map"`.
  - `internal/web/players_test.go` `TestPlayerListLinksTheMapOfOnlinePlayers`: `playerSetup(t, api.RoleModerator)`, `seedPlayer` "Online Olga" (webSteam) on alpha, "Gone Gus" joined and left. `/b/main/players`: the body contains `href="/b/main/i/alpha/map?name=Online+Olga&amp;player=`+webSteam+`"` and `title="Show on the map of alpha"`. There is exactly one `/map?` link in the body (Gus has none).
  - `internal/web/players_test.go` `TestPlayerPageLinksTheMap`: same seed. `/b/main/players/`+webSteam contains the same href and `aria-label="Show on the map of alpha"`. The page of Gus contains no `/map?`.

- [ ] **Step 2: Run them and see them fail**

  Run: `go test ./internal/web -run 'TestPlayerMapLink|TestPlayersRowsLinkTheMap|TestPlayerListLinksTheMapOfOnlinePlayers|TestPlayerPageLinksTheMap' -count=1`
  Expected: FAIL (`playerMapLink` undefined).

- [ ] **Step 3: Implement** the helper with a doc comment in the style of `mapLink`, the FuncMap entry, and the three template changes above.

- [ ] **Step 4: Run the web tests and the browser tests of the pages**

  Run: `go test -race ./internal/web -count=1 && go test -tags e2e -count=1 -race -run '^TestE2E(Players|Pages|Map)' ./internal/web/`
  Expected: PASS. A test that asserted the old plain Position text needs its expectation updated, not removed.

- [ ] **Step 5: Document** in `docs/web.rst`. In the instance page's player table paragraph: the position and the map marker button open the map on the player (see :doc:`admin-map`, "Links to a player"). In "Players": an online player shows the instances they are on, each with a link to the map there, and the player page shows the same links. "Online" comes from the mod's player list and can be a few seconds behind the map. Run `make docs`.

- [ ] **Step 6: Run the whole gate**

  Run: `make check`
  Expected: every step passes, and coverage is ≥ 85%.

- [ ] **Step 7: Commit**

  ```bash
  git add internal/web/handlers.go internal/web/server.go internal/web/templates/fragments.html internal/web/templates/playerdb.html internal/web/web_test.go internal/web/players_test.go docs/web.rst
  git commit -m "web: link online players to the map"
  ```
