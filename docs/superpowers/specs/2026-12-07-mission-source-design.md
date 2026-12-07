<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

# Mission source: update report, install source, fetch fixes

## Why

Security audit run 2 (`~/security-audit-skill/dayz-server-operator/run-2`, of
`feature/base-actions` @ e5a3903) has one confirmed finding (high): the pristine
mission fetch installs whatever the mission remote serves, records nothing about
it, does not confine `mission_source.path`, and passes the URL to git without
`--`.

The owner's ruling on the trust question: dzo runs Bohemia's server, so trusting
Bohemia's Central Economy repository adds no risk. Updates only happen on an
explicit operator command. Configuring a trustworthy source is the admin's job.
So dzo gets **visibility, not a gate**: an update shows what changed, and the
installed source is recorded. The bugs in the fetch get fixed. As a source that
needs no network and no third-party git, an instance can take its mission from
the installed server build.

## Goals

1. `dzo mission update` and `dzo instance render --update-pristine` print what
   changed: old and new source identity, and the files added, changed and
   removed, with line counts for changed text files. `--dry-run` prints the same
   and installs nothing. No confirmation, no gate.
2. dzo records the identity of the installed pristine mission (git: URL, ref,
   resolved commit; install: build). `dzo mission status` shows it.
3. `mission_source.ref` takes a branch, a tag or a full commit ID; this works
   today and gets tests and docs. A short commit ID cannot be fetched shallowly:
   the fetch error says so.
4. New `mission_source: {install: true}`: the pristine mission comes from
   `<installed build>/mpmissions/<path>`. The Central Economy default stays.
5. Fetch fixes: `mission_source.path` must stay inside the checkout (or the
   build's `mpmissions/`); a git URL starting with `-` is refused; `--` goes
   before the URL.
6. Site repo (`internal/site/repo.go`): the deploy-key path is shell-quoted in
   `GIT_SSH_COMMAND`; an inherited `GIT_SSH` / `GIT_SSH_COMMAND` no longer
   overrides the configured deploy key.

## Non-goals and anti-goals

- No commit pinning requirement, no lock file, no confirmation prompt, no
  signature check. (Anti-goal: anything that blocks an admin's update.)
- No change to existing instances: no new default source, no config that used
  to validate now fails. (Anti-goal: breaking an existing installation.)
- No overall download size limit (the source is trusted); the existing 256 MiB
  per-file cap stays. `areaflags.map` makes checkouts 400 MB and more; the
  largest file in the Central Economy repository (checked 2026-12-07) is
  `areaflags.map` at 80 MiB (83886104 bytes), well under the cap.
- No change to the system or user git config, SSH config or credential helpers:
  authentication keeps working as today. No prompt suppression either (see
  Decisions).
- The four needs-validation leads (audit log growth, evidence quota, bans.txt
  provenance, site-repo TOFU) are out of scope.

## Approaches considered

- **Diff:** (a) compare the old and new pristine trees file by file in Go;
  (b) `git diff` between the commits. (b) fails because the shallow fetch does
  not have the old commit, and the install source has no git. **Chosen: (a).**
- **Update policy:** (1) record and show; (2) lock file in the site repo,
  reviewed through git. **Owner picked (1)**: the admin owns the configuration.
- **Install source:** (1) new opt-in `mission_source` option; (2) new default
  for vanilla maps. **Owner picked (1)**: existing installs must not change.

## Design

### Source identity

A JSON file next to the pristine directory, `<pristine>.source.json`
(`servermpmissions/<map>.source.json`), never inside it: the pristine tree is
copied into the live mission, the identity file must not be. Written with mode
0600, atomically, after the new pristine tree is in place. Content:

```json
{"git": "https://…", "ref": "master", "commit": "<full sha>", "path": "dayzOffline.chernarusplus",
 "fetched": "2026-12-07T12:00:00Z"}
{"install": true, "build": "<build id>", "path": "dayzOffline.chernarusplus", "fetched": "…"}
```

A pristine mission fetched before this change has no identity file: the report
says `unknown` for the old side. Reads go through the existing size-capped,
no-follow reader (`readFileSafe`).

The commit comes from `git rev-parse FETCH_HEAD` after the fetch.

### Update report

The fetch builds the new tree in a staging directory (as today) and, before the
swap, compares it with a reference tree: the current pristine directory (for a
dry run the real one, while the fetch writes to scratch). Per relative path:
added, removed, changed (content differs). For a changed file that is text (no
NUL byte in the first 8 KiB), the line counts are `+added −removed`, computed as
the multiset difference of lines (O(n), no diff dependency; equal to a real diff
for typical edits, an approximation for moved lines). For a binary file, the old
and new size. Unchanged files are counted, not listed.

Output (stdout, before the render plan):

```
mission source: https://github.com/BohemiaInteractive/DayZ-Central-Economy master
  3f2a91c0 → 8be04d7a
  changed  db/types.xml            +12 −3
  changed  areaflags.map           41.2 MiB → 41.3 MiB
  added    env/new_territory.xml
  removed  old.xml
  412 file(s) unchanged
```

Same identity and no changed files: `mission source: unchanged (3f2a91c0)`.
First fetch: the identity only, `first fetch, N file(s)`.

### Install source

`mission_source: {install: true}` with optional `path` (default: the
instance's `map`, as for the Central Economy default). `install` excludes `git`,
`preset` and `ref` (validation error naming the key). It needs an installed
build (`inst.Product.Dir`); without one the render fails with an error that
points at `dzo instance upgrade`. The pristine mission is a copy of
`<Product.Dir>/mpmissions/<path>` through the existing `CopyPristine` (regular
files only, per-file cap), with the same staging, swap, identity file and
report. When it is copied: exactly as for git, on the first render and on
`dzo mission update` / `--update-pristine`; a build upgrade alone does not change
the pristine mission.

### Fetch fixes

- `path` is cleaned and must be relative and must not start with `..`; the glob
  result must lie inside the checkout (or the build's `mpmissions/`). Checked in
  `MissionSource.Validate` (fails the config check) and again in the fetch
  (defence in depth).
- A git URL starting with `-` fails validation and the fetch; the fetch runs
  `git fetch -q --depth 1 -- <url> <ref>`.
- When the fetch fails with "couldn't find remote ref" and the ref looks like a
  short commit ID (7 to 39 hex characters), the error adds: a commit must be
  given as the full 40-character ID.

### Site repo

`GIT_SSH_COMMAND` quotes the key path for the shell (single quotes, `'` as
`'\''`). When a deploy key is configured, `GIT_SSH` and `GIT_SSH_COMMAND` are
removed from the inherited environment before dzo's own is added. Without a
deploy key the environment stays as it is.

## Decisions made by Claude (check these)

- **No prompt suppression.** The approved design had `GIT_TERMINAL_PROMPT=0` and
  SSH `BatchMode=yes`. Dropped: without a terminal (`dzo serve`, systemd) git
  and ssh cannot prompt anyway, so the only effect would be to break an admin
  who runs `dzo mission update` in a terminal and types a key passphrase. And
  `GIT_SSH_COMMAND` would override a user's `core.sshCommand`.
- **Short commit IDs get an error hint, not a config check.** The approved
  design rejected them at config check. A branch can legally be named like a
  short hex ID, and rejecting it would break that installation.
- Identity file location and format, and the line-count method, as above.

## Docs (same commits)

- `docs/configuration.rst`: `install` in the `instance.yaml` example
  (`# default: false`) and in the `mission_source` prose; `ref` takes a
  branch, tag or full commit ID; `path` must stay inside the repository.
- `docs/missions.rst`: the install source, the update report, the identity file,
  `dzo mission status` output.
- `docs/cli.rst`: what `dzo mission update` and `--update-pristine` print.

## Left to the builder

Function signatures and how the three fetch call sites
(`cmd/dzo/instance.go`, `cmd/dzo/lifecycle.go`, `cmd/dzo/testboot.go`) share
one entry point; the boot test (`testboot.go`) needs no report.
