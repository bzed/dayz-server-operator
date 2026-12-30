<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Vehicle Placement, Underground Recovery, and Overview Warning Design

## Intent

1. Fix vehicle placement (`vehicle_move`, `spawn_vehicle`, `vehicle_flip`) in `dzo-admin` so wheeled vehicles—specifically Deer Isle's `JMC_ATV` (`jmc_atv_*`), bicycles (`DayZ-Bicycle` / `ArmA Bikes`), and motorbikes—stop ending up in or below the ground.
2. Ensure single-vehicle recovery from below the ground works reliably via the existing **Flip upright** action (`vehicle_flip`) on the map's vehicle right-click menu (no new map menu item or API endpoint).
3. Surface any vehicles currently under the map in a warning list at the top of the **Vehicles** section on the web **Overview** page so admins can spot and recover them immediately.

## Background & Root Cause

In `servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/World.c`:

- `BottomOffset(EntityAI e)` returns `-minMax[0][1]` from `e.GetCollisionBox(minMax)` (or `1.0` if `GetCollisionBox` returns false).
- `PlaceVehicle(e, x, z)` sets `y = TopY(x, z) + BottomOffset(e) + DROP_CLEARANCE` (`DROP_CLEARANCE = 0.3`).
- `FlipEntity(e)` sets `y = Math.Max(pos[1], TopY(pos[0], pos[2]) + BottomOffset(e) + DROP_CLEARANCE)`.

Inspection with `dayzmake model info` shows that wheeled vehicles have their model origin (`y = 0`) near the ground/wheel contact plane, while the chassis collision box starts *above* `y = 0` (wheels are attachment proxies hanging below the chassis):

| Class | Mod / Base | `box.min.y` | `collision_box.min.y` | Current `TopY` margin (`0.3 - coll_min_y`) |
|---|---|---|---|---|
| `jmc_atv_Red` | DeerIsle `1750506510` (`OffroadHatchback > CarScript`) | `+0.30 m` | `+0.18 m` | `+0.12 m` |
| `Old_Bike` | DayZ-Bicycle `2971190303` (`Bicycle_Base > MotorbikeScript`) | `+0.22 m` | `+0.29 m` | `+0.01 m` |
| `MMTArma` | Arma Bicycles `2971993210` (`Bicycle_Base > MotorbikeScript`) | `+0.16 m` | `+0.24 m` | `+0.06 m` |
| `Motorbike_01_Blue` | Vanilla (`MotorbikeScript`) | `-0.01 m` | `+0.17 m` | `+0.13 m` |
| `ATV_RUS` | RUSForma (`CarScript`) | `+0.26 m` | `+0.33 m` | `-0.03 m` |
| `OffroadHatchback` | Vanilla (`CarScript`) | `+0.15 m` | `+0.20 m` | `+0.10 m` |
| `CivilianSedan` | Vanilla (`CarScript`) | `+0.21 m` | `+0.27 m` | `+0.03 m` |
| `Truck_01_Covered` | Vanilla (`CarScript`) | `+0.22 m` | `+0.21 m` | `+0.09 m` |

Because `BottomOffset` does not clamp at `0` (unlike `Keys.c:114`, which already clamps `entityOffset > 0` to `0`), positive `minMax[0][1]` subtracts from `DROP_CLEARANCE = 0.3`, leaving too little wheel clearance:
- On `jmc_atv_Red`, wheel axis is at `0.40 m`, `radius = 0.399` (`0.449` in `radiusByDamage`), `travelMaxDown = 0.08`, so wheels reach ~`0.08–0.13 m` below origin—leaving ~`0–4 cm` of margin on flat ground and intersecting terrain on any slope (where `PlaceVehicle` samples one point and zeroes pitch/roll).
- On `Old_Bike`, `0.3 - 0.29 = +0.01 m` leaves virtually no wheel clearance.

Additionally:
- `FlipEntity` uses `TopY` (which calls `SurfaceRoadY`, returning the *highest* roadway/roof), so a vehicle under a bridge or roof would be lifted onto it rather than staying under it. Using `TopY` only when `IsUnderground(e)` is true (more than `0.5 m` below `SurfaceY`) and `Math.Max(RestY, SurfaceRoadY3D(x, Math.Max(pos[1], SurfaceY) + 0.5, z, RoadSurfaceDetection.UNDER))` otherwise preserves under-bridge/roof height (even if a vehicle settled a few centimetres below terrain) while rescuing truly underground vehicles with the same `0.5 m` threshold as the Overview warning. For boats, using `RestY` instead of `SurfaceY` ensures an underground boat at sea is lifted to the water surface rather than underwater.
- `MotorbikeScript` (used by vanilla motorbikes and both bicycle mods; `JMC_ATV_BASE` in `1750506510` is still `CarScript`, though any future ATV using `MotorbikeScript` is automatically handled by `DZOAdminBikes`) has native `IsFallen()` / `PickUp()` / `SetKickstand()`. Calling `PickUp()` blindly right after `SetOrientation` is risky for light bicycles (DayZ-Bicycle documents that native `PickUp` can leave it spinning against terrain). Instead, level the bike, zero velocities, set kickstand when unoccupied (`!HasCrew()`), and only add a delayed `PickUp()` if live testing shows `IsFallen()` remains true.

## Goals

- Clamp `BottomOffset(EntityAI e)` at `0.0` (`Math.Max(0.0, -minMax[0][1])`, keeping `1.0` fallback when `GetCollisionBox` returns false) so wheeled vehicles get full `DROP_CLEARANCE` (`0.3 m`) above `TopY` while models with negative `minMax[0][1]` keep their lift.
- Fix `FlipEntity` surface detection: lift underground vehicles (`IsUnderground(e)`, > `0.5 m` below `SurfaceY`) to `TopY`, keep above-terrain/slightly-sunk vehicles under roofs/bridges via `SurfaceRoadY3D(..., RoadSurfaceDetection.UNDER)`, and lift boats relative to `RestY`.
- Handle unoccupied `MotorbikeScript` upright state cleanly on flip/place (verified live on a toppled bike).
- Report `underground` (`bool` in `DZOAdminVehicle` / `admin.Flag` in Go) when an in-world vehicle sits more than `0.5 m` below `GetGame().SurfaceY(x, z)` (terrain height, not `SurfaceRoadY`, so vehicles under roofs/bridges are not flagged).
- Show a warning banner and list of underground vehicles at the top of the **Vehicles** section on the web **Overview** page (with class, kind, crew count, map link, bunker/cave caveat, and a confirmed **Flip upright** button for users with repair permission), and mark non-covered underground vehicles `<em>(under ground)</em>` in the main vehicle table.
- Prove placement, slope placement, underground recovery, and fallen-bike recovery live in `scripts/test-client.sh` (without regressing cars, `Truck_01_Covered` road flip, boats, or Expansion helicopters).

## Non-Goals

- No new map right-click menu item or new API endpoint (single-vehicle underground recovery uses existing **Flip upright** / `vehicle_flip`).
- No bulk "rescue all" action.
- No changes to boat placement (`RestY + 1.0`) or Expansion garage retrieval (`Garage.c`'s `PlaceStanding`).
- No per-class hardcoded offset tables.

## Constraints

- DayZ 1.30 stable (`dayz-dev` skill: verify every Enforce Script API with `dayzmake api`).
- Backward compatibility: an older `dzo-admin` mod omits `underground` → `false` in Go (`admin.Flag`).
- Never delete an occupied vehicle (DayZ DZG-3111).
- Bump `DZOADMIN_VERSION` (`0.13.0` → `0.13.1`) in `servermods/dzo-admin/src/DZOAdmin/scripts/3_Game/DZOAdmin/Version.c`.
- Document behavior changes in `servermods/dzo-admin/README.md`, `docs/cli.rst`, `docs/api.rst`, `docs/admin-map.rst`, `docs/web.rst`, `docs/development.rst`, and `debian/changelog`; `make docs` and `make check` must pass (coverage >= 85%).
- Branch `servermods/dzo-admin` from `origin/main` and the parent repo from `main` before committing.

## Approaches Considered

1. **Approach 1 — Clamp `BottomOffset` at `0` + `SurfaceRoadY3D` in `FlipEntity` + conservative `Motorbike` kickstand handling + `underground` flag for Overview warning (Chosen):**
   - Minimal, matches `Keys.c`'s existing clamp, fixes both flat and sloped placement, avoids risky immediate `PickUp()` on light bicycles, and cleanly reports terrain-relative `underground` from the mod to the web Overview.
2. **Approach 2 — Combine `GetCollisionBox` and `ClippingInfo`:**
   - Takes the lower `min.y` of both collision and visual boxes. Unnecessary for any tested vehicle (max visual overshoot below `y = 0` is 1.4 cm on `Motorbike_01_Blue`) and `ClippingInfo` can include non-colliding parts.
3. **Dropped — Per-kind fixed drop heights (e.g. `1.0 m`):**
   - Reintroduces heavy-truck bounce/flip-over and breaks models with elevated origins.

## Decisions

- **Approach 1** approved by the user.
- **Map right-click menu:** untouched; single-vehicle underground recovery uses **Flip upright**.
- **Web Overview:** add a warning list of underground vehicles at the top of the Vehicles section (and an `(under ground)` badge in the main table), powered by a new `underground` boolean reported by `dzo-admin`.

## Left to the Builder

- Calibrating the exact `origin_above` (`y - TopY`) pass range in `scripts/test-client.sh` from the baseline probe run.
- Deciding whether a delayed `PickUp()` fallback is needed on `MotorbikeScript` based on the live toppled-bike probe measurement (`fallen=0|1`).
- Documenting in `docs/` that vehicles in genuine underground map bunkers will be flagged and lifted to the terrain surface if flipped.
