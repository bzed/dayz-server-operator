<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Expansion Affiliations Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Show the Expansion group, faction and territories of every player (online in the players table, offline on the player page), let operators change them for online players, and let them give a territory a new owner, without ever changing anything by accident.

**Architecture:** dzo-admin 0.11.0 reports three hello features, a `parties` sync part, the faction per player and the faction list, and carries three compare-and-set commands. dzo's hub keeps the parties; the API joins players to groups and territories by BI GUID; a small recorder remembers the last faction per player in the moderation store; the web adds columns, panel sections and a base-panel owner change.

**Tech Stack:** Go (net/http, html/template, htmx, SQLite via the moderation store, cobra), Enforce Script (DayZ 1.30, Expansion 1.9.86: Groups, AI, BaseBuilding), `scripts/test-client.sh --expansion`.

**Spec:** `docs/superpowers/specs/2026-12-10-expansion-affiliations-design.md`

## Global Constraints

- Branch `feature/expansion-affiliations` in dzo and in the `servermods/dzo-admin` submodule; mod version `0.11.0`, `DZOADMIN_PROTOCOL_VERSION` stays `1` (all changes are additive).
- Load the `dayz-dev` skill before touching `servermods/dzo-admin`; look up every Expansion symbol with `dayzmake api ... -m expansion` before using it. The symbols the spec lists under "Facts from Expansion" are verified.
- Hello features, exactly: `expansion_groups` (`#ifdef EXPANSIONMODGROUPS`), `expansion_factions` (`#ifdef EXPANSIONMODAI`), `territory_owner` (`#ifdef EXPANSIONMODBASEBUILDING`).
- Command kinds, exactly: `player_group_set`, `player_faction_set`, `territory_owner_set`. Every one checks `expect` before its first write and refuses on a mismatch.
- "None" is `group_id = -1` / `expect = "-1"` for groups and `""` for factions; it is only ever sent when the operator picked it. Every API body field is required (`400` when missing).
- Permissions: `group.edit`, `faction.edit` (operator and admin); the owner change uses `territory.edit`.
- Edits only for online players; for the owner change only the new owner must be online. The old owner becomes rank MEMBER.
- AGENTS.md: `make check` before pushing; `make test-client ARGS=--expansion` (stable, never `--exp`) for the mod, the protocol and the player actions, and the commit message says it passed; docs in the same commit as the behaviour (ASD-STE100 style); SPDX headers on new files; coverage ≥ 85 %.
- Only rebuild the PBO when mod code changed (memory: keep the checksum stable).

## Review Focus

1. **Stale page.** The player's group or faction, or the territory owner, changed in game after the page rendered → the mod refuses with "changed meanwhile", nothing is written. Live test in Task 8; the API passes `expect` through unchanged (test in Task 5).
2. **Missing or empty form field** (a `<select>` without a value, a crafted POST without `expect`) → `400`, never "none". Tests in Task 5 (API) and Task 6 (web handler).
3. **Player left between render and submit** → the API answers `409 player not online` before it queues anything (test in Task 5); the mod refuses too (Task 2).
4. **Old mod or module not loaded** → no column, no control, and the API answers `409` (tests in Task 5 and Task 6).
5. **Faction name the mod did not list** (typo in a crafted request, a faction from another instance) → the hub refuses it before queueing (test in Task 3); the mod refuses an unregistered name too (Task 2).

---

## File Structure

| File | Responsibility |
|---|---|
| `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c` | new JSON classes and fields |
| `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c` | `0.11.0` |
| `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Affiliations.c` (new) | groups list, faction read/write, group move, territory owner, modded `ExpansionTerritory` setter |
| `servermods/dzo-admin/src/DZOAdmin/scripts/5_Mission/DZOAdmin/Service.c` | hello features, faction list, `parties` part, command dispatch |
| `testmods/dzo-client-probe/...` | probe triggers for two groups (live test) |
| `internal/admin/proto.go`, `internal/admin/hub.go` | protocol mirror, parties, validation |
| `internal/moderation/migrations/sqlite/0008_player_factions.sql`, `internal/moderation/factions.go` (new) | last-seen faction |
| `internal/factions/factions.go` (new) | recorder: players stream → store |
| `internal/serve/serve.go` | wire the recorder |
| `internal/api/affiliations.go` (new), `internal/api/server.go`, `internal/api/tokens.go`, `internal/api/geo.go`, `internal/api/players.go` | join, endpoints, permissions |
| `internal/apiclient/client.go`, `cmd/dzo/player.go` | client methods, CLI |
| `internal/web/...` (`handlers.go`, `server.go`, `perms.go`, `players.go`, `templates/fragments.html`, `templates/playerdb.html`, `static` JS if the confirm needs it) | UI |
| `docs/web.rst`, `docs/api.rst`, `docs/cli.rst`, `docs/admin-map.rst` | docs |
| `scripts/test-client.sh` | live checks |

---

### Task 1: Mod reports groups, factions and the features

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c`, `.../3_Game/DZOAdmin/Version.c`, `.../5_Mission/DZOAdmin/Service.c`
- Create: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Affiliations.c`

**Interfaces:**
- Produces (JSON, mirrored by Task 3):
  - `DZOAdminPlayer`: `string faction; bool faction_set;`
  - `class DZOAdminPartyMember { string guid; string name; }`
  - `class DZOAdminParty { int id; string name; string owner; ref array<ref DZOAdminPartyMember> members; }`
  - `DZOAdminSync`: `ref array<ref DZOAdminParty> parties;` (with `"parties"` in `has`), `ref array<string> factions;` (hello only)
  - `class DZOAdminAffiliations` (4_World) with `static void Parties(out array<ref DZOAdminParty> list)` (`EXPANSIONMODGROUPS`), `static bool Faction(PlayerBase p, out string name)` (`EXPANSIONMODAI`; true and `""` for none), `static void Factions(out array<string> names)` (sorted).

- [ ] **Step 1: Create the submodule branch**

Run: `git -C servermods/dzo-admin switch -c feature/expansion-affiliations origin/main`
Expected: `Switched to a new branch`

- [ ] **Step 2: Add the Proto.c classes and fields above; set `DZOADMIN_VERSION = "0.11.0"`**

- [ ] **Step 3: Implement `DZOAdminAffiliations` in `Affiliations.c`**

`Parties`: `CF_Modules<ExpansionPartyModule>.Get(module)`, iterate `module.GetAllParties()`; per party `GetPartyID()`, `GetPartyName()`, `GetOwnerUID()`, members from `GetPlayers()` (`GetID()`, `GetName()`); skip null entries. `Faction`: `id = p.eAI_GetFactionTypeID()`; `-1` → `""`; else `eAIFaction.GetTypeByID(id)` and strip the `eAIFaction` prefix from `typename.ToString()`. `Factions`: every value of `eAIRegisterFaction.s_FactionTypes`, prefix stripped, sorted. Each method body sits inside its `#ifdef`; without the define the methods are absent and Service.c guards its calls with the same define.

- [ ] **Step 4: Wire Service.c**

In the hello block next to `s.features.Insert("base_actions")`: insert the three features under their defines and fill `s.factions`. In the player loop: `faction_set = DZOAdminAffiliations.Faction(p, faction)` under `EXPANSIONMODAI`. Every sync under `EXPANSIONMODGROUPS`: fill `s.parties` and `s.has.Insert("parties")`.

- [ ] **Step 5: Build and boot**

Run: `make test-client ARGS="--expansion --no-client"` (it builds the PBO and boots a server with Expansion).
Expected: the script log shows `[DZOAdmin] loaded, version 0.11.0`, no `Can't compile`; all existing verdicts pass. Then run `make test-client ARGS=--no-client` (vanilla) and expect the same: the `#ifdef`s compile out.

- [ ] **Step 6: Commit (in the submodule)**

```bash
git -C servermods/dzo-admin add -A src
git -C servermods/dzo-admin commit -m "mod: report Expansion groups, factions and the affiliation features (0.11.0)"
```

---

### Task 2: Mod commands with expectations

**Files:**
- Modify: `.../4_World/DZOAdmin/Affiliations.c`, `.../3_Game/DZOAdmin/Proto.c`, `.../5_Mission/DZOAdmin/Service.c`

**Interfaces:**
- Consumes: Task 1 classes.
- Produces: `DZOAdminCommand` fields `int group_id; string faction; string expect;` and these handlers, dispatched by `c.kind` in Service.c next to `territory_member_remove`; each returns `""` for ok or the refusal text:
  - `static string GroupSet(DZOAdminCommand c)` (`EXPANSIONMODGROUPS`)
  - `static string FactionSet(DZOAdminCommand c)` (`EXPANSIONMODAI`)
  - `static string OwnerSet(DZOAdminCommand c)` (`EXPANSIONMODBASEBUILDING`)
  - `modded class ExpansionTerritory { void DZOAdmin_SetOwnerID(string id) { TerritoryOwnerID = id; } }`
- Refusal texts (dzo shows them verbatim; Task 8 greps for them): `player not online`, `group changed meanwhile`, `faction changed meanwhile`, `owner changed meanwhile`, `no change`, `the player owns their group`, `group not found`, `group is full`, `unknown faction`, `the player leads other group members`, `flag not found`, `flag has no territory`, `new owner not online`.

- [ ] **Step 1: Implement `GroupSet`**

Order of checks, all before any write: find the player by `c.steam_id` the way the existing player commands in Service.c do, else `player not online`; `expect` = `"" + player.Expansion_GetPartyID()` else `group changed meanwhile`; `c.group_id == current` → `no change`; current party owner UID = player's `GetId()` → `the player owns their group`; target `GetPartyByID` null (when `group_id != -1`) → `group not found`; `MaxMembersInParty >= 1` and full → `group is full`. Writes as COT does: old party `RemoveMember(uid)`, `Save()`, `UpdatePartyMembersServer(old)`; new party `AddPlayer(player, false)`, `Save()`, `UpdatePartyMembersServer(new)`; `UpdatePlayerServer(newParty or null, identity)`.

- [ ] **Step 2: Implement `FactionSet`**

Checks: online; `Faction(p, cur)`, `c.expect != cur` → `faction changed meanwhile`; `c.faction == cur` → `no change`; non-empty `c.faction` and `eAIFaction.GetType(c.faction)` not in `eAIRegisterFaction.s_FactionIDs` → `unknown faction`; `c.faction == ""` and `p.GetGroup()` has more than one member (`eAIGroup.Count()`; look up the exact member-count method with `dayzmake api class -m expansion eAIGroup`) → `the player leads other group members`. Writes as `JMPlayerModule.Exec_SetExpansionFaction`: none → `p.SetGroup(null)`; else `eAIFaction.Create(c.faction)`, then `p.GetGroup().SetFaction(f)` or `eAIGroup.GetGroupByLeader(p, true, f)`.

- [ ] **Step 3: Implement `OwnerSet` and the modded setter**

Checks: `DZOAdminFlags.FindFlag(c.flag)` → `flag not found`; `DZOAdminBases.Territory(f)` → `flag has no territory`; `c.expect != t.GetOwnerID()` → `owner changed meanwhile`; `c.guid == t.GetOwnerID()` → `no change`; `PlayerBase.GetPlayerByUID(c.guid)` with identity → else `new owner not online`. Writes in this order: `AddMember(c.guid, identity.GetName())` when not a member; old owner's member `SetRank(ExpansionTerritoryRank.MEMBER)` when present; new owner's member `SetRank(ExpansionTerritoryRank.ADMIN)`; `t.DZOAdmin_SetOwnerID(c.guid)`; `f.SetOwnerID(c.guid)`; `f.SetSynchDirty()`; `UpdateClients(t, oldOwner)` (make `DZOAdminBases.UpdateClients` non-protected for this).

- [ ] **Step 4: Build and boot as in Task 1 Step 5**

Expected: version 0.11.0, no compile error, existing verdicts pass, with and without `--expansion`.

- [ ] **Step 5: Commit (in the submodule)**

```bash
git -C servermods/dzo-admin commit -am "mod: player_group_set, player_faction_set, territory_owner_set with expectations"
```

---

### Task 3: dzo protocol mirror, hub parties and validation

**Files:**
- Modify: `internal/admin/proto.go`, `internal/admin/hub.go`
- Test: `internal/admin/hub_test.go`, `internal/admin/proto_test.go` (or the existing proto test file), the sync fuzz seeds in `internal/admin/testdata`

**Interfaces:**
- Produces:
  - `const FeatureGroups = "expansion_groups"`, `FeatureFactions = "expansion_factions"`, `FeatureTerritoryOwner = "territory_owner"`
  - `const KindPlayerGroupSet = "player_group_set"`, `KindPlayerFactionSet = "player_faction_set"`, `KindTerritoryOwnerSet = "territory_owner_set"`
  - `Player`: `Faction string \`json:"faction"\``, `FactionSet Flag \`json:"faction_set"\``, and API-filled `Group *PlayerGroup \`json:"group,omitempty"\``, `Territories []PlayerTerritory \`json:"territories,omitempty"\``
  - `type PlayerGroup struct { ID int \`json:"id"\`; Name string \`json:"name"\`; Owner bool \`json:"owner"\` }`
  - `type PlayerTerritory struct { Flag, Name, Rank string }` (json `flag`, `name`, `rank`; rank as in `api.BaseMember`: owner/moderator/member)
  - `type Party struct { ID int; Name, Owner string; Members []PartyMember }`, `type PartyMember struct { GUID, Name string }` (json `id,name,owner,members` / `guid,name`)
  - `SyncRequest.Parties []Party \`json:"parties"\``, `SyncRequest.Factions []string \`json:"factions"\``, `Hello.Factions []string \`json:"factions,omitempty"\``
  - `Command`: `GroupID int \`json:"group_id"\``, `Faction string \`json:"faction,omitempty"\``, `Expect string \`json:"expect,omitempty"\``
  - `func (h *Hub) Parties() ([]Party, bool)`: a copy, and false until a sync carried `"parties"` in `has`.
  - Limits in `CheckCounts`: `parties` 1024, members per party 256, `factions` 256.

- [ ] **Step 1: Write the failing tests**

```go
func TestSyncKeepsPartiesOnlyWhenListed(t *testing.T) {
	h := NewHub("t1")
	h.Sync(SyncRequest{Hello: true, Features: []string{FeatureGroups}, Parties: []Party{{ID: 1, Name: "A"}}})
	_, ok := h.Parties()
	assert.False(t, ok) // not in has
	h.Sync(SyncRequest{Has: []string{"parties"}, Parties: []Party{{ID: 1, Name: "A", Owner: guidA}}})
	ps, ok := h.Parties()
	require.True(t, ok)
	assert.Equal(t, "A", ps[0].Name)
}

func TestHelloKeepsFactions(t *testing.T) // Sync hello with Factions {"East","West"} → Status().Hello.Factions == {"East","West"}

func TestValidateAffiliationCommands(t *testing.T) // table, each a Submit/Enqueue error or nil:
// group: steam_id invalid → err; group_id -2 → err; expect "" → err; expect "x" → err; group_id 3, expect "3" → err ("no change"); group_id -1, expect "3" → nil
// faction: hello factions {"East","West"}; faction "North" → err "unknown faction"; expect "North" → err; faction "", expect "East" → nil; faction "East", expect "East" → err
// owner: flag "" → err; guid not a BI GUID → err; expect not a BI GUID → err; guid == expect → err; valid → nil
// without the matching hello feature each kind → err "does not report"

func TestCheckCountsParties(t *testing.T) // 1025 parties → error naming "parties"; a party with 257 members → error
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/admin -run 'Parties|HelloKeepsFactions|ValidateAffiliation|CheckCountsParties'`
Expected: FAIL (undefined: Party, FeatureGroups, ...)

- [ ] **Step 3: Implement the types, `Hub.Parties`, the hello factions, the limits and the three `validate` cases**

`validate` checks the feature against `h.hello` first, then the fields as in the test table; the faction lists come from `h.hello.Factions`. `Expect` for groups is parsed with `strconv.Atoi`.

- [ ] **Step 4: Add a fuzz seed with `parties`, `factions` and `faction` fields to the sync fuzz target's corpus; run the tests**

Run: `go test ./internal/admin`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/admin
git commit -m "admin: mirror Expansion groups and factions, validate the affiliation commands"
```

---

### Task 4: Last-seen faction

**Files:**
- Create: `internal/moderation/migrations/sqlite/0008_player_factions.sql`, `internal/moderation/factions.go`, `internal/moderation/factions_test.go`, `internal/factions/factions.go`, `internal/factions/factions_test.go`
- Modify: `internal/moderation/players.go` (orphan cleanup list), `internal/serve/serve.go`

**Interfaces:**
- Produces:
  - Table `player_factions (instance TEXT NOT NULL, steam_id TEXT NOT NULL, faction TEXT NOT NULL, seen_at INTEGER NOT NULL, PRIMARY KEY (instance, steam_id))`.
  - `func (s *Store) SeenFaction(ctx context.Context, instance, steamID, faction string, now time.Time) error` (upsert; refuses an invalid Steam ID; faction capped at 64 bytes)
  - `type FactionSeen struct { Instance, Faction string; SeenAt time.Time }`
  - `func (s *Store) Factions(ctx context.Context, steamID string) ([]FactionSeen, error)`
  - `factions.Recorder{Store, Logf}` with `Set(ctx, src func(string) (Source, bool), names []string)` and `Wait()`, as `structures.Recorder`; `Source` = `Subscribe(ctx) <-chan admin.StreamEvent` + `Status() admin.Status`.

- [ ] **Step 1: Write the failing tests**

```go
func TestSeenFactionUpserts(t *testing.T) // SeenFaction(a, S, "East", t1), then (a, S, "", t2) → Factions(S) == [{a, "", t2}]
func TestFactionsRemovedWithOrphanPlayer(t *testing.T) // the orphan cleanup that removes S's player row removes its player_factions rows
func TestRecorderWritesOnlyChanges(t *testing.T) // fake source emits "players" thrice with S faction "East" (FactionSet true), then "West" → store got 2 writes; a player with FactionSet false → no write; hello without expansion_factions → no write
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/moderation ./internal/factions -run 'Faction|Recorder'`
Expected: FAIL

- [ ] **Step 3: Implement the migration, the store methods, the cleanup entry and the recorder; wire it in `serve.go` after the structures recorder (stopped before the store closes)**

The recorder keeps `map[steamID]faction` per instance in memory and writes only when the value differs or is new.

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/moderation ./internal/factions ./internal/serve`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/moderation internal/factions internal/serve
git commit -m "moderation: remember the last Expansion faction a player was seen with"
```

---

### Task 5: API, client and CLI

**Files:**
- Create: `internal/api/affiliations.go`, `internal/api/affiliations_test.go`
- Modify: `internal/api/server.go` (routes), `internal/api/tokens.go` (perms), `internal/api/geo.go` (`players`), `internal/api/players.go` (`PlayerDetail`), `internal/apiclient/client.go`, `cmd/dzo/player.go`, `docs/api.rst`, `docs/cli.rst`
- Test: `internal/apiclient/client_test.go`, `cmd/dzo/admin_test.go`

**Interfaces:**
- Consumes: Task 3 types; Task 4 `Store.Factions(ctx, steamID) ([]moderation.FactionSeen, error)` for `Faction`/`FactionSeen` of an offline player.
- Produces:
  - `PermGroupEdit = "group.edit"`, `PermFactionEdit = "faction.edit"`, added to `RoleOperator` and `RoleAdmin`.
  - `func affiliate(ps []admin.Player, parties []admin.Party, hasParties bool, flags []admin.Marker) []admin.Player`: fills `Group` (party whose members hold the player's BI GUID, `Owner` when it is the party owner) and `Territories` (flag markers whose `member` props hold the GUID; reuse `baseMembers` and `baseMemberRanks`). The BI GUID comes from `moderation.DeriveBIGUID(p.SteamID)`.
  - `type Group struct { ID int; Name, Owner string; Members []BaseMember }` for `GET /instances/{instance}/groups` (`PermView`); `409` without `expansion_groups`.
  - `type Affiliation struct { Instance string; Group *admin.PlayerGroup; Territories []admin.PlayerTerritory; Faction *string; FactionSeen *time.Time }` and `PlayerDetail.Affiliations []Affiliation \`json:"affiliations"\``: one per instance the caller may view whose hub reports any of the three features.
  - Routes: `POST .../players/{steamid}/group` `{"group_id": int, "expect": string}` (`PermGroupEdit`), `POST .../players/{steamid}/faction` `{"faction": string, "expect": string}` (`PermFactionEdit`), `POST .../flags/{id}/owner` `{"steam_id": string, "expect": string}` (`PermTerritoryEdit`; `expect` is the current owner's BI GUID).
  - Bodies decode into structs with pointer fields (`*int`, `*string`); a nil field → `400 "missing <name>"`.
  - Before queueing: `409` when the hub lacks the feature (as `baseActionReady`), `409 "player not online"` when the Steam ID is not in `hub.Players()` (group, faction) or the new owner is not (owner).
  - Audit action names: `player.group`, `player.faction`, `territory.owner`; target `"<steamid>: <expect> -> <new>"` / `"<flag>: <old guid> -> <new guid>"`.
  - apiclient: `SetPlayerGroup(ctx, inst, steamID string, groupID int, expect string) (api.ActionResult, error)`, `SetPlayerFaction(ctx, inst, steamID, faction, expect string)`, `SetTerritoryOwner(ctx, inst, flag, steamID, expectGUID string)`, `Groups(ctx, inst) ([]api.Group, error)`.
  - CLI: `dzo player group <instance> <steamid> <group-id|none> --expect <id|none>`, `dzo player faction <instance> <steamid> <name|none> --expect <name|none>`, `dzo player groups <instance>`, `dzo flag owner <instance> <id> <steamid> --expect <guid>`. `--expect` is required (cobra `MarkFlagRequired`).

- [ ] **Step 1: Write the failing tests**

```go
func TestPlayersCarryAffiliations(t *testing.T) // hub with a player (Steam ID S), parties {ID 7 "Wolves" owner G(S)}, a flag marker with prop member "G(S) 0 bob" and territory "Camp" → GET players: group {7 Wolves true}, territories [{flag id, Camp, member}]
func TestPlayersWithoutFeatureHaveNoGroup(t *testing.T) // no expansion_groups → JSON has no "group"
func TestGroupSetNeedsEveryField(t *testing.T) // bodies {}, {"group_id":3}, {"expect":"-1"} → 400 each; nothing queued
func TestGroupSetPassesExpect(t *testing.T) // {"group_id":-1,"expect":"7"} → queued Command{Kind: KindPlayerGroupSet, SteamID: S, GroupID: -1, Expect: "7"}
func TestFactionSetEmptyMeansNone(t *testing.T) // {"faction":"","expect":"East"} → Command.Faction == "", Expect "East"; body without "faction" → 400
func TestAffiliationEditsNeedOnlinePlayer(t *testing.T) // S not in hub.Players() → 409 "player not online" for group and faction; owner with an offline new owner → 409
func TestAffiliationEditsNeedFeature(t *testing.T) // hello without the feature → 409 for each route
func TestAffiliationPermissions(t *testing.T) // moderator → 403 on all three; operator → allowed
func TestOwnerSetDerivesGUID(t *testing.T) // {"steam_id": S2, "expect": G1} → Command{Kind: KindTerritoryOwnerSet, Flag: id, GUID: DeriveBIGUID(S2), Expect: G1}
func TestPlayerDetailAffiliationsOffline(t *testing.T) // player not online, member of party 7 and of territory Camp, stored faction "West" seen at T → affiliations[0]: group 7, Camp, faction "West", faction_seen T
```

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/api -run 'Affiliation|PlayersCarry|PlayersWithoutFeature|GroupSet|FactionSet|OwnerSet|PlayerDetailAffiliations'`
Expected: FAIL (undefined)

- [ ] **Step 3: Implement `affiliations.go`, the routes, the perms, the `players` join and `PlayerDetail.Affiliations`**

- [ ] **Step 4: Run the API tests**

Run: `go test ./internal/api`
Expected: PASS

- [ ] **Step 5: apiclient methods and CLI commands, with tests**

`TestSetPlayerGroupSendsBody` (httptest server asserts path and JSON `{"group_id":-1,"expect":"7"}`); CLI test: `dzo player group t1 S none --expect 7` sends `group_id -1`, `expect "7"`; without `--expect` the command fails with `required flag(s) "expect" not set`.

Run: `go test ./internal/apiclient ./cmd/dzo`
Expected: PASS

- [ ] **Step 6: Docs**

`docs/api.rst`: the four endpoints, bodies, `400`/`409` cases, the new permissions in the role table, the `group`/`faction`/`territories` fields of the players answer and `affiliations` of the player detail. `docs/cli.rst`: the four commands. Run: `make docs` → no warnings.

- [ ] **Step 7: Commit**

```bash
git add internal/api internal/apiclient cmd/dzo docs/api.rst docs/cli.rst
git commit -m "api: Expansion groups, factions and territories of a player; group, faction and owner changes"
```

---

### Task 6: Web

**Files:**
- Modify: `internal/web/templates/fragments.html` (`players`, `panel`, `bpanel`), `internal/web/templates/playerdb.html` (`player`), `internal/web/handlers.go` (`panelView`, `playerPanel`, act funcs), `internal/web/server.go` (routes), `internal/web/perms.go`, `internal/web/players.go`, `internal/web/bases.go`, the panel JS in `internal/web/static` if the "enable on change" needs code, `docs/web.rst`
- Test: `internal/web/players_test.go`, `internal/web/bases_test.go` (or the existing bases web test), `internal/web/e2e_affiliations_test.go` (new)

**Interfaces:**
- Consumes: Task 5 client methods and fields.
- Produces:
  - `can.GroupEdit`, `can.FactionEdit` (and both in `Any()`).
  - `panelView` gains `Groups []api.Group`, `Factions []string`, `HasGroups, HasFactions, HasTerritories bool`, `Flags []api.Base` (territories the player could join).
  - Web routes: `POST {inst}/players/{steamid}/group` (form `group_id`, `expect`), `POST {inst}/players/{steamid}/faction` (form `faction`, `expect`), `POST {inst}/flags/{id}/owner` (form `steam_id`, `expect`). Each act func refuses a form without the field (`r.PostForm` lookup with `ok`) with the flash text `missing <field>` and never calls the client.
  - Select values: groups by id, `-1` labelled "No group"; factions by name, `none` labelled "No faction" and mapped to `""` by the act func only when the value is exactly `none`.

- [ ] **Step 1: Write the failing tests**

```go
func TestPlayersTableAffiliationColumns(t *testing.T) // API reports all three features → <th>Group</th>, <th>Faction</th>, <th>Territories</th>; the row shows "Wolves (owner)", "East", a link to the base panel of "Camp"
func TestPlayersTableNoColumnsWithoutFeatures(t *testing.T) // none of the features → none of the three headers
func TestPanelGroupFormCarriesExpect(t *testing.T) // panel HTML: <select name="group_id"> with "Wolves" selected, <input type="hidden" name="expect" value="7">, the submit button disabled
func TestActGroupMissingFieldNeverCalls(t *testing.T) // POST without expect → flash "missing expect"; the fake API saw no request
func TestActFactionNoneMapsToEmpty(t *testing.T) // POST faction=none expect=East → API body {"faction":"","expect":"East"}; faction="" → flash "missing faction"
func TestBasePanelOwnerChange(t *testing.T) // operator: a select of online players and hidden expect = the owner's GUID; viewer: no form
func TestPanelTerritoryMemberships(t *testing.T) // panel lists "Camp (member)" with a Remove form posting to {inst}/flags/<id>/members/<guid>/remove, none on an owned territory; an Add select lists only the other territories and posts steam_id to {inst}/flags/<id>/members
func TestPlayerPageAffiliations(t *testing.T) // detail with affiliations → "Wolves", "Camp (member)", "East, last seen <date>" when offline
```

e2e (`e2e_affiliations_test.go`, chromedp as the other e2e tests): the group submit button is disabled until another option is picked; the confirm dialog text is `Move <name> from Wolves to No group?`; picking the original option again disables it.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/web -run 'Affiliation|PlayersTable|PanelGroup|PanelTerritory|ActGroup|ActFaction|BasePanelOwner|PlayerPageAffiliations'`
Expected: FAIL

- [ ] **Step 3: Implement the templates, view fields, routes, act funcs and perms**

The confirm uses `hx-confirm` built from the selected option's label, as the existing confirms do; the "enable on change" compares the select's value with the hidden `expect`.

- [ ] **Step 4: Run the web tests and the e2e test**

Run: `go test ./internal/web && make e2e`
Expected: PASS

- [ ] **Step 5: Docs**

`docs/web.rst`: the three columns (when they show), the panel sections, the "from → to" confirm, the refusals the mod gives (the texts from Task 2), the base panel owner change (old owner becomes a member), the player page lines (faction "last seen"), the two new permissions. Run `make docs`.

- [ ] **Step 6: Commit**

```bash
git add internal/web docs/web.rst
git commit -m "web: Expansion group, faction and territories in the players table and panel; territory owner change"
```

---

### Task 7: Protocol docs and submodule pointer

**Files:**
- Modify: `docs/admin-map.rst` (mod protocol: features, `parties`, `faction`/`faction_set`, `factions`, the three commands with fields and refusals), the submodule pointer `servermods/dzo-admin`, the mod's own `README.md` command list

- [ ] **Step 1: Write the protocol docs** (search afterwards: `grep -n 'territory_owner_set\|expansion_groups\|faction_set' docs/*.rst` finds each in prose)

- [ ] **Step 2: Run `make docs`**

Expected: no warnings.

- [ ] **Step 3: Commit the mod README in the submodule, then the pointer and docs in dzo**

```bash
git -C servermods/dzo-admin commit -am "docs: affiliation commands and features"
git add servermods/dzo-admin docs/admin-map.rst
git commit -m "admin: dzo-admin 0.11.0 (Expansion affiliations) and its protocol docs"
```

---

### Task 8: Live checks in test-client

**Files:**
- Modify: `testmods/dzo-client-probe/src/DZOClientProbe/scripts/5_Mission/DZOClientProbe.c` (and its 4_World file if the trigger needs it), `scripts/test-client.sh`

**Interfaces:**
- Consumes: the CLI commands of Task 5, the refusal texts of Task 2.
- Produces: probe trigger file `groups`: the probe creates two Expansion groups, "Probe Wolves" and "Probe Bears", each owned by a fixed fake BI GUID (look up how `ExpansionPartyModule` creates a party server-side without an online owner: `new ExpansionPartyData(id)` and its setters, `m_Parties` insert via the module's public API; verify with `dayzmake api class -m expansion ExpansionPartyData`).

- [ ] **Step 1: Add the probe trigger and the checks in the `--expansion` block, with the client player online**

Verdicts (each a `verdict "..." $s` line, as the existing ones):
- `groups: the hello reports expansion_groups, expansion_factions and territory_owner`
- `groups: dzo lists the probe groups` (`dzo player groups t1`)
- `group: a wrong --expect is refused and nothing changes` (`... --expect 999` → output has `group changed meanwhile`; player still without group)
- `group: the player joins Probe Wolves` then `group: the player moves to Probe Bears` then `group: the player leaves (none)`
- `faction: a wrong --expect is refused` (`faction changed meanwhile`)
- `faction: an unknown faction is refused by dzo` (non-zero exit, no command queued)
- `faction: set East, then none; the players answer shows each`
- `faction: dzo remembers the last faction after the player leaves` (`dzo` API player detail `affiliations[].faction`)
- `owner: a wrong --expect is refused` (`owner changed meanwhile`)
- `owner: the client player becomes owner of Probe Camp; the old owner (probe) is a member` (`dzo flag members` shows `owner <client name>` and `member probe`)
- `owner: an offline new owner is refused by the API` (409)
- The "none with AI followers" refusal is not live-tested (no follower in the probe); say so in a comment above the faction checks.

- [ ] **Step 2: Run the live test**

Run: `make test-client ARGS=--expansion`
Expected: every verdict `ok`, including the existing ones.

- [ ] **Step 3: Commit**

```bash
git add testmods scripts/test-client.sh
git commit -m "test-client: live checks of the Expansion affiliations

make test-client ARGS=--expansion passed (stable)."
```

---

### Task 9: Whole-branch gate

- [ ] **Step 1: Run `make check`**

Expected: every step passes, coverage ≥ 85 %.

- [ ] **Step 2: Search the docs for each new name** (`group.edit`, `faction.edit`, `player_group_set`, `player_faction_set`, `territory_owner_set`, `expansion_groups`, `expansion_factions`, `territory_owner`, `dzo flag owner`, `dzo player group`): each appears in prose.

- [ ] **Step 3: Update the memory file `expansion-affiliations-progress.md` with the state and the open items.**
