<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Fix `wrap-root` for Single Bare Elements & Validate Merged XML Structure

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Fix GitHub issue #54 so `wrap-root` wraps a single top-level element that is not the expected root for its file name, `MergeXMLFile` rejects mismatched XML roots, and `ValidateStaging` rejects known mission XML files with a missing/wrong root or unexpected direct child elements.

**Architecture:** `internal/integrate/normalize.go` checks the first top-level element name against `rootOf[baseName]` when `n == 1` so single bare elements (such as a lone `<event>` in `cfgeventspawns.xml`) are wrapped. As defense in depth, `internal/mission/merge.go` rejects root mismatches during `MergeXMLFile`, and `internal/mission/integrate.go` validates both root tags and allowed direct-child tags for known mission XML files in `ValidateStaging` before any render touches the live mission.

**Tech Stack:** Go (`encoding/xml`, `github.com/beevik/etree`, `github.com/stretchr/testify`), Sphinx (`docs/missions.rst`).

**Spec:** GitHub issue #54 (`https://github.com/bzed/dayz-server-operator/issues/54`).

## Global Constraints

- Worktree path: `/home/bzed/workspace/dayz/dzo/dayz-server-operator-issue-54`, branch `fix/wrap-root-single-element`.
- Follow `AGENTS.md`: `make check` (including `fmt-check`, `vet`, `lint`, `reuse`, `licenses`, `vulncheck`, `test-race`, `fuzz`, `coverage-check` >= 85%) and `make docs` (Sphinx warnings are errors) must pass.
- Every new file needs an SPDX header (`SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>` and `SPDX-License-Identifier: AGPL-3.0-or-later`).
- Respect CPU limits when running tests/builds: use at most half of `nproc` (`GOMAXPROCS=$(( $(nproc) / 2 ))`).
- Documentation in `docs/missions.rst` follows ASD-STE100 (short sentences, active voice, present tense, simple words) and is updated in the same change set.
- Allowed direct-child tags are verified against `BohemiaInteractive/DayZ-Central-Economy` (Chernarus, Enoch, Sakhal) plus documented optional DayZ elements (`<damage>` in `cfgspawnabletypes.xml`, `<clusters>` in `mapgroupproto.xml`).

## Review Focus

1. **Single bare element with an existing XML declaration** (e.g. `<?xml version="1.0"?><event name="A"><pos .../></event>`) → `wrap-root` keeps the XML declaration before `<eventposdef>` instead of placing `<?xml ...?>` inside the root. Pinned in Task 1.
2. **`eventposdef-root` followed by `wrap-root` on `<events><event .../></events>`** → `eventposdef-root` renames `<events>` to `<eventposdef>`, and `wrap-root` sees `first == "eventposdef"` and does not double-wrap it. Pinned in Task 1.
3. **Unknown XML file name (e.g. `custom.xml`) with a single root element** → `wrap-root` returns it unchanged with no error (only errors when `n > 1` and no root is known), and `ValidateStaging` only checks well-formedness. Pinned in Tasks 1 and 2.
4. **Legitimate multi-child vanilla files** (`cfgspawnabletypes.xml` with `<damage>` + `<type>`, `mapgroupproto.xml` with `<defaults>`, `<clusters>`, `<group>`, `cfgrandompresets.xml` with `<attachments>` + `<cargo>`) → `ValidateStaging` accepts them without false positives. Pinned in Task 2.
5. **Unnormalized input or `post_merge` hook producing invalid structure** (e.g. missing `normalize: [wrap-root]` or a hook placing `<pos>` directly under `<eventposdef>`) → `MergeXMLFile` rejects mismatched overlay/base roots, and `ValidateStaging` rejects missing/wrong roots and unexpected direct children before touching the live mission. Pinned in Task 2.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/integrate/normalize.go` | Add `zombie_territories.xml` to `rootOf`; wrap single non-root elements in `wrapRoot`; update `NormWrapRoot` comment. |
| `internal/integrate/normalize_test.go` | Unit tests for `wrap-root` with single bare elements, declarations, `eventposdef-root` interaction, unknown filenames, empty files, and idempotency. |
| `internal/integrate/integrate_test.go` | End-to-end regression test for issue #54 (`Collect` + `mission.Integrate` + `mission.ValidateStaging` with a lone `<event>` in `cfgeventspawns.xml`). |
| `internal/mission/merge.go` | Validate `base` and `overlayDoc` root tags against `rootTag` in `MergeXMLFile`. |
| `internal/mission/merge_test.go` | Unit tests for `MergeXMLFile` rejecting mismatched overlay and base root tags. |
| `internal/mission/integrate.go` | Define `xmlSchema`, `xmlSchemaFor`, `validateXMLStructure`, and call `validateXMLStructure` from `ValidateStaging`. |
| `internal/mission/integrate_test.go` | Table tests for `ValidateStaging` covering valid multi-child files, orphan `<pos>` under `<eventposdef>`, wrong/missing roots, CE files, nested extra files, and unknown XML files. |
| `docs/missions.rst` | Document `wrap-root` wrapping single non-root elements and post-merge validation checking root and direct-child elements of known mission XML files. |

---

### Task 1: Fix `wrapRoot` for single non-root elements in `internal/integrate`

**Files:**
- Modify: `internal/integrate/normalize.go`
- Test: `internal/integrate/normalize_test.go`

**Interfaces:**
- Consumes: `topLevel(data []byte) (n int, first string, err error)`, `body(data []byte) (decl, rest []byte)`, `baseName(file string) string`, `rootOf map[string]string` in `internal/integrate/normalize.go`.
- Produces: `Normalize(file string, data []byte, names []string) ([]byte, error)` (unchanged signature; `NormWrapRoot` now wraps when `n == 1` and `file` is in `rootOf` and `first != rootOf[base]`).

- [ ] **Step 1: Write failing tests in `internal/integrate/normalize_test.go`**

Add `TestWrapRootSingleBareElement(t *testing.T)` covering:
- `cfgeventspawns.xml` with `<event name="VehicleHunterz_Old_Bike"><pos x="1" z="2" a="3"/></event>` → wrapped in `<eventposdef>\n...\n</eventposdef>\n`, contains `<event name="VehicleHunterz_Old_Bike">` and `<pos x="1" z="2" a="3"/>`.
- `types.xml` with `<type name="Bike"/>` → wrapped in `<types>\n<type name="Bike"/>\n</types>\n`.
- `events.xml` with `<event name="VehicleBike"/>` → wrapped in `<events>\n<event name="VehicleBike"/>\n</events>\n`.
- `env/zombie_territories.xml` with `<territory color="1"/>` → wrapped in `<territory-type>\n<territory color="1"/>\n</territory-type>\n`.
- `cfgeventspawns.xml` with `<?xml version="1.0" encoding="UTF-8"?>\n<event name="A"><pos x="1"/></event>` → starts with `<?xml version="1.0" encoding="UTF-8"?>`, contains `<eventposdef>\n<event name="A">`, ends with `</eventposdef>\n`.
- `cfgeventspawns.xml` with `<?xml version="1.0"?><events><event name="A"><pos x="1"/></event></events>` and `[]string{NormEventPosDefRoot, NormWrapRoot, NormXMLDecl}` → contains `<eventposdef><event` and `strings.Count(out, "<eventposdef") == 1`.
- `cfgeventspawns.xml` with `<eventposdef><event name="A"/></eventposdef>` → unchanged.
- `custom.xml` with `<foo/>` → unchanged, no error.
- `cfgeventspawns.xml` with `<!-- only a comment -->` → unchanged, no error.
- Idempotency: running `Normalize("cfgeventspawns.xml", wrapped, []string{NormWrapRoot})` returns identical bytes.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/integrate -run TestWrapRootSingleBareElement -v`
Expected: FAIL on the single bare element cases (`cfgeventspawns.xml`, `types.xml`, `events.xml`, `zombie_territories.xml`) because `wrapRoot` returns `data` unchanged when `n <= 1`.

- [ ] **Step 3: Update `rootOf`, `wrapRoot`, and `NormWrapRoot` comment in `internal/integrate/normalize.go`**

- Add `"zombie_territories.xml": "territory-type"` to `rootOf`.
- Update `NormWrapRoot` comment: wraps a file whose top-level elements are not enclosed in the root element of its kind (either multiple bare elements or a single non-root element).
- In `wrapRoot(file string, data []byte) ([]byte, error)`:
  - Capture `n, first, err := topLevel(rest)`.
  - If `err != nil`, return `nil, err`.
  - If `n == 0`, return `data, nil`.
  - Look up `root, ok := rootOf[strings.ToLower(baseName(file))]`.
  - If `n == 1 && (!ok || first == root)`, return `data, nil`.
  - If `!ok`, return `nil, fmt.Errorf("no root element is known for this file name")`.
  - Write `decl` (followed by `\n` when `len(decl) > 0`), `<` + `root` + `>\n`, `bytes.TrimSpace(rest)`, `\n</` + `root` + `>\n`.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/integrate/... -v`
Expected: PASS.

- [ ] **Step 5: Commit Task 1**

```bash
git add internal/integrate/normalize.go internal/integrate/normalize_test.go
git commit -m "fix(integrate): wrap single bare elements in wrap-root"
```

---

### Task 2: Reject mismatched XML roots in `MergeXMLFile` and validate root + direct children in `ValidateStaging`

**Files:**
- Modify: `internal/mission/merge.go`
- Modify: `internal/mission/integrate.go`
- Test: `internal/mission/merge_test.go`, `internal/mission/integrate_test.go`, `internal/integrate/integrate_test.go`

**Interfaces:**
- Consumes: `MergeXMLFile(stagingDir, relPath, rootTag string, overlay []byte, matchAttr string) error` (`internal/mission/merge.go`), `ValidateStaging(staging string, touched []string) error` (`internal/mission/integrate.go`), `integrate.Collect` (`internal/integrate/integrate.go`).
- Produces:
  - `MergeXMLFile` returns an error when `rootTag != ""` and `base.Root().Tag != rootTag` or `overlayDoc.Root().Tag != rootTag`.
  - `ValidateStaging` validates root tag and direct-child element tags for all known mission XML files (`xmlAppend` targets and top-level/single-folder `ceTypes` files) in `touched`.

- [ ] **Step 1: Write failing tests in `internal/mission/merge_test.go`, `internal/mission/integrate_test.go`, and `internal/integrate/integrate_test.go`**

1. In `internal/mission/merge_test.go`:
   - `TestMergeXMLFileWrongOverlayRootErrors`: `MergeXMLFile(staging, "cfgeventspawns.xml", "eventposdef", []byte("<event name=\"A\"><pos x=\"1\"/></event>"), "name")` → error containing `overlay root element is <event>, want <eventposdef>`.
   - `TestMergeXMLFileWrongBaseRootErrors`: write `<events/>` to `cfgeventspawns.xml`, call `MergeXMLFile(staging, "cfgeventspawns.xml", "eventposdef", []byte("<eventposdef/>"), "name")` → error containing `base root element is <events>, want <eventposdef>`.
2. In `internal/mission/integrate_test.go`:
   - `TestValidateStagingChecksXMLStructure` (table over `(rel, content, wantErrSubstr)`):
     - `cfgeventspawns.xml`, `<eventposdef><event name="A"><pos x="1"/></event></eventposdef>`, `""`
     - `cfgeventspawns.xml`, `<eventposdef><pos x="1"/><pos x="2"/></eventposdef>`, `"unexpected <pos> (2x) directly under <eventposdef> (want <event>)"`
     - `cfgeventspawns.xml`, `<?xml version="1.0"?>`, `"missing root element, want <eventposdef>"`
     - `mod_1/types.xml`, `<type name="Bike"/>`, `"root element is <type>, want <types>"`
     - `mod_1/types.xml`, `<types><nominal>1</nominal></types>`, `"unexpected <nominal> directly under <types> (want <type>)"`
     - `mod_1/events.xml`, `<events><pos x="1"/></events>`, `"unexpected <pos> directly under <events> (want <event>)"`
     - `mod_1/cfgspawnabletypes.xml`, `<spawnabletypes><damage min="0.3" max="0.7"/><type name="X"/></spawnabletypes>`, `""`
     - `mod_1/cfgspawnabletypes.xml`, `<spawnabletypes><cargo/></spawnabletypes>`, `"unexpected <cargo> directly under <spawnabletypes>"`
     - `mapgrouppos.xml`, `<map><group name="A" pos="1 2 3"/></map>`, `""`
     - `mapgroupproto.xml`, `<prototype><defaults/><clusters/><group name="A"/></prototype>`, `""`
     - `cfgeventgroups.xml`, `<eventgroupdef><group name="A"/></eventgroupdef>`, `""`
     - `cfgenvironment.xml`, `<env><territories/></env>`, `""`
     - `cfgenvironment.xml`, `<env><territory name="A"/></env>`, `"unexpected <territory> directly under <env>"`
     - `cfgrandompresets.xml`, `<randompresets><cargo name="A"/><attachments name="B"/></randompresets>`, `""`
     - `env/zombie_territories.xml`, `<territory-type><territory color="1"/></territory-type>`, `""`
     - `db/globals.xml`, `<variables><var name="A" type="0" value="1"/></variables>`, `""`
     - `custom_o/spawns/types.xml`, `<custom><item/></custom>`, `""` (nested extra file is not a CE file)
     - `custom_o/extra.xml`, `<anything><child/></anything>`, `""` (unknown XML file only checks well-formedness)
3. In `internal/integrate/integrate_test.go`:
   - `TestCollectAndIntegrateSingleBareEventCfgEventSpawns`: reproduces issue #54 end-to-end with `normalize: [eventposdef-root, wrap-root, xml-decl]` and a `files/cfgeventspawns.xml` containing a single bare `<event name="VehicleHunterz_Old_Bike">` with two `<pos>` children; runs `Collect`, `mission.Integrate`, and `mission.ValidateStaging`; asserts `ValidateStaging` succeeds and the merged `cfgeventspawns.xml` contains `<event name="VehicleHunterz_Old_Bike">` with both `<pos>` children inside it and zero `<pos>` directly under `<eventposdef>`.

- [ ] **Step 2: Run tests to verify they fail**

Run: `go test ./internal/mission -run 'TestMergeXMLFileWrong|TestValidateStagingChecksXMLStructure' -v`
Expected: FAIL because `MergeXMLFile` does not check `rootTag` and `ValidateStaging` does not validate root/child element names.

- [ ] **Step 3: Implement root checks in `internal/mission/merge.go` and structural validation in `internal/mission/integrate.go`**

1. In `internal/mission/merge.go` (`MergeXMLFile`):
   - After `overlayDoc.ReadFromBytes(overlay)`, if `rootTag != ""`:
     - Check `base.Root() != nil && base.Root().Tag != rootTag` → return `fmt.Errorf("mission: merge %s: base root element is <%s>, want <%s>", relPath, base.Root().Tag, rootTag)`.
     - Check `overlayDoc.Root() != nil && overlayDoc.Root().Tag != rootTag` → return `fmt.Errorf("mission: merge %s: overlay root element is <%s>, want <%s>", relPath, overlayDoc.Root().Tag, rootTag)`.
2. In `internal/mission/integrate.go`:
   - Add unexported `xmlSchema struct { root string; children []string }`.
   - Define `xmlPathSchemas` (keyed by lower-case staging path) for the 8 `xmlAppend` files:
     - `"cfgeventspawns.xml"`: `eventposdef` → `["event"]`
     - `"cfgeventgroups.xml"`: `eventgroupdef` → `["group"]`
     - `"mapgrouppos.xml"`: `map` → `["group"]`
     - `"mapgroupproto.xml"`: `prototype` → `["defaults", "clusters", "group"]`
     - `"cfgenvironment.xml"`: `env` → `["territories"]`
     - `"cfgrandompresets.xml"`: `randompresets` → `["attachments", "cargo"]`
     - `"env/zombie_territories.xml"`: `territory-type` → `["territory"]`
     - `"db/globals.xml"`: `variables` → `["var"]`
   - Define `ceFileSchemas` (keyed by lower-case base name) for the 3 `ceTypes` files:
     - `"types.xml"`: `types` → `["type"]`
     - `"cfgspawnabletypes.xml"`: `spawnabletypes` → `["damage", "type"]`
     - `"events.xml"`: `events` → `["event"]`
   - `xmlSchemaFor(rel string) (xmlSchema, bool)`: checks `xmlPathSchemas[strings.ToLower(path.Clean(rel))]`, then if `!strings.Contains(path.Dir(path.Clean(rel)), "/")`, checks `ceFileSchemas[strings.ToLower(path.Base(rel))]`.
   - `validateXMLStructure(rel string, doc *etree.Document) []string`: checks `doc.Root() == nil`, `root.Tag != schema.root`, and counts unexpected direct child tags (sorted alphabetically, formatting `(Nx)` when count > 1 and `want <tag1>, <tag2>`).
   - Call `validateXMLStructure(rel, doc)` in `ValidateStaging` after `doc.ReadFromBytes(data)` succeeds.

- [ ] **Step 4: Run tests to verify they pass**

Run: `go test -race ./internal/mission/... ./internal/integrate/... ./internal/ce/... -v`
Expected: PASS.

- [ ] **Step 5: Commit Task 2**

```bash
git add internal/mission/merge.go internal/mission/merge_test.go internal/mission/integrate.go internal/mission/integrate_test.go internal/integrate/integrate_test.go
git commit -m "fix(mission): validate root and direct children of merged XML files"
```

---

### Task 3: Update `docs/missions.rst` and run full `make check` + `make docs`

**Files:**
- Modify: `docs/missions.rst`

**Interfaces:**
- None (documentation + full verification).

- [ ] **Step 1: Update `docs/missions.rst`**

- In the render validation paragraph (around lines 372-374), state that known mission XML files must also have the expected root element and direct child elements.
- In the `normalize:` bullet (around lines 389-394), update `wrap-root` to state that it wraps a file whose top-level elements are not enclosed in the root element of its kind (a bare list of elements, or a single element that is not the expected root).
- Follow ASD-STE100: short sentences, active voice, present tense, simple words.

- [ ] **Step 2: Run `make docs` and `make check` targets**

Run (respecting half-core CPU limit):
```bash
PROCS=$(( $(nproc) / 2 )); [ "$PROCS" -lt 1 ] && PROCS=1
GOMAXPROCS="$PROCS" make docs
GOMAXPROCS="$PROCS" make fmt-check vet lint reuse licenses vulncheck test-race coverage-check
```
Expected: all targets pass with zero errors and coverage >= 85%.

- [ ] **Step 3: Commit Task 3**

```bash
git add docs/missions.rst
git commit -m "docs: document wrap-root single-element wrapping and XML structure checks"
```
