<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Base actions: territory members, codelock batteries, member edits, base destroy

Status: draft, 2026-12-07. Branch `feature/base-actions` (dzo) and `feature/base-actions` (dzo-admin).

## Intent

Operators manage DayZ Expansion bases from the web, the same way they manage players: they see who belongs to a
territory and act on it with buttons. They keep abandoned-but-paid-for bases alive (raise the flag, charge the
codelock batteries), fix memberships (add or remove a player), and remove a whole base when it has to go (a
cheater's base, an abandoned one).

This reverses the non-goal "No base cleanup or base deletion actions" of `2026-11-29-bases-overview-design.md`.

## Goals

1. **Members.** Every territory flag lists all territory members: name (linked to the player page when dzo
   knows the Steam ID), rank (`owner`, `moderator`, `member`). Shown in a base panel that opens on a click on a
   flag row of the Bases section, like the player panel opens on a player row.
2. **Raise and charge.** The panel has *Raise flag* (the existing `flag_raise`) and *Charge codelocks*: every
   vanilla `DigitalCodeLock` inside the territory radius that holds a battery (slot `BatteryD`, `Battery9V`) gets
   that battery's energy set to full. This works on every flag: the radius is Expansion's `TerritorySize` for a
   flag with a territory, else the vanilla refresher radius `GameConstants.REFRESHER_RADIUS` (60 m). A codelock without a battery gets none (counted and reported). Expansion's
   own `ExpansionCodeLock` has no battery and is not touched.
3. **Edit members.** *Add* a player by Steam ID (a field, plus a pick list of the online players), as rank
   `member`. *Remove* any member but the owner (rank `ADMIN`). dzo derives the BI GUID from the Steam ID
   (`moderation.DeriveBIGUID`), Expansion's member key.
4. **Destroy.** *Destroy…* opens a dialog that names what goes and asks for the territory name (for a flag
   without an Expansion territory: the flag's id, e.g. `f1.2.3.4`, shown in the panel). The button
   stays disabled until the typed text equals the name; the API checks it again, and the mod checks it a third
   time. The mod then deletes, in batches, everything in scope inside the radius (as for the charge), and the flag
   last (deleting the flag of a territory deletes the Expansion territory: `TerritoryFlag.EEDelete` calls
   `ExpansionTerritoryModule.Exec_DeleteTerritoryAdmin`).
5. The same actions in the API, the API client and the CLI (`dzo flag ...`), with audit entries, like every
   other action.

### Destroy scope (the user picked option C)

Inside the radius (distance on the ground x/z from the flag; radius = Expansion `TerritorySize` with a territory,
else `GameConstants.REFRESHER_RADIUS`, 60 m), deleted:

- every `ItemBase` that lies in the world (`GetHierarchyParent() == null`): base parts (fences, watchtowers,
  Expansion walls and floors), tents, barrels, crates, stashes, loose loot, codelocks on doors of map buildings
  (attachments of a `BuildingBase`), and the flag itself (last);
- dead bodies: a dead `DayZCreature` or `ZombieBase`, and a dead `PlayerBase` (also Expansion AI) **without** an
  identity (a dead player who is still connected keeps the body until they respawn);
- vehicles (`CarScript`, `MotorbikeScript`, `BoatScript`, the classes `World.c` already handles) **without crew**.

Never deleted: map objects and buildings (Nasdara rebuilt houses keep their built parts), anything alive,
anything inside an inventory (it goes with its root), a vehicle with crew (DZG-3111: the 1.30 server crashes
after it).

## Non-goals

- No member list or member edits for a flag without an Expansion territory (vanilla has no members). Raise,
  charge and destroy work on every flag.
- No rank changes (promote/demote), no invites.
- No undo, no backup of the destroyed base. The game's own storage backup is the undo.
- No progress page. Progress shows in the State column of the flag row, and the end comes as a feed event.
- No new configuration options. Batch size and interval are constants in the mod.

## Anti-goals

- A destroy must not take the server down: no single frame deletes more than one batch, and no occupied vehicle
  or connected player's body is ever deleted.
- A typo must not destroy the wrong base: the name check happens in the web, the API and the mod.
- Storage format of the game does not change (no `OnStoreSave` changes), as in the bases design.

## Constraints

- AGENTS.md: tests first, coverage at least 85%, `make check`, ASD-STE100 docs, docs in the same commit.
- Mod: `dayz-dev` skill; every class and method checked against the 1.30 + Expansion API index. A mod change
  needs the PBO rebuilt, `make servermods-lock`, and `make test-client` (stable) named in the commit message.
- The mod lives in the submodule `servermods/dzo-admin` (repo `bzed/dzo-admin`): its own branch and PR,
  version `0.10.0`. dzo then bumps the submodule and `servermods.lock`.

## Approaches

Where the long-running destroy runs:

- **A. In the mod, one command, a batched job (picked).** `base_destroy` collects the targets once, answers
  at once with the count, and deletes `DESTROY_BATCH` objects every `DESTROY_INTERVAL_MS` from the game's call
  queue. The flag marker carries the remaining count; a feed event marks the end. One round trip, the game
  paces itself, and a dzo restart does not stop it.
- **B. dzo drives it**: a `list objects in radius` command, then many `delete object` commands. Pacing is in
  dzo, but every object needs an id, thousands of commands go over the sync, and a dzo restart leaves half a
  base. Rejected.
- **C. Expansion's own delete only** (`DeleteTerritoryAdmin`): removes the territory but leaves every wall and
  item. It does not do what was asked. Rejected (but it is what deleting the flag triggers at the end of A).

## Design

### Mod (dzo-admin 0.10.0)

- **Members on the flag marker** (`Flags.c`, `#ifdef EXPANSIONMODBASEBUILDING`): one prop per member, key
  `member`, value `<BI GUID> <rank int> <name>` (GUIDs and the rank have no spaces; the name is the rest). Also
  a prop `territory_id` (`GetTerritoryID()`).
- **Destroy progress**: a flag with a running destroy gets the prop `destroying` = remaining object count.
- **Commands** (`Service.c` dispatch, new code in a new file `4_World/DZOAdmin/Bases.c`, class `DZOAdminBases`):
  - `flag_charge` (`c.flag`): result message `charged N batteries; M codelocks without battery`.
  - `territory_member_add` (`c.flag`, `c.guid`, `c.text` = name): refuse when already a member
    (`IsMember`). `AddMember(guid, name)`, then `ExpansionTerritoryModule` `UpdateClient(territoryID)`.
  - `territory_member_remove` (`c.flag`, `c.guid`): refuse unknown member and rank `ADMIN` ("the owner cannot
    be removed"). `RemoveMember`, `UpdateClient(territoryID)`. A removed player who is online may see the old
    membership until they reconnect (Expansion's `Send_UpdateClient` is private); the builder checks whether a
    modded class can reach it.
  - `base_destroy` (`c.flag`, `c.text` = territory name, or the flag id for a flag without territory): refuse a
    mismatch ("confirmation does not match") and a flag that is already being destroyed. Otherwise answer
    `destroying N objects` and start the job.
- **Job**: targets collected once with `GetGame().GetObjectsAtPosition3D(flagPos, radius, objects, proxies)`,
  filtered by the scope above and by the x/z distance (the call is a sphere). Order: loose items and containers,
  bodies, vehicles, base parts, codelocks on map doors, flag. Constants `DESTROY_BATCH = 20`,
  `DESTROY_INTERVAL_MS = 1000`. Each tick re-checks each target (still exists, a vehicle still has no crew, a
  body still has no identity) and skips it if not. Deletion with `GetGame().ObjectDelete`. The end sends a feed
  event `base_destroyed` (`text` = territory name, `object` = deleted count, `has_pos` with the flag
  position). A server restart mid-job stops it; the flag still stands (it goes last), so the admin can run it
  again.
- **Radius**: `DZOAdminBases.Radius(TerritoryFlag f)`: `TerritorySize` when the flag has an Expansion
  territory, else `GameConstants.REFRESHER_RADIUS`.
- **Hello feature** `base_actions`, sent with and without Expansion. `flag_charge` and `base_destroy` work
  everywhere; the member kinds exist only under `#ifdef EXPANSIONMODBASEBUILDING`.

### dzo

- `admin`: `Command.GUID string \`json:"guid,omitempty"\``; kinds `flag_charge`, `territory_member_add`,
  `territory_member_remove`, `base_destroy`; validation in `Hub` (flag id needed; GUID valid for member kinds;
  text non-empty for destroy and member add); `FeatureBaseActions = "base_actions"`; feed kind
  `FeedBaseDestroyed = "base_destroyed"` (category "flags", event text "destroyed base <name> (<n> objects)").
  The actions go into the `serve/feed.go` action list.
- `api`: `Base.Members []BaseMember` (`guid`, `steam_id`, `name`, `rank`), `Base.TerritoryID int`,
  `Base.Destroying int`. Members resolve Steam IDs with `PlayersByBIGUIDs`, as owners do. Routes:
  - `POST .../flags/{id}/charge` — `PermRaise`
  - `POST .../flags/{id}/members` body `{"steam_id"}` — new `PermTerritoryEdit = "territory.edit"`
  - `DELETE .../flags/{id}/members/{guid}` — `PermTerritoryEdit`
  - `POST .../flags/{id}/destroy` body `{"confirm"}` — new `PermBaseDestroy = "base.destroy"`. 400 when
    `confirm` (trimmed) differs from the current territory name of that flag in the hub's markers (the flag id
    when the marker has no `territory` prop); 404 for an unknown flag.
  - All four answer 409 "the dzo-admin mod of this instance does not report base actions; update it" without
    the feature, like `storedVehicleReady`.
  - Roles: `territory.edit` for operator and admin; `base.destroy` for admin only (builder's call, stated here).
- `apiclient`: `ChargeFlag`, `AddTerritoryMember`, `RemoveTerritoryMember`, `DestroyBase`.
- CLI `dzo flag`: `charge <inst> <id>`, `members <inst> <id>`, `member-add <inst> <id> <steamid>`,
  `member-remove <inst> <id> <guid>`, `destroy <inst> <id> --confirm <name>`.
- Web: flag rows of the Bases table open `GET .../bases/{id}/panel` (template `bpanel`). Panel: members table
  (remove button per non-owner, `hx-confirm`), add form, Raise flag, Charge codelocks, Destroy… dialog with a
  name field (`pattern` is not enough; a small script in the existing static JS enables the button on an exact
  match). A flag without territory shows Raise, Charge and Destroy (confirm with the flag id), and no members. State column: `destroying, N left` when `Destroying > 0`. The map's flag menu gets *Charge codelocks*.
- Events page renders `base_destroyed`.

### Docs

`docs/web.rst` (panel, destroy), `docs/api.rst` (routes, `members`, `destroying`, `base_destroyed`),
`docs/cli.rst`, `docs/admin-map.rst` (marker props, commands, feature), the permissions table wherever roles are
listed, and the mod README.

## Left to the builder

- Whether a modded `ExpansionTerritoryModule` can call `Send_UpdateClient` for a removed member.
- How a codelock on a map building's door is removed so the door works afterwards (`ObjectDelete` vs
  `UnlockOnServer` first); checked with test-client.
- Exact Go names beyond those above, file split, test layout.
