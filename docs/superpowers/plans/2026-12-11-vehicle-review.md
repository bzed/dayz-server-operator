<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Vehicle Review Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Flip and move put every vehicle kind (car, truck, motorbike, boat, Expansion helicopter) upright, at rest and above the surface, and the live test-client proves it for each kind.

**Architecture:** The mod places a vehicle by its origin plus a fixed 1 m (`DZOAdminWorld.PlaceVehicle`, `FlipEntity` in `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/World.c`). That is too little for a model whose origin sits high above its lowest point (the gyrocopter ends up below the ground), and too much drop for a heavy truck (it bounces and flips again). Both functions change to put the bottom of the collision box a small clearance above the highest surface, and flip also clears the linear velocity. A probe in the test servermod reports the clearance and tilt of a vehicle, so test-client can check the result, not only the `ok` of the command.

**Tech Stack:** Enforce Script (DayZ 1.30 stable), dayzmake, bash (`scripts/test-client.sh`), Go only for docs and version.

**Spec:** this file. Source of the bugs: memory notes of 2026-12-07 and the user's report of 2026-12-11 (see "Known bugs").

## Known bugs (the requirements)

1. A vanilla boat (`Boat_01_Orange`) vanishes right after `vehicle flip` while a client is connected; the test-client boat checks after the flip fail. Without a client they pass.
2. An Expansion gyrocopter moved with `vehicle move` (or a drag on the map) ends up **below the ground** at the target.
3. Flipping the vanilla truck (`Truck_01_*`) **on a road** makes it bounce so much that it flips over again.
4. The bigger Expansion helicopters (`ExpansionMh6`, `ExpansionUh1h`, `ExpansionMerlin`) are untested for flip and move.

## Global Constraints

- Load the `dayz-dev` skill before touching `servermods/dzo-admin` or `testmods/`; look up every class and method with the dayzmake API index (`-m expansion` for the helicopters) before using it. Verified so far: `Object.GetCollisionBox(out vector minMax[2])` returns bool; `ExpansionHelicopterScript` is a `CarScript`; its subclasses are `ExpansionGyrocopter`, `ExpansionBigGyrocopter`, `ExpansionHatchBird`, `ExpansionMerlin`, `ExpansionMh6`, `ExpansionUh1h`.
- Only rebuild the dzo-admin PBO when the mod code changed; bump `DZOADMIN_VERSION` (now `0.11.0`) to `0.11.1` in `scripts/3_Game/DZOAdmin/Version.c` in the commit that changes mod code.
- Run only `make test-client` (stable) and `make test-client ARGS='--expansion'`; never `--exp` (no new DayZ release announced). One game at a time; check `dayz-client-headless.sh status` first, and never kill a game you did not start. test-client needs MemoryMax=16G here.
- Never reintroduce a delete of an occupied vehicle (DZG-3111).
- The mod side goes to bzed/dzo-admin first (its own PR), then dzo bumps the submodule; push and PRs only when the user asks.

## Review Focus

1. A vehicle without a collision box (`GetCollisionBox` returns false, e.g. a broken mod vehicle): placement must fall back to the old origin + 1 m, not to y = surface.
2. A flip of a vehicle that sits under a roof or a bridge: `TopY` returns the roof; the vehicle must not jump on top of the bridge. Flip keeps the vehicle's own height when that is above the surface (as today), and only lifts it when it is below.
3. A boat flipped near the shore (water depth < 1 m): `RestY` gives the water level; the boat must not be placed on the seabed.
4. Moving a helicopter with a player inside: the move cap and damage protection (`move_occupied_max`, `MOVE_PROTECT_MS`) still apply.
5. A flip on a slope: the vehicle settles at the slope of the ground, so the live checks use flat test spots and accept a tilt below 20°; they do not compare with the terrain normal.

---

### Task 1: Probe reports clearance and tilt of a vehicle

**Files:**
- Modify: `testmods/dzo-client-probe/src/DZOClientProbe/scripts/5_Mission/DZOClientProbe.c` (new trigger beside `parts`, `ground`)
- Modify: `scripts/test-client.sh` (helper next to `vjson`)

**Interfaces:**
- Produces: trigger file `$profile:dzo_probe/vehicles`; for every `Transport` in the world the probe prints one script-log line
  `DZO-PROBE vehicle <type> x=<x> z=<z> clearance=<m> tilt=<deg>` where `clearance` = world y of the collision box bottom minus `max(SurfaceY + water depth, SurfaceRoadY)` at x/z, and `tilt` = `max(|pitch|, |roll|)` of `GetOrientation()` in degrees, both `%.2f`. A vehicle whose `GetCollisionBox` fails prints `clearance=nan`.
- Produces: bash `vprobe <type> <x> <z>` in test-client: touches the trigger, waits for the line of that type within 5 m of x/z, and prints `clearance tilt` (two numbers) or nothing.

- [ ] **Step 1:** Add the trigger to the probe, the same `FileExist`/`DeleteFile` pattern as `parts`. The world bottom is `GetPosition()[1] + minMax[0][1]` for an upright vehicle; for the tilt use the model-to-world transform (`GetTransform`) on the 8 box corners and take the lowest y, so a tilted vehicle is measured right (look the method up first).
- [ ] **Step 2:** Add `vprobe` to test-client and a smoke check: spawn `OffroadHatchback` at 7600/7650, wait 10 s, `vprobe` → `clearance` between -0.3 and 0.5, `tilt` < 10. Verdict `probe: a spawned car stands on the ground`.
- [ ] **Step 3:** Run `make test-client ARGS=--no-client` → the probe verdict is green.
- [ ] **Step 4:** Commit `test-client: the probe reports clearance and tilt of the vehicles`.

### Task 2: Live checks that show the bugs (red)

**Files:**
- Modify: `scripts/test-client.sh`

**Interfaces:**
- Consumes: `vprobe` (Task 1).

- [ ] **Step 1: Truck flip on a road.** Spawn `Truck_01_Covered` on a road point (pick one on the asphalt road west of Chernogorsk; the check first asserts with the probe that `SurfaceRoadY > SurfaceY` there, so it is really on a road). Flip it. Sample `vprobe` at 10 s and 20 s. Verdicts: `truck: upright 10 s after a flip on a road` (tilt < 20) and `truck: still upright 20 s after the flip`.
- [ ] **Step 2: Helicopters (only with `--expansion`).** For each of `ExpansionGyrocopter ExpansionMh6 ExpansionUh1h ExpansionMerlin`: spawn on open flat ground near 7700/7700 (50 m apart), move it 100 m east, wait 10 s; verdict `<type>: above the ground after a move` (clearance ≥ -0.2) and `<type>: upright after a move` (tilt < 20); then flip it and check the same two after 10 s; then delete it.
- [ ] **Step 3: Boat with a client.** In `boat_checks`, call `vprobe` right before and 1 s and 5 s after the flip, and print the lines on failure, so the failing run shows whether the boat is deleted (no line), sunk (clearance far below) or thrown away (x/z changed).
- [ ] **Step 4:** Run `make test-client` and `make test-client ARGS=--expansion`. Expected: the truck, gyrocopter and boat verdicts FAIL, as reported. Record which helicopter verdicts fail. Do not commit a red script on its own; continue with Task 3.

### Task 3: Place by the collision box; flip at rest

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/World.c` (`FlipEntity`, `PlaceVehicle`, new helper near `TopY`)
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c` (`0.11.1`)

**Interfaces:**
- Produces: `static float BottomOffset(EntityAI e)` in `DZOAdminWorld`: `-minMax[0][1]` of `GetCollisionBox`, or `1.0` when it returns false. `static const float DROP_CLEARANCE = 0.3;`
- `PlaceVehicle(e, x, z)`: `y = restY + BottomOffset(e) + DROP_CLEARANCE` (restY as today: `RestY` for a boat, `TopY` otherwise).
- `FlipEntity(e)`: `surface = RestY` for a boat, `TopY` otherwise, at the vehicle's x/z; `y = Math.Max(pos[1], surface + BottomOffset(e) + DROP_CLEARANCE)`. Keep the yaw, set pitch and roll to 0, then zero the linear velocity (`GetPhysics().SetVelocity("0 0 0")` when there is physics, as `PlaceVehicle` does) and the angular velocity, `dBodyActive`, `SyncVehicle`.

- [ ] **Step 1:** Implement the two changes. Keep the comments of `PlaceVehicle` and `FlipEntity` true (they say "+1 m" today).
- [ ] **Step 2:** Build the PBO (`make -C servermods/dzo-admin` or the dayz-dev packing flow the repo uses) and boot a local server: no script errors in the RPT.
- [ ] **Step 3:** Run `make test-client ARGS=--expansion` and `make test-client`. Expected: truck and helicopter verdicts PASS; all other vehicle verdicts stay green.
- [ ] **Step 4:** Commit in dzo-admin: `mod: flip and move put a vehicle by its collision box, at rest (0.11.1)`. Commit in dzo: the test-client checks of Task 1–2 plus the submodule bump: `test-client: flip and move checks for trucks, helicopters and boats; dzo-admin 0.11.1`, saying in the message that `make test-client` (stable) passed.

### Task 4: The boat that vanishes after a flip (investigation)

The cause is not known. Use superpowers:systematic-debugging.

**Files:** decided by the cause; most likely `World.c` (`FlipEntity`, `SyncVehicle`) or `Boat.c`.

- [ ] **Step 1:** Run `make test-client` after Task 3 and read the probe lines of Task 2 Step 3. If the boat verdicts pass now (the new clearance and the zeroed velocity may be the fix), go to Step 4.
- [ ] **Step 2:** Otherwise, test one hypothesis at a time, each with a probe line or a server log line, in this order: (a) `Transport.Synchronize()` on a `BoatScript` while a client simulates it; (b) the boat is put into the water hull-first and the engine deletes it as fallen through the world; (c) the client's physics owner (the nearest client) and the server disagree after the teleport. Look up `BoatScript`, `Transport.Synchronize` and their callers with the API index before each change.
- [ ] **Step 3:** Fix the cause in the mod with the smallest change; the boat verdicts with a client must PASS.
- [ ] **Step 4:** Commit (dzo-admin, then the dzo submodule bump), with the cause in the commit message.

### Task 5: Docs and changelog

**Files:**
- Modify: the page that describes vehicle flip and move (`grep -rn "flip" docs/*.rst`), `debian/changelog` only if the package changes, the dzo-admin README/changelog.

- [ ] **Step 1:** Say what flip and move do now: the bottom of the vehicle is put 0.3 m above the highest surface (ground, water, road, roof), the vehicle is upright and at rest; helicopters are moved and flipped like cars. Simplified Technical English (`docs/development.rst`).
- [ ] **Step 2:** `make docs` and `make check` pass.
- [ ] **Step 3:** Commit `docs: flip and move put vehicles on the highest surface by their collision box`.
- [ ] **Step 4:** Update the memory note `dzo-todos` (remove the vehicle review once merged).
