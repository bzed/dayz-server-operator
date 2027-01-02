#!/bin/bash
# SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd(at)bzed.de>
# SPDX-License-Identifier: AGPL-3.0-or-later
#
# Tests the dzo-admin actions that need a connected player, with a real DayZ client: a local server
# with dzo-admin (and the probe servermod testmods/dzo-client-probe), a real `dzo serve`, and the
# DayZ client started headless (the dayz-dev skill's scripts). Checks, through `dzo player|vehicle`:
#   players state, message (three styles, notification fields, expansion refused), teleport, refusal while in a vehicle,
#   spawn_item into the inventory, the hands and the ground (with a class watch rule on the item), an unknown class, the
#   crew of a vehicle, the refusal to delete a vehicle a player sits in (DayZ 1.30 crashes the server after such a delete;
#   https://report.bistudio.com/issues/DZG-3111, to be fixed in DayZ), and the bases list: the flag kit the client's player
#   built is listed with them as its builder, with their build as the last work on it, and the bases section of the instance
#   page names them as the builder of that flag.
# Needs, on a machine that does not run dzo instances: the Steam DayZ Server tool (stable 223350, or
# --exp 1042420), the DayZ client of the same build, a running logged-in Steam, sway, and the dayz-dev
# skill's scripts (DAYZ_DEV_SCRIPTS, default ~/.claude/skills/dayz-dev/scripts). One game at a time.
# --no-client runs only the checks that need no player (motorbike, event scan, territory flags and their raise, the
# build of a flag part with the flag's oid, the repair of a rebuilt house part with the house's oid) and starts no
# game, so it can run while a DayZ client is open. With --expansion it also loads Expansion and checks an Expansion
# territory (made by the probe on the server, no client needed).
# --deerisle loads the Deer Isle workshop mod (1750506510) and checks its airdrop on the map, through the marker
# API of dzo serve: the probe starts a real airdrop of the mod (the flare at the drop position, then the plane, then
# the crate) without waiting its timer, and dzo must show all three. The mod is loaded on the standard test
# mission (its own mission files are not on this machine), which is enough for the airdrop. --deerisle
# --expansion runs both airdrop checks in one run.
# --bicycles loads the Survivor Animations, DayZBicycle and ArmA Bikes workshop mods on the server, without
# a client, and checks that their bicycles are listed with kind bicycle (it also runs the checks of
# --no-client, so the vanilla motorbike stays one). Their bikes get the vehicle placement checks too: on flat
# ground, on a slope, toppled and sunk. --bicycles cannot be combined with --deerisle (both set -mod).
# The vehicle placement checks (every run, and every kind of wheeled vehicle a run loads): a vehicle moved to a
# spot the probe found must stand there with its origin (probe y) near the surface (probe top, the highest one),
# before and after a flip; a vehicle the probe sinks 3 m below the ground must come back out of it upright with
# a flip, and one the probe topples must come back up (fallen=0, upright) with a flip.
# --bans runs the server with BattlEye and captures how its bans.txt behaves (ban spike V1).
# --expansion runs the server and the client with DayZ Expansion (CF, Dabs Framework, Expansion Licensed and Bundle
# from the Steam workshop) and checks the Expansion notification types of dzo-admin, with a screenshot of each in
# $DZO_SHOTS_DIR (default: the work directory, kept); it stops after those checks (the player is still choosing a
# spawn point). It also runs the Expansion virtual garage checks of server_tests (the probe testmods/dzo-garage-probe
# makes the stored vehicles of a garage JSON this run writes into the mission storage). After the notification checks it
# runs affiliation_tests: the Expansion groups, AI factions and territory owner of the client player (the probe makes
# two groups and a territory), and last, with the client stopped, the check that dzo remembers the last faction.
# --expansion --no-client also runs keys_tests (in server_tests, after the garage checks): the Expansion vehicle
# locks, keys and covers (the probe makes a locked car with a paired key and a covered vehicle). The hello lists
# vehicle_keys, the car is listed locked and keyed, unlock opens it (a second unlock is refused), unregister-key
# takes the key off, and uncover brings the covered vehicle back under a new id.
# --bike-view loads the probe testmods/dzo-client-view on the client and checks, through its DZO-VIEW lines in the
# client's own script log, that a client sees a moved vehicle at the new place and on the ground: the server's
# vehicle list only says where the server has it.
# --old-mod runs the dzo-admin that main pins (before the message ways) with this dzo, as on a host whose
# instances were not restarted yet, and checks that the notification the restart countdown sends still arrives.
# --restart stops the server at the end of the client run (so that the game writes its mission storage), starts it
# again and checks that the flag the player built is back in the game, listed once in the bases list with the same
# builder. It needs the client run: only the real player makes a record (see the bases checks).
# Usage: scripts/test-client.sh [--exp] [--keep] [--no-client] [--deerisle] [--bicycles] [--bans] [--expansion] [--bike-view] [--old-mod] [--restart]
set -euo pipefail
cd "$(dirname "$0")/.."
dev=${DAYZ_DEV_SCRIPTS:-$HOME/.claude/skills/dayz-dev/scripts}
exp=() keep=0 noclient=0 deerisle=0 bicycles=0 bans=0 expansion=0 bikeview=0 oldmod=0 restart=0 product=stable
for a in "$@"; do
	case $a in
	--exp) exp=(-e) product=experimental ;;
	--keep) keep=1 ;;
	--no-client) noclient=1 ;;
	--deerisle) deerisle=1 ;;
	--bicycles) bicycles=1 noclient=1 ;;
	--bans) bans=1 ;;
	--expansion) expansion=1 ;;
	--bike-view) bikeview=1 ;;
	--old-mod) oldmod=1 ;;
	--restart) restart=1 ;;
	*) echo "usage: $0 [--exp] [--keep] [--no-client] [--deerisle] [--bicycles] [--bans] [--expansion] [--bike-view] [--old-mod] [--restart]" >&2; exit 2 ;;
	esac
done
# --restart reads the record of the flag the connected player built, and it runs at the end of the plain client
# run: a stage that leaves earlier (--no-client, --bans, --expansion, --old-mod) would skip it without a word.
if [ "$restart" = 1 ] && { [ "$noclient" = 1 ] || [ "$bans" = 1 ] || [ "$expansion" = 1 ] || [ "$oldmod" = 1 ]; }; then
	echo "--restart needs the plain client run (the record needs the real player, and the checks come last)" >&2
	exit 2
fi
# --bicycles loads its own -mod list: with --expansion the Expansion mods would be dropped, --bans leaves
# before its checks, --bike-view links a client probe that no client loads (no client starts), and --deerisle
# would lose the Deer Isle mods the same way. -mod takes one list, so the two cannot share a run.
if [ "$bicycles" = 1 ] && { [ "$bans" = 1 ] || [ "$expansion" = 1 ] || [ "$bikeview" = 1 ] || [ "$deerisle" = 1 ]; }; then
	echo "--bicycles cannot run with --bans, --expansion, --bike-view or --deerisle" >&2
	exit 2
fi
[ -x "$dev/dayz-client-headless.sh" ] || { echo "dayz-dev scripts not found in $dev (DAYZ_DEV_SCRIPTS)" >&2; exit 2; }
[ "$noclient" = 1 ] || "$dev/dayz-client-headless.sh" status >&2 || { echo "a DayZ client is running; one game at a time" >&2; exit 2; }

work=$(mktemp -d /var/tmp/dzcl.XXXXXX) # not /tmp: it can be a tmpfs, and the logs and builds would take up RAM
tree=$work/tree
pids=()
cleanup() {
	"$dev/dayz-client-headless.sh" "${exp[@]}" stop "$work/client" >/dev/null 2>&1 || true
	if [ "$bikeview" = 1 ]; then rm -f "${sroot:-$HOME/.steam/debian-installation}/steamapps/common/DayZ/@dzo-client-view" "${sroot:-$HOME/.steam/debian-installation}/steamapps/common/DayZ Exp/@dzo-client-view"; fi
	for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done
	sleep 5
	for p in "${pids[@]}"; do kill -9 "$p" 2>/dev/null || true; done
	if [ "$keep" = 1 ]; then echo "kept $work"; else rm -rf "$work"; fi
}
trap cleanup EXIT INT TERM

fail=0 pass=0
ok() { echo "PASS $1"; pass=$((pass + 1)); }
bad() { echo "FAIL $1"; fail=$((fail + 1)); }
# verdict <name> <status>: PASS when the status is 0.
verdict() { if [ "$2" = 0 ]; then ok "$1"; else bad "$1"; fi; }
waitfor() { timeout "$1" bash -c "until $2; do sleep 3; done"; }
# compile_errors <log> <deerisle 0|1>: the SCRIPT (E) blocks of a run, one per line group; empty when the scripts
# compiled. BunkerBroadcast is vanilla noise (the experimental server logs it without any mod). With the Deer Isle
# mod, the blocks whose stack names DeerIsle_FinderOuter are left out and every other block stays an error.
compile_errors() {
	awk -v deerisle="$2" '
		function flush() { if (blk != "" && !(deerisle == 1 && blk ~ /DeerIsle_FinderOuter/)) print blk; blk = "" }
		/^[0-9:.]+ +SCRIPT/ { flush(); if ($0 ~ /\(E\)/ && $0 !~ /BunkerBroadcast/) blk = $0; next }
		blk != "" { blk = blk "\n" $0 }
		END { flush() }
	' "$1"
}
# mk: the markers of the map, as dzo serve sends them.
mk() { curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/map/markers"; }
# mkl <layer>: the markers of a layer, one compact JSON object per line (props and points hold braces, which grep -o cannot span).
mkl() { mk | python3 -I -c 'import json,sys;[print(json.dumps(m,separators=(",",":"),ensure_ascii=False)) for m in json.load(sys.stdin) if m.get("layer")==sys.argv[1]]' "$1" || true; }

# web_tests: the browser (internal/web/live_test.go, chromedp) against this real server and dzo serve. It
# needs Chrome/Chromium and the JavaScript assets of docs/development.rst (DZO_E2E_CHROME, DZO_E2E_ASSETS).
web_tests() {
	local player=dzotester s=0
	[ "$noclient" = 1 ] && player=
	DZO_LIVE_API="http://127.0.0.1:$api" DZO_LIVE_TOKEN_FILE="$work/web.token" DZO_LIVE_DB="$work/data/db/dzo.sqlite" DZO_LIVE_INSTANCE=t1 DZO_LIVE_PLAYER="$player" \
		go test -tags 'e2e live' -count=1 -run '^TestLive' ./internal/web/ >"$work/web.log" 2>&1 || s=$?
	[ "$s" = 0 ] || cat "$work/web.log" >&2
	verdict "web UI against the real server" $s
}

# garage_tests: the Expansion virtual garage (needs --expansion; the run wrote a garage JSON into the
# mission storage and the probe testmods/dzo-garage-probe made the stored vehicles at mission start).
# What the actions must do: a retrieved vehicle stands on the ground at its new place, and a moved
# spawn point is at the ground - the garage restores a vehicle exactly at the height its entry keeps,
# without snapping it to the surface, so a metre above the ground there comes back a metre in the air.
# vat <class> <x>: the y of the world vehicle of that class within 5 m of x ("" when there is none).
garage_tests() {
	local guid=eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU=
	local done=$tree/profiles/dzo_garage_probe/done
	local surface ref refy y s
	vat() { vjson | jq -r --arg t "$1" --argjson x "$2" '[.[] | select(.type == $t and .stored != true and ((.x - $x) | fabs) < 5)][0].y // ""'; }
	export work api # the waitfor subshells run the exported functions, which need both
	export -f vjson vat bikeat
	s=0
	waitfor 120 "[ -f '$done' ]" || s=1
	verdict "garage: the probe made the stored vehicles" $s
	[ -s "$done" ] || { unset -f vjson vat; return 0; }
	s=0
	vl | grep -q "^g1\\.2\\.3\\.4 .*stored in the garage by $guid" || s=1
	vl | grep -q "^g5\\.6\\.7\\.8 .*stored in the garage by $guid" || s=1
	verdict "garage: the stored vehicles are listed with their owner" $s
	# The spawn point moves to the sedan's own stored place, where the probe measured the height of
	# the ground (surface), so the entry's y can be compared with it exactly.
	surface=$(sed -n 's/^DZO-GARAGEPROBE CivilianSedan [0-9a-f]* saved .* surface=\([0-9.]*\) .*/\1/p' "$done" | tail -1)
	# The height a car of the same class stands at near there: a spawned reference, for the retrieved
	# cars (their origin settles a model zero point above the ground, which the tolerance absorbs).
	s=0
	dzo vehicle spawn t1 CivilianSedan --x 7615 --z 7500 | grep -q ok || s=1
	ref=
	for _ in $(seq 20); do
		ref=$(vjson | jq -r '[.[] | select(.type == "CivilianSedan" and .stored != true and (.x - 7615 | fabs) < 5)][0].id // empty')
		[ -n "$ref" ] && break
		sleep 3
	done
	[ -n "$ref" ] || s=1
	verdict "garage: a reference car stands near the targets" $s
	if [ -n "$ref" ]; then
		sleep 20 # let it settle on the ground
		refy=$(bikeat "$ref" .y)
	fi
	echo "garage: the ground at the spawnmove target is $surface, the reference car stands at $refy" >&2
	# Retrieve: the stored car comes back into the world at the target, on the ground and whole.
	s=0
	curl -sf -X POST -H "Authorization: Bearer $(cat "$work/api.token")" -d '{"x":7605,"z":7500}' "http://127.0.0.1:$api/api/v1/instances/t1/vehicles/g1.2.3.4/retrieve" >/dev/null || s=1
	verdict "garage: retrieve to coordinates is carried out" $s
	s=1
	y=
	if waitfor 60 "[ -n \"\$(vat OffroadHatchback_Blue 7605)\" ]"; then
		sleep 20 # long enough to fall through the world or be removed
		y=$(vat OffroadHatchback_Blue 7605)
		awk -v y="$y" -v r="$refy" 'BEGIN{d = y - r; if (d < 0) d = -d; exit !(y != "" && r != "" && d < 2)}' && s=0
	fi
	verdict "garage: the retrieved car stands on the ground (y $y, the reference $refy)" $s
	# The spawn point move (to the sedan's own stored place, where the ground is known): the entry
	# keeps the new place at the height of the ground there, not a metre above it. The surface is
	# measured at that very place, so the height is exact; the wait also covers the next syncs (the
	# vehicles part comes every few seconds), a vehicle restored at the height of the unsettled drop
	# (a metre minus the model zero point) is the bug this catches.
	s=0
	curl -sf -X POST -H "Authorization: Bearer $(cat "$work/api.token")" -d '{"x":7595,"z":7505}' "http://127.0.0.1:$api/api/v1/instances/t1/vehicles/g5.6.7.8/spawnmove" >/dev/null || s=1
	verdict "garage: the spawn point move is carried out" $s
	s=1
	waitfor 30 "awk -v y=\"\$(bikeat g5.6.7.8 .y)\" -v g=\"$surface\" 'BEGIN{d = y - g; if (d < 0) d = -d; exit !(y != \"\" && g != \"\" && d < 0.15)}'" && s=0
	verdict "garage: the moved spawn point is at the ground (y $(bikeat g5.6.7.8 .y), the ground there $surface)" $s
	# And the whole point of it: a vehicle restored at the moved place stands on the ground, as high
	# as the reference next to it (the terrain slopes west of there, so the target is east of it).
	s=0
	curl -sf -X POST -H "Authorization: Bearer $(cat "$work/api.token")" -d '{"x":7620,"z":7500}' "http://127.0.0.1:$api/api/v1/instances/t1/vehicles/g5.6.7.8/retrieve" >/dev/null || s=1
	verdict "garage: retrieve from the moved spawn point is carried out" $s
	s=1
	y=
	if waitfor 60 "[ -n \"\$(vat CivilianSedan 7620)\" ]"; then
		sleep 20
		y=$(vat CivilianSedan 7620)
		awk -v y="$y" -v r="$refy" 'BEGIN{d = y - r; if (d < 0) d = -d; exit !(y != "" && r != "" && d < 2)}' && s=0
	fi
	verdict "garage: the car restored at the moved place stands on the ground (y $y, the reference $refy)" $s
	# Leftovers: the retrieved cars and the reference go, the garage is empty again.
	for id in $(vjson | jq -r --argjson x 7600 --argjson z 7502 '[.[] | select(.stored != true and (.x - $x | fabs) < 25 and (.z - $z | fabs) < 25) | .id] | .[]'); do
		dzo vehicle delete t1 "$id" >/dev/null 2>&1 || true
	done
	unset -f vjson vat
}

# keys_tests: the Expansion locks, keys and covers (needs --expansion; the probe testmods/dzo-garage-probe made, 25 s
# after the mission start, a CivilianSedan with a paired key that it asked to lock at 7632 7520, and a Hatchback_02 under
# an Expansion cover at 7644 7520: DZO-PROBE keys car=... / cover=... in the script log). The garage checks delete only
# what stands within 25 m of 7600 7502, so both are still there. The vehicle ids come from the API's list.
keys_tests() {
	local s car cover newid now="" now2="" out tok
	tok=$(cat "$work/api.token")
	# kat <type> <x> <covered>: the vehicle list entry of that class within 5 m of x, 7520, as JSON ("" when none).
	kat() { vjson | jq -c --arg t "$1" --argjson x "$2" --argjson c "$3" '[.[] | select(.type == $t and ((.covered // false) == $c) and ((.x - $x) | fabs) < 5 and ((.z - 7520) | fabs) < 5)][0] // empty'; }
	# garage_tests unsets vjson when it ends: define it again.
	vjson() { curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles"; }
	export work api
	export -f vjson kat
	s=1
	waitfor 90 "grep -q 'DZO-PROBE keys car=CivilianSedan' '$script' && grep -q 'DZO-PROBE keys cover=Hatchback_02' '$script'" && s=0
	verdict "keys: the probe made the locked car and the covered vehicle" $s
	grep 'DZO-PROBE keys' "$script" >&2 || true
	[ "$s" = 0 ] || { unset -f kat; return 0; }
	s=1
	waitfor 60 "curl -s -H 'Authorization: Bearer $tok' http://127.0.0.1:$api/api/v1/instances/t1 | jq -e '.hello.features | index(\"vehicle_keys\") != null' >/dev/null" && s=0
	verdict "keys: the mod reports vehicle_keys" $s
	s=1
	waitfor 60 "[ \"\$(kat CivilianSedan 7632 false | jq -r '.locked == true and .keyed == true')\" = true ]" && s=0
	[ "$s" = 0 ] || kat CivilianSedan 7632 false >&2
	verdict "keys: the probe car is listed locked and keyed" $s
	car=$(kat CivilianSedan 7632 false | jq -r '.id // empty')
	s=1
	if [ -n "$car" ]; then
		dzo vehicle unlock t1 "$car" | grep -q '^ok' && waitfor 30 "[ \"\$(kat CivilianSedan 7632 false | jq -r '.locked // false')\" = false ]" && s=0
	fi
	verdict "keys: unlock opens it ($car)" $s
	s=1
	out=$(dzo vehicle unlock t1 "$car" 2>&1 || true)
	grep -q 'the vehicle is not locked' <<<"$out" && s=0
	[ "$s" = 0 ] || echo "unlock of an open car: $out" >&2
	verdict "keys: unlock of an unlocked vehicle is refused" $s
	s=1
	if [ -n "$car" ]; then
		dzo vehicle unregister-key t1 "$car" | grep -q '^ok' && waitfor 30 "[ \"\$(kat CivilianSedan 7632 false | jq -r '.keyed // false')\" = false ]" && s=0
	fi
	verdict "keys: unregister-key removes the key" $s
	s=1
	cover=$(kat Hatchback_02 7644 true | jq -r '.id // empty')
	if [ -n "$cover" ]; then
		out=$(dzo vehicle uncover t1 "$cover" 2>&1 || true)
		echo "uncover $cover: $out" >&2
		# The list comes with the result: no wait here, the cover must be gone from it already.
		now=$(kat Hatchback_02 7644 true)
		now2=$(kat Hatchback_02 7644 false)
		newid=$(sed -n 's/^ok: uncovered as \(.*\)$/\1/p' <<<"$out")
		if [ -n "$newid" ] && [ "$newid" != "$cover" ] && waitfor 30 "[ -z \"\$(kat Hatchback_02 7644 true)\" ] && [ -n \"\$(kat Hatchback_02 7644 false)\" ]"; then
			[ "$(kat Hatchback_02 7644 false | jq -r '.id')" = "$newid" ] && s=0
		fi
	fi
	verdict "keys: uncover takes the cover off (cover ${cover:-none}, now ${newid:-none})" $s
	s=1
	[ -n "$cover" ] && [ -z "$now" ] && [ -n "$now2" ] && s=0
	[ "$s" = 0 ] || echo "right after the uncover: covered '$now', uncovered '$now2'" >&2
	verdict "keys: the list shows the uncovered vehicle with the result of the command" $s
	unset -f kat
}

# nokeys_tests: without Expansion the mod has no locks, keys or covers. Its hello does not list vehicle_keys, and
# dzo refuses uncover, unlock and unregister-key with 409 before it sends the mod a command it cannot run.
nokeys_tests() {
	local s tok code car r
	tok=$(cat "$work/api.token")
	s=1
	curl -s -H "Authorization: Bearer $tok" "http://127.0.0.1:$api/api/v1/instances/t1" | jq -e '.hello.mod_version != null and ((.hello.features // []) | index("vehicle_keys") == null)' >/dev/null && s=0
	verdict "no expansion: the mod does not report vehicle_keys" $s
	# Any vehicle of the list will do: the feature check comes before the mod is asked.
	car=$(curl -s -H "Authorization: Bearer $tok" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r '[.[] | select((.stored // false) | not)][0].id // "n1.1"')
	s=0
	for r in uncover unlock unregister-key; do
		code=$(curl -s -o "$work/nokeys.out" -w '%{http_code}' -X POST -H "Authorization: Bearer $tok" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles/$car/$r")
		if [ "$code" != 409 ] || ! grep -q 'does not report vehicle keys' "$work/nokeys.out"; then
			echo "$r $car: $code $(cat "$work/nokeys.out")" >&2
			s=1
		fi
	done
	verdict "no expansion: uncover, unlock and unregister-key are refused with 409 ($car)" $s
}

# affiliation_tests: the Expansion groups, AI factions and territory owners of the players (needs --expansion and
# the client player online; $id is their Steam ID). The probe makes two groups without an online owner
# ("groups") and a territory owned by the probe's GUID ("territory"); dzo then moves the client player through
# them. Not tested live: "none" for a player with AI followers (the probe has no follower, so the mod's refusal
# "the player leads other group members" is not reached; the Go tests cover the API side).
affiliation_tests() {
	local s tok probeguid=eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU= wguid=WolvesOwnerWolvesOwnerWolvesOwnerWolvesOwne= out wolves bears tid i f0
	tok=$(cat "$work/api.token")
	aget() { curl -s -H "Authorization: Bearer $tok" "http://127.0.0.1:$api/api/v1/$1"; }
	# pgroup: the id of the client player's group in the players answer, "none" without one.
	pgroup() { aget instances/t1/players | jq -r --arg id "$id" '.[] | select(.steam_id == $id) | .group.id // "none"'; }
	# pfaction: the faction of the client player in the players answer: the name, "" for none, "unset" when the mod does not report it.
	pfaction() { aget instances/t1/players | jq -r --arg id "$id" '.[] | select(.steam_id == $id) | if .faction_set then .faction else "unset" end'; }
	# waitis <function> <value>: waits (60 s) until the function prints the value.
	waitis() { local i; for i in $(seq 20); do [ "$("$1")" = "$2" ] && return 0; sleep 3; done; return 1; }

	s=1
	waitfor 60 "curl -s -H 'Authorization: Bearer $tok' http://127.0.0.1:$api/api/v1/instances/t1 | jq -e '.hello.features | index(\"expansion_groups\") != null and index(\"expansion_factions\") != null and index(\"territory_owner\") != null' >/dev/null" && s=0
	verdict "groups: the hello reports expansion_groups, expansion_factions and territory_owner" $s

	# The two groups of the probe, owned by fake BI GUIDs.
	touch "$tree/profiles/dzo_probe/groups"
	s=0
	waitfor 60 "'$work/dzo' player groups t1 --config '$work/config.yaml' --token-file '$work/api.token' | grep -q 'Probe Bears'" || s=1
	out=$(dzo player groups t1 2>&1) || s=1
	if ! { grep -q 'Probe Wolves' <<<"$out" && grep -q 'Probe Bears' <<<"$out" && grep -q "$wguid" <<<"$out"; }; then
		s=1
		echo "$out" >&2
	fi
	verdict "groups: dzo lists the probe groups" $s
	wolves=$(aget instances/t1/groups | jq -r '.[] | select(.name == "Probe Wolves") | .id' | head -1)
	bears=$(aget instances/t1/groups | jq -r '.[] | select(.name == "Probe Bears") | .id' | head -1)

	s=0
	[ -n "$wolves" ] && [ -n "$bears" ] && [ "$(pgroup)" = none ] || s=1
	out=$(dzo player group t1 "$id" "${wolves:-0}" --expect 999 2>&1) && s=1
	grep -q 'group changed meanwhile' <<<"$out" || { s=1; echo "$out" >&2; }
	sleep 4
	[ "$(pgroup)" = none ] || s=1
	verdict "group: a wrong --expect is refused and nothing changes" $s
	s=0
	dzo player group t1 "$id" "$wolves" --expect none | grep -q ok || s=1
	waitis pgroup "$wolves" || s=1
	verdict "group: the player joins Probe Wolves" $s
	s=0
	dzo player group t1 "$id" "$bears" --expect "$wolves" | grep -q ok || s=1
	waitis pgroup "$bears" || s=1
	verdict "group: the player moves to Probe Bears" $s
	s=0
	dzo player group t1 "$id" none --expect "$bears" | grep -q ok || s=1
	waitis pgroup none || s=1
	verdict "group: the player leaves (none)" $s

	# Factions. The mod's refusal "the player leads other group members" (none for a player with AI followers)
	# is not live-tested: the probe has no follower.
	f0=$(pfaction)
	s=0
	[ "$f0" = "" ] || { s=1; echo "the client player starts with the faction '$f0', not none" >&2; }
	out=$(dzo player faction t1 "$id" East --expect West 2>&1) && s=1
	grep -q 'faction changed meanwhile' <<<"$out" || { s=1; echo "$out" >&2; }
	verdict "faction: a wrong --expect is refused" $s
	s=0
	out=$(dzo player faction t1 "$id" NoSuchFaction --expect none 2>&1) && s=1
	grep -q 'unknown faction' <<<"$out" || { s=1; echo "$out" >&2; }
	[ "$(pfaction)" = "" ] || s=1
	verdict "faction: an unknown faction is refused by dzo" $s
	s=0
	dzo player faction t1 "$id" East --expect none | grep -q ok || s=1
	waitis pfaction East || s=1
	dzo player faction t1 "$id" none --expect East | grep -q ok || s=1
	waitis pfaction "" || s=1
	verdict "faction: set East, then none; the players answer shows each" $s
	# The last faction is East again: the check after the player has left (affiliation_leave_check) reads it.
	s=0
	dzo player faction t1 "$id" East --expect none | grep -q ok || s=1
	waitis pfaction East || s=1
	verdict "faction: East is set again for the last-faction check" $s

	# Territory owner: the territory of the probe is owned by the probe's GUID; the client player takes it over.
	touch "$tree/profiles/dzo_probe/territory"
	s=0
	for i in $(seq 20); do
		tid=$(aget instances/t1/map/markers | jq -r '.[] | select(.layer == "Flags") | select([.props[]? | select(.k == "territory" and .v == "Probe Camp")] | length > 0) | .id' | head -1)
		[ -n "$tid" ] && break
		sleep 3
	done
	[ -n "$tid" ] || s=1
	out=$(dzo flag owner t1 "${tid:-none}" "$id" --expect "$wguid" 2>&1) && s=1
	grep -q 'owner changed meanwhile' <<<"$out" || { s=1; echo "$out" >&2; }
	dzo flag members t1 "${tid:-none}" | grep '^owner *probe' >/dev/null || s=1
	verdict "owner: a wrong --expect is refused" $s
	s=0
	out=$(curl -s -o /dev/null -w '%{http_code}' -X POST -H "Authorization: Bearer $tok" -H 'Content-Type: application/json' \
		-d "{\"steam_id\":\"76561198000000042\",\"expect\":\"$probeguid\"}" "http://127.0.0.1:$api/api/v1/instances/t1/flags/${tid:-none}/owner")
	[ "$out" = 409 ] || { s=1; echo "owner of an offline player: HTTP $out" >&2; }
	dzo flag members t1 "${tid:-none}" | grep '^owner *probe' >/dev/null || s=1
	verdict "owner: an offline new owner is refused by the API" $s
	s=0
	dzo flag owner t1 "$tid" "$id" --expect "$probeguid" | grep -q ok || s=1
	waitfor 60 "'$work/dzo' flag members t1 '$tid' --config '$work/config.yaml' --token-file '$work/api.token' | grep '^owner *dzotester' >/dev/null" || s=1
	dzo flag members t1 "$tid" | grep '^member *probe' >/dev/null || s=1
	[ "$s" = 0 ] || dzo flag members t1 "$tid" >&2
	verdict "owner: the client player becomes owner of Probe Camp; the old owner (probe) is a member" $s
}

# affiliation_leave_check: the last faction of the client player (East, set by affiliation_tests) is still there
# after they left: dzo saved it when it saw it, and the player answer shows it with the time it was seen.
affiliation_leave_check() {
	local s=0 tok
	tok=$(cat "$work/api.token")
	sleep 12 # the faction recorder saves a faction the next time the players list comes in
	"$dev/dayz-client-headless.sh" "${exp[@]}" stop "$work/client" >/dev/null 2>&1 || true
	waitfor 90 "curl -s -H 'Authorization: Bearer $tok' http://127.0.0.1:$api/api/v1/players/$id | jq -e '.affiliations[]? | select(.instance == \"t1\" and .faction == \"East\" and .faction_seen != null)' >/dev/null" || s=1
	[ "$s" = 0 ] || curl -s -H "Authorization: Bearer $tok" "http://127.0.0.1:$api/api/v1/players/$id" >&2
	verdict "faction: dzo remembers the last faction after the player leaves" $s
}

# bicycle_tests: --bicycles, after server_tests (whose motorbike checks prove the vanilla Motorbike_01_Blue stays kind
# motorbike). The mission is the vanilla one, so the economy spawns no bicycles: each class is spawned on flat ground
# near the motorbike checks, and the vehicle list must show it with kind bicycle. The DayZBicycle mod reports its
# bikes as motorbikes (ArmA Bikes extends them); dzo gives them the kind by their class.
bicycle_tests() {
	local n=0 c s x bike bfx bfz bsx bsz
	for c in Old_Bike Old_BikeArma MMTArma; do
		s=0 x=$((7590 + n * 10))
		"$work/dzo" vehicle spawn t1 "$c" --x "$x" --z 7550 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
		waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -e --arg c '$c' '.[] | select(.type == \$c and .kind == \"bicycle\")' >/dev/null" || s=1
		verdict "bicycle: $c listed with kind bicycle" $s
		n=$((n + 1))
	done
	# They are MotorbikeScript vehicles like the vanilla motorbike, so they get the placement checks too; a bike
	# that lies on its side is what a flip has to stand up again (check_toppled_bike_flip).
	read -r bfx bfz <<<"$(flatspot)"
	read -r bsx bsz <<<"$(slopespot)"
	s=0
	[ -n "$bfx" ] && [ -n "$bsx" ] || s=1
	verdict "bicycle: the probe found a flat field and a slope ($bfx $bfz, $bsx $bsz)" $s
	[ "$s" = 0 ] || return 0
	bike=$(vid Old_Bike 7590 7550)
	s=0
	[ -n "$bike" ] || s=1
	verdict "bicycle: Old_Bike found for the placement checks (id $bike)" $s
	if [ -n "$bike" ]; then
		check_vehicle_placement "bicycle (Old_Bike) on flat ground" Old_Bike "$bike" "$((bfx + 20))" "$bfz"
		check_toppled_bike_flip "bicycle (Old_Bike) toppled" Old_Bike "$bike" "$((bfx + 20))" "$bfz"
		check_underground_flip "bicycle (Old_Bike) sunk" Old_Bike "$bike" "$((bfx + 20))" "$bfz"
		check_vehicle_placement "bicycle (Old_Bike) on a slope" Old_Bike "$bike" "$bsx" "$bsz" 1
	fi
	bike=$(vid MMTArma 7610 7550)
	s=0
	[ -n "$bike" ] || s=1
	verdict "bicycle: MMTArma found for the placement checks (id $bike)" $s
	if [ -n "$bike" ]; then
		check_vehicle_placement "bicycle (MMTArma) on flat ground" MMTArma "$bike" "$((bfx + 40))" "$bfz"
		check_underground_flip "bicycle (MMTArma) sunk" MMTArma "$bike" "$((bfx + 40))" "$bfz"
		check_vehicle_placement "bicycle (MMTArma) on a slope" MMTArma "$bike" "$bsx" "$bsz" 1
	fi
}

# deerisle_atv_tests: --deerisle, in server_tests after the vehicle checks of the vanilla classes. The JMC ATV of
# the mod (jmc_atv_Red) is a CarScript, and the class exists only with the mod loaded. Spawned on the flat field the
# probe finds, it has to stand on the ground there, on a hillside and after a flip, and a flip has to bring it back
# out of the ground. It gets no topple check: FallOver is a Motorbike method, and the ATV has four wheels.
deerisle_atv_tests() {
	local atv s fx fz sx sz
	read -r fx fz <<<"$(flatspot)"
	read -r sx sz <<<"$(slopespot)"
	s=0
	[ -n "$fx" ] && [ -n "$sx" ] || s=1
	verdict "deerisle: the probe found a flat field and a slope ($fx $fz, $sx $sz)" $s
	[ "$s" = 0 ] || return 0
	s=0
	"$work/dzo" vehicle spawn t1 jmc_atv_Red --x "$((fx + 60))" --z "$fz" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
	atv=$(vid jmc_atv_Red "$((fx + 60))" "$fz")
	[ -n "$atv" ] || s=1
	verdict "deerisle: jmc_atv_Red spawned at the flat field (id $atv)" $s
	[ -n "$atv" ] || return 0
	check_vehicle_placement "deerisle ATV on flat ground" jmc_atv_Red "$atv" "$((fx + 80))" "$fz"
	check_underground_flip "deerisle ATV sunk" jmc_atv_Red "$atv" "$((fx + 80))" "$fz"
	check_vehicle_placement "deerisle ATV on a slope" jmc_atv_Red "$atv" "$sx" "$sz" 1
	"$work/dzo" vehicle delete t1 "$atv" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
}

# vjson prints the vehicle list of the API (the height a boat is reported at is its y).
vjson() { curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles"; }
# vpos <id>: the x and z the vehicle is at now ("x z"), or nothing when it is gone. A vehicle that is set down on a
# slope by a move or a flip settles a few metres downhill while nothing holds it (a light bicycle with its kickstand
# down rolls), so the placement checks ask where it is instead of looking for it at the target it was sent to.
vpos() { vjson | jq -r --arg id "$1" '.[] | select(.id == $id) | "\(.x) \(.z)"' | head -1; }
# vlife <type> <x> <z>: the "max" lifetime of the vehicle of that type within 5 m, as the probe reports it
# (DZO-PROBE vehicle <type> ... max=<seconds> ...), or nothing when the probe has no such line after 24 s.
vlife() {
	local type=$1 x=$2 z=$3 line n
	n=$(wc -l <"$script")
	touch "$tree/profiles/dzo_probe/vehicles"
	for _ in $(seq 8); do
		sleep 3
		line=$(tail -n +$((n + 1)) "$script" | grep "DZO-PROBE vehicle $type " | awk -v x="$x" -v z="$z" '{
			for (i = 1; i <= NF; i++) { if ($i ~ /^x=/) px = substr($i, 3); if ($i ~ /^z=/) pz = substr($i, 3); if ($i ~ /^max=/) mx = substr($i, 5) }
			if (px - x < 5 && x - px < 5 && pz - z < 5 && z - pz < 5) l = mx
		} END { print l }')
		[ -n "$line" ] && break
		touch "$tree/profiles/dzo_probe/vehicles"
	done
	echo "$line"
}

# vprobe <type> <x> <z> [radius] prints "clearance tilt x z boxy y ground top fallen" of the vehicle of that type
# within radius m (default 5) of x/z, as the probe reports it (DZO-PROBE vehicle <type> x= z= clearance= tilt= boxy=
# y= ground= top= fallen=), or nothing when the probe has no such line after 24 s. top is the highest surface at
# x/z (the same as dzo-admin's TopY), so y - top is the height of the vehicle's origin above the ground on a slope
# too; fallen is - for a vehicle that is not a motorbike.
vprobe() {
	local type=$1 x=$2 z=$3 r=${4:-5} line n
	n=$(wc -l <"$script") # only the lines after this one count: an older line is stale
	touch "$tree/profiles/dzo_probe/vehicles"
	for _ in $(seq 8); do
		sleep 3
		line=$(tail -n +$((n + 1)) "$script" | grep "DZO-PROBE vehicle $type " | awk -v x="$x" -v z="$z" -v r="$r" '{
			for (i = 1; i <= NF; i++) { if ($i ~ /^x=/) px = substr($i, 3); if ($i ~ /^z=/) pz = substr($i, 3) }
			if (px - x < r && x - px < r && pz - z < r && z - pz < r) l = $0
		} END { print l }')
		[ -n "$line" ] && break
		touch "$tree/profiles/dzo_probe/vehicles"
	done
	[ -n "$line" ] || return 0
	# The fields by their names: the log puts a timestamp in front of the line, and a field never comes twice.
	awk '{
		for (i = 1; i <= NF; i++) { k = $i; sub(/=.*/, "", k); v = $i; sub(/^[^=]*=/, "", v); f[k] = v }
		print f["clearance"], f["tilt"], f["x"], f["z"], f["boxy"], f["y"], f["ground"], f["top"], f["fallen"]
	}' <<<"$line"
}
# vdetails <vprobe words>: the probe's numbers as text, for a verdict: the height of the vehicle's origin above the
# surface (y - top) and what it was measured from, so that a red check shows why.
vdetails() {
	awk -v v="$1" 'BEGIN{
		if (split(v, a, " ") < 9 || a[6] == "" || a[8] == "") { print "no probe line"; exit }
		printf "y=%s top=%s y-top=%.2f tilt=%s boxy=%s ground=%s fallen=%s", a[6], a[8], a[6] - a[8], a[2], a[5], a[7], a[9]
	}'
}
# vplace <lo> <hi> <vprobe words>: true when the probe measured the vehicle, its origin (y) is lo..hi m above the
# surface (top) and it is upright (tilt below 20 degrees).
vplace() {
	awk -v v="$3" -v lo="$1" -v hi="$2" 'BEGIN{
		if (split(v, a, " ") < 9 || a[2] == "" || a[6] == "" || a[8] == "") exit 1
		d = a[6] - a[8]
		exit !(d >= lo && d <= hi && a[2] + 0 < 20)
	}'
}
# spot <word>: the place of the last "DZO-PROBE <word> <x> <z>" line of the script log, as "x z" ("" when there is
# none). It reads the two words after the name, so the timestamp in front of the line does not matter.
spot() { awk -v w="$1" '{ for (i = 2; i < NF; i++) if ($(i - 1) == "DZO-PROBE" && $i == w) { printf "%d %d\n", $(i + 1), $(i + 2); exit } }'; }
# flatspot: "x z" of the flat open field the probe finds ("flat": the ground within 0.4 m over 250 x 60 m, no water
# or road), or "" when it found none. The answer is remembered, so that several checks share one search.
flatspot() {
	[ -n "${flat:-}" ] && { echo "$flat"; return 0; }
	touch "$tree/profiles/dzo_probe/flat"
	waitfor 60 "grep -q 'DZO-PROBE flat [0-9]' '$script'" || true
	flat=$(grep 'DZO-PROBE flat [0-9]' "$script" | tail -1 | spot flat || true)
	echo "$flat"
}
# slopespot: "x z" of a hillside the probe finds ("slope": the ground 1.5 to 3 m higher 20 m east of it, no water or
# road), or "" when it found none. Remembered like flatspot.
slopespot() {
	[ -n "${slope:-}" ] && { echo "$slope"; return 0; }
	touch "$tree/profiles/dzo_probe/slope"
	waitfor 60 "grep -q 'DZO-PROBE slope [0-9]' '$script'" || true
	slope=$(grep 'DZO-PROBE slope [0-9]' "$script" | tail -1 | spot slope || true)
	echo "$slope"
}
# vsettle <type> <x> <z>: the tuple of vprobe, taken again for up to 30 s until the vehicle stands upright (tilt below
# 20 degrees); the last reading is returned, so a vehicle that stays on its side still fails the check. A vehicle that
# a move or a flip sets down on a slope can tip over while it settles and right itself a few seconds later.
vsettle() {
	local type=$1 x=$2 z=$3 vp last='' t
	for _ in $(seq 6); do
		vp=$(vprobe "$type" "$x" "$z")
		[ -n "$vp" ] || continue
		last=$vp
		t=$(awk '{print $2}' <<<"$vp")
		awk -v t="$t" 'BEGIN{exit !(t < 20)}' && break
	done
	echo "$last"
}

# vnear <m> <x> <z> <to_x> <to_z>: true when x/z is known and within m metres of to_x/to_z.
vnear() {
	awk -v r="$1" -v x="$2" -v z="$3" -v tx="$4" -v tz="$5" 'BEGIN{
		if (x == "" || z == "") exit 1
		exit !((x - tx) * (x - tx) + (z - tz) * (z - tz) <= r * r)
	}'
}

# check_vehicle_placement <label> <type> <id> <to_x> <to_z> [slope]: a move puts the vehicle on the ground at the
# target and a flip keeps it there: the origin of the vehicle (y - top) stays within -0.15..0.35 m of the surface on
# flat ground and within -0.25..0.50 m on a slope, and the tilt stays below 20 degrees (the slope is where a vehicle
# on its wheels reaches below the surface, the flat ground is where a wrong resting height shows). The height is
# measured where the vehicle is, so a check of its own makes sure that this is within 15 m of the target: more than a
# vehicle settles downhill, less than the 20 m of the shortest move of these checks.
check_vehicle_placement() {
	local label=$1 type=$2 id=$3 tx=$4 tz=$5 lo=-0.15 hi=0.35 vp s px pz
	[ "${6:-0}" = 1 ] && { lo=-0.25; hi=0.50; }
	s=0
	"$work/dzo" vehicle move t1 "$id" --x "$tx" --z "$tz" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
	verdict "$label: move to $tx $tz" $s
	[ "$s" = 0 ] || return 0
	sleep 10
	read -r px pz <<<"$(vpos "$id")" # a vehicle set down on a slope settles a little downhill
	s=0
	vnear 15 "$px" "$pz" "$tx" "$tz" || s=1
	verdict "$label: arrived at the target (at ${px:-?} ${pz:-?})" $s
	vp=$(vsettle "$type" "${px:-$tx}" "${pz:-$tz}")
	s=0
	vplace "$lo" "$hi" "$vp" || s=1
	verdict "$label: stands on the ground ($(vdetails "$vp"))" $s
	s=0
	"$work/dzo" vehicle flip t1 "$id" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	verdict "$label: flip" $s
	sleep 10
	read -r px pz <<<"$(vpos "$id")"
	vp=$(vsettle "$type" "${px:-$tx}" "${pz:-$tz}")
	s=0
	vplace "$lo" "$hi" "$vp" || s=1
	verdict "$label: stands on the ground after the flip ($(vdetails "$vp"))" $s
}
# check_underground_flip <label> <type> <id> <x> <z>: the probe sinks the vehicle at x/z 3 m below the ground with
# its physics off (the "sink_vehicle" trigger), which dzo-admin must report as underground, and a flip must bring it
# back upright and on the ground at the surface, without the underground flag.
check_underground_flip() {
	local label=$1 type=$2 id=$3 x=$4 z=$5 vp s n sunk
	n=$(wc -l <"$script") # only what the trigger prints from now on counts
	echo "$type $x $z" >"$tree/profiles/dzo_probe/sink_vehicle"
	s=0
	waitfor 60 "tail -n +$((n + 1)) '$script' | grep -q 'DZO-PROBE sink $type '" || s=1
	sunk=$(tail -n +$((n + 1)) "$script" | grep -o "DZO-PROBE sink $type .*" | tail -1 || true)
	[ -n "$sunk" ] || echo "no line for the sink of $type: $(tail -n +$((n + 1)) "$script" | grep 'DZO-PROBE sink' || true)" >&2
	verdict "$label: sunk below the ground ($sunk)" $s
	sleep 5
	vp=$(vprobe "$type" "$x" "$z" 8) # a patch of ground wide enough for a vehicle the sink moved a little
	s=0
	awk -v v="$vp" 'BEGIN{ if (split(v, a, " ") < 9 || a[6] == "" || a[7] == "") exit 1; exit !(a[6] < a[7] - 2.0) }' || s=1
	verdict "$label: 2 m or more below the terrain ($(vdetails "$vp"))" $s
	# An older dzo-admin does not report the flag at all: jq's // false keeps that from passing for a warning.
	s=0
	waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -e --arg id '$id' '.[] | select(.id == \$id) | (.underground // false) == true' >/dev/null" || s=1
	verdict "$label: listed as underground" $s
	s=0
	"$work/dzo" vehicle flip t1 "$id" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	verdict "$label: flip" $s
	sleep 10
	vp=$(vprobe "$type" "$x" "$z" 8)
	s=0
	vplace -0.15 0.35 "$vp" || s=1
	verdict "$label: upright on the ground after the flip ($(vdetails "$vp"))" $s
	s=0
	waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -e --arg id '$id' '.[] | select(.id == \$id) | (.underground // false) == false' >/dev/null" || s=1
	verdict "$label: not underground after the flip" $s
}
# check_toppled_bike_flip <label> <type> <id> <x> <z>: the probe throws the motorbike at x/z over (the
# "topple_vehicle" trigger, that is Motorbike.FallOver), the probe must report it fallen, and a flip must stand it up
# again: not fallen, upright, and on the ground.
check_toppled_bike_flip() {
	local label=$1 type=$2 id=$3 x=$4 z=$5 vp s n line
	n=$(wc -l <"$script")
	echo "$type $x $z" >"$tree/profiles/dzo_probe/topple_vehicle"
	s=0
	waitfor 60 "tail -n +$((n + 1)) '$script' | grep -q 'DZO-PROBE topple $type '" || s=1
	line=$(tail -n +$((n + 1)) "$script" | grep -o "DZO-PROBE topple $type .*" | tail -1 || true)
	[ -n "$line" ] || echo "no line for the topple of $type: $(tail -n +$((n + 1)) "$script" | grep 'DZO-PROBE topple' || true)" >&2
	verdict "$label: toppled ($line)" $s
	s=0
	waitfor 60 "tail -n +$((n + 1)) '$script' | grep -qE 'DZO-PROBE (topple|vehicle) $type .*fallen=1'" || s=1
	verdict "$label: fallen before the flip (fallen=1)" $s
	s=0
	"$work/dzo" vehicle flip t1 "$id" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	verdict "$label: flip" $s
	sleep 10
	vp=$(vprobe "$type" "$x" "$z" 8) # a toppled bike does not lie exactly where it stood
	s=0
	awk -v v="$vp" 'BEGIN{ split(v, a, " "); exit !(a[9] == "0") }' || s=1
	verdict "$label: not fallen after the flip ($(vdetails "$vp"))" $s
	s=0
	vplace -0.15 0.35 "$vp" || s=1
	verdict "$label: upright on the ground after the flip ($(vdetails "$vp"))" $s
}
# Flip and move put a vehicle on the ground, upright and at rest (a tilt below 20 degrees: the test spots are flat,
# the checks do not compare with the terrain normal). The probe measures the vehicle (vprobe: clearance and tilt).
# vstand <label> <type> <x> <z>: the clearance and tilt of the vehicle of that type at x/z now, as two verdicts.
vstand() {
	local label=$1 vp s
	vp=$(vprobe "$2" "$3" "$4")
	s=0
	awk -v v="$vp" 'BEGIN{split(v, a, " "); exit !(v != "" && a[1] >= -0.2)}' || s=1
	verdict "$label: above the ground (clearance tilt '$vp')" $s
	s=0
	awk -v v="$vp" 'BEGIN{split(v, a, " "); exit !(v != "" && a[2] < 20)}' || s=1
	verdict "$label: upright (clearance tilt '$vp')" $s
}
# vid <type> <x> <z>: the id of the vehicle of that type within 5 m of x/z (after 60 s at most)
vid() {
	local i id=
	for i in $(seq 20); do
		id=$(vjson | jq -r --arg c "$1" --argjson x "$2" --argjson z "$3" '[.[] | select(.type == $c and (.x - $x | fabs) < 5 and (.z - $z | fabs) < 5)][0].id // empty')
		[ -n "$id" ] && break
		sleep 3
	done
	echo "$id"
}
# heli_checks (needs --expansion): the Expansion helicopters (CarScript), one after the other, on a flat open field the
# probe finds ("flat": the ground within 0.4 m over 250 x 60 m, no water or road; the map has hills, on a slope a
# helicopter rests at the slope and its collision box reaches below the ground): a move 100 m east and a flip each leave
# one above the ground and upright (a move put the gyrocopter below it).
heli_checks() {
	local hx hz hc hid s line
	touch "$tree/profiles/dzo_probe/flat"
	waitfor 60 "grep -q 'DZO-PROBE flat [0-9]' '$script'" || true
	line=$(grep 'DZO-PROBE flat [0-9]' "$script" | tail -1 || true)
	hx=$(awk '{print $6}' <<<"$line") hz=$(awk '{print $7}' <<<"$line")
	s=0
	[ -n "$hx" ] || s=1
	verdict "helicopters: the probe found a flat field (${line#*DZO-PROBE })" $s
	[ -n "$hx" ] || return 0
	hx=${hx%.*} hz=${hz%.*}
	for hc in ExpansionGyrocopter ExpansionMh6 ExpansionUh1h ExpansionMerlin; do
		s=0
		"$work/dzo" vehicle spawn t1 "$hc" --x "$hx" --z "$hz" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
		hid=$(vid "$hc" "$hx" "$hz")
		[ -n "$hid" ] || s=1
		verdict "$hc: spawned" $s
		if [ -n "$hid" ]; then
			sleep 5
			s=0
			"$work/dzo" vehicle move t1 "$hid" --x "$((hx + 100))" --z "$hz" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
			verdict "$hc: move" $s
			sleep 10
			vstand "$hc after a move" "$hc" "$((hx + 100))" "$hz"
			"$work/dzo" vehicle flip t1 "$hid" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
			sleep 10
			vstand "$hc after a flip" "$hc" "$((hx + 100))" "$hz"
			"$work/dzo" vehicle delete t1 "$hid" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
		fi
		hx=$((hx + 50))
	done
}

# airdrop_tests: the airdrops of the mods on the map, through the marker API of the running dzo serve. --deerisle
# starts a real airdrop of Deer Isle: first the flare of the next drop, then the plane, then the crate. --expansion
# starts a real airdrop of DayZ Expansion: its plane, the place that it plans to drop at, then the container. Both
# need no client, because the probes are server mods. The probe speeds the planes up: a flight of either mod takes
# ten minutes at the speed it ships with. Every check names the marker after the object that carries it ("w" and the
# id of the object, "p" and the id of the plane for the place that Expansion plans to drop at), so the plane or the
# crate of another airdrop, or of the other mod, cannot pass a check of this one.
airdrop_tests() {
	local s line x z a b n0 i id m tid pid seen_target seen_crate
	# atm <layer>: the markers of a layer, one JSON per line; acount <layer>: how many there are.
	atm() { mkl "$1"; }
	acount() { atm "$1" | grep -c . || true; }
	# aids <layer>: the ids of the markers of that layer, sorted.
	aids() { atm "$1" | jq -r '.id' | sort; }
	# aid <layer> <id>: the marker of that id, empty when it is not on the map.
	aid() {
		[ -n "$2" ] || return 1
		atm "$1" | jq -c --arg id "$2" 'select(.id == $id)' | head -1
	}
	# atp <layer> <x> <z> [<m>]: the first marker of that layer within <m> (5 m) of that place. An unknown place
	# (the probe printed none) has no marker: 1, never a pass.
	atp() {
		[ -n "$2" ] && [ -n "$3" ] || return 1
		atm "$1" | jq -c --argjson x "$2" --argjson z "$3" --argjson r "${4:-5}" \
			'select(((.x - $x) * (.x - $x) + (.z - $z) * (.z - $z)) < ($r * $r))' | head -1
	}
	# anewat <layer> <file of the older ids> <x> <z> <m> <seconds>: waits for a marker of that layer that the file
	# does not name and that stands within <m> of the place; id and m are the ones of that marker; 1 when none
	# comes.
	anewat() {
		local l=$1 old=$2 px=$3 pz=$4 r=$5 k
		for _ in $(seq $(($6 / 3))); do
			for k in $(comm -23 <(aids "$l") <(sort -u "$old")); do
				m=$(aid "$l" "$k")
				[ -n "$m" ] || continue
				if jq -e --argjson x "$px" --argjson z "$pz" --argjson r "$r" \
					'((.x - $x) * (.x - $x) + (.z - $z) * (.z - $z)) < ($r * $r)' <<<"$m" >/dev/null; then
					id=$k
					return 0
				fi
			done
			sleep 3
		done
		return 1
	}
	# agoneat <layer> <x> <z> <seconds>: waits until no marker of that layer is at that place; 1 when one stays or
	# when the place is unknown.
	agoneat() {
		[ -n "$2" ] && [ -n "$3" ] || return 1
		for _ in $(seq $(($4 / 3))); do
			[ -z "$(atp "$1" "$2" "$3")" ] && return 0
			sleep 3
		done
		return 1
	}
	# amoves <layer> <id>: that marker is 20 m or more away within 12 s, in x and z together (a plane of Deer Isle
	# flies 20 m in x and 180 m in z over the whole flight, so one axis is not enough); a and b are its two places
	# as "x z".
	amoves() {
		local p q
		p=$(aid "$1" "$2")
		[ -n "$p" ] || return 1
		a=$(jq -r '"\(.x) \(.z)"' <<<"$p")
		for _ in $(seq 4); do
			sleep 3
			q=$(aid "$1" "$2")
			[ -n "$q" ] || return 1
			b=$(jq -r '"\(.x) \(.z)"' <<<"$q")
			awk -v a="$a" -v b="$b" 'BEGIN{split(a, p, " "); split(b, q, " "); dx = p[1] - q[1]; dz = p[2] - q[2]; exit !(dx * dx + dz * dz > 400)}' && return 0
		done
		return 1
	}
	# xz <tag>: the place that the probe printed for that tag ("DZO-PROBE airdrop <tag> at <x> <z>") into x and z.
	# The script log puts the time, the module and a colon before the line, so the place is looked up after "at".
	xz() {
		line=$(grep "DZO-PROBE airdrop $1 at " "$script" | tail -1 || true)
		x=$(awk '{for (i = 1; i <= NF; i++) if ($i == "at") {print $(i + 1); exit}}' <<<"$line")
		z=$(awk '{for (i = 1; i <= NF; i++) if ($i == "at") {print $(i + 2); exit}}' <<<"$line")
		[ -n "$x" ] && [ -n "$z" ]
	}
	# afield <tag> <key>: the value of "<key>=<number>" on the last line of the probe with that tag, which is the id
	# of the object that the line names (the plane, the flare).
	afield() {
		line=$(grep "DZO-PROBE airdrop $1 " "$script" | tail -1 || true)
		sed -n "s/.* $2=\([0-9][0-9]*\).*/\1/p" <<<"$line"
	}
	# The economy of the map loads after the mission script starts, and with the world content of Deer Isle that takes
	# minutes: the airdrop of Deer Isle needs the ground under its flare, so wait for an event object of the economy,
	# which is a marker of the map when the world is up.
	s=0
	waitfor 900 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q 'Police cars'" || s=1
	verdict "airdrop: the world is up (an event object of the economy is a marker)" $s
	if [ "$deerisle" = 1 ]; then
		# The flare of the next drop, before any plane: a marker of the "Airdrop targets" layer at its place.
		n0=$(acount "Airdrop planes")
		aids "Airdrop crates" >"$work/crates.before"
		s=0
		touch "$tree/profiles/dzo_probe/airdroptarget"
		for i in $(seq 20); do
			grep -q 'DZO-PROBE airdrop target at ' "$script" && break
			sleep 3
		done
		xz target || s=1
		tid=$(afield 'target at' id)
		[ -n "$tid" ] || s=1
		verdict "deerisle: the probe planned an airdrop at ${x:-?} ${z:-?} (flare $tid)" $s
		s=1
		seen_target=0
		for i in $(seq 20); do
			m=$(aid "Airdrop targets" "w$tid")
			[ -n "$m" ] && seen_target=1 && break
			sleep 3
		done
		[ "$seen_target" = 1 ] && [ -n "$(atp "Airdrop targets" "$x" "$z")" ] && s=0
		[ "$s" = 0 ] || atm "Airdrop targets" >&2
		verdict "deerisle: the flare is an Airdrop target marker at its place" $s
		s=1
		[ "$(acount "Airdrop planes")" -le "$n0" ] && s=0
		verdict "deerisle: no plane is on the map before the flight ($n0 before, $(acount "Airdrop planes") now)" $s
		# The plane, and it moves with every marker sync: amoves reads both x and z of the same marker.
		s=0
		touch "$tree/profiles/dzo_probe/airdropfly"
		for i in $(seq 20); do
			grep -q 'DZO-PROBE airdrop flight plane=' "$script" && break
			sleep 3
		done
		pid=$(afield flight plane)
		[ -n "$pid" ] || s=1
		for i in $(seq 40); do
			[ -n "$(aid "Airdrop planes" "w$pid")" ] && s=0 && break
			sleep 3
		done
		verdict "deerisle: the plane is on the map (plane $pid)" $s
		s=0
		amoves "Airdrop planes" "w$pid" || s=1
		verdict "deerisle: the plane moves ($a -> $b)" $s
		# The crate of the drop, a marker that was not on the map before and that stands at the place, and the
		# flare is gone with it. The flare goes with the end of the event too, so "gone" needs the crate.
		s=1
		seen_crate=0
		anewat "Airdrop crates" "$work/crates.before" "$x" "$z" 20 300 && seen_crate=1 && s=0
		verdict "deerisle: the crate of the airdrop is on the map at the drop place (crate ${id:-?})" $s
		s=1
		[ "$seen_crate" = 1 ] && [ "$seen_target" = 1 ] && agoneat "Airdrop targets" "$x" "$z" 60 && s=0
		verdict "deerisle: the flare is gone after the drop" $s
	fi
	if [ "$expansion" = 1 ]; then
		# A real airdrop of Expansion: the place it plans to drop at, then the plane, then the container. The
		# plane flies at 250 m/s, so the place is checked first: the drop takes the target marker away. The
		# probe prints the id of the plane, so the markers of this airdrop are "p<id>" and "w<id>", and the
		# airdrops of Expansion's own missions (which run on this map too) cannot pass these checks.
		aids "Airdrop crates" >"$work/crates.before"
		s=0
		touch "$tree/profiles/dzo_probe/expairdrop"
		for i in $(seq 20); do
			grep -q 'DZO-PROBE airdrop expansion at ' "$script" && break
			sleep 3
		done
		xz expansion || s=1
		pid=$(afield 'expansion at' plane)
		[ -n "$pid" ] || s=1
		verdict "expansion: the probe started an airdrop at ${x:-?} ${z:-?} (plane $pid)" $s
		s=1
		seen_target=0
		for i in $(seq 20); do
			m=$(aid "Airdrop targets" "p$pid")
			[ -n "$m" ] && seen_target=1 && break
			sleep 3
		done
		# The planned position is no object, so the mod reports it itself, for operators: a crate brings the best
		# loot of the map. dzo's rule for the layer says the same, and a site can change it with a rule of its own.
		[ "$seen_target" = 1 ] && [ -n "$(atp "Airdrop targets" "$x" "$z")" ] && [ "$(jq -r '.visibility' <<<"$m")" = operator ] && s=0
		[ "$s" = 0 ] || atm "Airdrop targets" >&2
		verdict "expansion: the planned drop position is an Airdrop target marker at the place of the plane, for operators" $s
		s=1
		for i in $(seq 40); do
			[ -n "$(aid "Airdrop planes" "w$pid")" ] && s=0 && break
			sleep 3
		done
		verdict "expansion: the plane is on the map" $s
		s=0
		amoves "Airdrop planes" "w$pid" || s=1
		verdict "expansion: the plane moves ($a -> $b)" $s
		s=0
		anewat "Airdrop crates" "$work/crates.before" "$x" "$z" 20 300 || s=1
		verdict "expansion: the container is on the map at the drop place (crate ${id:-?})" $s
		s=1
		[ "$seen_target" = 1 ] && agoneat "Airdrop targets" "$x" "$z" 120 && s=0
		verdict "expansion: the planned drop position is gone after the drop" $s
		s=1
		for i in $(seq 80); do
			[ -z "$(aid "Airdrop planes" "w$pid")" ] && s=0 && break
			sleep 3
		done
		verdict "expansion: the plane is gone when it leaves the map" $s
	fi
}

# server_tests: needs the server, dzo serve and the probe, no client.
server_tests() {
# Motorbike is not a Car, dzo-admin keeps a registry for it.
# The world already has motorbikes of the economy: the probe's is the id that is new.
vl() { "$work/dzo" vehicle list t1 --config "$work/config.yaml" --token-file "$work/api.token"; }
waitfor 120 "[ -d '$tree/profiles/dzo_probe' ] && '$work/dzo' vehicle list t1 --config '$work/config.yaml' --token-file '$work/api.token' >/dev/null 2>&1" # the probe and the mod are up
# The airdrops come first: a plane of either mod is on the map only for minutes, and a run that loads a mod with its
# own world content (Deer Isle) can fail later for a reason that has nothing to do with the airdrop.
if [ "$deerisle" = 1 ] || [ "$expansion" = 1 ]; then
	airdrop_tests
fi
vl | awk '$2 == "motorbike" {print $1}' | sort >"$work/bikes.before"
touch "$tree/profiles/dzo_probe/bike"
s=0
bike=
for _ in $(seq 20); do
	bike=$(vl | awk '$2 == "motorbike" && /Motorbike_01_Blue/ {print $1}' | sort | comm -13 "$work/bikes.before" - | head -1)
	[ -n "$bike" ] && break
	sleep 3
done
[ -n "$bike" ] || s=1
verdict "motorbike: listed with kind motorbike" $s
s=0
"$work/dzo" vehicle repair t1 "$bike" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
verdict "motorbike: repair" $s
s=0
"$work/dzo" vehicle repair t1 "$bike" --scope missing --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
verdict "motorbike: add missing parts" $s
# A move puts it on the ground at the target and it stays there: as high as a bike spawned next to it, undamaged.
# This is the server's view only; that a client sees the bike there needs a look in the game.
bikeat() { curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r --arg id "$1" ".[] | select(.id == \$id) | $2"; }
s=0
"$work/dzo" vehicle spawn t1 Motorbike_01_Blue --x 7583 --z 7500 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
refbike=
for _ in $(seq 20); do
	refbike=$(curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r '[.[] | select(.kind == "motorbike" and (.x - 7583 | fabs) < 5 and (.z - 7500 | fabs) < 5)][0].id // empty')
	[ -n "$refbike" ] && break
	sleep 3
done
[ -n "$refbike" ] || s=1
"$work/dzo" vehicle move t1 "$bike" --x 7580 --z 7500 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
# The list comes with the result of a vehicle command (dzo-admin 0.13.2), not with the next report.
atonce=$(bikeat "$bike" .x)
waitfor 30 "[ \"\$(curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -r --arg id '$bike' '.[] | select(.id == \$id and (.x - 7580 | fabs) < 2 and (.z - 7500 | fabs) < 2) | .id')\" = '$bike' ]" || s=1
verdict "motorbike: move" $s
s=1
awk -v x="$atonce" 'BEGIN{d = x - 7580; exit !(x != "" && d < 2 && d > -2)}' && s=0
verdict "motorbike: the list has the new place with the result of the move (x $atonce)" $s
sleep 20 # long enough to fall through the ground or be removed
y=$(bikeat "$bike" .y) refy=$(bikeat "$refbike" .y) health=$(bikeat "$bike" .health)
s=1
awk -v y="$y" -v r="$refy" -v h="$health" 'BEGIN{d = y - r; if (d < 0) d = -d; exit !(y != "" && r != "" && d < 2 && h > 0.9)}' && s=0
verdict "motorbike: after the move it stands on the ground (y $y, a spawned bike $refy, health $health)" $s
"$work/dzo" vehicle delete t1 "$refbike" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
s=0
"$work/dzo" vehicle flip t1 "$bike" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
verdict "motorbike: flip" $s
s=0
"$work/dzo" vehicle delete t1 "$bike" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
atonce=$(bikeat "$bike" .id)
waitfor 30 "! '$work/dzo' vehicle list t1 --config '$work/config.yaml' --token-file '$work/api.token' | grep -q '^$bike '" || s=1
verdict "motorbike: delete" $s
s=0
[ -z "$atonce" ] || s=1
verdict "motorbike: the list is without it with the result of the delete" $s
# On top of what stands there, not in it (Chernarus): at 6020/8500 a surface is 2 m above the terrain, a bike spawned at
# the terrain height fell through the world; at 6000/7880 one is 3.8 m above it, a bike moved there ended up beneath.
# Motorbike_01_Red: its lifetime in types.xml is hours, the economy deletes a Motorbike_01_Blue left alone within a minute.
s=0
"$work/dzo" vehicle spawn t1 Motorbike_01_Red --x 6020 --z 8500 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
sleep 20
y=$(curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r '[.[] | select(.type == "Motorbike_01_Red")][0].y // empty')
awk -v y="$y" 'BEGIN{exit !(y != "" && y > 325 && y < 327)}' || s=1
verdict "motorbike: spawned on the object at the point (y $y, its top 325.96)" $s
s=0
bike=$(curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r '[.[] | select(.type == "Motorbike_01_Red")][0].id // empty')
"$work/dzo" vehicle move t1 "$bike" --x 6000 --z 7880 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
sleep 20
y=$(bikeat "$bike" .y)
awk -v y="$y" 'BEGIN{exit !(y != "" && y > 304 && y < 306)}' || s=1
verdict "motorbike: moved on top of the object at the point (y $y, its top 305.06)" $s
"$work/dzo" vehicle delete t1 "$bike" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true

# The placement checks of a wheeled vehicle, on the flat open field and on the hillside the probe finds (no spot is
# hardcoded): a move has to leave the vehicle on the ground there, and a flip has to keep it there, a toppled one has
# to stand up again and a sunk one has to come back out of the ground (check_vehicle_placement and the two after it).
# Motorbike_01_Red: dzo raises the lifetime of a spawned vehicle to a day of game time, so the economy does not take
# it while the checks run.
read -r pfx pfz <<<"$(flatspot)"
s=0
[ -n "$pfx" ] || s=1
verdict "vanilla motorbike: the probe found a flat field ($pfx $pfz)" $s
read -r psx psz <<<"$(slopespot)"
s=0
[ -n "$psx" ] || s=1
verdict "vanilla motorbike: the probe found a slope ($psx $psz)" $s
if [ -n "$pfx" ] && [ -n "$psx" ]; then
	s=0
	"$work/dzo" vehicle spawn t1 Motorbike_01_Red --x "$((pfx + 40))" --z "$pfz" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
	pbike=$(vid Motorbike_01_Red "$((pfx + 40))" "$pfz")
	[ -n "$pbike" ] || s=1
	verdict "vanilla motorbike: spawned at the flat field (id $pbike)" $s
	if [ -n "$pbike" ]; then
		# Each check leaves the bike where it was put, so the topple and the sink work on the place of the check
		# before them.
		check_vehicle_placement "vanilla motorbike on flat ground" Motorbike_01_Red "$pbike" "$((pfx + 20))" "$pfz"
		check_toppled_bike_flip "vanilla motorbike toppled" Motorbike_01_Red "$pbike" "$((pfx + 20))" "$pfz"
		check_underground_flip "vanilla motorbike sunk" Motorbike_01_Red "$pbike" "$((pfx + 20))" "$pfz"
		check_vehicle_placement "vanilla motorbike on a slope" Motorbike_01_Red "$pbike" "$psx" "$psz" 1
		"$work/dzo" vehicle delete t1 "$pbike" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
	fi
fi
# The ATV of the Deer Isle mod, only when that mod is on the server (its class does not exist otherwise).
[ "$deerisle" = 1 ] && deerisle_atv_tests

# A vehicle that dzo spawns lives at least a day of game time, so that the economy does not take it while players are
# online; a class whose types.xml lifetime is longer keeps that lifetime, because only a shorter one is raised.
s=0
"$work/dzo" vehicle spawn t1 OffroadHatchback --x 7490 --z 7490 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
life=$(vlife OffroadHatchback 7490 7490)
awk -v m="$life" 'BEGIN{exit !(m != "" && m == 86400)}' || s=1
[ "$s" = 0 ] || echo "lifetime of a spawned OffroadHatchback: '$life' (types.xml has 3)" >&2
verdict "spawn vehicle: a short lifetime is raised to a day (max $life)" $s
s=0
"$work/dzo" vehicle spawn t1 Offroad_02 --x 7510 --z 7490 --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
life=$(vlife Offroad_02 7510 7490)
awk -v m="$life" 'BEGIN{exit !(m != "" && m == 3888000)}' || s=1
[ "$s" = 0 ] || echo "lifetime of a spawned Offroad_02: '$life' (types.xml has 3888000 here)" >&2
verdict "spawn vehicle: a longer lifetime of types.xml stays (max $life)" $s

# Boats (1.30): BoatScript is not a Car either. Spawned in the water off the coast west of Chernogorsk (far out at
# sea, at z 300, the server removed them within seconds), they must be listed as kind
# boat, floating at the water (not on the seabed), and be repaired, flipped, moved and deleted like a car.
# yof reads the height a boat is reported at.
# Known issue: in test-client runs, a vanilla boat and a Truck_01 can disappear 10-20 s after a flip or a spawn
# while a client is near; cause unknown (in the game the truck was seen to bounce, not to vanish). See the vehicle
# review plan, Task 4 (docs/superpowers/plans/2026-12-11-vehicle-review.md on branch test/more-e2e). The verdicts
# stay red, which is the honest result; move and delete run on a new boat.
boat_checks() {
	local class=$1 label=$2 x=$3 z=$4 id='' y
	s=0
	"$work/dzo" vehicle spawn t1 "$class" --x "$x" --z "$z" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
	for _ in $(seq 20); do
		id=$(vjson | jq -r --arg c "$class" --argjson x "$x" '[.[] | select(.type == $c and .kind == "boat" and (.x - $x | fabs) < 5)][0].id // empty')
		[ -n "$id" ] && break
		sleep 3
	done
	[ -n "$id" ] || s=1
	verdict "$label: spawned and listed with kind boat" $s
	[ -n "$id" ] || return 0
	y=$(vjson | jq -r --arg id "$id" '.[] | select(.id == $id) | .y')
	s=1
	awk -v y="$y" 'BEGIN{exit !(y > -3 && y < 3)}' && s=0
	verdict "$label: floats on the water (y $y)" $s
	s=0
	"$work/dzo" vehicle repair t1 "$id" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	"$work/dzo" vehicle repair t1 "$id" --scope missing --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	verdict "$label: repair" $s
	# The probe's view (vprobe: clearance tilt, nothing when the boat is gone) before the flip and a moment after it,
	# printed when the check fails: no line is a deleted boat, a clearance far below zero a sunk one, an other x/z a thrown one.
	local p0 p1 p5
	p0=$(vprobe "$class" "$x" "$z")
	s=0
	"$work/dzo" vehicle flip t1 "$id" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	verdict "$label: flip" $s
	p1=$(vprobe "$class" "$x" "$z") # the probe takes a few seconds to answer
	sleep 2
	p5=$(vprobe "$class" "$x" "$z")
	y=$(vjson | jq -r --arg id "$id" '.[] | select(.id == $id) | .y')
	s=1
	awk -v y="$y" 'BEGIN{exit !(y > -3 && y < 3)}' && s=0
	[ "$s" = 0 ] || echo "$label vprobe (clearance tilt): before the flip '$p0', after '$p1', later '$p5'; listed: $(vjson | jq -c --arg id "$id" '[.[] | select(.id == $id)]')" >&2
	verdict "$label: after the flip it floats on the water (y $y; vprobe before '$p0', after '$p1', later '$p5')" $s
	# The boat of the flip check is gone by now (known issue); move and delete work on a new boat.
	"$work/dzo" vehicle spawn t1 "$class" --x "$x" --z "$z" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
	id=
	for _ in $(seq 20); do
		id=$(vjson | jq -r --arg c "$class" --argjson x "$x" '[.[] | select(.type == $c and .kind == "boat" and (.x - $x | fabs) < 5)][0].id // empty')
		[ -n "$id" ] && break
		sleep 3
	done
	s=0
	[ -n "$id" ] || s=1
	"$work/dzo" vehicle move t1 "$id" --x "$((x + 150))" --z "$z" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
	waitfor 30 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -e --arg id '$id' '.[] | select(.id == \$id and .x > $x + 140)' >/dev/null" || s=1
	verdict "$label: move" $s
	y=$(vjson | jq -r --arg id "$id" '.[] | select(.id == $id) | .y')
	s=1
	awk -v y="$y" 'BEGIN{exit !(y > -3 && y < 3)}' && s=0
	verdict "$label: after the move it floats on the water (y $y)" $s
	s=0
	"$work/dzo" vehicle delete t1 "$id" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	waitfor 30 "! '$work/dzo' vehicle list t1 --config '$work/config.yaml' --token-file '$work/api.token' | grep -q '^$id '" || s=1
	verdict "$label: delete" $s
}
boat_checks Boat_01_Orange "boat (vanilla Boat_01)" 4298 1811
if [ "$expansion" = 1 ]; then
	boat_checks ExpansionZodiacBoat_Orange "boat (Expansion Zodiac)" 4298 1811
fi

# Missing parts: bare cars (as the economy leaves them) get their parts, the headlights in both slots and the battery.
touch "$tree/profiles/dzo_probe/bare"
s=0
waitfor 60 "[ \$('$work/dzo' vehicle list t1 --config '$work/config.yaml' --token-file '$work/api.token' | awk '\$3 ~ /^(Offroad_02|Hatchback_02|CivilianSedan|OffroadHatchback)\$/ && \$4 > 7390 && \$4 < 7440' | wc -l) = 4 ]" || s=1
verdict "repair: the bare cars are listed" $s
for id in $(vl | awk '$3 ~ /^(Offroad_02|Hatchback_02|CivilianSedan|OffroadHatchback)$/ && $4 > 7390 && $4 < 7440 {print $1}'); do
	"$work/dzo" vehicle repair t1 "$id" --scope missing --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
done
verdict "repair: add missing parts to the bare cars" $s
sleep 2
touch "$tree/profiles/dzo_probe/parts"
waitfor 20 "grep -q 'DZO-PROBE parts bare' '$script'" || true
sleep 4
for car in Offroad_02 Hatchback_02 CivilianSedan OffroadHatchback; do
	s=0
	line=$(grep "DZO-PROBE parts bare $car " "$script" | tail -1 || true)
	[ "$(grep -o 'HeadlightH7' <<<"$line" | wc -l || true)" = 2 ] || s=1
	grep -Eq 'CarBattery|TruckBattery' <<<"$line" || s=1
	[ "$s" = 0 ] || echo "$line" >&2
	verdict "repair: $car has both headlights and the battery" $s
done

# A vehicle spawned on the map comes with its parts.
s=0
"$work/dzo" vehicle spawn t1 Offroad_02 --x 7600 --z 7600 --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
verdict "spawn vehicle: at a position" $s
touch "$tree/profiles/dzo_probe/parts"
sleep 5
s=0
line=$(grep "DZO-PROBE parts spawned Offroad_02 " "$script" | tail -1 || true)
[ "$(grep -o 'HeadlightH7' <<<"$line" | wc -l)" = 2 ] && grep -q 'CarBattery' <<<"$line" || s=1
[ "$s" = 0 ] || echo "$line" >&2
verdict "spawn vehicle: with both headlights and the battery" $s

# A repair fills the battery too. The game lowers the energy that a battery stores with its damage, so the
# charge comes after the repair of its health: the probe's car has a battery at 20 % of its damaged maximum and
# half of its health, and it must be at 1.00 afterwards (a charge before the repair would stay below full).
s=0
touch "$tree/profiles/dzo_probe/battery"
waitfor 60 "grep -q 'DZO-PROBE battery made CivilianSedan charge=' '$script'" || s=1
# the probe reports the charge it set: a car without a battery would not do (it says so on that line)
made=$(grep 'DZO-PROBE battery made CivilianSedan charge=' "$script" | tail -1 || true)
if [ -n "$made" ]; then
	mc=$(sed -n 's/.*charge=\([0-9.]*\).*/\1/p' <<<"$made")
	mh=$(sed -n 's/.*health=\([0-9.]*\).*/\1/p' <<<"$made")
	awk -v c="$mc" -v h="$mh" 'BEGIN{exit !(c > 0.1 && c < 0.3 && h > 0.4 && h < 0.6)}' || s=1
fi
[ "$s" = 0 ] || echo "battery made: '$made'" >&2
verdict "battery: the probe made a car with a battery at 20 % (${made#*DZO-PROBE })" $s
battery=
for _ in $(seq 20); do
	battery=$(vl | awk '$3 == "CivilianSedan" && $4 > 7695 && $4 < 7705 {print $1}' | head -1)
	[ -n "$battery" ] && break
	sleep 3
done
s=0
[ -n "$battery" ] || s=1
verdict "battery: the car is listed" $s
if [ -n "$battery" ]; then
	s=0
	"$work/dzo" vehicle repair t1 "$battery" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
	verdict "battery: repair" $s
	touch "$tree/profiles/dzo_probe/charge"
	waitfor 60 "grep -q 'DZO-PROBE battery after CivilianSedan' '$script'" || true
	line=$(grep 'DZO-PROBE battery after CivilianSedan ' "$script" | tail -1 || true)
	s=1
	grep -q 'charge=1.00' <<<"$line" && grep -q 'health=1.00' <<<"$line" && s=0
	[ "$s" = 0 ] || echo "battery after the repair: '$line'" >&2
	verdict "battery: full after the repair (${line#*DZO-PROBE })" $s
fi

# The probe reports the clearance and the tilt of the vehicles: a spawned car stands on the ground.
s=0
"$work/dzo" vehicle spawn t1 OffroadHatchback --x 7600 --z 7650 --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
sleep 10
vp=$(vprobe OffroadHatchback 7600 7650)
awk -v v="$vp" 'BEGIN{split(v, a, " "); exit !(v != "" && a[1] > -0.3 && a[1] < 0.5 && a[2] < 20)}' || s=1
[ "$s" = 0 ] || echo "clearance tilt: '$vp'" >&2
verdict "probe: a spawned car stands on the ground (clearance tilt $vp)" $s

# Truck_01 on a road: a flip put it a metre above the ground and it bounced over again.
s=0
touch "$tree/profiles/dzo_probe/road"
waitfor 30 "grep -q 'DZO-PROBE road [0-9]' '$script'" || s=1
line=$(grep 'DZO-PROBE road [0-9]' "$script" | tail -1 || true)
# the probe's road point: flat road, the road surface 0.1 to 1 m above the ground; the check asserts that again here
tx=$(awk '{print $6}' <<<"$line") tz=$(awk '{print $7}' <<<"$line")
awk -v l="$line" 'BEGIN{n = split(l, f, " "); sy = f[n-1]; ry = f[n]; sub(/surface=/, "", sy); sub(/road=/, "", ry); exit !(n > 7 && ry - sy > 0.1)}' || s=1
[ "$s" = 0 ] || echo "$line" >&2
verdict "truck: the test point is on a road (the road surface is above the ground: ${line#*DZO-PROBE })" $s
s=0
[ -n "$tx" ] && "$work/dzo" vehicle spawn t1 Truck_01_Covered --x "$tx" --z "$tz" --config "$work/config.yaml" --token-file "$work/api.token" | grep -q ok || s=1
tid=
sleep 5 # the game assigns the persistent id a moment after the spawn: take the id after that
[ -n "$tx" ] && tid=$(vid Truck_01_Covered "$tx" "$tz")
[ -n "$tid" ] || s=1
verdict "truck: spawned on the road" $s
if [ -n "$tid" ]; then
	sleep 8
	vp0=$(vprobe Truck_01_Covered "$tx" "$tz" 15)
	"$work/dzo" vehicle flip t1 "$tid" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
	sleep 7
	vp=$(vprobe Truck_01_Covered "$tx" "$tz" 15)
	s=1
	awk -v v="$vp" 'BEGIN{split(v, a, " "); exit !(v != "" && a[2] < 20)}' && s=0
	verdict "truck: upright 10 s after a flip on a road (clearance tilt '$vp', before the flip '$vp0')" $s
	sleep 7
	vp=$(vprobe Truck_01_Covered "$tx" "$tz" 15)
	s=1
	awk -v v="$vp" 'BEGIN{split(v, a, " "); exit !(v != "" && a[2] < 20)}' && s=0
	moved=$(awk -v v="$vp" -v x="$tx" -v z="$tz" 'BEGIN{split(v, a, " "); if (v == "") print "?"; else printf "%.1f", sqrt((a[3]-x)^2 + (a[4]-z)^2)}')
	[ "$s" = 0 ] || { echo "truck $tid listed: $(vjson | jq -c --arg id "$tid" '[.[] | select(.id == $id)]')" >&2; grep "DZO-PROBE vehicle Truck_01_Covered " "$script" | tail -3 >&2; }
	verdict "truck: still upright 20 s after the flip (clearance tilt x z '$vp'; moved $moved m from the spawn point)" $s
	"$work/dzo" vehicle delete t1 "$tid" --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || true
fi
if [ "$expansion" = 1 ]; then
	heli_checks
fi

# More than a stack holds is more stacks, on the ground at a position.
s=0
"$work/dzo" player spawn t1 Nail --qty 500 --x 7450 --z 7450 --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || s=1
verdict "spawn item: at a position" $s
touch "$tree/profiles/dzo_probe/ground"
sleep 5
s=0
line=$(grep 'DZO-PROBE ground Nail' "$script" | tail -1 || true)
case $line in *'quantity=500'*) ;; *) s=1 ;; esac
case $line in *'stacks=1 '*) s=1 ;; esac
[ "$s" = 0 ] || echo "$line" >&2
verdict "spawn item: 500 nails are several stacks that add up" $s

# Quantity: default leaves what the game makes, max is one full stack, a number goes to SetQuantity (0 is
# empty, and no item at all for a class that cannot exist empty).
for q in "Canteen default" "Pot max" "WaterBottle 0" "Rag 0" "Nail 5" "Ammo_556x45 3"; do
	read -r -a args <<<"$q"
	set -- "${args[@]}"
	"$work/dzo" player spawn t1 "$1" --qty "$2" --x 7460 --z 7460 --config "$work/config.yaml" --token-file "$work/api.token" >/dev/null || echo "spawn $q refused" >&2
done
sleep 4
touch "$tree/profiles/dzo_probe/items"
sleep 6
items=$(grep 'DZO-PROBE items 7460' "$script" | tail -1 || true)
n() { grep -o " $1=[0-9.]*/[0-9]*" <<<"$items" | wc -l || true; }
has() { grep -q " $1 " <<<"$items "; }
s=0; has 'Canteen=1000/1000' || s=1
verdict "spawn item: quantity default leaves a canteen full" $s
s=0; has 'Pot=2000/2000' || s=1
verdict "spawn item: quantity max fills a pot" $s
s=0; has 'WaterBottle=0/1000' || s=1
verdict "spawn item: quantity 0 makes a water bottle empty" $s
s=0; [ "$(n Rag)" = 0 ] || s=1
verdict "spawn item: quantity 0 of a rag is no item at all" $s
s=0; has 'Nail=5/99' || s=1
verdict "spawn item: quantity 5 of nails" $s
s=0; [ "$(n Ammo_556x45)" = 3 ] || s=1
[ "$s" = 0 ] || echo "$items" >&2
verdict "spawn item: quantity 3 of ammo with a stack size of 1 is three items" $s

# Central Economy events are found by the class of their object: a plain building object (no script class of its
# own, like the wrecks the events place) is a marker when a watch rule selects its class, wildcards included.
touch "$tree/profiles/dzo_probe/event"
ev() { curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/events"; }
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q 'Police cars'" || s=1
verdict "event object: the police car wreck is a marker of its layer" $s
s=0
mk | grep -o '{[^{}]*"layer":"Police cars"[^{}]*}' | grep -q '"icon":"car"' || s=1
verdict "event object: with the icon of the layer" $s
s=0
waitfor 40 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -o '{[^{}]*\"layer\":\"Police cars\"[^{}]*}' | grep -Eq '\"x\":7500[,.}]'" || s=1 # the server's own police events are markers too
verdict "event object: at the place of the wreck" $s

# A dynamic gas zone (as a thrown M18 smoke grenade makes it) is an event with the size of the zone.
touch "$tree/profiles/dzo_probe/gas"
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/events | grep -q '\"x\":73[0-9][0-9],[^}]*\"effect_area\"'" || s=1
verdict "gas zone: reported as an event at the place it was thrown" $s
s=0
ev | grep -o '"x":73[0-9][0-9][^}]*' | grep -q '"radius":120' || s=1
[ "$s" = 0 ] || ev >&2
verdict "gas zone: with the radius of the zone (120 m)" $s

# A territory flag is a marker of the Flags layer for operators: the icon, the place, and the refresher time left as ttl.
touch "$tree/profiles/dzo_probe/flag"
fl() { mkl "Flags"; }
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"layer\":\"Flags\"'" || s=1
verdict "flag: a territory flag is a marker of the Flags layer" $s
s=0
fl | grep -q '"icon":"flag"' && fl | grep -Eq '"x":76[0-9][0-9]' && fl | grep -Eq '"visibility":"operator"' || s=1
[ "$s" = 0 ] || fl >&2
verdict "flag: with the flag icon, at its place, for operators" $s
s=0
fl | grep -Eq '"ttl":1[67][0-9]{5}' || s=1
verdict "flag: the ttl is the refresher time left (about 20 days)" $s
s=0
curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/layers" | grep -o '{[^{}]*"name":"Flags"[^{}]*}' | grep -q '"visibility":"operator"' || s=1
verdict "flag: the Flags layer is defined for operators" $s
# Raising the flag (API, CLI and the map's menu all end in this command) fills the timer: 40 days.
fid=$(fl | sed -n 's/.*"id":"\(f[0-9.-]*\)".*/\1/p' | head -1)
s=0
"$work/dzo" flag raise t1 "$fid" --config "$work/config.yaml" --token-file "$work/api.token" 2>&1 | grep -q ok || s=1
verdict "flag: raise ($fid) is carried out" $s
s=1
for i in $(seq 1 13); do fl | grep -Eq '"ttl":3[34][0-9]{5}' && { s=0; break; }; sleep 3; done
verdict "flag: after raise the timer is full (40 days)" $s
s=0
out=$("$work/dzo" flag raise t1 f0.0.0.0 --config "$work/config.yaml" --token-file "$work/api.token" 2>&1) && s=1
echo "$out" | grep -qi 'flag not found' || { s=1; echo "$out" >&2; }
verdict "flag: raise of an unknown flag is refused" $s
# The base actions of a flag (dzo-admin 0.10.0, the hello feature base_actions): charge the codelocks inside
# its radius, and destroy everything inside it. Both work on every flag: the radius is the size of an
# Expansion territory when the flag holds one, else the refresher radius the game itself uses, 60 m. The
# probe puts a codelock (its battery at a fifth) 6 m from the flag above, and it puts a plain flag at 7650
# 7650 with a crate 2 m and a car without crew 20 m away.
s=0
touch "$tree/profiles/dzo_probe/codelock"
waitfor 60 "grep -q 'DZO-PROBE codelock: lock .* battery .* energy 20%' '$script'" || s=1
[ "$s" = 0 ] || grep 'DZO-PROBE codelock' "$script" >&2
verdict "charge: the probe put a codelock with a battery (a fifth) next to the flag" $s
s=0
fl | grep -q '"k":"radius","v":"60"' || s=1
verdict "charge: a flag without a territory has the refresher radius (60 m)" $s
s=0
out=$(dzo flag charge t1 "$fid" 2>&1) || s=1
grep -q 'ok: charged 1 batteries; 0 codelocks without battery' <<<"$out" || { s=1; echo "$out" >&2; }
verdict "charge: the codelock of the flag is filled and counted" $s

# Destroy: the confirmation is the territory name, or the id of a flag without a territory. A wrong one
# destroys nothing; the right one answers with the number of objects and deletes them in batches, the flag
# last. A car without crew inside the radius goes (the probe's), a car with crew stays (checked below, with a
# client); the feed reports the end of it.
s=0
touch "$tree/profiles/dzo_probe/destroyflag"
# The flag and the car come with the next marker syncs and the next vehicle list: both are waited for, so that a
# slow sync is not a failure.
dfid=
for _ in $(seq 20); do
	dfid=$(fl | jq -r 'select((.x - 7650 | fabs) < 5) | .id' | head -1)
	[ -n "$dfid" ] && break
	sleep 3
done
dcar=
for _ in $(seq 20); do
	dcar=$(vl | awk '$4 > 7640 && $4 < 7660 && $5 > 7660 && $5 < 7680 {print $1}' | head -1)
	[ -n "$dcar" ] && break
	sleep 3
done
[ -n "$dfid" ] && [ -n "$dcar" ] || s=1
[ "$s" = 0 ] || echo "destroyflag: flag '$dfid' car '$dcar'" >&2
verdict "destroy: the probe's plain flag ($dfid) has a car without crew ($dcar) in its radius" $s
s=0
out=$(dzo flag destroy t1 "$dfid" --confirm "not the id" 2>&1) && s=1
grep -q 'confirm does not match the flag id' <<<"$out" || { s=1; echo "$out" >&2; }
verdict "destroy: a wrong confirmation is refused by the API" $s
s=0
fl | grep -q '"id":"'"$dfid"'"' || s=1
verdict "destroy: a refused confirmation leaves the flag alone" $s
# With a client, a car with crew and the player inside the radius: the destroy leaves both. A delete of a car
# with crew crashes the 1.30 server (DZG-3111), and a player who is connected keeps their body.
crewcar=
if [ "$noclient" = 0 ]; then
	before=$(probe | sed -n 's/.*items=\([0-9]*\).*/\1/p')
	touch "$tree/profiles/dzo_probe/boardat"
	s=0
	waitfor 60 "grep -q 'DZO-PROBE boardat: ' '$script'" || s=1
	sleep 5
	crewcar=$(vl | awk '$4 > 7640 && $4 < 7660 && $5 > 7655 && $5 < 7670 {print $1}' | head -1)
	[ -n "$crewcar" ] || s=1
	verdict "destroy: the player sits in a car inside the radius ($crewcar)" $s
fi
s=0
out=$(dzo flag destroy t1 "$dfid" --confirm "$dfid" 2>&1) || s=1
dn=$(grep -o 'destroying [0-9]* objects' <<<"$out" | grep -o '[0-9]*' || true)
[ "${dn:-0}" -ge 3 ] || { s=1; echo "$out" >&2; }
verdict "destroy: confirmed by the flag's id, the answer counts the objects ($dn)" $s
s=0
# The marker of that flag, not any marker near its place: the car of the radius has a marker too, and the vehicle
# list reaches dzo a few seconds later than the map.
waitfor 120 "! curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"id\":\"$dfid\"'" || s=1
verdict "destroy: the flag is gone" $s
s=0
[ -z "$(vl | awk -v id="$dcar" '$1 == id')" ] || s=1
verdict "destroy: the car without crew inside the radius is gone" $s
s=0
waitfor 60 "grep -q '\"kind\":\"base_destroyed\"' '$work/events.jsonl'" || s=1
verdict "destroy: the event feed reports the destroyed base" $s
# The car with crew was taken on as a target and skipped when its turn came, so the feed counts one object
# less than the command answered with.
want=$dn
[ -z "$crewcar" ] || want=$((dn - 1))
s=0
grep -o '"kind":"base_destroyed"[^}]*' "$work/events.jsonl" | grep -q "\"object\":\"$want\"" || s=1
verdict "destroy: the feed counts the objects it deleted ($want of $dn)" $s
if [ "$noclient" = 0 ]; then
	s=0
	[ -n "$(vl | awk -v id="$crewcar" '$1 == id')" ] || s=1
	verdict "destroy: the car with crew inside the radius is kept" $s
	s=0
	after=$(probe | sed -n 's/.*items=\([0-9]*\).*/\1/p')
	[ "$before" = "$after" ] || s=1
	verdict "destroy: the connected player keeps their items ($before -> $after)" $s
	s=0
	probe | grep -q 'alive=1' || s=1
	verdict "destroy: the connected player is alive after the destroy" $s
fi
# Destroy and houses (dzo-admin 0.10.1): a rebuildable house inside the radius loses the parts players built
# on it and stays, and the lock of a bunker (DigitalCodeLock_Bunker, part of the map) stays too. The probe
# puts a house with two parts built, a bunker and a plain flag at 7300 7300.
s=0
touch "$tree/profiles/dzo_probe/destroyhouse"
waitfor 60 "grep -q 'DZO-PROBE destroyhouse: ' '$script'" || s=1
# The bunker makes its lock in its DeferredInit, after the probe's first line: the check line counts it.
touch "$tree/profiles/dzo_probe/destroyhousecheck"
waitfor 30 "grep -q 'DZO-PROBE destroyhouse after: ' '$script'" || s=1
line=$(grep 'DZO-PROBE destroyhouse after: ' "$script" | tail -1 || true)
grep -q 'house 1 built 2 bunker 1 lock 1$' <<<"$line" || { s=1; echo "$line" >&2; }
verdict "destroy house: the probe built two parts on a house next to a bunker with its lock" $s
s=0
hfid=
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"x\":731'" || s=1
hfid=$(fl | jq -r 'select((.x - 7310 | fabs) < 5 and (.z - 7310 | fabs) < 5) | .id' | head -1)
[ -n "$hfid" ] || s=1
out=$(dzo flag destroy t1 "$hfid" --confirm "$hfid" 2>&1) || { s=1; echo "$out" >&2; }
waitfor 120 "! curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"id\":\"$hfid\"'" || s=1
verdict "destroy house: the destroy of the flag ($hfid) ran to its end" $s
touch "$tree/profiles/dzo_probe/destroyhousecheck"
s=0
waitfor 30 "[ \$(grep -c 'DZO-PROBE destroyhouse after: ' '$script') -ge 2 ]" || s=1
line=$(grep 'DZO-PROBE destroyhouse after: ' "$script" | tail -1 || true)
grep -q 'house 1 built 0 ' <<<"$line" || { s=1; echo "$line" >&2; }
verdict "destroy house: the built parts are gone and the house stays" $s
s=0
grep -q 'bunker 1 lock 1$' <<<"$line" || { s=1; echo "$line" >&2; }
verdict "destroy house: the bunker and its lock stay" $s
# The experimental build does not always have the rebuilding of 1.30 yet (no rebuildable types, the tunnel is a plain house): then
# these checks are skipped, and dzo-admin must only stay quiet (the script log check above).
touch "$tree/profiles/dzo_probe/rebuild"
sleep 8
rebuilt_tests() {
# A rebuilt house (two parts built by the probe) is a marker of the "Rebuilt houses" layer for operators, with the parts, the
# weakest part and the time until decay wears it down (the part stays, at its floor: ttl = (health - floor) / rate).
rb() { mkl "Rebuilt houses"; }
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"layer\":\"Rebuilt houses\"'" || s=1
verdict "rebuilt: a rebuilt house is a marker of the Rebuilt houses layer" $s
s=0
rb | grep -q '"icon":"home"' && rb | grep -q '"source":"rebuilt"' && rb | grep -q '"visibility":"operator"' && rb | grep -Eq '"x":79[0-9][0-9]' || s=1
[ "$s" = 0 ] || { rb >&2; mk >&2; }
verdict "rebuilt: with the house icon, at its place, for operators" $s
s=0
rb | grep -Eq '"k":"parts","v":"2/[0-9]+"' && rb | grep -Eq '"k":"weakest","v":"[a-z0-9_]+ 100%"' && rb | grep -q '"k":"floor","v":"30%"' || s=1
[ "$s" = 0 ] || rb >&2
verdict "rebuilt: parts built, the weakest part and its decay floor" $s
s=0
rb | grep -Eq '"ttl":(17[34][0-9][0-9]|17500)' || s=1 # 17500 before the first tick of decay
[ "$s" = 0 ] || rb >&2
verdict "rebuilt: the ttl is the time until decay reaches the floor (70% of 25000 HP at 1 HP/s, a few ticks of decay in)" $s
s=0
curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/layers" | grep -o '{[^{}]*"name":"Rebuilt houses"[^{}]*}' | grep -q '"visibility":"operator"' || s=1
verdict "rebuilt: the Rebuilt houses layer is defined for operators" $s
# A built part of that house repaired through the action itself, as vanilla offers it to a player who stands
# there with a hammer and the materials it takes: the repair event names the part, the house and the house's
# id, which is the id of its marker, so dzo shows the repair on that house. It comes after the marker's props
# above, which read the weakest part at 100%: the repair damages the part first.
rid=$(rb | sed -n 's/.*"id":"\([^"]*\)".*/\1/p' | head -1)
rtype=$(rb | sed -n 's/.*"k":"type","v":"\([^"]*\)".*/\1/p' | head -1)
touch "$tree/profiles/dzo_probe/rebuildrepair"
s=0
waitfor 40 "grep -q 'DZO-PROBE rebuildrepair: .* hp ' '$script'" || s=1
# The event reaches dzo with the next sync of the mod's feed (ev counts the feed's kinds only further down, so
# these read the file).
waitfor 40 "grep -q '\"kind\":\"repair\"' '$work/events.jsonl'" || s=1
repairs=$(grep -c '"kind":"repair"' "$work/events.jsonl" || true)
rrep=$(grep '"kind":"repair"' "$work/events.jsonl" || true)
[ "$repairs" = 1 ] || s=1
grep -Eq '"object":"[a-z0-9_]+"' <<<"$rrep" || s=1
grep -qF "\"text\":\"$rtype\"" <<<"$rrep" || s=1
grep -qF "\"oid\":\"$rid\"" <<<"$rrep" || s=1
[ "$s" = 0 ] || { echo "$rrep" >&2; rb >&2; grep 'DZO-PROBE rebuildrepair' "$script" >&2; }
verdict "rebuilt: a repair of a house part is reported with the house's oid" $s
# And the repair did something: vanilla raises the zone by one health level, so the probe's own line has more
# health after the repair than before it.
rr=$(grep 'DZO-PROBE rebuildrepair: ' "$script" | grep ' hp ' | tail -1 || true)
before=$(sed -n 's/.* hp \([0-9.]*\) ->.*/\1/p' <<<"$rr")
after=$(sed -n 's/.* hp [0-9.]* -> \([0-9.]*\)\/.*/\1/p' <<<"$rr")
s=1
if [ -n "$before" ] && [ -n "$after" ]; then
	awk -v b="$before" -v a="$after" 'BEGIN{exit !(a > b)}' && s=0
fi
[ "$s" = 0 ] || grep 'DZO-PROBE rebuildrepair' "$script" >&2
verdict "rebuilt: the repair raised the part's health" $s
# A well, when the game has one that can be rebuilt (Land_WaterWell_Brick does in 1.30).
touch "$tree/profiles/dzo_probe/rebuildwell"
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"layer\":\"Rebuilt wells\"'" || s=1
verdict "rebuilt: a rebuilt well is a marker of the Rebuilt wells layer" $s
s=0
mkl "Rebuilt wells" | grep -q '"icon":"tint"' || s=1
verdict "rebuilt: a well has the tint icon" $s
# The holes of the tunnel entrances a rope ladder can be built on: marked for everybody, in another colour with a usable ladder.
tn() { mkl "Tunnel entrances" | grep -E '"x":80[0-9][0-9]' || true; }
touch "$tree/profiles/dzo_probe/tunnel"
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -Eq '\"layer\":\"Tunnel entrances\".*\"x\":80[0-9][0-9]'" || s=1
verdict "tunnel: an entrance without a ladder is marked" $s
s=0
tn | grep -q '"color":"#6b5b45"' && tn | grep -q '"k":"ladder","v":"none"' && tn | grep -q '"visibility":"viewer"' || s=1
[ "$s" = 0 ] || tn >&2
verdict "tunnel: in the plain colour, for everybody" $s
touch "$tree/profiles/dzo_probe/tunnelladder"
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers  | python3 -I -c 'import json,sys;sys.exit(0 if any(m.get(\"layer\")==\"Tunnel entrances\" and 7990<m[\"x\"]<8010 and {\"k\":\"ladder\",\"v\":\"usable\"} in m[\"props\"] for m in json.load(sys.stdin)) else 1)'" || s=1
verdict "tunnel: with a built ladder it says usable" $s
s=0
tn | grep -q '"color":"#2a8553"' || s=1
verdict "tunnel: and has the other colour" $s
}
if grep -q 'DZO-PROBE rebuild: type [A-Za-z]' "$script"; then
	rebuilt_tests
else
	echo "SKIP rebuilt houses and wells, tunnel entrances: this build has no rebuildable buildings"
fi
# A sandstorm is a thin area of two strengths and a centre marker with heading, speed and time left; everybody sees it.
sn() { mkl Sandstorm; }
touch "$tree/profiles/dzo_probe/storm"
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"id\":\"storm\"'" || s=1
verdict "sandstorm: an active storm has a centre marker" $s
s=0
sn | grep -q '"id":"storm"' && sn | grep -Eq '"k":"heading","v":"[NSEW]+ \([0-9]+°\)"' && sn | grep -Eq '"k":"speed","v":"[0-9]+ km/h"' && sn | grep -Eq '"k":"strength","v":"[0-9]+%"' && sn | grep -q '"source":"sandstorm"' && sn | grep -q '"visibility":"viewer"' || s=1
[ "$s" = 0 ] || sn | grep '"id":"storm"' >&2
verdict "sandstorm: the centre has heading, speed and strength, for everybody" $s
s=0
waitfor 90 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"shape\":\"polygon\".*\"source\":\"sandstorm\"'" || s=1 # the storm fades in over 30 s: its intensity grows from nothing
[ "$(sn | grep -c '"shape":"polygon".*"k":"band","v":"light"')" -ge 1 ] || s=1 # grep -c, not -q: pipefail turns the early exit into a failure
echo "sandstorm polygons: $(sn | grep -c '"shape":"polygon"')" >&2
verdict "sandstorm: the storm is an area of light (and heavy) rectangles" $s
touch "$tree/profiles/dzo_probe/stormstop"
s=0
waitfor 90 "! curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"layer\":\"Sandstorm\"'" || s=1
verdict "sandstorm: nothing is reported once the storm is over" $s
if [ "$expansion" = 1 ]; then
	touch "$tree/profiles/dzo_probe/territory"
	tr() { mk | grep -o '{[^{}]*"layer":"Territories"[^{}]*}'; }
	s=0
	waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"layer\":\"Territories\"'" || s=1
	verdict "territory: an Expansion territory is a marker of the Territories layer" $s
	s=0
	tr | grep -q '"label":"Probe Camp"' && tr | grep -q '"shape":"circle"' && tr | grep -Eq '"radius":[1-9]' && tr | grep -q '"visibility":"operator"' && tr | grep -q '"source":"territory"' || s=1
	[ "$s" = 0 ] || { tr >&2; mk >&2; }
	verdict "territory: a circle with the name, the radius of the territory, for operators" $s
	s=0
	mk | grep -q '"k":"territory","v":"Probe Camp"' || s=1
	verdict "territory: its flag names the territory" $s
	# The members of the territory: the owner the probe made, a player dzo adds by Steam ID (dzo derives the BI
	# GUID Expansion keys a member by), and the removal of both. A territory has no members without Expansion,
	# so this is Expansion only.
	tid=$(fl | jq -r 'select([.props[]? | select(.k == "territory" and .v == "Probe Camp")] | length > 0) | .id' | head -1)
	s=0
	[ -n "$tid" ] || s=1
	fl | jq -r --arg id "$tid" 'select(.id == $id) | .props[] | select(.k == "member") | .v' | grep -q ' 2 probe$' || s=1
	verdict "members: the marker names the owner of the territory ($tid, probe, rank 2)" $s
	s=0
	dzo flag members t1 "$tid" | grep -q '^owner *probe' || s=1
	verdict "members: dzo lists the owner" $s
	s=0
	dzo flag member-add t1 "$tid" 76561198000000042 | grep -q ok || s=1
	verdict "members: a player is added by Steam ID" $s
	s=0
	waitfor 40 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '76561198000000042'" || s=1
	verdict "members: the marker carries the new member, named by dzo" $s
	mguid=$(dzo flag members t1 "$tid" | awk '$1 == "member" {print $NF}' | head -1)
	s=0
	[ -n "${mguid:-}" ] || s=1
	verdict "members: the new member is listed with the BI GUID dzo derived ($mguid)" $s
	s=0
	out=$(dzo flag member-remove t1 "$tid" eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU= 2>&1) && s=1
	grep -q 'the owner cannot be removed' <<<"$out" || { s=1; echo "$out" >&2; }
	verdict "members: the owner cannot be removed" $s
	s=0
	dzo flag member-remove t1 "$tid" "$mguid" | grep -q ok || s=1
	waitfor 40 "! curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '76561198000000042'" || s=1
	verdict "members: a member is removed" $s
	# The destroy of a territory is confirmed with its name, exactly; the flag and its territory are gone after.
	s=0
	out=$(dzo flag destroy t1 "$tid" --confirm "probe camp" 2>&1) && s=1
	grep -q 'confirm does not match the territory name' <<<"$out" || { s=1; echo "$out" >&2; }
	verdict "territory destroy: the name has to match exactly" $s
	s=0
	out=$(dzo flag destroy t1 "$tid" --confirm "Probe Camp" 2>&1) || s=1
	grep -q 'destroying [0-9]* objects' <<<"$out" || { s=1; echo "$out" >&2; }
	verdict "territory destroy: the name of the territory starts it" $s
	s=0
	waitfor 120 "! curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"id\":\"$tid\"'" || s=1
	verdict "territory destroy: the flag is gone" $s
	s=0
	waitfor 60 "! curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q '\"source\":\"territory\"'" || s=1
	verdict "territory destroy: the territory is gone" $s
fi
# The game events of the event feed, made by the probe without a player (characters without an identity). A run with
# Deer Isle leaves them out: the probe's victim classes are the survivors of that mod then, and their collision ends
# the server on a map that is not their own (a crash of the mod, not of dzo; see docs/development.rst).
if [ "$deerisle" = 1 ]; then
	echo "SKIP event feed: the survivors of Deer Isle end the server on a map that is not their own"
fi
if [ "$deerisle" = 0 ]; then
touch "$tree/profiles/dzo_probe/feed"
waitfor 40 "grep -q 'DZO-PROBE feed: done' '$script'" || true
sleep 8 # the events reach dzo with the next syncs
ev() { grep -cE "$1" "$work/events.jsonl" || true; }
s=0; [ "$(ev '"kind":"kill".*"weapon":"M4-A1","distance":(99|100|101)')" -ge 1 ] || s=1
verdict "event feed: a rifle kill with weapon and distance" $s
s=0; [ "$(ev '"kind":"death".*"has_pos":true,"x":705.*"cause":"self"')" -ge 1 ] || s=1
verdict "event feed: a death without a killer is self" $s
s=0; [ "$(ev '"kind":"build".*"object":"wall_base_down".*"text":"Fence"')" = 1 ] || s=1
verdict "event feed: building a fence part" $s
s=0; [ "$(ev '"kind":"dismantle".*"object":"wall_wood_down"')" = 1 ] || s=1
verdict "event feed: dismantling a fence part" $s
s=0; [ "$(ev '"kind":"destroy".*"object":"wall_base_down"')" = 1 ] && [ "$(ev '"kind":"destroy".*"object":"wall_wood_down"')" = 0 ] || s=1
verdict "event feed: a raid is one destroy, the parts that fall with it are not reported" $s
s=0; [ "$(ev '"kind":"flag_raised"')" = 1 ] && [ "$(ev '"kind":"flag_lowered"')" = 1 ] || s=1
verdict "event feed: a flag raised and lowered" $s
# A flag kit built by the probe at 7250 7200 with the identity-less character: every part's build event
# names the flag's own id, and that id is the id of the Flags marker at the kit's place. dzo records a
# builder by it, so an event without it (or with an id no marker has) makes a base nobody finds.
fev() { grep '"kind":"build"' "$work/events.jsonl" | grep '"text":"TerritoryFlag"'; }
foid=$(fev | grep -o '"oid":"[^"]*"' | sed -e 's/^"oid":"//' -e 's/"$//' | sort -u || true)
s=1
if [ "$(fev | wc -l)" -ge 1 ] && [ "$(fev | grep -c '"oid":"' || true)" = "$(fev | wc -l)" ] && [ "$(printf '%s\n' "$foid" | grep -c . || true)" = 1 ]; then
	# The markers come with their own sync, a little after the events.
	for _ in $(seq 10); do fl | grep -F "\"id\":\"$foid\"" | grep -Eq '"x":72[45][0-9]' && { s=0; break; }; sleep 3; done
fi
[ "$s" = 0 ] || { fev >&2; fl >&2; }
verdict "event feed: a flag part build carries the flag's oid" $s
if [ "$expansion" = 1 ]; then
	s=0; [ "$(ev '"kind":"kill".*"target_name":"AI \\"[^"\\]+\\"( \([A-Za-z ]+\))?".*"target_ai":true')" -ge 1 ] || s=1
	[ "$s" = 0 ] || grep '"target_ai"' "$work/events.jsonl" >&2
	verdict "event feed: an Expansion AI victim is named, AI \"Name\" (Faction), without a raw string key" $s
fi
fi
if [ "$expansion" = 1 ]; then
	garage_tests
	keys_tests
else
	nokeys_tests
fi
# Stashes are not driven here: a dig action run by hand does not move the item, only a player's does.
web_tests
}


go build -o "$work/dzo" ./cmd/dzo
if [ "$oldmod" = 1 ]; then
	mkdir -p "$work/oldsrc/dzo-admin"
	git -C servermods/dzo-admin archive "$(git rev-parse main:servermods/dzo-admin)" | tar -x -C "$work/oldsrc/dzo-admin"
	git -C "$work/oldsrc/dzo-admin" init -q && git -C "$work/oldsrc/dzo-admin" add -A && git -C "$work/oldsrc/dzo-admin" -c user.name=t -c user.email=t@t commit -qm old
	"$work/dzo" servermods build --src "$work/oldsrc" --out "$work/built" >/dev/null
else
	"$work/dzo" servermods build --src servermods --out "$work/built" >/dev/null
fi
mkdir "$work/tsrc" && cp -r testmods/dzo-client-probe testmods/dzo-deerisle-probe testmods/dzo-garage-probe testmods/dzo-client-view "$work/tsrc/"
for p in dzo-client-probe dzo-deerisle-probe dzo-garage-probe dzo-client-view; do
	git -C "$work/tsrc/$p" init -q && git -C "$work/tsrc/$p" add -A && git -C "$work/tsrc/$p" -c user.name=t -c user.email=t@t commit -qm probe
done # dzo-be-test is built with armake2, not by dzo; the garage probe is inert without Expansion and its make flag
"$work/dzo" servermods build --src "$work/tsrc" --out "$work/tbuilt" >/dev/null

srv=$("$dev/find-dayzserver.sh" "${exp[@]}")
"$dev/make-server-tree.sh" "$tree" "$srv" >/dev/null
# The lifetime of a spawned vehicle is raised to a day, and a longer one of types.xml stays: the test spawns a class
# whose entry here is above a day (Offroad_02, which the economy never spawns itself, nominal 0) and checks both.
python3 - "$tree/mpmissions/dayzOffline.chernarusplus/db/types.xml" <<'PY'
import re
import sys

path = sys.argv[1]
s = open(path).read()
block = re.search(r'(<type name="Offroad_02">.*?</type>)', s, re.S)
assert block, "types.xml: no entry for Offroad_02"
entry = re.sub(r'<lifetime>[0-9]+</lifetime>', '<lifetime>3888000</lifetime>', block.group(1), count=1)
s = s.replace(block.group(1), entry, 1)
open(path, 'w').write(s)
PY
read -r -a ports <<<"$("$dev/free-ports.sh" 4)" # the ports come on one line
set -- "${ports[@]}"
game=$1 query=$2 api=$3 mod=$4
cfg=$tree/serverDZ.cfg
grep -q '^steamQueryPort' "$cfg" || sed -i '1i steamQueryPort = 0;' "$cfg"
sed -i "s/^steamQueryPort = .*/steamQueryPort = $query;/" "$cfg"
grep -q '^BattlEye' "$cfg" || sed -i '1i BattlEye = 0;' "$cfg" # the headless client has no BattlEye
sed -i 's/^BattlEye = .*/BattlEye = 0;/; s/^password = .*/password = "";/' "$cfg"
# Midday, whatever the time of this machine is: the screenshots of the client show something.
grep -q '^serverTime *=' "$cfg" || sed -i '1i serverTime = "";' "$cfg"
sed -i 's|^serverTime *=.*|serverTime = "2026/6/15/12/00";|; s/^serverTimeAcceleration *=.*/serverTimeAcceleration = 1;/' "$cfg"
# The client-view probe is an unsigned locally built client mod (--bike-view); a local test verifies
# nothing. (The workshop mods of --expansion are signed, so they pass either way.)
grep -q '^verifySignatures' "$cfg" || sed -i '1i verifySignatures = 0;' "$cfg"
sed -i 's/^verifySignatures = .*/verifySignatures = 0;/' "$cfg"
rcon=$((query + 1))
if [ "$bans" = 1 ]; then
	# The ban checks need BattlEye: RCon on localhost, an absolute -BEpath, and a client that runs
	# BattlEye (PROTON_BATTLEYE_RUNTIME, see docs/development.rst).
	sed -i 's/^BattlEye = .*/BattlEye = 1;/' "$cfg"
	rconpw=$(head -c12 /dev/urandom | od -An -tx1 | tr -d ' \n')
	mkdir -p "$tree/profiles/battleye" "$work/secrets/rcon" "$work/data/instances/t1"
	printf 'RConPassword %s\nRConPort %d\nRConIP 127.0.0.1\n' "$rconpw" "$rcon" >"$tree/profiles/battleye/beserver_x64.cfg"
	echo "$rconpw" >"$work/secrets/rcon/t1"
	chmod 600 "$tree/profiles/battleye/beserver_x64.cfg" "$work/secrets/rcon/t1"
	# dzo serve finds the instance's profiles (and so its bans.txt) under paths.instances.
	ln -sfn "$tree/profiles" "$work/data/instances/t1/profiles"
	export PROTON_BATTLEYE_RUNTIME=${PROTON_BATTLEYE_RUNTIME:-$HOME/.local/share/Steam/steamapps/common/Proton BattlEye Runtime}
fi

# The operator side: a config, a one-instance site, the instance's mod token and an API token.
mkdir -p "$work/site/instances/t1" "$work/secrets/admin" "$tree/profiles/dzo/admin"
cp -r scripts/findfile-site/integrations "$work/site/"
echo 'local_mods: {}' >"$work/site/site.yaml"
cat >"$work/site/instances/t1/instance.yaml" <<Y
name: t1
product: dayz-$product
map: dayzOffline.chernarusplus
mission_source: {preset: vanilla-chernarusplus}
ports: {game: $game, rcon: $rcon, query: $query}
network: host
mods:
  - {local: dzo-admin, server: true}
welcome: "Welcome to #name, port #port (default colour)"
messages:
  - {text: "Rules: be nice (yellow)", on_connect: true, color: yellow}
  - {text: "Homepage: example.org (green)", on_connect: true, color: green, delay: 0}
Y
mkdir -p "$work/site/localmods/dzo-admin/addons"
cat >"$work/config.yaml" <<Y
paths: {data: $work/data, cache: $work/cache, site: $work/site, secrets: $work/secrets}
serve: {installation: t, listen: "127.0.0.1:$api", mod_listen: "127.0.0.1:$mod", web_url: "http://127.0.0.1:1"}
Y
tok=$(head -c16 /dev/urandom | od -An -tx1 | tr -d ' \n')
echo "$tok" >"$work/secrets/admin/t1.token"
# The rules of the airdrop layers are always there: a class of a mod that this run does not load matches nothing.
# The icon and the colour are those of dzo's own rules (internal/admin/eventwatch.go), so the marker of the
# planned drop position of an Expansion plane, which the mod reports itself, looks like the flare of Deer Isle.
echo "{\"version\":1,\"endpoint\":\"http://127.0.0.1:$mod/\",\"token\":\"$tok\",\"sync_ms\":500,\"players_s\":2,\"vehicles_s\":5,\"markers_s\":10,\"events_s\":5,\"allow_spawn\":true,\"watch\":[{\"layer\":\"Police cars\",\"classes\":[\"Land_Wreck_sed01_aban1_police*\"],\"icon\":\"car\",\"label\":\"Police car\"},{\"layer\":\"lights\",\"classes\":[\"Chemlight_Red\"],\"icon\":\"flare\",\"label\":\"watched chemlight\",\"max\":20},{\"layer\":\"Airdrop planes\",\"classes\":[\"jmc_plane\",\"ExpansionAirdropPlane*\",\"ExpansionAirdropStarDestroyer\"],\"icon\":\"plane\",\"label\":\"Airdrop plane\"},{\"layer\":\"Airdrop targets\",\"classes\":[\"jmc_airdrop_target\"],\"icon\":\"bullseye\",\"label\":\"Airdrop target\"},{\"layer\":\"Airdrop crates\",\"classes\":[\"jmc_airdrop_crate*\",\"ExpansionAirdropContainer*\"],\"icon\":\"cube\",\"label\":\"Airdrop crate\"}]}" >"$tree/profiles/dzo/admin/config.json"
chmod 600 "$work/secrets/admin/t1.token" "$tree/profiles/dzo/admin/config.json"
"$work/dzo" token create tester --role admin --config "$work/config.yaml" >"$work/api.token"
chmod 600 "$work/api.token"
# For the web UI tests: a web token and an admin, whose session the Go test makes in the database.
"$work/dzo" token create web --role admin --web --config "$work/config.yaml" >"$work/web.token"
chmod 600 "$work/web.token"
"$work/dzo" user grant 76561198000000077 --role admin --username livetest --name "live test" --config "$work/config.yaml" >/dev/null
dzo() { "$work/dzo" "$@" --config "$work/config.yaml" --token-file "$work/api.token"; }

start_serve() {
	"$work/dzo" serve --config "$work/config.yaml" >>"$work/serve.log" 2>&1 &
	servepid=$!
	pids+=("$servepid")
	# The event feed of the whole run, as `dzo events -f --json` prints it, started once the API answers.
	waitfor 30 "curl -sf http://127.0.0.1:$api/healthz >/dev/null"
	"$work/dzo" events t1 -f --json -n 1000 --config "$work/config.yaml" --token-file "$work/api.token" >"$work/events.jsonl" 2>"$work/events.err" &
	pids+=($!)
}
# start_server <log>: starts the DayZServer in the tree, waits for the mission and sets server (the pid of this
# start), script and adm (the newest logs of this start). --restart starts it a second time and gives that start
# its own log: the wait below reads the mission line, which the log of the first start already holds.
start_server() {
	local log="$1"
	(cd "$tree" && ulimit -c 0 && exec ./DayZServer -config=serverDZ.cfg -profiles=profiles \
		"${modargs[@]}" "-servermod=$servermods" -port="$game" -nosplash -nopause -dologs -adminlog "${beargs[@]}") >"$log" 2>&1 &
	server=$!
	pids+=("$server")
	until grep -q 'CREATED -> CONNECTED' "$log" 2>/dev/null; do
		sleep 2
		kill -0 "$server" 2>/dev/null || { echo "server died" >&2; tail -20 "$log" >&2; exit 2; }
	done
	sleep 8
	script=$(printf '%s\n' "$tree"/profiles/script_*.log | tail -1)
	adm=$(printf '%s\n' "$tree"/profiles/*.ADM | tail -1)
}
# feed_has <kind> <field> <value> [<field> <value>]: the event feed has such an event.
feed_has() { grep -Eq "\"kind\":\"$1\".*\"$2\":\"$3\"${4:+.*\"$4\":\"$5\"}" "$work/events.jsonl"; }
[ "$bans" = 1 ] || start_serve
ln -sfn "$work/built/dzo-admin" "$tree/@dzo-admin"
ln -sfn "$work/tbuilt/dzo-client-probe" "$tree/@dzo-client-probe"
ln -sfn "$work/tbuilt/dzo-garage-probe" "$tree/@dzo-garage-probe"
# The probe of the airdrop of Deer Isle names the classes of that mod, so it joins the server only with --deerisle.
servermods="@dzo-admin;@dzo-client-probe;@dzo-garage-probe"
modargs=() clientmods=() smods='' cmods=''
if [ "$expansion" = 1 ]; then
	# server folder -> workshop id, and the folder the client knows the same mod by
	ws=${WORKSHOP:-$HOME/.local/share/Steam/steamapps/workshop/content/221100}
	for m in CF:1559212036:@9dd22c91 DabsFramework:2545327648:@1bbd85f5 Licensed:2116157322:@0891b3df Bundle:2572331007:@829b91b4; do
		IFS=: read -r name id cname <<<"$m"
		ln -sfn "$ws/$id" "$tree/@$name"
		for k in "$ws/$id"/keys/*.bikey; do ln -sf "$k" "$tree/keys/"; done
		smods="$smods@$name;"
		cmods="$cmods$cname;"
	done
	modargs=("-mod=${smods%;}")
	clientmods=("-mod=${cmods%;}")
	# The Expansion virtual garage: two stored vehicles of a garage whose owner never connected (a BI
	# GUID, the only ID the garage knows a player by). The probe makes their entity-storage files at
	# mission start (the make flag); garage_tests below acts on them through the API. The positions
	# are near the motorbike checks' 7500/7500: flat, no objects on top.
	garagedir=$tree/mpmissions/dayzOffline.chernarusplus/storage_1/expansion/garage
	mkdir -p "$garagedir" "$tree/profiles/dzo_garage_probe"
	touch "$tree/profiles/dzo_garage_probe/make"
	cat >"$garagedir/eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU=.json" <<J
{
	"m_Version": 3,
	"m_TerritoryID": -1,
	"m_OwnerUID": "eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU=",
	"m_Vehicles": [
		{
			"m_OwnerUIDs": ["eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU="],
			"m_ClassName": "OffroadHatchback_Blue",
			"m_Position": [7590, 220, 7500],
			"m_Orientation": [90, 0, 0],
			"m_GlobalID": [1, 2, 3, 4],
			"m_SkinName": ""
		},
		{
			"m_OwnerUIDs": ["eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU="],
			"m_ClassName": "CivilianSedan",
			"m_Position": [7595, 220, 7505],
			"m_Orientation": [90, 0, 0],
			"m_GlobalID": [5, 6, 7, 8],
			"m_SkinName": ""
		}
	]
}
J
fi
if [ "$deerisle" = 1 ]; then
	# Deer Isle (1750506510) is a workshop mod with the map and the scripts: the scripts load on any mission, which is
	# what its airdrop needs. Its scripts build on Community Framework (its atv mod modifies JMAnimRegister of CF), so
	# CF loads with it. -mod takes one list, so the names are appended to Expansion's list when both are on.
	ws=${WORKSHOP:-$HOME/.local/share/Steam/steamapps/workshop/content/221100}
	for m in CF:1559212036:@9dd22c91 DeerIsle:1750506510:@1750506510; do
		IFS=: read -r name id cname <<<"$m"
		[ -d "$ws/$id" ] || { echo "workshop mod $id ($name) is missing in $ws (WORKSHOP)" >&2; exit 2; }
		[ -e "$tree/@$name" ] && continue # --expansion linked it already
		ln -sfn "$ws/$id" "$tree/@$name"
		for k in "$ws/$id"/keys/*.bikey; do ln -sf "$k" "$tree/keys/"; done
		smods="$smods@$name;" cmods="$cmods$cname;"
	done
	modargs=("-mod=${smods%;}")
	clientmods=("-mod=${cmods%;}")
	ln -sfn "$work/tbuilt/dzo-deerisle-probe" "$tree/@dzo-deerisle-probe"
	servermods="$servermods;@dzo-deerisle-probe"
fi
if [ "$bicycles" = 1 ]; then
	# The DayZBicycle mod needs the Survivor Animations mod loaded first (its scripts build on it), and
	# ArmA Bikes builds on DayZBicycle. All three are workshop mods: dzo loads those as client mods
	# (-mod=), so the server does too here; -servermod crashed the server at world start. Their keys
	# (a capital Keys folder, unlike Expansion's) go with them.
	ws=${WORKSHOP:-$HOME/.local/share/Steam/steamapps/workshop/content/221100}
	for m in 2918418331 2971190303 2971993210; do
		[ -d "$ws/$m" ] || { echo "workshop mod $m missing in $ws (WORKSHOP)" >&2; exit 2; }
	done
	ln -sfn "$ws/2918418331" "$tree/@SurvivorAnims"
	ln -sfn "$ws/2971190303" "$tree/@DayZBicycle"
	ln -sfn "$ws/2971993210" "$tree/@ArmaBicycles"
	for k in "$ws"/2918418331/Keys/*.bikey "$ws"/2971190303/Keys/*.bikey "$ws"/2971993210/Keys/*.bikey; do ln -sf "$k" "$tree/keys/"; done
	modargs=("-mod=@SurvivorAnims;@DayZBicycle;@ArmaBicycles")
fi
if [ "$bikeview" = 1 ]; then
	# The client-view probe is a client mod: clients load @folders from their DayZ install only, so
	# the built probe is linked there and named in -mod (appended to Expansion's -mod when both are
	# on: DayZ takes one -mod). Removed again at the end of the run.
	sroot=${STEAM_ROOT:-$HOME/.steam/debian-installation}
	cdir=DayZ capp=221100; [ "$product" = experimental ] && { cdir="DayZ Exp"; capp=1024020; }
	ln -sfn "$work/tbuilt/dzo-client-view" "$sroot/steamapps/common/$cdir/@dzo-client-view"
	if [ "${#clientmods[@]}" -gt 0 ]; then
		clientmods=("${clientmods[0]};@dzo-client-view")
	else
		clientmods+=("-mod=@dzo-client-view")
	fi
fi
beargs=()
[ "$bans" = 1 ] && beargs=("-BEpath=$tree/profiles/battleye")
echo "== $product server $srv, game port $game, work dir $work"
start_server "$work/server.log"
# The experimental server logs 'Leaked BunkerBroadcastManager' without any mod. Every other SCRIPT (E) is an error,
# a runtime exception too, with or without a stack: the one that the Deer Isle mod raises at its start is left out,
# and only that one (its FinderOuter addon fills the search manager with items whose temperature component the
# mission lacks), and only when the mod is on.
note=""
[ "$deerisle" = 1 ] && note=" and the start of the Deer Isle mod"
s=0
if [ -n "$(compile_errors "$script" "$deerisle")" ]; then
	compile_errors "$script" "$deerisle" >&2
	s=1
fi
verdict "scripts compile: no SCRIPT (E) beyond vanilla noise$note" $s

if [ "$bans" = 1 ]; then
	waitfor 60 "'$work/dzo' rcon exec --addr 127.0.0.1:$rcon --password '$rconpw' version >/dev/null 2>&1" || { bad "rcon: BattlEye answers"; exit 1; }
	ok "rcon: BattlEye answers"
	s=0
	DZO_LIVE_BE_ADDR=127.0.0.1:$rcon DZO_LIVE_BE_PASSWORD=$rconpw DZO_LIVE_BE_DIR=$tree/profiles/battleye \
		DZO_LIVE_CAPTURE=$work/capture/v1 go test -count=1 -run TestLiveBans -v ./internal/battleye >"$work/v1.log" 2>&1 || s=1
	[ "$s" = 0 ] || tail -40 "$work/v1.log" >&2
	verdict "V1: BattlEye ban file capture" $s
	echo "== V1 captures in $work/capture/v1 (use --keep)"
	start_serve
	if [ "$noclient" = 1 ]; then
		echo "== $pass passed, $fail failed"
		[ "$fail" = 0 ]
		exit
	fi
fi

if [ "$noclient" = 1 ]; then
	server_tests
	[ "$bicycles" = 1 ] && bicycle_tests
	echo "== $pass passed, $fail failed"
	[ "$fail" = 0 ]
	exit
fi

"$dev/dayz-client-headless.sh" "${exp[@]}" start "$work/client" -name=dzotester "${clientmods[@]}" -connect=127.0.0.1 -port="$game" >/dev/null 2>&1
waitfor 240 "grep -q 'dzotester.*is connected' '$adm'" || { bad "client joined"; exit 1; }
ok "client joined"
waitfor 90 "'$work/dzo' player list t1 --config '$work/config.yaml' --token-file '$work/api.token' | grep -q dzotester" || { bad "players: state lists the player"; exit 1; }
ok "players: state lists the player"
# The server messages of the instance (welcome and messages:) are sent by dzo serve as soon as the
# player is in the game. Nothing in the client reports a chat line, so the screenshot is the evidence.
sleep 4
"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "$work/welcome.png" >/dev/null 2>&1 || true
id=$(dzo player list t1 | awk '/dzotester/{print $1}')
s=0
waitfor 30 "grep -Eq '\"kind\":\"connect\".*\"steam_id\":\"$id\"' '$work/events.jsonl'" || s=1
verdict "event feed: the client's join (connect with its Steam ID)" $s
if [ "$bans" = 1 ]; then
	mkdir -p "$work/capture/v2"
	"$work/dzo" rcon exec --addr "127.0.0.1:$rcon" --password "$rconpw" players >"$work/capture/v2/players.out"
	guid=$(grep dzotester "$work/capture/v2/players.out" | grep -oE '[0-9a-f]{32}' | head -1)
	echo "$id $guid" >"$work/capture/v2/pair.txt"
	want=$(python3 -I -c 'import hashlib,struct,sys;print(hashlib.md5(b"BE"+struct.pack("<Q",int(sys.argv[1]))).hexdigest())' "$id")
	s=1
	[ -n "$guid" ] && [ "$guid" = "$want" ] && s=0
	verdict "V2: GUID = md5(BE + little-endian Steam ID) ($id -> $guid)" $s
fi
if [ "$bans" = 1 ]; then
	client() { "$dev/dayz-client-headless.sh" "${exp[@]}" "$@" "$work/client" -name=dzotester -connect=127.0.0.1 -port="$game" >/dev/null; }
	# stop ends sway, and the game with it, in the background: start refuses while a game still runs.
	stop_client() {
		"$dev/dayz-client-headless.sh" "${exp[@]}" stop "$work/client" >/dev/null 2>&1 || true
		waitfor 90 "'$dev/dayz-client-headless.sh' status >/dev/null 2>&1"
	}
	joined() { waitfor "$1" "grep -c 'dzotester.*is connected' '$adm' | grep -qx '$2'"; }

	# V3b: a new ban kicks the player who is online, with the ban message.
	s=0
	dzo ban add --steam "$id" --reason "V3 test" --message "dzo V3 ban" --duration 10m --instance t1 | grep -q 't1: ok' || s=1
	waitfor 30 "'$work/dzo' rcon exec --addr 127.0.0.1:$rcon --password '$rconpw' players | grep -vq dzotester" || s=1
	grep -q 'dzo V3 ban' "$work/serve.log" "$adm" "$tree"/profiles/*.RPT 2>/dev/null || true # the message's place is recorded by V3a below
	verdict "V3b: a new ban kicks the online player" $s
	s=0
	grep -q "$(python3 -I -c 'import hashlib,struct,sys;print(hashlib.md5(b"BE"+struct.pack("<Q",int(sys.argv[1]))).hexdigest())' "$id") [0-9]* dzo V3 ban" "$tree/profiles/battleye/bans.txt" || s=1
	verdict "V3: bans.txt holds the derived GUID with the expiry and message" $s

	# V3a: a banned player who connects is refused.
	stop_client
	before=$(grep -c 'dzotester.*is connected' "$adm" || true)
	client start
	s=0
	sleep 60 # the client needs this long to reach the server; a refused join leaves no trace to poll for in the ADM
	[ "$(grep -c 'dzotester.*is connected' "$adm" || true)" = "$before" ] || s=1
	verdict "V3a: a banned player cannot join" $s
	"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "$work/v3a-refused.png" >/dev/null 2>&1 || true
	stop_client

	# V3c: a revoked ban lets the player in again.
	banid=$(dzo ban list --state active --query "$id" | awk 'NR == 2 {print $1}')
	dzo ban revoke "$banid" --reason "V3 done" >/dev/null
	client start
	s=0
	joined 240 "$((before + 1))" || s=1
	verdict "V3c: after the revoke the player joins" $s
	stop_client

	# V3d: an IP ban refuses the player's address (127.0.0.1 on a local test).
	dzo ban add --ip 127.0.0.1 --reason "V3 ip" --duration 10m --instance t1 >/dev/null
	before=$(grep -c 'dzotester.*is connected' "$adm" || true)
	client start
	s=0
	sleep 60 # as for V3a
	[ "$(grep -c 'dzotester.*is connected' "$adm" || true)" = "$before" ] || s=1
	verdict "V3d: an IP ban refuses the address" $s
	stop_client
	echo "== $pass passed, $fail failed (ban stage)"
	[ "$fail" = 0 ]
	exit
fi
probe() { grep -h 'DZO-PROBE player' "$script" | tail -1; }
sleep 12 # the character is still loading for a while after the join

for style in important chat notification; do
	s=0
	dzo player msg t1 "$id" "test $style" --style "$style" | grep -q ok || s=1
	verdict "message ($style)" $s
done
s=0
dzo player msg t1 all "to everyone" | grep -q ok || s=1
verdict "message to all" $s
if [ "$oldmod" = 1 ]; then
	# What the restart countdown sends (apiNotifier): a notification to everyone; the old mod ignores the new fields.
	s=0
	dzo player msg t1 all "Server restart in 5 minutes" --style notification | grep -q ok || s=1
	verdict "old mod: the countdown's notification is accepted" $s
	sleep 2
	"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "${DZO_SHOTS_DIR:-$work}/old-mod-notification.png" >/dev/null 2>&1 || true
	s=1
	out=$(dzo player msg t1 all "x" --style expansion --type toast 2>&1 || true)
	grep -q 'not available' <<<"$out" && s=0
	verdict "old mod: expansion is refused, so the countdown sends a notification" $s
	echo "== $pass passed, $fail failed (old mod stage)"
	[ -n "${DZO_SHOTS_DIR:-}" ] || keep=1
	[ "$fail" = 0 ]
	exit
fi
# Notification fields: a title and a duration; Expansion is not loaded here, so the way is refused
# (the mod's hello carries its features, see the mod's own log line).
s=0
dzo player msg t1 all "notification with a title" --style notification --title Restart --seconds 5 | grep -q ok || s=1
verdict "message (notification with title and seconds)" $s
if [ "$expansion" = 1 ]; then
	s=1
	grep -q 'DZOAdmin.*features:.*expansion' "$script" && s=0
	verdict "dzo-admin reports expansion" $s
	shots=${DZO_SHOTS_DIR:-$work/shots}
	mkdir -p "$shots"
	sleep 10
	"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "$shots/00-before.png" >/dev/null 2>&1 || true
	i=1
	for ty in toast baguette activity killfeed market garage; do
		s=0
		dzo player msg t1 all "Server restart in 10 minutes" --style expansion --type "$ty" --title "dzo $ty" --seconds 6 | grep -q ok || s=1
		sleep 3
		"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "$shots/0$i-expansion-$ty.png" >/dev/null 2>&1 || true
		verdict "message (expansion $ty)" $s
		sleep 8
		i=$((i + 1))
	done
	s=0
	dzo player msg t1 all "plain notification" --style notification --title notification --seconds 6 | grep -q ok || s=1
	sleep 3
	"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "$shots/07-notification.png" >/dev/null 2>&1 || true
	verdict "message (notification with Expansion loaded)" $s
	# The helicopters: flip and move with a client connected.
	heli_checks
	# The groups, factions and territory owner of the client player; the leave check stops the client, so it is last.
	affiliation_tests
	affiliation_leave_check
	echo "screenshots in $shots"
	[ -n "${DZO_SHOTS_DIR:-}" ] || keep=1
	echo "== $pass passed, $fail failed (expansion stage)"
	[ "$fail" = 0 ]
	exit
fi
s=1
out=$(dzo player msg t1 all "no expansion here" --style expansion --type toast 2>&1 || true)
grep -q 'not available' <<<"$out" && s=0
verdict "message (expansion is refused without Expansion)" $s
s=1
grep -q 'DZOAdmin.*features:' "$script" && ! grep -q 'DZOAdmin.*features:.*expansion' "$script" && s=0
verdict "dzo-admin reports its features, without expansion" $s
sleep 2
"$dev/dayz-client-headless.sh" "${exp[@]}" shot "$work/client" "$work/messages.png" >/dev/null 2>&1 || true

s=1
if dzo player tp t1 "$id" --x 7500 --z 7500 | grep -q ok; then
	sleep 6
	dzo player list t1 | grep -Eq 'dzotester +750[0-9] +7500' && s=0
fi
verdict "teleport" $s

# --bike-view: what the client sees. The client-view probe (testmods/dzo-client-view) logs a DZO-VIEW
# line per vehicle around the player every 2 s into the client's own script log: the server's vehicle
# list says where the server has a vehicle, only this says where a client sees it. A moved vehicle
# must appear at the new place and on the ground there: the simulation of a vehicle nobody sits in
# does not run, so the move reaches the clients only when it is synchronized.
if [ "$bikeview" = 1 ]; then
	# The client's own script log, the newest one (the glob sorts by name, and the names carry the
	# date; no pipe: ls | head would die of SIGPIPE under pipefail).
	for clog in "$sroot/steamapps/compatdata/$capp/pfx/drive_c/users/steamuser/AppData/Local/$cdir/script_"*.log; do :; done
	# Empty when the client never saw the vehicle: the checks below then fail, the script goes on.
	vline() { { grep -h "DZO-VIEW $1 " "$clog" || true; } | tail -1; }
	# samepose "x y z" "x y z": within 1 m on the map and 0.1 m in height.
	samepose() { awk -v a="$1" -v b="$2" 'function off(i, d) { d = p[i] - q[i]; return d < 0 ? -d : d } BEGIN{exit !(split(a, p) == 3 && split(b, q) == 3 && off(1) < 1 && off(2) < 0.1 && off(3) < 1)}'; }
	# The north-west airfield: open and flat, no tree on top of the player.
	dzo player tp t1 "$id" --x 4600 --z 10290 | grep -q ok || true
	sleep 6
	# A car as well: a motorbike gets a second look of the mod after a move, a car does not.
	for t in Motorbike_01_Red OffroadHatchback; do
		s=0
		dzo vehicle spawn t1 "$t" --x 4600 --z 10312 | grep -q ok || s=1
		verdict "client view: $t is spawned" $s
		v=
		for _ in $(seq 30); do
			v=$(curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r --arg t "$t" '[.[] | select(.type == $t and (.x - 4600 | fabs) < 5 and (.z - 10312 | fabs) < 5)][0].id // empty')
			[ -n "$v" ] && break
			sleep 2
		done
		s=1
		[ -n "$v" ] && for _ in $(seq 30); do [ -n "$(vline "$t")" ] && { s=0; break; }; sleep 2; done
		verdict "client view: the client sees the spawned $t ($(vline "$t"))" $s
		sleep 15 # parked: a vehicle that came to rest sleeps, as the ones of a real server do
		# 120 m and back. A move of 30 m always reached the client; with dzo-admin 0.13.1 one of 60 m or more did
		# not, and the client kept the vehicle at the old place for good.
		for to in 4480 4600; do
			s=0
			dzo vehicle move t1 "$v" --x "$to" --z 10312 | grep -q ok || s=1
			verdict "client view: $t is moved to $to on the server" $s
			s=1
			for _ in $(seq 15); do
				x=$(vline "$t" | sed -n 's/.* x=\([0-9.]*\).*/\1/p')
				awk -v x="$x" -v to="$to" 'BEGIN{exit !(x > to - 5 && x < to + 5)}' && { s=0; break; }
				sleep 2
			done
			verdict "client view: the client sees the moved $t at $to ($(vline "$t"))" $s
			sleep 12 # the drop and the settling (SyncUntilRest takes 10 s at most)
			s=1
			# Where the client and the server have it now, x y z each: the two places are about equally high, so the
			# height alone does not tell them apart.
			seen=$(vline "$t" | sed -n 's/.* x=\([0-9.-]*\) y=\([0-9.-]*\) z=\([0-9.-]*\).*/\1 \2 \3/p')
			has=$(curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/vehicles" | jq -r --arg id "$v" '.[] | select(.id == $id) | "\(.x) \(.y) \(.z)"')
			samepose "$seen" "$has" && s=0
			verdict "client view: $t rests at $to where the server has it, as high as there (client ${seen:-none}, server ${has:-none})" $s
		done
		dzo vehicle delete t1 "$v" >/dev/null || true
	done
	dzo player tp t1 "$id" --x 7500 --z 7500 | grep -q ok || true
	sleep 6
fi

chemlights() { probe | sed -n 's/.*chemlight=\([0-9]*\).*/\1/p'; }
before=$(chemlights)
dzo player give t1 "$id" Chemlight_Red | grep -q ok || true
sleep 5
after=$(chemlights)
s=1
[ "$after" = "$((before + 1))" ] && s=0
verdict "spawn_item into the inventory ($before -> $after)" $s
dzo player give t1 "$id" Chemlight_Red --target hands | grep -q ok || true
sleep 5
s=1
probe | grep -q 'hands=Chemlight_Red' && s=0
verdict "spawn_item into the hands" $s
# With attachments: the item is given the kit it needs (the game's debug spawn, else the kit found in the configs).
for t in "Flashlight --attachments" "PersonalRadio" "Rangefinder --attachments"; do
	read -r -a args <<<"$t"
	dzo player give t1 "$id" "${args[@]}" | grep -q ok || true
done
sleep 6
s=1
probe | grep -q 'Flashlight:[^;]*Battery' && s=0
verdict "spawn_item with attachments: a flashlight gets its battery" $s
s=1
probe | grep -q 'Rangefinder:[^;]*Battery' && s=0
verdict "spawn_item with attachments: a rangefinder gets its battery" $s
s=0
probe | grep -q 'PersonalRadio:' && s=1
verdict "spawn_item without attachments: a bare radio" $s
s=1
out=$(dzo player give t1 "$id" NoSuchThing 2>&1 || true)
case $out in *'unknown class'*) s=0 ;; esac
verdict "spawn_item refuses an unknown class" $s

# A class watch rule hooks ItemBase: an item on the ground becomes a marker.
dzo player give t1 "$id" Chemlight_Red --target ground | grep -q ok || true
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/map/markers | grep -q 'watched chemlight'" || s=1
verdict "class watch rule: a chemlight on the ground becomes a marker" $s

touch "$tree/profiles/dzo_probe/board"
s=0
waitfor 30 "grep -h 'DZO-PROBE player' '$script' | tail -1 | grep -q 'transport=true'" || s=1
verdict "probe: the player sits in a car" $s
s=1
out=$(dzo player tp t1 "$id" --x 100 --z 100 2>&1 || true)
case $out in *'in a vehicle'*) s=0 ;; esac
verdict "teleport is refused in a vehicle" $s
s=0
waitfor 30 "'$work/dzo' vehicle list t1 --config '$work/config.yaml' --token-file '$work/api.token' | grep -q 'Offroad_02.*crew 1'" || s=1
verdict "vehicle state: the car has crew 1" $s
# Task 7 (last driver): the mod reports who sits in the driver's seat; the hub keeps the record.
pid=$(dzo player list t1 | awk '/dzotester/{print $1}')
s=0
waitfor 30 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -e --arg p '$pid' '.[] | select(.type == \"Offroad_02\" and .driver == \$p)' >/dev/null" || s=1
verdict "vehicle state: the car has a driver" $s
s=0
grep -q 'DZOAdmin.*features:.*driver' "$script" || s=1
verdict "hello: the mod reports the driver feature" $s

# Moving a car with the player inside: refused beyond the cap, otherwise the player stays in the seat
# and loses no health.
carline=$(dzo vehicle list t1 | awk '$3 == "Offroad_02" && /crew 1/ {print $1, $4, $5; exit}')
read -r car carx carz <<<"$carline"
pfield() { probe | sed -n "s/.* $1=\([0-9]*\).*/\1/p"; }
hp0=$(pfield hp)
s=1
out=$(dzo vehicle move t1 "$car" --x "$(awk "BEGIN{print $carx + 400}")" --z "$carz" 2>&1 || true)
case $out in *'too far'*) s=0 ;; esac
verdict "vehicle move: refused beyond the cap with a player inside" $s
s=0
dzo vehicle move t1 "$car" --x "$(awk "BEGIN{print $carx + 60}")" --z "$carz" | grep -q ok || s=1
waitfor 30 "'$work/dzo' vehicle list t1 --config '$work/config.yaml' --token-file '$work/api.token' | awk '\$1 == \"$car\" && \$4 > $carx + 50' | grep -q crew" || s=1
verdict "vehicle move: the car with a player inside is moved 60 m" $s
sleep 5
s=1
probe | grep 'DZO-PROBE player' | tail -1 | grep -q 'transport=true' && s=0
verdict "vehicle move: the player still sits in the car" $s
s=1
[ -n "$hp0" ] && [ "$(pfield hp)" -ge "$hp0" ] && s=0
verdict "vehicle move: the player is not hurt (hp $hp0 -> $(pfield hp))" $s
# NEEDS the API of the vehicle-last-driver Tasks 4 and 5 (last_driver, last_driven from the vehicle
# records); it cannot pass on a tree without them, re-run after the merge.
s=0
waitfor 30 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/vehicles | jq -e --arg p '$pid' '.[] | select(.type == \"Offroad_02\" and .last_driver == \$p and (.last_driven // 0) > 0)' >/dev/null" || s=1
verdict "vehicle record: the last driver is kept" $s

# Deleting a vehicle with a player inside is refused (dzo-admin 0.9.1): the DayZ 1.30 server crashes about
# 19 s after it deletes a vehicle that a player sits in (https://report.bistudio.com/issues/DZG-3111, to be
# fixed in DayZ), so the mod answers "vehicle has crew inside" and deletes nothing.
s=1
out=$(dzo vehicle delete t1 "$car" 2>&1 || true)
case $out in *'crew inside'*) s=0 ;; esac
[ "$s" = 0 ] || echo "$out" >&2
verdict "vehicle delete with a player inside is refused" $s
# Longer than the crash delay: the car, the server and the seat must all survive it.
sleep 25
s=1
dzo vehicle list t1 | awk -v c="$car" '$1 == c {found = 1} END {exit !found}' && s=0
verdict "vehicle delete refused: the car is still there" $s
s=1
kill -0 "$server" 2>/dev/null && s=0
verdict "vehicle delete refused: the server keeps running" $s
s=1
probe | grep -q 'transport=true' && s=0
verdict "vehicle delete refused: the player still sits in the car" $s

server_tests
# The builder of a base, with the real player: dzo records a builder only for a valid Steam ID
# (moderation.ValidSteamID), so the probe's "base" trigger builds the flag kit with dzotester, and the bases
# of the instance must list that flag with them as its builder and their build as the last work on it. The
# record comes with the next syncs: the events every 5 s, the markers every 10 s.
bases() { curl -s -H "Authorization: Bearer $(cat "$work/api.token")" "http://127.0.0.1:$api/api/v1/instances/t1/bases"; }
bid=$(dzo player list t1 | awk '/dzotester/{print $1}')
bname=$(dzo player list t1 | awk '/dzotester/{print $2}')
touch "$tree/profiles/dzo_probe/base"
s=0
waitfor 120 "grep -q 'DZO-PROBE base: ' '$script' && curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/bases | jq -e --arg id '$bid' --arg n '$bname' '.[] | select(.type == \"TerritoryFlag\" and ((.x - 7300) | fabs) < 10 and .built_by.steam_id == \$id and .built_by.name == \$n)' >/dev/null" || s=1
[ "$s" = 0 ] || { bases >&2; grep 'DZO-PROBE base' "$script" >&2; }
verdict "bases: the player's flag is listed with the player as builder ($bname, $bid)" $s
s=0
waitfor 60 "curl -s -H 'Authorization: Bearer $(cat "$work/api.token")' http://127.0.0.1:$api/api/v1/instances/t1/bases | jq -e --arg id '$bid' '.[] | select(.type == \"TerritoryFlag\" and ((.x - 7300) | fabs) < 10 and .work_kind == \"build\" and .worked_by.steam_id == \$id)' >/dev/null" || s=1
[ "$s" = 0 ] || bases >&2
verdict "bases: the last work on it is the player's build" $s
# The entry as the API lists it, so the log of a run shows what dzo joined: the flag's marker, its record and
# the player behind it.
bases | jq -c --arg id "$bid" '.[] | select(.type == "TerritoryFlag" and ((.x - 7300) | fabs) < 10)' | sed -n 1p >&2 || true
# The bases section of the instance page, in the browser: internal/web/live_test.go logs the admin in and reads
# the row of that flag, which must name the player as its builder. It runs alone here, because web_tests ran
# before the probe built the flag, and the test skips without DZO_LIVE_BASE_BUILDER: a skipped test is no check.
s=0
DZO_LIVE_API="http://127.0.0.1:$api" DZO_LIVE_TOKEN_FILE="$work/web.token" DZO_LIVE_DB="$work/data/db/dzo.sqlite" \
	DZO_LIVE_INSTANCE=t1 DZO_LIVE_PLAYER=dzotester DZO_LIVE_BASE_BUILDER="$bname" \
	go test -tags 'e2e live' -v -count=1 -run '^TestLiveBases$' ./internal/web/ >"$work/base-web.log" 2>&1 || s=$?
grep -q -- '--- PASS: TestLiveBases' "$work/base-web.log" || s=1
[ "$s" = 0 ] || cat "$work/base-web.log" >&2
verdict "bases: the web page shows the builder ($bname)" $s
# Heal, fix gear and kill, last: a dead player cannot be used for anything after.
# pfield reads a number of the probe's latest player line; waitpf waits (30 s) for "<field> <test> <value>".
id=$(dzo player list t1 | awk '/dzotester/{print $1}') # server_tests reuses the variable
pfield() { probe | sed -n "s/.* $1=\([0-9]*\).*/\1/p"; }
waitpf() {
	local i v
	for i in $(seq 1 15); do
		v=$(pfield "$1")
		[ -n "$v" ] && test "$v" "$2" "$3" && return 0
		sleep 2
	done
	return 1
}
touch "$tree/profiles/dzo_probe/hurt"
s=1
waitpf hp -lt 50 && s=0
verdict "probe: the player is hurt (hp $(pfield hp))" $s
s=1
[ "$(pfield gear)" -le 15 ] 2>/dev/null && s=0
verdict "probe: the gear is worn out (worst item at $(pfield gear)%)" $s
s=1
waitpf energy -lt 100 && waitpf water -lt 100 && s=0
verdict "probe: the player has no food and no water (energy $(pfield energy), water $(pfield water))" $s
s=1
waitpf bleed -gt 0 && s=0
verdict "probe: the player is bleeding (bleed $(pfield bleed))" $s
s=1
waitpf sick -eq 1 && s=0
verdict "probe: the player is sick (sick $(pfield sick))" $s
s=1
waitpf heat -eq 1 && s=0
verdict "probe: the player has a heatstroke (heat $(pfield heat))" $s
s=0
dzo player heal t1 "$id" | grep -q ok || s=1
waitpf hp -gt 90 || s=1
waitpf blood -gt 4000 || s=1
waitpf energy -gt 4000 || s=1
waitpf water -gt 4000 || s=1
verdict "player heal restores health and fills food and water (hp $(pfield hp), blood $(pfield blood), energy $(pfield energy), water $(pfield water))" $s
s=0
waitpf bleed -eq 0 || s=1
waitpf sick -eq 0 || s=1
waitpf heat -eq 0 || s=1
verdict "player heal stops the bleeding, cures the disease and the heatstroke (bleed $(pfield bleed), sick $(pfield sick), heat $(pfield heat))" $s
# A bolt stuck in the player, without a bleeding source: vanilla drops the bolts only when the last bleeding
# source goes, so this one stays until the heal drops it.
touch "$tree/profiles/dzo_probe/bolt"
s=1
waitpf arrows -eq 1 && waitpf bolt -eq 1 && s=0
verdict "probe: a bolt is stuck in the player (arrows $(pfield arrows), bolt $(pfield bolt))" $s
s=0
dzo player heal t1 "$id" | grep -q ok || s=1
waitpf arrows -eq 0 || s=1
waitpf bolt -eq 2 || s=1
verdict "player heal drops a stuck bolt to the ground next to the player (arrows $(pfield arrows), bolt $(pfield bolt))" $s
s=0
dzo player fixgear t1 "$id" | grep -q ok || s=1
waitpf gear -eq 100 || s=1
verdict "player fixgear repairs everything (worst item at $(pfield gear)%)" $s
s=1
out=$(dzo player kill t1 "$id" 2>&1 || true)
case $out in *--yes*) s=0 ;; esac
verdict "player kill asks for --yes" $s
s=0
dzo player kill t1 "$id" --yes | grep -q ok || s=1
waitpf alive -eq 0 || s=1
verdict "player kill kills the player" $s
s=0
waitfor 30 "grep -Eq '\"kind\":\"death\".*\"target_steam_id\":\"$id\".*\"cause\":\"self\"' '$work/events.jsonl'" || s=1
verdict "event feed: the kill is a death with cause self" $s
s=1
out=$(dzo player heal t1 "$id" 2>&1 || true)
case $out in *dead*) s=0 ;; esac
verdict "player heal is refused for a dead player" $s

# The client leaves: the feed reports it with the Steam ID, although the identity may be gone by then.
"$dev/dayz-client-headless.sh" "${exp[@]}" stop "$work/client" >/dev/null 2>&1 || true
s=0
waitfor 90 "grep -Eq '\"kind\":\"disconnect\".*\"steam_id\":\"$id\"' '$work/events.jsonl'" || s=1
verdict "event feed: the client's leave (disconnect with its Steam ID)" $s
s=0
grep -q '"kind":"dropped"' "$work/events.jsonl" && s=1
verdict "event feed: no event was dropped" $s
s=0
[ -z "$(grep -o '"seq":[0-9]*' "$work/events.jsonl" | sort | uniq -d | head -1)" ] || s=1
verdict "event feed: the mod's sequence numbers never repeat (a resent batch counts once)" $s
echo "SKIP event feed: chat (the headless client cannot type; BattlEye is off here, chat is covered by the unit tests)"

# --restart: the record of the player's base survives a restart of the server. The game writes its mission
# storage when it stops, and it loads the flag from it at the next start, so the run stops the server (SIGTERM,
# the way dzo stops one; there is no RCon here, BattlEye is off) and starts it again.
# dzo keeps the marker list of the last sync and does not drop it when a server goes away, so a flag marker
# found after the restart could be the stale one from before it. dzo serve is therefore started again as well,
# which empties that list (the records stay in its database), and this pins the marker list for the checks below.
fmark() { mkl Flags | jq -c 'select(((.x - 7300) | fabs) < 10 and ((.z - 7400) | fabs) < 10)'; }
brec() { bases | jq -c '[.[] | select(.type == "TerritoryFlag" and ((.x - 7300) | fabs) < 10)]'; }
# stime: the time of the newest file of the mission storage, which the game's save of the stop moves on.
sdata=$tree/mpmissions/dayzOffline.chernarusplus/storage_1/data
stime() { find "$sdata" -name '*.bin' -printf '%T@\n' 2>/dev/null | cut -d. -f1 | sort -n | tail -1; }
restart_tests() {
	local before after entry oldid oldby m mid list s
	entry=$(brec)
	oldid=$(jq -r '.[0].id // ""' <<<"$entry")
	oldby=$(jq -r '.[0].built_by.steam_id // ""' <<<"$entry")
	echo "restart: the base before the restart: $entry" >&2
	if [ -z "$oldid" ]; then
		bad "restart: the base record before the stop (no flag at 7300 7400 in the bases list)"
		return
	fi
	# Stop the server so that it saves: the files of the tree tell a stop that wrote them from one that did
	# not, and a save that never happened shows in the flag checks below as well.
	before=$(stime)
	echo "restart: stopping the server ($server), the newest storage file was written at $before" >&2
	kill -TERM "$server" 2>/dev/null || true
	# The game ends the mission and writes the storage, and the process can then hold on in its Steam API
	# threads (dayz-dev skill, "Listing and stopping test servers"): the wait is bounded and the leftover is
	# killed, which the storage check tells apart from a stop that saved nothing.
	for _ in $(seq 60); do kill -0 "$server" 2>/dev/null || break; sleep 2; done
	if kill -0 "$server" 2>/dev/null; then
		echo "restart: the server is still there after 120 s, killing it" >&2
		kill -KILL "$server" 2>/dev/null || true
		for _ in $(seq 10); do kill -0 "$server" 2>/dev/null || break; sleep 1; done
	fi
	after=$(stime)
	echo "restart: the newest storage file was written at $after" >&2
	s=1
	if [ -z "$before" ]; then
		[ -n "$after" ] && s=0 # the first save of this tree: the stop made it
	elif [ -n "$after" ] && [ "$after" -gt "$before" ]; then
		s=0
	fi
	[ "$s" = 0 ] || find "$sdata" -name '*.bin' -printf '%TY-%Tm-%Td %TH:%TM %p\n' 2>/dev/null >&2
	verdict "restart: the server wrote its storage when it stopped" $s
	# A new dzo serve for an empty marker list; the tokens of the run are in its database, so the API and the
	# checks come back unchanged. The event feed of the run is over with the old process, and nothing below
	# reads it.
	kill "$servepid" 2>/dev/null || true
	for _ in $(seq 60); do kill -0 "$servepid" 2>/dev/null || break; sleep 1; done
	s=0
	kill -0 "$servepid" 2>/dev/null && s=1
	"$work/dzo" serve --config "$work/config.yaml" >>"$work/serve.log" 2>&1 &
	servepid=$!
	pids+=("$servepid")
	waitfor 30 "curl -sf http://127.0.0.1:$api/healthz >/dev/null" || s=1
	[ -z "$(mkl Flags)" ] || s=1
	[ "$s" = 0 ] || tail -20 "$work/serve.log" >&2
	verdict "restart: dzo starts over, so a Flags marker after this comes from the new server" $s
	# The same server again: the mission loads the flag from its storage and dzo-admin marks it again.
	echo "== the same server again, log $work/server2.log" >&2
	start_server "$work/server2.log"
	s=1
	m=
	for _ in $(seq 40); do
		m=$(fmark)
		[ -n "$m" ] && { s=0; break; }
		sleep 6
	done
	[ "$s" = 0 ] || { echo "restart: the new script log is $script" >&2; mkl Flags >&2; }
	verdict "restart: the player's flag is back in the game" $s
	# The record comes with the marker: dzo keeps it under the id of the flag, so an entry with its builder at
	# the marker's current id is a record dzo moved with the flag (or kept, when the game kept the id).
	mid=$(jq -r '.id // ""' <<<"$m")
	list=$(brec)
	s=0
	[ "$(jq length <<<"$list")" = 1 ] || s=1
	jq -e --arg by "$oldby" --arg nm "$bname" --arg id "$mid" \
		'.[0] | .built_by.steam_id == $by and .built_by.name == $nm and .id == $id' <<<"$list" >/dev/null || s=1
	[ "$s" = 0 ] || { echo "$list" >&2; bases >&2; }
	verdict "restart: the base record is kept, once, with its builder ($bname, $oldby)" $s
	# The id of the flag tells whether the game gave it a new one across the restart (dzo moves the record to
	# the new marker id then) or kept it. The flag of the base trigger carries its persistent id already before
	# the restart, so this run reads unchanged, and the re-key path stays untested by the game.
	if [ -z "$mid" ]; then
		echo "restart: no flag marker after the restart, the record stays at $oldid"
	elif [ "$mid" = "$oldid" ]; then
		echo "restart: flag id $oldid -> $mid (unchanged)"
	else
		echo "restart: flag id $oldid -> $mid (re-keyed)"
	fi
	# And the bases section of the instance page, which internal/web/live_test.go reads: it is cheap (the test
	# of the same run) and the row is what an operator sees after the restart.
	s=0
	DZO_LIVE_API="http://127.0.0.1:$api" DZO_LIVE_TOKEN_FILE="$work/web.token" DZO_LIVE_DB="$work/data/db/dzo.sqlite" \
		DZO_LIVE_INSTANCE=t1 DZO_LIVE_PLAYER=dzotester DZO_LIVE_BASE_BUILDER="$bname" \
		go test -tags 'e2e live' -v -count=1 -run '^TestLiveBases$' ./internal/web/ >"$work/base-web2.log" 2>&1 || s=$?
	grep -q -- '--- PASS: TestLiveBases' "$work/base-web2.log" || s=1
	[ "$s" = 0 ] || cat "$work/base-web2.log" >&2
	verdict "restart: the web page shows the builder after the restart ($bname)" $s
}
if [ "$restart" = 1 ]; then
	restart_tests
fi

echo "== $pass passed, $fail failed"
[ "$fail" = 0 ]
