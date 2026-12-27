<!--
SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
SPDX-License-Identifier: AGPL-3.0-or-later
-->

<div align="center">
  <img src="assets/logo.svg" alt="dzo logo" width="160" height="160">

  <h1>dzo</h1>
  <p><strong>Run DayZ dedicated servers with rootless podman.</strong></p>

  [![CI](https://github.com/bzed/dayz-server-operator/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/bzed/dayz-server-operator/actions/workflows/ci.yml)
  [![Codecov](https://codecov.io/gh/bzed/dayz-server-operator/branch/main/graph/badge.svg)](https://codecov.io/gh/bzed/dayz-server-operator)
  [![Go Reference](https://pkg.go.dev/badge/github.com/bzed/dayz-server-operator.svg)](https://pkg.go.dev/github.com/bzed/dayz-server-operator)
  [![REUSE status](https://api.reuse.software/badge/github.com/bzed/dayz-server-operator)](https://api.reuse.software/info/github.com/bzed/dayz-server-operator)
  [![DeepWiki](assets/deepwiki.svg)](https://deepwiki.com/bzed/dayz-server-operator)
  [![License: AGPL v3+](https://img.shields.io/badge/license-AGPL--3.0--or--later-blue.svg)](LICENSE)
</div>

---

`dzo` installs, configures, updates and watches one or more DayZ dedicated
servers on a single Linux machine. It is one static binary: no Node.js, no
shell-script fleet, no external RCon tool. Every server runs in a rootless
podman container, started by systemd, and everything about your servers lives
in a git repository you own. It installs from the native package of Debian,
Ubuntu, Fedora, the RHEL 10 family and Arch; [how well each is tested](#supported-distributions)
differs.

<p align="center">
  <img src="docs/images/map.webp" alt="The live map of the web interface with players, vehicles, helicopter crashes and a contaminated area" width="900">
</p>

**Built with**
[![Debian](assets/built-with-debian.svg)](https://www.debian.org/)
[![Go](assets/built-with-go.svg)](https://go.dev/)
[![Podman](assets/built-with-podman.svg)](https://podman.io/)
[![Claude](assets/built-with-claude.svg)](https://claude.com/claude-code)

## What you get

- **Servers as configuration.** One `instance.yaml` per server (map, ports, mods,
  restart schedule) in a git "site" repository. `dzo` renders the mission and
  `serverDZ.cfg` from it, so a server can be rebuilt from git at any time.
  Changes to the Central Economy files are applied in place without wiping
  your live mission.
- **Server builds and workshop mods that never change under a running server.**
  Steam downloads go into immutable, shared "generations". A server switches to
  a new one only when it restarts, and old ones are cleaned up automatically.
  Server builds are updated by hand, never behind your back.
- **Restarts players notice.** Scheduled or manual restarts announce
  themselves in game, lock the server, kick the rest and start again with the
  new mods. Each one is a systemd service of its own, so it goes on when your
  session ends or a process crashes. A brake stops a server that fails to start
  from restarting in a loop.
- **Snapshots and restores.** On btrfs, `dzo` snapshots an instance before
  upgrades, mod updates and wipes, prunes old ones by a retention policy, and
  restores the whole instance or a single path.
- **Monitoring and notifications.** Prometheus `/metrics`, an Icinga/Nagios
  check, Discord notifications for restarts, failed renders and failed
  downloads, and an optional Discord kill feed.
- **An admin API, a web interface and a live map.** Restart, stop and start the
  servers, and see when and why the next restart comes. Change the mods, the
  restart times and the update times of a server in the browser; each save is
  one commit in your repository. See who is online, send a
  message, teleport, heal or kick a player, give an item, and spawn, repair,
  flip, move or delete a vehicle. Watch players, vehicles and bases on the map.
  See who built a base, charge its flag, edit its members or destroy it, and
  manage DayZ Expansion groups, factions and territories. The in-game part is
  the `dzo-admin` servermod, which only connects out to `dzo`.
- **Logins, roles and bans.** People sign in through Steam or with a password,
  always with a second factor (authenticator app or passkey). Roles and
  instance grants limit what each person can do. Bans by Steam ID, BattlEye GUID
  or IP address, with evidence, a player history and GeoIP lookups, live in a
  SQLite database and are enforced over RCon.
- **Server messages.** A welcome message and repeating messages, sent by `dzo`
  through `dzo-admin` or RCon, because `messages.xml` sends nothing on DayZ 1.30.
- **A built-in BattlEye RCon client.** Used for the graceful restart, `dzo rcon`,
  bans and the player events.

## Screenshots

The pages are real, the players are invented. The
[web interface guide](https://bzed.github.io/dayz-server-operator/web.html) shows more of them.

| | |
|---|---|
| **Dashboard**: every instance at a glance<br><img src="docs/images/dashboard.webp" alt="Dashboard with three instances: a restart countdown, a waiting mod update and a server in maintenance"> | **Events**: kills, chat, joins and base building, live<br><img src="docs/images/events.webp" alt="Event log of an instance"> |
| **Map**: act on a player where they stand<br><img src="docs/images/map-player.webp" alt="Map zoomed to a player with the action menu open"> | **Vehicles**: owner, last driver and garage<br><img src="docs/images/vehicles.webp" alt="Vehicle table"> |
| **Player history**: BattlEye, Steam and your own bans<br><img src="docs/images/player.webp" alt="Page of a banned player"> | **Bases**: who owns a base, its members and actions<br><img src="docs/images/bases.webp" alt="Bases table with the panel of a flag"> |

## Documentation

The full documentation, including the quick start, the configuration reference
and the operations guide, is at
**<https://bzed.github.io/dayz-server-operator/>**. For the first setup there is
also a [two-page cheat sheet (PDF)](docs/cheatsheet/dzo-cheatsheet.pdf).

## Supported distributions

Each of these installs from its own package manager. How much that means differs,
and the level below is what was actually tested, not what can work:

| Level | Distributions | Tested by |
|---|---|---|
| **Reference** | Debian 13 (trixie) | everything: the blocking CI jobs, the browser e2e suite, `make test-client` against a real DayZ client, and the author's servers |
| **Supported** | Ubuntu 26.04 LTS, Fedora 43 and 44, the RHEL 10 family | a CI install per distribution (`package-install`, `rpm-install`; blocking for Fedora and the RHEL 10 family, not for Ubuntu), podman's own generator over the rendered quadlets (`quadlet-check`), and the [manual release checklist](docs/development.rst) on a VM, once per dzo release line |
| **Best effort** | Arch Linux, Ubuntu interim releases, Debian testing | CI smoke in a container only, and those jobs do not block a merge |

The CI jobs install the package, run `dzo version` and `dzo setup --dry-run` as
the `dayz` user the package creates. They feed the rendered quadlets to the
distribution's own podman generator. They cannot start DayZ, so they do not verify a few things yet. One is SELinux
in enforcing mode on Fedora and the RHEL family: a container can hit an AVC
denial. Another is a real Steam login through the `steamcmd` container wrapper
that those distributions use instead of a `steamcmd` package. The third is a
server on podman 6 (CentOS Stream 10, Arch). The RHEL 10 family has no btrfs
in its kernel, so the snapshot backups do not work there. Arch is container-tested
only: no real host, no Steam login. The [installation guide](docs/installation.rst)
has the matrix with the CI job names and says per distribution what is missing.

## Install

**From the apt repository** (Debian 13 "trixie" and Ubuntu 26.04 LTS or later, amd64; signed, rebuilt from `main`):

`dzo` depends on `steamcmd:i386`, which is non-free and i386 only, so enable both first
(see the [installation guide](docs/installation.rst) for the details and the license prompt).
Debian has it in `contrib`/`non-free`, Ubuntu in `multiverse`:

```console
$ sudo dpkg --add-architecture i386
$ sudo sed -i /etc/apt/sources.list.d/debian.sources -e 's/^Components: main$/Components: main contrib non-free/'   # Debian
$ sudo sed -i /etc/apt/sources.list.d/ubuntu.sources -e '/^Components:.*multiverse/! s/^Components: \(.*\)$/Components: \1 multiverse/'   # Ubuntu
$ sudo install -d -m 0755 /etc/apt/keyrings
$ sudo curl -fsSLo /etc/apt/keyrings/dzo-archive-keyring.asc https://bzed.github.io/dayz-server-operator/apt/dzo-archive-keyring.asc
$ sudo tee /etc/apt/sources.list.d/dzo.sources <<'EOF'
Types: deb
URIs: https://bzed.github.io/dayz-server-operator/apt
Suites: stable
Components: main
Architectures: amd64
Signed-By: /etc/apt/keyrings/dzo-archive-keyring.asc
EOF
$ sudo apt update && sudo apt install dzo
```

The key's fingerprint is `184C DDC4 96A9 C739 D10F  67B0 FE4E E034 4431 4050`.
`stable` serves the same package as the older `Suites: trixie`, which keeps working.

**From the dnf repository** (Fedora 43 or later and the RHEL 10 family, amd64; signed, rebuilt from `main`):

```console
$ sudo curl -fsSLo /etc/yum.repos.d/dzo.repo https://bzed.github.io/dayz-server-operator/rpm/dzo.repo
$ sudo dnf install dzo
```

It is signed with the same key and fingerprint as the apt repository.

**From the pacman repository** (Arch Linux, amd64; best effort, signed, rebuilt from `main`):

```console
$ sudo curl -fsSLo /etc/pacman.d/dzo.conf https://bzed.github.io/dayz-server-operator/arch/dzo.conf
$ printf '\nInclude = /etc/pacman.d/dzo.conf\n' | sudo tee -a /etc/pacman.conf
$ sudo curl -fsSLo /tmp/dzo-repo-keyring.asc https://bzed.github.io/dayz-server-operator/arch/dzo-repo-keyring.asc
$ sudo pacman-key --add /tmp/dzo-repo-keyring.asc
$ sudo pacman-key --finger 184CDDC496A9C739D10F67B0FE4EE03444314050   # compare the fingerprint
$ sudo pacman-key --lsign-key 184CDDC496A9C739D10F67B0FE4EE03444314050
$ sudo pacman -Syu dzo
```

The pacman repository is signed with the same key as the apt and dnf repositories.
Its two CI jobs are best effort: Arch is a rolling release.

**In a container** (any Linux host with rootless podman 5.4 or newer and systemd;
the game servers are containers of the host's podman). `ghcr.io/bzed/dzo` is a
Debian 13 system with dzo and steamcmd. The host user's systemd starts it with
the quadlet and wrapper in `contrib/appliance/`. See the
[container guide](docs/container.rst) for the host requirements and the setup.

Other ways: a `.deb`, an `.rpm` or a static binary from the
[CI artifacts](https://github.com/bzed/dayz-server-operator/actions/workflows/ci.yml),
or build it yourself (a recent Go toolchain, see `go.mod`):

```console
$ git clone https://github.com/bzed/dayz-server-operator.git && cd dayz-server-operator
$ make build && ./bin/dzo version                  # a static binary in ./bin
$ sudo apt install debhelper build-essential       # or the Debian package:
$ dpkg-buildpackage -us -uc -b && sudo apt install ../dzo_*.deb
```

## Quick start

Run these as the service user (`sudo -iu dayz`). The
[quick start](https://bzed.github.io/dayz-server-operator/quickstart.html) has
every step with its explanation.

```console
$ dzo setup                                      # directories, container images, the site checkout
$ dzo steam login --user <steam account>         # password and Steam Guard, once
$ dzo product install dayz-stable                # the server build, about 3 GB
$ # write instances/chernarus/instance.yaml in your site repository, push it, then:
$ dzo site pull && dzo site validate
$ dzo instance create chernarus                  # data volume and first mission
$ dzo instance apply chernarus                   # container units and timers
$ dzo start chernarus
$ dzo mod add 1559212036 --instance chernarus    # a workshop mod (Community Framework)
$ dzo restart chernarus --minutes 5              # announce, lock, kick, restart
```

## Everyday commands

```console
$ dzo status                                     # every instance: state, players, health, restarts
$ dzo stop chernarus --minutes 10                # announce, then stay stopped until dzo start or a host reboot
$ dzo restart chernarus --cancel                 # end a countdown, unlock the server
$ dzo logs chernarus -f                          # the server console
$ dzo mod update chernarus                       # new mod versions, installed by the next dzo restart
$ dzo backup create chernarus && dzo backup list chernarus
$ dzo restore chernarus <snapshot>               # or one path of it

$ dzo token create web --role admin --web > /var/lib/dzo/secrets/web.token
$ dzo user grant <your Steam64 ID> --role admin --username <name>   # the first admin
$ dzo units sync                                 # starts dzo-serve (API, dzo-admin endpoint) and dzo-web:
                                                 # http://127.0.0.1:8081, logins need serve.web_url
$ dzo player list chernarus
$ dzo player msg chernarus all "restart in 5 minutes"
$ dzo rcon exec --instance chernarus players

$ dzo servercfg diff old/serverDZ.cfg new/serverDZ.cfg
$ dzo mod cfgpatches mods/@MyMod/addons/*.pbo    # CfgPatches and requiredAddons of a mod
```

`dzo --help` and `dzo <command> --help` list every flag.

## Status

`dzo` runs real servers today, but it is young. The sections below say plainly
what has been run against the real thing, what is not built, and what has not
been checked yet.

### Run for real

On a Debian 13 development host with a real Steam account, and on a workstation with
the DayZ client:

The development host is the reference distribution. It runs rootless podman 5.4.2,
a user systemd and btrfs.

- **Servers.** DayZ 1.30 (stable) and the experimental build run in the runtime
  image from the generated quadlets, side by side, with workshop mods (CF-Test
  on experimental) and `dzo-admin`; builds and mods come from steamcmd by `dzo`.
  `@<workshop id>` directories work as mod folders, the Steam login and the
  workshop path layout match what the code expects. The process name the health
  check looks for is `enfMain`.
- **BattlEye player events** from a real client with BattlEye (a signed test mod
  sends chat lines): connect, GUID, chat, kick and disconnect.
- **dzo-admin with a real client**, on 1.30
  (`scripts/test-client.sh`, a headless DayZ client against a local server and
  `dzo serve`). It tests the player list, messages in all three styles, and
  teleport (and its refusal in a vehicle). It also tests spawning an item into
  the inventory, the hands and the ground, and an unknown class. Further tests
  cover the crew of a vehicle, class watch rules on items, vehicle repair and
  delete (and the refusal to delete a vehicle with a player inside), flip and
  move of motorbikes, trucks, helicopters and boats, and the vehicle kinds of the
  DayZBicycle mods. For bases it tests territory flags, the builder of a flag and
  the last work on a rebuilt house, also after a server restart. With DayZ
  Expansion it tests the notification types, the virtual garage, and the groups,
  factions and territory owner of a player.
- **The web interface and the map** against a live server with a player, with the
  built-in htmx 2.0.4 and Leaflet 1.7.1 (Debian trixie's versions). The browser
  end-to-end suite (`make e2e`) clicks through the pages, the forms, the map and
  the logins (password with TOTP, Steam, passkey) against fake backends.
- **The Central Economy mission** is fetched from Bohemia's repository by branch or
  by bare commit id, rendered, applied in place, and booted by `dzo test boot`
  (also with CF-Test on the experimental server).
- **Reading mod configs.** `dzo mod cfgpatches` reads the `CfgPatches` of about
  4,900 PBOs of real workshop mods (rapified `config.bin`, LZSS-compressed
  entries, per-folder configs, plain `config.cpp`) and agrees with armake2 on a
  random sample. Running it is what found and fixed the decoder bugs.
- **Backups** on btrfs, as the unprivileged user, on kernel 7.x and Debian 13's 6.12.
- **Monitoring**: the exporter runs on the development host against real systemd
  and podman, Prometheus metrics and `/status` included.
- **Container images and setup**: both images build on podman 5.4.2 and 5.8, the
  game server runs in them, and `dzo setup` ran on the development host.

### Not built yet

- Single sign-on (the web interface has its own logins: Steam or a password,
  plus a second factor).
- One-off restarts at a set time and broadcasts scheduled for a set time
  (restart schedules and repeating server messages exist).
- A web page for backups, and editors for the server configuration in the web
  interface.
- Downloading map tiles from the client depot automatically (you point `dzo` at
  the client's world PBO).
- Golden-master tests for maps whose mission is not Bohemia's (three branches were compared as data
  by hand; see [MILESTONES.md](MILESTONES.md)).
- A size-plausibility check of downloaded workshop items, and a check of real
  workshop PBOs for their prefix.
- The `compat.yaml` boot-test gate for the servermods (`make servermods` writes
  the file; `server_build` stays empty until the boot test fills it).

### Limits worth knowing

- `PlayerIdentity` has no IP address, so `dzo-admin` cannot report one; IPs
  come from RCon.
- The restart counter in the metrics is systemd's and has no reasons.
- A few workshop mods ship an unreadable `config.cpp` (obfuscated, or built from
  macros): `dzo mod cfgpatches` reports an error for 10 of the ~4,900 PBOs. It is
  only a diagnostic and does not decide the load order, which is the order of the
  `mods` list.
- The world sizes of `sakhal` and of unknown maps without tiles are guesses.

### Needs live verification

Things that nobody has checked yet, roughly in the order in which they bite:

- **The package outside Debian.** Ubuntu, Fedora, the RHEL 10 family and Arch have
  only run in containers. That means no `dzo setup` that builds both images, and
  no real Steam login through the `steamcmd` wrapper. It also means no
  SELinux-enforcing host (Fedora, RHEL), and no server on podman 6
  (CentOS Stream 10, Arch). The
  [support matrix](docs/installation.rst) says who is expected to check what, and
  the [release checklist](docs/development.rst) is the list itself.
- **BattlEye's `Verified GUID` line.** The other player events (connect, GUID, chat,
  kick, disconnect) were captured from a real client with BattlEye and the patterns
  fixed. The verified-GUID line needs a BattlEye master that answers, which it did not
  from the development host or the workstation (`Ban check timed out`). See the
  [FAQ](docs/faq.rst).
- **steamcmd's failure paths.** A real login, server install, workshop
  download and forced refresh have worked. The wording of the other prompts
  (wrong password, Steam Guard by mail or by mobile confirmation, rate
  limiting) is from community reports. So is the wording of failed jobs.
- **The weekly image refresh.** The timer fired by itself on a host with podman
  5.4.2. That build used `--pull=newer` and the layer cache. It kept a base image
  that was two months old, and the cached apt layer, so the images did not
  change. Builds now use `--pull=always --no-cache` and `apt-get dist-upgrade`.
  A timer run of the new command is still to be seen.
- **`dzo test boot` in some modes**: `--container`, `cfggameplay.json` (the
  server only reads it with `enableCfgGameplayFile = 1`) and Windows. It has
  passed on 1.30, on a good instance. It fails on a mission script error, an
  XML file that does not parse, and a missing `<ce folder>`.
- **Other podman versions** than 5.4.2 for the quadlet keys
  (`HealthStartup*`, `HealthOnFailure=kill`, `Notify=healthy`, `StopTimeout`,
  `Volume=…:O`). The images also build on podman 5.8, but the keys were tested
  on 5.4.2 only.

## Developing

```console
$ make check     # everything CI checks; run it before every push
$ make fmt       # gofmt (golangci-lint fmt also applies goimports)
$ make lint      # golangci-lint (v2.14.0, the version CI pins)
$ make reuse     # SPDX/REUSE licence header check
$ make test      # unit tests
$ make cover     # tests + the 85% coverage gate
$ make licenses  # dependency licence allow-list check
$ make screenshots  # the images of the README and the docs, from an invented installation
$ make e2e       # browser end-to-end tests (needs Chrome or Chromium; make e2e-container runs them in podman)
```

`make check` runs the formatting check, vet, lint, the licence checks,
govulncheck, the tests with the race detector, the browser tests, a short fuzz
run and the coverage gate. `.github/workflows/ci.yml` runs the same steps on
every push. It also builds the static binary and the `.deb`, `.rpm` and Arch
packages, installs them in the containers of each distribution, and uploads
coverage and JUnit test results to Codecov. [`AGENTS.md`](AGENTS.md) has the
rules for contributors. Tests that need a real DayZ server and client
(`make test-findfile`, `make test-client`) run on a development machine only; see
the [development guide](docs/development.rst) and the
[testing strategy](IMPLEMENTATION_PLAN.md#c15-testing-strategy-and-ci-d20-d21).
The full design, with decisions, legacy analysis and the phased roadmap, is in
[`IMPLEMENTATION_PLAN.md`](IMPLEMENTATION_PLAN.md).

<details>
<summary>The packages</summary>

| Package | What it does |
|---|---|
| `cmd/dzo` | The CLI that wires everything together |
| `internal/config` | Loads and validates `/etc/dzo/config.yaml` (data paths, products, notification targets) |
| `internal/site` | The site repository's schema types (`site.yaml`, `instance.yaml`, overlays) and its git plumbing |
| `internal/resolve` | Combines `config.yaml`, the site checkout and the cache into one resolved instance, including its quadlet spec (`dzo instance show`) |
| `internal/instance` | One instance's lifecycle: the failed-render gate, quadlet and timer materialization, systemd start/stop/restart, the BattlEye lock/kick graceful restart |
| `internal/quadlet` | Renders podman quadlet `.container` units (health checks, networking, mounts, the start-rate limit) |
| `internal/mission` | The mission render/apply pipeline: pristine fetch, staging, apply plan, atomic writes with a file history |
| `internal/ce` | JSON and XML merge primitives for mission, mod and overlay data, and `<ce folder>` registration |
| `internal/servercfg` | Parses and writes `serverDZ.cfg` and diffs two versions |
| `internal/runfiles` | The keys, `serverDZ.cfg` and BattlEye config an instance needs besides its mission |
| `internal/cache` | The immutable, generation-based download cache with atomic activation and safe garbage collection |
| `internal/steam` | The steamcmd login state machine (pty-driven) and a non-interactive mode for scheduled jobs |
| `internal/product` | Update scheduling, the Steam Web API freshness client, the steamcmd job runner and the install flow for server builds, workshop mods and local servermods |
| `internal/updates` | The update engine (`dzo update check`, hourly): refreshes the mods, finds pending updates and starts the restarts by each instance's policy |
| `internal/control` | What `dzo serve` knows about the restarts of every server: the running job, the next scheduled restart from systemd, waiting updates and maintenance. It launches and cancels the jobs for the API |
| `internal/units` | `dzo units sync`: writes the quadlets, timers and services dzo generates and removes the ones that no longer apply |
| `internal/supervise` | Runs an instance's game container through podman when the unit starts a supervisor (`podman.mode: remote`, the container appliance) |
| `internal/integrate` | Turns the mod integrations and overlays of an instance into what the render merges |
| `internal/safefs` | Reads and writes files in trees the game container can change, refusing links, FIFOs and oversized files |
| `internal/logs` | Rotates and archives the profile logs and writes the crash summary |
| `internal/legacy` | `dzo legacy`: converts the legacy dayzdockerserver repositories into a site configuration |
| `internal/moddeps` | Reads `CfgPatches` and `requiredAddons` from a PBO or a `config.cpp` (diagnostics) |
| `internal/battleye` | The native BattlEye RCon client: login, commands, multi-packet answers, the event stream |
| `internal/a2s` | The Valve A2S server-query client |
| `internal/health` | `dzo health startup` and `live`: process, A2S and optional RCon probes |
| `internal/hooks` | Runs the extension-point scripts (`pre_start`, `post_stop`, …) with a `DZO_*` environment |
| `internal/notify` | Discord notifications, per-event templates and event coalescing |
| `internal/killfeed` | The optional Discord kill feed: a filter, a delay for PvP servers, batches under Discord's limit |
| `internal/broadcast` | The welcome and the repeating server messages, through `dzo-admin` or RCon |
| `internal/monitor`, `internal/exporter` | Prometheus `/metrics`, JSON `/status`, Icinga/Nagios checks, served over HTTP or TLS with mutual TLS, a bearer token or an IP allow-list |
| `internal/tlsfiles` | TLS certificates and CA pools from files, reloaded when a renewed certificate arrives |
| `internal/btrfs`, `internal/backup` | Snapshots by ioctl as the unprivileged user; the snapshot index, retention policy and full or partial restore |
| `internal/admin`, `internal/api`, `internal/apiclient`, `internal/serve` | The operator side of `dzo-admin` (protocol, hub, audit log, spawn limits), the `/api/v1` JSON API with scoped tokens, its Go client, and `dzo serve` |
| `internal/auth` | The primitives of web logins: password hashing, TOTP, recovery codes, Steam OpenID, the client address behind proxies |
| `internal/moderation` | Bans, ban evidence and player sightings in SQLite; renders `bans.txt` and enforces bans over RCon |
| `internal/presence`, `internal/vehicles`, `internal/structures`, `internal/factions` | The records dzo keeps from what `dzo-admin` reports: the player history, who drove a vehicle last, who built a base, a player's last Expansion faction |
| `internal/lookups`, `internal/steamweb`, `internal/geoip` | What BattlEye's master server, Steam and the GeoIP databases say about a player, for the player pages |
| `internal/web`, `internal/maptiles` | The web interface (server-rendered pages, htmx, a Leaflet map, logins) and the map tiles built from the game's world PBOs |
| `internal/servermods` | `make servermods`: packs `servermods/*/src/*` into reproducible PBOs with [WoozyMasta/pbo](https://github.com/WoozyMasta/pbo) (MIT) and writes `compat.yaml` |
| `internal/boottest` | `dzo test boot`: boots a real DayZServer from a disposable tree and checks the logs |
| `internal/setup` | `dzo setup`: data directories, the two container images (`images/`), the Steam login hand-off, the site clone and the weekly image refresh timer |
| `servermods/dzo-admin` | The Enforce Script servermod (a submodule): state push, admin actions, marker API |

</details>

## Licence

AGPL-3.0-or-later. This repository follows the [REUSE](https://reuse.software/)
specification — every file carries an SPDX header, and licence texts live
under [`LICENSES/`](LICENSES/). See [`LICENSE`](LICENSE) and
[`debian/copyright`](debian/copyright) for details.
