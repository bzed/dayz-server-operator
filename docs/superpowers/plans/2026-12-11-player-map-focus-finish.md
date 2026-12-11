<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Player Map Focus: Finish and Merge Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Bring the finished branch `feature/player-map-focus` onto the current main, check it in a browser and against a live server, and open a PR.

**Architecture:** The branch (worktree `/home/bzed/workspace/dayz/dzo/dzo-player-map-focus`, 4 commits on the main of 2026-12-01) adds `/map?player=<steam id>&name=<text>`: the map puts a ring on that player's icon, zooms to it and follows it until the user pans; it shows a note when the player is dead (the marker is the body) or not in the list (respawning, loading, gone). The player tables, the global player list and the player page link there. Commit `c996dc7` (`api: the player list names the instances a player is online on`) is partly on main already: `OnlineOn` exists in `internal/web/players.go` and `playerdb.html` shows "online on".

**Tech Stack:** Go, html/template, Leaflet map script `internal/web/static/map.js`, chromedp e2e tests.

**Spec:** `docs/superpowers/plans/2026-12-01-player-map-focus.md` (on the branch).

## Global Constraints

- `make check` passes before the push (coverage ≥ 85%).
- The `player` value is accepted only as `^[0-9]{1,20}$`; `name` is cut to 80 characters and rendered as text, never as HTML.
- The existing `?x=&z=&label=` place link of the map keeps working, also together with `player`.

## Review Focus

1. A link to a player who is on another instance than the map: the note says they are not on this map, and the map does not zoom.
2. A player name with HTML (`<b>alice</b>`) in `name=`: shown as text in the note.
3. The user pans while following: following stops and does not resume until the player respawns or reappears.
4. A link with both `player=` and `x=/z=`: both markers appear; the player zoom wins.
5. A viewer role: the links and the map focus work (read only).

---

### Task 1: Rebase onto main

- [ ] **Step 1:** In the worktree: `git fetch && git rebase origin/main`. On conflicts in `internal/web/players.go`, `internal/moderation/players.go`, `internal/api/players.go` and `playerdb.html`, keep main's `OnlineOn` and drop the duplicate parts of `c996dc7`; if nothing of it is left, drop the commit.
- [ ] **Step 2:** `go test ./internal/...` and `make e2e` pass (`TestE2EMap*` includes the branch's new map tests).
- [ ] **Step 3:** Add the e2e tests for Review Focus 1, 2 and 4 to `internal/web/e2e_map_test.go` if the branch does not have them; they fail before and pass after only if the code is missing them, so if they pass at once, keep them as regression tests.
- [ ] **Step 4:** `make check` passes. Commit any fix-ups as `fixup!` of the commit they belong to and autosquash.

### Task 2: Live check and PR

- [ ] **Step 1:** Run `make test-client` (stable) once with the branch and open `/map?player=<the test client's steam id>` in the `web_tests` stage or by hand: the map zooms to the player. If that is easy to automate in `internal/web/live_test.go`, add it there.
- [ ] **Step 2:** Update `docs/admin-map.rst` if the rebase changed behaviour; `make docs` passes.
- [ ] **Step 3:** When the user asks: push the branch and open a PR to main; link it.
- [ ] **Step 4:** Update the memory note `player-map-focus-progress`.
