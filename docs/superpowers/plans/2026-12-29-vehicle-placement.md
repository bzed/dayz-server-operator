<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Vehicle Placement, Underground Recovery, and Overview Warning Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fix `dzo-admin` vehicle placement and flipping so wheeled vehicles (Deer Isle JMC ATV, bicycles, motorbikes, cars, trucks) keep safe wheel clearance on flat and sloped ground, **Flip upright** reliably rescues underground vehicles without lifting under-bridge vehicles onto roofs, and the web **Overview** warns about any vehicles currently under the map.

**Architecture:** In Go (`internal/admin`, `internal/web`), add `Underground Flag` to `admin.Vehicle` and render a warning banner + list (with crew count, bunker caveat, map link, and confirmed **Flip upright** button) at the top of the **Vehicles** fragment on the Overview page. In `servermods/dzo-admin`, clamp `DZOAdminWorld.BottomOffset` at `0.0` (matching `Keys.c`), use `TopY` in `FlipEntity` only when `IsUnderground(e)` (> `0.5 m` below `SurfaceY`) and `SurfaceRoadY3D(..., RoadSurfaceDetection.UNDER)` otherwise (and `RestY` for boats), set kickstand on unoccupied `MotorbikeScript` vehicles (adding delayed `PickUp()` only if live tests show `IsFallen()` stays set), and report `underground` on `DZOAdminVehicle`.

**Tech Stack:** Enforce Script (DayZ 1.30 stable), `dayzmake` (>= 2.0.0), Go (`internal/admin`, `internal/web`), `html/template` + htmx, bash (`scripts/test-client.sh`).

**Spec:** [docs/superpowers/specs/2026-12-29-vehicle-placement-design.md](../specs/2026-12-29-vehicle-placement-design.md)

## Global Constraints

- Load the `dayz-dev` skill before touching `servermods/dzo-admin` or `testmods/`; verify every Enforce Script class and method with `dayzmake api` (verified: `Object.GetCollisionBox(out vector minMax[2])`, `CGame.SurfaceRoadY3D(float x, float y, float z, RoadSurfaceDetection rsd)`, `RoadSurfaceDetection.UNDER`, `Motorbike.FallOver()`, `Motorbike.IsFallen()`, `Motorbike.PickUp()`, `Motorbike.GetKickstand()`, `Motorbike.SetKickstand(float)`, `Transport.HasCrew()`).
- Leave the map right-click menu (`internal/web/static/map.js`) and API endpoints untouched; single-vehicle underground recovery uses the existing **Flip upright** (`vehicle_flip`) action.
- Bump `DZOADMIN_VERSION` from `0.13.0` to `0.13.1` in `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c`.
- Never delete an occupied vehicle (DayZ DZG-3111).
- Branch `servermods/dzo-admin` from `origin/main` (`8a23b38`, currently detached HEAD) and branch the parent repo from `main` before committing. Keep one logical change per commit with its docs; pin the parent submodule to the merged mod commit after the mod PR is merged.
- Run `make test-client` (stable only; never `--exp` unless asked). One game/server at a time; check `dayz-client-headless.sh status` before client runs.
- Keep Go coverage >= 85%, pass `make check` and `make docs`, and update `debian/changelog` + `docs/` with their respective commits.

## Review Focus

1. **Wheeled vehicles on flat ground and on a slope (`Old_Bike`, `MMTArma`, `jmc_atv_Red`, `Motorbike_01_Red`):** `y - top` (origin height above `TopY`, printed as `top=` by the probe so tilted vehicles are measured accurately) must settle near ground (flat: calibrated around `-0.15` to `+0.35 m`, `tilt < 20°`; slope: `-0.25` to `+0.50 m`).
2. **Single vehicle sunk 3 m below ground (`dBodyActive(..., INACTIVE)`), confirmed underground (`y < ground - 2.0`) before flip, then recovered via `vehicle flip`:** `FlipEntity` lifts only that vehicle back to `TopY + BottomOffset(e) + DROP_CLEARANCE`, upright and above ground, without touching the connected player's car or other vehicles.
3. **Vehicle parked under a bridge or roof (even settled a few centimetres below terrain) flipped:** `FlipEntity` uses `TopY` only when `IsUnderground(e)` (> `0.5 m` below `SurfaceY`) and `SurfaceRoadY3D(x, Math.Max(pos[1], SurfaceY) + 0.5, z, RoadSurfaceDetection.UNDER)` otherwise, so it stays under the bridge/roof. *(Note: not separately probed live unless a bridge spot is added; verified by code inspection.)*
4. **Toppled `MotorbikeScript` (motorbike and bicycle) flipped while unoccupied:** probe reports `fallen=1` before flip and `fallen=0`, `tilt < 20°` after flip; occupied motorbike does not get its kickstand forced down.
5. **Underground warning on Overview:** in-world vehicles with `Underground: true` (excluding `Covered` and `Stored`) appear in the warning banner/list above the table (with crew count, bunker/cave caveat, and a confirmed **Flip upright** button only when `Can.Repair`, without reusing `id="vehicle-..."`), stay in the main table marked `(under ground)` (also gated on `not .Covered`), and an older mod omitting `underground` triggers no false warning.

---

### Task 1: Branch repos, add `Underground` in Go + Overview warning + docs

*(Done before Task 3's live run so the built `dzo` binary in `test-client.sh` decodes `.underground` from the mod.)*

**Files:**
- Modify: `internal/admin/proto.go`
- Modify: `internal/web/handlers.go`
- Modify: `internal/web/templates/fragments.html`
- Modify: `docs/web.rst`
- Modify: `docs/api.rst`
- Test: `internal/admin/hub_test.go`
- Test: `internal/web/vehicles_test.go`
- Test: `internal/web/e2e_vehicles_test.go`

**Interfaces:**
- Produces (`internal/admin/proto.go`): `Underground Flag \`json:"underground,omitempty"\`` on `admin.Vehicle`.
- Modifies (`internal/web/handlers.go`): `vehiclesView` gains `Underground []admin.Vehicle` and `Can can` (set via `canOn(r, inst)`). In `vehiclesFragment`, any non-`Stored`, non-`Covered` vehicle with `Underground == true` is appended to `v.Underground` (and stays in `v.Items`).
- Modifies (`internal/web/templates/fragments.html`, `{{define "vehicles"}}`):
  - When `.Underground` is non-empty, renders a `<div class="flash err">` warning block above the main table (do NOT put `id="vehicle-..."` on its list items, so `rows.js` still jumps to the main table row):
    - Heading: `<strong class="warn"><i class="fa fa-exclamation-triangle" aria-hidden="true"></i>{{len .Underground}} vehicle{{if gt (len .Underground) 1}}s are{{else}} is{{end}} under the map</strong>` + short caveat: `Vehicles in an underground bunker or cave are also listed here.`
    - List (`<ul>`) of each underground vehicle showing `Type`, `Kind`, crew count (`{{if .Occupants}} ({{len .Occupants}} inside){{end}}`), map link (`{{printf "%.0f / %.0f" .X .Z}}`), and (when `$.Can.Repair`) a `<button hx-post="/b/{{$.Backend}}/i/{{$.Instance}}/vehicles/{{.ID}}/flip" hx-target="#flash" hx-confirm="Lift this {{.Type}} to the surface? If it is parked in a bunker or cave, it will be moved above ground.">` **Flip upright** button.
  - In the main `.Items` table, appends `{{if and .Underground (not .Covered)}} <em class="warn">(under ground)</em>{{end}}` in the class cell.

- [ ] **Step 1: Create feature branches in both repos**

Run:
```bash
git -C servermods/dzo-admin checkout -b fix/vehicle-placement origin/main
git checkout -b fix/vehicle-placement main
```
Expected: both repos on clean `fix/vehicle-placement` branches.

- [ ] **Step 2: Write failing unit and browser e2e tests**

1. In `internal/admin/hub_test.go`: add `TestSyncUndergroundVehicle` verifying that `"underground": true` decodes `Vehicle.Underground == true` and an older payload omitting `"underground"` decodes `Vehicle.Underground == false`.
2. In `internal/web/vehicles_test.go`: add `TestVehiclesFragmentWarnsAboutUndergroundVehicles`:
   - Syncs one normal car, one `Underground: true, Occupants: []string{"76561198000000001"}` ATV, one `Underground: true, Covered: true` car, and one `Underground: true, Stored: true` car.
   - As `api.RoleOperator` (has `Repair`): asserts the warning block appears *before* the main table, mentions the bunker/cave caveat, lists only the in-world non-covered ATV with its map link, crew count (`1 inside`), `hx-post="/b/main/i/alpha/vehicles/<id>/flip"`, and `hx-confirm`, does not duplicate `id="vehicle-..."`, and marks `(under ground)` only on the ATV row in the main table.
   - As `api.RoleViewer` (no `Repair`): asserts the warning block lists the ATV without the `/flip` button.
   - When no vehicles are underground: asserts no warning block is rendered.
3. In `internal/web/e2e_vehicles_test.go`: add `TestE2EUndergroundVehicleWarningFlips` that syncs an underground vehicle, loads the overview, confirms the warning list renders, clicks its **Flip upright** button (accepting the confirm dialog), and asserts `e.commandsOf(admin.KindVehicleFlip) == 1`.

- [ ] **Step 3: Run tests to verify they fail**

Run: `go test ./internal/admin ./internal/web -run 'TestSyncUndergroundVehicle|TestVehiclesFragmentWarnsAboutUndergroundVehicles'`
Expected: FAIL (compile error: `Underground` field does not exist).

- [ ] **Step 4: Implement `Underground` in `proto.go`, `handlers.go`, `fragments.html`, and update `docs/web.rst` & `docs/api.rst`**

Implement the Go and template changes above. Document the `underground` JSON field in `docs/api.rst` and the underground-vehicles warning list (including the bunker/cave caveat and that a flipped vehicle clears on the next mod sync + 15 s overview poll) in `docs/web.rst` following ASD-STE100 style.

- [ ] **Step 5: Run Go unit, e2e, and docs checks, then commit**

Run:
```bash
go test -race ./internal/admin ./internal/web -run 'TestSyncUndergroundVehicle|TestVehiclesFragmentWarnsAboutUndergroundVehicles|TestE2EUndergroundVehicleWarningFlips'
make docs
```
Expected: PASS, zero Sphinx warnings.

```bash
git add internal/admin/proto.go internal/admin/hub_test.go internal/web/handlers.go internal/web/templates/fragments.html internal/web/vehicles_test.go internal/web/e2e_vehicles_test.go docs/web.rst docs/api.rst
git commit -m "web: warn about underground vehicles on the overview"
```

---

### Task 2: Extend probe triggers/output and record baseline against unpatched mod (red)

**Files:**
- Modify: `testmods/dzo-client-probe/src/DZOClientProbe/scripts/5_Mission/DZOClientProbe.c`
- Modify: `scripts/test-client.sh`
- Modify: `docs/development.rst`

**Interfaces:**
- Produces (probe):
  - `DZO-PROBE vehicle ...` extended with `top=<TopY>` (so `y - top` is accurate on slopes as well as flat ground) and `fallen=<0|1> kickstand=<f>` for `Motorbike` entities (`fallen=- kickstand=-` for non-motorbikes).
  - Trigger `$profile:dzo_probe/sink_vehicle` containing `<type> <x> <z>`: finds the nearest `Transport` of `<type>` within 15 m of `(x, z)` (skipping `BoatScript` and `HasCrew()`), moves it to `SurfaceY(x, z) - 3.0`, zeroes linear/angular velocity, sets `dBodyActive(t, ActiveState.INACTIVE)`, calls `t.Synchronize()`, and prints `DZO-PROBE sink <type> y=<y> ground=<g>`.
  - Trigger `$profile:dzo_probe/topple_vehicle` containing `<type> <x> <z>`: finds the nearest `Motorbike` of `<type>` within 15 m (skipping `HasCrew()`), calls `bike.FallOver()`, and prints `DZO-PROBE topple <type> fallen=<0|1>`.
- Produces (`scripts/test-client.sh`):
  - Reject `--bicycles` combined with `--deerisle` (exit 2) since `--bicycles` overwrites `-mod`.
  - Extended `vprobe` returning `clearance tilt x z boxy y ground top fallen`.
  - Shared helper `check_vehicle_placement <label> <type> <id> <to_x> <to_z> [slope]` (reusing `vstand` logic, no duplicate of `heli_checks`): moves vehicle to `(to_x, to_z)`, waits 10 s, checks `y - top` (flat: `-0.15` to `+0.35`, `tilt < 20`; slope: `-0.25` to `+0.50`); flips it, waits 10 s, checks again.
  - Shared helper `check_underground_flip <label> <type> <id> <x> <z>`: writes `<type> <x> <z>` to `$tree/profiles/dzo_probe/sink_vehicle`, waits for `DZO-PROBE sink <type>`, confirms via `vprobe` that `y < ground - 2.0`, waits via `waitfor` for `vjson` to report `(.underground // false) == true`, runs `dzo vehicle flip`, waits 10 s, asserts `y - top` and `tilt < 20`, and waits via `waitfor` for `(.underground // false) == false`.
  - Shared helper `check_toppled_bike_flip <label> <type> <id> <x> <z>`: writes `<type> <x> <z>` to `topple_vehicle`, waits for `fallen=1`, runs `dzo vehicle flip`, waits 10 s, asserts `fallen=0`, `y - top`, and `tilt < 20`.
  - Flat spots obtained via the probe's `flat` trigger (not hardcoded coordinates), plus a sloped hillside spot for `jmc_atv_Red` and `Old_Bike`.
  - Vanilla motorbike check uses a `dzo vehicle spawn`ed `Motorbike_01_Red` (lifetime raised to 86400 s so economy does not delete it).

- [ ] **Step 1: Update `DZOClientProbe.c`**

Add `top=` and `fallen=`/`kickstand=` to `DZOProbeVehicles()`, and add `DZOProbeSinkVehicle(string line)` and `DZOProbeToppleVehicle(string line)` triggered from `$profile:dzo_probe/sink_vehicle` and `$profile:dzo_probe/topple_vehicle`.

- [ ] **Step 2: Update `scripts/test-client.sh` and `docs/development.rst`**

1. Reject `--bicycles` + `--deerisle` next to the existing `--bicycles` conflict check.
2. Extend `vprobe` and add `check_vehicle_placement`, `check_underground_flip`, and `check_toppled_bike_flip` (factoring out shared assertions with `vstand`/`heli_checks`).
3. Wire them into `server_tests` (`Motorbike_01_Red`), `bicycle_tests` (`Old_Bike`, `MMTArma` on flat + `Old_Bike` on slope, toppled, and sunk), and `deerisle_atv_tests` (`jmc_atv_Red` on flat, slope, and sunk).
4. Document the new checks and flag rule in `scripts/test-client.sh` header and `docs/development.rst`.

- [ ] **Step 3: Record baseline against unpatched mod (STOP RULE)**

Run (one at a time):
```bash
make test-client ARGS='--bicycles'
make test-client ARGS='--deerisle --no-client'
```
Record the exact `boxy`, `y`, `ground`, `top`, `y - top`, `tilt`, and `fallen` values for `Motorbike_01_Red`, `Old_Bike`, `MMTArma`, and `jmc_atv_Red` on flat ground, on a slope, when toppled, and when sunk.
**Stop rule:** If *none* of the flat or slope placement checks fail or show wheels sinking before the fix, stop and investigate (e.g. run `--bike-view` to compare client view or inspect Deer Isle ATV config/suspension) before proceeding to Task 3.

---

### Task 3: Fix `BottomOffset`, `FlipEntity`, motorbike handling, and `underground` reporting in `dzo-admin`

**Files:**
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c`
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/World.c`
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Motorbike.c`
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Boat.c`
- Modify: `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c`
- Modify: `servermods/dzo-admin/README.md`

**Interfaces:**
- Modifies `DZOAdminVehicle` (`Proto.c`): adds `bool underground;`
- Produces `static const float DZOAdminWorld.UNDERGROUND_MARGIN = 0.5;` and `static bool DZOAdminWorld.IsUnderground(EntityAI e)` — returns `pos[1] < GetGame().SurfaceY(pos[0], pos[2]) - UNDERGROUND_MARGIN`.
- Modifies `DZOAdminWorld.BottomOffset(EntityAI e)`: returns `Math.Max(0.0, -minMax[0][1])` when `e && e.GetCollisionBox(minMax)`, else `1.0`.
- Modifies `DZOAdminWorld.FlipEntity(EntityAI e)`:
  - For boats: `pos[1] = Math.Max(pos[1], RestY(pos[0], pos[2])) + 1.0;` (lifts an underground boat at sea to the water surface).
  - For non-boats: if `IsUnderground(e)`, `surface = TopY(pos[0], pos[2])`; else `surface = Math.Max(RestY(pos[0], pos[2]), GetGame().SurfaceRoadY3D(pos[0], Math.Max(pos[1], GetGame().SurfaceY(pos[0], pos[2])) + 0.5, pos[2], RoadSurfaceDetection.UNDER))`.
  - Sets `pos[1] = Math.Max(pos[1], surface + BottomOffset(e) + DROP_CLEARANCE)`.
- Produces `protected static void DZOAdminWorld.StandBike(EntityAI e)`: if `Motorbike.Cast(e)` is non-null and `!bike.HasCrew()`, calls `bike.SetKickstand(1.0)`. (Only add a delayed `CallLater` calling `bike.PickUp()` if `bike.IsFallen()` after settling **if** Task 2 Step 3 showed `SetOrientation` + zeroed velocities leaves `IsFallen() == true`.)
- Fixes stale comments on `PlaceVehicle` (remove wrong garage reference) and `BottomOffset`.

- [ ] **Step 1: Implement changes in `dzo-admin`**

1. In `Proto.c`: add `bool underground;` to `DZOAdminVehicle`.
2. In `World.c`: clamp `BottomOffset`, update `FlipEntity` (both boat `RestY` and non-boat `IsUnderground` / `SurfaceRoadY3D`), add `StandBike(e)` and call it in `FlipEntity` and `PlaceVehicle` before `SyncVehicle(e)`, remove stale garage comment on `PlaceVehicle`, add `UNDERGROUND_MARGIN` + `IsUnderground(e)`, and set `v.underground = IsUnderground(c);` in `CollectVehicles`.
3. In `Motorbike.c` and `Boat.c`: set `v.underground = DZOAdminWorld.IsUnderground(b);` in `Collect`.
4. Bump `DZOADMIN_VERSION` to `"0.13.1"` in `Version.c` and document 0.13.1 in `servermods/dzo-admin/README.md`.

- [ ] **Step 2: Run live verification for bicycles, Deer Isle ATV, boats, and vanilla/Expansion regressions**

Run (one at a time, checking `dayz-client-headless.sh status` before client runs):
```bash
make test-client ARGS='--bicycles'
make test-client ARGS='--deerisle --no-client'
make test-client ARGS='--expansion --no-client'
make test-client
```
Expected:
- All new flat, slope, toppled-bike, and underground-flip verdicts PASS, with no `SCRIPT (E)` errors.
- `boat_checks` (`Boat_01_Orange` with a client in `make test-client`, and `ExpansionZodiacBoat_Orange` in `--expansion --no-client`): explicitly verify and report whether the `RestY` fix in `FlipEntity` fixes the boat flip/float checks cleanly (and if `Boat_01_Orange` still vanishes after flip with a client, capture the `DZO-PROBE vehicle` lines before and after flip to see why).
- `Truck_01_Covered` road flip, cars, and Expansion helicopters show no regression compared to the baseline.

- [ ] **Step 3: Commit mod in `servermods/dzo-admin` and live tests in parent repo**

```bash
git -C servermods/dzo-admin add src/DZOAdmin/scripts/3_Game/DZOAdmin/Proto.c src/DZOAdmin/scripts/4_World/DZOAdmin/World.c src/DZOAdmin/scripts/4_World/DZOAdmin/Motorbike.c src/DZOAdmin/scripts/4_World/DZOAdmin/Boat.c src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c README.md
git -C servermods/dzo-admin commit -m "mod: clamp vehicle bottom offset, stand motorbikes, report underground (0.13.1)"

git add testmods/dzo-client-probe/src/DZOClientProbe/scripts/5_Mission/DZOClientProbe.c scripts/test-client.sh docs/development.rst
git commit -m "test-client: placement, slope, toppled-bike and underground-flip checks"
```

---

### Task 4: Final docs, full `make check`, and submodule pin

**Files:**
- Modify: `docs/admin-map.rst`
- Modify: `docs/cli.rst`
- Modify: `debian/changelog`
- Update: `servermods/dzo-admin` (submodule pointer after mod merge)

- [ ] **Step 1: Update `docs/admin-map.rst`, `docs/cli.rst`, and `debian/changelog`**

Follow ASD-STE100 style:
- `docs/admin-map.rst`, `docs/cli.rst`: update vehicle placement and `flip` behavior (clamped bottom offset, underground recovery via flip, under-bridge/roof preservation, note that vehicles in genuine underground map bunkers are lifted to terrain if flipped).
- `debian/changelog`: add an entry for the placement fix, overview underground warning, and `dzo-admin` 0.13.1.

- [ ] **Step 2: Run full verification suite**

Run:
```bash
make fmt && golangci-lint fmt
make docs
make check
```
Expected: `make docs` passes with zero warnings; `make check` passes (`fmt-check`, `vet`, `lint`, `reuse`, `licenses`, `vulncheck`, `test-race`, `fuzz`, `e2e`, `coverage-check` >= 85%).

- [ ] **Step 3: Merge `dzo-admin` (when ready to push/PR) and pin submodule in parent repo**

Once the `servermods/dzo-admin` PR is merged to `origin/main` (only push/PR when the user asks):
```bash
git -C servermods/dzo-admin fetch origin && git -C servermods/dzo-admin checkout origin/main
git add servermods/dzo-admin docs/admin-map.rst docs/cli.rst debian/changelog
git commit -m "mod: bump dzo-admin to 0.13.1 (vehicle placement and underground reporting)"
```
(Note in the commit message that `make test-client` (stable), `--bicycles`, `--deerisle --no-client`, `--expansion --no-client`, `make check`, and `make docs` passed.)
