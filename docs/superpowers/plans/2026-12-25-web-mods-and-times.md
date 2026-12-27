<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Mods and update times in the web interface Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. Use frontend-design:frontend-design for the markup and CSS of Tasks 13 to 15.

**Goal:** Change the mod lists, the restart schedule and the update times of the servers in the browser, with one checked commit per save that is pushed to the site repository and applied.

**Architecture:** A new package `internal/configedit` changes single lines of `instance.yaml` and `site.yaml`, and refuses what it cannot change safely. A save is a transient user service that works in a git clone of its own (`internal/savejob`): fetch, edit, download, check, push, then fast-forward the servers' checkout and apply. `dzo serve` reads the newest commit from a bare clone (`internal/configview`), makes the previews and launches the job; `dzo web` shows it through `/api/v1`.

**Tech Stack:** Go, git, systemd user units, `gopkg.in/yaml.v3` (there already), `html/template`, htmx, chromedp for browser tests. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-25-web-mods-and-times-design.md`. "spec 3" below means section 3 of its Design, G1 to G11 its table. **G3 is done** (released with 0.13.1) and is no task here.

## Global Constraints

- AGENTS.md applies to every task: test first, coverage at 85% or more, SPDX header in every new file, no new dependency, `context.Context` first, wrapped errors, no `time.Sleep` in tests, `require`/`assert` only, tests write only below `t.TempDir()`.
- `dzo web` talks to `dzo serve` through `/api/v1` only. No root. Everything works with `podman.mode: remote` too.
- No new configuration key. Editing needs `site.remote` and `site.auto_push: true`; the default stays `false`.
- The servers' checkout (`paths.site`) changes only by a fast-forward to a commit that was checked and pushed.
- Phases, verbatim: `fetching`, `downloading`, `checking`, `pushing`, `applying`, `done`, `failed`, `cancelled`.
- Unit of a save: `dzo-apply@save.service`. Files, 0600 in directories 0750, written atomically: `save/request.json`, `save/record.json`, `save/cancel.json`, `site.lock` below `paths.db`. Clones below `paths.cache`: `web/save` (the job), `web/view.git` and `web/tree-<commit>` (reading).
- Commit: author is the name of the person with `web@dzo.invalid`, committer `dzo <web@dzo.invalid>`, second paragraph `Saved in the web interface of dzo.` The Steam ID never goes into a commit.
- Permission `config.edit`: installation-wide, role admin.
- Nothing that git, YAML or steamcmd says leaves the host without the filter for secrets, which also knows the values of `container.env` of all servers.
- Titles, names, messages and actors are untrusted text. They go to files (0600), never on a command line, and to HTML through `html/template` only.
- Every mutating web request passes `csrfOK`; preview (only if refused), save, cancel and result have an audit entry.
- Docs in Simplified Technical English, in the same commit as the behaviour. `make docs` must pass.
- Commits end with `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`. Do not push.
- Work in `/var/tmp/dzo-web-mods` on `feature/web-mods`. Do not touch the checkouts below `~/workspace`, the live site repository or the units of a real server. `TMPDIR=/dev/shm` for the tests of `cmd/dzo`, at most 12 cores.

## Review Focus

1. A server is renamed or removed in git while its page is open or its save runs: the save fails with "livonia is not in the site any more", not with a path or a git error. Test in Task 9.
2. The clone of the web is half made (killed, disk full), or `site.remote` or `site.branch` has changed since: it is made anew, without help by hand. Test in Tasks 7 and 11.
3. *Save* is pressed twice, or in two tabs at once: one save runs, and the second answer names it and who began it. Test in Task 12.
4. A file with Windows line ends, a byte order mark or no newline at the end: the edit keeps them and changes no other line. Test in Task 4.
5. The history of the branch was rewritten (force push), so that the commit of the page or of the servers' checkout is not on it: a sentence that says so and what to do, and nothing is overwritten. Test in Tasks 7 and 9.

## File Structure

| File | Responsibility |
|---|---|
| `internal/units/units.go`, `running.go` | a held server gets its new list; whether the list differs from what runs |
| `cmd/dzo/job.go`, `updates.go` | the site as it is when the unit is written; the snapshot |
| `internal/configedit/` (new): `mods.go`, `settings.go`, `edit.go`, `check.go`, `plan.go` | lines of mods; lines of settings; the type of an edit and applying a list of them; the net; edits from a wanted list, message, diff |
| `internal/site/lock.go`, `clone.go` (new) | lock on the servers' checkout; git for a clone that dzo owns |
| `internal/savejob/` (new): `record.go`, `store.go`, `run.go`, `recover.go` | a save: types, files, phases, what became of a killed one |
| `cmd/dzo/save.go` (new) | the hidden command of the service, and its download, check and apply |
| `internal/configview/` (new): `mirror.go`, `view.go`, `preview.go` | the newest commit; what the pages show; the review |
| `internal/control/save.go` (new) | launch, cancel, state and audit of a save |
| `internal/api/edit.go`, `internal/apiclient/edit.go` (new) | routes and client |
| `internal/web/settings.go`, `review.go`, `templates/settings.html`, `review.html`, `static/settings.js` (new) | the pages |

The branch is complete and releasable after Task 3 (restart job), Task 6 (command line), Task 12 (API) and Task 16.

---

### Task 1: A held-back server gets its new mod list (G9)

**Files:**
- Modify: `internal/units/units.go` (`desiredOf`), `internal/units/putback.go` if `unitGens` needs it
- Test: `internal/units/units_test.go`, `cmd/dzo/apply_test.go`

**Interfaces:**
- Consumes: `unitGens(o, name) (Gens, bool)`, `GensOf`, `(*resolve.Instance).At(cfg, g)`
- Produces: `func kept(unit, now Gens) Gens`: the build of `unit`; for each mod of `now` its version in `unit`, else that in `now`

- [ ] **Step 1: Write the failing tests** with `newEnv`:

```go
func TestAHeldServerGetsItsNewModList(t *testing.T)
// unit runs mod A at gen 1; gen 2 of A installed (pending); B added to the list, C removed from it
// -> the unit names A at gen 1, B at its current gen, no C; the build stays; the "pending" warning stays
func TestAHeldServerKeepsItsUnitWithoutAListChange(t *testing.T) // only gen 2 waits -> file byte-identical, Unchanged
func TestAHeldServerWhoseVersionIsGone(t *testing.T)             // gen 1 deleted -> the unit file stays as it is, with a warning
func TestAHeldServerStillHasAPendingUpdate(t *testing.T)         // after the rewrite Pending(inst) still names A
```

  In `apply_test.go`: `TestAStartAfterAListChangeLoadsTheNewList`: after the sync, the render of a start by systemd gets the same mods that the unit names.
- [ ] **Step 2: Run** `go test ./internal/units/ -run Held`. Expected: the first test fails, the unit still names C.
- [ ] **Step 3: Implement.** In the branch that sets `f.Hold`, write the unit of `inst.At(o.Cfg, kept(unit, GensOf(inst)))` instead. If `At` fails, hold as today. `Record` and the applied generations must stay those of the unit, so that the mods still count as waiting.
- [ ] **Step 4: Run** `go test ./internal/units/ ./cmd/dzo/`. Expected: PASS.
- [ ] **Step 5: Commit** `fix: a server that waits for a restart gets a changed mod list`

---

### Task 2: The restart job writes the unit from the site as it is then (G11)

**Files:**
- Modify: `cmd/dzo/job.go` (`downtime`, `look`, `syncUnits`), `cmd/dzo/updates.go` (`deployFunc`)
- Test: `cmd/dzo/downtime_test.go`

**Interfaces:**
- Produces: `var errSiteChanged = errors.New("the configuration was changed meanwhile")`, returned by `syncUnits` with nothing written; `func (d *downtime) reload() error` loads the site and calls `look`

- [ ] **Step 1: Write the failing tests** (a `pre_update` hook or the fake snapshot changes `instance.yaml`):

```go
func TestAChangeDuringTheHooksIsNotOverwritten(t *testing.T) // restart: the unit has the new list, and so has the start
func TestAChangeDuringAPlainStartIsNotOverwritten(t *testing.T)
func TestASiteThatBreaksDuringTheJob(t *testing.T)           // file is not YAML any more -> the unit is that of the site as it was read, the server starts, a warning
func TestAnotherServersChangeDoesNotRepeatTheStep(t *testing.T)
func TestAModMissingAfterTheChange(t *testing.T)             // new list has a mod that is not installed -> as before the change, the server starts
```

- [ ] **Step 2: Run** `TMPDIR=/dev/shm go test ./cmd/dzo/ -run 'AChange|ASiteThat|AnotherServers|AModMissing'`. Expected: the first two fail.
- [ ] **Step 3: Implement.** In `o.Check`, under the lock of the units, load the site again and compare `Instances[name]`, `Site` and the integrations that this server uses with those of `d.tree` (`reflect.DeepEqual`). Different: `errSiteChanged`, and `deployFunc` calls `d.reload()` and repeats as for `errMoreMods`. A site that does not load, or a server that has something missing in it, is a warning, and the job goes on with what it has read. After five repeats it goes on with what it has.
- [ ] **Step 4: Run** the same and `go test ./internal/jobs/`. Expected: PASS.
- [ ] **Step 5: Commit** `fix: a restart does not overwrite a configuration applied meanwhile`

---

### Task 3: A snapshot before a changed mod list (G6)

**Files:**
- Modify: `internal/units/running.go`, `cmd/dzo/updates.go`, `cmd/dzo/job.go`, `internal/jobs/runner.go`, `internal/jobs/history.go`, `internal/web/restarts.go`
- Docs: `docs/backups.rst`, `docs/mods-and-updates.rst`
- Test: `internal/units/running_test.go`, `cmd/dzo/downtime_test.go`, `internal/jobs/runner_test.go`, `internal/web/restarts_test.go`

**Interfaces:**
- Produces:
  - `func ListChanged(inst *resolve.Instance) (added, removed []string)`: against `Running(inst)`, by name, not by order; nothing without a record of a run
  - `Steps.Note func() string`, asked after `Down`; the runner puts it into `Record.Note` and the new `Entry.Note string` (`json:"note,omitempty"`)

- [ ] **Step 1: Write the failing tests**

```go
func TestASnapshotBeforeAChangedModList(t *testing.T)   // restart and start, no mod waits, one mod removed -> one mod_update snapshot, before the unit
func TestNoSnapshotForAnUnchangedModList(t *testing.T)  // also after a mere change of order
func TestBackupBeforeSwitchesTheListSnapshotOff(t *testing.T)
func TestAFailedListSnapshotDoesNotKeepTheServerDown(t *testing.T)
// -> starts with the new list; one notify.KindJobFailed; Entry.Result done, Entry.Note "no snapshot before the changed mod list: <error>"
func TestAFailedSnapshotWithAWaitingUpdateHoldsTheUpdate(t *testing.T) // as today: the old versions run on, with the new list
func TestTheHistoryShowsTheNote(t *testing.T)           // web row
```

- [ ] **Step 2: Run** `TMPDIR=/dev/shm go test ./cmd/dzo/ ./internal/units/ ./internal/jobs/ ./internal/web/ -run 'Snapshot|ListChanged|Note'`. Expected: build failure.
- [ ] **Step 3: Implement.** Without waiting mods but with a changed list, `deployFunc` takes `pointSnapshot` with `backup.ModUpdate`, without the hooks. Its error is a warning, a note and an alert.
- [ ] **Step 4: Run** the same, then `make docs`. Expected: PASS.
- [ ] **Step 5: Commit** `backup: take the mod_update snapshot for a changed mod list too`

---

### Task 4: Edit the lines of a mod list (spec 5)

**Files:**
- Create: `internal/configedit/mods.go`, `edit.go`, `check.go` and their tests, `internal/configedit/fuzz_test.go`
- Modify: `Makefile` (`FUZZ_TARGETS`: `internal/configedit:FuzzEdits`)

**Interfaces:**
- Produces:

```go
// Entry is a line (or several) of the mods list, switched on or off.
type Entry struct {
	Ref  site.ModRef
	On   bool
	N    int    // which of the entries with the same Ref.Key(), 0 is the first
	Note string // the comment at its end, without "#", "" without one
}

type Action string
const (
	ModAdd    Action = "mod_add"
	ModRemove Action = "mod_remove"
	ModOff    Action = "mod_off"
	ModOn     Action = "mod_on"
	ModMove   Action = "mod_move"
)

// Edit is one change. The edits of a file count one after the other: N and To mean the file with those before.
type Edit struct {
	Instance string `json:"instance,omitempty"` // "" for the site defaults
	Action   Action `json:"action"`
	Mod      string `json:"mod,omitempty"` // site.ModRef.Key()
	N        int    `json:"n,omitempty"`
	To       int    `json:"to,omitempty"` // mod_move: its place among all entries afterwards, on or off
	Local    bool   `json:"local,omitempty"`  // mod_add
	Server   bool   `json:"server,omitempty"` // mod_add
	Title    string `json:"title,omitempty"`  // mod_add
}

type UnsafeError struct{ Path, Why string } // "... this change has to be made in git"
type GoneError struct{ Mod string }        // the entry that an edit names is not there

func Entries(file []byte) ([]Entry, error)
func EditMods(file []byte, edits []Edit) ([]byte, error)
```

- [ ] **Step 1: Write the failing tests.** One table, `TestEditMods`, with input, edits and the exact file afterwards. The lists imitate the owner's style (`  - {id: 1}  # Name`, `#  - {id: 2}  # Name`); no line is copied from the live site. Rows, each its own subtest:
  - every action on: flow entries, block entries (`- id: 1` with `server: true` below), mixed indents (the off line aligns with the others when it is switched on), first, middle and last entry;
  - `#- {id: 1}`, `# - {id: 1}` and `#  - {id: 1}` are entries; `# - see the wiki`, `# {id: 1}` and a line after the next key of the file are not;
  - comments between entries stay in their place, also for a move across them; the end comment goes along;
  - add: after the last active entry, before switched-off ones below it; `- {id: 123, server: true}  # Title`; local `- {local: name}`; to `mods: []`, to a missing `mods:` (new block at the end) and to a list with only switched-off entries;
  - the last active entry switched off or removed: `mods:` with only comments below it, which loads as an empty list; with nothing below it `mods: []`;
  - the same mod on and off, and off twice: `N` picks the entry; `mod_on` of a mod that is on already is refused;
  - a title with `# " \n` `\u202e` control characters, or 300 characters: one line of at most 80 printable characters;
  - CRLF, byte order mark, no newline at the end: kept, and no other line differs;
  - refused with `UnsafeError`: `mods: [{id: 1}]`, an anchor or alias in the list, two documents, a tab-indented file, a duplicate `mods:` key.

  Then `FuzzEdits(f, file []byte, seed uint64)`: random edits from the seed on a random file. It must hold: an error and no output, or: the parsed file equals the old one with exactly these changes in a model (`[]Entry` changed by a plain slice function in the test), and all other lines are the same in the same order.
- [ ] **Step 2: Run** `go test ./internal/configedit/`. Expected: build failure.
- [ ] **Step 3: Implement.** Work on lines; take the ranges of the active entries from the `Line` of the `yaml.Node`s, and try each comment line within or directly below the list as an entry after taking away the `#`. `check.go` is the net: parse the result, compare it as `map[string]any` with the old content after the same change in the model, and compare the untouched lines. Any difference is an `UnsafeError`.
- [ ] **Step 4: Run** `go test ./internal/configedit/ && go test -run '^$' -fuzz '^FuzzEdits$' -fuzztime 60s -parallel 12 ./internal/configedit/`. Expected: PASS, no crasher. Commit a crasher's input with its fix.
- [ ] **Step 5: Commit** `site: edit single lines of a mod list`

---

### Task 5: Edit settings, and lists of edits

**Files:**
- Create: `internal/configedit/settings.go`, `plan.go` and their tests
- Modify: `internal/configedit/edit.go`, `internal/product/schedule.go` (export the parser of a range as `ParseRange(string) (start, end time.Duration, err error)`)

**Interfaces:**
- Produces:

```go
const (
	Set      Action = "set"       // Setting and Value
	Reset    Action = "reset"     // Setting: back to the default, the line goes
	QuietOff Action = "quiet_off" // comment the line out
	QuietOn  Action = "quiet_on"  // take it back in
)
// new fields of Edit: Setting string `json:"setting,omitempty"`; Value json.RawMessage `json:"value,omitempty"`

type Kind string // "times", "ranges", "duration", "minutes", "minute", "bool", "text", "policy"
type Field struct{ Path string; Kind Kind; Advanced bool }
func Fields() []Field // in the order of the page

type FieldError struct{ Index int; Field, Text string } // Index of the edit
func Validate(edits []Edit) error                         // at most 200 edits, all errors of one edit as one FieldError

// Value is what a file says about a setting. Off is the value in a commented-out line (quiet hours only).
type Value struct{ Own, Off json.RawMessage }
func Values(file []byte, instance bool) (map[string]Value, error)

// ApplyAll returns the new content of the files that the edits change, by path below the site. read returns
// site.ErrLink (new, internal/site/clone.go) for a symlink, which becomes an UnsafeError.
func ApplyAll(read func(path string) ([]byte, error), edits []Edit) (map[string][]byte, error)
// Conflicts returns the edits whose mod list or setting is not the same in base and now.
func Conflicts(base, now func(path string) ([]byte, error), edits []Edit) ([]Edit, error)

type Wanted struct{ From int; On bool; Add *Edit } // From is the index in was, -1 with Add
func Plan(instance string, was []Entry, want []Wanted) []Edit
func Message(edits []Edit, title func(instance, mod string) string) string
type DiffLine struct{ Op, Text string } // Op "-" or "+"
func Lines(old, new []byte) []DiffLine
```

- [ ] **Step 1: Write the failing tests.**
  - `TestFields`: exactly `restarts.schedule`, `restarts.announce.{minutes,lock,kick,text}`, `updates.{policy,quiet_hours,min_restart_interval,window,check_interval,batch_delay,max_delay,restart_minute,apply_with_scheduled_restart}`, `updates.restart_announce.{minutes,lock,kick,text}`. Advanced: `window`, `check_interval`, `batch_delay`, `max_delay`, `restart_minute`, `apply_with_scheduled_restart` and both `text`.
  - `TestSet`, a table with exact files: replace on the line with the comment and its column kept; a key in a flow mapping (`restart_announce: {minutes: 30, lock: 7, kick: 3}  # note`) changed, added and removed inside the braces; a key added to a block with its indent; a missing block added at the end of the file, and in `defaults:` for the site; a schedule in block style replaced by `["04:00", "Mon,Thu 16:00"]`; `reset` deletes the line, and a block that would be empty with it. Durations are written as `1h30m`, lists in flow style with double quotes. A list in block style with comments in it, and a commented-out block, are left alone or an `UnsafeError`, never changed.
  - `TestQuietHours`: off gives `#quiet_hours: [...]` at the same place; with quiet hours in the defaults also `quiet_hours: []` below it; on removes that and takes the line back in; on without such a line is a `GoneError`; the defaults of the same save count.
  - `TestValidate`: times by `site.ParseRestartTime`, ranges by `product.ParseRange`, `minutes >= lock >= kick >= 0`, at most 1440, `restart_minute` 0 to 59, durations 0 to 30 days, texts of at most 400 characters without control characters, at most 48 times or ranges, unknown setting, unknown server name form. The error names the field.
  - `TestAValueThatCannotWin` (G7): `false`, `0` or `""` of a server against a default that is set is a `FieldError` "the site default is …, and a server cannot set 0 against it"; `restart_minute: 0` and `[]` are fine.
  - `TestApplyAll`: a swap on one server and a `mod_off` on two others gives three files; an unknown server is an error with its name; one bad edit gives no files.
  - `TestConflicts`: another comment, setting or server changed in `now` is none; the edited list or setting changed is one, also if only a switched-off entry changed.
  - `TestPlan`, with random lists: `EditMods(Plan(was, want))` gives `want`; no edits for an unchanged list; one move for one dragged row.
  - `TestMessage`: `livonia: switch off Early Winter, switch on LivoniaWinterOverhaul`; several servers joined with `; `; at most 200 characters, then `… and 3 more changes`.
- [ ] **Step 2: Run** `go test ./internal/configedit/`. Expected: build failure.
- [ ] **Step 3: Implement**, with the net of Task 4 under every edit. Extend `FuzzEdits` with the settings. `Plan` uses the longest increasing subsequence of `From`, so that only the rows outside it move.
- [ ] **Step 4: Run** the tests and the fuzz command of Task 4. Expected: PASS.
- [ ] **Step 5: Commit** `site: edit single settings of a server and of the site defaults`

---

### Task 6: The command line uses the editor and the lock (spec 2, 3, 5)

**Files:**
- Create: `internal/site/lock.go`, `internal/site/lock_test.go`
- Modify: `cmd/dzo/mod.go` (add, remove), the command `dzo instance mods move`, `cmd/dzo/shortcuts.go` (site pull, commit, validate), `internal/site/repo.go`
- Docs: `docs/cli.rst`, `docs/mods-and-updates.rst`, `docs/configuration.rst` (`quiet_hours`, `window`)
- Test: `cmd/dzo/mod_test.go`, `site_test.go`

**Interfaces:**
- Consumes: `configedit.EditMods`, `site.AddMod/RemoveMod/MoveMod` as the fallback
- Produces: `func Lock(ctx context.Context, dbDir string) (unlock func(), err error)`: `site.lock`, polled like `units.lock`, at most 30 s, error "another dzo process works on the site checkout"

- [ ] **Step 1: Write the failing tests**

```go
func TestModCommandsKeepTheLayout(t *testing.T)       // add, remove, move on a file with comments: only the lines of the change differ (G4)
func TestRemoveKeepsTheSwitchedOffNeighbour(t *testing.T)
func TestModCommandsFallBack(t *testing.T)            // mods: [{id: 1}] -> as today, same output
func TestModAddWritesTheTitle(t *testing.T)           // # Title from Steam; none if Steam does not answer
func TestSiteCommandsWaitForTheLock(t *testing.T)     // pull, commit, add, remove, move; ctx ends -> the error above
func TestSiteCommitPushesExistingCommits(t *testing.T) // clean checkout, one commit ahead: --push prints "pushed 1 commit"; without --push "nothing to commit"
func TestValidateWarnsAboutRanges(t *testing.T)        // quiet_hours: ["18-24"] -> exit 0, "warning: livonia: updates.quiet_hours: ..."; also window, also the defaults (G8)
```

- [ ] **Step 2: Run** `TMPDIR=/dev/shm go test ./cmd/dzo/ ./internal/site/ -run 'ModCommands|Remove|ModAdd|Site|Validate'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The lock covers the edit of the file only, not the download before it. A file that is a symlink is an `UnsafeError`, so the old way.
- [ ] **Step 4: Run** the same and `make docs`. Expected: PASS.
- [ ] **Step 5: Commit** `mod: keep the layout of instance.yaml, and lock the site checkout`

---

### Task 7: Git for a clone that dzo owns

**Files:**
- Create: `internal/site/clone.go`, `internal/site/clone_test.go`
- Modify: `internal/site/repo.go`

**Interfaces:**
- Produces, on `*Repo` (new field `Batch bool`: git and ssh never ask, `GIT_TERMINAL_PROMPT=0`, `ssh -o BatchMode=yes -o ConnectTimeout=10`):

```go
type Commit struct{ ID, Author, Subject string; Time time.Time; Files []string }

func (r *Repo) Ensure(ctx context.Context, bare bool) error // clone; anew if broken or of another remote or branch
func (r *Repo) Fetch(ctx context.Context) (tip string, err error)
func (r *Repo) SetTo(ctx context.Context, commit string) error // that state, without any other file, ignored ones too
func (r *Repo) File(ctx context.Context, commit, path string) ([]byte, error) // fs.ErrNotExist; ErrLink for a symlink
func (r *Repo) Export(ctx context.Context, commit, dir string) error // the files of a commit, from a bare clone too
func (r *Repo) Log(ctx context.Context, from, to string, limit int) ([]Commit, error) // newest first
func (r *Repo) Contains(ctx context.Context, commit, in string) (bool, error) // false also for an unknown commit
func (r *Repo) CommitFiles(ctx context.Context, paths []string, author, message string) (id string, err error)
func (r *Repo) TryPush(ctx context.Context) error                 // --dry-run
func (r *Repo) PushCommit(ctx context.Context, id string) error   // ErrMoved if the branch has new commits
func (r *Repo) Dirty(ctx context.Context) ([]string, error)       // takes no lock of git
func (r *Repo) Ahead(ctx context.Context, tip string) ([]Commit, error)
func (r *Repo) FastForward(ctx context.Context, commit string) error // ErrDirty, ErrSplit
```

- [ ] **Step 1: Write the failing tests** with real git and a bare repository in `t.TempDir()`, `HOME` set to an empty directory:

```go
func TestEnsureMakesABrokenCloneAnew(t *testing.T)     // empty dir, .git without HEAD, a leftover index.lock, other remote, other branch
func TestSetToThrowsEverythingElseAway(t *testing.T)   // changed, untracked and ignored files, a nested repository
func TestCommitFilesTakesOnlyThese(t *testing.T)       // others changed too; needs no git identity on the host
func TestCommitNames(t *testing.T)                     // author "Bernd <web@dzo.invalid>", committer "dzo"; a name with <, >, newline, or empty ("dzo web")
func TestPushOntoANewCommit(t *testing.T)              // ErrMoved; a refusing pre-receive hook is another error, with its text
func TestARewrittenHistory(t *testing.T)               // Contains false, FastForward ErrSplit, no file changed
func TestAheadAndDirty(t *testing.T)                   // names; nothing written in .git
func TestExport(t *testing.T)                          // from a bare clone, twice into the same dir
func TestAnOptionLikeName(t *testing.T)                // a path or branch that begins with "-" is never an option
```

- [ ] **Step 2: Run** `go test ./internal/site/`. Expected: build failure.
- [ ] **Step 3: Implement.** `Export` uses an index file of its own (`GIT_INDEX_FILE`, `read-tree`, `checkout-index -a --prefix`). `ErrMoved` comes from `push --porcelain`, not from translated text; run git with `LC_ALL=C`. The errors must not contain a password of a URL.
- [ ] **Step 4: Run** the same with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `site: git operations for a clone of dzo`

---

### Task 8: The record of a save

**Files:**
- Create: `internal/savejob/record.go`, `store.go`, `store_test.go`

**Interfaces:**
- Produces:

```go
type Phase string // PhaseFetching = "fetching", ..., the eight of the Global Constraints
type Request struct {
	ID, Actor, Author, Message string
	Base  string            // the commit that the page was made from
	Edits []configedit.Edit // none for "Fetch and apply"
}
type Download struct{ Mod, Title string; Done, Total int; Waiting bool } // Waiting for another Steam download
type Record struct {
	Request
	Phase                   Phase
	Began, Updated, Ended   time.Time
	Download                *Download
	Round                   int
	Commit                  string
	Pushed                  bool
	Along                   []site.Commit // of others, that came with it unseen
	Conflict                []Conflict
	Warnings                []string
	Error                   string
	Audited                 bool
}
type Conflict struct{ Edit configedit.Edit; By site.Commit; Theirs, Yours []configedit.DiffLine }
func (r Record) Final() bool
func (r Record) Stuck() bool // failed, and Pushed: "saved in git, not on the servers yet"

type Store struct{ Dir string } // paths.db
func (s Store) PutRequest(Request) error
func (s Store) TakeRequest(id string) (Request, error)
func (s Store) Load() (r Record, found bool, err error)
func (s Store) Save(Record) error
func (s Store) PutCancel(id string) error
func (s Store) Cancelled(id string) bool
```

  JSON names in snake case, like `jobs.Record`.
- [ ] **Step 1: Write the failing tests**: round trip; mode 0600 in 0750; a broken or oversized file (limit 1 MiB) is an error and not a panic; a cancel for another id does not count; a request is taken once; `Stuck` and `Final` by phase.
- [ ] **Step 2: Run** `go test ./internal/savejob/`. Expected: build failure.
- [ ] **Step 3: Implement** with `safefs.WriteFileSync` and `ReadFile`.
- [ ] **Step 4: Run** the same. Expected: PASS.
- [ ] **Step 5: Commit** `site: the record of a save from the web interface`

---

### Task 9: Run a save (spec 3 and 4)

**Files:**
- Create: `internal/savejob/run.go`, `recover.go`, `run_test.go`, `recover_test.go`

**Interfaces:**
- Consumes: Tasks 5, 6 (`site.Lock`), 7, 8
- Produces:

```go
type Steps struct {
	// Download installs what the site in dir lists and the host lacks, and the newest version of refresh.
	Download func(ctx context.Context, dir string, refresh []string, say func(Download)) (warnings []string, err error)
	// Check looks at the whole site in dir; changed are the servers whose mod list changes.
	Check func(ctx context.Context, dir string, changed []string) error
	// Load is the part of Check that only loads and resolves.
	Load  func(ctx context.Context, dir string) error
	Apply func(ctx context.Context) error // on the servers' checkout
	Scrub func(string) string
}
type Runner struct {
	Store          Store
	Clone, Servers *site.Repo
	Lock           func(context.Context) (func(), error)
	Steps          Steps
	Now            func() time.Time
	Poll           <-chan time.Time // looks for a cancel; nil: every 200 ms
}
func (r Runner) Run(ctx context.Context, id string) error
// Recover closes the record of a save whose service is gone; it asks the remote about a noted commit.
func (r Runner) Recover(ctx context.Context) (Record, error)
```

- [ ] **Step 1: Write the failing tests** with real git and recording steps. After each one a helper checks: the servers' checkout loads, is clean, and is an ancestor of or equal to the remote branch.

```go
func TestASwapIsOneCommit(t *testing.T)                 // phases in order; one commit with only instance.yaml; message, author, second paragraph
func TestAFailureInEachPhase(t *testing.T)              // table; before the push: no commit on the remote, servers' checkout unchanged; Apply fails: Stuck, Error
func TestAKillInEachPhase(t *testing.T)                 // ctx cancelled at the phase, no more writes, then Recover -> failed, or Stuck when the remote has the commit
func TestTheAnswerOfThePushIsLost(t *testing.T)         // the push arrives, then an error -> goes on to applying
func TestSomebodyPushedBeforeTheDownload(t *testing.T)  // another server's file: on top of it, Along names it
func TestSomebodyPushedAfterTheDownload(t *testing.T)   // second round with Download and Check again; three new commits in a row -> "the repository changes too fast"
func TestTheSameListWasChanged(t *testing.T)            // Conflict with author and lines of both, before Download is called
func TestARewrittenBase(t *testing.T)                   // Base not on the branch -> "the history of the repository was rewritten, load the current state"
func TestTheServerIsNotInTheSiteAnyMore(t *testing.T)
func TestRefusedBeforeTheDownload(t *testing.T)         // table: dirty, unpushed commits, split histories, remote away, push refused; the text names files or commits and the commands
func TestDirtyDuringTheDownload(t *testing.T)           // -> failed before the push
func TestBrokenBefore(t *testing.T)                     // Check fails, Load without the edits fails -> "was broken before, by 1a2b3c4 of ..."
func TestAHookThatWritesIntoTheClone(t *testing.T)      // not in the commit, gone in the next save
func TestCancelUntilThePush(t *testing.T)               // in fetching, downloading (Download blocks until ctx ends), checking -> cancelled; once pushing has begun it counts no more
func TestASaveWithoutEdits(t *testing.T)                // fetch and apply: no commit; the servers' checkout at the tip; Download with no refresh
func TestAnEditThatChangesNothing(t *testing.T)         // the file is that already in the newest commit -> done, no empty commit
func TestTheRecordHasNoSecrets(t *testing.T)
func TestAFullDisk(t *testing.T)                        // Store.Save fails: before the push -> failed; after it the job goes on to applying
```

- [ ] **Step 2: Run** `go test ./internal/savejob/`. Expected: build failure.
- [ ] **Step 3: Implement.** Order in `pushing`: `Lock`, look for a cancel for the last time, `Dirty` and `Ahead` again, `Fetch` (moved: unlock, next round), `CommitFiles`, `Save` with `Commit`, `PushCommit` with a context of its own of 60 seconds. An error of the push other than `ErrMoved`: fetch and ask `Contains`. `FastForward` still under the lock, then unlock, then `Apply`. A `Conflict` carries the newest commit that touched the file.
- [ ] **Step 4: Run** `go test -race -count=3 ./internal/savejob/`. Expected: PASS.
- [ ] **Step 5: Commit** `site: a save checks, pushes and applies the edits`

---

### Task 10: The service of a save

**Files:**
- Create: `cmd/dzo/save.go`, `cmd/dzo/save_test.go`
- Modify: `internal/cache/store.go`, `internal/product/install.go`, `internal/product/job.go`, `cmd/dzo/job.go` (`scrubberOfAll`), `cmd/dzo/mod.go`, `cmd/dzo/instance.go`

**Interfaces:**
- Produces:
  - `dzo site save --id <id>` (hidden), the command of `dzo-apply@save.service`
  - `func saveRunner(cmd *cobra.Command, cfg *config.Config, configPath string) savejob.Runner`
  - `func cache.FlockContext(ctx context.Context, path string, waiting func()) (unlock func(), err error)`; `Installer.Waiting func()` and `Installer.Item func(id uint64)`, called when the lock is taken by another process and when steamcmd begins an item
  - `func checkSite(ctx context.Context, cmd *cobra.Command, cfg *config.Config, configPath, dir string, changed []string) error`

- [ ] **Step 1: Write the failing tests** with `newJobEnv`, a bare repository and the fake steamcmd of `steamcmd_test.go`:

```go
// after each: the servers' checkout loads, and every server and dzo serve have their units
func TestSaveAddsAMod(t *testing.T)                 // end to end: downloaded, post_download hook, pushed, applied; the unit names it
func TestSaveSwitchesAModOff(t *testing.T)          // no steamcmd and no request to Steam at all
func TestSaveInstallsWhatOthersAdded(t *testing.T)  // a commit of somebody else lists a mod that the host lacks
func TestSaveWithoutSteam(t *testing.T)             // a version is installed -> a warning; none -> failed; expired login -> names "dzo steam login"
func TestSaveCancelledWhileSteamIsBusy(t *testing.T) // the lock is held by another process; the record says waiting; cancel ends it
func TestSaveChecks(t *testing.T)                   // table: a file that does not load, a port used twice, a render that fails for the changed server -> nothing pushed
func TestSaveNeverRemovesAUnit(t *testing.T)        // the last dzo-admin switched off with serve.enabled unset -> refused, names serve.enabled; true -> done
func TestSaveRemovesAServerThatGitRemoved(t *testing.T) // removed by a commit of somebody else: allowed, as with an apply
func TestSaveLeavesTheResultOfTheApply(t *testing.T)    // apply.json has output and actor
func TestSaveGotASignal(t *testing.T)                   // SIGTERM in downloading -> failed, "ended by a signal"
func TestScrubberKnowsContainerEnv(t *testing.T)        // also a value from the clone, and one in an error of the YAML parser; values shorter than 4 characters stay
```

- [ ] **Step 2: Run** `TMPDIR=/dev/shm go test ./cmd/dzo/ -run 'Save|Scrubber'`. Expected: build failure.
- [ ] **Step 3: Implement.**
  - `Check` and `Load` use a copy of `cfg` with `Paths.Site` set to the clone: `LoadTree`, `resolve.Resolve` for every server, the port check of `internal/resolve`, `units.Sync` with `dryRun`, and for each changed server the dry run of `renderInstance`. Files of a server that is still in the site, or `dzo-serve.service`, in `Result.Removed` are an error.
  - `Download` builds a `modSet` with `collectMods`: the mods of `refresh`, and of all servers those without an installed generation. It calls `installMods`. All items stay in one run of steamcmd; `Item` comes from its output lines.
  - `Apply` calls the code of `dzo units sync --result` with the file of step 1, so that the last result shows in the same place.
- [ ] **Step 4: Run** the same, then `go test ./internal/cache/ ./internal/product/`. Expected: PASS.
- [ ] **Step 5: Commit** `site: the service that saves edits of the web interface`

---

### Task 11: What the pages show, and the review (spec 4, 6, 7)

**Files:**
- Create: `internal/configview/mirror.go`, `view.go`, `preview.go` and their tests
- Create: `internal/api/edit.go` (types only)

The spec leaves open how the newest commit is read. The pages get a bare clone of their own (`web/view.git`), so that reading never disturbs the clone of a running save.

**Interfaces:**
- Produces, in `internal/api` (JSON in snake case):

```go
type ConfigEntry struct { // a configedit.Entry
	Mod         string // site.ModRef.Key()
	ID          uint64 // 0 for a local mod
	Server      bool
	DebugClient bool
	On          bool
	N           int
	Name        string // the note, else the title from Steam, else the key
	Running     string // "", "starts" (from the next start) or "stops" (loaded until the next start)
}
type ConfigSetting struct { Field configedit.Field; Own, Off, Default json.RawMessage }
type ConfigView struct { // of a server, or of the defaults
	Commit   string
	Editable bool
	Why      []string       // why not, or why only in part
	Blocked  string         // "", "auto_push", "remote", "dirty", "ahead", "split", "unreachable"
	Mods     []ConfigEntry
	ModsWhy  string         // the list cannot be edited here, for example mods: [{id: 1}]
	Settings []ConfigSetting
	Ways     []string       // the announcement ways, shown only
	Locals   []string       // local mods of the repository that are not in the list
	Behind   []site.Commit  // in git, not on the servers yet
	Servers  []string       // for the defaults
}
type SaveBody struct { Base string; Edits []configedit.Edit; Message string }
type Preview struct {
	Files    []FileDiff     // Path, Lines []configedit.DiffLine
	Effects  []Scoped
	Warnings []Scoped
	AlsoIn   []AlsoIn       // Edit configedit.Edit (ready to add), Title string
	Along    []site.Commit
	Message  string
}
type WorkshopItem struct { ID uint64; Title string; Size int64; Updated time.Time; Listed bool }
```

  and in `internal/configview`:

```go
type Mirror struct { Repo *site.Repo; Dir string; Now func() time.Time } // Repo is bare
func (m *Mirror) Newest(ctx context.Context) (commit, tree string, err error) // fetches at most every 30 s, waits 5 s at most
type Viewer struct { Mirror *Mirror; Servers *site.Repo; Units func() (units.Options, error); Details func(context.Context, []uint64) (map[uint64]product.FileDetails, error); Next func(name string) time.Time; Scrub func(string) string }
func (v *Viewer) Instance(ctx context.Context, name string) (api.ConfigView, error)
func (v *Viewer) Defaults(ctx context.Context) (api.ConfigView, error)
func (v *Viewer) Preview(ctx context.Context, b api.SaveBody) (api.Preview, error)
```

- [ ] **Step 1: Write the failing tests** with real git:

```go
func TestNewestFetchesAtMostEvery30Seconds(t *testing.T)  // fake clock; ten callers at once make one fetch
func TestARemoteThatDoesNotAnswer(t *testing.T)           // the servers' checkout, Editable false, Blocked "unreachable"
func TestAMirrorOfAnotherRemoteOrHalfMade(t *testing.T)   // made anew; old trees are removed
func TestTheMirrorAndTheJobAtOnce(t *testing.T)           // a save runs in its clone while views are read
func TestBlocked(t *testing.T)                            // table of all values, with files, commits and commands in Why
func TestInstanceView(t *testing.T)                       // entries with names, Running from units.Running, own/off/default values, Locals, Behind
func TestTitlesFromSteam(t *testing.T)                    // asked once for all, kept a day; no answer within 3 s -> the key; never asks if every entry has a note
func TestPreview(t *testing.T)                            // lines of a swap; effects "at the next start, scheduled 18:00", "at the next update check", "at once"; "downloads 1.2 GB first"
func TestPreviewWarnings(t *testing.T)                    // items disappear, the snapshot only if one will be taken; dzo-admin; the last dzo-admin without serve.enabled; an item that Steam does not list
func TestPreviewOfADefault(t *testing.T)                  // names the servers whose own false or 0 it overrides (G7)
func TestAlsoIn(t *testing.T)                             // the same mod on at two other servers -> two ready edits; not for add, remove or move
func TestPreviewOfABadEdit(t *testing.T)                  // FieldError, UnsafeError, conflict with the newest commit
func TestNoForeignLinesAndNoSecrets(t *testing.T)         // container.env and serverDZ.cfg values in no field of any answer
```

- [ ] **Step 2: Run** `go test ./internal/configview/`. Expected: build failure.
- [ ] **Step 3: Implement.** `Newest` exports each commit once to `web/tree-<commit>` and removes the trees before it that no request reads. The preview applies the edits in memory and resolves the edited servers with a copy of the tree (`Tree.With(name, Instance)`, `Tree.WithDefaults`, new in `internal/site/tree.go`). It never downloads and never runs a hook; the full check is the job's.
- [ ] **Step 4: Run** the same with `-race`. Expected: PASS.
- [ ] **Step 5: Commit** `site: view and preview of the newest configuration`

---

### Task 12: Launch a save, and the API (spec 6)

**Files:**
- Create: `internal/control/save.go`, `internal/apiclient/edit.go` and tests
- Modify: `internal/api/edit.go`, `server.go`, `tokens.go`, `principal.go`, `internal/control/control.go` (`Watch`), `apply.go` (`ConfigState`), `cmd/dzo/serve.go`
- Docs: `docs/api.rst`, `docs/configuration.rst` (`auto_push`: the example and the text), `docs/operations.rst`
- Test: `internal/api/edit_test.go`, `internal/control/save_test.go`

**Interfaces:**
- Produces:

```go
const PermConfigEdit = "config.edit" // RoleAdmin, installationPerms

type Editor interface { // Server.Editor; nil answers 503 like a nil Control
	InstanceConfig(ctx context.Context, name string) (ConfigView, error)
	DefaultsConfig(ctx context.Context) (ConfigView, error)
	WorkshopItem(ctx context.Context, id uint64) (WorkshopItem, error)
	Preview(ctx context.Context, b SaveBody) (Preview, error)
	Save(ctx context.Context, b SaveBody, actor, author string) (id string, err error) // *SavingError with the record of the other
	SaveState(ctx context.Context) (SaveState, error)
	CancelSave(ctx context.Context, id string) error // ErrTooLate from pushing on
}
type SaveState struct { savejob.Record; Running bool }
```

  Client methods of the same names. Routes: the table of spec 6, verbatim. `GET .../config` needs `view` and at least the rank of an operator on that server.
- [ ] **Step 1: Write the failing tests**
  - API: every route for each role, for an admin on one server only, and for a restricted token; `400` with the field; `404` for a server that is not in the site; `409` for a running save (who and since when) and for a conflict; `503` without an editor; a body over 256 KiB; the rate limit; a view for an operator has one general sentence in `Why` and no `Behind`, `Blocked` stays; audit entries `config.preview` (refused only), `config.save`, `config.save_cancel`, each with servers.
  - Control: the unit `dzo-apply@save.service` with `RuntimeMaxSec=4h` and `TimeoutStopSec=90`; nothing of the request on the command line; two saves at the same moment give one unit and one `SavingError`; a launch that fails leaves a failed record; a cancel is answered when the record says `cancelled`; `Watch` calls `Recover` for a record without a service, also after a reboot, and not while systemd does not answer; one audit entry `config.saved` with commit and result, also if `dzo serve` was down at the end (`Audited`); `ConfigState.Applying` during the phase `applying`.
- [ ] **Step 2: Run** `go test ./internal/api/ ./internal/control/ ./internal/apiclient/`. Expected: build failure.
- [ ] **Step 3: Implement.** The author is the name of the person, or that of the token.
- [ ] **Step 4: Run** the same, `TMPDIR=/dev/shm go test ./cmd/dzo/`, `make docs`. Expected: PASS.
- [ ] **Step 5: Commit** `api: read, preview and save mods and update times`

---

### Task 13: The Settings tab with the mods (spec 7)

**Files:**
- Create: `internal/web/settings.go`, `settings_test.go`, `templates/settings.html`, `static/settings.js`, `e2e_settings_test.go`
- Modify: `internal/web/server.go`, `templates/layout.html` (tab), `static/app.css`, `.github/workflows/ci.yml`
- Docs: `docs/web.rst`

**Interfaces:**
- Consumes: `apiclient` of Task 12, `configedit.Plan`
- Produces:
  - `GET /b/{backend}/i/{instance}/settings`; `GET /b/{backend}/config/mods/{id}` (the part of the add dialog)
  - `func editsOf(form url.Values, v api.ConfigView, instance string) (api.SaveBody, error)`. The rows are the form fields `mod` in their order in the page, each `from:on` (`12:1`) or for an added one the JSON of its edit; `commit` is the base. Task 14 posts this form.

- [ ] **Step 1: Write the failing tests**
  - Handler: rows with name, ID as a workshop link, "server only", "from the next start" and "still loaded until the next start"; the counts "29 on, 7 off"; an operator sees the list without a control; a moderator sees no tab; each `Blocked` value with its explanation; an old `dzo serve` (404) hides the tab; names with HTML are escaped.
  - `TestEditsOf`: order, on and off, removed rows, added rows; a row twice or out of range is an error.
  - Browser (`TestE2ESettings…`): drag a row, move it with the buttons by keyboard, switch off, remove and undo, add by link and by ID, a mod that is in the list already is shown there, *Discard*, the question before leaving, phone width 375 without sideways scrolling.
- [ ] **Step 2: Run** `go test ./internal/web/ -run Settings`. Expected: FAIL.
- [ ] **Step 3: Implement.** The state of the page is the form itself: the script only moves rows, sets fields, counts the changes against `data-was`, and warns before leaving. Without JavaScript the list is shown read-only. New e2e part in `ci.yml`: `{name: settings, run: "^TestE2ESettings", skip: ""}`, and `general` skips `^TestE2E(Restart|Settings)`.
- [ ] **Step 4: Run** the same, `make e2e E2E_RUN='^TestE2ESettings'` and `make docs`. Expected: PASS. Look at the page in the light and dark theme.
- [ ] **Step 5: Commit** `web: the mods of a server in a Settings tab`

---

### Task 14: Review, save and what comes after

**Files:**
- Create: `internal/web/review.go`, `review_test.go`, `templates/review.html`
- Modify: `internal/web/settings.go`, `static/settings.js`, `static/app.css`, `templates/dashboard.html`
- Docs: `docs/web.rst`, `docs/troubleshooting.rst`

**Interfaces:**
- Consumes: `editsOf`, the client methods `Preview`, `Save`, `SaveState`, `CancelSave`
- Produces: `POST …/settings/review`, `POST /b/{backend}/config/save`, `GET /b/{backend}/config/save` (the part with the state), `POST /b/{backend}/config/save/cancel`; `func again(v api.ConfigView, r savejob.Record) (api.ConfigView, error)`: the page filled from a failed save

- [ ] **Step 1: Write the failing tests**
  - Handler: every part of the review of spec 7; a ticked "also on" adds its edit to the save; a refused edit is shown at its row or field; CSRF on all three posts; each phase in words, with "2 of 3: Name" and "waits for another Steam download"; *Cancel* only until `pushing`; for others "Bernd saves since 18:02", and no *Save*; done with commit, what waits for the next start, *Restart…*, and the commits that came along; a server that has reached `restart_limit` offers *Start*; `Stuck` and `Behind` offer *Fetch and apply*, for admins; conflict with who, when and both sides, and *Load the current state*.
  - `TestAgain`: the edits of the record on the current view; edits that do not fit any more are named and left out.
  - Browser: a swap in one save (one commit in a real bare repository, with the real runner and fake steps); a failed save opened again; a conflict; the page closed and opened during a save.
- [ ] **Step 2: Run** `go test ./internal/web/ -run 'Review|Save|Again|Settings'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The state is polled with htmx every 2 seconds while a save runs, and not otherwise.
- [ ] **Step 4: Run** the same, `make e2e E2E_RUN='^TestE2ESettings'`, `make docs`. Expected: PASS.
- [ ] **Step 5: Commit** `web: review and save changes of the configuration`

---

### Task 15: Restarts, update times and the site defaults

**Files:**
- Modify: `internal/web/settings.go`, `templates/settings.html`, `static/settings.js`, `static/app.css`, `templates/dashboard.html`
- Docs: `docs/web.rst`, `docs/configuration.rst`
- Test: `internal/web/settings_test.go`, `e2e_settings_test.go`

**Interfaces:**
- Consumes: `configedit.Fields`, `ConfigSetting`
- Produces: `GET` and the review for `/b/{backend}/settings` (the site defaults); `editsOf` also reads `set.<path>` (the value as text, one time or range per field) and `use.<path>` (`own`, `default`, and for quiet hours `off`)

- [ ] **Step 1: Write the failing tests**
  - Handler: each field with its explanation and "site default: 1h" or "own value"; the advanced ones folded, open if one of them has an own value; "No quiet hours" and "use the site default" are two choices, and "switched off: 18:00-24:00" offers to take it back in; a schedule entry with days is shown and kept, and can be typed; the ways are named, not editable; the time zone of the host is named; the defaults page is for admins only, is linked from the dashboard and the tab, and its review names the servers of G7.
  - `editsOf`: an untouched field gives no edit, also if its text form differs (`90m` and `1h30m`).
  - Browser: quiet hours off, saved, on again: the file is as before; a bad time shows the error at its field; keyboard only.
- [ ] **Step 2: Run** `go test ./internal/web/ -run Settings`. Expected: FAIL.
- [ ] **Step 3: Implement.** The explanations are in one Go map by `Field.Path`; a test holds that every field has one.
- [ ] **Step 4: Run** the same, `make e2e E2E_RUN='^TestE2ESettings'`, `make docs`. Expected: PASS.
- [ ] **Step 5: Commit** `web: edit the restart schedule and the update times`

---

### Task 16: Documentation sweep, changelog, final check

**Files:**
- Modify: `docs/overview.rst`, `docs/operations.rst`, `docs/web.rst`, `docs/mods-and-updates.rst`, `docs/troubleshooting.rst`, `docs/quickstart.rst`, `docs/development.rst`, `debian/changelog`

- [ ] **Step 1: Check the docs against spec "Documentation"** and add what is missing: the second clone and that it can be deleted; the service of a save and `journalctl --user -u dzo-apply@save`; a re-uploaded mod by hand (add the new ID, move it, switch the old one off, and `aliases`); a save that is refused or stuck, by each `Blocked` value; how to switch editing on.
- [ ] **Step 2: Changelog** for the next version. It says: who has `auto_push: true` gets editing for admins with the upgrade; an unrestricted admin token gets `config.edit`; the new snapshot; the layout of `dzo mod add`.
- [ ] **Step 3: Whole-branch check.** `make check` with `TMPDIR=/dev/shm`, its slow parts beside each other, then `make docs`, the Debian build and lintian. Expected: all pass, coverage at 85% or more, only the known lintian warnings.
- [ ] **Step 4: Screenshots** of the tab, the review and the defaults, light, dark and phone width, for the owner to look at.
- [ ] **Step 5: Commit** `docs: mods and update times in the web interface`

By hand before a release, with the owner's go-ahead, on the test host: the four checks at the end of spec "Testing".
