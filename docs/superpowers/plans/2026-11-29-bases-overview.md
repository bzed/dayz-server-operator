<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Bases Overview Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Bases section on the instance page (flags, territories, rebuilt houses with their builder, last worker
or territory owner), builder records in dzo's database, and an owned/unowned filter for the vehicle cleanup.

**Architecture:** The dzo-admin mod adds an object ID (`oid`) to the feed's build events, reports house builds and
repairs, and puts the territory owner and the house class on the map markers. A new recorder
(`internal/structures`) turns those feed events into rows of a new `structures` table, the way
`internal/vehicles` records drivers. A new API route joins the flag/territory/house markers with the rows; the web
renders it. The cleanup owner filter is an API query parameter, checked again on confirm.

**Tech Stack:** Go (net/http, html/template, htmx, SQLite via `internal/moderation`), Enforce Script (DayZ 1.30,
Expansion behind `#ifdef`), Sphinx docs.

**Spec:** `docs/superpowers/specs/2026-11-29-bases-overview-design.md`

## Global Constraints

- `make check` passes before every push (fmt, vet, golangci-lint v2.14.0, reuse, licenses, vulncheck, test-race, fuzz, e2e, coverage ≥ 85%).
- Test first: every task's test fails before its code exists. No `time.Sleep` in tests; use `require.Eventually` or a fake clock (`Now`, `Tick` fields).
- Tests write only under `t.TempDir()`.
- Every error wrapped: `fmt.Errorf("moderation: ...: %w", err)` style, as the neighbouring code does.
- SQL only with `?` parameters. No string building except placeholder lists, as `ForgetRemovedInstances` does.
- Player names and IDs from the game are untrusted: clip names with `clip(x, maxName)`, accept Steam IDs only through `ValidSteamID`, render only through `html/template`.
- New files carry the SPDX header (`AGPL-3.0-or-later`, `2026 Bernd Zeimetz <bernd@bzed.de>`).
- Docs in the same commit as the behaviour, ASD-STE100 style (`docs/development.rst`). `make docs` passes when `docs/` changes.
- Mod: check every class and method with the dayzmake API tools (`api_class`, `api_find`, `api_source`, `-m expansion` for Expansion) before use. Mod tasks end with a PBO rebuild and `make test-client` (stable), named in the commit message. No `--exp`.
- Commit prefixes as in `git log`: `admin:`, `api:`, `web:`, `docs:`, `mod:`... One logical change per commit, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- No new config option. Record forgetting reuses `admin.vehicle_forget_days` (default 7) through the existing `forgetDays` in `internal/serve`.

## Review Focus

1. **The same object, two IDs.** A flag built while it has no persistent ID gets `f<type>@x,z`. After a restart its marker says `f1.2.3.4`. The record must move to the new ID, not get lost or duplicated. → test in Task 1 (`TestSyncStructuresRekeysByPosition`).
2. **Two houses of the same class next to each other.** Re-keying by position must take only a marker within 2 m, and never one that already has its own row. → test in Task 1 (`TestSyncStructuresRekeyNeedsFreeNearMarker`).
3. **A mod without the `builders` feature, or a feed event without `oid`.** Nothing is recorded, nothing breaks; fences and watchtowers still appear in the event feed. → test in Task 3 (`TestRecorderIgnoresWithoutFeature`).
4. **A viewer opening the Bases fragment or API.** Viewers see no bases (operator markers). The API returns `[]`, the page does not show the section. → tests in Task 4 (`TestBasesHiddenFromViewer`) and Task 6 (`TestInstancePageBasesForOperators`).
5. **A vehicle that got an owner between preview and confirm** with `owner=unowned`. The confirm skips it with a reason. → test in Task 5 (`TestCleanupSkipsOwnerChange`).

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/moderation/migrations/sqlite/0007_structures.sql` (new) | the `structures` table |
| `internal/moderation/structures.go` (new) | record, read, sync (re-key) and forget structure rows |
| `internal/moderation/vehicles.go` | `ForgetRemovedInstances` also covers `structures` |
| `internal/admin/feed.go`, `internal/admin/proto.go`, `internal/admin/hub.go` | `OID`, `FeedRepair`, `FeatureBuilders`, `Hub.ReportsBuilders` |
| `internal/structures/structures.go` (new) | the recorder: feed events and marker snapshots to the store |
| `internal/serve/serve.go` | start and stop the recorder |
| `internal/api/bases.go` (new) | `GET .../bases`: markers + records + owner resolution |
| `internal/api/cleanup.go` | the `owner` filter on unused and cleanup |
| `internal/apiclient/client.go` | `Bases`, `UnusedVehicles`/`CleanupVehicles` with owner |
| `internal/web/bases.go` (new), `templates/fragments.html`, `templates/instance.html`, `templates/events.html` | Bases section; `repair` in the events page |
| `internal/web/cleanup.go`, `templates/fragments.html` | owner select in the cleanup |
| `servermods/dzo-admin/...` | `oid`, house build and repair hooks, marker props, feature, version 0.9.0 |
| `docs/api.rst`, `docs/web.rst`, `docs/admin-map.rst`, `servermods/dzo-admin/README.md` | docs |

---

### Task 1: The structures table and store

**Files:**
- Create: `internal/moderation/migrations/sqlite/0007_structures.sql`
- Create: `internal/moderation/structures.go`
- Modify: `internal/moderation/vehicles.go` (`ForgetRemovedInstances`)
- Test: `internal/moderation/structures_test.go`

**Interfaces:**
- Produces:
  ```go
  type StructureWork struct {
      ID, Type, Kind, SteamID, Name string // Kind: "build" or "repair"
      X, Z float64
  }
  type StructureSeen struct {
      ID, Type string
      X, Z     float64
  }
  type StructureRecord struct {
      ID, Type                      string
      BuiltBy, BuiltName            string    // first recorded build
      BuiltAt                       time.Time // zero: none recorded
      WorkBy, WorkName, WorkKind    string    // last build or repair
      WorkAt                        time.Time
  }
  func (s *Store) RecordStructureWork(ctx context.Context, instance string, w StructureWork, now time.Time) error
  func (s *Store) StructureRecords(ctx context.Context, instance string) (map[string]StructureRecord, error)
  func (s *Store) SyncStructures(ctx context.Context, instance string, seen []StructureSeen, now time.Time) error
  func (s *Store) ForgetStructures(ctx context.Context, instance string, cutoff time.Time) (int64, error)
  ```

- [ ] **Step 1: Write the migration** with the columns of the spec plus `hidden_since INTEGER` (like `vehicles`), and `CREATE INDEX structures_hidden ON structures (instance, hidden_since)`. Columns: `instance, structure_id, type, built_steam_id, built_name, built_at, work_steam_id, work_name, work_at, work_kind, x, z, last_seen, hidden_since`, primary key `(instance, structure_id)`. Comment block at the top in the style of `0005_vehicles.sql`.

- [ ] **Step 2: Write the failing tests** in `structures_test.go` (use `newStore(t)`):
  - `TestRecordStructureWorkBuildSetsBuiltOnce`: two `build` works for `f1.2.3.4` by `76561198000000001`/Ann then `76561198000000002`/Bo at t0, t1. `StructureRecords` → `BuiltBy=="76561198000000001"`, `BuiltAt==t0`, `WorkBy=="76561198000000002"`, `WorkAt==t1`, `WorkKind=="build"`.
  - `TestRecordStructureWorkRepairKeepsBuilt`: a `repair` on a row without a build leaves `BuiltAt` zero and sets `WorkKind=="repair"`.
  - `TestRecordStructureWorkRejects`: an invalid Steam ID, an empty ID, an ID over 64 bytes and a kind other than build/repair are no-ops (no row, no error). A 200-byte name is stored clipped to `maxName`.
  - `TestSyncStructuresHidesAndForgets`: a recorded row missing from a sync is not in `StructureRecords`; `ForgetStructures(cutoff after the sync)` returns 1; a row seen again before the forget is visible again.
  - `TestSyncStructuresRekeysByPosition`: row `fTerritoryFlag@100,200` (type `TerritoryFlag`, x 100, z 200); sync with `{ID:"f1.2.3.4", Type:"TerritoryFlag", X:101, Z:200.5}` → `StructureRecords` has `f1.2.3.4` with the builder, and no `fTerritoryFlag@100,200`.
  - `TestSyncStructuresRekeyNeedsFreeNearMarker`: no re-key when the near marker is 2.5 m away, when the type differs, or when the near marker's ID already has its own row (both rows stay, the old one hidden).
  - `TestForgetRemovedInstancesCoversStructures`: a structure row of instance `gone` is deleted by `ForgetRemovedInstances(ctx, []string{"alpha"}, now, now.Add(time.Hour))`.

- [ ] **Step 3: Run** `go test ./internal/moderation -run 'Structure|ForgetRemoved'`. Expected: FAIL (undefined `StructureWork`).

- [ ] **Step 4: Implement** `structures.go`. `RecordStructureWork` is one upsert: `built_*` take the new values only when `kind = 'build'` and `built_at IS NULL`; `work_*`, `type`, `x`, `z`, `last_seen` always; `hidden_since = NULL`. `SyncStructures` runs in `s.tx`:
  1. hide every visible row of the instance (`hidden_since = now`);
  2. un-hide the rows whose ID is in `seen` (`last_seen = now`);
  3. for each still-hidden row of this sync (hidden at `now`) with no seen ID match: find the nearest seen entry of the same type with `(dx²+dz²) ≤ 4` whose ID has no row; if one exists, `UPDATE ... SET structure_id = <seen id>, x, z, hidden_since = NULL`. Read the candidate rows into memory first, then update (no open cursor during updates).
  `ForgetStructures` mirrors `ForgetVehicles`. Extend `ForgetRemovedInstances` to run the same hide and delete statements on `structures` in the same transaction and add both counts.

- [ ] **Step 5: Run** `go test ./internal/moderation`. Expected: PASS (old vehicle tests too).

- [ ] **Step 6: Commit** `moderation: structure records (builder, last work) with re-keying by position`.

---

### Task 2: Feed and hello fields in `internal/admin`

**Files:**
- Modify: `internal/admin/feed.go`, `internal/admin/proto.go`, `internal/admin/hub.go`
- Test: `internal/admin/feed_test.go` (or the existing hub test file that covers `AddFeed`)

**Interfaces:**
- Produces: `FeedEvent.OID string \`json:"oid,omitempty"\``; `const FeedRepair = "repair"`; `const FeatureBuilders = "builders"`; `func (h *Hub) ReportsBuilders() bool` (like `ReportsDrivers`).

- [ ] **Step 1: Write failing tests:** `TestFeedKeepsOID` (a synced feed event with `"oid":"f1.2.3.4"` comes back from `Feed` with `OID=="f1.2.3.4"`, and an OID over 64 bytes is dropped to `""`); `TestReportsBuilders` (false without the feature, true after a hello with `Features: []string{FeatureBuilders}`).
- [ ] **Step 2: Run** `go test ./internal/admin -run 'OID|ReportsBuilders'`. Expected: FAIL.
- [ ] **Step 3: Implement.** In `addFeedLocked`, set `ev.OID = ""` when `len(ev.OID) > 64`.
- [ ] **Step 4: Run** `go test ./internal/admin`. Expected: PASS.
- [ ] **Step 5: Commit** `admin: feed object id, repair kind and builders feature`.

---

### Task 3: The structures recorder

**Files:**
- Create: `internal/structures/structures.go`
- Modify: `internal/serve/serve.go` (next to `vrec`)
- Test: `internal/structures/structures_test.go`

**Interfaces:**
- Consumes: Task 1 store methods, Task 2 `OID`, `FeedRepair`, `ReportsBuilders`.
- Produces:
  ```go
  type Store interface {
      RecordStructureWork(ctx context.Context, instance string, w moderation.StructureWork, now time.Time) error
      SyncStructures(ctx context.Context, instance string, seen []moderation.StructureSeen, now time.Time) error
      ForgetStructures(ctx context.Context, instance string, cutoff time.Time) (int64, error)
  }
  type Source interface {
      Markers(layer string) []admin.Marker
      Subscribe(ctx context.Context) <-chan admin.StreamEvent
      ReportsBuilders() bool
  }
  type Recorder struct { Store Store; Now func() time.Time; Tick <-chan time.Time; Logf func(string, ...any); Forget func(instance string) time.Duration }
  func (r *Recorder) Set(ctx context.Context, hubs func(string) (Source, bool), instances []string)
  func (r *Recorder) Wait()
  func FromRegistry(reg *admin.Registry) func(string) (Source, bool)
  ```
  Same shape as `internal/vehicles`; copy its `Set`/`Wait`/`running` structure (without `sweepRemoved`: Task 1 made `ForgetRemovedInstances` cover structures, and the vehicle recorder already runs it).

- [ ] **Step 1: Write failing tests** with a fake source (a channel you push `StreamEvent`s into) and a fake store recording calls:
  - `TestRecorderRecordsBuildAndRepair`: feed events `{Kind:"build", OID:"f1.2.3.4", SteamID, Name, Text:"TerritoryFlag", X, Z}` and `{Kind:"repair", OID:"rLand_House@5,6", Text:"Land_House"}` → two `RecordStructureWork` calls with `Kind` "build"/"repair", `Type` from `Text`.
  - `TestRecorderIgnoresWithoutFeature`: `ReportsBuilders()==false` → no calls. Events without `OID`, or with other kinds (`dismantle`, `flag_raised`) → no calls.
  - `TestRecorderSyncsMarkerSnapshots`: a `markers` stream event with markers of `Source` `flags`, `rebuilt` and `territory`, plus one `watch` marker → one `SyncStructures` with only the flag and house (`Type` from the `type` prop, else `TerritoryFlag` for source `flags`). An empty snapshot before any snapshot was seen is not synced; the first stream snapshot is.
  - `TestRecorderForgetsOnTick`: a tick calls `ForgetStructures` with `now - Forget(instance)`.
- [ ] **Step 2: Run** `go test ./internal/structures`. Expected: FAIL.
- [ ] **Step 3: Implement.** The stream event kinds are `"feed"` (`Data` is `admin.FeedEvent`) and `"markers"` (`Data` is `[]admin.Marker`). Wire it in `serve.go`: `srec := &structures.Recorder{Store: store, Logf: logf, Forget: forget.get}`, `srec.Set(sctx, structures.FromRegistry(reg), reg.Names())`, stopped before the store closes. If `serve.go` calls `vrec.Set` again on a reload, call `srec.Set` at the same place.
- [ ] **Step 4: Run** `go test -race ./internal/structures ./internal/serve`. Expected: PASS.
- [ ] **Step 5: Commit** `structures: record builders and repairs from the feed`.

---

### Task 4: `GET .../instances/{instance}/bases`

**Files:**
- Create: `internal/api/bases.go`
- Modify: `internal/api/server.go` (route; a `Structures` field on `Server`), `internal/serve/serve.go` (`apiSrv.Structures = store`), `internal/apiclient/client.go`
- Test: `internal/api/bases_test.go`
- Docs: `docs/api.rst` (route table and a `bases` section)

**Interfaces:**
- Consumes: Task 1 `StructureRecords`; `s.Moderation.Store().PlayersByBIGUIDs`.
- Produces:
  ```go
  type StructureRecords interface {
      StructureRecords(ctx context.Context, instance string) (map[string]moderation.StructureRecord, error)
  }
  type BasePlayer struct {
      GUID    string `json:"guid,omitempty"`
      SteamID string `json:"steam_id,omitempty"`
      Name    string `json:"name,omitempty"`
  }
  type Base struct {
      ID        string      `json:"id"`
      Kind      string      `json:"kind"`  // flag | house
      Name      string      `json:"name"`
      Territory string      `json:"territory,omitempty"`
      Type      string      `json:"type"`
      X         float64     `json:"x"`
      Z         float64     `json:"z"`
      TTL       int         `json:"ttl,omitempty"`
      Expired   bool        `json:"expired,omitempty"`   // flag: refresher expired
      Parts     string      `json:"parts,omitempty"`     // house: "built/total"
      Decay     string      `json:"decay,omitempty"`     // house: "off" or "worn down"
      Owner     *BasePlayer `json:"owner,omitempty"`     // territory owner
      BuiltBy   *BasePlayer `json:"built_by,omitempty"`
      BuiltAt   *time.Time  `json:"built_at,omitempty"`
      WorkedBy  *BasePlayer `json:"worked_by,omitempty"`
      WorkedAt  *time.Time  `json:"worked_at,omitempty"`
      WorkKind  string      `json:"work_kind,omitempty"`
  }
  func (c *Client) Bases(ctx context.Context, name string) (out []api.Base, err error)
  ```

- [ ] **Step 1: Write failing tests** (hub synced with markers as the mod sends them):
  - `TestBasesFlagWithTerritory`: flag marker `f1` (props `territory=Bob's Keep`, `owner_id=<guid>`, `owner_name=Bob`) and territory marker `tf1` (radius 50); the player DB knows the GUID as `76561198000000001`/`Robert` → `Name=="Bob's Keep"`, `Owner=={GUID, "76561198000000001", "Robert"}`.
  - `TestBasesOwnerUnknown`: unknown GUID → `Owner.SteamID==""`, `Owner.Name=="Bob"`.
  - `TestBasesPlainFlagAndHouse`: flag without territory → `Name=="Flag"`, `Expired` from prop `refresher=expired`; house marker (source `rebuilt`, prop `type=Land_House_1W01`, `parts=3/7`) 200 m from any territory → `Name=="Land_House_1W01"`, `Kind=="house"`, `Parts=="3/7"`. Wells (layer `Rebuilt wells`) and tunnels (source `tunnel`) are not listed.
  - `TestBasesHouseInsideTerritory`: house 30 m from `tf1` (radius 50) → `Name=="Bob's Keep"`, `Territory=="Bob's Keep"`; with two overlapping territories the nearer centre wins.
  - `TestBasesRecordsJoined`: a structure record for `f1` → `BuiltBy`, `BuiltAt`; for the house → `WorkedBy`, `WorkedAt`, `WorkKind=="repair"`.
  - `TestBasesHiddenFromViewer`: a viewer token gets `200 []`.
- [ ] **Step 2: Run** `go test ./internal/api -run Bases`. Expected: FAIL.
- [ ] **Step 3: Implement** `bases(w, r, c)`: take `filterMarkers(c.hub.Markers(""), c.role())`; split by `Source` (`flags`, `territory`, `rebuilt` on layer `Rebuilt houses`); territories by flag ID (`"t"+flagID`, centre and radius); join records when `s.Structures != nil`; resolve all owner GUIDs in one `PlayersByBIGUIDs` call when `s.Moderation != nil`. Sort by `Name`, then `ID`. Route: `route("GET "+base+"/instances/{instance}/bases", PermView, true, s.bases)`. Records error → `500 "the structure records could not be read"`.
- [ ] **Step 4: Run** `go test ./internal/api ./internal/apiclient`. Expected: PASS.
- [ ] **Step 5: Document** the route in `docs/api.rst`: the fields, the naming rule, the territory containment (radius, nearest centre), operator visibility, and that records start with dzo-admin 0.9.0. Run `make docs`.
- [ ] **Step 6: Commit** `api: bases of an instance with builders and territory owners`.

---

### Task 5: The cleanup owner filter in the API

**Files:**
- Modify: `internal/api/cleanup.go`, `internal/apiclient/client.go`, `internal/web/cleanup.go` (only the changed client calls, pass `""`)
- Test: `internal/api/cleanup_test.go`
- Docs: `docs/api.rst` (the `unused` and `cleanup` routes)

**Interfaces:**
- Produces: query parameter `owner` on `GET .../vehicles/unused` and field `Owner string \`json:"owner,omitempty"\`` on `CleanupRequest`; values `""`/`all`, `owned`, `unowned`. `UnusedVehicles` gets `Owner string \`json:"owner,omitempty"\``.
  ```go
  func (c *Client) UnusedVehicles(ctx context.Context, name string, days int, owner string) (api.UnusedVehicles, error)
  func (c *Client) CleanupVehicles(ctx context.Context, name string, days int, owner string, ids []string) (api.CleanupResult, error)
  ```

- [ ] **Step 1: Write failing tests:** `TestUnusedOwnerFilter` (fixture with one owned and one unowned old vehicle: `owner=owned` lists only the owned one, `unowned` only the other, `all` and empty both); `TestUnusedBadOwner` (`owner=x` → 400 `owner must be all, owned or unowned`); `TestCleanupSkipsOwnerChange` (preview `unowned`, then the vehicle gets `Owner:"Bob"` in a new sync, confirm with `Owner:"unowned"` → skipped with reason `owner changed`).
- [ ] **Step 2: Run** `go test ./internal/api -run 'Owner'`. Expected: FAIL.
- [ ] **Step 3: Implement** `ownerFilter(s string) (func(admin.Vehicle) bool, bool)` in `cleanup.go`; apply it in `unusedVehicles` and in the per-ID check of `cleanupVehicles`.
- [ ] **Step 4: Run** `go test ./internal/api ./internal/apiclient ./internal/web`. Expected: PASS.
- [ ] **Step 5: Document** the parameter (values, default `all`, error, the confirm re-check) in `docs/api.rst`; `make docs`.
- [ ] **Step 6: Commit** `api: owned/unowned filter for the vehicle cleanup`.

---

### Task 6: The Bases section and `repair` in the events page

**Files:**
- Create: `internal/web/bases.go`
- Modify: `internal/web/server.go` (route `GET inst+"/bases"`), `internal/web/handlers.go` (instance view: `Bases bool`), `templates/instance.html`, `templates/fragments.html` (new `bases` template), `templates/events.html`
- Test: `internal/web/bases_test.go`, `internal/web/events_test.go`
- Docs: `docs/web.rst`

**Interfaces:**
- Consumes: Task 4 `Client.Bases`, `api.Base`.
- Produces: `basesView{Backend, Instance string; Items []api.Base; Err string; Now time.Time}`; `func (s *Server) basesFragment(w http.ResponseWriter, r *http.Request)`.

- [ ] **Step 1: Write failing tests:**
  - `TestBasesFragment`: an operator sees a row `Bob's Keep` with `<a href="/b/main/players/76561198000000001">Robert</a> (owner)`; a plain flag with the builder link; a house with `(repaired)` and `parts 3/7`; positions as `mapLink` links; unknown player shows `<span class="mute">unknown</span>`; an owner without a Steam ID shows the name without a link and with the GUID as `title`.
  - `TestInstancePageBasesForOperators`: the page has `hx-get="/b/main/i/alpha/bases"` for an operator, not for a viewer.
  - `TestEventsRepair`: a `repair` feed event renders `repaired <part> of <object>` like `build`.
- [ ] **Step 2: Run** `go test ./internal/web -run 'Bases|EventsRepair'`. Expected: FAIL.
- [ ] **Step 3: Implement.** Instance section after Vehicles, heading icon `fa-flag`, title `Bases`, polled `hx-trigger="load, every 15s" data-poll`. Table `data-sort-default="0"`: Name, Player, When (`data-sort` unix, `ago`), Kind (flag/home icon), Position, State. Player cell: owner (+ ` (owner)`), else builder for flags, else last worker with ` (built)`/` (repaired)`. When: `BuiltAt` for flags, `WorkedAt` for houses, else `-`. State: flag `refresher <dur>` from `TTL` or `refresher expired`; house `parts <Parts>` and `decays in <dur>`, `decay off` or `worn down`. Empty list: `<p>No bases reported.</p>`. `Bases` on the instance view is true when the person's role rank is at least `api.RoleOperator`.
- [ ] **Step 4: Run** `go test ./internal/web`; then `make e2e` (the table sort script must work on the new table). Expected: PASS.
- [ ] **Step 5: Document** the section in `docs/web.rst` (what each column shows, the owner/builder/last worker order, "unknown" before dzo-admin 0.9.0, operators only). `make docs`.
- [ ] **Step 6: Commit** `web: bases section on the instance page`.

---

### Task 7: The owner select in the web cleanup

**Files:**
- Modify: `internal/web/cleanup.go`, `templates/fragments.html` (`cleanup`), `internal/web/handlers.go` if the view needs `Expansion`
- Test: `internal/web/cleanup_test.go`
- Docs: `docs/web.rst` (cleanup)

**Interfaces:**
- Consumes: Task 5 client signatures.
- Produces: `cleanupView.Owner string`, `cleanupView.Expansion bool`.

- [ ] **Step 1: Write failing tests:** `TestCleanupOwnerSelectOnlyWithExpansion` (no `name="owner"` without the `expansion` feature; present with it, options `all`, `owned`, `unowned`); `TestCleanupPreviewOwned` (`?days=30&owner=owned` lists `o1`, not `o2`; the confirm form carries `<input type="hidden" name="owner" value="owned">`); `TestCleanupBadOwner` (`owner=x` → `owner must be all, owned or unowned`).
- [ ] **Step 2: Run** `go test ./internal/web -run Cleanup`. Expected: FAIL.
- [ ] **Step 3: Implement.** The select is part of both threshold forms (the buttons and the days input), so a choice of threshold keeps the owner. Pass `owner` through to `UnusedVehicles` and `CleanupVehicles`. Read Expansion from the instance status, as `handlers.go:79` does.
- [ ] **Step 4: Run** `go test ./internal/web && make e2e`. Expected: PASS.
- [ ] **Step 5: Document** in `docs/web.rst`: the choice, its default, that it needs Expansion, and the re-check on confirm. `make docs`.
- [ ] **Step 6: Commit** `web: owned/unowned choice in the vehicle cleanup`.

---

### Task 8: The mod (dzo-admin 0.9.0)

Load the `dayz-dev` skill first. Check `Rebuilding.BuildPartServerEx`, `ConstructionBase.m_EntityParent`,
`ActionRepairPart.OnFinishProgressServer`, `EntityAI.GetActionComponentNameList`, `ConstructionBase.IsPartConstructed`,
`ExpansionTerritory.GetOwnerID`, `ExpansionTerritory.GetMember`, `ExpansionTerritoryMember.GetName` with the API
tools (vanilla and `-m expansion`), and that `Rebuilding` and `ActionRepairPart` can be modded (not `sealed`).

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c` (`string oid;` on `DZOAdminFeedEvent`, `repair` in the kind comment)
- Modify: `.../3_Game/DZOAdmin/Version.c` (`DZOADMIN_VERSION = "0.9.0"`)
- Modify: `.../4_World/DZOAdmin/FeedHooks.c` (oid on flag builds; `Rebuilding` and `ActionRepairPart` hooks)
- Modify: `.../4_World/DZOAdmin/Flags.c` (`FlagId` fallback; `owner_id`/`owner_name` props on the flag marker)
- Modify: `.../4_World/DZOAdmin/Rebuilt.c` (`type` prop on house markers; a public `IsRebuildable(EntityAI)` helper if needed)
- Modify: `.../5_Mission/DZOAdmin/Service.c` (`s.features.Insert("builders")`)
- Docs: `servermods/dzo-admin/README.md`, `docs/admin-map.rst`, `docs/api.rst` (feed kinds table: `repair`, the `oid` field)

- [ ] **Step 1: `FlagId` fallback.** When all four persistent ID parts are 0, return `"f" + f.GetType() + "@" + x + "," + z` (rounded, like `BuildingId`).
- [ ] **Step 2: `oid` on builds.** In `DZOAdminFeedHooks.Part`, set `e.oid = DZOAdminFlags.FlagId(flag)` when `TerritoryFlag.Cast(base)`.
- [ ] **Step 3: House builds.** `modded class Rebuilding { override void BuildPartServerEx(Man player, string part_name, int action_id) }`: `super` first; skip utility parts (`GetConstructionPart(part_name).IsUtilityPart()`); `BuildingBase b = BuildingBase.Cast(m_EntityParent)`; null-check; send `build` with `object = part_name`, `text = b.GetType()`, `oid = DZOAdminRebuilt.BuildingId(b)`.
- [ ] **Step 4: Repairs.** `modded class ActionRepairPart { override void OnFinishProgressServer(ActionData action_data) }`: find the part name before `super`, the same way vanilla does (it reads the target's component list); call `super`; send `repair` with the player, `object = part`, `text = target type`; `oid` for a `TerritoryFlag` (`FlagId`) or a building in `DZOAdminRegistry.s_Rebuildables` (`BuildingId`). Null-check the target, the construction and the player.
- [ ] **Step 5: Marker props.** House markers: `Prop(m, "type", b.GetType())`. Flag marker, under `#ifdef EXPANSIONMODBASEBUILDING` inside the existing territory block: `owner_id` = `GetOwnerID()`, `owner_name` from `GetMember(ownerID)` when not null.
- [ ] **Step 6: Feature and version.** Insert `"builders"` after `"driver"`; set the version to 0.9.0.
- [ ] **Step 7: Build the PBO** with the project's mod build target (see `servermods/dzo-admin/README.md`); the build must report no script errors.
- [ ] **Step 8: Run `make test-client`** (stable). In the run, build a flag kit on a fresh flag, build one house part on Nasdara (or the test world's rebuildable building), repair it, restart the server once. Check in the dzo log or API: the `build`/`repair` feed events carry `oid`, `GET .../bases` shows the builder, and after the restart the flag's record still shows (re-keyed if its ID changed). Expected: test-client passes.
- [ ] **Step 9: Document** the `repair` kind, the `oid` field, the `builders` feature (dzo-admin 0.9.0) and the new marker props; `make docs`.
- [ ] **Step 10: Commit** `mod: report builders and repairs with object ids (dzo-admin 0.9.0)`, with "make test-client (stable) passed" in the message.

---

### Task 9: Final check

- [ ] **Step 1: Run** `make check`. Expected: all steps pass, coverage ≥ 85%.
- [ ] **Step 2:** Search the docs for `bases`, `owner=`, `repair`, `oid`, `builders`: each turns up in an example and in prose.
