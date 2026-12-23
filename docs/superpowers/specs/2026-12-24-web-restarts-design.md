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
6. F1 to F12 are fixed.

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

### 1. The countdown job

One transient user service per server, `dzo-countdown-<name>.service`, started with `systemd-run --user`
and collected when it ends. The fixed name is the lock: systemd refuses a second one. There is one function
that launches it, and these callers:

| Caller | Reason | Behaviour |
|---|---|---|
| `dzo-restart-<name>.timer` | `scheduled` | its service launches the job and exits |
| `dzo update check --apply` | `update`, with the mod names | launches and goes on to the next server |
| `dzo restart`, `dzo stop` with a countdown, `--all` | `manual`, with the user | launches, then follows the job and prints its log |
| the API | `manual`, with the person | launches and answers at once |
| `dzo instance upgrade` | `upgrade`, with the build | launches, then follows; the snapshot, build switch and `--wipe` run in the job |

`dzo restart --now` is a job with a countdown of 0. Ctrl-C while following stops following, not the job, and
prints how to cancel **(call)**. A plain `dzo stop <name>` without a countdown stays an immediate
`systemctl stop`, but sets the maintenance mark (section 3) and is refused while a job is past its countdown.

If a job is already running for the server:

- a scheduled or update restart is skipped and logged; the running one deploys the waiting updates anyway;
- a manual request is refused with what is running and who started it (API: `409`);
- *Stop all* replaces a running **restart** countdown, so that all servers go down together **(call)**.

**The record.** `<paths.db>/countdowns/<name>.json`, written atomically (0600) by the job at every phase
change. It is outside the instance directory so that restoring a snapshot cannot bring back an old one. It
holds: a random id, kind (`restart`, `stop`), reason, mods or build, actor and source, message text, the
absolute times of start, lock, kick and down, phase, error, and time of the last write. Phases:

`announcing → locked → kicked → stopping → deploying → starting → done`, or `cancelled`, or `failed`.

The absolute times are authoritative: the countdown works toward them and does not sum up sleeps.

**Crash safety.** systemd starts the job again after an abnormal end (signal, panic, out of memory), not
after a failure that the job itself reported. The new process finds the record with its own id and goes on:

- in the countdown: it announces the time left at its next regular mark, and locks or kicks if that is due;
- from `stopping` on: it repeats the step. Stop, unit sync and start are idempotent; the pre-update snapshot
  is taken again only if the record does not hold the ID of a finished one. A wipe in progress is repeated.

A record whose service does not exist is stale (host reboot, user manager restart). Readers show no
countdown for it, and the next reader that may write adds it to the history as `interrupted`. The server's
own unit brings the server back after a reboot, as today.

If the snapshot or a `pre_update` hook fails, the server starts again unchanged, as today.

**Cancel** sends the job a signal of its own (`systemctl --user kill`), not a stop: a stop could kill the job
between "server down" and "server up". The job honours it only up to `kicked`: it wakes at once, tells the
players, unlocks the server and ends as `cancelled`. Later the answer is "too late to cancel". `SIGTERM`
(shutdown of the host) during the countdown unlocks the server and ends. After the countdown the job finishes
its step if it can. The `restart-cancel` flag file is gone; a leftover one is deleted, never read.

After any cancelled countdown, the update check starts no restart for that server until the server has
restarted for another reason **(call: any countdown, not only one of an update, so that a cancel is never
followed by a surprise)**. Waiting updates install at that restart. A server without a schedule waits until
someone restarts it; the web says so.

### 2. Schedule and updates

- **Timer and countdown length belong together.** The generated `dzo-restart-<name>.service` passes the
  minutes its timer was computed with. An unapplied change of `announce.minutes` cannot move a restart (F3).
- **The next restart comes from systemd.** `dzo serve` asks the user manager for the next elapse of
  `dzo-restart-<name>.timer` and adds those minutes. No timer: "no schedule". No answer from systemd: the
  time is unknown and shown as such. Nothing in the web or the API computes it from `site.yaml` any more.
- **What a server runs.** Every start records the generations of the unit it starts with
  (`ExecStartPre`, in the render). "Waiting updates" is the difference between that and the installed
  current generations. The existing comparison with the *unit* stays for holding back unit files.
  A server that has not started since this version falls back to today's comparison.
- **The check only decides.** The Steam refresh stays limited by `check_interval`, with a tolerance of a few
  minutes for timer jitter. The waiting list is computed fresh for every server on every run. The policy uses
  the current time per server. The restart itself is launched as a job, so several servers count down at once.
- **Quiet hours win over `max_delay`.** `max_delay` still overrides `window`, `batch_delay`,
  `min_restart_interval`, `apply_with_scheduled_restart` and `restart_minute`. An update restart is started
  only if both the present and the planned restart time are outside quiet hours **(call: otherwise a countdown
  that starts at 19:45 restarts the server at 20:15)**. Scheduled and manual restarts ignore quiet hours and
  install what is waiting.
- `min_restart_interval` counts from the last restart of any reason, taken from the history **(call)**.

### 3. Maintenance

A mark per server, `<paths.db>/maintenance/<name>.json`: since when, by whom, message, boot ID of the host,
and `start_after_reboot` (default true). A job of kind `stop` writes it when the server goes down, and so does
a plain `dzo stop`. Starting the server through dzo (web, API, `dzo start`, `dzo restart`) removes it.

- Scheduled restarts and the update check skip a marked server. Downloads go on.
- The server's unit gets an `ExecCondition` that lets the start through unless there is a mark. With a mark:
  same boot ID → no start; other boot ID and `start_after_reboot` → remove the mark, start; else no start. A
  refused start is not a failure and sends no alert.
- `start_after_reboot` can be changed while the server is down.
- A server that is down *without* a mark (crash loop, failed render) is not in maintenance; a scheduled restart
  still tries to start it, as today.
- Running servers keep their unit until their next restart, so the reboot rule works for a server once it has
  restarted on the new unit. The changelog says so.

CLI: `dzo stop` gets `--no-start-after-reboot`.

### 4. History

`<paths.db>/restarts/<name>.jsonl`, the newest 200 entries **(call)**: time, kind, reason, mods or build, actor,
result, error, duration. Writers: the job when it ends; the unit's `ExecStopPost` (`crash-summary`) for an
unclean end that no job caused (`crash`, which includes a failed health check); the maintenance check when it
starts a server after a reboot (`reboot`). Writers take a file lock, as the audit log does.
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
| `POST /instances/{instance}/countdown/cancel` body: the id that is cancelled | `server.control` |
| `PUT /instances/{instance}/maintenance` body: `start_after_reboot` | `server.control` |
| `GET /instances/{instance}/restarts` the history | `view` |
| `POST /instances/stop`, `POST /instances/start` all servers; one result per server | `server.control_all` |
| `GET /config/state`, `POST /config/apply` | `view`, `config.apply` |

- The cancel carries the countdown's id, so a stale page cannot cancel a later restart.
- Numbers left out come from `restarts.announce`. The rule `minutes >= lock >= kick >= 0` applies, with at most
  24 hours **(call)** and the message limit of a broadcast.
- **Check before a restart:** the API runs the render as a dry run first. If it fails, the answer is `422` with
  the error and the server keeps running. This applies to *Restart* and *Restart now* from the web and the API
  only. Scheduled and update restarts are unchanged.
- The status of an instance (`GET`, and the `status` event of the stream) gets a `restart` block: the running
  countdown, the next scheduled restart, waiting mods by name with when they install and why they wait, the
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

- Unit tests with a fake clock and a fake `systemctl`/`systemd-run`: phases, resume from every phase, cancel in
  every phase, refusal of a second job, replace on *Stop all*, the maintenance rules by boot ID, F1 to F12 each
  with a test that fails today.
- API: roles, scope, audit, stale cancel id, `409`, `422`. Web: browser tests for the forms, the live update on
  the dashboard, the overview and the map, and the phone width of the instance bar.
- One integration test against a real user systemd with a dummy service in place of the game server, skipped
  where there is none: launch, second launch refused, `SIGKILL` of the job in the countdown and after the stop.
- By hand before the release: a restart, a cancel, *Stop all*, a host reboot in maintenance with both settings,
  on a host and in the appliance.

## Documentation

`docs/operations.rst` (countdowns, cancel, maintenance, the merge claim), `docs/mods-and-updates.rst` and
`docs/configuration.rst` (`quiet_hours`, `max_delay`, `min_restart_interval`), `docs/web.rst`, `docs/api.rst`,
`docs/cli.rst`, `docs/overview.rst` (the new unit). No new configuration key.

## Left to the builder

- How the timer's minutes are stored and read back, and the exact systemd properties of the job (restart
  limits, stop timeout, exit codes).
- The package split, the names of internal commands and types, the format of the times in the record.
- Reading systemd through `systemctl show` or D-Bus, within "no new dependency".
- Visual details, within section 7.
- The order of the work. Suggested: job and record with the CLI on top, schedule and updates, maintenance,
  API, web. Each part is useful and releasable alone.
