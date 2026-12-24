<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Web restarts, stops and schedule Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking. Use frontend-design:frontend-design for the CSS and markup of Tasks 14 and 15.

**Goal:** Restart, stop, start and cancel servers from the browser, with a schedule, a reason and waiting updates that are always true, on the dashboard, the overview and the map.

**Architecture:** Every restart, stop and start becomes a transient user service `dzo-job@<name>.service` that keeps its state in a record below `paths.db` (new package `internal/jobs`). The CLI, the timers, the update check and the API only launch jobs. A new package `internal/control` reads systemd, the records and the running generations, feeds them to the hubs of `dzo serve`, and carries out what the API asks for. A minutely watchdog cleans up what a dead job left behind.

**Tech Stack:** Go, systemd user units (257 or newer), `html/template`, htmx, the existing SSE stream, chromedp for browser tests. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-24-web-restarts-design.md`. Section numbers below ("spec 1") refer to its Design section, F1 to F16 to its table.

## Global Constraints

- AGENTS.md applies to every task: test first, `make check` before a push, total coverage at 85% or more, SPDX header in every new file, no new dependency, `context.Context` first, wrapped errors, no `time.Sleep` in tests, tests write only below `t.TempDir()`.
- systemd user units only, no root. Everything must also work in the appliance (`podman.mode: remote`).
- Restarts must happen while `dzo serve` and `dzo web` are down.
- `dzo web` talks to `dzo serve` through `/api/v1` only.
- Job unit: `dzo-job@<name>.service`. Files below `paths.db`, 0600, in directories 0750, written atomically: `jobs/<name>.json`, `jobs/<name>.log`, `jobs/<name>.control`, `jobs/requests/<id>.json`, `maintenance/<name>.json`, `restarts/<name>.jsonl` (newest 200 entries).
- Phases, verbatim: `checking`, `announcing`, `locked`, `kicked`, `stopping`, `deploying`, `starting`, `done`, `cancelled`, `failed`, plus `interrupted` for a record the watchdog closed.
- Only the unit states `inactive` and `failed` count as down.
- A message text never goes on a systemd command line.
- Given numbers: `minutes >= lock >= kick >= 0`, at most 1440 minutes; text at most 400 characters without control characters.
- Every mutating web request passes `csrfOK`; every action of the API writes an audit entry.
- Docs in Simplified Technical English, in the same commit as the behaviour. `make docs` must pass.
- Commits end with `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`. Do not push.
- Work in `/var/tmp/dzo-web-restarts` on `feature/web-restarts`. Do not touch the checkout below `~/workspace`, the live site repository or the units of a real server.

## Review Focus

1. The clock changes during a countdown or between two restarts (summer time): the restart stays at the announced instant, and the next restart shown is the one systemd will run. Test in Tasks 1 and 2.
2. The disk is full or `paths.db` is not writable when a job starts or changes phase: the job must not leave the server down or locked because it cannot write its record. Test in Task 4.
3. Two people press *Restart* and *Stop all* within the same second: one job per server, and both get a truthful answer. Test in Task 5.
4. A server is removed from the site, or its `instance.yaml` breaks, while its job counts down: the job finishes with what it has and starts the server again. Test in Task 6.
5. A message, mod name or actor with HTML, `${HOME}`, `%n` or a newline: shown and sent literally, never expanded. Test in Tasks 5 and 15.

## File Structure

| File | Responsibility |
|---|---|
| `internal/instance/systemd.go` (new) | read unit state and timers from systemd |
| `internal/instance/restart.go` | the countdown only; `Restarter` goes away |
| `internal/jobs/record.go`, `store.go`, `history.go`, `maintenance.go` (new) | types and files |
| `internal/jobs/runner.go`, `launch.go`, `watchdog.go` (new) | run a job; launch, cancel, take over; clean up |
| `internal/jobs/state.go` (new) | what the API and the web show of a server |
| `cmd/dzo/job.go` (new) | `dzo instance job`, the steps of a real job, following a job |
| `cmd/dzo/watchdog.go` (new) | `dzo watchdog` |
| `internal/units/running.go`, `lock.go` (new) | running generations; the lock of a sync |
| `internal/control/` (new) | state of the servers for `dzo serve`; launch, cancel, apply for the API |
| `internal/api/control.go`, `internal/apiclient/control.go` (new) | routes and client |
| `internal/web/restarts.go`, `templates/restarts.html`, `static/restart.js` (new) | the restart line, forms and actions |

The order gives three points at which the branch is complete and releasable: after Task 10 (command line, timers and updates), after Task 13 (API), after Task 16 (web and release).

---

### Task 1: Ask systemd for the truth

**Files:**
- Create: `internal/instance/systemd.go`, `internal/instance/systemd_test.go`
- Modify: `internal/instance/lifecycle.go` (`IsActive`), callers of `IsActive` in `cmd/dzo/{backup,instances,lifecycle,instance,rcon}.go`

**Interfaces:**
- Produces:
  - `func (l Lifecycle) State(ctx context.Context, name string) (string, error)`: the `ActiveState` of `dzo-<name>.service`
  - `func (l Lifecycle) UnitState(ctx context.Context, unit string) (string, error)`
  - `func Down(state string) bool`: true for `inactive` and `failed` only
  - `func (l Lifecycle) IsRunning(ctx context.Context, name string) (bool, error)`: `!Down(state)`; replaces `IsActive`
  - `type Schedule struct { Next time.Time; Known bool }`
  - `func (l Lifecycle) NextRestart(ctx context.Context, name string) (Schedule, error)`: zero `Next` with `Known` true means "no schedule"

- [ ] **Step 1: Write the failing tests** with a fake `systemctl` script, like `writeFakeSystemctl` in `lifecycle_test.go`:

```go
func TestBootingServerIsRunning(t *testing.T)      // ActiveState=activating -> IsRunning true (F13); also reloading, deactivating, active
func TestDownStates(t *testing.T)                  // inactive, failed -> false; systemctl exits 1 -> error, not "down"
func TestNextRestartAddsTheLeadOfTheTimer(t *testing.T)
// script prints the two blocks below; want Known, Next == time.Unix(1798164420, 0).Add(30*time.Minute)
//   Id=dzo-restart-x.timer\nLoadState=loaded\nNextElapseUSecRealtime=@1798164420\n\n
//   Id=dzo-restart-x.service\nLoadState=loaded\nExecStart={ path=/usr/bin/dzo ; argv[]=/usr/bin/dzo restart x --scheduled --minutes 30 --lock 7 --kick 3 ; ... }
func TestNextRestartWithoutATimer(t *testing.T)    // LoadState=not-found -> Known true, Next zero
func TestNextRestartUnknown(t *testing.T)          // systemctl fails -> error and Known false; empty NextElapse on a loaded timer -> Known false
func TestNextRestartOldTimerWithoutMinutes(t *testing.T) // argv has no --minutes -> Known false, never a guess
```

- [ ] **Step 2: Run** `go test ./internal/instance/ -run 'Booting|DownStates|NextRestart'`. Expected: build failure, undefined methods.
- [ ] **Step 3: Implement** with one call: `systemctl --user show --timestamp=unix -p Id,LoadState,ActiveState,NextElapseUSecRealtime,ExecStart <units>`. The output is one `key=value` block per unit, separated by an empty line. Read the lead from `--minutes N` in `argv[]`. An epoch second has no time zone, which is what fixes F14.
- [ ] **Step 4: Replace every `IsActive` call** with `IsRunning` and delete `IsActive`. One exception: `renderInstance` in `cmd/dzo/instance.go` must keep "state is `active`" (the render of a starting unit runs while it is `activating`), so it uses `State`. Where a caller ignored the error with `_` before a destructive step (`wipe`, `instance remove`, `restore`, `mission`), return the error instead.
- [ ] **Step 5: Run** `go test ./internal/instance/ ./cmd/dzo/`. Expected: PASS after the fake scripts of the older tests answer `show` too.
- [ ] **Step 6: Commit** `fix: a server that is still booting counts as running`

---

### Task 2: A countdown toward a fixed time

**Files:**
- Modify: `internal/instance/restart.go`, `internal/instance/restart_test.go`

**Interfaces:**
- Produces:

```go
type Countdown struct {
	Dial   func(ctx context.Context) (Commander, error)
	Notify func(ctx context.Context, way, typ, text string, seconds int) error
	Now    func() time.Time
	Sleep  func(ctx context.Context, d time.Duration)
	Log    func(format string, a ...any)
	// Poll is asked at least once a second. ErrCancelled tells the players, unlocks and ends the
	// countdown; any other error ends it as it is (a stop takes over).
	Poll func() error
	// Reached is told when the server was locked and when the players were kicked.
	Reached func(phase string) // "locked", "kicked"
}
type Progress struct{ Locked, Kicked bool }
var ErrUnreachable = errors.New("instance: RCon is not reachable")
func (c Countdown) Run(ctx context.Context, a Announcement, down time.Time, p Progress) error
```

- `Restarter` stays in this task and calls `Countdown.Run` with `down = Now()+Minutes`. Task 7 deletes it.

- [ ] **Step 1: Write a fake clock and the failing tests.** `type fakeClock struct{ t time.Time }` with `Now()` and `Sleep(ctx, d)`, which moves `t`. A commander can move it too, to stand for a slow RCon.

```go
func TestCountdownEndsAtTheGivenInstant(t *testing.T)   // every RCon command takes 3 s; Run returns with clock == down
func TestCountdownAcrossSummerTime(t *testing.T)        // Europe/Berlin, 2027-03-28 01:50, 20 minutes: ends 20 minutes later (03:10 local)
func TestCountdownResumesWithTheTimeLeft(t *testing.T)  // 30/7/3, started 25 minutes ago, Progress{}: no "in 27 minutes" is said again, #lock is sent at once, kick at 3 minutes
func TestCountdownResumedAfterTheKick(t *testing.T)     // Progress{Locked, Kicked}: no lock, no kick, waits for down
func TestCountdownResumedAfterTheEnd(t *testing.T)      // down is in the past, Progress{}: lock, kick, return at once
func TestCancelIsNoticedWithinASecond(t *testing.T)     // Poll returns ErrCancelled after 5 s: clock moved at most 6 s, "The restart was cancelled" said, #unlock sent
func TestTakeoverLeavesTheLock(t *testing.T)            // Poll returns errors.New("stop"): that error, no #unlock, nothing said
func TestShutdownUnlocks(t *testing.T)                  // ctx cancelled while locked: #unlock sent with a live context, ctx.Err() returned
func TestUnreachableAtTheStart(t *testing.T)            // Dial fails: ErrUnreachable at once
```

- [ ] **Step 2: Run** `go test ./internal/instance/ -run 'Countdown|Cancel|Takeover|Shutdown|Unreachable'`. Expected: FAIL.
- [ ] **Step 3: Implement.** For every step of `a.timeline()` wait until `down.Add(-step.left)` in pieces of at most one second, asking `Poll` after each. Announcements whose time has passed by more than a second are skipped; a passed lock or kick is carried out. Keep `redialer`, `deliver` and the retry rules as they are. The `debt` arithmetic goes away.
- [ ] **Step 4: Move the older restart tests** from `frozen` to `fakeClock`. Their expected commands stay exactly as they are.
- [ ] **Step 5: Run** `go test -race ./internal/instance/`. Expected: PASS.
- [ ] **Step 6: Commit** `instance: the countdown works toward a fixed time and can be resumed`

---

### Task 3: Records, marks and history on disk

**Files:**
- Create: `internal/jobs/doc.go`, `record.go`, `store.go`, `history.go`, `maintenance.go` and tests

**Interfaces:**
- Produces (package `jobs`; imports `internal/instance`, never `units`, `serve` or `api`):

```go
type Kind string   // KindRestart "restart", KindStop "stop", KindStart "start"
type Reason string // ReasonScheduled "scheduled", ReasonUpdate "update", ReasonManual "manual", ReasonUpgrade "upgrade",
                   // ReasonReboot "reboot", ReasonCrash "crash"
type Phase string  // Phase constants as in Global Constraints: PhaseChecking ... PhaseInterrupted

type Timeline struct { Minutes, Lock, Kick int; Text string } // json: minutes, lock, kick, text
func (t Timeline) Validate() error

type Request struct {
	ID, Instance string; Kind Kind; Reason Reason
	Mods []string; Build string; Wipe bool
	Actor, Source string
	Timeline
	Check, StartAfterReboot, Stagger bool
	Created time.Time
}
type Record struct {
	Request
	PrevBuild string
	Began, LockAt, KickAt, DownAt time.Time
	Phase Phase
	Queued bool               // waits for the start of another server (Stagger)
	Points, Installed []string
	Note, Error, EndedBy string
	Relaunched bool; BootID string
	Updated time.Time
}
func (r Record) Final() bool        // done, cancelled, failed, interrupted
func (r Record) CountingDown() bool // checking, announcing, locked, kicked
func NewID() string                 // 16 hex digits

type Control struct { JobID string; Cancel bool; By string; Stop *Request }
type Mark struct { Since time.Time; By, Message, BootID string; StartAfterReboot bool }
type Entry struct { ID string; Time time.Time; Kind Kind; Reason Reason; Mods []string; Build, Actor, Source string
	Result Phase; Error, EndedBy string; Seconds int }

type Store struct{ Dir string } // paths.db
func (s Store) Load(name string) (Record, bool, error)
func (s Store) Save(r Record) error
func (s Store) PutRequest(r Request) error;  func (s Store) TakeRequest(id string) (Request, error)
func (s Store) PutControl(name string, c Control) error; func (s Store) TakeControl(name, jobID string) (Control, bool)
func (s Store) Lock(name string) (unlock func(), err error)
func (s Store) Mark(name string) (Mark, bool, error); SetMark(name string, m Mark) error; ClearMark(name string) error; MarkPath(name string) string
func (s Store) Append(name string, e Entry) error; func (s Store) History(name string, limit int) ([]Entry, error) // newest first
func (s Store) Forget(name string) error // everything of a removed server
func Held(h []Entry) (held bool, why string)
func LastRestart(h []Entry) time.Time
func BootID() (string, error) // /proc/sys/kernel/random/boot_id
```

All JSON keys are lower case with underscores (`started_by` is not used; the actor is `actor`). Zero times are left out (`omitzero`).

- [ ] **Step 1: Write the failing tests:**

```go
func TestStoreRejectsNamesThatLeaveTheDirectory(t *testing.T) // "../x", "a/b", "", ".": every method errors
func TestFilesAreSecretAndAtomic(t *testing.T)     // mode 0600; a reader in a loop never sees a half-written record (-race)
func TestTakeRequestRemovesIt(t *testing.T)        // second TakeRequest errors; an id that is not 16 hex digits errors
func TestControlForAnotherJobIsDropped(t *testing.T) // TakeControl("x", "new") with a control for "old": false, file gone (F5)
func TestHistoryKeepsTheNewest200(t *testing.T)    // 250 appends from 5 goroutines: 200 lines, newest first, all valid JSON
func TestHistorySkipsABrokenLine(t *testing.T)
func TestTimelineValidate(t *testing.T)            // 30/7/3 ok; 0/0/0 ok; 5/7/3, -1/0/0, 1441/0/0, 401 characters, "a\nb": errors
func TestHeld(t *testing.T)
// newest first: [cancelled] -> held; [update failed] -> held; [crash done, cancelled] -> still held; [reboot done, cancelled] -> still held;
// [scheduled done, cancelled] -> not held; [manual start done, cancelled] -> not held; [manual failed, cancelled] -> held; [] -> not held
func TestLastRestart(t *testing.T)                 // newest done entry of any reason, also crash and reboot; stops do not count
```

- [ ] **Step 2: Run** `go test ./internal/jobs/`. Expected: FAIL.
- [ ] **Step 3: Implement.** Locks are `flock` on `<file>.lock`, as in `internal/admin/audit.go`. A stop that is `done` is not a restart for `LastRestart`, and does not end a hold.
- [ ] **Step 4: Run** `go test -race ./internal/jobs/`. Expected: PASS.
- [ ] **Step 5: Commit** `jobs: records, maintenance marks and the restart history`

---

### Task 4: Run a job

**Files:**
- Create: `internal/jobs/runner.go`, `internal/jobs/runner_test.go`

**Interfaces:**
- Consumes: Tasks 1 to 3.
- Produces:

```go
type Server interface {
	State(ctx context.Context, name string) (string, error)
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
} // instance.Lifecycle is one

type Steps struct {
	Check func(ctx context.Context) error
	// Down runs while the server is down: hooks, snapshot, wipe, unit switch. done reports whether a point is
	// finished, finish records one. It returns the mods it installed.
	Down  func(ctx context.Context, r Record, done func(point string) bool, finish func(point string) error) (installed []string, err error)
	Rules func(r Record) []instance.AnnounceRule
	Dial, Notify // as in instance.Countdown
}
type Runner struct {
	Store Store; Server Server; Steps Steps; BootID string
	Now func() time.Time; Sleep func(context.Context, time.Duration)
	Event func(ctx context.Context, ev notify.Event); Log func(string, ...any)
}
func (r Runner) Run(ctx context.Context, name, id string) (Record, error)
```

The rules of `Run`, from spec 1:

| Phase | Does | Then |
|---|---|---|
| (new) | takes the request, clears an old control, sets `Began`, saves | `checking` if `Check`, else `announcing`; a server that is down goes straight to `stopping` |
| `checking` | `Steps.Check`; an error ends the job as `failed`, nothing announced | sets the times: `DownAt = now + Minutes`, `LockAt`, `KickAt`; `announcing` |
| `announcing`, `locked`, `kicked` | `Countdown.Run` toward `DownAt`; `ErrUnreachable` sets `Note` "RCon was not reachable, no announcement" | `stopping` |
| `stopping` | `Server.Stop`, always, also when the state looks down (not for a start) | a stop: write the mark, `done`; else `deploying` |
| `deploying` | takes the start lock if `Stagger` (polling, `Queued` true meanwhile), then `Steps.Down`; its error goes to `Error`, the server starts unchanged | `starting` |
| `starting` | clears the mark, `Server.Start`, which returns when the server is healthy | `done`, or `failed` if `Error` is set or the start failed |

- `Server.Stop`, `Steps.Down`, `Server.Start` and `Steps.Check` run beside a loop that takes controls once a second.
- A stop control takes the job over: the old request gets a history entry (`cancelled`, `EndedBy` the stopper), the record gets the new request and ID. In the countdown it restarts at `announcing` with the new times. In `stopping` and `deploying` it finishes the step and does not start. In `starting` it calls `Server.Stop` at once.
- A cancel control is honoured while `CountingDown()`, ends as `cancelled` and sets `EndedBy`.
- When `ctx` ends (SIGTERM): in the countdown unlock and end as `cancelled`, `EndedBy` "system shutdown"; from `stopping` on return `ctx.Err()` and leave the record for the watchdog.
- A start for a server that runs ends as `done` with `Note` "was already running".
- Every final phase appends one history entry. A failed write of a record or history is logged and the job goes on.
- Events: `KindRestartStarted` when the countdown begins (Data `Reason`: "mod update", "scheduled", "manual" or "upgrade"), `KindModUpdateApplied` with `Count` when `Installed` is not empty, `KindJobFailed` on `failed`.

- [ ] **Step 1: Write the failing tests** with a fake `Server` (records calls, can block until released), a fake commander and the fake clock (move it to `internal/jobs/fake_test.go`):

```go
func TestRestartRunsThroughAllPhases(t *testing.T)     // phases saved in order; calls: stop, down, start; history: one entry, done
func TestStopWritesTheMarkAfterTheStop(t *testing.T)   // the mark is absent when Stop is called, present at the end; BootID and StartAfterReboot set
func TestStartInstallsUpdatesAndClearsTheMark(t *testing.T) // F16: no Stop, no countdown, Down called, mark gone before Start
func TestStartOfARunningServer(t *testing.T)
func TestResumeFromEveryPhase(t *testing.T)            // table over all seven phases: a second Runner with the saved record ends in the same state; calls per phase as in the table above
func TestResumeSkipsFinishedPoints(t *testing.T)       // Points ["pre_update","snapshot"]: done("snapshot") is true
func TestFailedDownStartsUnchanged(t *testing.T)       // Down errors: Start is called, phase failed, Error kept, KindJobFailed sent once
func TestFailedCheckChangesNothing(t *testing.T)       // no command to the commander, no Stop; phase failed
func TestCheckTimeDoesNotShortenTheCountdown(t *testing.T) // Check takes 4 minutes, Minutes 10: DownAt = end of check + 10m
func TestCancelInEachPhase(t *testing.T)               // checking..kicked -> cancelled; stopping.. -> the job goes on
func TestCancelWrittenWhileTheJobWasDead(t *testing.T) // control on disk before Run resumes: cancelled
func TestStopTakesOverInEachPhase(t *testing.T)        // countdown: new times, one Stop, no Start; deploying: Down finishes, no Start; starting: Stop within a second; two history entries, mark written
func TestShutdownInTheCountdownUnlocks(t *testing.T)
func TestShutdownWhileDownLeavesTheRecord(t *testing.T)
func TestStaggeredStartsRunOneAfterAnother(t *testing.T) // three jobs, blocking Start: never two Starts at once; a stop reaches a queued one
func TestUnwritableStoreStillRestarts(t *testing.T)    // Store.Dir turns read-only after the first save: Stop and Start still happen (Review Focus 2)
func TestEvents(t *testing.T)
```

- [ ] **Step 2: Run** `go test ./internal/jobs/ -run 'Restart|Stop|Start|Resume|Cancel|Shutdown|Unwritable|Events|Check'`. Expected: FAIL.
- [ ] **Step 3: Implement `Run`** as a loop over `Phase`; each phase is one method that returns the next phase. The record is guarded by a mutex, because `finish` is called from the goroutine of `Down` while the loop may take a job over.
- [ ] **Step 4: Run** `go test -race -count=5 ./internal/jobs/`. Expected: PASS.
- [ ] **Step 5: Commit** `jobs: run a restart, stop or start that survives a crash`

---

### Task 5: Launch, cancel, take over

**Files:**
- Create: `internal/jobs/launch.go`, `internal/jobs/launch_test.go`
- Modify: `internal/site/tree.go` (refuse an instance name that starts with `job@`), `internal/site/tree_test.go`
- Modify: `docs/superpowers/specs/2026-12-24-web-restarts-design.md`, spec 1: "Cancel writes a request with the job's id; the job looks for it every second" (no signal)

**Interfaces:**
- Produces:

```go
type Launcher struct {
	Store Store; LC instance.Lifecycle
	SystemdRun, Bin, ConfigPath string // "" SystemdRun is "systemd-run"; ConfigPath "" or the default is not passed
	Now func() time.Time; Sleep func(context.Context, time.Duration)
}
func UnitName(name string) string // "dzo-job@<name>.service"
func (l Launcher) Launch(ctx context.Context, r Request) (id string, err error)
func (l Launcher) Relaunch(ctx context.Context, r Record) error // same ID, for the watchdog
func (l Launcher) Cancel(ctx context.Context, name, id, by string) (Record, error) // id "" means the running one
func (l Launcher) Busy(ctx context.Context, name string) (*BusyError, error)
type BusyError struct{ Record Record } // Error(): `a restart of x is running (announcing, scheduled)`, with the actor if there is one
var ErrNoJob, ErrStaleJob, ErrTooLate error
```

- [ ] **Step 1: Write the failing tests** with fake `systemd-run` and `systemctl` scripts that record their arguments:

```go
func TestLaunchArguments(t *testing.T)
// --user --quiet --collect --unit=dzo-job@x.service -p Type=exec -p Restart=on-failure -p RestartPreventExitStatus=1
// -p RestartSec=2 -p StartLimitIntervalSec=600 -p StartLimitBurst=5 -p KillMode=mixed -p TimeoutStopSec=90
// --setenv=<instance.ServicePathEnv> -- /usr/bin/dzo instance job x <16 hex> [--config <path>]
func TestTextNeverReachesTheCommandLine(t *testing.T) // Text "${HOME} %n <b>\"": not in the arguments, literal in the request file, mode 0600
func TestSecondLaunchIsBusy(t *testing.T)             // systemd-run exits 1, unit activating: *BusyError with the record; the request file is gone
func TestLaunchFailureIsNotBusy(t *testing.T)         // systemd-run exits 1, unit inactive: an error with its output
func TestStopTakesOverARunningJob(t *testing.T)       // busy: control with the stop is written; returns when the record has the new ID
func TestStopWhenTheJobEndsMeanwhile(t *testing.T)    // the unit goes inactive before it takes the control: launched as a job of its own
func TestStopDuringAStopThatIsUnderWay(t *testing.T)  // record is a stop in `stopping`: BusyError
func TestRestartAndStopAllAtOnce(t *testing.T)        // concurrent Launch(restart) and Launch(stop): one unit, last record is the stop (Review Focus 3)
func TestCancel(t *testing.T)                         // no job: ErrNoJob; other id: ErrStaleJob; phase deploying: ErrTooLate; else a control with By
```

- [ ] **Step 2: Run** `go test ./internal/jobs/ -run 'Launch|Busy|Stop|Cancel|Text' ./internal/site/`. Expected: FAIL.
- [ ] **Step 3: Implement.** Decide "busy" from the state of the job's unit, never from the text of `systemd-run`. A taken-over stop waits up to 10 seconds for its ID, and launches at most 3 times. `Launch` calls `Timeline.Validate`.
- [ ] **Step 4: Run** `go test -race ./internal/jobs/ ./internal/site/`. Expected: PASS.
- [ ] **Step 5: Commit** `jobs: launch, cancel and take over a job through systemd-run`

---

### Task 6: The real steps, and what a server really runs

**Files:**
- Create: `cmd/dzo/job.go`, `cmd/dzo/job_test.go`, `internal/units/running.go`, `internal/units/running_test.go`
- Modify: `cmd/dzo/updates.go` (`deployFunc`), `cmd/dzo/lifecycle.go` (`upgradeFunc`), `cmd/dzo/instance.go` (`renderInstance`, command list), `internal/updates/updates.go` (`GC`, pending in `Check`), `cmd/dzo/logs.go` (crash summary)

**Interfaces:**
- Consumes: `jobs.Runner`, `jobs.Steps`.
- Produces:
  - `units.RecordRunning(inst *resolve.Instance) error`: copies the applied generations to `running.json` beside `generations.json`
  - `units.Running(inst *resolve.Instance) (Gens, bool)`: falls back to `Applied`
  - `units.Waiting(inst *resolve.Instance) []string`: mods whose running generation differs from the current one, sorted; never `build`
  - hidden command `dzo instance job <name> <id> [--config]`
  - `func jobSteps(cmd *cobra.Command, cfg *config.Config, configPath, name string) jobs.Steps`

- [ ] **Step 1: Write the failing tests:**

```go
func TestWaitingAfterApply(t *testing.T)        // running g1, `instance apply` records g2 as applied: Waiting still lists the mod (F11); units.Pending does not
func TestWaitingWithoutARunningRecord(t *testing.T) // falls back to Applied
func TestRenderOfAStartingUnitRecordsRunning(t *testing.T) // ActiveState activating: running.json written; active or inactive: untouched
func TestGCKeepsWhatRuns(t *testing.T)          // running g1, applied and current g2: GC(0) keeps g1 (F15)
func TestDeployAfterApplyTakesSnapshotAndHooks(t *testing.T) // F15: pre_update and post_update ran, points pre_update, snapshot, units, post_update
func TestDeployResumedSkipsHookAndSnapshot(t *testing.T)     // finished points: the hook script ran once
func TestUpgradeStepRestoresThePin(t *testing.T)             // unit sync fails: pinned build is Record.PrevBuild again, also on a resumed run
func TestJobWithABrokenSite(t *testing.T)       // instance.yaml breaks during the countdown: Down returns the error, the server is started, phase failed (Review Focus 4)
func TestJobExitCodes(t *testing.T)             // done and cancelled exit 0, failed exits 1
func TestCrashSummaryWritesHistory(t *testing.T) // SERVICE_RESULT=signal and no job: entry reason crash, done; success: none; a job in phase stopping: none
```

- [ ] **Step 2: Run** `go test ./internal/units/ ./internal/updates/ ./cmd/dzo/ -run 'Waiting|Running|GC|Deploy|Upgrade|Job|CrashSummary'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
  - `deployFunc` and `upgradeFunc` become `Steps.Down` functions that wrap each of `pre_update`, `snapshot`, `destructive`, `wipe`, `units`, `post_update` in `if !done(p) { ...; finish(p) }`. They use `units.Waiting` in place of `units.Pending`. `units` and `wipe` may run again. Until Task 7 the old callers pass a `done` that is always false.
  - The settings a job needs in its countdown (RCon address, password, rules) are resolved once at its start and kept, so a site that breaks later cannot end it.
  - `Steps.Check` is `renderInstance` as a dry run.
  - The command writes its log to stdout and to `jobs/<name>.log`, which a new ID truncates. SIGTERM cancels its context.
  - The job uses `lazyNotifier` and the dialer that `rconRestarter` has today.
- [ ] **Step 4: Run** `go test -race ./internal/units/ ./internal/updates/ ./cmd/dzo/`. Expected: PASS.
- [ ] **Step 5: Commit** `jobs: deploy, upgrade and crash history with the generations a server runs`

---

### Task 7: The command line goes through jobs

**Files:**
- Modify: `cmd/dzo/updates.go` (`newRestartCmd`, delete `rconRestarter`, `cancelCountdown`), `cmd/dzo/shortcuts.go`, `cmd/dzo/lifecycle.go` (upgrade, wipe), `cmd/dzo/instance.go`, `cmd/dzo/backup.go`, `cmd/dzo/rcon.go`, `cmd/dzo/instances.go`, `internal/instance/restart.go` (delete `Restarter`)
- Create: `cmd/dzo/jobfollow.go`, `cmd/dzo/jobfollow_test.go`
- Docs: `docs/operations.rst` (graceful restarts, stopping, the merge claim of F6), `docs/cli.rst`, `docs/mods-and-updates.rst`

**Interfaces:**
- Produces:
  - `func launcherOf(cmd *cobra.Command, cfg *config.Config, configPath string) jobs.Launcher`: honours `--command`, `--user` and a hidden `--systemd-run`
  - `func followJob(ctx context.Context, cmd *cobra.Command, l jobs.Launcher, name, id string) error`
  - `func refuseWhileBusy(ctx context.Context, l jobs.Launcher, name string) error`
  - hidden flag `dzo restart --scheduled` (reason `scheduled`, does not follow)
  - new flag `dzo stop --no-start-after-reboot`

- [ ] **Step 1: Write the failing tests.** The fake `systemd-run` writes a finished record for the ID it gets, so following ends:

```go
func TestRestartLaunchesAndFollows(t *testing.T)   // prints the job's log; exit 0 on done; error text on failed; "the restart was cancelled", exit 0
func TestScheduledRestartDoesNotFollow(t *testing.T)
func TestScheduledRestartSkipsMaintenance(t *testing.T)  // mark present: exit 0, "x is in maintenance, skipped", no systemd-run (F12)
func TestScheduledRestartSkipsARunningJob(t *testing.T)  // busy: exit 0 and a log line (F6)
func TestPlainStopWithABrokenConfig(t *testing.T)  // systemctl stop is called; stderr: "not marked as in maintenance"
func TestStopAllLaunchesEveryServerAtOnce(t *testing.T)  // both launched before either is followed; one failure: "1 instance(s) failed"
func TestStartAllIsStaggered(t *testing.T)         // both requests have Stagger
func TestCancelWithoutACountdown(t *testing.T)     // non-zero, "no countdown is running"
func TestOldCancelFileIsRemoved(t *testing.T)      // a restart-cancel file in the runtime directory is deleted and cancels nothing (F5)
func TestOtherCommandsRefuseWhileAJobRuns(t *testing.T)  // table: instance start, stop, restart, remove; restore; wipe --restart; rcon rotate --restart; mission commands that need a stopped server
func TestInterruptedFollowNamesTheCancelCommand(t *testing.T) // SIGINT: "the restart goes on; dzo restart x --cancel ends it"
```

- [ ] **Step 2: Run** `go test ./cmd/dzo/`. Expected: the new tests FAIL.
- [ ] **Step 3: Implement.** The actor is `$USER`, the source `cli`. `Engine.Apply` launches an update job and follows it until Task 10 changes the engine. `dzo instance remove` calls `Store.Forget`. Following reads `jobs/<name>.log` from its start and ends when the record with this ID is final; if the record belongs to a newer job, say who replaced it. `dzo instance start|stop|restart` stay plain `systemctl` calls behind `refuseWhileBusy`.
- [ ] **Step 4: Update the older CLI tests** that expected `systemctl stop` and `start` from `dzo stop`, `dzo start` and `dzo restart`: they now expect a launched request.
- [ ] **Step 5: Docs.** Describe jobs, following, cancel, maintenance, and that every restart installs the waiting mod updates. Replace the claim that restarts are merged with the real rule.
- [ ] **Step 6: Run** `go test -race ./... && make docs`. Expected: PASS.
- [ ] **Step 7: Commit** `restart, stop, start and upgrade run as systemd jobs`

---

### Task 8: Units: timers that carry their countdown, the maintenance condition

**Files:**
- Create: `internal/units/lock.go`
- Modify: `internal/units/units.go`, `internal/units/units_test.go`, `internal/instance/materialize.go` (`TimerUnit.Accuracy string`), `cmd/dzo/lifecycle.go` (`syncUnits`), `docs/overview.rst`

**Interfaces:**
- Consumes: `jobs.Store.MarkPath`.
- Produces: generated files `dzo-<name>.service.d/10-dzo-maintenance.conf` and `dzo-watchdog.{timer,service}` (`dzo watchdog`, minutely); `func reloadServe(ctx context.Context, lc instance.Lifecycle) error` in `cmd/dzo`.

- [ ] **Step 1: Write the failing tests:**

```go
func TestRestartTimerCarriesItsTimeline(t *testing.T) // ExecStart=... restart x --scheduled --minutes 30 --lock 7 --kick 3; AccuracySec=1s (F3)
func TestMaintenanceDropIn(t *testing.T)
// "[Unit]\nConditionPathExists=!<db>/maintenance/x.json\n" after Header, for a quadlet and a supervised unit, for a held one, and for one not installed yet
func TestDropInOfARemovedServerGoes(t *testing.T)     // file and empty directory removed; a foreign file in the directory keeps both
func TestDropInDoesNotTouchAHeldUnit(t *testing.T)
func TestParallelSyncs(t *testing.T)                  // 8 goroutines, stale files to remove: no error, no ENOENT, one final state (-race)
func TestSyncReloadsServe(t *testing.T)               // dzo-serve active: `reload dzo-serve.service`; inactive: not called; failing: a warning, exit 0; dry run: not called (F1)
```

- [ ] **Step 2: Run** `go test ./internal/units/ ./cmd/dzo/ -run 'Timer|DropIn|Maintenance|Parallel|Reload'`. Expected: FAIL.
- [ ] **Step 3: Implement.** `Sync` holds a `flock` on `<paths.db>/units.lock`, not in a dry run. A `%` in the path of the mark is written as `%%`. The scan for stale files looks into `dzo-*.service.d`. The reload comes after `daemon-reload`, for `units sync`, `instance apply` and the `units` step of a job.
- [ ] **Step 4: Run** `go test -race ./internal/units/ ./cmd/dzo/`. Expected: PASS.
- [ ] **Step 5: Commit** `units: the timer carries its countdown, and a marked server does not start`

---

### Task 9: The watchdog

**Files:**
- Create: `internal/jobs/watchdog.go`, `internal/jobs/watchdog_test.go`, `cmd/dzo/watchdog.go`, `cmd/dzo/watchdog_test.go`
- Modify: `cmd/dzo/root.go`, `docs/cli.rst`, `docs/overview.rst`, `docs/troubleshooting.rst`

**Interfaces:**
- Produces:

```go
type Watchdog struct {
	Store Store; Server Server; Launcher Launcher; BootID string
	Unlock func(ctx context.Context, name string) error
	Alert  func(ctx context.Context, name, what string)
	Now    func() time.Time; Log func(string, ...any)
}
func (w Watchdog) Check(ctx context.Context, name string) error
```

- [ ] **Step 1: Write the failing test** `TestWatchdog`, one table; "job" is a job unit that is not down:

| Found | Expected |
|---|---|
| unfinished record, job | nothing |
| record in the countdown, no job, server runs | `Unlock`, `interrupted`, history, alert |
| the same, `Unlock` fails | still closed, alert names the error |
| restart from `stopping` on, no job, server runs | `interrupted`, alert |
| restart from `stopping` on, no job, server down | `Relaunch` once (`Relaunched` true), alert |
| the same, `Relaunched` already | `failed`, `Server.Start` without waiting, alert |
| stop from `stopping` on, no job, same boot | `Relaunch` once |
| the same, another boot, `StartAfterReboot` | `interrupted`, no mark, server left alone or started |
| mark, server runs, no job | mark removed |
| mark of another boot, `StartAfterReboot`, server down | `Launch` start, reason `reboot`; the mark goes with the job |
| mark of another boot, not `StartAfterReboot` | nothing |
| mark of this boot, server down | nothing |
| server down, no mark, no record | nothing (spec 3) |
| `State` returns an error | nothing changed, error returned |
| request files older than an hour | removed |

Plus `TestWatchdogReadsTheRecordAgainUnderTheLock` (a job that finishes between the two reads is left alone) and `TestWatchdogCommandGoesOnAfterAnError` (server x fails, y is still handled, exit 1; a site that does not load falls back to the names in `jobs/` and `maintenance/`).

- [ ] **Step 2: Run** `go test ./internal/jobs/ ./cmd/dzo/ -run Watchdog`. Expected: FAIL.
- [ ] **Step 3: Implement.** "Without waiting" is `systemctl start --no-block`; add `func (l Lifecycle) StartNoBlock(ctx context.Context, name string) error` and include it in the `Server` interface. The alert is `notify.KindJobFailed`.
- [ ] **Step 4: Run** `go test -race ./internal/jobs/ ./cmd/dzo/`. Expected: PASS.
- [ ] **Step 5: Commit** `watchdog: finish or undo what a dead job left behind`

---

### Task 10: The update check only decides

**Files:**
- Modify: `internal/product/schedule.go`, `internal/product/schedule_test.go`, `internal/updates/updates.go`, `internal/updates/updates_test.go`, `cmd/dzo/updates.go` (delete `nextScheduledRestart`)
- Docs: `docs/configuration.rst` (`quiet_hours`, `max_delay`, `min_restart_interval`, `check_interval`: example comments and prose), `docs/mods-and-updates.rst`

**Interfaces:**
- Consumes: `units.Waiting`, `jobs.Held`, `jobs.LastRestart`, `Lifecycle.NextRestart`, `Launcher.Launch`.
- Produces: `updates.Engine` changes: `Apply` becomes `Launch func(ctx context.Context, inst *resolve.Instance, mods []string, a site.Announce) error`; `NextScheduledRestart func(ctx, inst) (instance.Schedule, error)`; new `History func(name string) ([]jobs.Entry, error)` and `Marked func(name string) bool`. `Outcome.Action` "applied" becomes "launched". `product.ScheduleInput` gets `Lead time.Duration`.

- [ ] **Step 1: Write the failing tests:**

```go
func TestQuietHoursWinOverMaxDelay(t *testing.T)     // max_delay exceeded, 21:00 in 20:00-23:00: not applied, "inside quiet_hours" (F10)
func TestCountdownMustEndOutsideQuietHours(t *testing.T) // quiet 20:00-23:00, lead 30m: 19:45 no, 19:25 yes, 22:45 no, 23:00 yes; also with max_delay exceeded
func TestMaxDelayOverridesTheRest(t *testing.T)      // window, batch_delay, min_restart_interval, scheduled restart, restart_minute
func TestDueToleratesTimerJitter(t *testing.T)       // interval 1h: a run 59m30s after the last refreshes; 50m does not (F8)
func TestWaitingIsComputedOnEveryRun(t *testing.T)   // not due, updates installed meanwhile: nothing launched (F8)
func TestPolicyUsesTheTimeOfEachServer(t *testing.T) // Launch moves the clock into quiet hours: the second server waits (F9)
func TestHeldServerIsNotRestarted(t *testing.T)      // history [cancelled]: "waiting", reason "a restart was cancelled; the updates install at the next restart" (F7)
func TestMarkedServerIsSkipped(t *testing.T)         // downloads still run
func TestBusyIsNotAFailure(t *testing.T)             // Launch returns *jobs.BusyError: "waiting", exit 0 (F6)
func TestUnknownScheduleDoesNotDefer(t *testing.T)   // NextScheduledRestart errors with apply_with_scheduled_restart: decided as without a schedule, logged
func TestMinRestartIntervalCountsEveryRestart(t *testing.T) // manual restart 10m ago; empty history: falls back to LastRestartAt
func TestStateIsSavedAfterEachServer(t *testing.T)   // the second Launch panics or errors: the first decision is on disk
```

- [ ] **Step 2: Run** `go test ./internal/product/ ./internal/updates/`. Expected: FAIL.
- [ ] **Step 3: Implement.** The tolerance is the smaller of 5 minutes and a quarter of the interval. Quiet hours are checked first, for `now` and for `now + Lead`. `KindRestartStarted`, `KindModUpdateApplied` and the per-server `KindJobFailed` leave the engine; the job sends them. `Pending` in the state file stays (the exporter reads it) and is written from `units.Waiting` plus `build`.
- [ ] **Step 4: Docs**, with the values of the tests as examples.
- [ ] **Step 5: Run** `go test -race ./... && make docs && make coverage-check`. Expected: PASS, coverage at least 85%.
- [ ] **Step 6: Commit** `updates: quiet hours always hold, and the check only starts jobs`

---

### Task 11: The state of every server in `dzo serve`

**Files:**
- Create: `internal/jobs/state.go`, `internal/control/control.go`, `internal/control/watch.go`, and tests
- Modify: `internal/admin/hub.go`, `internal/admin/registry.go`, `internal/serve/serve.go` (`AddHubs`, `Options`), `cmd/dzo/serve.go`, `internal/api/server.go` (`stream`, status routes), `internal/web/handlers.go` (`stream`), `docs/api.rst`

**Interfaces:**
- Produces:

```go
// package jobs
type State struct {
	Server      string     `json:"server"`                 // ActiveState, "" when unknown
	Job         *Record    `json:"job,omitempty"`          // the running job, or the last one if it failed
	Next        *time.Time `json:"next,omitempty"`
	NextUnknown bool       `json:"next_unknown,omitempty"`
	Waiting     []string   `json:"waiting,omitempty"`      // mods
	WaitingAt   *time.Time `json:"waiting_at,omitempty"`   // the next scheduled restart
	WaitingWhy  string     `json:"waiting_why,omitempty"`
	Maintenance *Mark      `json:"maintenance,omitempty"`
	Last        *Entry     `json:"last,omitempty"`
	Announce    Timeline   `json:"announce"`               // the server's defaults
}
func (s State) WithoutActors() State // actor, by and ended_by become "an admin"; also in Note

// package admin
func (h *Hub) SetRestart(s jobs.State) // emits "status" when it changed; Status gets Restart *jobs.State `json:"restart,omitempty"`

// package control
type Control struct { /* cfg, load, launcher, lifecycle, reg, clock */ }
func New(o Options) *Control
func (c *Control) State(ctx context.Context, name string) (jobs.State, error)
func (c *Control) Watch(ctx context.Context) // returns when ctx ends
```

- `Hub.NextRestart` (the function) is deleted. `Status.NextRestart` is filled from `Restart`: the running restart's `DownAt`, else `Next`.
- `internal/control` imports `units`, and `units` imports `serve`, so `serve` must not import `control`: `serve.Options` gets `Control interface { Watch(ctx context.Context); Reloaded(tree *site.Tree) }`, and `cmd/dzo/serve.go` passes `control.New(...)`. Task 12 adds the methods of `api.Control` to that interface.

- [ ] **Step 1: Write the failing tests:**

```go
func TestStateOfACountdown(t *testing.T)             // record announcing -> Job set, status.next_restart == DownAt
func TestStateNextComesFromSystemd(t *testing.T)     // site.yaml says 04:00, the timer says 05:00: 05:00 (F1)
func TestStateWhenSystemdDoesNotAnswer(t *testing.T) // NextUnknown true, Next nil, Server ""
func TestStateWaiting(t *testing.T)                  // names from units.Waiting, WaitingAt = Next, WaitingWhy = the engine's reason
func TestStateShowsAFailedJobUntilTheNext(t *testing.T) // failed: Job set; done, cancelled: Job nil, Last set
func TestWatchPushesWithoutAMod(t *testing.T)        // no Sync ever: a subscriber gets "status" after the record changes (F2)
func TestWatchIsQuietWhenNothingChanges(t *testing.T) // 5 rounds: one status event
func TestWatchSeesATimerChangeWithinAMinute(t *testing.T) // fake clock
func TestActorsAreHiddenBelowOperator(t *testing.T)  // GET status, GET instances and the stream: viewer "an admin", operator the name
func TestStreamOnlyFeedAndStatus(t *testing.T)       // only=feed,status: both kinds, starting with one status; only=players: 400
```

- [ ] **Step 2: Run** `go test ./internal/control/ ./internal/admin/ ./internal/api/ ./internal/serve/`. Expected: FAIL.
- [ ] **Step 3: Implement.** `Watch` looks at the modification times of record, mark and history once a second, and asks systemd and `units.Waiting` once a minute, on a site reload and after any of those files changed. One `systemctl show` for all servers, not one each. The stream and the status routes pass every status through the role's filter.
- [ ] **Step 4: Run** `go test -race` on the four packages and `./internal/web/`. Expected: PASS.
- [ ] **Step 5: Commit** `serve: the real restart time, reason and waiting updates of every server`

---

### Task 12: API routes, roles and the client

**Files:**
- Create: `internal/api/control.go`, `internal/api/control_test.go`, `internal/apiclient/control.go`, `internal/apiclient/control_test.go`
- Modify: `internal/api/tokens.go`, `internal/api/principal.go` (`installationWide`), `internal/api/server.go` (routes, `info`), `internal/control/control.go`
- Docs: `docs/api.rst`, `docs/web.rst` (role table)

**Interfaces:**
- Produces:

```go
const ( PermServerControl = "server.control"; PermServerControlAll = "server.control_all"; PermConfigApply = "config.apply" )
type Control interface {
	Launch(ctx context.Context, r jobs.Request) (id string, err error)
	Cancel(ctx context.Context, name, id, by string) (jobs.Record, error)
	SetStartAfterReboot(ctx context.Context, name string, v bool) error // error when not in maintenance
	History(name string, limit int) ([]jobs.Entry, error)
	State(ctx context.Context, name string) (jobs.State, error)
}
type CountdownBody struct { Minutes, Lock, Kick *int; Text *string; Now bool; StartAfterReboot *bool } // json: minutes, lock, kick, text, now, start_after_reboot
type JobResult struct { Instance string `json:"instance"`; JobID string `json:"job_id,omitempty"`; Error string `json:"error,omitempty"` }
func (b CountdownBody) Timeline(def jobs.Timeline) (jobs.Timeline, error)
```

  Client: `Restart`, `Stop(ctx, name, CountdownBody)`, `Start`, `CancelJob(ctx, name, id)`, `SetStartAfterReboot`, `Restarts(ctx, name, limit)`, `StopAll(ctx, CountdownBody)`, `StartAll`. The routes and permissions are the table of spec 6.

- [ ] **Step 1: Write the failing tests** with a fake `Control`:

```go
func TestServerControlRoles(t *testing.T)      // table: viewer, moderator, announcer 403; operator 202 on alpha, 404 or 403 on a server without a grant; stop all, start all: operator 403, admin on one server 403, admin on "*" 200
func TestRestartBody(t *testing.T)             // {} -> the defaults, Check true, reason manual; defaults 30/5/2 with {"minutes":3} -> 3/3/2; {"now":true} -> 0/0/0; {"minutes":5,"lock":7} -> 400; 1441 -> 400; 401 characters -> 400
func TestStopBody(t *testing.T)                // start_after_reboot default true; Check false
func TestStartOfARunningServerIsAConflict(t *testing.T) // 409
func TestBusyIsAConflict(t *testing.T)         // 409; body names phase and reason; the actor only for operator and up
func TestCancelRoute(t *testing.T)             // stale id 409 "this countdown is over", too late 409 "too late to cancel", none 404, missing id 400
func TestStopAllReportsEveryServer(t *testing.T) // one launch fails: 200, two results, one with an error; a server that is down gets a stop job too, for the mark
func TestStartAllIsStaggered(t *testing.T)     // every request has Stagger; a running server is left out
func TestEveryActionIsAudited(t *testing.T)    // also refusals; actions server.restart, server.stop, server.start, server.cancel, server.maintenance, server.stop_all, server.start_all
func TestWithoutControl(t *testing.T)          // Control nil: 503, as Moderation does
```

- [ ] **Step 2: Run** `go test ./internal/api/ ./internal/apiclient/`. Expected: FAIL.
- [ ] **Step 3: Implement.** Success is `202` with a `JobResult`. The actor of the request is the person's name as the audit log knows it, the source `web` or `api`. `actions` and `targets` limit these routes as they do the others. Add the two installation-wide permissions to `Info.User.Installation`.
- [ ] **Step 4: Run** `go test -race ./internal/api/ ./internal/apiclient/ ./internal/control/ && make docs`. Expected: PASS.
- [ ] **Step 5: Commit** `api: restart, stop, start and cancel servers`

---

### Task 13: Changed, not applied yet

**Files:**
- Create: `internal/site/fingerprint.go`, `internal/control/apply.go`, and tests
- Modify: `internal/serve/serve.go` (tell `Control` which files were loaded), `cmd/dzo/updates.go` (`units sync --result <file>`, hidden), `internal/api/control.go`, `internal/apiclient/control.go`, `docs/api.rst`

**Interfaces:**
- Produces:

```go
func site.Fingerprint(dir string) (map[string]string, error) // relative path -> sha256; skips .git
func (c *Control) Loaded(fp map[string]string)
type api.ConfigState struct {
	Changed []string `json:"changed"` // site files that differ from the loaded ones, and unit files a sync would write or remove
	Error   string   `json:"error,omitempty"` // why the site does not load
	Applying bool    `json:"applying,omitempty"`
	Last    *ApplyResult `json:"last,omitempty"`
	Announce jobs.Timeline `json:"announce"` // the site defaults, for Stop all
}
type api.ApplyResult struct { Time time.Time; OK bool; Output, Actor string } // lower-case keys; Output at most 16 KiB
// added to api.Control:
ConfigState(ctx context.Context) (ConfigState, error)
Apply(ctx context.Context, actor string) error
```

- [ ] **Step 1: Write the failing tests:**

```go
func TestFingerprintDiff(t *testing.T)           // edit, add, delete are listed; a touch without a change is not; .git ignored; a symlink out of the tree is not followed
func TestHeldUnitsAreNotAChange(t *testing.T)    // waiting mod updates only: Changed empty
func TestTimerChangeIsAChange(t *testing.T)      // restarts.schedule edited: the site file and the timer are listed
func TestBrokenSiteIsShown(t *testing.T)         // Error set; POST apply 409 with it
func TestApplyRunsAsAService(t *testing.T)       // systemd-run --unit=dzo-apply.service ... units sync --result; a second apply while it runs: 409
func TestFailedApplyShowsItsOutput(t *testing.T) // Last.OK false, output with the error; secrets of the config are not in it
func TestConfigRoutes(t *testing.T)              // GET viewer 200 without file names of instances they may not see and without output; POST operator 403, admin on "*" 202, audited as config.apply
```

- [ ] **Step 2: Run** `go test ./internal/site/ ./internal/control/ ./internal/api/ -run 'Fingerprint|Change|Broken|Apply|Config'`. Expected: FAIL.
- [ ] **Step 3: Implement.** Recompute at most once a minute and right after a reload or an apply. The apply ends with the reload of Task 8, which calls `Loaded`, so the notice clears itself.
- [ ] **Step 4: Run** `go test -race ./...`. Expected: PASS.
- [ ] **Step 5: Commit** `api: show and apply configuration changes`

---

### Task 14: Show it: dashboard, instance bar, overview, map

**Files:**
- Create: `internal/web/restarts.go`, `internal/web/restarts_test.go`, `internal/web/templates/restarts.html`, `internal/web/static/restart.js`, `internal/web/e2e_restarts_test.go`
- Modify: `internal/web/facts.go`, `facts_test.go`, `server.go`, `handlers.go`, `events.go`, `templates/{dashboard,layout,instance}.html`, `static/{app.css,map.js,events.js}`, `docs/web.rst`

**Interfaces:**
- Consumes: `admin.Status.Restart`, `apiclient.Restarts`.
- Produces:

```go
type restartView struct {
	Tone   string // "", "soon" (countdown), "down" (maintenance, down), "stale"
	Text   string // "restart 18:00, in 12 min"
	Short  string // the reason: "mod update"
	Long   string // "Mod update: RevGuns, VPP"
	At     time.Time
	JobID  string // set while a cancel is possible
	Begin, Lock, Kick, Down time.Time; Part float64 // the countdown line
	Waiting string // "2 mod updates waiting, install at 20:00"
	Failed string
}
func restartOf(s admin.Status, now time.Time) restartView
```

  Templates `restartline` (bar, one line), `restartfull` (dashboard and overview, with the line). Routes `GET <inst>/restart/bar`, `GET <inst>/restart/full`, `GET /servers` (the dashboard's sections).

- [ ] **Step 1: Write the failing test** `TestRestartOf`, at 17:48 local time:

| State | `Text` | `Short` |
|---|---|---|
| job announcing, update, 2 mods, down 18:00 | `restart 18:00, in 12 min` | `mod update` |
| the same, manual, by anna | `restart 18:00, in 12 min` | `by anna` |
| the same, scheduled | `restart 18:00, in 12 min` | `scheduled` |
| job announcing, stop | `stop 18:00, in 12 min` | `by anna` |
| next 20:00, 2 waiting | `next restart 20:00` | `scheduled, installs 2 mod updates` |
| next tomorrow 04:00 | `next restart tomorrow 04:00` | `scheduled` |
| next on 2 January | `next restart 2 Jan 04:00` | `scheduled` |
| `next_unknown` | `restart time unknown` | `systemd does not answer` |
| no schedule, 1 waiting | `no restart scheduled` | `1 mod update waiting` |
| maintenance since 14:10 by anna | `in maintenance since 14:10` | `stopped by anna` |
| `server: failed`, no mark | `server is down` | `not in maintenance` |
| checking / stopping | `checking the configuration` / `stopping` | reason |
| deploying, 2 mods | `installing 2 mod updates` | reason |
| starting for 3 min, stagger queued | `starting, since 3 min` / `waiting for its turn to start` | reason |
| failed job | next restart as above; `Failed` "the restart failed: <error>" | |
| `Restart` nil (older `dzo serve`) | from `next_restart`: `restart in 12m` as today | `""` |

  and `TestRestartPages`: names with `<b>` are escaped; a viewer sees no cancel button; the bar is on overview, map and events; the overview lists the last ten restarts with reason and result; `GET /servers` has no page frame.

- [ ] **Step 2: Run** `go test ./internal/web/ -run Restart`. Expected: FAIL.
- [ ] **Step 3: Implement the views.** Times come in the zone of the host that `dzo serve` sent (RFC 3339 offset), so `restartOf` keeps the offset and does not convert to the web host's zone. The browser's own time goes into the `title`, set by `restart.js`.
- [ ] **Step 4: Implement the live update.** `restart.js` counts the minutes down from `data-at` and fires `dzo:restart` on `document.body` when the `restart` part of a status event changed. The bar has `hx-get=".../restart/bar" hx-trigger="dzo:restart from:body, every 15s"`, the overview's full block and the dashboard's `/servers` `every 5s`. `map.js` stops writing `.st-restart`. `events.js` opens its stream with `only=feed,status`. When the stream breaks, the bar gets the class `stale` and the text "not current".
- [ ] **Step 5: Style it** with the frontend-design skill: existing tokens only, no new colours; the countdown line is the one new element; flare red only for `down` and `Failed`; no motion under `prefers-reduced-motion`; `role="img"` with an `aria-label` that says the whole countdown.
- [ ] **Step 6: Write the browser tests** `TestE2ERestartShowsUpLive`: with the page open on dashboard, overview, map and events in turn, `hub.SetRestart` with a countdown shows its text within 6 seconds without a reload; at 390 px the bar on the map keeps the time visible on one line and has no horizontal scroll.
- [ ] **Step 7: Run** `go test -race ./internal/web/ && make e2e && make docs`. Expected: PASS.
- [ ] **Step 8: Commit** `web: the restart time, its reason and waiting updates on every page`

---

### Task 15: Do it: forms, cancel, stop all, apply

**Files:**
- Modify: `internal/web/restarts.go`, `perms.go` (`can.Control`), `server.go`, `templates/restarts.html`, `static/{app.css,restart.js}`, `restarts_test.go`, `e2e_restarts_test.go`, `docs/web.rst`

**Interfaces:**
- Consumes: the client of Tasks 12 and 13.
- Produces routes: `GET <inst>/restart/form?kind=restart|stop`, `POST <inst>/restart`, `/stop`, `/start`, `/job/cancel`, `/maintenance`; `GET /b/{backend}/stop-all`, `POST /b/{backend}/stop-all`, `/start-all`, `/apply`; `GET /b/{backend}/config` (the notice).

- [ ] **Step 1: Write the failing tests:**

```go
func TestRestartFormIsPrefilled(t *testing.T)       // minutes, lock, kick, text of State.Announce
func TestRestartNowNamesThePlayersOnline(t *testing.T) // data-confirm: "Restart alpha now? 2 players are online: Bob, Eve."; more than 10: "... and 5 more"; mod not connected: "It is not known who is online."
func TestStopFormOffersTheRebootOption(t *testing.T) // "Start again after a host reboot", checked
func TestStopAllListsEveryServer(t *testing.T)      // running, counting down ("its restart is replaced"), down ("gets the mark too")
func TestControlsFollowTheRole(t *testing.T)        // viewer none; operator on alpha: alpha's only; Stop all and Apply only for an admin on "*"
func TestControlPostsNeedTheCSRFToken(t *testing.T) // every POST route of this task: 403 without it
func TestCancelOfAFinishedCountdown(t *testing.T)   // the API's 409 is shown as a flash, the line refreshes
func TestStartAllShowsOnlyInMaintenance(t *testing.T)
func TestApplyNotice(t *testing.T)                  // changed files listed; broken site: the error, button disabled; failed apply: its output, escaped
func TestTextIsSentLiterally(t *testing.T)          // text `${HOME} <b>"%n`: arrives unchanged at the fake Control, escaped in every page (Review Focus 5)
```

- [ ] **Step 2: Run** `go test ./internal/web/ -run 'Restart|Stop|Control|Cancel|Start|Apply|Text'`. Expected: FAIL.
- [ ] **Step 3: Implement.** Every action answers with the refreshed line and a flash. While a server starts, *Stop* is offered and *Cancel* is not. Buttons are disabled from click to answer.
- [ ] **Step 4: Write the browser tests** `TestE2ERestartAndCancel` (open the form from the keyboard, set 5 minutes, send, see the countdown, cancel it, see "cancelled") and `TestE2EStopAll` (two servers, both show the stop).
- [ ] **Step 5: Run** `go test -race ./internal/web/ && make e2e && make docs`. Expected: PASS.
- [ ] **Step 6: Commit** `web: restart, stop, start, cancel, stop all and apply`

---

### Task 16: Against a real systemd, and the release notes

**Files:**
- Create: `internal/jobs/systemd_integration_test.go`
- Modify: `debian/changelog`, `docs/{operations,troubleshooting,overview,web}.rst` as the read-through finds

- [ ] **Step 1: Write the integration test** `TestJobsWithRealSystemd`, skipped when `systemctl --user is-system-running` has no answer. It uses a service of its own (`dzo-zztest<random>.service` running `sleep infinity`, written to `$XDG_RUNTIME_DIR/systemd/user`, removed in a cleanup that also resets failed units) and a small test binary built from the package as the job:
  - launch, a second launch is a `BusyError`
  - `SIGKILL` the job in the countdown: it resumes with the same `DownAt` and restarts the service
  - `SIGKILL` it after the stop: the service runs again at the end
  - a job that ends `failed` is not started again
  - with a mark and the drop-in, `systemctl start` succeeds, the service stays inactive and its `ExecStopPost` does not run
  - the same drop-in on a quadlet unit: only when `podman` and `/usr/lib/systemd/user-generators/podman-user-generator` exist; the check is `systemctl --user show -p DropInPaths`, no container is started
- [ ] **Step 2: Run** `go test -race ./internal/jobs/ -run RealSystemd -v`. Expected: PASS on this host, SKIP in a container without a user manager. Then `systemctl --user list-units --all 'dzo-zztest*' 'dzo-job@zztest*'` lists nothing.
- [ ] **Step 3: Read the docs against the spec** and correct what is missing: jobs, maintenance, the watchdog, quiet hours, `dzo units sync` once after the upgrade, "what to do when a server stays locked".
- [ ] **Step 4: Add the `debian/changelog` entry** as a new `UNRELEASED` version, and run `dpkg-buildpackage -us -uc -b` with its output below `/var/tmp`, then lintian.
- [ ] **Step 5: Run** `make check && make docs`. Expected: PASS, coverage at least 85%.
- [ ] **Step 6: Commit** `jobs: integration test against systemd, release notes`
- [ ] **Step 7: Ask the owner for the checks by hand**, with the exact commands: on a host and in the appliance, a restart, a cancel, *Stop all*, and a host reboot in maintenance with both settings. These need the owner's go-ahead and a server that may go down. Do not run them on a live server unasked.
