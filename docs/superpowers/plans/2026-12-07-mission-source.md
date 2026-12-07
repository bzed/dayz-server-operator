<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Mission Source Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Show what a mission update changes, record the installed mission source, add `mission_source: {install: true}`, and fix the fetch and site-repo git bugs from security audit run 2.

**Architecture:** `internal/mission` gets one entry point, `UpdatePristine`, that builds the new pristine tree (from git or from the installed build) in staging, compares it with the current tree, swaps it in and writes an identity file next to it. `cmd/dzo` prints the returned `Update`. Validation of the new key and the path/URL rules lives in `internal/site`.

**Tech Stack:** Go, cobra, testify, git CLI. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-07-mission-source-design.md`

## Global Constraints

- Worktree `/home/bzed/workspace/dayz/dzo/dzo-mission-source`, branch `security/mission-source` (off `main` @ 265d35e).
- `make check` passes before each push (AGENTS.md); coverage stays ≥ 85%.
- No gate, no prompt, no confirmation on update. No change to how existing configs validate or behave.
- No change to git/SSH config or environment of the mission fetch (no `GIT_TERMINAL_PROMPT`, no `GIT_SSH_COMMAND` there).
- Per-file cap stays `maxMissionFile = 256 << 20`; no aggregate cap.
- Identity file: `<pristine>.source.json`, mode 0600, written atomically, never inside the pristine dir.
- Every new config key documented in `docs/configuration.rst` example and prose in the same commit (AGENTS.md). Docs in ASD-STE100 style.
- New files carry the SPDX header. Commit prefixes: `site:`, `mission:`, `cli:`, `docs:`. Trailer: `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Tests write only under `t.TempDir()`; git test repos via the existing `gitRepo` helper (`internal/mission/render_test.go:22`).

## Review Focus

1. **Pristine fetched before this change (no identity file):** update must work and print `unknown` as the old side — test in Task 3 (`TestUpdatePristineWithoutOldIdentity`).
2. **Dry run:** must not touch the real pristine dir nor its identity file, yet compare against them — test in Task 4 (`TestMissionUpdateDryRunLeavesPristine`).
3. **`install: true` without an installed build:** clear error naming `dzo instance upgrade`, old pristine untouched — test in Task 3 (`TestUpdatePristineInstallNeedsBuild`).
4. **Existing configs with a `ref` but no `git` (default CE source) and presets:** still validate and resolve exactly as before — tests in Task 1 (existing `TestInstanceDefaultMissionSource`, `TestDefaultMissionSourceIsCentralEconomy` must stay green unchanged).
5. **Binary file that changed but has equal size** (areaflags.map): reported as changed, not unchanged — test in Task 2 (`TestDiffTreesBinarySameSize`).

---

### Task 1: Validate `install`, `path` and the git URL

**Files:**
- Modify: `internal/site/schema.go:83-108` (MissionSource, Validate), `:559-580` (Instance.Validate), map preset validation near `:745`
- Modify: `internal/resolve/resolve.go:354-380` (missionSource)
- Modify: `docs/configuration.rst:520-530` (instance.yaml example) and `:663-675` (prose)
- Test: `internal/site/schema_test.go`, `internal/resolve/resolve_test.go`

**Interfaces:**
- Produces: `site.MissionSource.Install bool` (`yaml:"install,omitempty"`); `site.ValidMissionPath(p string) error` (exported, reused by Task 3); resolved `resolve.Mission.Source` with `Install: true`, `Path` defaulting to `raw.Map`, `Git`/`Ref` empty.

- [ ] **Step 1: Write the failing tests**

In `schema_test.go`, `TestMissionSourceValidateInstall` (table):
- `{Install: true}` → ok; `{Install: true, Path: "dayzOffline.enoch"}` → ok
- `{Install: true, Git: "x", Ref: "r", Path: "p"}` → error containing `install`
- `{Install: true, Preset: "p"}` → error containing `install`
- `{Install: true, Ref: "main"}` → error containing `ref`

`TestMissionSourceValidatePathConfined` (table, git source with ref `main`): `"../x"`, `"a/../../x"`, `"/abs"`, `".."` → error containing `path`; `"a/../b"`, `"dayzOffline.*"` → ok. Same rule for `Install: true`.

`TestMissionSourceValidateRejectsOptionURL`: `{Git: "--upload-pack=x", Ref: "main", Path: "p"}` → error containing `git`.

`TestInstanceValidateInstallAnyMap`: Instance with `Map: "empty.deerisle"`, `MissionSource{Install: true}` → no "mission_source is required" error.

In `resolve_test.go`, `TestMissionSourceInstall`: raw `{Install: true}`, map `dayzOffline.enoch` → resolved `{Install: true, Path: "dayzOffline.enoch"}`; with `Path: "other"` → `Path: "other"`.

- [ ] **Step 2: Run, expect FAIL** — `go test ./internal/site/ ./internal/resolve/ -run 'MissionSource|InstallAnyMap'` (unknown field `Install`).

- [ ] **Step 3: Implement**
- `ValidMissionPath`: `filepath.IsAbs` → error; `c := filepath.Clean(p)`; `c == ".."` or `strings.HasPrefix(c, "../")` → error `mission_source: path %q must stay inside the repository`.
- `Validate`: exactly one of git/preset/install (message names all three). Git: no leading `-`; ref and path required; `ValidMissionPath`. Install: ref must be empty; path, when set, `ValidMissionPath`. Preset alone keeps today's rule; a ref/path override on a preset or default gets `ValidMissionPath` when non-empty.
- `Instance.Validate`: the default-source branch condition also requires `!Install`; install goes through `Validate`.
- Map preset (`integrations/maps/*.yaml`) validation: apply `ValidMissionPath` and the `-` URL rule too.
- `missionSource`: when `src.Install`, return `{Install: true, Path: src.Path or raw.Map}` before the git/preset branches.

- [ ] **Step 4: Run, expect PASS** — same command, plus `go test ./internal/site/ ./internal/resolve/` (all existing tests green, unchanged).

- [ ] **Step 5: Docs** — in the instance.yaml example add `install: false                 # default; true: copy the mission from the installed server build` under `mission_source`, and change the `ref` comment to `# a branch, tag or full commit ID; updated only with: dzo mission update`. In the prose: `install: true` takes `<installed build>/mpmissions/<path>`, `path` defaults to `map`, excludes `git`, `preset` and `ref`, needs an installed build (else the render fails and points at `dzo instance upgrade`), is copied on the first render and on `dzo mission update` only, a build upgrade alone does not change it; `ref` takes a full 40-character commit ID, not a short one; `path` must stay inside the repository (validation error otherwise); a git URL must not start with `-`. Run `make docs`.

- [ ] **Step 6: Commit** — `site: mission_source install, path and git URL validation`.

---

### Task 2: Source identity and tree comparison

**Files:**
- Create: `internal/mission/source.go`, `internal/mission/source_test.go`

**Interfaces:**
- Produces:
  ```go
  type Identity struct {
      Git     string    `json:"git,omitempty"`
      Ref     string    `json:"ref,omitempty"`
      Commit  string    `json:"commit,omitempty"`
      Install bool      `json:"install,omitempty"`
      Build   string    `json:"build,omitempty"`
      Path    string    `json:"path"`
      Fetched time.Time `json:"fetched"`
  }
  func (i Identity) String() string        // git: "<git> <ref> <commit[:8]>"; install: "install <build> <path>"
  func IdentityPath(pristine string) string // pristine + ".source.json"
  func ReadIdentity(pristine string) (*Identity, error) // nil, nil when missing; readFileSafe with a 64 KiB limit
  func writeIdentity(pristine string, id Identity) error // writeFileAtomic, 0o600

  type FileChange struct {
      Path             string // slash-separated, relative
      Kind             string // "added", "removed", "changed"
      Binary           bool
      Added, Removed   int    // lines, text files only
      OldSize, NewSize int64  // binary files only
  }
  func DiffTrees(oldDir, newDir string) (changes []FileChange, unchanged int, err error)
  ```

- [ ] **Step 1: Write the failing tests**
- `TestIdentityRoundTrip`: write then read gives equal value; file mode `0o600`; `IdentityPath("/a/m") == "/a/m.source.json"`.
- `TestReadIdentityMissing`: returns `nil, nil`.
- `TestReadIdentityRefusesSymlink`: identity path is a symlink → error.
- `TestDiffTrees`: old `{a: "1\n2\n3\n", b: "x", gone: "g"}`, new `{a: "1\n2\n4\n5\n", b: "x", new/n: "n"}` → changes sorted by path: `a changed +2 −1`, `gone removed`, `new/n added`; unchanged 1.
- `TestDiffTreesBinarySameSize`: old/new file with a NUL byte, same length, different content → one `changed`, `Binary: true`, sizes equal.
- `TestDiffTreesMissingOld`: `oldDir` does not exist → every file `added`, no error.

- [ ] **Step 2: Run, expect FAIL** — `go test ./internal/mission/ -run 'Identity|DiffTrees'`.

- [ ] **Step 3: Implement** — walk both trees with `filepath.WalkDir` (regular files only; pristine trees hold nothing else), compare with `bytes.Equal` after `readFileSafe(p, maxMissionFile)`. Binary = NUL in the first 8 KiB of either side. Line counts: multiset difference:
  ```go
  count := map[string]int{}
  for _, l := range strings.SplitAfter(old, "\n") { count[l]++ }
  for _, l := range strings.SplitAfter(new, "\n") { if count[l] > 0 { count[l]-- } else { added++ } }
  for _, n := range count { removed += n }
  ```
  (skip the empty trailing element of `SplitAfter`). Sort changes by `Path`.

- [ ] **Step 4: Run, expect PASS** — same command.

- [ ] **Step 5: Commit** — `mission: pristine source identity and tree comparison`.

---

### Task 3: `UpdatePristine` (git and install)

**Files:**
- Modify: `internal/mission/pristine.go` (replace `FetchPristine`)
- Modify: `internal/mission/render_test.go:214-250`, `internal/mission/pristine_confine_test.go:37-54` (call the new API)
- Test: `internal/mission/pristine_test.go` (create)

**Interfaces:**
- Consumes: `site.MissionSource` (Task 1, incl. `Install`, `site.ValidMissionPath`), `Identity`, `DiffTrees`, `writeIdentity`, `ReadIdentity` (Task 2).
- Produces:
  ```go
  type Update struct {
      Old       *Identity    // nil: no identity recorded (first fetch or pre-change pristine)
      New       Identity
      First     bool         // compare dir did not exist
      Changes   []FileChange
      Unchanged int
  }
  // UpdatePristine builds the pristine mission from src into dest. compare is the
  // tree (and identity) to report against; pass dest for a real update, the real
  // pristine dir for a dry run into scratch. installDir/build are the instance's
  // installed build (inst.Product.Dir, inst.Product.Build); used only for Install.
  func UpdatePristine(ctx context.Context, src site.MissionSource, installDir, build, dest, compare string) (*Update, error)
  ```
  (`internal/mission` already imports `internal/site`; no cycle.)

- [ ] **Step 1: Write the failing tests** (in `pristine_test.go`; migrate the old `TestFetchPristine*` bodies to the new call, keeping their assertions)
- `TestUpdatePristineRecordsCommit`: `gitRepo` with `m/init.c`; update → `New.Commit` equals `git -C repo rev-parse HEAD`, `First` true, `ReadIdentity(dest)` equal to `New`, no `*.source.json` inside `dest`.
- `TestUpdatePristineReportsChanges`: second commit changes `m/init.c`, adds `m/new.xml`; update again → `Old.Commit` = first sha, `Changes` = `m/init.c`-relative `init.c changed`, `new.xml added`.
- `TestUpdatePristineWithoutOldIdentity`: dest exists with files, no identity → `Old == nil`, `First` false, changes computed.
- `TestUpdatePristineFullCommitRef`: ref = full sha of the first commit after a second commit → tree of the first commit installed.
- `TestUpdatePristineShortCommitHint`: ref = first 7 chars of a sha → error containing `full 40-character`.
- `TestUpdatePristineRefusesOptionURL`: `Git: "-c"` → error, dest untouched.
- `TestUpdatePristinePathEscape`: repo `{a/m/f, other/x}`, path `a/../../x` → error containing `inside`, dest untouched.
- `TestUpdatePristineInstall`: installDir with `mpmissions/dayzOffline.enoch/init.c` → dest has `init.c`, `New` = `{Install: true, Build: "b1", Path: "dayzOffline.enoch"}`.
- `TestUpdatePristineInstallNeedsBuild`: installDir `""` → error containing `dzo instance upgrade`, old dest kept.
- `TestUpdatePristineDryRunCompare`: dest = scratch, compare = real pristine with an identity → report against the real one; real pristine and its identity file unchanged.

- [ ] **Step 2: Run, expect FAIL** — `go test ./internal/mission/ -run 'UpdatePristine'`.

- [ ] **Step 3: Implement**
- Git branch: refuse URL with leading `-`; `site.ValidMissionPath(path)`; fetch args `{"-C", repo, "fetch", "-q", "--depth", "1", "--", url, ref}`; on fetch error whose output contains `couldn't find remote ref` and `ref` matches `^[0-9a-f]{7,39}$`, wrap with `mission_source.ref %q looks like a short commit ID; give the full 40-character commit ID`; after checkout `git -C repo rev-parse FETCH_HEAD` (add `gitOut` beside `runGit`). Glob matches must satisfy `filepath.Rel(repo, m)` not starting with `..`.
- Install branch: `installDir == ""` → `mission: mission_source.install needs an installed server build; run dzo instance upgrade <name>` (no name available here: say `dzo instance upgrade`); source dir `filepath.Join(installDir, "mpmissions", path)` after `ValidMissionPath`, must be a directory.
- Both: `CopyPristine` into staged; `DiffTrees(compare, staged)`; `Old, _ = ReadIdentity(compare)` (an unreadable identity is an error); swap as today; `writeIdentity(dest, New)` with `Fetched: time.Now().UTC()`.
- Leave `runGit`'s environment untouched.

- [ ] **Step 4: Run, expect PASS** — `go test ./internal/mission/` (whole package).

- [ ] **Step 5: Commit** — `mission: UpdatePristine records the source, reports changes, confines path`.

---

### Task 4: CLI wiring, report output, status

**Files:**
- Modify: `cmd/dzo/instance.go:120-140`, `cmd/dzo/lifecycle.go:372-407`, `cmd/dzo/testboot.go:166-172`, `cmd/dzo/instances.go:213-245`, `cmd/dzo/mission.go` (add `printUpdate`)
- Modify: `docs/missions.rst:120-140`, `docs/cli.rst` (mission update / render rows)
- Test: `cmd/dzo/lifecycle_test.go`

**Interfaces:**
- Consumes: `mission.UpdatePristine`, `mission.Update`, `mission.ReadIdentity`, `Identity.String` (Task 3, 2).
- Produces: `func printUpdate(cmd *cobra.Command, u *mission.Update)` in `cmd/dzo/mission.go`.

- [ ] **Step 1: Write the failing tests** (reuse `renderSetupIn`, `runCmd` from `lifecycle_test.go:327`)
- `TestMissionUpdatePrintsChanges`: create instance; add a commit to the mission repo changing one file; `mission update x` output contains `mission source:`, `→`, `changed`, the file name and `file(s) unchanged`.
- `TestMissionUpdateUnchanged`: second `mission update` with no new commit → contains `mission source: unchanged`.
- `TestMissionUpdateDryRunLeavesPristine`: new commit, `mission update x --dry-run` → output lists the change; `<pristine>.source.json` commit and pristine file content unchanged.
- Extend `TestMissionStatusAndSiteStatusCommit`: after create, status contains `pristine:` and the 8-char commit; before create still `not fetched yet`.

- [ ] **Step 2: Run, expect FAIL** — `go test ./cmd/dzo/ -run 'MissionUpdate|MissionStatus'`.

- [ ] **Step 3: Implement**
- `renderInstance` (`instance.go`): call `UpdatePristine(ctx, src, inst.Product.Dir, inst.Product.Build, pristine, inst.Paths.Pristine)`; print with `printUpdate` when `updatePristine` was set (a first fetch during create prints the first-fetch line too).
- `mission update` (`lifecycle.go`): today it fetches and then calls `renderInstance(..., true, false)` which fetches again. Fetch once: call `renderInstance` with `updatePristine=true` and let it do the fetch and the report (dry run included via its scratch path, which must pass `inst.Paths.Pristine` as compare).
- `testboot.go`: `UpdatePristine(ctx, src, serverDir, "", pristine, pristine)`, ignore the report.
- `printUpdate` output exactly as the spec's Output block: header `mission source: <git> <ref>` or `mission source: install <build> <path>`; `  <old commit[:8] or unknown> → <new commit[:8]>` (install: build ids); rows `  %-8s %-40s %s` with `+N −M` or `X MiB → Y MiB` (one decimal); `  N file(s) unchanged`; no changes and same identity → `mission source: unchanged (<id>)`; `First` → `  first fetch, N file(s)`.
- Status: replace the `source:` line with the recorded identity when present (`source: <Identity.String()> (fetched <time>)`), else the configured source as today.

- [ ] **Step 4: Run, expect PASS** — `go test ./cmd/dzo/`.

- [ ] **Step 5: Docs** — `missions.rst`: the install source, the update report (with the example output), the identity file `servermpmissions/<map>.source.json` and that `dzo mission status` shows it; replace "pins a tag" sentence to cover branch, tag and full commit ID. `cli.rst`: `dzo mission update` and `--update-pristine` print the report; `--dry-run` prints it and installs nothing. Run `make docs`.

- [ ] **Step 6: Commit** — `cli: mission update shows what changed; mission status shows the source`.

---

### Task 5: Site repo SSH command

**Files:**
- Modify: `internal/site/repo.go:34-41` (`env`)
- Test: `internal/site/repo_test.go:181-192`

**Interfaces:** none new.

- [ ] **Step 1: Write the failing tests**
- Update `TestDeployKeySetsGitSSHCommand` to expect `GIT_SSH_COMMAND=ssh -i '/tmp/does-not-need-to-exist' -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new`.
- `TestDeployKeyQuotesPath`: key `/tmp/a b;'c` → value contains `-i '/tmp/a b;'\''c'`.
- `TestDeployKeyDropsInheritedSSH`: `t.Setenv("GIT_SSH_COMMAND", "evil")`, `t.Setenv("GIT_SSH", "evil")` → env has exactly one `GIT_SSH_COMMAND=` entry (dzo's) and no `GIT_SSH=` entry.
- `TestNoDeployKeyKeepsEnv`: without a key, an inherited `GIT_SSH_COMMAND=mine` stays.

- [ ] **Step 2: Run, expect FAIL** — `go test ./internal/site/ -run DeployKey`.

- [ ] **Step 3: Implement** — `shellQuote(s) = "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"`; with a deploy key, filter `os.Environ()` entries prefixed `GIT_SSH=` or `GIT_SSH_COMMAND=` before appending.

- [ ] **Step 4: Run, expect PASS** — `go test ./internal/site/`.

- [ ] **Step 5: Commit** — `site: quote the deploy key path and ignore an inherited GIT_SSH_COMMAND`.

---

### Task 6: Full check

- [ ] **Step 1:** `make check` in the worktree → all steps pass, coverage ≥ 85%.
- [ ] **Step 2:** `grep -n 'install' docs/configuration.rst docs/missions.rst` → the key appears in the example and in prose.
- [ ] **Step 3:** Commit the spec and this plan: `docs: mission source design and plan`. No push without the user's go.
