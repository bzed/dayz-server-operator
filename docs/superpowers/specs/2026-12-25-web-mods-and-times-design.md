<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Mods and update times in the web interface

Step 2 of 4 of "run the servers from the browser". Items marked **(call)** are the designer's choice, not
something the owner asked for; the rest was agreed in the conversation or follows from the code. "The host" is
the machine with `dzo serve` and the servers.

## Why

The owner's first priority for the browser: "add / remove mods (if they break or get a new workshop upload due
to workshop issues)" and "add times where no mod updates happen". Today both need an editor, git and ssh. The
site repository stays the source of truth, and the owner goes on editing it by hand on another machine. It is not
known how other users run dzo, so nothing here may assume the owner's setup.

What the owner's repository shows (186 commits, 5 servers):

- Mods are mostly switched off and on again, sometimes within a day, by commenting the line out:
  `#  - {id: 3808737783}  # HASHIMA AGG Halloween`. Every mod has its name in a comment at the end of the line.
- Winter maps are swapped: one mod off and another on. That belongs in one commit.
- `quiet_hours` is switched off the same way: `#quiet_hours: ["18:00-24:00", "00:00-02:00"]`.

Findings from reading the code (main @ 28ddcb4). G3, G4, G7, G9 and G10 were reproduced in tests:

| # | Finding | Where |
|---|---|---|
| G1 | The host has one checkout, `paths.site`. Jobs, server starts and all commands read it live, `dzo serve` at its start and on a reload. An edit in it counts at once, before any check or commit. | `internal/config`, `site.LoadTree` |
| G2 | One file that does not load stops the configuration of every server. | `internal/site/tree.go` `LoadTree` |
| G3 | A server with a listed mod that is not downloaded cannot be restarted ("not installed completely"). **Worse: the next `dzo units sync`, so also the Apply button of 0.13.0, deletes the unit of that server, also while it runs.** After a crash or a stop systemd cannot start it. | `cmd/dzo/job.go` `installedCompletely`, `internal/units` `Sync` |
| G4 | `dzo mod add` and its siblings parse the file and write it anew. The layout is lost, and a commented-out mod is only a comment to them: removing a mod can delete the switched-off one above it, and adding to a list with only commented-out entries adds nothing. | `internal/site/tree.go` `editMods` |
| G5 | The mod list is in the unit of the server, which a restart or start job writes anew. `quiet_hours` and most update rules are read at the next check. The schedule, `restart_minute` and a `check_interval` below an hour are in systemd timers and need an apply. | `internal/units` |
| G6 | A restart takes a snapshot when a mod has a new version, but not when the mod list has changed. Items of a removed mod are gone after the start. | `cmd/dzo` `deployFunc`, `units.Waiting` |
| G7 | An instance cannot set `false` or `0` against a site default; that counts as "not set". Exceptions: `restart_minute: 0`, and `[]` for a list. | `internal/resolve` `fillZero` |
| G8 | A range in `quiet_hours` that cannot be read loads without an error. Only the update check fails, once an update waits. | `internal/product/schedule.go` |
| G9 | While a mod update waits, the unit of the server is held back as a whole, with its old mod list. A start by systemd then loads the old list with a mission rendered for the new one. | `internal/units` `desiredOf` |
| G10 | `dzo serve` runs by default only while a server has the dzo-admin mod. Without that mod on any server, a sync stops it, and the web interface has nothing to talk to. | `internal/units` `Desired` |
| G11 | A restart job reads the site when its work on the stopped server begins, and writes the unit from that at the end of the hooks and the snapshot. An apply in between is overwritten. | `cmd/dzo/job.go` `newDowntime`, `syncUnits` |

## Goals

1. In the browser, per server: add, remove, move, switch off and switch on mods.
2. In the browser, per server and for the site defaults: the restart schedule, quiet hours and the other update
   rules, and the countdown defaults.
3. Change first, then save once: a review shows the changed lines, one save makes one commit under the
   person's name and pushes it to the configured branch.
4. A save that fails, at whatever point, leaves the servers' configuration valid and nothing that has to be
   repaired with git by hand.
5. Files look as if the owner had edited them by hand: only the lines of the change differ.

## Non-goals

- "Hold this mod" and going back to an older version of a mod. Low priority for the owner: it only works for
  server-side mods.
- "Replace" with copying of the mod's settings. Low priority. By hand: add the new ID, move it into place, switch
  the old one off. (Cheap to add later: an `integration.yaml` already accepts further IDs in `aliases`.)
- Editors for mod settings, integrations and `serverDZ.cfg`: step 3. They are to use the same review and save.
- Hooks, host mounts and other settings that run code on the host stay git-only.
- Drafts on the host. Unsaved changes live in the open page and are gone when it closes.
- Resolving a conflict in the browser, branches, a view of the git history.
- Changing `server:` or `debug_client:` of a listed mod: remove it and add it again, or use git.
- `restart_announce.ways` and `announce.ways` are kept as they are and named on the page, but not edited.

## Anti-goals

- A small IDE: no text field for a whole file.
- A second truth beside git: no setting that is only on the host.
- Guessing. If a file has a form that the web cannot edit safely, it says so and leaves the file alone.

## Constraints

- systemd user services, no root, no new dependency; git is one already. Works in the container appliance too.
- `dzo web` talks to `dzo serve` through `/api/v1` only, and may run on another host.
- AGENTS.md applies: tests first, coverage at 85% or more, docs in the same commit, audit entry and CSRF check
  for every mutating request.

## Approaches considered

- **1: every click is a commit.** Easiest, but a swap becomes three commits, and a scheduled restart in between
  starts the server with half of it.
- **2: change first, then review and save once. Picked by the owner.** A swap is one commit. Step 3 can use the
  same review and save. Switching off one mod takes a step more.
- **3: drafts on the host.** Survive a closed browser and are shared, but need rules for old drafts and for
  two people at once. Can be added on top of 2.

Also decided by the owner: the web has a checkout of its own; a save goes straight to the branch, without a
review branch and without commits that exist only on the host; switching off comments the mod out, and removing it
is another button.

## Design

### 1. Two checkouts

The web's edits happen in a second clone below `paths.cache`, made when it is first needed **(call: no new
option)**. Nothing but the save job writes in it, nothing reads its configuration from it, and it can be deleted
at any time: every job begins by setting it to the state of the remote branch.

The servers' checkout (`paths.site`) changes only by a fast-forward to a commit that was checked and pushed.

### 2. When editing is possible

Editing needs `site.remote` and `site.auto_push: true`. The key exists and its documentation already speaks of
"edits in the web interface"; the default stays `false`, so an upgrade gives the web no new power. Without it the
pages show everything read-only and say how to switch it on.

A save is refused, before anything is downloaded, if:

- the servers' checkout has uncommitted changes, or commits that are not on the remote. The web names the files or
  commits, and the commands that solve it. `dzo site commit --push` is changed to push commits that exist already;
  today it says "nothing to commit". If the two histories have split already, only git by hand helps, and the
  page says so;
- the remote cannot be reached or refuses a push. A dry-run push finds most of this early; a rule on the git
  server (a hook, a protected branch) only shows at the real push. Then nothing was changed.

### 3. The save job

One transient user service, `dzo-apply@save.service`, started as the apply of step 1 is. Server names that begin
with `apply@` are refused already, so it cannot collide. The fixed name allows one save at a time; a second one is
answered with who is saving. The job survives a closed browser and a restart of `dzo serve`.

The request is a file (0600), never a command line. The job writes a record below `paths.db`, atomically, at
every change of phase: actor, message, the changes, phase, progress of the downloads, commit, error.

| Phase | What happens |
|---|---|
| `fetching` | fetch the remote, set the clone to it, check section 2, make the edits, check that all files load |
| `downloading` | get the newest version of every mod that is added or switched on, and every mod that any server lists after the save and the host does not have, also one from a commit of somebody else; run the `post_download` hooks, as `dzo mod add` does |
| `checking` | see below |
| `pushing` | lock the servers' checkout and look again that it is clean; fetch again; commit only the edited files; note the commit in the record; push |
| `applying` | fast-forward the servers' checkout, then the same step as **Apply**, with its result |
| `done`, `failed`, `cancelled` | the end |

- **Checking** covers the whole site: it loads, every server resolves, no port is used twice, and a dry run of
  the unit sync passes. A server whose mod list changes also gets a dry run of the render, against the edited
  clone. That is the check a restart from the web does today; here it runs before the commit, because a scheduled
  restart has none.
- **A save never takes away the unit of a server that is still in the site, nor `dzo serve`.** If the dry run of the
  unit sync would do that, the check fails. So the last dzo-admin can only be switched off in the browser if
  `serve.enabled` is `true` in `config.yaml`; the review says so already.
- If the check fails, the job repeats the loading and resolving without the edits. If that fails too, the error
  says that the repository was broken before, and by which commit it is.
- **Somebody pushed in the meantime.** If the second fetch or the push finds a new commit, the job makes the edits
  again on top of it, downloads what that needs and checks again. After three rounds it fails with "the repository
  changes too fast". Commits that came after the review go along, as with `dzo site pull`, and the result names
  them **(call)**.
- **A save after which no workshop mod is missing or to be refreshed** needs neither Steam nor its login, and takes
  seconds.
- If Steam cannot be asked but a version of the mod is installed, the job uses that and says so. If none is
  installed, the save fails, and an expired login is named with `dzo steam login`.
- The download waits its turn behind other Steam downloads. The record says that it waits.
- **Cancel** is possible until `pushing`, also while the job waits for Steam. A mod that was downloaded for nothing
  stays in the cache, as a removed mod does today.
- **A push without an answer.** After a broken connection or a killed job, the next look (of the job, or of
  `dzo serve` when it finds a record without a service) asks the remote whether the noted commit is on the
  branch. If it is, the save counts as pushed.
- **Files that hooks write** into the clone are never committed: only the edited files are staged, and each job
  begins by throwing away everything else, ignored files included.
- **After the push** the change is in git, whatever happens then. If a later step fails, or the job is killed, the
  state is "saved in git, not on the servers yet", with the reason and the button of section 7. systemd does
  not start the job again **(call)**; a save killed before the push counts as failed.
- One lock guards the servers' checkout. The job holds it from the second look until the fast-forward is done.
  `dzo site pull`, `dzo site commit` and the commands that edit the files take it too, so that a `dzo mod add` during
  a long download makes the save fail before the push, not after it.

**When it takes effect.** Mods: at the next start of the server, whatever starts it. That includes systemd after
a crash, as with `dzo instance apply` today, and here it helps: a server in a crash loop because of a broken mod
comes up once the mod is switched off. For a server that systemd has given up on (`restart_limit`), the page offers
*Start*. Quiet hours and update rules: at the next update check. The schedule: at
once, because the save applies it. A countdown that already runs keeps its times.

Three changes to the unit sync and the restart job make this true; the first is a bug of 0.13.0 that matters
without this step too:

- **G3:** a sync keeps the unit of a server that is still in the site but has a mod missing, with a warning.
- **G9:** if the mod list of a held-back server changes, its unit is written with the new list. Mods that were in
  the list keep the version that the server runs, new ones get the current one.
- **G11:** before a restart or start job writes the unit, it looks under the lock of the units whether the site has
  changed. If so, it reads it again and repeats the step, as it does today for a mod update that comes in then.

**Snapshot (G6).** A restart or start job takes the `mod_update` snapshot also when the mod list differs from what
the server ran. The rule that `backup.before` can switch it off stays. A start by systemd after a crash takes none,
as today. If the snapshot fails, the server starts with the new list anyway, with an alert and a note in the
history **(call: the person has confirmed the change, and a full disk at night must not keep the server down)**.

### 4. Conflicts with edits in git

The page sends the commit it was made from. The job compares only what the person has edited: the mod list of
a server, or a single setting. If that is the same in the newest commit, the edits go on top, whatever else
has changed. If not, the save fails before the download. The page then shows who changed it, the changed lines of
both sides, and *Load the current state*. The person makes the change again; dzo does not merge **(call)**.

### 5. Editing the files

One editor for lines, for `instance.yaml` and the `defaults:` of `site.yaml`:

- **Which comments are switched-off mods:** a comment line within or directly below the entries of `mods:` that
  is a valid entry once its `#` is taken away. All other comments stay what they are.
- **Switch off** puts a `#` in front of the line, **switch on** takes it away and aligns it with the other entries.
  Both keep the place and the comment at the end. An entry over several lines is treated as one.
- **A mod that is in the file more than once** (on and off, or off twice) is shown as often. An edit names the mod
  and which of its entries it means. Switching on a mod that is on already is refused.
- **Remove** deletes the entry, active or switched off. **Move** moves the entry with its end comment. Switched-off
  mods have a place too and can be moved. A comment on a line of its own stays where it is.
- **Add** writes `- {id: 123}  # Title`, or `- {id: 123, server: true}  # Title`, with the title from Steam
  as one line of printable characters. It goes to the end of the active entries **(call)** and can be moved.
- **A setting** is replaced on its line, with the comment kept, or added to its block. A block that does not exist
  is added at the end of the file. Going back to the default deletes the line.
- **Quiet hours off** comments the line out, and on takes it back in from there, as the owner does by hand
  **(call)**. If the site defaults have quiet hours, `quiet_hours: []` is written as well, because without it
  those would count.
- **The net below it:** after the edit the file is parsed again. The result must be the old content plus exactly
  the wanted changes. Otherwise nothing is saved, and the page says that this change has to be made in git. The
  same goes for a list in one line (`mods: [{id: 1}]`), for anchors, and for a file that is a symlink. An empty list
  `mods: []`, as in the quickstart, is fine and becomes a list in lines.

`dzo mod add`, `dzo mod remove` and `dzo instance mods move` use this editor too, which ends the losses of G4
**(call)**. For a file that it refuses they go on with the way of today. What they print stays the same.

### 6. API and roles

New permission `config.edit`: installation-wide, for an admin on `*` only **(call)**. A wrong mod list can keep a
server from starting, and a save checks, pushes and applies the whole site. As with `config.apply`, an existing
unrestricted admin token gets it with the upgrade; the documentation says so.

| Route | Permission |
|---|---|
| `GET /instances/{instance}/config` the mods and times, the commit, whether and why not editable | `view`, from the role operator up |
| `GET /config/defaults` the same for the site defaults | `config.edit` |
| `GET /config/mods/{id}` title, size and time of a workshop item | `config.edit` |
| `POST /config/preview` body: the edits; answer: section 7, review | `config.edit` |
| `POST /config/save` the same body plus the message; answers `202` | `config.edit` |
| `GET /config/save` the record of the current or last save | `config.edit` |
| `POST /config/save/cancel` body: the id of the save | `config.edit` |

- The body holds a list of edits, each for one server or for the defaults, so that one save can cover several
  files. Edits are actions on a mod (by key) and settings with their new value, not whole files.
- `GET .../config` shows the newest state of the remote branch, fetched at most every 30 seconds **(call)**. If
  the remote does not answer in a few seconds, it shows the servers' checkout, read-only, and says why.
- Everything is checked again on the host: IDs, names, durations, times, ranges, `minutes >= lock >= kick >= 0`,
  the number of edits and the length of texts. A bad value is a `400` with the name of the field.
- `quiet_hours` and `window` are also checked when the site loads **only as a warning** of `dzo site validate`
  (G8): an error would stop existing sites after an upgrade.
- Answers never hold other lines of the files than those of the change, and pass the filter for secrets:
  `instance.yaml` can hold passwords in `container.env`. The filter gets the values of `container.env` of all
  servers, for the job, its record and these routes; an error of the YAML parser can quote a value.
- Why editing is blocked is told in full to those with `config.edit`. Others get a general sentence, because files
  and commits can be about other servers.
- Preview, save, cancel and result have an audit entry, with servers and commit; the preview only if it is refused.

**The commit.** Author: the name of the person in dzo, or that of the token, with the address `web@dzo.invalid`
**(call: dzo knows no e-mail address, and the Steam ID stays in the audit log)**. Committer: `dzo`, given to git
by the job, so the host needs no git identity. The message is proposed from the changes ("livonia: switch off
Early Winter, switch on LivoniaWinterOverhaul") and can be edited. A second paragraph says that it was saved in
the web interface.

### 7. Web interface

Built with the `frontend-design` skill, inside the existing look. No mockups were wanted. A new tab **Settings** on
each server with the parts *Mods* and *Restarts and updates*. The site defaults have a page of their own, linked
from there and from the dashboard, for admins.

```
livonia   Overview  Map  Events  [Settings]

Mods   29 on, 7 off                                          [Add mod…]

 ⠿  12  More DayZ                     2784067657              [on ]  [Remove]
 ⠿  13  Flip Transport                1832448183              [on ]  [Remove]
 ⠿      Early Winter or Late Fall     3346291656              [off]  [Remove]
 ⠿  14  LivoniaWinterOverhaul         3846711709              [on ]  [Remove]
        still off on the server, on from the next start
 ⠿  15  Spawner Bubaku 1.30 fix       3822268740  server only [on ]  [Remove]

Restarts and updates
  Restarts at        00:00 03:00 06:00 09:00 12:00 15:00 18:00 21:00  [+]
  No update restarts [x] 18:00-24:00, 00:00-02:00  [+]
                     An update that comes in this time installs at the next restart.
  Wait at least      1h30m between two restarts        (site default: 1h)
  …
─────────────────────────────────────────────────────────────────────────
3 changes                                        [Discard]  [Review…]
```

- **Mod rows:** the name is the comment in the file, else the title from Steam, else the ID. The ID links to the
  workshop. Order by dragging, and by up and down buttons for keyboard and phone. A row says when the running
  server differs from the list: "from the next start", "still loaded until the next start".
- **Add mod:** a workshop link or an ID, or a local mod from the repository. It shows title, size and last
  update, and asks "Players need it too" or "Server only". An item that Steam does not list can be added,
  with a warning. A mod that is in the list, on or off, is shown there instead of added twice. New local mods and
  `debug_client` need git or the command line.
- **Times:** every field has one line of explanation and shows whether the value is the server's own or the site
  default, with a way back to the default. "No quiet hours" and "use the site default" are two choices. A value
  that cannot win against a site default (G7) is refused in the review with that reason. When a default is edited,
  the review names the servers whose own `false` or `0` it would override. Times are those of the host. Advanced
  fields are folded: `window`, `check_interval`, `batch_delay`, `max_delay`, `restart_minute`, `apply_with_scheduled_restart`, texts of the countdowns.
- **Review** shows:
  - the changed lines per file, removed and added;
  - what each change does and when: "livonia: at the next start, scheduled 18:00", "downloads 1.2 GB first";
  - warnings: "Items of a mod that is off disappear from the world at the next start. dzo takes a snapshot
    before that." (only if it will); "Without dzo-admin the map and the player actions of this server stop working.";
  - "The same mod is also on: deerisle, hashima" with a checkbox each, when a mod is switched off or on
    **(call: a broken upload usually hits every server that has it)**. A tick adds that file to the same commit;
  - commits that others have pushed and that come to the servers with this save, with author, subject and files;
  - the commit message, and *Save*.
- **While saving:** the phase in words, with the mod that is being downloaded, and *Cancel*. The page can be
  closed. Whoever opens Settings meanwhile sees the save and who began it, and can go on editing but not save.
- **After it:** "Saved as 1a2b3c4 and applied", what waits for the next start, and *Restart…* from step 1. After a
  failure the error and *Open these changes again*, which fills the page from the record. Commits that came along
  unseen are listed.
- **Changes in git that the servers do not have yet** (pushed from elsewhere, or a save that got stuck after the
  push) are listed with *Fetch and apply*. It is a save without edits: the same job, the same checks **(call:
  needed for the stuck case, and it replaces `dzo site pull` by ssh)**.
- Leaving the page with unsaved changes asks first. Discarding is one click.
- Operators see the lists and times without controls. Works at phone width and by keyboard.

## Compatibility

- No new configuration key and no change of existing files. `auto_push` gets the additional meaning of section 2; who
  has it on already gets editing for admins with the upgrade. The changelog says so.
- An older `dzo web` against a newer `dzo serve`, and the reverse, keep working without the new tab.
- The command line keeps working beside it. `dzo mod add` still edits the servers' checkout; until that is
  committed and pushed, the web refuses to save and says why.

## Testing

- **The editor**, by tables and a fuzz test: every action on lists in the owner's style, block style, mixed
  indents, comments between and below entries, an empty and a missing list, a list with only switched-off entries,
  the same mod twice, no newline at the end. The fuzz test
  holds the net of section 5: never another change than the wanted one. The owner's files are not copied into
  the tests; the examples imitate them.
- **The job** with real git and a bare repository in a temporary directory, and a fake steamcmd: every phase
  failing, killed in every phase, a push by somebody else before and after the download, the same line changed by
  both, a dirty servers' checkout, a checkout with unpushed commits, a push that is refused, a repository that was
  broken before, several servers in one save, cancel also while waiting for Steam, a commit of somebody else with a
  mod that the host lacks, a push that worked but whose answer was lost, a hook that writes into the clone, a
  `dzo mod add` during the download. After each: the servers' checkout loads, and every server has its unit.
- **Units and restarts:** G3, G9 and G11 each with a test that fails today; no save switches `dzo serve` off.
- **Snapshot** for a changed mod list, none for an unchanged one, and a failing one.
- **API:** roles, audit, limits, `400`, `409`, no foreign lines and no secrets in any answer.
- **Web:** browser tests for a swap in one save, quiet hours off and on, a conflict, a failed save opened again,
  the read-only view of an operator, keyboard and phone width.
- By hand before the release, on the test host with the owner's go-ahead: add a real workshop mod, switch it off,
  a push from another machine in between, the schedule in the timer afterwards.

## Documentation

`docs/web.rst` (the tab, the review), `docs/configuration.rst` (`auto_push`, in the example and as text),
`docs/mods-and-updates.rst` (add, switch off, a re-uploaded mod by hand, the snapshot), `docs/api.rst`,
`docs/operations.rst` and `docs/overview.rst` (the save service, the second clone), `docs/backups.rst` (the
snapshot), `docs/troubleshooting.rst` (a save that is refused or stuck), `docs/cli.rst` (`dzo site commit --push`).

## Left to the builder

- How the web reads the newest commit and makes the preview without disturbing the job, and what the check of the
  preview covers beyond the edited files. The full check belongs to the job.
- The form of edits and record, package split and names, time limits of the service.
- Whether the job calls the apply step itself or starts the unit of step 1, as long as the last result shows in
  the same place.
- How a schedule entry with days (`Mon,Thu 04:00`) is entered, as long as existing ones are kept.
- Visual details, within section 7.
- The order of the work. Suggested: the unit sync and restart job (G3 first, it can be released alone), editor, save
  job with a bare repository, snapshot, API, web page for mods, times and
  defaults. The parts up to the API are useful to the command line alone.
