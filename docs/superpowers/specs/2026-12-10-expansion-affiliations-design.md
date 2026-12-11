<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Expansion affiliations: groups, factions and territories of a player, territory owner

Status: draft, 2026-12-10. Branch `feature/expansion-affiliations` (dzo) and `feature/expansion-affiliations`
(dzo-admin).

## Intent

Operators see at a glance where a player belongs on a DayZ Expansion server: their group (Expansion
"party"), their faction (Expansion AI) and the territories they are a member of. They change those from the
web instead of from COT in game. On the bases page they also hand a territory to a new owner.

The data is shown for online players in the overview list and, as far as the game allows, for offline players
on their player page. Changes are made only for online players.

The one rule above all others: **dzo never changes an affiliation by accident.** A missing value, an empty
field, a stale page or an old mod never turns into a write.

## Goals

1. **Show, per instance and only when the module is loaded:**
   - the group: its name, and whether the player owns it (`EXPANSIONMODGROUPS`);
   - the faction, or "none" (`EXPANSIONMODAI`);
   - the territories: name and rank of each (`EXPANSIONMODBASEBUILDING`, data the mod already sends).
2. **Online players:** three columns in the players table of the instance page (Group, Faction,
   Territories). A column shows only when the mod reports the module.
3. **Offline players:** the player page (`playerdb.html`) shows group and territories per instance from the
   live data (Expansion keys both by the BI GUID, which works for offline players too). The faction shows as the
   last value dzo saw while the player was online, with its date. A player dzo never saw online with Expansion
   AI loaded shows no faction line.
4. **Change, for online players only:**
   - **Group:** move the player into another existing group, or take them out of their group.
   - **Faction:** set any registered faction, or none.
   - **Territories:** add the player to a territory, or remove them, using the existing member commands.
5. **Territory owner (bases page):** give a territory a new owner, who must be online. The old owner stays a
   plain member.

## Non-goals

- Creating, renaming or deleting groups; changing a group's owner; group permissions, colours or money.
- Faction reputation (Hardline) edits.
- Any edit for an offline player (except that the *old* territory owner may be offline).
- Promoting or demoting territory members to moderator.

## Anti-goals (a failure even if it works)

- A write that happens because a value was missing, empty or unknown: "none" is only ever an explicit choice.
- A write based on what the page showed when the game has changed meanwhile.
- An edit control shown for a module the mod does not report, or for a mod too old to carry the command.
- A territory without an owner, or with two members of rank ADMIN.
- A group without its owner.

## Constraints

- dzo-admin changes need the `dayz-dev` skill and an API lookup for every Expansion symbol (AGENTS.md).
  The symbols below were looked up in Expansion 1.9.86 / DayZ 1.30 for this design.
- The player and vehicle actions and the mod protocol need `make test-client` (stable), with `--expansion`
  for this feature, and the commit message says it passed.
- No new configuration option. New permissions and API endpoints are documented in `docs/api.rst`,
  `docs/web.rst` and the permission tables.
- Accepted risks (decided with the user):
  - A server crash before the next world save loses a change, as with the member commands today.
  - The modded owner setter reads a `protected` Expansion field. If Expansion renames it, the mod fails to
    compile; that is handled when it happens (the same risk exists for other Expansion symbols dzo-admin uses).

## Approaches

| | Approach | Trade-off |
|---|---|---|
| A | Everything in the per-player record of the sync | Simple, but only online players; the offline player page stays empty. |
| B | A query command per player, when a page or dialog opens | Small sync, but N round trips per list and still nothing offline. |
| **C** | **A group list in the sync plus the faction per player; dzo joins by BI GUID** | **More mod code; the only one that covers offline players. Reuses the territory pattern (members already reach dzo as flag marker props).** |

**Picked: C** (user, 2026-12-10).

## Design

### Facts from Expansion this rests on

- **Groups:** `ExpansionPartyModule` (`CF_Modules<ExpansionPartyModule>.Get`), `GetAllParties()` returns
  `map<int, ref ExpansionPartyData>`. `ExpansionPartyData`: `GetPartyID()`, `GetPartyName()`, `GetOwnerUID()`,
  `GetPlayers()` (`ExpansionPartyPlayerData`: `GetID()` = BI GUID, `GetName()`), `AddPlayer(PlayerBase, bool
  owner)`, `RemoveMember(string uid)`, `Save()`. After a change: `UpdatePartyMembersServer(partyID)`, and
  `UpdatePlayerServer(null, identity)` for a player who left. `PlayerBase.Expansion_GetParty()` /
  `Expansion_GetPartyID()`. A player is in at most one group. `GetExpansionSettings().GetParty().MaxMembersInParty`
  (< 1 = no limit). COT's `ExpansionCOTGroupModule` (`InvitePlayerServer`, `RPC_KickMember`) is the reference for
  the order of calls and its refusals: the target must be online, not in a group, the group not full; the owner
  cannot be kicked.
- **Factions:** the faction lives on the player's `eAIGroup` (`PlayerBase.GetGroup()`), with
  `eAI_GetFactionTypeID()` (-1 = none). `eAIRegisterFaction.s_FactionTypes` (`map<int, typename>`) lists the
  registered factions; `eAIFaction.GetType(name)` maps a name to `"eAIFaction" + name`. COT's
  `JMPlayerModule.Exec_SetExpansionFaction` is the reference: none → `player.SetGroup(null)`; a faction →
  `player.GetGroup().SetFaction(f)`, or `eAIGroup.GetGroupByLeader(player, true, f)` without a group. The faction
  is saved with the character (`Expansion_OnEntityStorageAdditionalDataSave`). With Hardline faction persistence,
  `eAI_OnFactionChange` swaps the player's reputation: a side effect of the game, documented, not prevented.
- **Territories:** `ExpansionTerritory.TerritoryOwnerID` (protected, no setter, saved by `OnStoreSave`, sent by
  `OnSend`), `ExpansionTerritoryMember.SetRank(ExpansionTerritoryRank)` (MEMBER 0, MODERATOR 1, ADMIN 2),
  `TerritoryFlag.SetOwnerID(string)` (the flag owner may delete the territory, `Exec_DeleteTerritoryPlayer`).
  `MaxTerritoryPerPlayer` counts memberships, not ownership.

### Mod (dzo-admin 0.11.0)

**Hello features** (each only under its define):

| Feature | Define | Means |
|---|---|---|
| `expansion_groups` | `EXPANSIONMODGROUPS` | the `parties` sync part and `player_group_set` |
| `expansion_factions` | `EXPANSIONMODAI` | `faction` on every player, the `factions` list in the hello, `player_faction_set` |
| `territory_owner` | `EXPANSIONMODBASEBUILDING` | `territory_owner_set` |

The hello gets `ref array<string> factions`: the registered faction names (type name without the `eAIFaction`
prefix), sorted.

**Sync:**

- `DZOAdminPlayer` gets `string faction` and `bool faction_set`. `faction_set` is false when the feature is off;
  with the feature, `faction` is the name or `""` for none. dzo never reads `faction` without
  `expansion_factions` in the hello.
- New part `parties` (listed in `has`), every sync: `DZOAdminParty { int id; string name; string owner; ref
  array<ref DZOAdminPartyMember> members; }`, member `{ string guid; string name; }`. Sent in full each time
  (groups are few; the flags already go out in full).

**Commands.** `DZOAdminCommand` gets `int group_id`, `string faction`, `string expect`. Every command checks
its expectation first and refuses with a message on a mismatch, before it changes anything.

- `player_group_set` (`steam_id`, `group_id`: target group, `-1` = leave; `expect`: the current group id as a
  string, `"-1"` = none). Refusals, in order: player not online; `expect` ≠ current; target = current ("no
  change"); player owns their current group ("the player owns their group"); target group gone; target full.
  Then: `RemoveMember` from the old group and `Save`/`UpdatePartyMembersServer`; `AddPlayer(player, false)` to the
  new one and `Save`/`UpdatePartyMembersServer`; `UpdatePlayerServer` for the player. All checks run before the
  first write, so the add cannot fail after the remove.
- `player_faction_set` (`steam_id`, `faction`: a name or `""` for none; `expect`: the current name or `""`).
  Refusals: not online; `expect` ≠ current; no change; name not registered; **none** while the player's
  `eAIGroup` has other members (AI followers): `SetGroup(null)` would take the player out of that group, which
  is more than a faction change. Then as COT does.
- `territory_owner_set` (`flag`, `guid`: the new owner's BI GUID; `expect`: the current owner's BI GUID).
  Refusals: flag or territory not found; `expect` ≠ `GetOwnerID()`; new owner = current; new owner not online.
  Then, in one call: add the new owner as a member if they are not one (name from their identity); set the old
  owner's member rank to MEMBER (when they are a member); the new owner's rank to ADMIN;
  `DZOAdmin_SetOwnerID(guid)` on the territory; `SetOwnerID(guid)` and `SetSynchDirty()` on the flag;
  `UpdateClients(t, oldOwner)`.
- The modded setter: `modded class ExpansionTerritory { void DZOAdmin_SetOwnerID(string id) {
  TerritoryOwnerID = id; } }` under `#ifdef EXPANSIONMODBASEBUILDING`.

The existing `territory_member_add/remove` already refuse "already a member" / "not a member" / the owner;
they need no change.

### dzo

- **admin:** mirrors the new fields, features and the `parties` part in `proto.go`; the hub keeps the last
  parties list per instance (like markers); `Has(feature)` gates everything. Kinds `KindPlayerGroupSet`,
  `KindPlayerFactionSet`, `KindTerritoryOwnerSet`.
- **Faction memory:** migration `0008_player_factions.sql`: `player_factions (instance, steam_id, faction,
  seen_at, PRIMARY KEY (instance, steam_id))`. Written when a sync with `expansion_factions` reports a player
  whose faction differs from the stored one (or the first time), so not every sync writes. `faction = ''` stores
  "none". Kept like other player data (retention as `sightings`).
- **API:**
  - `GET .../players`: each player gets `group` (`{id, name, owner}` or null), `faction` (only with the
    feature: name or `""`), `territories` (`[{flag, name, rank}]`, from the flag markers' `member` props).
  - `GET .../groups`: the groups of an instance (id, name, owner, members), for the pick list.
  - `GET .../instance` (or the existing features endpoint): the feature flags and the faction list.
  - `POST .../players/{steamid}/group` `{group_id, expect}`: perm `group.edit`.
  - `POST .../players/{steamid}/faction` `{faction, expect}`: perm `faction.edit`.
  - `POST .../flags/{id}/owner` `{steam_id, expect}`: perm `territory.edit`. dzo derives the BI GUID from the
    Steam ID, as the member add does.
  - Player detail (`playerdb`): per instance `group`, `territories`, `faction` + `faction_seen`.
  - Every request body field is required: a missing `expect` or target is a 400, never "none".
  - Each change is an audit entry: `player.group`, `player.faction`, `territory.owner`, with from → to.
- **Permissions:** `group.edit` and `faction.edit`, granted to operator and admin, as `territory.edit`.
- **Web:**
  - Players table: Group, Faction, Territories columns, each only with its feature. Territories link to the
    base panel.
  - Player panel (the existing one that opens on a row): a section per module with a `<select>` that starts on
    the current value, a hidden `expect` with the value the page rendered, and a button that stays disabled
    until the selection differs. A confirm dialog says "from X to Y". "None" is its own option, never the empty
    default of a broken list.
  - Territories in the player panel: the memberships with a Remove button (not on the owned one) and an Add
    select of the other territories, both on the existing member endpoints.
  - Base panel: *Change owner*, a select of the online players, confirm "from X to Y"; `expect` = the owner the
    panel rendered.
  - A refusal from the mod shows as the error message of the action, as for the other actions.
  - Player page: group, territories, faction (`last seen <date>` for an offline player).
- **Old mod / new dzo:** without the features, no columns and no controls. **New mod / old dzo:** the extra
  JSON fields and the `parties` part are ignored.

### Tests

- Go: proto round trip; hub parties; faction memory writes only on change; API refusals for missing fields,
  missing feature, missing permission; GUID derivation for the owner; web rendering with and without each
  feature; e2e: the button stays disabled until the selection changes, the confirm text.
- Fuzz the new JSON parts with the existing sync fuzz target's seeds.
- `make test-client --expansion` (stable): live checks for all three commands, each refusal on `expect`
  mismatch (the "never by accident" rule), the owner refusal for groups, the "none" refusal with an AI follower
  if the test can recruit one (else documented as not live-tested), and the owner change (ranks, flag owner,
  territory owner after a reload of the flag).

### Docs

`docs/web.rst` (players table, player panel, base panel), `docs/api.rst` (endpoints, permissions),
`docs/admin-map.rst` or the mod protocol page (features, commands, `parties`), the player page, the
permission table, `debian/changelog` only if packaging changes (it does not).

## Left to the builder

- Exact template layout and wording of the panel sections, within the rules above.
- Whether the features/factions reach the web through an existing instance endpoint or a new one.
- Sorting of groups and factions in the pick lists (by name is the default).
