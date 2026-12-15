<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Heal fills food and water

## Problem

`player_heal` (`dzo player heal`, the API, the web Heal button) leaves food and water as they were. Operators
expect a healed player to be fit: not starving or dying of thirst a minute later.

The cause is on purpose, not a slip: `PlayerBase.DZOAdminHeal()`
(`servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Players.c`) saves energy and water before
`GetPlayerStats().ResetAllStats()` and puts them back after it ("healing is not feeding").
`ResetAllStats()` sets energy and water to their *initial* values, not the maximum, so dropping the save is
not enough: they must be set to the maximum.

## What heal already restores (checked against the vanilla 1.30 scripts)

- Health, blood and shock: `DamageSystem.ResetAllZones(this)` sets `""` and every damage zone to
  `GetMaxHealth(zone, "Health"|"Shock"|"Blood")`. Correct, no change. The live test checks
  hp > 90 and blood > 4000 after a heal; shock is not checked.
- Modifiers (diseases, broken bones), bleeding sources, agents, stamina, unconsciousness: restored.
- Heat buffer, heat comfort, thermal bias and blood type: saved and put back. Keep that (temperature is
  the environment, the blood type is the player's identity).

## Fix

Follow the vanilla debug `PlayerBase.ResetPlayer(bool set_max)` (`scripts/4_World/Entities/ManBase/PlayerBase.c`,
the `set_max` branch):

1. In `DZOAdminHeal()`, stop saving and restoring `energyValue` and `waterValue`. After `ResetAllStats()`
   and the restore of the other saved stats, set
   `GetStatWater().Set(GetStatWater().GetMax());` and `GetStatEnergy().Set(GetStatEnergy().GetMax());`.
   Do not touch the stomach (`GetStomach()`): filling the stats directly needs no food in it, and clearing it
   is not asked for.
2. Rewrite the comment above `DZOAdminHeal()`: it now fills food and water.
3. Bump the mod version: `DZOADMIN_VERSION` in `scripts/3_Game/DZOAdmin/Version.c` to `0.11.2`, and add the
   matching entry wherever the 0.11.1 release recorded one (see `git -C servermods/dzo-admin show 8c3465a
   --stat` and `git log -p` of `Version.c` for the pattern; README of the mod, its changelog if any).
   Do not build or sign the PBO; that is done after the review.

## Test (write it first)

The only check against the game is `scripts/test-client.sh` with the probe mod
`testmods/dzo-client-probe/src/DZOClientProbe/scripts/5_Mission/DZOClientProbe.c`:

1. Probe: the `hurt` trigger (around line 223) also empties food and water:
   `p.GetStatEnergy().Set(0)` and `p.GetStatWater().Set(0)` (null-check `p.GetStatEnergy()` /
   `p.GetStatWater()`). The `DZO-PROBE player` line (around line 274) gets two more fields, appended
   after `gear=` and before `alive=`: `energy=<Math.Round(energy)> water=<Math.Round(water)>`. Update the
   header comment (line 7/8) that lists the fields and what `hurt` does.
2. `scripts/test-client.sh` (the heal block around line 1590): after `hurt`, add a verdict that energy and
   water are low (`waitpf energy -lt 100`, `waitpf water -lt 100`). After the heal, require
   `waitpf energy -gt 4000` and `waitpf water -gt 4000` as well (the maxima are
   `PlayerConstants.SL_ENERGY_MAX` / `SL_WATER_MAX`, 5000 in 1.30; use the vanilla constants in the
   probe if they read the max) and put the values into the verdict text. `pfield` matches
   `" <name>="`, so `energy=` and `water=` must not collide with another field name.
3. The unit tests on the Go side do not change (the command and its answer are unchanged).

## Documentation (same commit)

- `docs/admin-map.rst` (line ~35): heal now also fills food and water; remove "food and water stay as they
  are".
- `docs/cli.rst` (line ~299), `docs/api.rst` (line ~367), `docs/web.rst` where heal is described: name
  food and water where the page lists what heal restores, or leave the short form if it lists nothing.
- `servermods/dzo-admin/README.md`: wherever `player_heal` is described.
- Simplified Technical English (`docs/development.rst`, Documentation writing style).

## Commits and checks

- Two repositories: `servermods/dzo-admin` is its own git repository. Work on a branch
  `fix/heal-food-water` in both. Mod commit: `mod: heal fills food and water` (mod code, version, mod
  README). dzo commit: `fix: heal fills food and water` (probe, test-client.sh, docs, this plan).
- `make check` in the dzo repository must pass. `make docs` must pass.
- Not by the implementer: building and signing the PBO and `make test-client` (needs DayZ; run after the
  review). Do not push, do not open pull requests.

## Part 2: heatstroke, bolts, bleeding (2026-12-15)

Checked against the vanilla 1.30 scripts:

- **Diseases.** Every disease modifier except heatstroke activates from an agent (`GetSingleAgentCount`):
  cold, influenza, pneumonia, cholera, salmonella, poisoning, brain, wound infection, contamination 1-3,
  heavy metal, irritated eyes, silicosis. `m_AgentPool.RemoveAllAgents()` plus
  `GetModifiersManager().ResetAll()` cures them. Broken legs and arms go with the modifiers
  (`BrokenLegsMdfr` sets `NO_BROKEN_LEGS` on deactivate) and the zone health. No change.
- **Heatstroke is not cured.** `HeatStrokePhase1..4Mdfr` activate on `GetThermalBiasHandler().Get() > 0`
  (stage thresholds 0, 0.4, 0.6, 0.85). `DZOAdminHeal()` saves the thermal bias and puts it back after
  `ResetAllStats()` (copied from the Cupid's bolt code), so the heatstroke comes back on the next modifier
  tick. Fix: stop saving and restoring the thermal bias. `ResetAllStats()` sets it to its initial `0.0`
  (`PlayerStatsPCO`, `THERMAL_BIAS` range -1..1, init 0). Keep heat buffer and heat comfort (the environment).
- **Bleeding.** `m_BleedingManagerServer.RemoveAllSources()` already removes every source and clears the
  bleeding bits. Note: `BleedingSourcesManagerServer.RemoveBleedingSource()` can insert `WOUND_AGENT`
  (infection chance), so `RemoveAllAgents()` must stay *after* `RemoveAllSources()`; it does now. Add a
  comment that says so. Verify with a test (below).
- **Bolts.** `ArrowManagerBase.DropAllArrows()` unparents every stuck bolt and places it on the surface
  where it is. Vanilla calls it from `PlayerBase.OnBleedingSourceRemoved()` only when the last bleeding
  source goes, so a bolt in a player who does not bleed (bandaged) stays stuck. Fix: after
  `RemoveAllSources()`, `ArrowManagerBase arrows = GetArrowManager(); if (arrows) arrows.DropAllArrows();`.
  Do not use `ClearArrows()` (it deletes them). The bolts stay on the ground as normal items.

### Mod changes (`Players.c`)

1. Remove the `thermalBias` save and restore. Comment: heal cures heatstroke, the bias starts again at 0.
2. Drop all bolts after removing the bleeding sources.
3. Comment the order: `RemoveAllAgents()` after `RemoveAllSources()`, because removing a source can infect.
4. Rewrite the comment above `DZOAdminHeal()`. The version stays `0.11.2` (not released); extend the README
   0.11.2 paragraph (heatstroke cured, bolts fall to the ground, bleeding stops).

### Probe and live test (write first)

Probe (`DZOClientProbe.c`), all server side, null-check every manager:

- `hurt` also: adds one bleeding source (look up a valid selection name in the `RegisterBleedingZoneEx`
  calls of the vanilla `BleedingSourcesManagerBase` and its subclasses, then
  `p.GetBleedingManagerServer().AttemptAddBleedingSourceBySelection(<name>)`); inserts an agent
  (`p.InsertAgent(eAgents.INFLUENZA, <amount above the activation threshold>)`, check the signature);
  sets `p.GetThermalBiasHandler().Set(0.5)` (heatstroke stage 2; not 0.85 or more, stage 4 makes the
  player unconscious).
- New trigger file `$profile:dzo_probe/bolt`: creates an `Ammo_HuntingBolt` at the player, sets its
  quantity to 1, and sticks it into the player with `p.AddChild(bolt, -1)` (`Bolt_Base.EEParentedTo`
  registers it with the arrow manager). No bleeding source. The probe keeps a reference to the bolt.
- New fields on the player line, after `water=` and before `alive=`:
  `bleed=<GetBleedingSourceCount()> sick=<0|1: any agent count > 0; find the PlayerBase or PlayerAgentPool
  call that gives the agents> heat=<0|1: any of MDF_HEAT_STROKE1..4 active>
  arrows=<GetArrowManager().GetArrowsCount()> bolt=<0: no probe bolt, 1: stuck (has a parent), 2: on the
  ground (exists, no parent)>`. All values are non-negative integers (`pfield` reads `[0-9]*`). Do not add
  the raw thermal bias: it can go negative. Update the header comment.

`scripts/test-client.sh`, the heal block:

- After `hurt`: verdicts that `bleed -gt 0`, `sick -eq 1`, `heat -eq 1` (use `waitpf`; the modifiers tick
  every few seconds).
- After the heal: `bleed -eq 0`, `sick -eq 0`, `heat -eq 0` in addition to the existing checks, with the
  values in the verdict text.
- Then, before fix gear: `touch "$tree/profiles/dzo_probe/bolt"`, verdict `arrows -eq 1` and `bolt -eq 1`,
  `dzo player heal`, verdict `arrows -eq 0` and `bolt -eq 2` ("player heal drops a stuck bolt to the
  ground"). This path has no bleeding source, so it proves the explicit `DropAllArrows()`.

### Docs

Name heatstroke, all diseases, bleeding and stuck bolts (they fall to the ground) wherever heal's effect is
listed: `docs/admin-map.rst`, `docs/cli.rst`, `docs/api.rst`, the CLI help in `cmd/dzo/player.go`, the web
tooltip in `internal/web/templates/fragments.html`, the API client comment, the mod README. Keep the lists
short.

### Commits

New commits on the existing `fix/heal-food-water` branches (do not amend): mod
`mod: heal cures heatstroke and drops stuck bolts`, dzo `fix: heal cures heatstroke and drops stuck bolts`
(probe, test-client.sh, docs, this plan, the submodule pointer).
