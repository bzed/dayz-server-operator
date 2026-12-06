<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Base Actions Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Territory flags list their Expansion members and get actions — charge codelock batteries, add/remove members, and a name-confirmed, batched destroy of everything in the territory radius — in the mod, API, CLI and web.

**Architecture:** dzo-admin (Enforce Script, submodule `servermods/dzo-admin`) reports members as flag-marker props and runs four new command kinds; the destroy is a self-paced job on the game's call queue. dzo adds the command kinds to `internal/admin`, routes and permissions to `internal/api`, client methods, `dzo flag` subcommands, and a base panel in `internal/web`.

**Tech Stack:** Go 1.x, cobra, html/template + htmx, SQLite (untouched), Enforce Script (DayZ 1.30 + Expansion), dayzmake.

**Spec:** `docs/superpowers/specs/2026-12-07-base-actions-design.md` — read it first; it defines the destroy scope and the wire format.

## Global Constraints

- AGENTS.md rules apply: tests first, `make check` green, total coverage ≥ 85%, ASD-STE100 docs in the same commit, conventional prefixes (`mod:`, `admin:`, `api:`, `web:`, `cli:`, `docs:`).
- Mod: load the `dayz-dev` skill; check every class/method with `dayzmake api` / the MCP `api_class`/`api_find` (`mods=expansion`) before use. Never guess signatures.
- Mod version `0.10.0` (`Version.c` `DZOADMIN_VERSION`); `DZOADMIN_PROTOCOL_VERSION` stays `1` (only additive fields).
- Hello feature name: `base_actions`. Command kinds: `flag_charge`, `territory_member_add`, `territory_member_remove`, `base_destroy`. Feed kind: `base_destroyed`.
- Marker props on a territory flag: `member` = `"<BI GUID> <rank int> <name>"` (one per member), `territory_id`, `destroying` (remaining count, only while a job runs).
- Destroy constants in the mod: `DESTROY_BATCH = 20`, `DESTROY_INTERVAL_MS = 1000`.
- Radius of charge and destroy: Expansion `TerritorySize` for a flag with a territory, else vanilla `GameConstants.REFRESHER_RADIUS` (60 m). Charge and destroy work on every flag; members and member edits need an Expansion territory. Destroy confirm = territory name, or the flag id (marker id) for a flag without territory.
- Permissions: `PermTerritoryEdit = "territory.edit"` (operator, admin); `PermBaseDestroy = "base.destroy"` (admin only). Charge uses the existing `PermRaise`.
- Never delete an occupied vehicle (DZG-3111) or a dead `PlayerBase` that still has an identity. No `force` anywhere.
- Large temporary content goes to `/var/tmp`, never `$HOME`. One local DayZ server at a time; `make test-client` needs MemoryMax=16G.
- Do not run `make test-client ARGS=--exp`.

## Review Focus

- **Destroy with a living player standing in the base** — their worn/held gear must survive (only `GetHierarchyParent() == null` items go). Pinned by a test-client check in Task 7.
- **Destroy confirm with surrounding spaces or wrong case** — trimmed exact match only; `"bob's keep"` for `"Bob's Keep"` is refused with 400; a plain flag is confirmed with its id. Test in Task 4.
- **A second destroy of the same flag while one runs** — the mod refuses ("already being destroyed"); the API passes the mod's message through. Mod check in Task 2, test-client in Task 7.
- **Member add of an unknown/invalid Steam ID or one already a member** — invalid → 400 before anything is queued; already a member → mod refusal surfaces. Tests in Tasks 3/4.
- **Removing the owner** — refused by the mod ("the owner cannot be removed"); the web shows no remove button on the owner row. Tests in Tasks 2 (mod), 6 (web).

---

### Task 1: Mod — members on the flag marker, charge, member edits

Work in the submodule on branch `feature/base-actions` (`git -C servermods/dzo-admin switch -c feature/base-actions origin/main`).

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c` (`DZOAdminCommand`: add `string guid;`, kind comment)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Flags.c` (props `member`, `territory_id`; `FindFlag(string id)` helper)
- Create: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Bases.c` (class `DZOAdminBases`)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/5_Mission/DZOAdmin/Service.c` (dispatch, feature `base_actions` under `#ifdef EXPANSIONMODBASEBUILDING`)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c` (`0.10.0`), `servermods/dzo-admin/README.md`

**Interfaces:**
- Produces (wire): props and command kinds from Global Constraints; result messages exactly:
  - charge ok: `charged N batteries; M codelocks without battery`
  - errors: `flag not found`, `flag has no territory` (member kinds only), `already a member`, `not a member`, `the owner cannot be removed`
- Produces (script): `static TerritoryFlag DZOAdminFlags.FindFlag(string id)`; `static float DZOAdminBases.Radius(TerritoryFlag f)`; `static string DZOAdminBases.Charge(DZOAdminCommand c)`, `MemberAdd(c)`, `MemberRemove(c)`; `static void DZOAdminBases.TargetsInRadius(TerritoryFlag f, float radius, out array<Object> objs)` shared with Task 2.

- [ ] **Step 1:** Look up and note (in the commit message) every API used: `ExpansionTerritory.GetTerritoryMembers/AddMember/RemoveMember/IsMember/GetMember/GetTerritoryID`, `ExpansionTerritoryMember.GetID/GetName/GetRank`, `ExpansionTerritoryModule.s_Instance` / `UpdateClient(int)`, `GetExpansionSettings().GetTerritory().TerritorySize`, `DigitalCodeLock.HasBattery/GetBattery`, `GetCompEM().SetEnergy0To1`, `GetObjectsAtPosition3D`, `GetInventory().AttachmentCount/GetAttachmentFromIndex`.
- [ ] **Step 2:** `Flags.c`: replace the loop in `Raise` with `FindFlag`; in `Collect` (inside the `#ifdef`) add `territory_id` and one `member` prop per member (`guid + " " + rank.ToString() + " " + name`).
- [ ] **Step 3:** `Bases.c`: `Radius` per Global Constraints (the Expansion part under `#ifdef EXPANSIONMODBASEBUILDING`). `Charge` collects objects in `Radius(f)` (x/z distance ≤ radius), walks each `EntityAI`'s attachments (buildings included), counts `DigitalCodeLock`s, fills those with a battery. `MemberAdd` / `MemberRemove` per spec, then `UpdateClient(territory.GetTerritoryID())`. Try a modded `ExpansionTerritoryModule` method that calls `Send_UpdateClient(id, null, identity)` for a removed online member; if `private` blocks it, leave a comment and skip.
- [ ] **Step 4:** Dispatch `flag_charge` in `Service.c` for every server and the two member kinds inside `#ifdef EXPANSIONMODBASEBUILDING`; insert feature `base_actions` unconditionally, bump version, README: kinds, props, feature, messages.
- [ ] **Step 5:** Build the PBO and boot a local server with Expansion per the `dayz-dev` skill (`testing/local-server.md`, tree under `/var/tmp`, free ports). Expected: script module counts as with 0.9.1, `[DZOAdmin] features:` lists `base_actions`, no script errors in the RPT.
- [ ] **Step 6:** Commit in the submodule: `mod: territory members, codelock charge and member edits`.

### Task 2: Mod — batched base destroy

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Bases.c` (class `DZOAdminDestroyJob`, `DZOAdminBases.Destroy`)
- Modify: `.../3_Game/DZOAdmin/Proto.c` (feed kind comment), `.../4_World/DZOAdmin/Feed.c` (a `BaseDestroyed(string name, int count, vector pos)` sender), `.../4_World/DZOAdmin/Flags.c` (prop `destroying`), `Service.c` (dispatch `base_destroy`), README

**Interfaces:**
- Consumes: `FindFlag`, `TargetsInRadius` (Task 1).
- Produces: result `destroying N objects`; errors `confirmation does not match`, `already being destroyed`, `flag not found`; feed event `base_destroyed` (`text` = name, `object` = deleted count as string, `has_pos` + flag position); static `int DZOAdminBases.Remaining(string flagId)` (−1 when no job) used by `Collect`.

- [ ] **Step 1:** `Destroy(c)` (dispatched for every server, not only Expansion): checks in this order: flag, `c.text ==` the territory name (flag with territory) or `FlagId(f)` (flag without), no running job. Radius `Radius(f)`. Collect targets by the spec's scope (ItemBase at hierarchy root; dead `DayZCreature`/`ZombieBase`; dead `PlayerBase` with `GetIdentity() == null`; `CarScript`/`MotorbikeScript`/`BoatScript` without crew; `DigitalCodeLock` attachments of `BuildingBase`), excluding the flag; sort into the spec's order; append the flag last.
- [ ] **Step 2:** Job ticks with `GetGame().GetCallQueue(CALL_CATEGORY_SYSTEM).CallLater(Tick, DESTROY_INTERVAL_MS, true)`; each tick deletes up to `DESTROY_BATCH`, re-checking each target (null, crew, identity) and skipping it if it no longer qualifies; on the last one removes the call, drops the job and sends `base_destroyed`. Jobs live in a `static ref map<string, ref DZOAdminDestroyJob>` keyed by flag id.
- [ ] **Step 3:** `Collect` adds prop `destroying` with `Remaining(id)` when ≥ 0.
- [ ] **Step 4:** Local boot as in Task 1 Step 5: no script errors. Settle the open builder question "codelock on a map door: `ObjectDelete` or `UnlockOnServer` first" with a placed lock (or note it for Task 7).
- [ ] **Step 5:** Commit in the submodule: `mod: destroy a base in batches (dzo-admin 0.10.0)`.

### Task 3: dzo admin — command kinds, validation, feature, feed kind

**Files:**
- Modify: `internal/admin/proto.go` (kinds, `Command.GUID`, `FeatureBaseActions`), `internal/admin/hub.go` (validation near `case KindFlagRaise`), `internal/admin/feed.go` (kind, category "flags", text), `internal/serve/feed.go` (action list), `internal/web/events.go` + `internal/web/templates/events.html` (icon `bomb`, "destroyed base <name> (<n> objects)")
- Test: `internal/admin/hub_test.go`, `internal/admin/feed_test.go`, `internal/web/events_test.go`

**Interfaces:**
- Produces: `KindFlagCharge = "flag_charge"`, `KindTerritoryMemberAdd = "territory_member_add"`, `KindTerritoryMemberRemove = "territory_member_remove"`, `KindBaseDestroy = "base_destroy"`, `FeatureBaseActions = "base_actions"`, `FeedBaseDestroyed = "base_destroyed"`, `Command.GUID string \`json:"guid,omitempty"\``.

- [ ] **Step 1: Failing tests** `TestValidateBaseActions` (table): `flag_charge` without flag → error containing `flag`; member add with GUID `"x"` → error containing `guid`; member add with a `moderation.DeriveBIGUID("76561198000000000")` GUID, flag, text → nil; `base_destroy` with empty text → error; with text → nil. `TestFeedBaseDestroyedText`: event `{Kind:"base_destroyed", Text:"Bob's Keep", Object:"42"}` renders `destroyed base Bob's Keep (42 objects)` and belongs to category `flags`.
- [ ] **Step 2:** Run `go test ./internal/admin/ ./internal/web/ -run 'BaseActions|BaseDestroyed'` → FAIL.
- [ ] **Step 3:** Implement. GUID check: `moderation.ValidBIGUID` — if `internal/admin` must not import `moderation` (check existing imports), copy the 44-char/`=`/base64url check into `admin/util.go`.
- [ ] **Step 4:** Tests pass; `make lint`.
- [ ] **Step 5:** Commit `admin: base action commands and the base_destroyed feed kind`.

### Task 4: dzo api + apiclient — members, routes, permissions

**Files:**
- Modify: `internal/api/bases.go` (`BaseMember`, `Base.Members`, `Base.TerritoryID`, `Base.Destroying`; parse `member`, `territory_id`, `destroying`; resolve member Steam IDs with the owners' `PlayersByBIGUIDs` call), `internal/api/server.go` (routes, handlers), `internal/api/tokens.go` (perms, roles), `internal/apiclient/client.go`
- Test: `internal/api/bases_test.go`, `internal/apiclient/client_test.go`

**Interfaces:**
- Consumes: Task 3 constants.
- Produces:
  ```go
  type BaseMember struct {
      GUID    string `json:"guid"`
      SteamID string `json:"steam_id,omitempty"`
      Name    string `json:"name"`
      Rank    string `json:"rank"` // owner | moderator | member (ranks 2, 1, 0)
  }
  // Base gains: Members []BaseMember `json:"members,omitempty"`; TerritoryID int `json:"territory_id,omitempty"`; Destroying int `json:"destroying,omitempty"`
  func (c *Client) ChargeFlag(ctx context.Context, inst, flag string) (api.ActionResult, error)
  func (c *Client) AddTerritoryMember(ctx context.Context, inst, flag, steamID string) (api.ActionResult, error)
  func (c *Client) RemoveTerritoryMember(ctx context.Context, inst, flag, guid string) (api.ActionResult, error)
  func (c *Client) DestroyBase(ctx context.Context, inst, flag, confirm string) (api.ActionResult, error)
  ```
  Routes: `POST .../flags/{id}/charge` (PermRaise), `POST .../flags/{id}/members` `{"steam_id"}` (PermTerritoryEdit), `DELETE .../flags/{id}/members/{guid}` (PermTerritoryEdit), `POST .../flags/{id}/destroy` `{"confirm"}` (PermBaseDestroy). Audit action names = the kind names.

- [ ] **Step 1: Failing tests:**
  - `TestBasesListMembers`: a flag marker with props `member`=`"<guidA> 2 Bob"`, `"<guidB> 0 Al Ice"` (name with a space) and a known player for guidB → `Members == [{guidA,"", "Bob","owner"}, {guidB,"7656…","Al Ice","member"}]`; a malformed `member` prop (`"onlyguid"`) is skipped.
  - `TestBaseActionsNeedFeature`: without `base_actions` in the hello, each of the four routes → 409 with the spec's message.
  - `TestDestroyConfirm`: territory "Bob's Keep": `confirm:"  Bob's Keep "` → command queued with `Text == "Bob's Keep"`; `"bob's keep"` → 400 `confirm does not match the territory name`; a flag marker without `territory` prop, id `f1.2.3.4`: `confirm:"f1.2.3.4"` → queued, `"Flag"` → 400 `confirm does not match the flag id`; unknown flag id → 404.
  - `TestMemberAddDerivesGUID`: `steam_id:"76561198000000000"` → queued command `GUID == DeriveBIGUID(...)`, `SteamID` set, `Text` = the known player's name (or the Steam ID when unknown); `steam_id:"abc"` → 400.
  - `TestBaseActionPermissions`: operator token → destroy 403, members 2xx; admin → destroy 2xx.
  - apiclient: one test per method checking method, path and body against an `httptest` server.
- [ ] **Step 2:** Run `go test ./internal/api/ ./internal/apiclient/` → FAIL.
- [ ] **Step 3:** Implement. A helper `baseActionReady(w, c) bool` mirrors `storedVehicleReady`. The destroy handler finds the flag marker (source `flags`, id) in the hub's markers and compares `strings.TrimSpace(confirm)` to its `territory` prop.
- [ ] **Step 4:** Tests pass; `make lint`.
- [ ] **Step 5:** Docs: `docs/api.rst` (routes, bodies, errors, `members`/`territory_id`/`destroying` fields, `base_destroyed`), permission tables (grep `flag.raise` in `docs/` and add the two perms there). `make docs`.
- [ ] **Step 6:** Commit `api: territory members, codelock charge, member edits and base destroy`.

### Task 5: CLI — `dzo flag` subcommands

**Files:**
- Modify: `cmd/dzo/player.go` (`newFlagCmd`), `docs/cli.rst`
- Test: `cmd/dzo/admin_test.go` (follow the existing flag raise test pattern)

**Interfaces:**
- Consumes: Task 4 client methods and `apiclient.Client.Bases`.
- Produces: `dzo flag charge <instance> <id>`, `dzo flag members <instance> <id>` (one line per member: `rank  name  steam_id|guid`), `dzo flag member-add <instance> <id> <steamid>`, `dzo flag member-remove <instance> <id> <guid>`, `dzo flag destroy <instance> <id> --confirm <name>` (required flag; without it: error `--confirm needs the territory name`).

- [ ] **Step 1: Failing tests** for each subcommand against a fake API: right path/body; `destroy` without `--confirm` fails before any request; `members` of an unknown flag → error `flag <id> not found`.
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement. **Step 4:** Pass; `make docs` (cli help pages).
- [ ] **Step 5:** Commit `cli: dzo flag charge, members, member-add, member-remove and destroy`.

### Task 6: Web — base panel, buttons, destroy dialog

**Files:**
- Modify: `internal/web/bases.go` (`basePanel` handler, `basePanelView`), `internal/web/server.go` (routes), `internal/web/handlers.go` (act funcs), `internal/web/perms.go` (`can.TerritoryEdit`, `can.BaseDestroy`), `internal/web/templates/fragments.html` (`bases` rows clickable for flags; `bpanel`; State `destroying, N left`), the static JS that wires dialogs (enable-on-match), `internal/web/static/map.js` (flag menu *Charge codelocks*), `docs/web.rst`
- Test: `internal/web/bases_test.go`, `internal/web/e2e_pages_test.go`

**Interfaces:**
- Consumes: Task 4 types and client methods.
- Produces routes: `GET {inst}/bases/{id}/panel`, `POST {inst}/flags/{id}/charge`, `POST {inst}/flags/{id}/members` (form `steam_id`), `POST {inst}/flags/{id}/members/{guid}/remove`, `POST {inst}/flags/{id}/destroy` (form `confirm`).

- [ ] **Step 1: Failing tests:**
  - `TestBasePanelListsMembers`: panel shows each member name (linked when Steam ID known), rank, a remove button for non-owners only.
  - `TestBasePanelActionsByRole`: operator sees Raise, Charge, member add/remove, **no** Destroy; admin sees Destroy with a dialog whose input has `data-confirm-name="Bob's Keep"` (escaped) and a disabled submit.
  - `TestBasePanelNoTerritory`: a plain flag shows Raise, Charge, the radius "60 m", no members section, and (admin) Destroy whose dialog asks for the flag id (`data-confirm-name="f1.2.3.4"`).
  - `TestBasesStateDestroying`: `Destroying: 37` → State cell `destroying, 37 left`.
  - `TestDestroyPostsConfirm`: POST form `confirm` reaches the fake API body unchanged.
  - e2e `TestE2EBaseDestroyButtonEnablesOnExactName`: typing `bob's keep` keeps the button disabled, `Bob's Keep` enables it.
- [ ] **Step 2:** Run → FAIL. **Step 3:** Implement (all text through `html/template`; CSRF via the existing `act` path). **Step 4:** Pass, `make e2e`.
- [ ] **Step 5:** `docs/web.rst`: the panel, every button, who sees it, the destroy dialog, what destroy deletes and keeps (copy the spec's scope), batching and progress. `make docs`.
- [ ] **Step 6:** Commit `web: base panel with members, charge, member edits and destroy`.

### Task 7: Live checks, mod release wiring, final verification

**Files:**
- Modify: `scripts/test-client.sh`, `servermods.lock`, `servermods/dzo-admin` (submodule pointer), `docs/admin-map.rst`

- [ ] **Step 1:** Extend `scripts/test-client.sh` next to the existing flag checks (Expansion run; and a destroy of a plain flag confirmed by its id if the run has one): the flag marker has a `member` prop for the client's player as rank 2; `dzo flag charge` on a flag with a placed `DigitalCodeLock` + `Battery9V` reports `charged 1 batteries`; `member-add` of a derived second Steam ID then `members` lists it; `member-remove` of the owner is refused; `destroy` with a wrong name is refused; `destroy` with the right name: `destroying N`, `destroying` prop decreases, a `base_destroyed` event arrives, the flag and territory are gone, the connected player's inventory count is unchanged, a crewed vehicle in the radius survives; door-lock check from Task 2 Step 4.
- [ ] **Step 2:** `make test-client` (stable). Expected: all verdicts ok. Fix the mod as needed (amend the submodule commits).
- [ ] **Step 3:** Push the submodule branch, open the dzo-admin PR (`mod 0.10.0`), bump the submodule pointer, `make servermods-lock`, `docs/admin-map.rst` (props, kinds, feature, messages, destroy pacing).
- [ ] **Step 4:** `make check`. Expected: all steps pass, coverage ≥ 85%.
- [ ] **Step 5:** Commit `mod: base actions (dzo-admin 0.10.0)` with "make test-client (stable) passed" in the message.
