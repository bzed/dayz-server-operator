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
