<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Bicycles on the Web Map Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The bicycles of the DayZBicycle mod (Steam Workshop 2971190303) and of the mods built on it (ArmA Bikes, 2971993210) appear on the web map, in the vehicle list and in the API as their own kind, `bicycle`, not as motorbikes.

**Architecture:** The current DayZBicycle mod derives its `Bicycle_Base` from `MotorbikeScript` (its DayZ 1.30 update; older versions derived from `CarScript`), so dzo-admin already registers the bikes in its motorbike registry and reports them as kind `motorbike`. The hub reclassifies reports by class name today, but only those the mod sent as kind `car` (`internal/admin/hub.go` in `Sync`). The one code change widens that gate to `motorbike` too. Everything else already exists: the shipped class globs (`Old_Bike*`, `Lady_Bicycle*`, `MMTArma` in `internal/admin/vehiclekinds.go`), the `admin.vehicle_kinds` instance config, the `fa-bicycle` map glyph and the "Bicycle " name (`internal/web/static/map.js`), the web tests. No dzo-admin change; the game servers need no restart, only the dzo update that carries the hub.

**Tech Stack:** Go table tests, `scripts/test-client.sh` with the real DayZ server and the two workshop mods.

**Spec:** The request of 2026-12-12: "show 2971190303 (dayz bicycles mod) bicycles and those based on it (like 2971993210 - arma bikes) on the web map", with the ground truth below.

Ground truth, verified in the local workshop cache (`~/.local/share/Steam/steamapps/workshop/content/221100/`):

- `2971190303/Addons/Bicycle.pbo`, script `scripts/4_world/entities/vehicles/inherited/Bicycle_Base.c:1`: `class Bicycle_Base extends MotorbikeScript`. CfgVehicles (derapified `config.bin`): `class Old_Bike: Bicycle_Base { scope = 2; }`, the same for `Old_Bike_White`, `Old_Bike_Red`, `Old_Bike_Green`, `Old_Bike_Blue`, `Old_Bike_Pink`, `Lady_Bicycle`, `Lady_Bicycle_Purple`.
- `2971993210/Addons/ArmaBicycles.pbo`: `class Old_BikeArma : Bicycle_Base` and `class MMTArma : Bicycle_Base` (both `scope = 2`), so the mod needs `@DayZBicycle` loaded before it.
- Both mods ship their key as `Keys/Hunterz.bikey` (capital `Keys`).
- dzo-admin reports every `MotorbikeScript` as kind `motorbike` (`servermods/dzo-admin/src/DZOAdmin/scripts/4_World/DZOAdmin/Motorbike.c`), so the bicycles arrive as motorbikes; the shipped globs in `DefaultVehicleKinds()` cover every class of both mods.

## Global Constraints

- `make check` passes before the push (coverage >= 85%).
- No change to dzo-admin: the mod keeps reporting the bicycles as kind `motorbike`; only the hub reclassifies.
- The shipped globs stay as they are: `Old_Bike*`, `Lady_Bicycle*`, `MMTArma` cover all CE classes of both mods. Classes of other bicycle mods stay the instance config's job (`admin.vehicle_kinds`), as documented.
- Docs in Simplified Technical English (`docs/development.rst`).
- The web needs no change: `map.js` already has `bicycle: 'bicycle'` in `vehicleGlyphs` and `bicycle: 'Bicycle '` in `vehicleNames`; `web_test.go` already feeds a bicycle-kind vehicle.

## Review Focus

1. A vanilla motorbike must stay `motorbike`: no shipped glob matches `Motorbike_01_Blue`. Pinned in Task 1, Step 1 (case 13).
2. An instance's own `admin.vehicle_kinds` globs must also reclassify motorbike-kind reports. Pinned in Task 1, Step 1 (`TestSyncMarksMotorbikeKindsFromConfig`).
3. An old CarScript-based DayZBicycle version, reported as kind `car`, keeps its bicycle kind. Pinned in Task 1, Step 1 (cases 1-4 stay as they are).
4. The gate must not relabel boats or helicopters: a report of kind `boat` whose class matches a bicycle glob stays `boat`. Pinned in Task 1, Step 1 (case 14).
5. Live: with the real mods loaded, a spawned `Old_Bike`, `Old_BikeArma` and `MMTArma` are listed with kind `bicycle` while the vanilla `Motorbike_01_Blue` in the same run stays `motorbike`. Pinned in Task 2 (the `--bicycles` verdicts).

---

### Task 1: The hub classifies motorbike reports by class

**Files:**
- Modify: `internal/admin/hub.go:207-215` (the vehicle loop in `Sync`), `internal/admin/hub.go:114-115` (the `Kinds` field comment)
- Modify: `internal/admin/vehiclekinds.go:9-12` (the comment block; the globs and `VehicleKindOK` stay)
- Test: `internal/admin/hub_test.go:421-441` (`TestSyncMarksVehicleKindsByClass`), plus one new test in the same file

**Interfaces:**
- Consumes: `kindOf(kinds map[string][]string, t string) string` and `DefaultVehicleKinds()` as they are; `hub.Kinds` is filled from `vehicleKinds(inst)` in `internal/serve/serve.go:96-100` (unchanged).
- Produces: `Sync` turns a `Kind: "motorbike"` vehicle whose `Type` matches a kind's class list into that kind, exactly as it does for `Kind: "car"`. No signature changes.

- [ ] **Step 1: Change the test first**

In `TestSyncMarksVehicleKindsByClass`:

- Case 6 flips: `{ID: "6", Kind: "motorbike", Type: "Old_Bike"}` now wants `bicycle` (the DayZBicycle mod reports its bikes as motorbikes).
- Add `{ID: "13", Kind: "motorbike", Type: "Motorbike_01_Blue"}` wanting `motorbike` (no shipped glob matches it).
- Add `{ID: "14", Kind: "boat", Type: "Old_Bike_Red"}` wanting `boat` (the gate relabels only cars and motorbikes).
- Update the `want` map for IDs 6, 13 and 14 accordingly; cases 1-5 and 7-12 keep their kinds.

Add the config test (the `TandemBike` example is the one `internal/serve/serve_test.go:307` uses):

```go
func TestSyncMarksMotorbikeKindsFromConfig(t *testing.T) {
	h := NewHub("x")
	h.Kinds = DefaultVehicleKinds()
	h.Kinds["bicycle"] = append(h.Kinds["bicycle"], "Tandem*")
	h.Sync(SyncRequest{Has: []string{"vehicles"}, Vehicles: []Vehicle{
		{ID: "1", Kind: "motorbike", Type: "TandemBike"},
		{ID: "2", Kind: "motorbike", Type: "Motorbike_01_Blue"},
	}})
	got := map[string]string{}
	for _, v := range h.Vehicles() {
		got[v.ID] = v.Kind
	}
	assert.Equal(t, map[string]string{"1": "bicycle", "2": "motorbike"}, got)
}
```

Also update the comment above `TestSyncMarksVehicleKindsByClass`: bicycles and the helicopters of mods are cars **or motorbikes** to the game.

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/admin/ -run 'TestSyncMarksVehicleKindsByClass|TestSyncMarksMotorbikeKindsFromConfig' -v`
Expected: FAIL, case 6 is `motorbike` (wanted `bicycle`), and the new test's ID 1 is `motorbike`.

- [ ] **Step 3: Widen the gate in `internal/admin/hub.go`**

In the `req.Vehicles` branch of `Sync`:

```go
if h.vehicles[i].Kind == "car" || h.vehicles[i].Kind == "motorbike" {
```

The rest of the loop stays as it is. Update the two comments to match the new rule:

- `internal/admin/hub.go:114`: `Kinds` are the class-name globs of the cars and motorbikes that are bicycles or helicopters (see `DefaultVehicleKinds`).
- `internal/admin/vehiclekinds.go:9-12`: replace the paragraph's first sentences with the fact that the helicopters of DayZ Expansion and the Mosquito of Deer Isle derive from `CarScript` and the bicycles of the DayZBicycle mod from `MotorbikeScript` (since its 1.30 update; older versions were cars), so the mod reports them as kind `car` or `motorbike`, and the hub gives them the kind of the first list that has their class. Keep the rest (trailing `*`, `admin.vehicle_kinds`) as it is.

- [ ] **Step 4: Run the tests and the package**

Run: `go test ./internal/admin/ -v`
Expected: PASS, all of it (the kindOf alphabetical-order rule and `TestSyncVehicleKind` are untouched).

- [ ] **Step 5: Commit**

```bash
git add internal/admin/hub.go internal/admin/vehiclekinds.go internal/admin/hub_test.go
git commit -m "admin: the hub gives bicycles reported as motorbikes their own kind"
```

### Task 2: The live check with the real mods

> Note after implementation: the steps below say `-servermod=` and name two mods. That form crashed
> the server at world start. The committed check loads three mods as client mods instead:
> `-mod=@SurvivorAnims;@DayZBicycle;@ArmaBicycles` (the Survivor Animations mod 2918418331 must come
> first; dzo loads workshop mods as client mods, see `internal/resolve/resolve.go`). Do not copy the
> `-servermod=` form.

**Files:**
- Modify: `scripts/test-client.sh` (flag parsing around line 41-53, the usage and header comment, the `-servermod` argument in `start_server` at line 958, a mod-linking block after the Expansion one at line 975-990, the `--no-client` dispatch at line 1060-1065, a new `bicycle_tests` function next to `server_tests` at line 294)

**Interfaces:**
- Consumes: the harness as it is: `start_server`'s fixed `-servermod=@dzo-admin;@dzo-client-probe;@dzo-garage-probe`, the workshop linking pattern of the `--expansion` block (`ws=${WORKSHOP:-$HOME/.local/share/Steam/steamapps/workshop/content/221100}`), `server_tests()` (its motorbike checks and its `vl` helper pattern), `verdict`, `waitfor`, `dzo()`.
- Produces: `scripts/test-client.sh --bicycles`: a server-only run (like `--no-client`) that also loads the two workshop mods and checks their kinds.

- [ ] **Step 1: Add the `--bicycles` flag and load the mods**

- Flag parsing: `--bicycles` sets `bicycles=1` and `noclient=1` (the checks need no player; say so in the header comment and the usage line).
- After the Expansion linking block: when `bicycles` is 1, link `@DayZBicycle` (`$ws/2971190303`) and `@ArmaBicycles` (`$ws/2971993210`) into `$tree` and copy `Keys/*.bikey` (capital `Keys`, unlike Expansion's lowercase `keys`) into `$tree/keys/`. ArmA Bikes extends the other mod's `Bicycle_Base`, so `@DayZBicycle` loads first.
- `start_server`'s `-servermod` argument becomes `@dzo-admin;@dzo-client-probe;@dzo-garage-probe${bicycles:+;@DayZBicycle;@ArmaBicycles}`.
- In the `--no-client` dispatch, after `server_tests`: `[ "$bicycles" = 1 ] && bicycle_tests`.

- [ ] **Step 2: Write `bicycle_tests`**

Next to `server_tests`, the same style. The mission is the vanilla `dayzOffline.chernarusplus`, so the Central Economy spawns no bikes; spawn each class and check its kind:

```bash
bicycle_tests() {
	local api_kind='curl -s -H "Authorization: Bearer $(cat "$work/api.token")" http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -r'
	local n=0 c
	for c in Old_Bike Old_BikeArma MMTArma; do
		local s=0 x=$((7590 + n * 10))
		"$work/dzo" vehicle spawn t1 "$c" --x "$x" --z 7550 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
		waitfor 60 "eval $api_kind \"'[.[] | select(.type == \\\"$c\\\" and .kind == \\\"bicycle\\\")] | length'\" | grep -q 1" || s=1
		verdict "bicycle: $c listed with kind bicycle" $s
		n=$((n + 1))
	done
}
```

(The `eval`/quoting dance is ugly; if `waitfor` allows, prefer a helper like the existing `bikeat` in `server_tests` that takes the id and a jq path. Take the exact jq/waitfor spelling from the motorbike checks at `scripts/test-client.sh:300-320`.) The plain `server_tests` in the same run still proves the other side of Review Focus 5: the vanilla `Motorbike_01_Blue` it spawns stays kind `motorbike`.

- [ ] **Step 3: Run it**

Run: `scripts/test-client.sh --bicycles`
Expected: all verdicts pass: the three bicycle verdicts, and the motorbike verdicts of `server_tests` in the same run. Needs the Steam DayZ Server tool and the two mods in the workshop cache (they are, see the Spec). If the spawn says the class is unknown, check the `-servermod` order (`@DayZBicycle` before `@ArmaBicycles`) before anything else.

- [ ] **Step 4: Commit**

```bash
git add scripts/test-client.sh
git commit -m "test-client: --bicycles checks the kinds of the DayZBicycle mods live"
```

### Task 3: The docs say what the hub does

**Files:**
- Modify: `docs/admin-map.rst:54-59` (the kinds paragraph), `docs/admin-map.rst:135-137` (the `vehicle_kinds` reference entry), `docs/configuration.rst:798-800` (the `admin.vehicle_kinds` entry), `docs/development.rst` (a `--bicycles` paragraph next to `--bike-view` at line 333)

**Interfaces:**
- Consumes: the behaviour of Task 1 and the flag of Task 2.
- Produces: no interfaces.

- [ ] **Step 1: Update the three configuration and map pages**

- `docs/admin-map.rst:54-59`: replace "Bicycles and the helicopters of mods are cars to the game; dzo gives a car the kind whose class list has its class." with: the bicycles of the DayZBicycle mod are motorbikes to the game (their `Bicycle_Base` derives from `MotorbikeScript`; older versions of the mod were cars) and the helicopters of mods are cars; dzo gives a car or a motorbike the kind whose class list has its class. The `bicycle` sentence then names "the DayZBicycle mod and the mods built on it" (ArmA Bikes' `Old_BikeArma` and `MMTArma` are covered by the shipped `Old_Bike*` and `MMTArma`).
- `docs/admin-map.rst:135-137` and `docs/configuration.rst:798-800`: keep the wording, add one sentence: the classes are matched against the vehicles the mod reports as `car` or `motorbike`.
- `docs/development.rst`, after the `--bike-view` paragraph: `--bicycles` loads the DayZBicycle mod (2971190303) and ArmA Bikes (2971993210) on the server, without a client, and checks that their bicycles are listed with the kind `bicycle`: the mods report them as motorbikes and dzo gives them the kind by their class. It needs the two mods in the Steam workshop cache.

- [ ] **Step 2: Build the docs and check**

Run: `make -C docs html 2>&1 | tail -5` (or the repo's usual docs build, `grep -rn 'docs' Makefile`), then `make check`.
Expected: the docs build without new warnings, `make check` passes.

- [ ] **Step 3: Commit**

```bash
git add docs/admin-map.rst docs/configuration.rst docs/development.rst
git commit -m "docs: bicycles are motorbikes to the game, dzo gives them their kind"
```
