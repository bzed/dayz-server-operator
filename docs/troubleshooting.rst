.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Troubleshooting
===============

Short runbooks for the situations that come up most. Each one starts with the
symptom you see.

A server does not start: "render failed"
-----------------------------------------

**Symptom:** ``dzo start`` fails, Discord reports a failed render, the live
mission is unchanged.

#. Show the problem: ``dzo instance render <name> --dry-run``. It names the file and the
   error (invalid XML, a missing referenced file).
#. Fix it in the site repository, commit, then ``dzo site pull``.
#. ``dzo start <name>``.

If the instance is marked ``failed-render`` after a crash restart, starting is
blocked until its inputs change. After fixing the cause, or to retry as is:
``dzo instance ack-failure <name>``.

A server is in a crash loop
---------------------------

**Symptom:** Discord reports a crash loop, the unit is ``failed``, Icinga is
critical.

#. ``dzo logs <name>`` and the crash summary in the journal: look at the
   ``script*.log`` and ``*.RPT`` tails.
#. Typical causes: a broken mod update, a script error in a mod, a mod that
   needs a newer server build.
#. A damaged download: ``dzo mod refresh <id> --instance <name> --force``.
#. A broken mod: remove it (``dzo mod remove <id> --instance <name>``) until it
   is fixed, or restore a snapshot from before the update if the world data was
   affected (:doc:`backups`).
#. ``dzo instance ack-failure <name>``, then ``dzo start <name>``.

"Steam login required"
----------------------

**Symptom:** downloads fail with "run `dzo steam login`", ``dzo_steam_auth_required``
is 1 and ``dzo_steam_session_valid`` is 0.

Running servers are not affected. Log in again on the host with
``dzo steam login`` and confirm Steam Guard. The next update check
(``dzo-update-check.timer``) downloads what is missing; run ``dzo mod update``
to do it now. If Steam reports a rate limit (``dzo steam status`` shows the last
failure), wait before you try again. A rate limit needs no new login.

A mod download is broken or Steam keeps serving a bad copy
----------------------------------------------------------

.. code-block:: sh

   dzo mod refresh <id> [--instance <name>] --force

It wipes steamcmd's state for the mod and downloads it again as a new
generation, also when Steam reports no new version. ``--all`` does that for every
mod. Servers switch to the new generation at their next restart.

A new DayZ version is out
-------------------------

Servers keep running on the old build and players with the new client cannot
join. Follow the upgrade steps in :doc:`mods-and-updates`: download the build,
prepare mods and config, ``dzo instance upgrade <name> --build <id> --dry-run``,
then upgrade.

"Drift detected"
----------------

**Symptom:** Discord reports that managed mission files changed.

Something other than dzo changed a file that dzo manages, and dzo overwrote it
with its version after saving a copy in ``filehistory/``.

* If the change was a mistake, nothing to do.
* If a mod writes this file on purpose, add it to ``mission.unmanaged`` in
  ``instance.yaml``.
* If you want to keep a manual change, move it into an overlay. Recover the
  changed file with ``dzo mission rollback <name>``.

Snapshots fill the disk
-----------------------

``dzo backup list`` shows sizes and expiry. Tighten ``backup.keep`` or
``max_age``, set ``min_free_bytes``, and run ``dzo backup prune --dry-run``, then
without ``--dry-run``. Pinned snapshots are never pruned automatically.

Locked out of the web interface
-------------------------------

On the host, as the service user:

.. code-block:: sh

   dzo user list
   dzo user enable <name>          # a disabled person can log in again
   dzo user password <name>        # a new password (asks twice, no echo)
   dzo user reset <name>           # removes password, TOTP, passkeys, recovery codes and sessions

After ``dzo user reset`` the person signs in through Steam (or with a new
``dzo user password``) and sets up a second factor again. Failed logins
only slow down the next try (after five failures the wait doubles, up to 15
minutes); there is no lockout to lift. See :ref:`web-login`.
