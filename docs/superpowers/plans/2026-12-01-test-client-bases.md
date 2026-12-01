<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# test-client: the bases overview against the real game

**Goal:** `scripts/test-client.sh` checks the four things of the bases overview (PR #39, dzo-admin 0.9.0)
that only the real game can show: the object ID (`oid`) on a built flag part, the `repair` feed event,
the builder on the bases list, and that a base record survives a server restart (re-keyed when the
flag's ID changes).

**Architecture:** the probe servermod `testmods/dzo-client-probe` makes the game actions on a trigger file
(`$profile:dzo_probe/<name>`), as it does for the event feed. The dzo-admin mod does not change (its PBO
and checksum stay the same). A record needs a valid Steam ID (`moderation.ValidSteamID`), so only the
real client's player (`dzotester`) can make one; the probe's characters without an identity can only
show the feed fields.

**Facts the tasks build on:**
- `DZOAdminFeedHooks.Part` sets `oid = DZOAdminFlags.FlagId(flag)` on a flag part build. `FlagId` is
  `f<b1>.<b2>.<b3>.<b4>` (persistent ID), or `f<type>@<x>,<z>` while the persistent ID is all 0.
- `modded class ActionRepairPart.OnFinishProgressServer` (FeedHooks.c) reads the part from the target's
  component (`DZOAdminFeedHooks.RepairPart(ent, componentIndex)`) before `super`, then sends `repair`.
- `internal/structures` records a `build`/`repair` event with an `oid` and a valid Steam ID;
  `SyncStructures` moves a record to a new marker ID of the same type within 2 m.
- `GET /api/v1/instances/{instance}/bases` lists the records (operator token).
- dzo stops a server with RCon `#shutdown` (`internal/instance/shutdown.go`); test-client runs without
  BattlEye (no RCon) unless `--bans`.

## Tasks

1. **Feed fields without a client.** Feed probe: build a flag kit on a new flag and repair one flag part
   with the identity-less character. test-client (`server_tests`, also in `--no-client`): the flag
   `build` events carry an `oid` that is the ID of a Flags marker at that place; one `repair` event names
   the part, the flag type and the same `oid`.
2. **The builder.** A new probe trigger builds a flag kit with the connected player (and repairs a part).
   test-client (client run, before the player is killed): `/bases` lists the flag with the player's
   Steam ID and name as the builder, and the last work is the repair.
3. **The restart (`--restart`).** At the end of a client run with `--restart`: stop the server so that
   it writes its storage, start it again with the same command, wait for dzo-admin to sync, and check
   that `/bases` still lists the builder's flag exactly once at its place, with the builder kept. Print
   whether the ID changed (re-key) or stayed.

Every task: shellcheck-clean `scripts/test-client.sh`, the usage line and the header comment updated,
`docs/development.rst` (test-client section) updated, and a stable `make test-client` run (Task 1:
`ARGS=--no-client` is enough; Tasks 2 and 3: the full run, Task 3 with `ARGS=--restart`) named in the
commit message.
