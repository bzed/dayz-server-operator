<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Sortable "Stored in the Expansion garage" table

**Goal:** Every data column of the stored-vehicles table sorts by a click on its header, like the live vehicle table, and keeps its order when the list refreshes.

## Root cause

1. `internal/web/templates/fragments.html` (`vehicles`): the headers of the stored table have no `data-sort`, so `rows.js` ignores clicks on them.
2. `internal/web/static/rows.js`: `key(table)` is the `hx-get` of the polling element. The live and the stored table share one polling element, so they would share one sort state (a click in one reorders the other after a refresh, with column numbers that mean something else there).
3. `rows.js`: the `htmx:afterSettle` handler sorts only the first `table` of the swapped element, so the stored table would lose its order at every 15 s poll.

## Constraints

- The live table does not change: its Position column stays unsortable and `TestE2EVehicleTableSortsByLastDriven` stays as it is.
- Do not put `data-sort-default` on the stored table (that test selects by it). Without it, `rows.js` sorts by the first column, Class, which is the wanted default.
- No new files besides this plan, no new dependencies, no configuration option.
- AGENTS.md applies: test first, gofmt, docs in the same commit, Simplified Technical English in `docs/`.

## Steps

- [ ] **1. Failing tests.**
  - `internal/web/vehicles_test.go`, `TestVehiclesFragmentListsStoredVehiclesApart`: assert that the part of the body after "Stored in the Expansion garage" contains `<table data-sort-key="stored">` and `data-sort="text"` headers for Class, Position, Stored by, Owners and Note.
  - `internal/web/e2e_pages_test.go`, new `TestE2EStoredVehicleTableSorts` next to `TestE2EVehicleTableSortsByLastDriven`, in the same style. Two live vehicles (with different classes) and three stored ones whose order by class differs from their order by position. Use X positions 900, 1000 and 1000 with different Z, so a plain character sort gives the wrong order. Cover:
    1. before a click, the stored table is in Class order and its Class header has `aria-sort="ascending"`;
    2. a click on the stored Class header reverses it;
    3. a click on the stored Position header sorts by X, then Z, as numbers;
    4. the live table keeps its order and its own `aria-sort` throughout;
    5. after a real refresh of the fragment the stored table still has the Position order, and the live table its own. Mark the current stored `<table>` with a JavaScript property, start the refresh with `htmx.trigger(document.querySelector("[data-poll][hx-get$='/vehicles']"), "load")`, or `htmx.ajax` with that element as source and target when the trigger does nothing, and use `chromedp.Poll` until the table is a new one without the property and is sorted. No sleeps.
  - Run both and see them fail for the expected reason.
- [ ] **2. Template.** Stored table: `<table data-sort-key="stored">`, and `data-sort="text"` on Class, Position, Stored by, Owners and Note. The last header (Actions) stays plain. The text compare of `rows.js` is `localeCompare` with `numeric: true`, so `900 / 5` sorts before `1000 / 5` and X ties sort by Z; no `data-sort` on the cells is needed.
- [ ] **3. `rows.js`.**
  - `key(table)`: append the table's `data-sort-key` (empty when absent) to the `hx-get`, with a separator. Not the index of the table: the live table is missing when no vehicle is in the world.
  - `htmx:afterSettle`: `applySort` for every `table` in `e.target`, not only the first.
  - Update the comment above `key` and `sorts` to say so.
- [ ] **4. Docs.** `docs/web.rst`, the paragraphs on sorting ("Click a column header to sort a table"): the table of stored vehicles sorts by class until a click, sorts by Class, Position, Stored by, Owners and Note, Position goes by X, then Z, and its order is independent of the vehicle table. The sentence "Position and Actions do not sort" stays true only for the other tables; correct it.
- [ ] **5. Verify.** `go test ./internal/web/`, `go test -tags e2e -count=1 -run '^TestE2E(StoredVehicleTableSorts|VehicleTableSortsByLastDriven|BasesTableSortsByName)$' ./internal/web/`, `make fmt-check vet lint reuse docs`.
