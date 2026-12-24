<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Restarts, stops and the schedule in the web interface

Step 1 of 4 of "run the servers from the browser". Items marked **(call)** are the designer's choice, not
something the owner asked for; the rest was agreed in the conversation or follows from the code.

## Why

The owner wants to do the everyday work of a server admin in the browser. In their order of importance:
handle mods that break or get re-uploaded under a new workshop ID, restart servers gracefully, stop all
servers for maintenance, set times without mod updates, and stop a restart that is already counting down.
Editing configuration with inline documentation comes after that, files and logs last. It is not known how
other users run dzo, so nothing here may assume the owner's setup.

What the owner sees go wrong today:

- wrong restart times in the web interface;
- manual restarts are not shown;
- mod updates are not shown;
- the reason of a restart is not shown.

The common cause: the web never sees the real timers or countdowns. Findings from reading the code
(main @ 5b2c5aa; none was reproduced on a live server):

| # | Finding | Where |
|---|---|---|
| F1 | "Next restart" is computed from the site config `dzo serve` loaded at start or on `SIGHUP`. `site pull` and `instance apply` do not reload it. | `internal/serve/serve.go` `AddHubs`, `internal/units` `Sync` |
| F2 | The status event goes out only on a sync of the dzo-admin mod, so nothing is pushed for a server that is down or has no mod. The dashboard does not refresh at all. | `internal/admin/hub.go` |
| F3 | The timer fires `announce.minutes` early as of the last apply, but `dzo restart` reads `announce.minutes` when it runs. A change without an apply moves the restart. | `internal/units/units.go`, `cmd/dzo/updates.go` |
| F4 | A countdown runs inside whatever process started it and leaves no record. A process that dies leaves the server locked, or stopped if it dies after the stop. | `internal/instance/restart.go` |
| F5 | `--cancel` writes a flag file. Nothing clears it when no countdown runs, so it cancels the *next* restart. A cancel is noticed only after up to a minute. | `cmd/dzo/updates.go` `cancelCountdown` |
| F6 | The docs say that a maintenance and an update restart are merged. The code has no such check: two countdowns can run at once. | `docs/operations.rst` |
| F7 | A cancelled update restart counts as failed and comes back at the next check. | `internal/updates/updates.go` `act` |
| F8 | The check is due when `now - last_check >= check_interval`. A run a moment early skips a full interval, but `act` still runs on the *recorded* pending list. It can restart a server that already got those updates. | same |
| F9 | Update restarts run one after another inside the check; the policy of the later ones is judged with the time the check began. The state is saved only at the end. | same |
| F10 | `max_delay` overrides `quiet_hours`. | `internal/product/schedule.go` |
| F11 | `instance apply` records the new generations as applied while the running server still has the old ones, so waiting updates disappear from the list. | `internal/units/units.go` `Record`, `Pending` |
| F12 | A scheduled restart *starts* a server that was stopped on purpose. | `Restarter.Restart` |
| F13 | A server that is still booting counts as "not running": a restart skips the stop, then takes the snapshot, switches the unit or even wipes under a live server. | `Lifecycle.IsActive`, `Restarter.Restart` |
| F14 | The update check reads the local time of the next scheduled restart as UTC, so `apply_with_scheduled_restart` is wrong by the offset of the time zone. | `cmd/dzo/updates.go` `nextScheduledRestart` |
| F15 | After `instance apply`, a restart installs the updates without the snapshot and the update hooks, and `update gc` may delete the generations the server still runs (both follow from F11). | `cmd/dzo/updates.go` `deployFunc`, `internal/updates` `GC` |
| F16 | `dzo start` does not install waiting updates. | `cmd/dzo/instance.go` |

## Goals

1. From the browser: restart, stop and start one server; stop and start all; adjust the countdown for this
   one time; cancel a running countdown, however it was started.
2. Every restart and stop, whoever starts it, is one systemd service per server with a record that can be
   read. At most one per server at a time.
3. The dashboard, the overview and the map show the same, current state: the running countdown or the next
   restart, the short reason, and the waiting mod updates.
4. Maintenance: a server stopped on purpose stays stopped until someone starts it. Whether it comes back
   after a host reboot is a choice, on by default.
5. No update restart in quiet hours. Waiting updates install with the next scheduled restart.
6. F1 to F16 are fixed.

## Non-goals (later steps)

- Changing saved settings (schedule, quiet hours, countdown defaults) or mods in the browser: step 2. It
  needs the checked commit to the site repository.
- "Hold this mod" for a broken upload: step 2.
- Editors with inline documentation for mod settings, integrations and `serverDZ.cfg`: step 3. Hooks, host
  mounts and other settings that run code on the host stay git-only.
- File upload and download, live logs: step 4.
- A general job system. The record below is shaped so that mod downloads can use the same idea later;
  nothing is built for that now.
- Creating one-off scheduled restarts ("today at 18:30") in the browser.

## Anti-goals

- A scheduler of its own inside `dzo serve`. systemd starts, watches and times everything. dzo must stay
  usable, and restarts must happen, while `dzo serve` and `dzo web` are down.
- A web interface that shows a restart time nobody will act on. When the state cannot be read, it says so.

## Constraints

- systemd user units, no root, no new dependency. Works in the container appliance too
  (`podman.mode: remote`), where systemd runs inside the appliance.
- `dzo web` talks to `dzo serve` through `/api/v1` only, and may run on another host.
- AGENTS.md applies: tests first, coverage at 85% or more, docs in the same commit, audit entry and CSRF
  check for every mutating request.
- `make test-client` must pass where the change touches player or vehicle actions; this design does not
  change the mod protocol.

## Approaches considered

- **A: each countdown is a systemd service of its own, with a record on disk. Picked.** The web sees and
  cancels every countdown, systemd guarantees one per server, and a restart of dzo's services does not
  interrupt it. Cost: the existing countdown code has to change.
- **B: countdowns inside `dzo serve`.** Less work for the live display, but a countdown dies with the service,
  and scheduled restarts would still run elsewhere.
- **C: a general job system first.** Useful for mod downloads later, but it delays the first button and
  guesses at needs.

The owner picked A, "with systemd services as much as possible so we are rather independent and crash safe",
and a job system later if updates or others need it.

## Design

### 1. The job

One transient user service per server, `dzo-job@<name>.service`, started with `systemd-run --user` and collected
when it ends. (Server units are `dzo-<name>.service`; a name like `dzo-job-x` could be a server's, and only a
server called `job@…` could collide with this one. dzo refuses such a name.) The fixed name is the
lock: systemd refuses a second one, also while it waits to restart the first. One function launches it:

| Caller | Reason | Behaviour |
|---|---|---|
| `dzo-restart-<name>.timer` | `scheduled` | its service launches the job and exits |
| `dzo update check --apply` | `update`, with the mod names | launches and goes on to the next server |
| `dzo restart`, `dzo stop`, `dzo start`, `--all` | `manual`, with the user | launches, then follows the job and prints its log |
| the API | `manual`, with the person | launches and answers at once |
| `dzo instance upgrade` | `upgrade`, with the build | launches, then follows; the build switch and `--wipe` run in the job |

Kinds are `restart`, `stop` and `start`. A start is a restart without the countdown and the stop: it installs
waiting updates with their snapshot and hooks (F16), by
the owner's rule in section 2. `--now` and a plain `dzo stop` are jobs with a countdown
of 0. Ctrl-C while following stops following, not the job, and prints how to cancel **(call)**.

The other commands that start or stop a server directly (`instance start|stop|restart|remove`, `restore`,
`wipe`, `rcon rotate --restart`) refuse while a job runs. If the configuration does not load, `dzo stop <name>`
still stops the unit, as today, and warns that the server is not marked as in maintenance.

**The request** is a file of the launcher, 0600, named by a random id; only the id goes on the command line.
systemd expands `${...}` in arguments, so a message text must never be one.

**The record** `<paths.db>/jobs/<name>.json` is written atomically (0600) by the job at every phase change. It is
outside the instance directory so that restoring a snapshot cannot bring back an old one. It holds: the id,
kind, reason, mods or build, the previous build of an upgrade, actor and source, message text, the absolute
times of start, lock, kick and down, the phase, finished snapshot and hook points, the error, and the time of
the last write. Phases:

`checking → announcing → locked → kicked → stopping → deploying → starting → done`, or `cancelled`, or `failed`.

`done` means that the server answers, not only that its start was queued. The absolute times are
authoritative: the countdown works toward them and does not sum up sleeps. If RCon is unreachable when the
countdown would begin, the server goes down at once, as today, and the record says why.

**A server that is booting is running.** Only the unit states `inactive` and `failed` count as down (F13).

**If a job already runs for the server:**

- A scheduled or update restart is skipped and logged; the running job installs the waiting updates anyway.
- A stop is always possible. In the countdown of a restart it replaces the job, for *Stop all* as well, so that
  all servers go down together **(call)**. During `stopping` and `deploying` the job is told to end without
  starting the server. During `starting` the boot is stopped at once: a broken mod must not block the admin for
  the length of `startup_timeout`.
- Any other manual request is refused with what is running and who started it (API: `409`).

**Cancel** writes a request with the job's id and then wakes the job's main process with a signal. The request
counts, not the signal: the job looks for it at every start and every step, so a cancel is not lost while
systemd is restarting the job, and children (`systemctl`, snapshot, hooks) never get the signal. It is honoured
up to `kicked`: the job tells the players, unlocks the server and ends as `cancelled`. After that the answer is
"too late to cancel". A shutdown of the host during the countdown unlocks the server and ends the job. The old
`restart-cancel` flag file is deleted and never read.

**After a cancelled countdown, or an update restart that failed,** the update check starts no restart for that
server until a scheduled or manual restart, or a start through dzo, has run. A crash or a reboot does not end
this hold: it installs nothing. **(call: for every countdown, not only one of an update, so that a cancel is
never followed by a surprise; and a failing snapshot must not kick the players every hour.)** A server without
a schedule waits until someone restarts it; the web says so.

**Crash safety.** systemd starts the job again after an abnormal end (signal, panic, out of memory), not after a
failure that the job itself reported, and only a few times. The new process finds the record with its id:

- in the countdown it goes on with the time left, and locks or kicks if that is due;
- from `stopping` on it repeats the current step. Stop, unit sync, wipe and start can be repeated. A finished
  snapshot or hook point is not run again.

**The watchdog** is a small command run every minute by a timer of its own, `dzo-watchdog.timer`. It needs
neither `dzo serve` nor a running job. For each server, under a lock and after reading the record again, it
handles a record that is not finished and has no service (host or user manager restarted, job gave up):

- in the countdown: unlock the server if it runs (in the appliance the game container survives a restart of the
  appliance), and record the job as `interrupted`;
- from `stopping` on, for a restart or start: start the server; for a stop: finish the stop;
- in both cases send an alert.

If the snapshot or a `pre_update` hook fails, the server starts again unchanged, as today.

**Notifications.** The job sends what the update check sends today (restart started, update applied, job
failed), because only the job knows the result.

**Unit sync.** Jobs of several servers run at once and each syncs the units of the whole site. A file lock
serialises this, a file that is already gone is not an error, and `dzo serve` is reloaded afterwards.

### 2. Schedule and updates

- **Timer and countdown belong together.** The generated service of `dzo-restart-<name>.timer` passes the whole
  timeline its timer was computed with: minutes, lock and kick. An unapplied change cannot move a restart
  (F3). The restart timers get an accuracy of a second; systemd's default is a minute.
- **The next restart comes from systemd.** `dzo serve` and the update check ask the user manager for the next
  elapse of the timer and add those minutes (F1, F14). No timer: "no schedule". No answer from systemd: the time
  is unknown and shown as such. Nothing computes it from `site.yaml` any more.
- **What a server runs.** Every start records the generations of the unit it starts with (`ExecStartPre`, in the
  render). "Waiting updates" is the difference between that and the installed current generations. The web,
  the update check, the snapshot, the update hooks and `update gc` use this. The existing comparison with the
  *unit* stays only for holding back unit files. A server that has not started since this version falls back
  to today's comparison.
- **The check only decides.** The Steam refresh stays limited by `check_interval`, with a tolerance of a few
  minutes for timer jitter. The waiting list is computed fresh for every server on every run. The policy uses
  the current time per server. The restart itself is a job, so several servers count down at once.
- **Every restart installs the waiting mod updates (owner's rule).** Every restart and start job does it,
  whatever its reason and the time of day, under every update policy. The update engine asks for a restart of
  its own only when none comes in time and the rules allow it. Not covered: systemd bringing a crashed server
  back (at once, with the mods it had), and a new server build, which still needs `dzo instance upgrade`.
- **Quiet hours win over `max_delay`.** `max_delay` still overrides `window`, `batch_delay`,
  `min_restart_interval`, `apply_with_scheduled_restart` and `restart_minute`. An update restart starts only if
  both the present and the planned restart time are outside quiet hours; otherwise a countdown that
  starts at 19:45 would restart the server at 20:15. The update then waits for the next restart, or for the end
  of the quiet hours. Scheduled and manual restarts ignore quiet hours.
- `min_restart_interval` counts from the last restart of any reason, taken from the history **(call)**. With an
  empty history the old `last_restart_at` counts.

### 3. Maintenance

A mark per server, `<paths.db>/maintenance/<name>.json`: since when, by whom, message, boot ID of the host, and
`start_after_reboot` (default true). Every stop job writes it when the server is down; the short
stops of `restore`, `wipe` and the like do not. A start or
restart through dzo removes it.

- Scheduled restarts and the update check skip a marked server. Downloads go on.
- **The start is blocked by systemd itself:** a drop-in for each server's unit has `ConditionPathExists=!<mark>`.
  A blocked start is not a failure, runs no `ExecStopPost` and sends no alert; without the file the server
  starts, whatever state dzo is in. (Tried with a throwaway unit on systemd 262. To be confirmed on a unit that
  quadlet generates and on the oldest supported systemd.) The drop-in is written for every server on a sync, also
  for one whose unit is held back, so no server has to restart first.
- **After a host reboot** (the mark has another boot ID) the watchdog removes the marks with
  `start_after_reboot` and starts those servers, at most a minute after boot. The others stay down. The boot ID
  is the host's inside the appliance too, so a restart of the appliance alone starts nothing.
- A mark on a running server is void: the watchdog removes it.
- `start_after_reboot` can be changed while the server is down.
- A server that is down *without* a mark (crash loop, failed render) is not in maintenance; a scheduled restart
  still tries to start it, as today.

CLI: `dzo stop` gets `--no-start-after-reboot`.

### 4. History

`<paths.db>/restarts/<name>.jsonl`, the newest 200 entries **(call)**: time, kind, reason, mods or build, actor,
result, error, duration. Writers: the job when it ends; the unit's `ExecStopPost` (`crash-summary`) for an
unclean end that no job caused (`crash`, which includes a failed health check); the watchdog (`interrupted`, and
`reboot` when it starts a server). Writers take a file lock, as the audit log does.
`dzo_instance_restarts_total` in the exporter keeps its present meaning.

### 5. Apply

"Apply" is one step for the command line and the web: check the site, write units and timers, tell systemd,
reload `dzo serve`. `dzo instance apply` and `dzo units sync` do the reload themselves when the service is
active; a failed reload is a warning. `dzo site pull` still only pulls.

`dzo serve` compares the checkout with what is applied: a dry run of the unit sync would change a file, or the
site files differ from those it loaded. It looks when the files change and at least every minute. The web then
shows "Configuration changed, not applied yet" with the files, and the **Apply** button to an admin. Units held
back because of waiting updates do not count. A site that does not load shows its error there and disables the
button. The button runs `dzo units sync` as a service of its own and shows its output if it fails.

### 6. API and roles

New permissions: `server.control` (operator and up, on their servers), `server.control_all` and
`config.apply` (admin on every instance).

| Route | Permission |
|---|---|
| `POST /instances/{instance}/restart` body: minutes, lock, kick, text, now | `server.control` |
| `POST /instances/{instance}/stop` same, plus `start_after_reboot` | `server.control` |
| `POST /instances/{instance}/start` | `server.control` |
| `POST /instances/{instance}/job/cancel` body: the id that is cancelled | `server.control` |
| `PUT /instances/{instance}/maintenance` body: `start_after_reboot` | `server.control` |
| `GET /instances/{instance}/restarts` the history | `view` |
| `POST /instances/stop`, `POST /instances/start` all servers; one result per server | `server.control_all` |
| `GET /config/state`, `POST /config/apply` | `view`, `config.apply` |

- The cancel carries the job's id, so a stale page cannot cancel a later restart.
- Numbers left out come from `restarts.announce`, and are lowered to fit the given ones (`minutes: 3` with a
  configured lock of 5 locks at 3). Given numbers must satisfy `minutes >= lock >= kick >= 0`, with at most
  24 hours **(call)** and the message limit of a broadcast; otherwise `400`.
- The action routes answer `202` with the job's id. The result is in the status and the history.
- **Check before a restart:** a restart from the web or the API begins with the phase `checking`, a dry run of
  the render. If it fails, the job ends as `failed` before anything is announced, the server keeps running and
  the web shows the error. The check is part of the job because it runs `post_merge` scripts and can take
  minutes. For a countdown, the time of the restart is set when the check is done. Restarts from the command
  line, the schedule and the update check have no such phase, as today.
- The status of an instance (`GET`, and the `status` event of the stream) gets a `restart` block: the running
  job with its phase, the next scheduled restart, waiting mods by name with when they install and why they wait, the
  maintenance mark, and the last restart. `next_restart` stays for older clients and gets the corrected value.
- `dzo serve` watches the records by modification time, about once a second, and timers and waiting updates at
  least once a minute. A change is pushed on the stream at once, also when the mod is not connected (F2).
- Names of actors are shown to `operator` and up; others see "an admin" **(call)**.
- Every action has an audit entry. A job names its actor in the record, so the history and the log agree.

### 7. Web interface

Built with the `frontend-design` skill, inside the existing look (Barlow Condensed and Source Sans, survey-map
palette, flare red only for danger and things that are down). No mockups were wanted. The countdown line is the
one new visual element; the rest stays quiet. Content and behaviour, with example data:

```
Servers                                               [Stop all…]

livonia   42 players  Restarting at 18:00, in 12 min     [Cancel]
          ━━━━━━━━━━━━━━━●─────── lock 17:53 ── kick 17:57 ── 18:00
          Mod update: RevGuns, VPP

deerisle  18 players  Next restart 20:00, scheduled
          2 mod updates waiting, install at 20:00
                                            [Restart…]  [Stop…]

hashima   In maintenance since 14:10, stopped by anna     [Start]
          [x] Start again after a host reboot
```

- **Dashboard:** as above, refreshed by itself. *Start all* appears when a server is in maintenance.
- **Instance bar** (every tab of a server, so also the overview and the map): the time of the running or next
  restart and a short reason. Examples: "restart 18:00, in 12 min, mod update", "next restart 20:00, scheduled,
  installs 2 mod updates", "in maintenance since 14:10". On the map it must fit one line on a phone; the
  reason shortens first, the time never. It follows the stream on the map and the events page and polls on the
  overview. Cancel is one click away from it.
- **Overview:** the same with the countdown line and the full list of waiting mods, and the last ten restarts
  with their reasons.
- **Restart… / Stop…:** a small form with countdown, lock, kick and message, prefilled from the server's
  settings, for this one time. *Restart now* and *Stop now* ask for a confirmation that names the players online.
  Stop has "Start again after a host reboot", ticked.
- **Stop all…:** the same form with one countdown for all servers, prefilled from the site defaults, and the
  list of servers with what each is doing. Servers that are down are listed as such and get the mark too.
- Times are in the host's time zone, as in the configuration; the tooltip has the browser's **(call)**.
- The phases outside the countdown are shown in words: "checking the configuration", "stopping", "installing 2
  mod updates", "starting, since 3 min". While a server starts, *Stop* is offered, *Cancel* is not. A failed
  job stays visible with its error until the next one.
- When the stream breaks or systemd does not answer, the restart time is marked as not current.
- Works at phone width, by keyboard, and without motion when the browser asks for that. The countdown line has
  a text equivalent.

## Compatibility

- `dzo units sync` after the upgrade rewrites timers and units (the packages already ask for it). A countdown of
  the old version that is running during the upgrade ends as before; it has no record and is not shown.
- `dzo restart --cancel`, `dzo stop --cancel` and all existing flags stay. `--cancel` without a countdown now says
  so and exits non-zero.
- `systemd-run --user --on-calendar=… dzo restart <name>` keeps working.
- An older `dzo web` against a newer `dzo serve`, and the reverse, keep working without the new controls.

## Testing

- Unit tests with a fake clock and a fake `systemctl`/`systemd-run`: phases, resume from every phase, cancel and
  stop in every phase, a cancel while the job is being restarted, refusal of a second job, *Stop all* over
  servers in different phases, the watchdog's cases, the maintenance rules by boot ID, parallel unit syncs, a
  time zone west and east of UTC, F1 to F16 each with a test that fails today.
- API: roles, scope, audit, stale cancel id, `400`, `409`, a failed check.
- Web: browser tests for the forms, the live update on the dashboard, the overview and the map, and the phone
  width of the instance bar.
- One integration test against a real user systemd with a dummy service in place of the game server, skipped
  where there is none: launch, second launch refused, `SIGKILL` of the job in the countdown and after the stop, a
  start blocked by the mark, a drop-in on a quadlet unit.
- By hand before the release: a restart, a cancel, *Stop all*, a host reboot in maintenance with both settings,
  on a host and in the appliance.

## Documentation

`docs/operations.rst` (countdowns, cancel, maintenance, the merge claim), `docs/mods-and-updates.rst` and
`docs/configuration.rst` (`quiet_hours`, `max_delay`, `min_restart_interval`), `docs/web.rst`, `docs/api.rst`,
`docs/cli.rst`, `docs/overview.rst` (the new units). No new configuration key.

## Left to the builder

- How the timer's minutes are stored and read back, and the exact systemd properties of the job (restart
  limits, stop timeout, exit codes).
- The package split, the names of internal commands and types, the format of the times in the record.
- Reading systemd through `systemctl show` or D-Bus, within "no new dependency". Option names
  differ between systemd versions (`--kill-who`, `--kill-whom`).
- Visual details, within section 7.
- The order of the work. Suggested: job, record and watchdog with the CLI on top, schedule and updates,
  maintenance, API, web. Each part is useful and releasable alone.
