.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Mods, updates and server upgrades
=================================

Mods update automatically. Server builds never do.

.. _adding-mods:

Adding and removing mods
------------------------

.. code-block:: sh

   dzo mod add <workshop id | local name> --instance deerisle [--server]
   dzo mod list [deerisle]
   dzo instance mods list deerisle
   dzo instance mods move deerisle <id> --before <other id>     # or --after
   dzo mod remove <workshop id | local name> --instance deerisle

``dzo mod add`` installs the mod first, and only then adds it to the instance's
``instance.yaml`` in the site repository. The change stays uncommitted, so you
can commit it. The change takes effect at the next restart :ref:`job <jobs>` or
start job, for example ``dzo restart``.

These commands change the file line by line, so the commit shows the change
only. Every other line stays as you wrote it: the comments, the blank lines, the
order of the settings, and the comment at the end of an entry.

* ``dzo mod add`` writes ``- {id: 123}  # <title>`` behind the last mod that is
  on. With ``--server`` the line is ``- {id: 123, server: true}  # <title>``, and
  a local mod is ``- {local: name, server: true}``. The title comes from Steam.
  dzo asks Steam for a few seconds. Without an answer the line has no comment,
  and dzo says nothing else about it. A local mod has no title.
* ``dzo mod remove`` deletes the entry of the mod.
* ``dzo instance mods move`` moves the entry with its comment, right before or
  behind the other mod.

A mod that is switched off with a ``#`` is not in the mod list. ``dzo mod remove``
removes the entry that is on, and the switched-off lines around it stay as they
are. ``dzo instance mods move`` places the mod next to a mod that is on. To
switch a mod on, take the ``#`` away in git: ``dzo mod add`` would write a second
line for a mod that is only switched off.

dzo rewrites the whole file when it cannot edit it line by line: a mods list in
one line (``mods: [{id: 1}]``), an anchor, or a symbolic link. The command
works, but the diff can be larger. Write the list in lines to keep the layout.

These commands change the site checkout, so they wait for the lock of the
checkout first, as ``dzo site pull`` does (:doc:`cli`).

.. _debug-client-mods:

Debugging a client mod you build yourself
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

Players download client mods from the Steam Workshop, so dzo only allows local mods as
servermods. To test a client mod that is not on the Workshop yet, load a **signed local mod on
the clients as well**. It covers a mod of your own, or one that needs a test client. This is
for debugging on a test server only, and dzo makes you say so:

.. code-block:: sh

   dzo mod add mytest --instance debug --client --force

``--client`` alone is refused with the reasons; ``--force`` confirms that you know them:

* clients cannot download the mod. Every player must install the same signed
  build by hand, as ``@<name>`` in the game's folder, and start the game with it (``-mod=@<name>``);
* the mod directory must carry ``keys/<authority>.bikey`` and, for every PBO,
  ``<pbo>.<authority>.bisign`` made with that key (see the ``dayz-mod-pack.sh`` of the dayz-dev
  tools, or armake2). dzo checks that the files are there and belong together, not the
  signature itself. A server with ``verifySignatures`` kicks a client whose PBOs do not match;
* the key goes into the server's ``keys/``, so it accepts every player who has that mod.
  Anyone holding the private key can then join; never do this on a public server.

The entry in ``instance.yaml`` is ``{local: mytest, debug_client: true}``. The mod is read like
any local mod (``localmods/<name>/`` or ``local_mods`` in ``site.yaml``) and passed to the server
as ``-mod=@mytest``. ``dzo mod list`` lists it as ``client (debug, local)``. ``dzo site
validate``, ``dzo mod add`` and ``dzo instance apply`` print a warning for every such mod, so it
is not forgotten. To go back, ``dzo mod remove`` it.

**Load order is the order of the ``mods`` list.** dzo passes the mods to the
server in exactly that order (``-mod=`` for client mods, ``-servermod=`` for
server mods). It does not reorder them or check dependencies. Mods often
provide the same content under different names, so a dependency declared by one
mod can be met by another with a different name. dzo cannot tell. Put
dependencies before the mods that need them, as you would on the command line.

Reading ``config.bin`` (diagnostics only)
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

The commands below are for looking at a mod's declared dependencies by hand.
Nothing in dzo depends on them: they do not affect the load order and no start
is refused because of them.

Mods ship their config as a rapified (binary) ``config.bin``, usually inside
an LZSS-compressed PBO entry. dzo decodes both itself, so no extra tools are
needed. It looks for ``config.bin`` at the root of each addon PBO (falling back
to a plain ``config.cpp``). It reads only the ``CfgPatches`` classes and their
``requiredAddons``. The diagnostic commands accept a PBO, a bare
``config.bin`` or a ``config.cpp``::

   dzo mod cfgpatches @MyMod/addons/mymod.pbo
   dzo mod deps @MyMod/addons/mymod.pbo --provides DZ_Data,DZ_Scripts --order

Corrupt or truncated files produce an error naming the problem rather than a
guess. The decoder reads the ``CfgPatches`` of about 4,900 PBOs of real workshop
mods. About 10 of them ship a config that it cannot read (obfuscated, or built
from macros). Report a mod whose ``config.bin`` it cannot read.

.. _mods-uploaded-again:

A mod that was uploaded again
-----------------------------

An author sometimes uploads a mod as a new workshop item: the old item is broken, or a copy with a new ID exists.
dzo has no button that replaces one ID with another. Do this:

#. Add the new ID, with **Add mod…** in the Settings tab of every server that has the old mod (:ref:`web-settings`).
   Without the web interface, run ``dzo mod add <new id> --instance <name>``.
#. Move the new mod to the place of the old one, because the load order can matter. Drag the row, or run
   ``dzo instance mods move <name> <new id> --before <old id>``.
#. Switch the old mod off, in the same save, so that the server never starts with both IDs. Do not remove it yet: its
   line stays in the file, commented out, and the way back is one click (:ref:`web-settings`).
#. Restart the server, or let the next restart do it. The new list counts at the next start.

dzo merges the files of the integration once for each ID that is in the list. A server that starts with both IDs
therefore loads the mod twice, and gets its files merged twice.

The integration of a mod is a file of the site repository, and the web interface does not edit it: change it in git, and
push it before the save in the web. A save refuses to run while the checkout of the host has changes that are not in git
(:ref:`web-settings-blocked`).

.. code-block:: yaml

   # integrations/mods/<old id>/integration.yaml
   aliases: [<new id>]

``aliases`` makes the integration of the old ID count for the new one (:ref:`mod-integrations`). Without it, dzo merges
no Central Economy files of the mod into the mission any more.

DayZ deletes the items of a class that the server does not load at the next start. dzo takes the ``mod_update``
snapshot before that start (:doc:`backups`). Whether the items stay depends on the class names in the new upload.

Automatic mod updates
---------------------

``dzo-update-check.timer`` runs at least every hour. For each instance whose
``check_interval`` is due, dzo asks Steam which mods changed. It downloads
them into new generations while the servers keep running. On every run it then
acts on each instance's ``updates.policy``:

``auto``
   dzo starts a restart :ref:`job <jobs>` if the rules below allow it: the ``restart_announce``
   countdown, a snapshot, the switch to the new mod generations and a start.
``notify``
   record and notify only.
``manual``
   record only.

To avoid a restart for every single mod push, updates can be batched:

.. code-block:: yaml

   updates:
     policy: auto                            # default; auto | notify | manual
     check_interval: 1h                      # default; how often dzo asks Steam for this instance
     window: ["06:00-10:00", "14:00-16:00"]   # only restart in these windows
     quiet_hours: ["20:00-23:00"]            # no update restart here, also not after max_delay
     min_restart_interval: 4h                # after the last restart in the restart history
     batch_delay: 20m                        # wait for more updates after the first
     apply_with_scheduled_restart: true      # wait for the next scheduled restart
     max_delay: 12h                          # after this long, ignore every limit but quiet_hours
     restart_minute: 0                       # restart at this minute of the hour, see below
     restart_announce: {minutes: 12, lock: 5, kick: 2, text: "MOD UPDATE! Restart"}   # the countdown, plus ways:

Every key is optional and unset by default except ``policy`` and ``check_interval``. The block can be
set in ``instance.yaml`` or under ``defaults:`` in ``site.yaml``; a key the instance sets replaces the
site's. All keys are explained in :doc:`configuration`.

All pending mod updates of an instance are applied in one restart. Every restart :ref:`job <jobs>` installs them, and
so does ``dzo start``: a scheduled restart, a restart by hand and a server upgrade, with every ``policy`` and at every
time of day. The keys above only say when dzo restarts a server because of an update. A restart by systemd after a
crash does not install them; :ref:`jobs` lists all such starts.

Check by hand:

.. code-block:: sh

   dzo update check            # download new mod versions and show what is pending
   dzo update status           # what is pending and what the engine decided last
   dzo update check --apply    # download and apply according to the policies

Installing mods and server builds
---------------------------------

Everything dzo downloads is stored as an immutable *generation*: a directory
that never changes after it appears. A running server never sees files move
under it. A new version is a new generation, and ``current`` is switched
only after the new one is complete and validated. Re-running a command never
touches an existing generation.

.. code-block:: sh

   dzo product install dayz-stable      # first download of the server build
   dzo mod add 1559212036 --instance deerisle   # install a mod and add it to the instance
   dzo mod update [deerisle]            # download the listed mods and new versions (alias: mod download)
   dzo mod list [deerisle]              # what is installed

Workshop mods are named by Steam's ``time_updated`` (``<time_updated>`` or, after
a forced refresh, ``<time_updated>-r<n>``) and the server build by its Steam
build id. Steam downloads run one at a time. dzo holds a lock, and the Steam
session from ``dzo steam login`` must be valid (``steam.account`` in
``config.yaml`` names the account).

Steam's public Web API, which dzo asks for a mod's version, does not show every
Workshop item: unlisted or restricted ones are missing from it. dzo downloads such a mod with the
Steam account anyway and takes its version from steamcmd's own manifest. Because the version is
only known after the download, ``dzo mod update`` downloads these mods again
on each run. steamcmd only fetches what changed, and an unchanged mod stays at
its generation. If the account cannot download the mod either, the error says
so.

A downloaded mod is checked before it becomes a generation: ``meta.cpp`` must be
there and every PBO under ``addons/`` must parse. If a mod fails the check, the
other mods of the same run are still installed, and the command exits with an
error. Installing does not restart anything; running servers keep the
generation they were started with.

**Local servermods** (``{local: <name>, server: true}``) are imported the same
way. The sources are ``localmods/<name>/`` in the site repository, a host
directory, or a release archive (``local_mods`` in ``site.yaml``, see
:doc:`resolved-instance`).
The generation is named after a sha256 over the mod's files, so unchanged
content is never imported twice. Only regular files are accepted: a symlink is
an error, and archives with absolute paths, ``..``, links or device files are
rejected. An archive is checked against its sha256 before it is unpacked. The
mod root is the directory holding ``addons/`` (directly, or in a single
``@<name>`` directory); a ``keys/`` directory is ignored. Every PBO of a local
mod must carry a ``prefix`` header. A PBO without one loads without an error,
but none of its scripts run.

Broken or corrupted mod downloads
---------------------------------

There is no rollback to an older mod version. If a correctly downloaded mod is
broken, the mod needs a fix, or you remove it from the instance.

What dzo does offer is a **forced re-download**. Use it when a download is
incomplete or damaged, or when Steam's own cache serves a bad copy:

.. code-block:: sh

   dzo mod refresh <id> [<id>…] [--instance deerisle] --force
   dzo mod refresh --all --instance deerisle --force

It deletes steamcmd's cached state for the mod, and downloads it again even if
Steam reports no change. It checks the result (``meta.cpp`` present, every PBO
readable) and stores it as a new generation. Servers switch to it at their next
restart :ref:`job <jobs>`. You must pass ``--force`` to make it clear that this
downloads regardless of Steam's version. The web interface has no such action.

Server upgrades (manual only)
-----------------------------

dzo **never downloads or applies a server build on its own**, and it does not ask
Steam whether a new build is out: watch Bohemia's announcements for that. A new
DayZ version often needs a wipe, mod updates or config changes, so you decide
when and how each server moves.

When a new build is out:

#. Download the build. Running servers are not affected, and neither is any
   restart: an instance stays on the build it was deployed with (it is pinned in
   ``runtime/build``) until you upgrade it:

   .. code-block:: sh

      dzo product update dayz-stable

#. Prepare what the new version needs: mod updates, new mods, config changes in
   the site repository, and whether to wipe.

#. Look at the result before switching:

   .. code-block:: sh

      dzo instance upgrade deerisle --build <buildid> --dry-run

   This shows the render plan for the new build.

#. Switch the instance:

   .. code-block:: sh

      dzo instance upgrade deerisle --build <buildid> [--wipe]

   The instance is announced (``--now`` skips the countdown), stopped,
   snapshotted, and optionally wiped (after a ``destructive`` snapshot and a
   confirmation, ``--yes`` answers it). It is then pinned to the new build,
   rendered and started. If the unit cannot be switched, the
   instance stays on its old build. Upgrade each instance when it is ready;
   nothing forces all servers of a product to move at once. Until then,
   ``dzo update status`` lists ``build`` as pending for an instance that runs
   an older build than the newest installed one.

   The upgrade is a :ref:`job <jobs>`, like a restart. The command prints its log, and Ctrl-C ends only the
   printing. ``dzo restart <name> --cancel`` ends the countdown, and the instance stays on its old build. The
   upgrade also installs the mod updates that wait. It starts a server that is down too, and it ends the
   :ref:`maintenance <maintenance>`.

``dzo product update <product> --force`` validates and re-copies the current
build, the server-side equivalent of ``dzo mod refresh``.

Steam login
-----------

Downloads use the session created by ``dzo steam login``. The password is not
stored by default. When Steam ends the session:

* downloads pause (nothing fails), and running servers are not affected;
* Discord, ``/metrics`` (``dzo_steam_auth_required 1``, ``dzo_steam_session_valid 0``) and
  the host check ``dzo check remote`` report it (see :ref:`icinga`);
* after ``dzo steam login`` on the host, the next hourly check resumes the
  paused downloads.

dzo never retries a failed password or code automatically, so it cannot lock
the account. The update check also tests the session when no mod has an update,
so an expired login is noticed before an update needs it. It does this when the
``check_interval`` of a server is due and a server that is due has a workshop mod.
It also tests the session when the lookup of the mod versions fails. If another
steamcmd job runs, for example a long ``dzo product update``, the check does not
wait to test the session: that job tests it at its start.

Every command that runs steamcmd records the result of its login: the update
check, ``dzo product install``, ``dzo product update``, ``dzo mod add``,
``dzo mod update`` and ``dzo mod refresh``. If Steam refuses the session in one
of them, the update check pauses too. If the login works in one of them, the
pause ends. ``dzo steam status`` shows since when a login is required and why.
The reason ``login_prompt`` means that steamcmd asked for the password: it has no
valid session. Steam can also refuse the session in the download itself, after a
first login that worked: dzo records this too. A rate limit does not ask for a new login. If steamcmd fails to log
in for a download and dzo does not know the reason, the update check pauses to be
safe.

The update engine
-----------------

``dzo-update-check.timer`` runs ``dzo update check --apply`` at least every hour. For every
instance whose ``check_interval`` is due it refreshes the mods. On every run it then
compares what each server runs with the cache. A difference is a pending update. dzo records
what the server runs at every start.

* ``auto``: the check only decides. If the rules allow it, it starts a restart :ref:`job <jobs>` and goes
  on to the next server, so several servers can count down at once. The job does the countdown, lock, kick,
  stop, snapshot, new unit and start, and sends the notifications. The check reports ``launched``.
* ``notify``: the admins are told once per set of pending updates.
* ``manual``: the update is only recorded (``dzo update status``).

The check starts an update restart for a server with ``policy: auto`` only if all of this is true:

* The server is not in :ref:`maintenance <maintenance>`. Downloads still run for it.
* The server has no hold. A cancelled countdown, or an update restart that failed, holds the server. A restart job
  that is done ends the hold: the next scheduled restart, or ``dzo restart <name>``. A start job of a server that was
  stopped ends it too. ``dzo start`` of a server that runs does nothing, so it does not end the hold. A crash, a reboot
  of the host, the start after a reboot, a stop and ``max_delay`` do not end it. A countdown that a shutdown of the host cancelled does not count. A server
  without a schedule waits until someone restarts it.
* Now, and the end of the countdown, are outside ``quiet_hours``.
* The update is older than ``max_delay``, or all of this is true: now is inside ``window``,
  ``min_restart_interval`` has passed since the last restart in the history, ``batch_delay`` has passed,
  ``restart_minute`` fits, and no scheduled restart comes (``apply_with_scheduled_restart``).
* No job runs for the server. If one runs, the check reports ``waiting``. This is not an error.

``dzo update status`` shows why the updates of a server wait. If dzo cannot start the job, the check reports
the server as ``failed``, exits with an error and tries again on the next run. There is no job that could send
an alert, so the check sends the Discord alert that a job failed. It sends it once, and again only if the
error changes.

A running instance keeps the generations of its unit until it is restarted, so
``dzo units sync`` never installs an update under players; ``--deploy <name>``
writes the new generations at once. The mod list is no update: when you change
it, ``dzo units sync`` writes the unit with the new list, and every mod that the
server runs keeps its generation. A new mod gets the generation that is current.
So a start after a crash loads the same mods that the unit names. The update
stays pending until the server starts with it. The restart that brings it takes
the snapshot and runs the update hooks. A new server build is only reported,
never applied automatically. While Steam wants a login nothing is downloaded or
restarted.

DayZ deletes the items of a mod that is gone from the mod list at the next start. So a restart or
a start takes the ``mod_update`` snapshot when the mod list is not the one that the server ran,
also when no mod update waits. No update hook runs for that change. The policy
``backup.before`` decides about the snapshot, as for every other reason. If the snapshot fails,
dzo prints a warning, sends an alert and writes a note into the restart history, and the server
starts with the new list anyway. The person asked for the change, and a full disk at night must
not keep the server down (:doc:`backups`).

A mod can be in the mod list of a server before it is downloaded, for example after you edited
``instance.yaml`` by hand. Then ``dzo units sync`` and **Apply** in the web interface keep the unit that the
server has. ``dzo units sync`` prints the warning ``instance <name> keeps the unit it has, a restart is not
possible yet``. The web interface does not show this warning; it is in ``last.output`` of the API
(:ref:`config-routes`). The server continues to run. After a crash or a reboot of the host, systemd starts it
with the old mod list. This start leaves out the files of the ``integration.yaml`` of the mod that is not
downloaded. If you removed a mod from the list at the same time, the server still loads that mod and accepts
its key, but the files of its ``integration.yaml`` are not in the mission any more. ``dzo restart`` refuses to
restart the server. Run ``dzo mod update <name>``, then ``dzo restart <name>``. A server also keeps its unit
when the build of its product is not installed, for example after you changed ``product``. Then run ``dzo
product install <product>`` before the restart. A new server, which has no unit yet, gets none before
everything is installed (``instance <name> is not deployed``).

If a ``pre_update`` hook or the snapshot fails, the server starts again without the
update. When ``dzo instance apply`` has already written the update to the unit, dzo
writes the generations that the server ran to the unit again. Changes of the mod list
that you applied stay: an added mod is loaded, and a removed mod is not loaded. The
server stays down only if a start would still install the update, for example because
an old generation is not installed any more or systemd does not read the unit. The
error names the reason. Correct the problem, then run ``dzo restart <name>``.

Only one dzo process at a time writes the units. ``dzo units sync``, ``dzo instance apply``
and a restart wait for each other for 30 seconds at most. After that, the command stops
with an error that names the lock file ``units.lock`` in ``paths.db``, and it writes no
unit. Run it again when the other process has ended. If systemd did not read a new unit,
the command exits with an error, and the next ``dzo units sync`` tells systemd to read it again.

``dzo restart <name>`` does the same cycle by hand; ``--cancel`` ends a running
countdown, also that of an update, and unlocks the server. The updates then still wait, and the check does
not restart the server for them (see above). ``dzo update gc`` removes generations nobody
uses any more. It keeps what a server runs, also after ``dzo instance apply`` wrote a
newer generation to the unit. It also keeps the build that an instance is pinned to.
While an instance does not resolve, or dzo cannot read its record of the generations
in ``runtime/``, it removes nothing.

Mods and the experimental server
--------------------------------

There are no experimental workshop mods. Both products use the stable workshop
(``workshop_app_id: 221100``). An experimental instance therefore installs its mods from
the same workshop items as a stable one and shares their cache generations.

Running DayZ Expansion on 1.30
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

DayZ 1.30 is the stable release. On a stable 1.30 server, Expansion runs with the normal
workshop items: dzo's live tests (``make test-client`` with ``--expansion``) load CF, Dabs
Framework, Expansion Licensed and the Expansion Bundle. While 1.30 was experimental, the authors
of Expansion gave two requirements:

* Use **CF-Test** instead of CF, and **COT-Test** instead of COT if you use COT. These are
  separate workshop items: put their ids in the ``mods`` list of the experimental instance in
  place of the stable ones. A stable instance keeps the normal CF and COT.
* The **profiles folder must be inside the server executable's folder.** The 1.30
  experimental builds had a ``FindFile`` bug: it ignored ``$profile:`` and searched the server
  folder instead. A mod did not find its files when the profiles folder was somewhere else. A
  symlink or a bind mount into the server folder was fine. DayZ 1.30 Update 2 fixed the bug (`patch notes
  <https://dayz.com/article/game-update/dayz-badlands-out-now/dayz-steam-patch-notes>`_).

dzo keeps the profiles folder inside the server folder for every instance, because that is the
default and expected place for it. Everything
a mod resolves through a placeholder lies below the server folder (``/dayz`` in the container).
The instance's ``profiles/`` is mounted at ``/dayz/profiles`` (``$profile:``), the live mission at
``/dayz/mpmissions`` (``$mission:``) and the persistence at ``/dayz/storage`` (``$storage:``). The server
starts with ``-profiles=/dayz/profiles``, ``-config=/dayz/profiles/serverDZ.cfg``,
``-BEpath=/dayz/profiles/battleye`` and ``-storage=/dayz/storage``. The engine reduces an absolute
``-profiles=`` to its last component and looks it up in the server folder, which is where the mount is.
No configuration is needed. Check it on a running instance:

.. code-block:: sh

   dzo exec <name> ls -d /dayz/profiles
   dzo exec <name> sh -c 'tr "\0" " " < /proc/1/cmdline'

