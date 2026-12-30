.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Command reference
=================

All commands run as the service user (``sudo -iu dayz``). ``dzo <command>
--help`` shows every option, and the man pages have the full reference. The most used
commands are on the :download:`cheat sheet <cheatsheet/dzo-cheatsheet.pdf>` (two A4 pages).

Setup and Steam
---------------

.. list-table::
   :widths: 45 55

   * - ``dzo setup [--dry-run]``
     - first-time setup as the service user: podman version check, directories,
       container images, site repo, weekly image refresh timer (see
       :doc:`installation`)
   * - ``dzo setup --images-only``
     - rebuild the container images from a freshly pulled base, without the layer cache, and prune
       the old ones
   * - ``dzo steam login [--user <name>] [--passthrough]``
     - interactive Steam login (password and Steam Guard)
   * - ``dzo steam status``
     - account, last login, session state

``--steamcmd <program>`` (``dzo mod add | update | refresh`` and ``dzo product install | update``)
and ``dzo steam login --command <program>`` choose the program that runs Steam's commands. The default is ``steamcmd`` when the host has it, and ``/usr/libexec/dzo/steamcmd-container``
when it does not (Fedora, RHEL, Arch). The wrapper runs the ``localhost/dzo-steamcmd``
image that ``dzo setup`` built (see :doc:`installation`).

Site repository
---------------

.. list-table::
   :widths: 45 55

   * - ``dzo site pull | validate``
     - update the site checkout (clone it the first time), load it and resolve every
       instance. ``validate`` also warns about a time range that dzo cannot read
       (``updates.quiet_hours``, ``updates.window``)
   * - ``dzo site status | commit -m <msg> [--push]``
     - uncommitted changes in the checkout (``dzo mod add`` edits it); commit and push them.
       ``--push`` also pushes the commits that the checkout has already (``pushed 2 commits``)

One dzo process at a time changes the site checkout. ``dzo site pull``, ``dzo site commit``,
``dzo mod add``, ``dzo mod remove`` and ``dzo instance mods move`` take a lock for it, the file
``site.lock`` below ``paths.db``. A command waits at most 30 seconds for the lock and then fails
with ``another dzo process works on the site checkout``. ``dzo site status`` and
``dzo site validate`` only read the checkout and do not wait.

Products and updates
--------------------

.. list-table::
   :widths: 45 55

   * - ``dzo product install <product>``
     - first download of a server build
   * - ``dzo product update <product> [--force]``
     - download a new server build (manual only)
   * - ``dzo update check [--apply]``
     - check mods; with ``--apply``, start the update restarts that the rules allow now, and do not follow
       them; report new server builds
   * - ``dzo update status``
     - pending updates and why they wait
   * - ``dzo update gc [--min-age <d>]``
     - remove generations of server builds and mods that no instance uses (default: older than 14 days).
       What a server runs always stays. While an instance does not resolve, or its record of the generations
       is not readable, the command removes nothing and fails
   * - ``dzo cache list | gc <store dir> [--keep N]``
     - low-level: list the generations of one store, or remove all but the newest ``--keep`` (default 3); the
       current one always stays

Instances
---------

.. list-table::
   :widths: 45 55

   * - ``dzo instance show <name> [--quadlet]``
     - print the resolved configuration (see :doc:`resolved-instance`)
   * - ``dzo instance create <name>``
     - first render: subvolume, pristine mission, first live mission (fails if the instance exists)
   * - ``dzo instance apply <name> [--dry-run]``
     - (re)generate the units and timers, and reload ``dzo serve`` if it runs (:ref:`applying`)
   * - ``dzo units sync [--dry-run] [--deploy <name>|*]``
     - write the quadlets and timers of every instance and of the host, and remove the ones that no longer apply.
       It never starts or stops a game server. It reloads ``dzo serve`` if that runs. It exits with an error if systemd
       refuses a step (:ref:`applying`).
       ``--deploy`` writes the new generations of instances with pending
       updates now
   * - ``dzo watchdog``
     - finish or undo what a dead :ref:`job <jobs>` left behind, and start the servers in
       :ref:`maintenance <maintenance>` after a reboot of the host (``dzo-watchdog.timer`` runs this every minute, see
       :ref:`watchdog`). It prints nothing if there is nothing to do. It exits with an error if it failed for a server
   * - ``dzo instance clone <old> <new> [--force]``
     - copy an instance's data into a new instance of the site repository
   * - ``dzo instance remove <name> [--keep-snapshots] [--delete-logs] [--yes]``
     - stop, remove units and data, and the restart history. Refused while a :ref:`job <jobs>` of the server runs
   * - ``dzo instance upgrade <name> --build <id> [--wipe] [--yes] [--dry-run] [--now | --minutes N --lock N --kick N --text T]``
     - switch to another installed server build, as a :ref:`job <jobs>` (see :doc:`mods-and-updates`); starts the
       server and ends the :ref:`maintenance <maintenance>`
   * - ``dzo instance mods list <name>``, ``dzo instance mods move <name> <id> --before | --after <other>``
     - the mod list and its order (add and remove: ``dzo mod add | remove``); ``move`` keeps
       the layout of ``instance.yaml`` too
   * - ``dzo instance hook <name> <point>``
     - run the hook scripts of one hook point (the units use it, see :doc:`missions`)
   * - ``dzo instance shutdown <name>``
     - ask the server to shut down over RCon and wait (the unit's ``ExecStop``)
   * - ``dzo instance ack-failure <name>``
     - allow starts again after a failed render or crash loop (after a crash loop, ``dzo start`` works without it)
   * - ``dzo instance start | stop <name> [--config <file>]``, ``dzo instance restart <name> [--config <file>] [--graceful --rcon-addr <host:port>]``
     - low-level: ``systemctl --user`` on the unit, without a countdown and without the mod updates that wait (use
       ``dzo start``, ``dzo stop`` and ``dzo restart``). Refused while a job of the server runs. ``start`` and
       ``restart`` end the :ref:`maintenance <maintenance>`; ``stop`` does not begin one. ``--config`` names the
       ``config.yaml`` with the directory of the jobs. If it does not load, the command prints a warning and goes on
   * - ``dzo start <name> | --all``
     - install the mod updates that wait and start one instance, or every instance one after another; ends the
       :ref:`maintenance <maintenance>`. A :ref:`job <jobs>`
   * - ``dzo stop <name> | --all [--graceful | --minutes N --lock N --kick N --text T] [--no-start-after-reboot] [--cancel]``
     - stop and stay stopped (:ref:`maintenance <maintenance>`); with a countdown option, announce, lock and kick the players first (:ref:`graceful-stop`); ``--all`` takes every instance, their countdowns running together. A :ref:`job <jobs>`, which replaces a restart that runs. ``--no-start-after-reboot``: also stay stopped after a reboot of the host (default: start again)
   * - ``dzo restart <name> [--minutes N --lock N --kick N --text T] [--now] [--cancel]``
     - graceful restart that installs the mod updates that wait; starts a server that is down, and ends the :ref:`maintenance <maintenance>`. A :ref:`job <jobs>`; ``--cancel`` ends its countdown, or that of a stop
   * - ``dzo status [<name>] [--json] [--write <dir>]``
     - state, players, health, restarts, last render (what the exporter reports)
   * - ``dzo exporter``
     - serve ``/metrics`` and ``/status`` (the exporter unit runs this)
   * - ``dzo logs <name> [-f] [-n N]``
     - server console (the unit's journal)
   * - ``dzo logs rotate <name> | --all [--dry-run]``
     - move old profile logs into the archive, apply its retention (see :doc:`operations`)
   * - ``dzo logs archive <name> [--since 7d] [--match <re>]``
     - list the archived profile logs
   * - ``dzo logs crash-summary <name>``
     - after an unclean exit: an entry in the restart history, and tails of the newest logs to the journal
       and Discord (the unit runs it)
   * - ``dzo shell <name> [-- command…]``
     - a debug container with the instance's mounts and no network (``--network host`` to reach its ports)
   * - ``dzo exec <name> <command…>``
     - a command in the running container
   * - ``dzo rcon exec --instance <name> <command>``
     - one RCon command with the instance's port and password
   * - ``dzo rcon console <name>``
     - interactive console with the server's messages
   * - ``dzo rcon rotate <name> [--restart]``
     - a new RCon password (read at the next start)
   * - ``dzo wipe <name> [--restart] [--yes] [--no-snapshot]``
     - wipe the world (confirmation, destructive snapshot first)

Mods
----

.. list-table::
   :widths: 45 55

   * - ``dzo mod add <id | local name> --instance <name> [--server]``
     - install a mod and add it to an instance (a local mod is always a servermod); the line
       keeps the layout and the comments of ``instance.yaml`` (:ref:`adding-mods`)
   * - ``dzo mod add <local name> --instance <name> --client --force``
     - debugging only: a signed local mod that clients load too (:ref:`debug-client-mods`)
   * - ``dzo mod list [<instance>]``
     - the mods of an instance and their installed generation
   * - ``dzo mod remove <id | local name> --instance <name>``
     - remove a mod from an instance's list (:ref:`adding-mods`)
   * - ``dzo mod update [<instance>]`` (also ``dzo mod download``)
     - download the mods listed in ``instance.yaml`` that are missing, and new versions of the installed ones (to add a new mod to the list use ``dzo mod add``)
   * - ``dzo mod refresh <id>… | --all [--instance <name>] --force``
     - force a fresh download
   * - ``dzo mod cfgpatches <pbo | config.bin | config.cpp>…``
     - print the ``CfgPatches`` classes and ``requiredAddons`` of each file (diagnostics)
   * - ``dzo mod deps <pbo | config.bin | config.cpp>… [--order] [--provides <class,…>]``
     - check that every ``requiredAddons`` entry is provided; ``--order`` also prints a dependency-sorted
       order (diagnostics, does not change the load order, which is the order of the ``mods`` list)

Missions and config
-------------------

.. list-table::
   :widths: 45 55

   * - ``dzo instance render <name> [--dry-run] [--update-pristine]``
     - build the mission and apply it in place, or show what would change; a fetch (first render, ``--update-pristine``) prints the update report
   * - ``dzo mission init | update <name> [--dry-run]``
     - first live mission; ``update`` fetches a new pristine version, prints the update report and shows the plan; ``--dry-run`` prints the report and installs nothing
   * - ``dzo mission status <name>``
     - source, age of the pristine copy, what the next render would change
   * - ``dzo mission rollback <name> [<time>] [--list]``
     - restore managed files from file history
   * - ``dzo mission reinit <name> [--yes]``
     - recreate the live mission (confirmation and snapshot)
   * - ``dzo mission diff | apply <staging dir> <live dir> --manifest <file>``
     - low-level: show or apply the plan of a staging tree onto a live mission (``dzo instance render`` does
       both for an instance)
   * - ``dzo servercfg show <serverDZ.cfg>``
     - the effective keys of a ``serverDZ.cfg``
   * - ``dzo servercfg diff <old.cfg> <new.cfg>``
     - the differences of the effective keys of two ``serverDZ.cfg`` files
   * - ``dzo config validate``
     - load and validate config.yaml, and resolve the site's instances
   * - ``dzo config get <key>``
     - one resolved path of config.yaml (``paths.cache``, ``paths.data``, ``paths.db``,
       ``paths.instances``, ``paths.logs``, ``paths.secrets``, ``paths.site``, ``paths.snapshots``),
       as dzo uses it after expanding ``${data}``; the steamcmd container wrapper reads
       ``paths.secrets`` and ``paths.cache`` with it (:doc:`installation`)

Backups
-------

.. list-table::
   :widths: 45 55

   * - ``dzo backup create <name> [--reason <reason>]``
     - take a snapshot now
   * - ``dzo backup list [<name>]``
     - the snapshots of one instance or of every instance
   * - ``dzo backup diff <name> <id> [<id2> | live]``
     - the files that differ between two snapshots, or a snapshot and the live instance
   * - ``dzo backup prune [<name>] [--dry-run] [--adopt-orphans | --delete-orphans]``
     - apply the retention policy
   * - ``dzo backup pin | unpin <name> <id>``
     - protect a snapshot from pruning
   * - ``dzo restore <name> <id> [--path <path>]``
     - full or partial restore

Monitoring and notifications
----------------------------

.. list-table::
   :widths: 45 55

   * - ``dzo check remote --url <status url> [--instance <name>] [--timeout <d>]``
     - Icinga plugin
   * - ``dzo check a2s <host>:<query port>``
     - Icinga plugin, game server only
   * - ``dzo notify test --url <Discord webhook URL> [--message <text>]``
     - send a test message to a Discord webhook
   * - ``dzo health startup | live --query <host:port>``
     - the health probes of the container (the quadlet keys ``HealthStartupCmd`` and ``HealthCmd``)

Web interface and API
---------------------

.. list-table::
   :widths: 45 55

   * - ``dzo serve``
     - run the JSON API and the endpoint the dzo-admin mods call (see :doc:`api`)
   * - ``dzo web``
     - run the web interface (see :doc:`web`)
   * - ``dzo token create <name> --role <role> [--instance <name>…] [--delegate | --web] [--ttl <d>]``
     - create an API token; the secret is printed once. ``--delegate`` may name the acting user (scripts and tools), ``--web`` is the token of ``dzo web``, which acts for logged-in people (see :doc:`api`)
   * - ``dzo token list`` / ``dzo token revoke <id>``
     - list or delete tokens
   * - ``dzo user list``
     - the people who may use the web interface, with their grants (Steam ID, username, name, ``instance=role``, state)
   * - ``dzo user grant <steamid> --role <role> --username <name> [--instance <name>…] [--name <text>]``
     - give a role (``viewer``, ``moderator``, ``operator``, ``admin``) on the listed instances, or on ``*`` (every instance, also later ones) without ``--instance``. Creates the person and replaces the role on instances they already have. ``--username`` (3 to 32 of ``a-z 0-9 . _ -``, unique, not case-sensitive) is the login name and what people see; a new person needs it, for an existing one it is kept unless given, and only an administrator changes it (here or on the people page). ``--name`` is an optional display name. This is how the first admin is made
   * - ``dzo user revoke <steamid> [--instance <name>…]``
     - take the roles on the listed instances away, or every grant without ``--instance``. A person left without a grant is logged out
   * - ``dzo user password <steamid|username>``
     - set the password of a person who has a role and a username, reading the password from the terminal (twice, no echo) or one line from a pipe. For when Steam sign-in does not work: the first login with it sets up a second factor. All sessions of the person end
   * - ``dzo user disable <steamid>`` / ``enable`` / ``delete``
     - block a person from logging in (their sessions end, grants stay) / allow it again / delete the person with grants, credentials and sessions
   * - ``dzo user reset <steamid|username>``
     - remove password, TOTP, passkeys, recovery codes and sessions (the username stays); the person signs in through Steam and sets up a second factor again

``dzo user`` runs on the host of ``dzo serve`` and writes its database
(``<paths.db>/dzo.sqlite``) directly. That is safe while ``dzo serve`` runs,
like ``dzo token`` with the token file. So it works when nobody can
log in. Every change is written to the audit log with the source ``cli`` and the actor ``cli:$USER``.

Map tiles
---------

.. list-table::
   :widths: 45 55

   * - ``dzo map tiles build <map> [data.pbo] [--force]``
     - build the satellite tiles of a map from its data PBO (see :doc:`admin-map`)
   * - ``dzo map tiles status``
     - maps with tiles, and whether the source file changed since

Players and vehicles
--------------------

These talk to a running ``dzo serve`` through the API. Give them a token with
``--token-file <file>`` or ``$DZO_TOKEN``; ``--api <url>`` picks the
installation (default: the local ``serve.listen``). They need the
:doc:`dzo-admin mod <admin-map>` on the instance.

.. list-table::
   :widths: 45 55

   * - ``dzo player list <instance>``
     - online players
   * - ``dzo player groups <instance>``
     - list the Expansion groups with their id, name, and members (rank, name, BI GUID)
   * - ``dzo player group <instance> <steamid> <group-id|none> --expect <id|none>``
     - move an online player into an Expansion group. ``none`` takes the player out of every group. ``--expect`` is
       required: it is the group the player is in now (``none`` for no group). The mod refuses when the player is
       in another group by now. Nothing is sent without ``--expect``
   * - ``dzo player faction <instance> <steamid> <name|none> --expect <name|none>``
     - set the Expansion AI faction of an online player. ``none`` removes the faction. ``--expect`` is required: it
       is the faction the player has now (``none`` for no faction). A faction name the mod did not list is refused
   * - ``dzo events <instance> [-f] [-n <lines>] [--kind <kind,...>] [--json] [--no-color]``
     - what happens in the game, journalctl style: kills, deaths, joins, building and raids, chat, admin actions.
       Prints the newest ``-n`` events (default 20; the feed is kept over restarts of ``dzo serve``) and exits;
       ``-f`` follows until Ctrl-C and reconnects by itself, marking events that were lost with ``-- events missed --``.
       ``--kind`` takes kinds (``kill``, ``chat``, ...) or groups (``kills``, ``chat``, ``players``, ``building``,
       ``raids``, ``flags``, ``stashes``, ``admin``). ``--json`` prints one JSON object per event. Colours only on a
       terminal. Names and chat are printed with control characters replaced by ``?``. Needs the ``view`` role.
   * - ``dzo player msg <instance> <steamid|all> <text> [--style chat|important|friendly|blue|notification|expansion|rcon] [--type toast|baguette|activity|killfeed|market|garage] [--title <text>] [--seconds <n>]``
     - message one player or everyone. ``chat``, ``important``, ``friendly`` and ``blue`` are coloured chat lines; ``notification`` is
       the on-screen notification of the game (``--title``, default "Server", and ``--seconds``, default 10, at most 60);
       ``expansion`` is an Expansion notification of ``--type`` (default ``toast``) and needs DayZ Expansion on the server;
       ``rcon`` is BattlEye's ``say``, to everyone only
   * - ``dzo player kick <instance> <steamid> <reason...>``
     - kick a player; the reason (at most 64 bytes) is shown to them
   * - ``dzo player heal <instance> <steamid>``, ``dzo player fixgear <instance> <steamid>``
     - heal a player (health, blood, shock, bones, bleeding, diseases, heatstroke, food and water; a bolt that
       is stuck in them falls to the ground); repair everything they carry and wear
   * - ``dzo player kill <instance> <steamid> --yes``
     - kill a player (needs ``--yes``: it cannot be undone)
   * - ``dzo player tp <instance> <steamid> (--x <x> --z <z> | --to <steamid>)``
     - teleport a player
   * - ``dzo player give <instance> <steamid> <class> [--qty <n>|default|max] [--health <0..1>] [--target inventory|hands|ground] [--attachments]``
     - spawn an item for a player
   * - ``dzo player spawn <instance> <class> --x <x> --z <z> [--qty <n>|default|max] [--health <0..1>] [--attachments]``
     - spawn an item on the ground at a position; a quantity above the stack size makes more stacks
   * - ``dzo vehicle list <instance>``
     - persistent vehicles, the ones stored in the Expansion virtual garage included and marked as
       stored (with the garage's owner or territory; the owner is named and their Steam ID shown
       when the player database knows the garage's BI GUID, otherwise the GUID is shown; one whose
       entity-storage file is lost is marked as having no storage file)
   * - ``dzo vehicle spawn <instance> <class> --x <x> --z <z>``
     - spawn a vehicle with its parts and fuel at a position, 0.3 m above the highest surface there (a boat: 1 m above the water). The
       answer holds the id of the new vehicle: ``n<low>.<high>`` until the game gives it a persistent id, then ``v...``; both work.
       A lifetime that ``types.xml`` gives its class and that is shorter than one day (86400 seconds) is raised
       to one day, so the economy does not delete the vehicle while players are online; a longer lifetime stays
       (needs dzo-admin 0.13.0). The wheels keep their clearance (needs dzo-admin 0.13.1)
   * - ``dzo vehicle repair <instance> <id> [--scope all|engine|parts|wheels|fluids|missing]``
     - repair a vehicle; ``all`` also refuels it and fits missing parts. ``parts`` and ``all`` fill every battery
       that the vehicle carries to full, after its health is repaired (a damaged battery stores less); ``wheels``
       leaves the batteries alone, because a battery is no wheel
   * - ``dzo vehicle flip <instance> <id>``
     - stand a vehicle upright where it is, with speed and spin at zero. It keeps its own height when that is
       above the surface, so one under a bridge or under a roof stays there. A vehicle more than 0.5 m below the
       ground goes to the highest surface over it, upright and above the ground: that recovers a vehicle that
       fell through the world. A vehicle in a bunker or in a cave is lifted the same way. A boat goes 1 m above
       the water. An unoccupied motorbike or bicycle gets its kickstand. Needs dzo-admin 0.13.1
   * - ``dzo vehicle uncover <instance> <id>``
     - take an Expansion vehicle out from under its cover; the vehicle gets a new id, and the answer names it
   * - ``dzo vehicle unlock <instance> <id>``
     - unlock an Expansion vehicle; anyone can open it, and the owner's key still locks it again
   * - ``dzo vehicle unregister-key <instance> <id>``
     - unpair the key of an Expansion vehicle and remove its lock; this cannot be undone
   * - ``dzo vehicle move <instance> <id> --x <x> --z <z>``
     - put a vehicle at a position, its collision box 0.3 m above the highest surface there (ground, water, road or roof; a boat: 1 m above the water), upright and at rest. The highest surface at the target counts, also a bridge or a roof over it: a target under a bridge puts the vehicle on the bridge. The wheels keep their clearance, which needs dzo-admin 0.13.1. Players inside move with it, at most
       ``admin.move_occupied_max`` metres (:doc:`configuration`)
   * - ``dzo vehicle delete <instance> <id>``
     - delete a vehicle; one with players inside is not deleted (the game server crashes after it), so there is
       no flag to force it
   * - ``dzo flag raise <instance> <id>``
     - raise a territory flag and fill its timer; the id is the id of its marker on the ``Flags`` layer (``/map/markers``)
   * - ``dzo flag charge <instance> <id>``
     - fill the battery of every codelock inside the radius of a flag (its Expansion territory, else the 60 metres a
       flag has) and print how many it filled and how many locks have no battery
   * - ``dzo flag members <instance> <id>``
     - list the members of the flag's Expansion territory: the rank (``owner``, ``moderator`` or ``member``), the
       name and the Steam ID, or the BI GUID when the player never connected to these servers. An id no flag has is
       an error ``flag <id> not found``
   * - ``dzo flag member-add <instance> <id> <steamid>``
     - add a player to the flag's Expansion territory as a member; the name is the one the player database knows
   * - ``dzo flag member-remove <instance> <id> <guid>``
     - remove a member by their BI GUID (the third column of ``dzo flag members``). The owner cannot be removed
   * - ``dzo flag owner <instance> <id> <steamid> --expect <guid>``
     - make an online player the owner of the flag's Expansion territory. ``--expect`` is required: it is the BI GUID
       of the current owner (``dzo flag members`` shows it). The old owner becomes a member. The mod refuses when the
       owner is another one by now. Only the new owner has to be online
   * - ``dzo flag destroy <instance> <id> --confirm <name>``
     - delete everything inside the radius of the flag and the flag last, and print how many objects it took on.
       ``--confirm`` is required and has to be the name of the territory, or the id of a flag without a territory;
       without it the command fails before it sends anything

Bans and evidence
-----------------

These talk to a running ``dzo serve`` through the API, like the player commands (``--token-file`` or
``$DZO_TOKEN``, ``--api``). See :doc:`moderation`.

.. list-table::
   :widths: 45 55

   * - ``dzo ban add (--steam <id> | --guid <guid> | --ip <addr>) --duration <30m|12h|7d|2w|permanent> (--instance <name> | --global) [--reason <text>] [--message <text>] [--evidence <id>]``
     - ban a player; the answer says per instance whether the ban is in force or pending
   * - ``dzo ban list [--state active|expired|revoked] [--instance <name>] [--query <text>] [--limit <n>]``
     - bans, newest first
   * - ``dzo ban show <id>``
     - a ban with its targets, evidence and history
   * - ``dzo ban edit <id> [--duration ...] [--reason ...] [--message ...] [--add-ip <addr>] [--remove-ip <addr>] ...``
     - change only the given fields
   * - ``dzo ban revoke <id> --reason <text>``
     - unban: end a ban now (it stays in the history)
   * - ``dzo evidence add (--steam <id> | --guid <guid> | --ip <addr>) --instance <name> (--log <text> | --file <path|-> | --note <text> | --image <file> [--caption <text>])``
     - file evidence against a player
   * - ``dzo evidence list (--steam <id> | --guid <guid> | --ip <addr>)``
     - the evidence filed against a player

Migration and development
-------------------------

.. list-table::
   :widths: 45 55

   * - ``dzo legacy convert-config --repo <dir> --ref <branch>… --out <dir>``
     - example site config from dayzdockerserver branches (see :doc:`migration`)
   * - ``dzo test boot <name> [--server steam|<dir>] [--mods-from …] [--container] [--expect <re>] [--out <dir>]``
     - boot a real server on a render result (development machines only)
   * - ``dzo test boot --vanilla <name>``
     - boot the unmodded server and record the baseline of this server build
   * - ``dzo gen-man <dir>``
     - write the man pages of every command (the Debian build runs it)
   * - ``dzo servermods build [--out <dir>] [--lock <file> | --update-lock]``
     - pack ``servermods/*/src/*`` into reproducible PBOs and write ``compat.yaml`` (``make servermods`` runs it)
   * - ``dzo version``
     - print the version of dzo
