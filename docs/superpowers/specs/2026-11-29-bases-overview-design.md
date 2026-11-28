<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Bases overview, builders, and the owned-vehicle cleanup filter

Status: draft, 2026-11-29. Branch `feature/bases-overview`.

## Intent

The operators see flags, Expansion territories and the rebuilt Nasdara houses only on the map. They want them on
the instance page (the "overview") too, together with the player who built or last worked on them and when.
They also want to clean up vehicles by ownership: only the owned ones, or only the ones that nobody owns.

The player database already has an instance filter (`/b/<backend>/players`, the "all instances" drop-down). That
item from the first request is dropped.

## Goals

1. A new **Bases** section on the instance page (`internal/web/templates/instance.html`), after Vehicles. It has
   one row per flag and per rebuilt house (not wells, not tunnel entrances).
2. **Name column first**:
   - A flag with an Expansion territory: the territory name.
   - A house inside a territory: that territory's name.
   - Anything else: `Flag` for a flag, or the house's class name (for example `Land_House_1W01`).
3. After the name: the player and the dates.
   - Flag: **built by** (player) and **built at** (time). For a flag with an Expansion territory, the player
     cell shows the **territory owner** instead of the builder, marked as owner. The date stays the built-at time.
   - House: **last worked on by** (player), **last worked on at** (time), and whether that was a build or a repair.
   - Then the position as a map link (like the vehicle rows), and what the map already shows: the flag's refresher
     time left (or "expired"), the house's parts `built/total` and the decay time left.
4. **Builder tracking**: dzo records, per instance and object, who built a flag and who last built or repaired a
   part of a rebuilt house. The records live in dzo's database (approach A below), next to the vehicle records.
5. **Cleanup filter**: the vehicle cleanup step (`internal/web/cleanup.go`, template `cleanup`) gets an ownership
   choice: *all* (default, as today), *only owned*, *only unowned*. Owned means `admin.Vehicle.Owner != ""` (the
   Expansion key-chain name). The confirm step deletes only the previewed IDs, as today.

## Non-goals

- No history for objects built before the new mod version. They show "unknown" until somebody works on them again.
- No base cleanup or base deletion actions.
- No list of Expansion territory members or invites. Only the territory owner is shown.
- No change to the player database page.
- No new map layer. The map popups can show the builder later; that is not part of this work.

## Anti-goals

- The game's save files must not change. No `OnStoreSave`/`OnStoreLoad` changes: a server that runs without the
  mod, or with an older one, must load its storage without errors.
- No extra per-tick or per-frame cost on the game server. The hooks run only when a player finishes an action.
- Player names and IDs from the game are untrusted. They are stored and rendered escaped, as everywhere else.

## Constraints

- AGENTS.md applies: tests first, coverage at or above 85%, `make check`, ASD-STE100 style for the docs. Any new
  config option gets documented in `docs/configuration.rst` (example and prose). This design adds none.
- Mod work: load the `dayz-dev` skill and check every class and method against the 1.30 API index. A mod change
  needs a PBO rebuild, and `make test-client` (stable) must pass and be named in the commit message.
- dzo's database is SQLite only (`internal/moderation/migrations/sqlite/`). The new migration follows
  `0005_vehicles.sql`.

## Approaches

The approach is about where "who built / who repaired" is kept.

- **A. dzo's database (picked).** The mod sends each build or repair with the object's stable ID. dzo saves it in
  a new table next to `vehicles`. The overview reads the flag, territory and house markers the mod already
  produces for the map and joins the records by ID. The records survive a game server wipe, and player IDs
  resolve to links. The user picked it because dzo already has a database for this kind of record.
- **B. The game's storage (`OnStoreSave`).** Keeps the data with the object, but changes the persistence format.
  A server without the mod, or with an older mod, gets storage errors. Rejected.
- **C. A JSON file in the server profile.** Works without dzo, but duplicates storage, adds file I/O on the game
  server and needs its own cleanup. Rejected.

## Design

### Mod (`servermods/dzo-admin`)

The 1.30 call paths (checked against the 1.30 scripts):

| What | 1.30 path | Hook today |
|---|---|---|
| Flag part built (`base`, `support`, `pole`) | `BaseBuildingBase.OnPartBuiltServer` | yes, feed `build` |
| House part built | `Rebuilding.BuildPartServerEx` → `ConstructionBase.ProcessOnPartBuiltServer` (not `BaseBuildingBase`) | no |
| Part repaired (house, flag, fence) | `ActionRepairPart.OnFinishProgressServer` | no |

Changes:

1. Feed events about a base object carry the object's ID in a new feed field `oid`: `FlagId` (`Flags.c`) for a
   `TerritoryFlag`, `BuildingId` (`Rebuilt.c`) for a rebuildable building. These are the same IDs as the map
   markers. Older dzo versions ignore the unknown field.
2. New hook `modded class Rebuilding { override BuildPartServerEx(...) }`: call `super` first, then send a feed
   `build` event for the building (`m_EntityParent`), with the part name, the player and `oid`. Utility parts
   (`IsUtilityPart`) are skipped, like `ProcessOnPartBuiltServer` does.
3. New hook `modded class ActionRepairPart { override OnFinishProgressServer(...) }`: call `super` first, then send
   a new feed kind `repair` with the player, the target's type, the part name and `oid`. Only for a
   `TerritoryFlag` or a building in `DZOAdminRegistry.s_Rebuildables`. Other targets (fences, watchtowers) are
   reported too, without `oid`, so the event feed shows them.
4. The flag marker of a flag with a territory (`Flags.c`, `#ifdef EXPANSIONMODBASEBUILDING`; the overview row is the flag) gets two props: `owner_id`, the territory's
   `GetOwnerID()` (a BI GUID, the hashed Steam ID, as `PlayerIdentity.GetId()` returns), and `owner_name`, the
   name of that member (`GetMember(ownerID).GetName()`, empty when there is no such member). Both are checked
   for null on the way (`GetTerritory()`, `GetMember()`).
5. A new hello feature `builders` tells dzo that the mod sends `oid` on builds and repairs. dzo does not record
   builders from a mod without it.

The events go through the existing feed queue. That queue is best effort: if it drops events (`s_Dropped`), a
builder can be missed. That is acceptable. The hooks do nothing while the feed is off (`DZOAdminFeed.On()`).

### dzo: records

- `admin.FeedEvent` gets `OID string \`json:"oid,omitempty"\``. A new feed kind constant is `FeedRepair = "repair"`.
  The events page (`events.html`) renders `repair` like `build` ("repaired <part> of <object>").
- New migration `migrations/sqlite/0007_structures.sql`:

  ```sql
  CREATE TABLE structures (
      instance       TEXT    NOT NULL,
      structure_id   TEXT    NOT NULL,   -- the marker id: f<persistent id> or r<...>
      type           TEXT    NOT NULL DEFAULT '',
      built_steam_id TEXT    NOT NULL DEFAULT '',  -- first recorded build
      built_name     TEXT    NOT NULL DEFAULT '',
      built_at       INTEGER,
      work_steam_id  TEXT    NOT NULL DEFAULT '',  -- last build or repair
      work_name      TEXT    NOT NULL DEFAULT '',
      work_at        INTEGER,
      work_kind      TEXT    NOT NULL DEFAULT '',  -- build | repair
      x              REAL    NOT NULL DEFAULT 0,   -- where the object stands, for re-keying (see IDs below)
      z              REAL    NOT NULL DEFAULT 0,
      last_seen      INTEGER NOT NULL,
      PRIMARY KEY (instance, structure_id)
  );
  ```

  A flag uses `built_*` (set once, by the first recorded `build` of the flag: dzo did not see the earlier parts). A
  house uses `work_*` (every build or repair overwrites it). Both are filled for both kinds, so the overview can
  show more later without a migration.
- **IDs that change (builder's call, to be checked on the test server).** `BuildingId` falls back to
  `r<type>@x,z` when a building has no persistent ID, and a new flag may report `0.0.0.0` until storage first
  saves it. So an object's ID can change between its first build and later. The mod never sends a zero
  persistent ID as `oid`: it sends `f<type>@x,z` for a flag without one, like `BuildingId` does. dzo matches a
  record to a marker by ID first. If no marker has that ID, it takes a marker of the same type within 2 m on
  the ground (x/z) and re-keys the row to the marker's ID. Flags and map buildings do not move, so the
  position is a safe second key. A `make test-client` run checks whether IDs really change, with a fresh flag
  and a house built after a restart.
- A recorder (a new package `internal/structures`, built like `internal/vehicles`) subscribes to each hub's
  stream. For each `build` or `repair` feed event with an `oid`, from a mod with the `builders` feature, it
  upserts the row. A snapshot of the markers refreshes `last_seen`. Rows whose object is gone (no marker for the
  ID) for longer than the vehicle forget time (`admin.vehicle_forget_days`, default 7) are deleted, and so are the
  rows of removed instances, as `ForgetVehicles` and `ForgetRemovedInstances` do. It reuses that option, as a
  site default, and adds none.
- The moderation store gets `RecordStructureWork`, `StructureRecords(instance) map[id]StructureRecord`,
  `TouchStructures`, `ForgetStructures`.

### dzo: API

`GET /api/v1/.../instances/{instance}/bases` (permission `PermView`, operator visibility like the map layers):
returns one item per flag and rebuilt house, built from the hub's markers of the sources `flags`, `territory` and
`rebuilt`, joined with the records:

```json
{"id":"f1.2.3.4","kind":"flag","name":"Bob's Keep","territory":"Bob's Keep","type":"TerritoryFlag",
 "x":1234,"z":5678,"ttl":86000,"expired":false,
 "built_by":{"steam_id":"7656...","name":"Bob"},"built_at":"...",
 "owner":{"guid":"<BI GUID>","steam_id":"7656...","name":"Bob"},
 "worked_by":null,"worked_at":null,"work_kind":""}
```

`owner` is set for a flag with an Expansion territory. The API resolves the BI GUID to a known player with
`PlayersByBIGUIDs`, as `resolveGarageOwners` does for the garage. If dzo knows no player with that GUID, `steam_id`
is empty and `name` is the mod's `owner_name`.

A house gets `kind:"house"`, `parts:"3/7"` and the decay ttl, and `name` follows the rules above. A house is
inside a territory when its distance on the ground (x/z) from the territory circle's centre is at most the circle's
radius. When two territories overlap, the nearest centre wins. `apiclient` gets `Bases(ctx, instance)`.

### dzo: web

- The instance page gets a Bases section, polled like Vehicles (`hx-get .../bases`, `every 15s`). A new template
  `bases` in `fragments.html`. Columns: Name, Player, When (`ago`, `data-sort` unix),
  Kind (flag/house icon), Position (map link), State (refresher or decay time left, parts). Default sort: Name.
  The Player cell holds, in this order of preference: the territory owner (territory flags, with an `owner`
  label), else the builder (flags) or the last worker with `built`/`repaired` (houses). The builder of a
  territory flag stays in the records and in the API, but the table does not show it.
  A player name links to `/b/<backend>/players/<steamid>`. An owner dzo does not know shows the mod's name
  without a link, with the GUID as its title, or `unknown` (mute) when the name is empty too.
- The section shows only for roles that see the operator layers. Viewers do not see bases.
- Cleanup: the `cleanup` form gets a select `owner` (`all`, `owned`, `unowned`). The step filters the
  `UnusedVehicles` result in the web handler and keeps `owner` in the preview links and the confirm form. A bad
  value is the error "owner must be all, owned or unowned". The select is shown only when the mod reports
  Expansion (`.Expansion`), because without it no vehicle has an owner.

### Docs

- `docs/web.rst`: the Bases section and the cleanup owner filter.
- `docs/api.rst`: the `bases` endpoint.
- `docs/admin-map.rst` or the mod's README: the `repair` feed kind, `oid`, the `builders` feature, and the
  `owner_id`/`owner_name` props of the flag marker.
- `docs/events` page section: the `repair` kind.

## Left to the builder

- The exact Go names, file split and test layout.
- The order of the columns after the name, if a different order reads better in the table.
- Whether the web filters the cleanup result or the API gets an `owner` query parameter. Prefer the API parameter
  if the CLI (`dzo vehicles cleanup` or similar) should get the filter as well.
