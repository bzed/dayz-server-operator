<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# BattlEye "Verified GUID" Line Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Capture the real "Verified GUID" RCon line of a DayZ server and make `internal/battleye` parse exactly that line, with a test from the capture.

**Architecture:** BattlEye sends RCon messages when a player joins: `Player #N name (ip:port) connected`, then `Player #N name - BE GUID: <guid>` (computed by the server), then, after the BattlEye master has confirmed the GUID, a "Verified GUID" line. The first two were captured from a real server on 2026-10-10 (spike S4) and are in the tests. The third was not: the BE master did not answer ("Ban check timed out, no response from BE Master"), so `reGUIDVerified` in `internal/battleye/events.go:50` is a guess from the documented format of other games: `^Verified GUID \(([0-9a-f]+)\) for player #(\d+) (.+)$`. dzo treats both GUID lines the same (`internal/moderation/service.go:416-429`), so a wrong guess only loses a duplicate GUID, it does not break the player history. That is why this is low priority.

**Tech Stack:** Go, BattlEye RCon, `scripts/test-client.sh` with a BattlEye client.

**Spec:** this file; memory notes `dzo-live-testing` and `battleye-master-query`.

## Global Constraints

- The local DayZ server needs an absolute `-BEpath` for BattlEye.
- The headless client runs BattlEye only with `PROTON_BATTLEYE_RUNTIME="$STEAM_ROOT/steamapps/common/Proton BattlEye Runtime"` set (the dayz-dev skill's `dayz-client-headless.sh` does not set it).
- Query the BE master gently (one UDP packet per check).

## Review Focus

1. A player name that contains ` for player #`: the name group still takes the full name.
2. An upper-case GUID, if the real line has one: match it, store it lower case.
3. The line arrives before the computed-GUID line: the event still links to the connected player by number.

---

### Task 1: Is the master reachable?

- [ ] **Step 1:** Send one probe to `57.129.90.115:2354` with the clean test GUID `a0d1158281d8639495a1908b5a802470` (format in the `battleye-master-query` note). An answer means the master is reachable from this machine. No answer: stop here and try again another day; nothing else in this plan works without it.

### Task 2: Capture the line

- [ ] **Step 1:** Run test-client with BattlEye on for the server and the client (as in spike S4), with the RCon raw log of `dzo serve` on, and join with the test client.
- [ ] **Step 2:** Copy the exact "Verified GUID" line (and the lines around it) from the log into the commit message draft. Check the player-number and name parts against the `connected` line.

### Task 3: Parse the real line

**Files:**
- Modify: `internal/battleye/events_test.go:30`, `internal/battleye/fuzz_test.go:65`, `internal/battleye/events.go:40-50`

- [ ] **Step 1:** Replace the guessed line in `events_test.go` and the fuzz seed with the captured one (player name replaced by `Survivor123`, GUID by `0123456789abcdef0123456789abcdef`). Add a test for Review Focus 1. Run `go test ./internal/battleye/` → FAIL if the guess was wrong.
- [ ] **Step 2:** Fix `reGUIDVerified` and the comment above it (the line is now real, captured on <date>, DayZ <version>).
- [ ] **Step 3:** `go test ./internal/battleye/ ./internal/moderation/` and `make check` pass.
- [ ] **Step 4:** Commit `battleye: parse the real Verified GUID line, captured from DayZ <version>`. Remove the item from the memory note `dzo-todos`.
