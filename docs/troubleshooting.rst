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
``dzo instance ack-failure <name>``. ``dzo start`` does not remove this mark.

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
#. ``dzo start <name>``. It also sets the start counter of ``restart_limit`` back to zero. Only for
   ``dzo instance start`` run ``dzo instance ack-failure <name>`` first.

The next scheduled restart starts the server too. If it must stay down until you know the cause, run
``dzo stop <name>``.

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
mod. Servers switch to the new generation at their next restart :ref:`job <jobs>`.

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

"Job failed: the job died in the phase ..."
-------------------------------------------

**Symptom:** Discord reports a failed job with this text, or ``dzo restart`` says that the job died.

The host was rebooted, or the process of the restart job ended, before the job was done. ``dzo watchdog`` looks
after the server within a minute (:ref:`watchdog`).

#. Look at the state of the server: ``dzo status <name>``.
#. "the server runs": look at the phase in the text. If the job died in ``checking``, ``announcing``, ``locked`` or
   ``kicked``, the restart did not take place. Run ``dzo restart <name>`` again. If it died in ``starting``, the server
   was probably restarted already. In the phases ``stopping`` and ``deploying`` it is not certain.
   ``systemctl --user status dzo-<name>`` shows since when the server runs. If it runs since a time before the restart,
   run ``dzo restart <name>`` again.
#. There is no alert yet, and the server is still starting: wait. The watchdog looks after the job when the server
   answers. Do not start another restart before that.
#. "it was started again and goes on": wait for the end of the job. Its log is ``<paths.db>/jobs/<name>.log``.
#. "the server stays down": the job died two times, and dzo could not put the unit of the server back. Correct the reason
   that the alert gives, then run ``dzo start <name>``.
#. "the server is started without it": the job died two times. Mod updates can still wait. Look at the log of the job and
   at ``journalctl --user -u dzo-job@<name>``, correct the cause, then run ``dzo restart <name>``.

If nothing occurs, look at the watchdog: ``systemctl --user status dzo-watchdog.timer`` and
``journalctl --user -u dzo-watchdog``. If the timer does not exist, run ``dzo units sync``. The watchdog cannot work
while ``config.yaml`` does not load.

"the site has an error that is not about this server"
------------------------------------------------------

**Symptom:** a restart, stop or start of a server fails with this text, but the configuration of that server is correct.

A job loads the whole site. The error is in ``config.yaml``, in ``site.yaml``, in a shared integration, or in the
``instance.yaml`` of another server that does not load. The API shows the error of a job also to people who may only see one server. For this
reason the text does not name the file or the other server.

If the text is ``the host has an error``, for example ``no space left on device`` or ``permission denied``, the files of
the site are correct. Correct the disk or the permissions. The log names the path.

#. Look at the log of the job on the host: ``<paths.db>/jobs/<name>.log``. It has the full error. If the text
   names the log of ``dzo-watchdog``, use ``journalctl --user -u dzo-watchdog``. If there was no job, because the web or
   the API could not start it, use ``journalctl --user -u dzo-serve``. For a scheduled restart, use
   ``journalctl --user -u dzo-restart-<name>``.
#. Correct the file, and check the site with ``dzo site validate``.
#. Run the command again.

The mods or the times cannot be changed in the web interface
------------------------------------------------------------

**Symptom:** the **Settings** page of a server or of the site defaults shows the list and the times, but no controls,
and a box above the list says why.

:ref:`web-settings-blocked` has a row for each reason, with what it means and what to do. The commands below show the
state on the host, as the service user (``sudo -iu dayz``):

.. code-block:: sh

   dzo site status                        # changed files, and the place of the checkout on the branch
   git -C <paths.site> log --oneline -5   # the last commits of the checkout
   git -C <paths.site> fetch origin
   git -C <paths.site> log --oneline -5 origin/<branch>   # the last commits of the branch

**The site on the host and the repository went separate ways.**
The checkout and the branch have commits that the other one does not have. dzo does not merge them, git does:

.. code-block:: sh

   git -C <paths.site> fetch origin
   git -C <paths.site> rebase origin/<branch>
   git -C <paths.site> push origin HEAD:<branch>

A rebase writes the commits of the checkout again, so git needs a name and an address for them. If the service user has
none, set them in the checkout once: ``git -C <paths.site> config user.name <name>`` and ``git -C <paths.site> config
user.email <address>``. Without them the rebase stops.

If the rebase stops on a conflict, git names the files. Open them, keep the lines that must stay, and go on:

.. code-block:: sh

   git -C <paths.site> add <file>
   git -C <paths.site> rebase --continue

Then push the rebased branch, as above. ``git -C <paths.site> rebase --abort`` puts the checkout back as it was before
the rebase. Run ``dzo site validate`` afterwards, and load the **Settings** page again.

dzo gives the key of ``site.deploy_key_path`` to its own git commands. A ``git fetch`` or ``git push`` by hand uses the
ssh keys of the service user instead. If that user has none for the remote, put
``GIT_SSH_COMMAND="ssh -i <deploy key>"`` in front of these two commands.

.. _save-failed:

A save from the web interface failed
------------------------------------

**Symptom:** the **Settings** page says ``The save failed. Nothing was changed.``, with the reason below it.

The save stopped before it pushed, so the repository and the servers are as they were. The changes of the page are
still there until you load the page again: **Open these changes again** on the settings page of that server brings
them back after a reload. What the error names:

``dzo steam login`` missing, or a Steam login that expired
   Steam has no valid session, so no mod can be downloaded. Log in again on the host, as the service user, with
   ``dzo steam login`` and confirm Steam Guard (see :doc:`installation`). Running servers are not affected. Wait if Steam
   reports a rate limit: ``dzo steam status`` shows the last failure.

``the history of the repository was rewritten``
   Somebody force-pushed the branch, so the commit that the page was made from is gone. Load the page again: the list
   of the repository is then on the page, and the changes are made again on it.

a push that git refused, for example ``non-fast-forward``, ``authentication failed`` or ``permission denied``
   The host cannot push to ``site.remote``. Check the deploy key or the token of the host and the address of the
   remote. ``git -C <paths.site> push --dry-run`` as the service user shows the answer of the git server, and
   changes nothing. As soon as the remote takes a push, a save goes through. A save that failed on this is not retried by itself.

``the repository changes too fast``
   Somebody else pushed during each of the three tries of the save. Wait until their work is done. Then use
   **Open these changes again** and save once more (see :ref:`web-settings-save-after`).

a check that failed, for example ``the render of alpha failed``
   The site did not pass the check of a save, which is the check of a restart (see :doc:`configuration`). The error
   names the server and the file. Fix it in the site repository, commit and push, then load the **Settings** page
   again: it shows the commits that the servers do not have yet, with **Fetch and apply** (see
   :ref:`web-settings-behind`).

**Symptom:** the page says ``Saved as 1a2b3c4 in the repository, but the servers do not have it yet``, or
``Saved as 1a2b3c4, but it could not be applied on the servers``.

The commit is pushed, so nothing of the save is lost. In the first case the checkout under ``paths.site`` did not take
it. In the second case the checkout has it, but dzo could not write the units of the servers. The reason is below the
text, and it stands in the record of the save, ``<paths.db>/save/record.json``, and in
``journalctl --user -u dzo-apply@save``. Nothing
was rolled back: the branch has the commit. In the first case use **Fetch and apply** on the settings page. In the
second case use **Apply** on the dashboard, or ``dzo units sync`` on the host.

A save does not end
-------------------

**Symptom:** the **Settings** page shows a save with its phase, and the phase does not change.

A save waits for one of these:

* **another Steam job.** The lock of steamcmd belongs to one process at a time, and a download of the update check, of
  ``dzo mod add`` or of ``dzo product update`` can hold it for a long time. The page says ``Waiting for another Steam
  download, then 2 of 3: NAME`` (:ref:`web-settings-save-what`).
* **a big download.** A mod of several GB takes its time.
* **a git server that answers slowly.** The fetch of the branch has no limit of its own, and a push gets 60 seconds.
* **the lock of the site checkout.** It is free within 30 seconds, or the save fails and names the lock, ``site.lock``.

Look at the state of the save, as the service user (``sudo -iu dayz``):

.. code-block:: sh

   systemctl --user status dzo-apply@save
   journalctl --user -u dzo-apply@save

The record below ``<paths.db>`` names the phase and how far the downloads are (:doc:`operations`).

**Cancel** on the page ends a save until it begins to push, also while it waits for Steam. After that the change is in
git and the save goes on (:ref:`web-settings-save-what`).

``systemctl --user stop dzo-apply@save`` ends the service at once. The save then counts as failed, with the error
``the save was stopped``. A save that had pushed already keeps its commit in git, so nothing of it is lost: the page
says so, and :ref:`save-failed` has the way on.

systemd stops a save after 4 hours. ``dzo serve`` then asks the branch whether the commit of that save is there, as for
every save that was killed (:doc:`operations`).

Players cannot join after a cancelled or interrupted restart
------------------------------------------------------------

**Symptom:** the server runs, but nobody can log in. An alert says ``the server may still be locked``.

The countdown locked the server, and dzo could not unlock it because RCon did not answer. Unlock it by hand:
``dzo rcon exec --instance <name> '#unlock'``. A restart of the server unlocks it too.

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
