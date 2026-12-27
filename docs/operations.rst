.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Running servers
===============

Start, stop, status
-------------------

.. code-block:: sh

   dzo start deerisle
   dzo stop deerisle            # stops and stays stopped
   dzo status [deerisle]        # build, mods, running, uptime, players, pending updates
   dzo logs deerisle -f         # server console from journald

``dzo start`` installs the mod updates that wait, with their snapshot and hooks, and starts the
server. It returns when the server answers Steam queries, not just when the
container runs. ``dzo start``, ``dzo stop`` and ``dzo restart`` each run as a :ref:`job <jobs>`.
Under the hood these are plain systemd user units
(``dzo-deerisle.service``), so ``systemctl --user`` and ``journalctl --user``
work too.

With ``podman.mode: remote`` (the :doc:`container appliance <container>`), the
unit is not a quadlet. It is a plain unit of the same name: ``Type=notify``.
Its ``ExecStart`` is ``dzo instance supervise <name>``, and the container's
``podman run`` arguments follow after ``--``. The supervisor starts the
container through the podman of ``CONTAINER_HOST``, reports the unit ready when
the container is healthy and stops the container on ``SIGTERM``. ``dzo logs``,
``dzo status``, the timers and every other command are the same. The arguments
belong to the unit, so a pending update stays pending through a crash restart.
A running server switches to a new unit at its next restart - also when
``podman.mode`` changes.

A server that is still booting counts as running. The commands that need a stopped server refuse it, and a
restart stops it first. If systemd does not say whether a server runs, these commands fail and change
nothing. Correct the problem with systemd, then run the command again.

.. _jobs:

Jobs
----

``dzo restart``, ``dzo stop``, ``dzo start`` and ``dzo instance upgrade`` each run as a job: a systemd user service of
its own, ``dzo-job@<name>.service``. A restart by the timer, a restart for a mod update and the restarts, stops and
starts of the web interface and the API are jobs too. ``dzo instance start | stop | restart`` are not jobs, but they
also refuse to work while a job of the server runs. ``start`` and ``restart`` end the :ref:`maintenance <maintenance>`. A job does not need your session, ``dzo serve`` or ``dzo web``.

.. code-block:: text

   $ dzo restart deerisle
   ...                                  # the log of the job
   deerisle: the restart is done

**Following.** The command prints the log of the job until the job ends. It exits with an error if the job
fails, or if a stop replaces the job. If you press Ctrl-C, or if your SSH session ends, only the printing
ends and the job goes on. After Ctrl-C, dzo prints the command that ends the job, and the exit code is 130. The log
of the last job is ``<paths.db>/jobs/<name>.log``. If a job ends before it begins its work, look at
``journalctl --user -u dzo-job@<name>``.

**A job needs its record.** dzo writes the state of the job to ``<paths.db>/jobs/<name>.json``. If dzo cannot write the
first one, for example because the disk is full, the job ends at once and does nothing to the server. The command and
the API say that the job ended before it began. ``dzo stop`` then stops the server without a job, see
:ref:`maintenance <maintenance>`. To start a server, make free space first, then run ``dzo start <name>``. If the disk gets
full later, the job goes on to its end.

After a reboot of the host with a full disk, no server starts, also not with ``dzo instance start``: the render before
the start cannot open the database with the bans. The servers become ``failed``. Make free space. The watchdog then goes
on with a restart that the reboot interrupted after the stop of the server, and it starts the servers whose maintenance
ended with the reboot. Any other server stays ``failed`` until you run ``dzo start <name>`` or until its next scheduled
restart.

**One job for each server.** While a job runs, dzo refuses a second restart or start of that server. The error
says what runs and who started it. A scheduled restart does not wait: dzo skips it. ``dzo instance start | stop |
restart | remove``, ``dzo restore``, ``dzo wipe``, ``dzo mission reinit`` and ``dzo rcon rotate --restart`` also refuse
while a job runs.

**A stop is always possible.** ``dzo stop`` replaces a restart or a start that runs. During the countdown of
a restart, the times of the stop apply from then on. Later, the job ends and does not start the
server. If RCon does not answer, it can take up to 45 seconds until the stop takes over. The command says
that it waits. If you press Ctrl-C during this time, dzo withdraws the stop, and the other job goes on.

**Cancel.** ``dzo restart <name> --cancel`` and ``dzo stop <name> --cancel`` do the same: they end the countdown
of the server, however it was started. dzo tells the players, unlocks the server and keeps it running. The command
waits until this is done. If there is no countdown, the command says so and exits with an error. You
can cancel until dzo stops the server. This includes the time after the kick. When dzo stops the server, it is too
late to cancel. If you press Ctrl-C after dzo sent the
cancel, the cancel still applies. If dzo cannot unlock the server, the
command prints a warning with the RCon command that does it, and Discord gets an alert.

After a cancelled countdown, the update check starts no restart for that server until another restart of the server is
done. The same is true after an update restart that failed. The next scheduled restart does it, or run
``dzo restart <name>``. ``dzo start`` of a server that runs does not do it, and the start after a reboot does not do it
either. See :doc:`mods-and-updates`.

**After a crash of the job,** systemd starts it again. The job goes on with the time that is left, and does not take
a finished snapshot again.

**Alerts.** Discord gets an alert if a job fails. It also gets one if a cancelled job cannot unlock the server (but not if
the host shuts down, because the server and its lock end too), and if
a stop cannot write the :ref:`maintenance <maintenance>` mark: then the next scheduled restart starts the server.

**Every restart job and every start job installs the mod updates that wait.** The reason, the time of
day and ``updates.policy`` make no difference. A new server build always needs ``dzo instance upgrade``. See
:doc:`mods-and-updates`.

Some starts are not a job. They use the unit as it is, and an update that waits goes on waiting:

* systemd starts the server again after a crash.
* systemd starts the server when the host boots. It does not start a server in :ref:`maintenance <maintenance>`. If the
  reboot ends the maintenance, the watchdog starts the server with a start job, which installs the updates.
* ``dzo instance start | restart``, ``dzo rcon rotate --restart``, ``dzo wipe --restart`` and ``dzo restore``.
* The :ref:`watchdog <watchdog>` starts the server without its job, after the job died two times.

If ``dzo instance apply`` wrote the update to the unit already, these starts load it too, but without the snapshot and
the update hooks of a job.

.. _watchdog:

The watchdog
~~~~~~~~~~~~

The service of a job can go away before the job ends: after a reboot of the host, or if the job crashes too many
times. Then ``dzo watchdog`` looks after the server. ``dzo-watchdog.timer`` runs this command every minute, also while
``dzo serve`` is down. It does not touch a server whose job runs.

* **The job died in the countdown.** The watchdog unlocks the server. The server keeps running, and the restart does
  not take place. The result of the job is ``interrupted``.
* **The job died later, and the server is down.** The watchdog starts the job again, and the job goes on. It does this
  once for each job. If the job dies again, its result is ``failed`` and the watchdog starts the server without it. If
  the job did not finish the installation of the mod updates, the server starts with the mods and the build that it ran
  before. If dzo cannot write its unit for that, the server stays down and the alert gives the reason.
* **The job died later, and the server runs.** The watchdog unlocks the server. The result is ``interrupted``.
* **A stop died** while it stopped the server. The watchdog starts the job again, once. If the host was rebooted, the
  server starts instead, unless you gave ``--no-start-after-reboot``.

While the server starts or stops, or while systemd is about to start it, the watchdog waits and looks again one minute
later.

A shutdown of the host while a job starts the server does not make the job ``failed``. A job waits five seconds after a
start that did not work. If the host shuts down in this time, the job is ``interrupted``, and the watchdog looks at the
server after the boot.

If the disk is full, dzo cannot write the result of the job. Then the watchdog unlocks or starts the server only in the
first five minutes after the last change of the job. After that it only writes the problem to its journal.

In each case Discord gets an alert that a job failed, and the result is in the restart history of the server. If the
unlock fails, the alert says so.

.. _stopping-the-server:

Stopping the server
-------------------

Every stop goes through the unit: ``dzo stop``, every restart, an update, a reboot.
``stop.method`` in ``instance.yaml`` (or the site defaults) chooses how:

``rcon`` (default)
   ``dzo instance shutdown`` sends ``#shutdown`` over RCon and waits up to
   ``stop.timeout`` (30 s) for the process to exit. Then podman stops the container
   (``SIGTERM``, ``SIGKILL`` after 120 s). The restart is immediate. If RCon does not answer the login
   within 10 seconds, podman stops the container at once. If the server took the login but does not answer
   ``#shutdown`` within 10 seconds, it can still be saving. Then dzo also waits up to ``stop.timeout`` for the process
   to exit. So the slowest stop takes ``stop.timeout`` plus 20 seconds, and then the up to 120 s of podman. The time
   limit of the unit (``TimeoutStopSec``) is longer, and it follows ``stop.timeout``.
``kill``
   No request: ``SIGTERM`` and, one second later, ``SIGKILL``.

**Why stdin matters.** The experimental (diag) builds of DayZ raise an assertion at
shutdown: ``Assertion failed ... enf_scriptmodule.cpp ... Script is leaking! Check
log!`` followed by ``(A)bort (R)etry (I)gnore``. Vanilla leaks a script instance
(``BunkerBroadcastManager``) at every shutdown, so this happens without any mod. The
build waits for the answer on standard input. With stdin at end-of-file (a container, a
systemd service, ``nohup``), the read never blocks and never ends. The process spins at
100 % of a core after "Destroying game"; you must kill it. Seen on the 1.30
experimental builds (first on 1.30.164014), and the current experimental build still does
it. The stable server shows no such prompt: at shutdown it usually crashes instead, and
the process ends. Other builds or modded maps can raise assertions of their own at
shutdown.

dzo therefore starts every server with a stdin that holds the answer ``i`` (Ignore,
``stop.ignore_asserts``, default on). Measured on 1.30 experimental, a stop then takes
3 seconds (``SIGTERM``) to 13 seconds (RCon ``#shutdown``) instead of hanging. dzo kills a server
that is stuck anyway after the timeouts, and the unit does not stay "failed"
after a clean stop.

Graceful restarts
-----------------

.. code-block:: sh

   dzo restart deerisle --minutes 30 --lock 7 --kick 3 --text "Restart"
   dzo restart deerisle --now
   dzo restart deerisle --cancel

A graceful restart runs on a timeline. Every number is minutes before the restart:

``minutes``
   the countdown starts (30 in the example)
``lock``
   the server is locked against new logins (7)
``kick``
   the players are kicked (3). The countdown ends here. dzo stops the service
   when the restart time is reached.

The numbers and the text that you leave out come from ``restarts.announce``. If such a number does not fit those that
you give, dzo lowers it: with ``--minutes 5`` and a configured lock of 7, the lock is at 5 minutes. The numbers
that you give must fit: at most 1440 minutes (one day), the lock not before the start of the countdown, and the kick
not before the lock. The text can have 400 bytes and no control characters. dzo refuses other values. ``--now``
ignores the numbers. The text is then the reason that the kicked players see.

The countdown: the first message when it starts, then at 20 and 15 minutes
left over RCon (``say``). From 10 minutes left on, a message comes once a minute
as an on-screen notification, plus
"<text> NOW" 10 seconds before the kick. All times count down to the kick. With 30/7/3 the first message reads "in 27 minutes".
Each message is ``<text> in <time>``. dzo announces the lock as well (in the same notification when
one is due then). The kick tries up to three passes, then kicks everyone. The countdown is dzo's own. dzo never uses the server's
built-in countdown and shutdown of ``messages.xml`` (see ``messages`` in
:doc:`configuration`).

The countdown works toward a fixed time. Slow messages do not move the restart. dzo skips a message that
is more than a second late, because its text would be wrong. dzo waits at most 10 seconds for the answer to
a RCon command. If the kick is at the restart time itself (``kick`` 0) and RCon does not answer, the restart
can be up to a minute late.
``--cancel`` ends the countdown within about a second, or when the RCon command that runs at that moment ends.

How the countdown reaches the players is ``announce.ways`` (in ``restarts.announce`` and in ``updates.restart_announce``), a list of rules:

.. code-block:: yaml

   restarts:
     announce:
       minutes: 30
       lock: 7
       kick: 3
       ways:
         - {way: rcon, at: [30m, 20m, 15m]}                              # the default, above 10 minutes
         - {within: 10m, way: notification, every: 1m, now: 10s}         # the default, the last 10 minutes
         # or, with DayZ Expansion: {within: 10m, way: expansion, type: baguette, every: 1m, now: 10s}

``way``
   * ``rcon``: BattlEye ``say``, works without ``dzo-admin``.
   * ``chat``: a red chat line through ``dzo-admin``.
   * ``notification``: the on-screen notification of the game.
   * ``expansion``: an Expansion notification; ``type`` is ``toast``, ``baguette``,
     ``activity``, ``killfeed``, ``market`` or ``garage``.
``within``
   the rule applies while at most this much is left until the kick. Without it, the rule covers the whole
   countdown, above the other rules' ``within``.
``every`` or ``at``
   the interval, or the exact times left (not both). On screen (``notification``, ``expansion``) the
   announcements must be at least a minute apart.
``now``
   one more announcement "<text> NOW" this long before the kick; only one rule can set it.

Notifications go through ``dzo-admin`` and the API of ``dzo serve``: the restart needs an API token, ``$DZO_TOKEN`` or
the file ``announce.token`` in the secrets directory. ``dzo instance apply`` (and ``dzo units sync``)
creates that file with a token of the ``announcer`` role; the token can only read the instance's status
and broadcast. ``apply`` creates the file whenever an instance runs ``dzo-admin`` and the file is
missing, or when its token is revoked or expired. Tokens last a year, so run ``apply`` again by then. If
the mod is not connected, the API or the token is missing, or the message is refused, the same text goes
over RCon ``say``. The restart continues on time. ``expansion`` becomes a plain notification when
the mod does not report Expansion. A ``dzo-admin`` from before these ways reports no features; it runs
until dzo restarts its instance onto the new mod. The on-screen notifications still arrive as plain
notifications of ten seconds titled "Server"; dzo ignores the title and duration of a rule.

dzo talks to the server over its own BattlEye RCon client. The restart itself
goes through the unit's stop (see :ref:`stopping-the-server`). If RCon does not
answer, dzo restarts the server through systemd right away. If a RCon command fails in the middle
of the countdown (a timeout, a dropped connection), dzo logs it and skips that command. It then
connects again for the next one. dzo tries
a failed lock or kick once more on the new connection. In any case, dzo stops the server at the
time you asked for.

A maintenance restart and an update restart never run at the same time. The first one is the job of the server and
installs all mod updates that wait. dzo skips the other one and logs it.

Right before the stop, dzo looks once more if the instance resolves and if its server build and mods are
installed. If not, for example because of an error in the site repository, dzo does not stop the server. It
unlocks the server, and the job fails with the reason. The players are kicked by then, but they can join
again. Correct the site repository, then restart the server again.

.. _graceful-stop:

Stopping with a countdown
-------------------------

``dzo stop`` stops at once. To be nice to the players, give it the countdown of a restart:

.. code-block:: sh

   dzo stop deerisle --graceful                   # the restarts.announce numbers
   dzo stop deerisle --minutes 10 --lock 3 --kick 1 --text "Server maintenance"
   dzo stop deerisle --no-start-after-reboot      # stays stopped after a reboot of the host too
   dzo stop deerisle --cancel                     # end a countdown, unlock the server

Any of ``--graceful``, ``--minutes``, ``--lock``, ``--kick`` and ``--text`` turns the countdown on;
the numbers you leave out come from the instance's ``restarts.announce``. The timeline, the
messages and the RCon handling are those of the restart above. The messages say
"Server shutdown" (or your ``--text``) instead of "restart". When the time is up, the service stops
and stays stopped. An instance that is not running gets no announcement, and without RCon
the stop goes ahead at once. The stop is a :ref:`job <jobs>`: it goes on when your session ends, and
``--cancel`` ends its countdown.

``dzo stop --all`` (and ``dzo start --all``) take every instance of the site. The stops run at
the same time, so every server's graceful stop waits in parallel. With a countdown, each instance
counts down with its own ``restarts.announce`` numbers — the flags override them for every
instance — and all servers stop together. The log lines and the cancel notice carry the
instance's name. An instance that fails (dzo cannot stop its unit, or the instance does not resolve)
does not stop the others; the command fails with ``N instance(s) failed``. A restart that is
counting down is replaced, so its server stops with the others. ``dzo stop --all
--cancel`` ends the countdown of every instance. It fails if no instance has one. ``dzo start --all`` starts the
instances one after another.

.. _maintenance:

Maintenance
~~~~~~~~~~~

A server that ``dzo stop`` stopped is in maintenance. dzo writes a mark for it,
``<paths.db>/maintenance/<name>.json``, with the time and the person.

* The scheduled restarts skip the server. The log of the restart service says ``<name> is in maintenance,
  skipped``. If the maintenance begins right after this check, the restart job sees the mark and ends without
  doing anything.
* The update check starts no restart for the server. Downloads of new mod versions go on.
* systemd does not start the server while the mark is there, also not after a reboot of the host. For this,
  ``dzo units sync`` writes the file ``dzo-<name>.service.d/10-dzo-maintenance.conf`` for every server, with the
  line ``ConditionPathExists=!<mark>``. The file is in ``~/.config/systemd/user``, also for a quadlet unit. A
  server that waits for a restart to take its updates gets the file too. A blocked start is not a failure. An older
  dzo did not write this file: see :ref:`upgrading`.
* ``dzo start``, ``dzo restart`` and ``dzo instance upgrade`` start the server and end the maintenance. The other
  commands that start the server
  (``dzo instance start | restart``, ``dzo rcon rotate --restart``, and ``dzo restore`` and ``dzo wipe --restart`` of a
  server that ran) end it too.
* After a reboot of the host the maintenance ends, and the server starts again. This is the default. With
  ``--no-start-after-reboot`` the server stays stopped until you start it. The option applies to this stop only.
  :ref:`dzo watchdog <watchdog>` launches a start job, usually within one minute after the boot. If the job fails, Discord
  gets an alert, and you start the server with ``dzo start``. If the watchdog cannot launch the job, it tries again every
  minute. Then there is no alert, but the reason is in ``journalctl --user -u dzo-watchdog``. In the :doc:`container
  appliance <container>`, only a reboot of the host ends the maintenance. A restart of the appliance does not.
* ``dzo stop --all`` and **Stop all** of the web do not replace the mark of a server that is in maintenance already. The
  time, the person and the message stay. A server that was to stay stopped after a reboot still does so. With
  ``--no-start-after-reboot``, all servers stay stopped after a reboot, also those. A stop of one server
  (``dzo stop <name>``) replaces its mark, and only its own options count.
* If a server runs although it has a mark, the watchdog removes the mark.

A server that is down after a crash or a failed render is not in maintenance. The next scheduled restart tries to
start it.

In two cases ``dzo stop`` stops the server directly through systemd, without a job:

* ``config.yaml`` does not load, and you gave no countdown option. With ``--all`` or a countdown option the command fails.
* The job cannot begin, for example because ``paths.db`` is not writable or ``systemd-run`` fails. This also applies
  to each server of ``--all``.

Then the server stops at once, also if you asked for a countdown. dzo prints a warning with the reason. This stop
writes no mark. A server that was in maintenance before stays in maintenance, and the warning says since when and by
whom. Any other server is not marked as in maintenance, so a restart that runs or the next scheduled restart can start it
again. ``--no-start-after-reboot`` is not saved either: the warning says so, unless the mark that is there already has
that choice. Correct the problem and run ``dzo stop <name>`` again.

Scheduled restarts
------------------

``restarts.schedule`` in ``instance.yaml`` lists the times of day the server restarts. Use ``HH:MM``, or
``Mon,Thu HH:MM`` for some weekdays only (Mon, Tue, Wed, Thu, Fri, Sat, Sun). ``*:MM`` restarts every
hour at that minute, and ``hourly`` is short for ``*:00``:

.. code-block:: yaml

   restarts:
     schedule: ["02:00", "06:00", "10:00", "14:00", "18:00", "22:00"]
     announce:
       minutes: 30
       lock: 7
       kick: 3
       text: "Restart"      # the message; ways: is described above

``dzo instance apply <name>`` turns them into ``dzo-restart-<name>.timer``. The times are the
restart itself: the timer fires ``announce.minutes`` earlier, when the countdown starts. For
example, 04:00 with ``minutes: 30`` fires at 03:30. Give every server its own times, so they do not go down together.

The service of the timer runs ``dzo restart <name> --scheduled --minutes N --lock N --kick N``. These are the numbers
of ``announce`` at the time of the last ``apply``. A change of the numbers or of the times in ``instance.yaml`` has no
effect until the next ``dzo instance apply`` or ``dzo units sync``, or until **Apply** in the web interface
(:ref:`web-config-notice`), or a save of the web interface (:ref:`web-settings-times`). So the restart does not move
before you apply it.
The ``text`` is not in the service: the restart reads it when it starts. The timer fires with an accuracy of one
second.

If a scheduled restart cannot take place, the server keeps running, the restart history has a ``failed`` entry with the
reason, and Discord gets an alert. This occurs if the site does not load, if dzo cannot read the
:ref:`maintenance <maintenance>` mark, or if systemd does not start the job. A restart that dzo skips, because the server
is in maintenance or a job runs, is not in the history. If ``config.yaml`` itself does not load, dzo does not know where
the history is and where to send the alert. Then only ``journalctl --user -u dzo-restart-<name>`` has the error.

For a one-off restart ("today at 18:30"), run ``dzo restart <name>`` at that time, for example with
``systemd-run --user --on-calendar='2026-12-24 18:30' dzo restart <name>``. Give the full date: a
time alone (``18:30``) repeats every day. The countdown begins at that time. The web interface sets the repeating times
of ``restarts.schedule`` and starts a restart at once; a restart at a chosen future time is a command
(:ref:`web-settings-times`).

dzo renders the instance when the server starts (``ExecStartPre``), not before the countdown. A
restart does not test the render first. If the render fails, the server stays down, the live
mission is not changed, and Discord reports the failed render. So after a change to the site
repository, run ``dzo instance render <name> --dry-run`` while the server still runs, before the
next restart.

.. _applying:

Applying a change
-----------------

``dzo instance apply`` and ``dzo units sync`` write the units and the timers, then tell systemd to read them. Then
they run ``systemctl --user reload dzo-serve.service`` if ``dzo serve`` ran before, so it reads the site again. They do
this also when no unit changed, because the site can have changed. A ``dzo serve`` that the command itself starts gets
no reload: it reads the site at its start. If the reload of ``dzo serve`` fails, dzo prints a warning and the command
continues. ``--dry-run`` does not reload.

A restart job does the same, but only for the units of its own server. The units of other servers and of dzo itself stay
as they are. If the configuration of another server has an error, the log of the job has a warning, and the job goes on.
``dzo units sync`` refuses such a site until you correct it. An ``instance.yaml`` that does not load at all still ends
the job, whichever server it belongs to.

A restart or an upgrade job reads the site when its work on the stopped server begins. It writes the unit later, after
the hooks and the snapshot. When somebody applies a change in between, the job writes the unit from the site as it is
then, and a hook that has run already does not run again. Two cases keep the site that the job read: the site does not
load at that moment, or its new list has a mod that is not installed. Then the job prints one warning with the reason,
starts the server as it read it, and never keeps the server down for this reason. After five changes of the site the
job also keeps the last site that it read.

If systemd does not read, enable or disable a unit, the command exits with an error that begins with ``daemon-reload:``,
``enable:`` or ``disable:``. The unit files are correct then, but they are not in effect. dzo keeps their names in
``<paths.db>/units.unapplied.json``. Correct the problem, then run ``dzo units sync`` again: it does all these steps again, also
when no file changed. A restart job prints a warning for a failed ``enable`` or ``disable`` and starts the server.

``dzo serve`` can do the same for an admin, and it tells which changes are not applied yet: see :ref:`config-routes`.
In the web interface **Apply** runs it, and the notice on the dashboard lists what waits (:ref:`web-config-notice`).

HTTPS for the web interface and the API, certificate renewal and port 443 are in :ref:`web-https`.

Saving from the web interface
-----------------------------

An admin of the whole installation changes the mods and the update times in the web interface
(:ref:`mods-and-times`). One save makes one commit on the branch and puts it on the servers. It needs
``site.remote`` and ``site.auto_push: true`` (:doc:`configuration`). :ref:`web-settings-save-what` lists
the steps of a save and the phase names that the page shows.

A save runs as the transient user service ``dzo-apply@save.service``, which runs ``dzo site save --id <id>``. It
outlives the browser and a restart of ``dzo serve``, and its name is fixed: two saves never run at once, a second
one is refused with the person who began the first. The service may run four hours, because a download of a mod can
take that long, and systemd gives it 90 seconds at the end to write its result.

``dzo serve`` looks at a save that was killed, also by a reboot, and asks the branch whether its commit is there. If
the commit is on the branch, the record says that it is in git and that the servers do not have it yet, and a save
without edits puts it on the servers. If the commit is not on the branch, the save failed and nothing of it changed.
While systemd or the branch does not answer, ``dzo serve`` decides nothing and looks again.

.. code-block:: sh

   journalctl --user -u dzo-apply@save          # what the last saves did
   journalctl --user -u dzo-serve               # what dzo serve said about them

The files of a save are below ``<paths.db>``:

.. list-table::
   :header-rows: 1
   :widths: 30 70

   * - File
     - Content
   * - ``save/request.json``
     - what to do: the edits, the message, the person. The service reads it and removes it
   * - ``save/record.json``
     - the phase, the progress of the downloads, the commit, the error. The web interface shows it, and it is what
       a killed save is settled from
   * - ``save/cancel.json``
     - the id of the save that the person asked to cancel. The service looks for it until its push begins

The web interface keeps a clone of the site of its own below ``<paths.cache>/web``: ``view.git`` is the newest commit
of the branch, which the pages show, and ``save`` is the clone that a save commits in. Nothing reads a configuration
from there, and every save begins by setting its clone to the state of the branch. You can delete
``<paths.cache>/web`` while no save runs: dzo makes the clones anew. Do not delete it while a save runs: that save
fails.

Health checks and crash loops
-----------------------------

Every server has two checks, run inside the container:

startup
   waits until the server answers Steam queries. Long mission loads do not count
   as failures until ``health.startup_timeout``.
liveness
   probes the running server. After ``interval`` × ``retries`` without an answer
   (default 5 minutes) the container is killed and systemd restarts it.

When the render or a ``pre_start`` hook fails in ``ExecStartPre``, dzo prints a
banner of ``!!!`` lines to stderr. Each line has the instance name and the error. Under
systemd the lines have the error priority, so ``journalctl -u <unit>`` and
``systemctl status`` show them prominently.

Two brakes stop endless restarts:

* a failed render during a crash restart marks the instance ``failed-render``.
  dzo does not try it again until its inputs change or you run
  ``dzo instance ack-failure <name>``;
* ``restart_limit``: after ``burst`` starts within ``interval`` the unit stays
  failed, Icinga turns critical and Discord reports the crash loop.

The ``restart_limit`` is only for a server that crashes. systemd counts every start of the unit. A
:ref:`job <jobs>` sets the counter back to zero right before it starts the server. So ``dzo start``, ``dzo restart``,
the scheduled restarts and the restarts of the web never reach the limit, and they also start a server that a crash
loop stopped. ``dzo instance start`` and ``dzo instance restart`` do not reset the counter. For these, run
``dzo instance ack-failure <name>`` first.

Console and RCon
----------------

.. code-block:: sh

   dzo rcon exec --instance deerisle players        # one command, the instance's own port and password
   dzo rcon exec --addr 127.0.0.1:2303 --password <password> players

.. code-block:: sh

   dzo rcon console deerisle      # one command per line; server messages (connects, chat, kicks) as they come
   dzo rcon rotate deerisle --restart   # a new password; the server reads it at its start

The console reconnects when the server restarts. A new RCon password takes effect at the next start, so
``rotate`` refuses a running instance unless you give ``--restart``. The password lives in
``<paths.secrets>/rcon/<instance>``.

The RCon password is generated per instance. RCon is reachable on the host only (127.0.0.1)
unless ``rcon_bind`` in ``instance.yaml`` or in the site defaults says otherwise, see
:doc:`configuration`. To let external RCon tools connect, set ``rcon_bind: 0.0.0.0`` (or one
address of the host). Then allow the RCon port in your firewall for those tools only.

Logs
----

* Server console: journald (``dzo logs <name>``).
* Profile logs are rotated into an archive outside the instance, see below.
* After an unclean exit the unit's ``ExecStopPost`` runs ``dzo logs crash-summary``: the last 25 lines
  of the newest ``error.log``, script log, crash log and RPT go to the journal and to Discord. It
  runs before the next start rotates the files. It also adds the crash to the restart history of the
  server, ``<paths.db>/restarts/<name>.jsonl``. An exit while dzo itself stops or starts the server is not
  a crash.

.. _audit-log:

Audit log
~~~~~~~~~

dzo appends every admin action (player and vehicle actions, bans, evidence, logins and logouts) to
``<paths.db>/audit.jsonl``. Each line is one JSON object with the actor, where it came from, the
instance and the result. Actions of the web interface name the person (``<token>:<Steam ID>``) and carry the browser's
address in ``client``. That address is personal data and expires. ``serve.audit_ip_retention_days``
(default 90, ``0`` keeps it) says how long. Once a day, ``dzo serve`` blanks the address of older
entries and keeps them. The file is 0600. Next to it lies ``audit.jsonl.lock``, which the writers (``dzo serve``
and ``dzo user``) take so that the daily rewrite never loses a line. Read the log in the web interface
(admin) or with ``GET /api/v1/audit``. The login attempts are in the service log of ``dzo serve``.

.. _profile-log-rotation:

Profile log rotation
~~~~~~~~~~~~~~~~~~~~

The profiles directory collects logs from the server, BattlEye and mods. ``logs:`` in ``instance.yaml`` (or
the site defaults) is a list of regular expressions, matched against the path below ``profiles/``:

.. code-block:: yaml

   logs:
     rotate:                 # added to the site's list; any rule here replaces the default list (the server's own files)
       - {match: '^DayZServer(_x64)?_.*\.RPT$'}
       - {match: '^script_.*\.log$'}
       - {match: '\.mdmp$', max_age: 14d}
       - {match: '^VPPAdminTools/Logs/.*\.txt$'}
       - {match: '^battleye/.*\.log$', keep_newest: 2}
     keep_newest: 1          # default 1; per rule, the newest matches stay in place
     min_age: 10m            # default; a file changed more recently is never touched
     archive:
       compress: gzip        # default; or none
       max_age: 90d          # default
       max_size: 50GiB       # default: no limit

A rule that needs no options can be a plain string: ``- '^RFMosquito_.*\.log$'`` is the same as ``- {match: '^RFMosquito_.*\.log$'}``.

Per rule the newest ``keep_newest`` files stay; the server can still write them. dzo moves every
older match to ``<paths.logs>/<instance>/<date>/<path>.gz``: it copies the file through gzip, syncs
it, and only then removes it.
dzo touches only regular files below ``profiles/`` and does not follow links. It never moves
``serverDZ.cfg``, the BattlEye configs, ``dzo-admin/`` or any ``.json``/``.xml`` file, even if a rule
matches it. The default rules are the ``*.RPT``, ``script_*.log``, ``crash_*.log``, ``error_*.log``, ``warning_*.log`` and ``*.ADM`` of the server and
``*.mdmp`` crash dumps (14 days).

It runs before every start (``ExecStartPre``, a failure does not stop the start) and hourly for all
instances (``dzo-logs.timer``). The hourly run also applies the archive's ``max_age`` and ``max_size``
(oldest first). ``dzo logs rotate <name> --dry-run`` lists what it would move and the large files no rule matches.
New mod logs show up there, except those of ``dzo_logz`` in ``dzo/logz/logs/``.
``dzo logs archive <name> [--since 7d] [--match <regexp>]`` lists the archive.

Instances
---------

.. code-block:: sh

   dzo instance create <name>
   dzo instance apply <name>          # regenerate units and timers after config changes
   dzo instance clone <old> <new>     # copy the data into a new instance of the site repository
   dzo instance remove <name>         # stops it, removes units and data, asks before
   dzo wipe <name>                    # wipe the world, after confirmation and a snapshot

``clone`` needs the new instance in the site repository (its own ports and settings) and the same map. It
copies the old instance's directory with a btrfs snapshot. It gives the copy its own profiles, keys
and RCon password, and keeps the server build the old one runs. A running source needs ``--force`` (the copy
is crash-consistent). ``remove`` deletes the data directory and the
instance's units; unless ``--keep-snapshots``, it also deletes the snapshots. Then delete
``instances/<name>/`` from the site repository.

Development mode: ``dzo instance render`` (render only, nothing is started) and ``dzo shell`` (a
container with the instance's mounts and a shell, without starting the server). Neither
starts the server.

You cannot rename an instance in place, because the name is part of unit names,
paths and the database. Clone to the new name and remove the old instance.
