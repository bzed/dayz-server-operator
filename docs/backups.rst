.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Backups and restores
====================

Every instance lives in its own btrfs subvolume. A backup is a read-only btrfs
snapshot of that subvolume: it takes milliseconds and costs almost no space
until files change. A snapshot of a running server is crash-consistent, like a
power cut. Before a change, dzo takes the snapshot with the server stopped.

dzo creates the instance directory as a subvolume on its first
``dzo instance render``, as the unprivileged service user, and everything below
works without root. ``paths.instances`` and ``paths.snapshots`` must be on the
same btrfs filesystem. On any other filesystem an instance runs, but
``dzo backup`` refuses it and says why. ``dzo setup`` reports whether the
filesystem is mounted with ``user_subvol_rm_allowed``, which makes deleting
snapshots instant. Without it dzo clears the read-only flag and removes the
tree file by file. That is slower, but needs no privileges.

Snapshots live in ``<paths.snapshots>/<instance>/<time>-<reason>``, and
``index.json`` next to them records each one (reason, time, state, pinned). dzo
only ever acts on snapshots in that index.

When snapshots are taken
------------------------

.. list-table::
   :header-rows: 1

   * - Reason
     - When
     - Default
   * - ``update``
     - before ``dzo instance upgrade`` switches to a new server build
     - on
   * - ``mod_update``
     - before a restart or a start that deploys new mod versions, including automatic
       updates, and before one whose mod list is not the one that the server ran
     - on
   * - ``mission_update``
     - before a new pristine mission is applied
     - on
   * - ``config_change``
     - accepted in ``backup.before``, but dzo takes no snapshot of this reason yet
     - on
   * - ``render``
     - before every render, so before every start, including crash restarts
     - off
   * - ``scheduled``
     - periodically while running (``backup.schedule``)
     - off
   * - ``manual``
     - ``dzo backup create <name>``
     - –
   * - ``destructive``
     - before ``dzo mission reinit``, ``dzo wipe`` (unless ``--no-snapshot``) and
       ``dzo instance upgrade`` with a wipe
     - always
   * - ``pre_restore``
     - before ``dzo restore``
     - always
   * - ``replaced``
     - the data a full restore moved aside
     - always

If a snapshot fails, dzo does not apply the change, the server starts
unchanged, and it alerts you. One case is different: the snapshot for a mod list
that is not the one that the server ran. There dzo starts the server with the new
list, and it alerts you and notes the failure in the restart history. An instance
that is not a btrfs subvolume gets no
snapshot before a render, a server upgrade or a mod update: dzo prints a warning
and goes on. ``dzo mission reinit`` and a wipe refuse to run without a snapshot.

Retention
---------

The backup policy is the ``backup:`` block in the site repository. Put it in
``instances/<name>/instance.yaml`` for one instance. Or put it under
``defaults:`` in ``site.yaml`` for every instance that does not set its own
(see :doc:`configuration`). A key the instance leaves unset is taken from the
defaults, so the instance only needs the values that differ. This applies to
``keep_by_reason`` as a whole, not per reason. Keys set in neither place get the
built-in values.

Commit the change. Then run ``dzo site pull`` on the host.
``dzo site validate`` checks the file. Then run ``dzo instance apply <name>``,
``dzo units sync``, or **Apply** in the web interface (:ref:`web-config-notice`), so the
``backup.schedule`` timers take effect.

.. code-block:: yaml

   # instances/<name>/instance.yaml
   backup:
     before: [update, mod_update, mission_update, config_change]   # default; also: render; [] = none
     schedule: []              # default: none; times of day, like restarts.schedule
     keep: 20                  # default
     keep_by_reason: {mod_update: 8, update: 10, scheduled: 12}    # default: no per-reason limit
     max_age: 30d              # default: no age limit
     min_keep: 3               # default; never fewer, regardless of age
     min_free_bytes: 50GiB     # default: none; prune the oldest first to keep this free

``schedule`` takes the same entries as ``restarts.schedule``. Use ``HH:MM``,
or ``Mon,Thu HH:MM`` for some weekdays only, and ``*:MM`` for every hour at
that minute (``hourly`` is short for ``*:00``). Each entry becomes a time of the
``dzo-backup-<name>.timer`` that ``dzo instance apply`` writes. For example, a
snapshot every six hours and an extra one on Saturday evening:

.. code-block:: yaml

   backup:
     schedule: ["00:00", "06:00", "12:00", "18:00", "Sat 22:30"]
     keep_by_reason: {scheduled: 12}   # keep the last 12 of these

or one every hour, with the last 24 kept:

.. code-block:: yaml

   backup:
     schedule: [hourly]                # the same as ["*:00"]
     keep_by_reason: {scheduled: 24}

The same block as a default for all instances:

.. code-block:: yaml

   # site.yaml
   defaults:
     backup:
       keep: 20
       max_age: 30d

Old snapshots are pruned after each successful snapshot, by the daily
``dzo-backup-prune.timer``, and on demand:

.. code-block:: sh

   dzo backup prune [<instance>] --dry-run
   dzo backup pin <instance> <id>     # never pruned automatically
   dzo backup unpin <instance> <id>

dzo only deletes snapshots it has recorded. Unknown directories in the snapshot
folder are reported, not deleted, unless you pass ``--delete-orphans`` (or
``--adopt-orphans`` to enter them into the index). ``keep`` is the total per
instance, pinned snapshots included; the newest snapshot and ``min_keep``
snapshots are never removed, whatever the other limits say. dzo protects a
snapshot for the duration of a restore from it.

Listing and comparing
---------------------

.. code-block:: sh

   dzo backup create <instance> [--reason manual]
   dzo backup list [<instance>]
   dzo backup diff <instance> <id> [<id2>|live]

Snapshots are plain read-only directories, so you can also browse them directly.
The web interface has no page for backups yet.

Restoring
---------

Full restore:

.. code-block:: sh

   dzo restore deerisle <id>      # stops the instance if it runs, starts it again afterwards

dzo stops the instance and takes a safety snapshot. It moves the current data
aside and keeps it as a snapshot. Then it makes the backup the live instance
and starts the server. dzo refuses a restore while a :ref:`job <jobs>` of the server runs. The start after a restore
does not install the mod updates that wait.

Restore only part of an instance, for example the world or one mod's data (the
world is below ``storage/<map>``):

.. code-block:: sh

   dzo restore deerisle <id> --path storage/empty.deerisle/storage_1

A restore takes a ``pre_restore`` snapshot first, so restoring the wrong snapshot
can be undone. The data it replaces is kept as a snapshot of reason
``replaced``. If the restore fails, the instance is left as it was.

The database
------------

Bans, the player history, web users and the audit index live in
``<paths.db>/dzo.sqlite``, which is not part of an instance snapshot. ``dzo
serve`` therefore writes a consistent copy of it to
``<paths.db>/backup/dzo-<UTC time>.sqlite``. The interval is
``serve.db_backup_hours`` (default 24, ``0`` turns it off), and dzo keeps the
newest ``serve.db_backup_keep`` (default 7), see :doc:`configuration`. The
copy is made while the server runs. Back up ``<paths.db>/backup`` with the
rest of ``paths.db``. Each copy is created ``0600``, and the directory is set
to ``0750`` on every copy, also when it existed before. Only files named
exactly ``dzo-<UTC time>.sqlite`` (for example
``dzo-20261101T120000Z.sqlite``) count as copies. A file you saved there by
hand, such as ``dzo-before-upgrade.sqlite``, is never offered as the newest
copy and never deleted by the rotation.

``post_backup`` hooks get the newest copy in their stdin JSON as
``extra.db_backup`` (the key is absent when there is no copy yet), next to
``extra.snapshot``. A hook that ships snapshots offsite can ship the database
too.

To restore: stop ``dzo serve``, copy the chosen backup over
``<paths.db>/dzo.sqlite``, delete ``<paths.db>/dzo.sqlite-wal`` and
``<paths.db>/dzo.sqlite-shm`` if they exist, and start ``dzo serve`` again.
Entries written after the copy was made are lost.

Offsite copies
--------------

Snapshots stay on the same filesystem, so they do not protect against disk
loss. Add a ``post_backup`` hook that copies new snapshots elsewhere, for
example with restic or borg. dzo ships no example hooks; the hook gets the
snapshot in its stdin JSON as ``extra.snapshot``.
