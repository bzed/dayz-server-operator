<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Vehicle keys, locks and covers Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** From a vehicle on the map, open the action panel of that vehicle in the instance's vehicle list. In that panel, DayZ Expansion vehicles get three new actions: uncover, unlock and unregister the key. Unlock and unregister need an extra confirmation step.

**Architecture:** dzo-admin reports whether an Expansion vehicle is locked and whether it has a paired key, and it runs three new commands. dzo carries them through `admin` (kinds, validation), the API (routes, client, CLI) and the web UI (panel actions, table marks). map.js links to `<instance page>#vehicle-<id>`. rows.js on the instance page scrolls to that row and opens its panel.

**Tech Stack:** Enforce Script (DayZ 1.30, Expansion), Go, html/template + htmx, Leaflet map.js, chromedp e2e.

**Spec:** the user's request (2026-12-20):
> map: add links from the vehicle to the opened actions of the according vehicle in the overview.
> actions in the vehicle overview, for expansion cars: allow to uncover, allow to unlock, allow to unregister the assigned key.
> for the unlock/unregister actions add an extra confirmation step.

**Worktree:** `/home/bzed/workspace/dayz/dzo/dzo-vehicle-keys`, branch `feature/vehicle-keys` (from origin/main b0b0b1f). The submodule `servermods/dzo-admin` is on its own branch `feature/vehicle-keys` (from 495f94f). Every task works there, never in the main checkout.

## Global Constraints

- Follow `AGENTS.md`: `make check` passes, coverage ≥ 85 %, tests first, no `time.Sleep` in tests, SPDX header on new files, gofmt/goimports clean.
- Mod work: load the `dayz-dev` skill and check every class and method with the dayzmake API index (`-m expansion`) before you use it. Do not guess signatures.
- Mod version: `DZOADMIN_VERSION` becomes `0.12.0`. `DZOADMIN_PROTOCOL_VERSION` does not change (the new fields and kinds are additive).
- Feature name the mod announces: `vehicle_keys`. It is announced only under `#ifdef EXPANSIONMODVEHICLE`.
- Command kinds (mod and dzo, exact strings): `vehicle_uncover`, `vehicle_unlock`, `vehicle_unregister_key`.
- New vehicle fields (mod JSON and Go, exact names): `locked` (bool), `keyed` (bool). Both are false for a vehicle without an Expansion lock, and for covered and stored vehicles.
- Permissions: uncover needs `vehicle.repair` (`PermRepair`). Unlock and unregister-key need `vehicle.delete` (`PermDelete`): they take protection away from the owner. No new permission.
- API routes: `POST /api/v1/instances/{instance}/vehicles/{id}/uncover`, `.../unlock`, `.../unregister-key`.
- Web routes: `POST /b/{backend}/i/{instance}/vehicles/{id}/uncover`, `.../unlock`, `.../unregister-key`.
- CLI: `dzo vehicle uncover|unlock|unregister-key <instance> <id>`.
- Copy (exact UI words): action buttons "Uncover", "Unlock…", "Unregister key…"; confirm buttons "Unlock now", "Unregister key now"; cancel buttons "Keep locked", "Keep the key". Map menu item "Open in vehicle list".
- Docs follow ASD-STE100 (short sentences, active voice). `make docs` passes.
- `make test-client` (stable) must pass, and `make test-client ARGS=--expansion` covers the new checks. Never run `--exp`. Give a live-run budget of 3 runs per task; cap the run with the 20G memory limit from the heal-fix work.
- Do not rebuild or re-sign the release PBO outside Task 1.

## Design (frontend-design pass)

The pages already have a firm identity: "survey paper" tokens in `app.css` (`--bg #e7e3d3`, `--ink #1d2321`, `--flare #c23a22`, `--signal #8f6f00`, `--online #2a8553`), Barlow Condensed for headings and Source Sans 3 for text. This change adds no new colour or font. It uses the existing tokens.

- **The memorable thing: the arm step.** "Unlock…" and "Unregister key…" are `<details class="arm">` elements. The summary is the button. When it opens, a box unfolds under it, like a tag that tears off a field form: a dashed top border (`border-top: 2px dashed`), the left edge in `--signal` for unlock (it can be locked again) and `--flare` for unregister (it cannot be undone). The box says what happens in one sentence and names the owner. Then it shows the danger button ("Unlock now") and a quiet button ("Keep locked") that closes the box. Nothing else on the panel changes.
- **Why this and not `hx-confirm`:** Delete already uses the browser's `confirm()`. Admins click that box away by habit. The arm step is a second, deliberate click with the result in front of the admin's eyes, inside the panel, and keyboard-reachable without JS for opening (`<details>`). It needs no `unsafe-eval` (CSP).
- **Key status line:** a `Key` group in the vehicle panel, the same `5.5rem` label column as `.playerpanel .grp`, shows `fa-lock` "Locked" / `fa-unlock` "Unlocked" and "key paired" / "no key". The vehicle table shows a `fa-lock` icon with `title="Locked"` after the owner name when `locked` is true.
- **Motion:** none, except the box opens with the native `<details>` toggle. Respect `prefers-reduced-motion` (no transition is added).
- **Layout of the arm box:**

```
Key      [lock] Locked, key paired
         [Unlock…] [Unregister key…]
         ┆- - - - - - - - - - - - - - - - - - - - - - - - - -┆
         ▌ Anyone can open and drive this CivilianSedan of Bob.
         ▌ Bob's key still locks it again.
         ▌ [Unlock now]  [Keep locked]
```

Review of the design plan against the brief: the first idea was a modal dialog with a typed confirmation. That is the default of every admin UI and it hides the panel the admin is reading. The inline tag keeps the context, matches the paper form identity, and stays one element. Kept.

## Review Focus

1. **A covered vehicle's id changes on uncover.** The cover id disappears and the car appears with a new id. Expected: the uncover result names the new id; the panel shows "Uncovered" and the list shows the car on the next poll. Test: Task 4 handler test and Task 6 live check.
2. **An older mod (no `vehicle_keys`).** Expected: the panel does not show the Key group or Uncover; the API answers 409 "the dzo-admin mod of this instance does not report vehicle keys; update it". Test: Task 3 API test, Task 4 panel test.
3. **Unlock of a vehicle that is not locked, unregister of one with no key.** Expected: the buttons are not offered; a forged request gets the mod's error ("the vehicle is not locked", "the vehicle has no key") as an error flash. Test: Task 1 (mod), Task 4 template test.
4. **Map link to a vehicle that is gone by the time the list loads** (deleted, uncovered, despawned). Expected: a note "This vehicle is no longer reported." instead of nothing. Test: Task 5 e2e.
5. **Vehicle ids with dots and other characters in the hash** (`n123.456`, `g1.2.3.4`). Expected: the row is found (`getElementById(decodeURIComponent(...))`, no CSS selector). Test: Task 5 e2e with id `n123.456`.

---

### Task 1: dzo-admin 0.12.0 — report locks and keys, run uncover/unlock/unregister (Sonnet)

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c` (fields `locked`, `keyed` on `DZOAdminVehicle`; kinds in the comment of `DZOAdminCommand.kind`)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c` (`0.12.0`)
- Create: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Keys.c` (class `DZOAdminKeys`, everything under `#ifdef EXPANSIONMODVEHICLE`)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/World.c` (`CollectVehicles` fills `locked`/`keyed`)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/5_Mission/DZOAdmin/Service.c` (feature `vehicle_keys`, dispatch of the three kinds)
- Modify: `servermods/dzo-admin/README.md` (protocol: fields, kinds, feature, errors)

**Interfaces:**
- Produces (JSON): vehicle `locked`, `keyed`; feature `vehicle_keys`; kinds `vehicle_uncover`, `vehicle_unlock`, `vehicle_unregister_key` with the vehicle id in `vehicle`. Success of uncover returns `info` = `uncovered as <new id>`.
- Errors (exact strings): `vehicle not found`, `the vehicle has no Expansion lock`, `the vehicle is not locked`, `the vehicle has no key`, `the vehicle is not covered`, `the cover could not be restored` (RestoreFromFile failed).

- [ ] **Step 1:** Look up and note in the commit message: `CarScript.GetExpansionVehicle()`, `ExpansionVehicle.IsLocked()`, `HasKey()`, `Unlock(ExpansionCarKey)`, `ResetKeyPairing()`, `ExpansionVehicleCover`, `ExpansionEntityStoragePlaceholder.Expansion_GetEntityStorageFileName()`, `ExpansionEntityStorageModule.RestoreFromFile(...)`, and `ExpansionActionRestoreEntity.Expansion_OnFinishProgressServer` (the reference for uncover). Check the uncover action's conditions (`ExpansionActionUncoverVehicle.ActionCondition`) and keep the server-side ones that protect the game.
- [ ] **Step 2: `DZOAdminKeys.Fill(CarScript c, DZOAdminVehicle v)`** sets `v.locked = ev.IsLocked()` and `v.keyed = ev.HasKey()` when `c.GetExpansionVehicle()` is not null. Call it from `CollectVehicles`.
- [ ] **Step 3: `static string DZOAdminKeys.Unlock(DZOAdminCommand c)`**: find the car with `DZOAdminWorld.FindVehicle`; no Expansion vehicle → `the vehicle has no Expansion lock`; not `IsLocked()` → `the vehicle is not locked`; else `ev.Unlock(null)` (a null key passes Expansion's pairing check and sets UNLOCKED, with `OnUnlocked`). Verify that in the source before relying on it.
- [ ] **Step 4: `static string DZOAdminKeys.UnregisterKey(DZOAdminCommand c)`**: same lookup; not `HasKey()` → `the vehicle has no key`; else `ev.ResetKeyPairing()` (lock state NOLOCK, owner reset).
- [ ] **Step 5: `static string DZOAdminKeys.Uncover(DZOAdminCommand c, out string info)`**: find the `ExpansionVehicleCover` whose `DZOAdminWorld.VehicleId(cover)` equals `c.vehicle` in `ExpansionEntityStoragePlaceholder.s_Expansion_AllPlaceholders`; none → `the vehicle is not covered`. Restore the way `Expansion_OnFinishProgressServer` does (placeholder to 0 0 0 during restore, same height offset, delete the placeholder, keep position and orientation; on failure put the placeholder back and return `the cover could not be restored`). Then `DZOAdminWorld.SyncVehicle(entity)`. `info = "uncovered as " + DZOAdminWorld.VehicleId(entity)`.
- [ ] **Step 6:** Service.c: `s.features.Insert("vehicle_keys")` under `#ifdef EXPANSIONMODVEHICLE` next to the other features; dispatch the three kinds under the same `#ifdef` (without it they fall to `unknown command kind`).
- [ ] **Step 7:** Build and boot: `dayz-mod-pack.sh build` (or `pbo_build`), boot a local stable server with and without Expansion (dayz-dev `testing/local-server.md`, free ports, own tree) and check the script log has no compile error and `[DZOAdmin] loaded, version 0.12.0`. One server at a time.
- [ ] **Step 8:** README protocol section. Commit in the submodule: `mod: report Expansion locks and keys, uncover, unlock and unregister keys (0.12.0)`.

### Task 2: admin — kinds, fields, feature, validation, audit (Qwen 4)

**Files:**
- Modify: `internal/admin/proto.go`, `internal/admin/hub.go`, `internal/serve/feed.go`
- Test: `internal/admin/proto_test.go` (or the hub test file that covers `validate`), `internal/serve/feed_test.go`

**Interfaces:**
- Produces: `admin.KindVehicleUncover = "vehicle_uncover"`, `admin.KindVehicleUnlock = "vehicle_unlock"`, `admin.KindVehicleUnregisterKey = "vehicle_unregister_key"`, `admin.FeatureVehicleKeys = "vehicle_keys"`; `Vehicle.Locked Flag \`json:"locked,omitempty"\``, `Vehicle.Keyed Flag \`json:"keyed,omitempty"\`` (comments: DayZ Expansion, feature vehicle_keys).

- [ ] **Step 1: Failing tests** for the hub's command check: `TestValidateVehicleUncoverNeedsACoveredVehicle` (id of a listed covered vehicle → ok; id of a listed uncovered vehicle → error containing `not covered`; empty id → error), `TestValidateVehicleUnlockRefusesCovered` (covered → error containing `covered`; same for `vehicle_unregister_key`), and a JSON decode test that a mod vehicle `{"locked":true,"keyed":true}` sets both flags. Feed test: the three kinds are audited like `vehicle_flip`.
- [ ] **Step 2:** Run `go test ./internal/admin/ ./internal/serve/` → FAIL.
- [ ] **Step 3:** Implement the constants and fields; extend the `validate` switch in `hub.go` next to `KindVehicleMove` (an id that the hub does not list passes for unlock/unregister, the mod answers `vehicle not found`; for uncover an unlisted id passes too). Add the three kinds to the audit map in `serve/feed.go:42`.
- [ ] **Step 4:** Tests pass; `make lint`.
- [ ] **Step 5:** Commit `admin: vehicle lock and key fields, uncover, unlock and unregister-key commands`.

### Task 3: API, client, CLI (Qwen 4)

**Files:**
- Modify: `internal/api/server.go` (routes beside `flip`, handlers `uncover`, `unlock`, `unregisterKey`, helper `featureReady`), `internal/apiclient/client.go`, `cmd/dzo/player.go` (vehicle subcommands)
- Modify: `docs/api.rst`, `docs/cli.rst`
- Test: `internal/api/vehicles_test.go`, `internal/apiclient/client_test.go`, the CLI test file next to `player.go`

**Interfaces:**
- Consumes: Task 2 kinds and `FeatureVehicleKeys`.
- Produces: `func (c *Client) Uncover(ctx context.Context, name, vehicle string) (api.ActionResult, error)`, `Unlock(...)`, `UnregisterKey(...)` with the same signature as `Flip`.

- [ ] **Step 1: Failing tests:** `TestVehicleKeyActionsSendTheCommands` (each route sends its kind with the path id; audit entry kind matches), `TestVehicleKeyActionsNeedTheFeature` (hello without `vehicle_keys` → 409 with body containing `does not report vehicle keys; update it`; offline → the offline status), `TestVehicleKeyActionsPermissions` (a role with `vehicle.repair` but not `vehicle.delete`: uncover 200-path, unlock and unregister-key 403). Client tests against an httptest server for the three methods. CLI tests: `dzo vehicle unlock t1 n1.2` prints the result like `flip`.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Generalise `storedVehicleReady` into `featureReady(w http.ResponseWriter, c *call, feature, what string) bool` (message `the dzo-admin mod of this instance does not report <what>; update it`); keep `storedVehicleReady` as a call of it with `admin.FeatureGarage, "the garage"`. Routes: uncover `PermRepair`, unlock and unregister-key `PermDelete`. Audit targets: the vehicle id.
- [ ] **Step 4:** docs: the three routes in `docs/api.rst` (permission, feature, errors, the new id in the uncover result), the three commands in `docs/cli.rst`, and `locked`/`keyed` in the vehicle object description. `make docs`.
- [ ] **Step 5:** Tests pass. Commit `api: uncover, unlock and unregister-key routes, client and CLI`.

### Task 4: web — panel actions with the arm step, table marks (Qwen 4)

**Files:**
- Modify: `internal/web/server.go` (routes), `internal/web/handlers.go` (`actUncover`, `actUnlock`, `actUnregisterKey`), the data of the vehicle panel and list (a `Keys bool` = `Hello.Has(admin.FeatureVehicleKeys)`)
- Modify: `internal/web/templates/fragments.html` (`vehicles`, `vpanel`), `internal/web/static/app.css` (`.arm`), `internal/web/static/rows.js` (`[data-disarm]` closes its `details`)
- Modify: `docs/web.rst`
- Test: `internal/web/vehicles_test.go`, `internal/web/e2e_vehicles_test.go`

**Interfaces:**
- Consumes: Task 3 client methods, Task 2 fields.
- Produces: rows carry `id="vehicle-{{.ID}}"` (both tables) — Task 5 relies on it; the Actions button of every row keeps `data-rowpanel`.

- [ ] **Step 1: Failing tests (template/handler):** covered row now has an Actions button; its panel shows only "Uncover" (with `Can.Repair` and `Keys`). A locked keyed car shows the Key group "Locked, key paired", "Unlock…" and "Unregister key…" (with `Can.Delete`); unlocked keyed: only "Unregister key…"; no key, not locked: Key group "no key", no buttons; `Keys` false: no Key group and no Uncover. Rows have `id="vehicle-<id>"`; the table shows `fa-lock` with `title="Locked"` for a locked vehicle. Handler: an uncover result `uncovered as n9.9` shows in the flash.
- [ ] **Step 2: Failing e2e tests:** `TestE2EVehicleUnlockNeedsTheArmStep` (click "Unlock…": no command yet; the box shows the owner's name; click "Keep locked": box closed, no command; open again, click "Unlock now": one `vehicle_unlock` command with the id), `TestE2EVehicleUnregisterKeyNeedsTheArmStep` (same with "Keep the key"/"Unregister key now", kind `vehicle_unregister_key`), `TestE2EVehicleUncoverSendsTheCommand`.
- [ ] **Step 3:** Implement as in the Design section. Arm box copy: unlock — "Anyone can open and drive this {{Type}}{{if Owner}} of {{Owner}}{{end}}. The key still locks it again."; unregister — "The key{{if Owner}} of {{Owner}}{{end}} no longer opens this {{Type}}, and the lock goes. This cannot be undone." Buttons inside the arm box: `button.danger` with `hx-post` (no `hx-confirm`), `button.quiet[data-disarm][type=button]`. CSS: `.arm > div { border-top: 2px dashed var(--line); border-left: 5px solid var(--signal); padding: .5rem .75rem; margin-top: .4rem; background: var(--bg); }`, `.arm.final > div { border-left-color: var(--flare); }`, summary styled as the existing `button` (reuse its rules, `list-style: none`, hide the marker).
- [ ] **Step 4:** docs/web.rst: the Key group, the arm step, the permissions, the older-mod case.
- [ ] **Step 5:** `go test ./internal/web/` and `make e2e` pass. Commit `web: uncover, unlock and unregister the key of Expansion vehicles`.

### Task 5: map link to the vehicle's actions (Qwen 4)

**Files:**
- Modify: `internal/web/static/map.js` (`vehicleSpec`, both the covered and the normal branch, and the garage branch if it has a menu), `internal/web/static/rows.js` (`jumpToVehicle`), `internal/web/templates/instance.html` (`<p id="vehicle-note" class="flash err" hidden></p>` above the vehicles poll)
- Modify: `docs/admin-map.rst`, `docs/web.rst`
- Test: `internal/web/e2e_map_test.go`, `internal/web/e2e_vehicles_test.go`

**Interfaces:**
- Consumes: Task 4 row ids `vehicle-<id>` and `data-rowpanel` buttons.

- [ ] **Step 1: Failing e2e tests:** `TestE2EMapVehicleOpensItsActions` (open the vehicle menu on the map, click "Open in vehicle list": the instance page loads with `#vehicle-n123.456`, the row is highlighted and its panel is open), `TestE2EVehicleLinkToAGoneVehicleSaysSo` (instance page with `#vehicle-gone`: `#vehicle-note` shows "This vehicle is no longer reported.").
- [ ] **Step 2:** Implement: map menu item `{ label: 'Open in vehicle list', run: function () { location.href = base + '#vehicle-' + encodeURIComponent(v.id); } }` before the `'-'` separator (and in the covered menu). rows.js: generalise `jumpToPlayer` into one function for the prefixes `#player-` (table `/players`, note `player-note`, "This player is not online.") and `#vehicle-` (table `/vehicles`, note `vehicle-note`, "This vehicle is no longer reported."); for a vehicle row also click its `[data-rowpanel]` button once. Use `decodeURIComponent` on the hash before `getElementById`.
- [ ] **Step 3:** Docs: the menu item in `docs/admin-map.rst`; the link target in `docs/web.rst`.
- [ ] **Step 4:** `make e2e` passes. Commit `web: the map opens a vehicle's actions in the vehicle list`.

### Task 6: live checks in test-client (Sonnet)

**Files:**
- Modify: `testmods/dzo-garage-probe/src/DZOGarageProbe/scripts/5_Mission/...` (at mission start, with Expansion: spawn a locked, key-paired Expansion-capable car and a covered vehicle at fixed spots near 7600/7500; log `DZO-PROBE keys car=<id> cover=<id>`)
- Modify: `scripts/test-client.sh` (`--expansion` stage)

- [ ] **Step 1:** Look up how Expansion pairs a key and covers a vehicle (`ExpansionCarKey.PairToVehicle`, `ExpansionVehicle.PairKey`, the cover action) and do the same in the probe.
- [ ] **Step 2:** Checks (verdict lines): the car is listed `locked` and `keyed`; `dzo vehicle unlock` → `locked` false; `dzo vehicle unregister-key` → `keyed` false and no owner; `dzo vehicle uncover <cover id>` → the cover is gone and a vehicle of its class is within 5 m; the hello lists `vehicle_keys`.
- [ ] **Step 3:** Run `make test-client ARGS=--expansion` and `make test-client` (stable). Budget: 3 runs in all. Report the verdict lines.
- [ ] **Step 4:** Commit `test-client: live checks for vehicle keys, locks and covers`.

### Task 7: bump the submodule, final checks (Claude)

- [ ] `make check` in the worktree; the submodule pointer on the dzo-admin branch commit; commit `servermods: dzo-admin 0.12.0 (vehicle keys, locks and covers)` with "make test-client passed" in the message.
- [ ] Whole-branch review. Push and PRs only when the user asks (dzo-admin first).
