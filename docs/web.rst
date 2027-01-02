.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Web interface
=============

``dzo web`` serves the web interface. It is a thin layer over the :doc:`API
<api>`. Every button is one API call. Everything that you can do in the browser
also works with ``dzo player``, ``dzo vehicle`` or a script.

The web interface talks to installations only through their API. It can run on
the same host as ``dzo serve`` (the default), or on another host. One web
interface serves **one dzo installation**.

.. code-block:: sh

   sudo -iu dayz dzo token create web --role admin --web > /var/lib/dzo/secrets/web.token
   sudo -iu dayz dzo serve &      # the API (to try it by hand, see below)
   sudo -iu dayz dzo web          # http://127.0.0.1:8081 (to try it by hand, see below)

``dzo instance apply <name>`` (or ``dzo units sync``) writes ``dzo-web.service`` and starts it as soon
as the web interface is set up. That is when ``web.api`` in ``config.yaml`` is set, or when the token
file above (``<paths.secrets>/web.token``) exists. ``web.enabled: true`` forces the unit on, which then
fails until the token exists. ``web.enabled: false`` keeps the unit off.

dzo does not write the unit before that, because the web interface is optional and cannot start
without a token. ``dzo-serve.service`` is written when an instance runs the dzo-admin mod. With the
units running, ``dzo serve`` and ``dzo web`` by hand find their ports taken. Stop the unit first
(``systemctl --user stop dzo-web``) to run one in the foreground, for example to see its output.

.. figure:: images/dashboard.webp
   :alt: The dashboard with three instances: one counts down to a restart, one has a mod update that waits, one is in maintenance

   The dashboard. The players, names and addresses in all screenshots are invented.

Another host
------------

On another host than ``dzo serve``, set ``web.api`` in ``/etc/dzo/config.yaml``. The token is
created *on the installation*:

.. code-block:: yaml

   web:                             # excerpt; every key of ``web:`` is explained in :doc:`configuration`
     api:
       url: "https://dzo.example.invalid:8080"
       token_file: /var/lib/dzo/secrets/web.token
       ca_file: /etc/dzo/tls/serve-ca.pem   # only for a private CA

For several installations run one web interface for each.

.. _web-https:

HTTPS
-----

``dzo serve`` and ``dzo web`` both take a ``tls`` block (``cert_file`` and ``key_file``, optionally
``client_ca_file``; :doc:`configuration`) and then speak HTTPS. You bring the certificate, from certbot
or any other tool, or you put a reverse proxy in front. dzo has no ACME client of its own. A client
would need ports 80 and 443, privileges and certificate state that the host's
own tooling already handles.

A renewed certificate is picked up by itself. ``dzo web`` checks the files on new connections (every
few seconds at most) and on ``systemctl --user reload dzo-web`` (SIGHUP). It reads them without a
restart and without dropping connections. A new pair that does not load is logged, and the old one
stays active.

The CA file ``client_ca_file`` reloads the same way. ``web.api.ca_file`` is read at start, so restart
``dzo web`` after replacing that CA. A certbot renewal needs no deploy hook beyond writing the files
where ``tls`` points.

``web.listen`` on a non-loopback address is accepted when ``web.tls`` is set (or
``allow_insecure_http``). ``dzo web`` reaches ``dzo serve`` over HTTPS when ``serve.tls`` is set. For a
private CA, give it ``web.api.ca_file``. ``serve.tls.client_ca_file`` lets only hosts with a
certificate of that CA reach the API.

Port 443 without a proxy
~~~~~~~~~~~~~~~~~~~~~~~~

dzo runs as the ``dayz`` user in user units. A user unit cannot be given
``CAP_NET_BIND_SERVICE``. Two ways
work:

* Lower the unprivileged port limit to 443 with ``/etc/sysctl.d/50-dzo.conf``::

     net.ipv4.ip_unprivileged_port_start = 443

  Simple, but every local user can then bind port 443 and above.

* Keep the limit and redirect 443 to ``web.listen`` (for example ``0.0.0.0:8443``) with nftables::

     table inet dzo {
       chain prerouting {
         type nat hook prerouting priority dstnat; policy accept;
         tcp dport 443 redirect to :8443
       }
     }

``setcap`` on the binary is not suitable. Every package upgrade drops it, and
it applies to every user who runs the binary.

.. _web-account:

Account and people pages
------------------------

The **account page** (your name in the header) is for everybody. It has:

* your username: the header shows it, and only an administrator gives and changes it;
* a password, so that you can sign in without Steam. The second step stays. Changing or removing the
  password asks for the current one, and a wrong one counts like a failed login. Without a username
  there is no password login: an administrator gives you one;
* the authenticator app: set up a new one with a QR code and prove it with a first code. The new code
  replaces the old one;
* passkeys: register more, see when you last used each, remove one;
* new recovery codes (shown once, the old ones stop working);
* "log out everywhere else", which ends your other sessions.

You cannot remove the last second factor. Logging out is in the header.

.. figure:: images/account.webp
   :alt: The account page with password, authenticator app, passkeys, recovery codes and sessions

   The account page.

The **people page** (``People`` in the header) is shown to admins on every instance only. It lists
everybody with a grant. The page adds a person by Steam ID and **username**, and changes their
username and grants. It also disables, resets or deletes a person.

The username is required. It is the login name and what people see: 3 to 32 of ``a-z 0-9 . _ -``,
unique and not case-sensitive. dzo does not ask for real names. A grant is a role per instance
(``alpha=operator, *=viewer``); ``*`` stands for all of them.

A reset removes the password, the second factors and the sessions. The username stays. The person
then signs in through Steam and sets up a second factor again. Your own row has no controls. Nobody
can change their own access in the web interface or the API; another admin, or ``dzo user`` on the
serve host, does that. Changes are in the audit log.

.. figure:: images/people.webp
   :alt: The people page listing administrators, operators and viewers with their instance grants

   The people page.

.. _web-setup-login:

Setting up logins (the minimum)
-------------------------------

On the host of ``dzo serve``:

1. Set ``serve.web_url`` in ``/etc/dzo/config.yaml`` to the address people type into their browser,
   for example ``https://dzo.example.org``. It is scheme and host, without a path. Use ``https``, or
   ``http`` for ``localhost`` only. Restart ``dzo serve``.
2. Make the token of the web interface: ``dzo token create web --role admin --web >
   <paths.secrets>/web.token``. ``dzo web`` reads that file. With ``web.api`` on another host, see
   :ref:`web-https`.
3. Make the first admin with your own Steam64 ID. That is the 17-digit number in your Steam profile
   address, or on a site like steamid.io::

      dzo user grant 76561198000000001 --role admin --username ann

4. Open ``serve.web_url`` and choose **Sign in through Steam**. Set up your second factor
   (authenticator app or passkey) and keep the recovery codes. Add everybody else on the people page
   (:ref:`web-account`).

**If Steam sign-in does not work yet**, give the admin a password on the host instead of step 4::

   dzo user password ann      # or the Steam ID; asks twice, no echo

A password is 12 to 256 bytes; piped in, dzo reads one line. Log in with the username from step 3 and
that password. The password is only the first factor. The page asks for the second factor to be set
up (authenticator app or passkey) and shows the recovery codes. Every later login needs the password
and that factor.

Set up the second factor before you give the password to anybody: whoever knows the password can set
up the factor. ``dzo user password`` again changes the password. ``dzo user reset`` removes it.

**What signing in through Steam needs.** Steam's sign-in is OpenID: there is no Steam Web API key, no
registration with Valve and no secret. It needs two things.

First, ``serve.web_url`` has to be the address that the *browser* uses. Steam sends the browser back
to it (``<web_url>/login/steam/return``), and it names the site Steam shows on its sign-in page.
Behind a reverse proxy this is the proxy's public address.

Second, ``dzo serve`` has to reach ``https://steamcommunity.com`` outbound (HTTPS, port 443),
because it asks Steam to confirm every sign-in. Nothing needs to reach ``dzo serve`` from Steam.
Without Steam, a person who already has a username and password can still log in with those.

.. _web-login:

Login
-----

Everybody who opens the web interface logs in. A login always has two steps:

1. **A first factor**: username and password, or **Sign in through Steam**.
2. **A second factor**: a code from an authenticator app (TOTP), a **passkey**, or a one-time **recovery code**.

A passkey is only ever the second step. Without ``serve.web_url`` (:doc:`configuration`) logins are
off, and the pages say so. ``dzo web`` only relays the steps. ``dzo serve`` checks the passwords,
talks to Steam, holds the sessions and decides every permission. The web interface keeps a cookie
only.

**First visit.** An admin in the users page, or ``dzo user grant`` on the host, grants a Steam ID a
role. That person opens the web interface and signs in through Steam. A Steam ID without a grant gets
"no access"; dzo stores nothing for it.

The person has no second factor yet. So the page asks them to set one up: scan a QR code with an
authenticator app, or register a passkey. Then they see their recovery codes, once. Afterwards they
can set a password on the account page. Their username is the one the administrator gave them, so
they can also log in without Steam. The second step stays.

**Sessions.** A session ends after ``serve.login.session_idle_hours`` (default 12) without a request,
and after ``serve.login.session_max_days`` (default 7) at the latest. Only what you do counts as a
request. A page that refreshes itself, or a map that stays open or that you move, does not keep the
session. So a page that is only left open, for example a map on a wall display, ends at the login page
after ``session_idle_hours``. Set a higher number for such a display; ``session_max_days`` still
applies.

If dzo cannot write the last use of a session, for example because the disk is full, the web goes on.
The log of ``dzo serve`` says so once, and the session can end too early. Logging out,
``dzo user reset``, disabling a person and removing their last grant end the session at once.

Changing or removing the password also ends it, and so does removing a second factor (an
authenticator app or a passkey). That works in the browser or with ``dzo user password``. Every other
session of that person ends, so a stolen session does not outlive the change. The session that made
it stays (the command ends all of them). There is no limit on parallel sessions.

The cookie is ``HttpOnly`` and ``SameSite=Strict``. On HTTPS (``serve.web_url`` starts with
``https://``) it is ``__Host-dzo_session``, ``Secure`` and host-only. dzo reads only the cookie of its
own transport. On HTTPS it ignores a plain ``dzo_session`` cookie, which another party can plant;
on plain HTTP it ignores the ``__Host-`` one. Logout clears both.

The half-finished login between the two steps lives 5 minutes in a ``SameSite=Lax`` cookie
(``dzo_login``). Steam sends the browser back with a navigation from another site, and a Strict
cookie would not survive that navigation. The return from Steam carries a random state. The state
must match that cookie; this stops a prepared link that logs a victim into the account of the
attacker. The return answers with a small page that moves on by itself. The next request then starts
on this site.

**Guessing.** Five wrong passwords or codes per account and per client address are free. Every further
attempt makes the wait longer: 1 second, doubling, up to 15 minutes. A success clears the account,
and attempts that run at the same time all count. An IPv6 address counts as its ``/64`` network.

dzo also limits how many password checks run at the same time. When all are busy, the login gets "too
many failed logins" at once, and the attempt does not count. Waiting logins get "too many failed
logins" whether or not the username exists.

Behind a reverse proxy, set ``web.trusted_proxies`` to the proxy's address. Only then does dzo
believe its ``X-Forwarded-For`` (the right-most address that is not a trusted proxy). The browser's
real address is what the login log and the audit log show.

The interface protects against browser attacks in three ways. Every change needs a token of the
session that the pages hand to htmx, and every change goes through a same-origin check. Responses
carry a strict content security policy without inline scripts. Pages cannot be framed. Behind HTTPS
(:ref:`web-https`) nothing here needs a reverse proxy; dzo refuses to listen on a non-local address
without ``web.tls`` unless ``web.allow_insecure_http`` is set.

People and the first admin
--------------------------

People are identified by their Steam ID. Each person has a role per instance
(``viewer``, ``moderator``, ``operator`` or ``admin``, below), or on ``*`` for every
instance. Make the first admin on the host of ``dzo serve``. Nothing
else is needed on that host:

.. code-block:: sh

   dzo user grant 76561198000000001 --role admin --username ann          # every instance
   dzo user grant 76561198000000002 --role operator --username bob --instance chernarus --instance livonia
   dzo user list

``dzo user`` also revokes, disables, deletes and resets (:doc:`cli`); an admin on ``*`` does the same through
the API (:doc:`api`).

Roles
-----

A person's role **on an instance** decides what the interface offers them there. The interface
shows controls only where the role allows them. An operator on ``chernarus`` and a viewer on
``livonia`` sees the buttons on the first and none on the second. The switcher does not list
instances without a role. Such hiding is a convenience only. ``dzo serve`` checks every action
against the instance it touches, so a forged request gets a refusal with a clear message.

The effective role is the lower of the person's grant and the role of the web token. The roles are:

.. list-table::
   :header-rows: 1

   * - Role
     - Can
   * - ``detector``
     - only file evidence against players (no web access; for scripts)
   * - ``viewer``
     - see instances, players, vehicles, events and public map markers
   * - ``announcer``
     - only see the status of an instance and broadcast (no web access; for the restart countdown's notifications, see :doc:`operations`)
   * - ``moderator``
     - also send direct messages to players, kick them, see bans and ban for up to 7 days, and see the player database (:doc:`moderation`)
   * - ``operator``
     - also broadcast, teleport, heal, fix gear and kill players, spawn items and vehicles, repair, flip, move and delete
       vehicles, uncover covered vehicles, unlock and unregister the key of Expansion vehicles, raise flags and charge codelocks,
       edit Expansion territories, groups and factions, give long and IP
       bans, and see the address a player is connected from. Restart, stop and start the server, cancel a countdown,
       and change whether a server in maintenance starts after a reboot (``server.control``)
   * - ``admin``
     - everything, including destroying a base, the audit log, the people page, global bans, the history of IP
       addresses and markers that are admin-only. An admin on every instance (``*``) can also stop and start all
       servers together (``server.control_all``) and change the mods and the times of every server (``config.edit``)

A person or a token that has the role ``operator`` or ``admin`` already gets the new permissions with the update to this
version. The buttons are described in :ref:`web-restart-buttons`, the routes of the API in :ref:`control-routes`.

Finding your way
----------------

Every page reaches every other page in one click. The header has the **instance switcher**: a menu of
the installation's instances, with a dot for the connection state of the mod. Escape or a click
outside closes it. The header also has the links **Players**, **Bans**, **Audit log**, **People**
(admins on every instance only), **docs**, and your account.

Pages of an instance (**Overview**, **Map**, **Events** and **Settings**) share an *instance bar*
under the header. It shows the instance's name, its live facts, the restarts (see
:ref:`web-restarts`) and the tabs. The current tab is underlined. **Settings** is there for the role
``operator`` and above, and only when ``dzo serve`` offers the settings of the servers (see
:ref:`web-settings`). When the installation cannot be reached, the switcher marks it ``unreachable``;
the page still works. The list in the switcher is kept for 15 seconds.

.. _web-restarts:

Restarts
--------

The dashboard, the overview and the instance bar show what ``dzo serve`` knows about the restarts of a server.
It does not matter who or what started a restart :ref:`job <jobs>`: the schedule, an update, a person or the command
line. For a restart that is not a job, for example ``dzo instance restart``, the page shows only the state of the server,
without a countdown or a reason. A crash also gets an entry in the history.

.. list-table::
   :header-rows: 1
   :widths: 35 65

   * - Text
     - Meaning
   * - ``Next restart 20:00``, ``Scheduled``
     - The next restart of the ``restarts.schedule``. The time comes from systemd.
   * - ``Restart 18:00, in 12 min``
     - A countdown runs. The reason is beside it, for example ``Mod update: RevGuns, VPP`` or ``By anna``. A stop
       looks the same and starts with ``Stop``.
   * - ``Checking the configuration``, ``Stopping``, ``Installing 2 mod updates``, ``Starting``
     - The step that runs now.
   * - ``In maintenance since 15:02``
     - A person stopped the server. It stays off until a person starts it, or until a reboot of the host if
       **Start again after a host reboot** is on (see :ref:`maintenance <maintenance>`).
   * - ``Server is down``
     - The server does not run, and it is not in maintenance. ``The state of its restart cannot be read`` beside it
       means that a restart can be the reason: ``dzo serve`` cannot read the record of the last job.
   * - ``No restart scheduled``
     - The instance has no schedule, and no restart runs.
   * - ``Restart time unknown``
     - ``dzo serve`` cannot find out the time. The text beside it gives the cause, for example
       ``Systemd does not answer``.

The dashboard and the overview also show these parts:

* **The countdown line.** The filled part of the line is over. The mark with the name above the line is the time when
  the server is locked. The mark with the name below the line is the time when the players are kicked. If both are at
  the same time, there is one mark. The end of the line is the restart. A countdown of 0 minutes has no line.
* **The mod updates that wait**, for example ``2 mod updates waiting, install at 20:00``. The next restart job or
  start job installs them (see :ref:`jobs`). The overview also lists the mods. If the update check does not restart the server for them, the
  overview gives the reason.
* **The last failure**, in red, for example ``The restart failed``. It stays until a later restart, stop or start.
  The page shows the error only with the ``operator`` role. All details are on the host, in the log of the last
  :ref:`job <jobs>`, ``<paths.db>/jobs/<name>.log``. If the job ended before it began its work, look at
  ``journalctl --user -u dzo-job@<name>``.

The overview also has the list **Last restarts**. Open it to see the last ten entries of the restart history: the
restarts, stops and starts that were :ref:`jobs <jobs>`, and the crashes, with the time, the reason and the result.
A job that left a note shows it beside the result, for example why the snapshot before a changed mod list failed. A
note does not make the row a failure.

.. figure:: images/restarts.webp
   :alt: The restarts of an instance: a countdown with the times of the lock and the kick, and the list of the last restarts

   The restarts of an instance on its overview, with an update restart that counts down.

The instance bar shows the time and a short reason in one line. On a narrow screen the reason is cut, but the time is
always complete. Hold the pointer over the reason to see all of it.

The times are in the time zone of the host of the server. A date or ``tomorrow`` is added when the time is not
today. Hold the pointer over a time to see it in the time zone of your browser.

The texts refresh themselves. You do not have to reload the page. The dashboard and the overview ask for them every 5
seconds. The instance bar asks every 15 seconds. On the map and the events page, the live connection also tells the
bar about a change at once. The minutes count down in the browser. A hidden browser tab does not ask, and it refreshes
when you show it again. A refresh keeps the keyboard focus and a text that you selected. If a refresh fails, or if
there is no answer within 10 seconds, the page keeps the last text and marks it as ``not current``. If the live
connection breaks, the page opens it again. It waits 5 seconds first, and up to a minute when it fails again.

A role below ``operator`` does not see who did something: the pages show ``an admin``. Others see the name. For a
person who used the web interface this is their display name (``dzo user grant ... --name``). Without a display name it
is the newest name that they had in the game, from the player database. A person who has neither is shown with their
Steam ID, because the username is a login name. For what you did yourself, the page then shows your username. A new
name shows after a minute at most.

An older ``dzo serve`` reports only the time of the next restart. The pages then show only this time, without
buttons.

.. _web-restart-buttons:

Restart, stop and start a server
--------------------------------

The dashboard and the overview have buttons beside the restarts of a server. They need the ``operator`` role on that
instance. The buttons that you see depend on what the server does now:

.. list-table::
   :header-rows: 1
   :widths: 35 65

   * - The server
     - Buttons
   * - runs
     - **Restart...** and **Stop...**
   * - runs, with a countdown
     - **Cancel** and **Stop...**. The stop replaces the restart or the stop that counts down.
   * - restarts or starts
     - **Stop...**. The stop replaces the restart. You cannot cancel after the end of the countdown.
   * - stops
     - none
   * - is in maintenance
     - **Start**, and the checkbox **Start again after a host reboot**
   * - is down
     - **Start**

**Restart...** and **Stop...** open a form:

.. figure:: images/restart-form.webp
   :alt: The restart form with the countdown, the lock, the kick and the message to the players

   The form of a restart.

* **Countdown**, **Lock** and **Kick** are minutes before the server goes down. From the lock on, nobody can join. At
  the kick, the players have to leave. The form starts with the numbers of ``restarts.announce`` of the instance
  (:doc:`configuration`). They must be whole numbers, and ``1440 >= countdown >= lock >= kick >= 0`` must be true. The
  form does not accept a countdown of 0 minutes. Use **Restart now** or **Stop now** for that.
* **Message to the players** is one line of at most 400 bytes. dzo sends it as you write it. A restart
  starts with ``restarts.announce.text``. A stop starts without a message, because the configured one speaks of a
  restart. If the field is empty, the players see ``Server restart`` or ``Server
  shutdown`` with the time that is left.
* **Start again after a host reboot** is only in the form of a stop, and it is on. If you clear it, the server stays down
  also after a reboot of the host.

If the configuration of the server has an error, dzo does not know the configured countdown. The form then says so, and
you must fill in the numbers.

**Restart now** and **Stop now** have no countdown and ignore the numbers. The browser asks first. The question names
the players who are online, at most ten of them. An open form refreshes the names every 15 seconds. If the mod is not
connected, the question says that it is not known who is online. ``The list of players online is not
current`` below the buttons means that the last refresh failed: the names can be old.

**Cancel** ends the countdown at once and does not ask. The instance bar has this button too, so that you can cancel from
the map and the events page. It cancels only the countdown that the page shows. If another countdown runs in the
meantime, the answer is an error, and nothing is cancelled.

**Start** installs the updates that wait and starts the server. It ends the maintenance. It does not ask.

The answer shows at the top of the page and goes away after some seconds. If dzo refuses a form, the form stays open
with your input and shows the reason. The buttons are disabled until the answer is there, which can take half a minute.

The colour at the edge of the answer is green for success and red for an error. Yellow means that the outcome is open:
dzo did not see the end of the action in time, or there was no answer, for example because a connection or a reverse proxy
failed. The action can still take effect. Look at the state of the server before you try again. When dzo
goes on with the action, the form closes. When there was no answer, the form stays open with your input.

Stop all servers and start all servers
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

These buttons are on the dashboard, beside the name of the installation. They need the ``admin`` role on every instance
(``*``).

**Stop all...** opens a page. It lists every server with its state, the number of its players and what the stop does to
it. The form below the list has one countdown for all servers. It starts with the ``restarts.announce`` of
``site.yaml``. After you send it, the page shows the result for each server. The title says how many servers had an
error and for how many the outcome is open. An error on one server does not stop the others. A server that is in
maintenance already keeps its time, person and message (see :ref:`maintenance <maintenance>`).

**Start all** shows only when a server is in maintenance. It starts all servers that do not run, one after another.
This includes a server that is down without maintenance.

.. _web-config-notice:

Changed configuration
~~~~~~~~~~~~~~~~~~~~~

The dashboard shows a notice when the configuration changed and is not applied yet. ``dzo serve``
compares the host checkout (``paths.site``) with the configuration that it loaded. It also checks
what ``dzo units sync`` would change. The notice lists those files and units.

You see only the files of the instances that you can see. ``and others`` or ``files of other
servers`` stands for the rest. If the configuration has an error, the notice shows it. How much of
the error you see depends on your role (see :ref:`config-routes`).

The notice lists up to 8 changed files. It folds the rest into an ``N more`` expander. A change that
somebody pushed to ``site.remote`` without a pull on the host does not trigger this notice. It appears
in the box **Fetch and apply** on the **Settings** page (:ref:`web-settings-behind`).

.. figure:: images/config-notice.webp
   :alt: The changed configuration notice on the dashboard listing changed files and the Apply button

   The changed configuration notice on the dashboard.

**Apply** needs the ``admin`` role on every instance (``*``). It runs ``dzo units sync``
(``dzo-apply@site.service``) on ``paths.site``. That writes the units and the timers, and reloads
``dzo serve``. **Apply** does not run ``dzo site pull``, and it does not restart a server. A server
with a mod that is not downloaded yet keeps the unit it runs, with its old mod list, until a restart.
Run ``dzo mod update <name>`` and restart that server for it (see :doc:`mods-and-updates`).

You cannot apply a configuration that has an error. If an apply fails, the notice shows its output
(see :ref:`config-routes`). The notice refreshes itself and goes away when nothing is left to apply.

An apply that ends with warnings, for example because of a mod that is not downloaded, is a success.
The web interface does not show ``last.output`` then. Read it with ``GET /api/v1/config/state`` or in
``journalctl --user -u dzo-apply@site``.

Against an older ``dzo serve`` without ``/config/state``, the web interface omits the notice.

.. _web-settings:

The mods of a server
--------------------

The tab **Settings** of a server shows its mods. Below them it shows its times (see
:ref:`web-settings-times`). The tab needs the role ``operator`` and above. To change anything you also
need ``config.edit``: that is an admin on every instance (``*``). Everyone else reads the page, and
one line says who can change it. The tab is not there when ``dzo serve`` is older than this page: such
a serve has no routes for the settings, so update it.

The heading says how many mods are on and how many are off, for example ``29 on, 7 off``. The number
before a mod is its place in the load order of the server. Only a mod that is on has a place, and the
places count again as rows move or switch. A row shows:

* the name: the comment in the file, else the title from Steam, else the ID;
* the ID as a link to the Steam Workshop, which opens in a new tab. A mod of the repository says ``in the
  repository`` instead;
* ``server only`` for a mod that the players do not download, ``debug client`` for a local client mod;
* ``from the next start`` when the file lists the mod and the running server does not have it yet.
  ``still loaded until the next start`` says that the server runs a mod that the file no longer lists.

.. figure:: images/settings-mods.webp
   :alt: The Settings tab of a server showing its mod list, load order and Add mod button

   The mod list on the Settings tab.

.. note::

   A change on this page is not saved by itself. The bar at the bottom of the window says how many
   changes wait, for example ``3 changes, not saved``. The bar goes away when nothing differs from the
   configuration any more, also when you move a row and move it back. **Review…** is the way from the
   bar to a save (see :ref:`web-settings-save`).

   **Discard** loads the page again and throws the changes away, without asking. A page with changes
   asks before it goes, also when you close the tab. The question is the one of the browser, which
   waits for your answer.

How to change the list
~~~~~~~~~~~~~~~~~~~~~~

**Move a row** with the grip at its left, by dragging it. By keyboard and on a phone, use the two
buttons of the row. The accessible names are ``Move <name> up`` and ``Move <name> down``. The first
row cannot move up, and the last one cannot move down. The focus stays on the button that you used, or
on the other one when it is at the end now.

**Switch a mod off or on** with the switch of its row. A mod that is off stays where it is in the
list: it keeps its line in the file, commented out.

**Remove a row** with the bin at its right. The row stays in its place and says ``<name> will be
removed``, with **Undo**. A mod that you added goes at once. Everything is only in the page until
somebody saves it.

**Add a mod** with **Add mod…**. Type the ID of a workshop item or a link to it, then press Enter or
**Look up**. The dialog shows the title, the size and the last update of the item. It asks ``Players
need it too`` or ``Server only``; choose ``Server only`` only for a mod that the players do not
download.

An item that Steam does not list can still be added: type its name, which becomes the comment of the
line in the file. Below that, **Or from the repository** adds a local mod. That is a mod of the site
repository, from ``localmods/`` or from ``local_mods:`` in ``site.yaml``. Those are server mods.

A mod that the list already has, on or off, is not added twice: the dialog closes and the page shows
that row. The same holds for one that you just added. A value that is no ID and no link to the
workshop is refused at the field, before dzo asks Steam.

.. _web-settings-save:

Review and save
~~~~~~~~~~~~~~~

**Review…** in the bar posts the changes to ``dzo serve``. The answer says what a save would do; the
review writes nothing. The changes stay in the page behind the dialog, so **Back** or ``Esc`` goes
back to editing with everything as it was. While the answer comes, the button is disabled and says
``Comparing with the repository…``.

The dialog shows, in this order:

* warnings first, for example that the items of a mod disappear from the world at the next start. They are no error;
* what the change does and when, for example ``alpha: at the next start, scheduled 18:00``. The time is the one
  of the start that takes the change. A restart that counts down takes the change at its own time, before the
  timer fires. While a stop runs, or the server is in maintenance, no time is named. When the same save changes
  the restart times that count for a server, the text says only ``at the next start``: the timer still holds the
  old times until the save is applied;
* the lines that the save would change in each file, with ``+`` and ``-`` before them. A long line wraps; the sign is
  a character, so the lines read without a colour too;
* ``The same mod is also on:`` with a box per server that has that mod. A ticked box takes the same change along, and
  the dialog then holds the lines and the effects of that server too;
* ``These commits come along:`` for what other people committed since the page was made. A save brings them along;
* the message of the commit, in a field of 3 lines, which ``dzo serve`` proposes. Change it if you like, up to
  2000 bytes. ``Enter`` writes a line, and ``Tab`` goes on to **Save**. dzo adds a paragraph that says the change
  came from the web interface;
* **Save** and **Back**.

.. figure:: images/settings-review.webp
   :alt: The Review dialog showing the YAML diff, download size, shared server check and commit message

   Reviewing a change before saving.

When a value of the times cannot be read, the dialog holds no **Save**. It says what is wrong with
the value, names its setting, and offers **Go to <label>**. That closes the dialog and puts the
cursor in that field. The changes on the page stay.

.. _web-settings-save-what:

What a save does
~~~~~~~~~~~~~~~~

A save runs on the host in this order, and the page says which phase runs now:

#. ``Fetching the repository``: the branch is fetched, and the changes are written on its newest commit.
#. ``Downloading 2 of 3: NAME``: the save downloads the mods that it adds or switches on, one at a time.
   It also downloads every mod that a server in the edited site lists and the host lacks. A missing
   local mod is imported the same way. A second save waits for the download of the first, and says
   ``Waiting for another Steam download, then 2 of 3: NAME``.
#. ``Checking the configuration of all servers``: the whole site is checked, as a restart from the web interface
   checks it (see :doc:`configuration`).
#. ``Saving to the repository``: the commit is written and pushed to ``site.remote``.
#. ``Bringing it to the servers``: the checkout of the servers takes the commit, and their systemd units are written.

Nothing is changed before the push. A save that fails before it says ``The save failed. Nothing was
changed.``, with the error below. :doc:`troubleshooting` names the usual causes. A save can also fail
after the push. The text then says what the
servers got: ``Saved as 1a2b3c4 in the repository, but the servers do not have it yet`` or ``Saved as
1a2b3c4, but it could not be applied on the servers``.

A save that ends well says ``Saved as 1a2b3c4, and the servers have it``. A save can also commit
nothing of its own, for example one that only brings a commit of somebody else to the servers. It
says ``The servers have the newest commit of the repository``. A push of somebody else in the
meantime makes dzo try again on the new commit. The text then says ``somebody else pushed in the
meantime, second try``.

The state of a save stands at the top of the **Settings** page, for people with ``config.edit``. It
says who began it and since when, for example ``Bernd, since 18:02``. dzo asks for it again every 2
seconds only while a save runs: a page without one brings no timer. **Cancel** stops a save until it
begins to push. There is no question and no undo: a cancelled save says ``The save was cancelled.
Nothing was changed.``

An ended save stays on the page for 10 minutes, and a failed one for a day. It also stays while the
servers lack a commit that is already in the repository. When a save that you watch ends, the page
loads itself again, which shows the new list as the file has it now. If you changed the page in the
meantime, it stays, and the state says ``Load the page again to see the new state.``

.. _web-settings-save-after:

After a save
~~~~~~~~~~~~

When the saved list is not the one that the servers run, the page says ``The new list counts from
the next start``. It offers **Restart…** with the dialog of the restarts, or **Start** when the server
is down. The text also names the time of that start. A restart that counts down takes the list at its
own time, before the timer fires. While a stop runs, or while the server is in maintenance, the text
names no time. What the instance bar does not offer is not offered here either. A save for more than
one server names the others, each a link to their settings.

A save that changes only the times says nothing about the next start. It writes the units of the
servers too, so a new schedule counts at once. ``updates.check_interval`` and
``updates.restart_minute`` update ``dzo-update-check.timer`` at once, when the units are written. A
new countdown setting does not change a countdown that already runs. A new ``updates`` key counts at
the next check (:doc:`configuration`).

A save that failed or was cancelled before it pushed offers **Open these changes again**. It loads
the settings page of the server of its first change with ``?again=<id>``, and the page then holds the
changes as you made them. **Review…** and **Save** work as before then. What the list no longer takes
over is named above the list, for example ``Not taken over, because the list changed: Early Winter``.
A change for another server is not taken over: tick it again in the review.

.. _web-settings-conflict:

Somebody changed the list in the meantime
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

When the file changed since the page was made, the review does not show a **Save**. It says who
changed it, for example ``Rita changed this list on 24 December, 17:40: Winter comes to Livonia``. It
shows ``In the repository now`` and ``Your change`` as lines. **Load the current state** is the way
on: it loads the page again, which is the list of the repository now. The text says that the changes
on this page are lost. Make them again on that list.

While another person's save runs, the review says ``NAME is saving since 18:02. You can go on editing
and save after that.`` It holds no **Save**.

.. _web-settings-behind:

Changes in the repository that the servers do not have
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

A box above the list says ``3 changes in the repository are not on the servers yet``. It shows the
author, the subject and the time of each commit (10 of them, then ``and 4 more``). **Fetch and apply**
is the save that writes nothing. It takes the commit that the page shows and brings it to the
servers, and then the box is gone.

While you have unsaved changes the button is disabled and says ``Your save brings them along.``,
because a save pushes on top of those commits. The box is not there while a save runs, or when the
page is blocked (see :ref:`web-settings-blocked`). A refusal of that save opens the dialog of the
review, as every save does (see :ref:`web-settings-conflict`).

.. _web-settings-blocked:

Why the list cannot be changed
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

A box above the list says why nobody can change the list here. Its text comes from ``dzo serve``, and
it names the files, commits and commands. Solve the reason on the host of ``dzo serve``:

.. list-table::
   :header-rows: 1
   :widths: 35 65

   * - Title of the box
     - What to do
   * - ``Editing is switched off``
     - ``site.auto_push`` is ``false`` in ``config.yaml``. Set it to ``true``, and load the
       page again (see :doc:`configuration`)
   * - ``This installation has no site repository to save to``
     - ``site.remote`` is not set. A save has to push the commit somewhere, so set the remote of the site repository
       and restart ``dzo serve``
   * - ``The site on the host has changes that are not in git``
     - The reason names the files. Commit them on the host, with ``dzo site commit -m "..." --push`` or with git
   * - ``The site on the host has commits that are not pushed``
     - The reason names the commits. Push them: ``dzo site commit -m "..." --push`` pushes commits that exist already
   * - ``The site on the host and the repository went separate ways``
     - Only git by hand helps here. Merge or rebase the two, then push
   * - ``The repository does not answer``
     - Check the network and the address of ``site.remote``, and whether the credentials of the host are still good
   * - ``The settings cannot be changed here at the moment``
     - This ``dzo web`` does not know the reason that ``dzo serve`` gave: it is newer. The list can be changed
       on the host

:doc:`troubleshooting` has the commands that solve these reasons on the host.

A box titled ``Not everything could be read`` is a warning. dzo cannot read some of the settings, and
a change to those would be a guess. The list itself can be changed when the box is a warning.

.. note::

   The list is one line per mod in ``instances/<server>/instance.yaml`` (see :doc:`mods-and-updates`). A list that
   the web interface cannot change safely, for example one in a single line, is only read here: the page says
   ``This list can only be changed in git``.

.. _web-settings-times:

The times of a server
---------------------

Below the mods the page shows when a server restarts and what it does with a mod update. It needs
the role ``operator`` and above; a change needs ``config.edit``. The heading is **Restarts and
updates**. Below it the page names the clock that counts: ``Times are those of the host,
Europe/Berlin (CET).`` The keys are the ones of ``updates`` and ``restarts`` in
:doc:`configuration`.

.. figure:: images/settings-times.webp
   :alt: The Restarts and updates settings of a server with schedule, countdowns and quiet hours

   Restart and update times on the Settings tab.

The group **Scheduled restarts** holds ``restarts.schedule`` and ``restarts.announce``. The group
**Restarts for mod updates** holds ``updates.policy``, the quiet hours (see
:ref:`web-settings-quiet`), ``updates.min_restart_interval`` and ``updates.restart_announce``.

**More settings** is folded away. It holds ``updates.window``, ``updates.check_interval``,
``updates.batch_delay``, ``updates.max_delay``, ``updates.restart_minute``,
``updates.apply_with_scheduled_restart`` and the 2 messages of the countdowns. It opens by itself when
the server has one of those values of its own. It also opens when the file holds a value that dzo
cannot read.

A line has its label at the left. At the right it has one sentence that says what the value does,
then the value and the buttons of the value on one line. The value says where it comes from:

* ``18:00, own value``: the server says it in ``instances/<server>/instance.yaml``;
* ``18:00, from the site defaults``: ``defaults:`` of ``site.yaml`` says it (see :ref:`web-settings-defaults`);
* ``18:00, the default of dzo``: neither says anything, and this is what dzo does;
* ``not set``: the value stays empty, for example no scheduled restart.

**Change** puts the field of the value in place of the value, and the text of the value goes away.
The field says the same, and the text would be wrong as soon as somebody types. **Use the default
(18:00)** takes the value of the server out again. Then the site defaults count, and the default of
dzo when the site says nothing. It says which value comes back, and **Change** then brings back what
you had.

A value that dzo reads as *not set* is refused while the site defaults set that key: the site would
win and the change would be lost. Such values are ``0`` minutes, ``0s`` durations, ``false`` for
``updates.apply_with_scheduled_restart``, and empty text or policy. The review names the value of the
site defaults. Use that value, or one that dzo does not read as *not set*.

A countdown is one line with one **Change**: ``30 minutes, nobody can join from 10, players leave at
1, own value``, or ``none, the default of dzo``. **Change** shows its 3 numbers side by side, each
with its label: ``Countdown``, ``Lock`` and ``Kick``. A number that somebody types becomes a value of
the server. A number that is back at what the page showed stays at the default. **Use the default**
puts all 3 back.

The ways of a countdown (``ways``) are not on the page: the line says that they are set in git. The
bar counts a countdown once, whatever of its numbers changed.

A value that dzo cannot read stays as the file writes it, and its line says what is wrong with it.
An example is ``18-24`` in place of ``18:00-24:00``; the line also says that dzo keeps the value of
the file until somebody changes it. Every other change on the page stays, and a save of it is refused
(see :ref:`web-settings-save`).

A value that a person leaves as the page showed it is no change, also when somebody else changed the
file in the meantime. The page compares the values with the ones that it rendered, not with the file.
A text that reads the same in another form, ``90m`` for ``1h30m``, counts as a change on the page
until the review is asked. The review then holds no edit, and says ``There is nothing to save: the
page says the same as the repository.`` with **Back** only.

A value that the person changed goes to ``dzo serve`` as a change of that value. A file that somebody
else changed in the meantime is a conflict (see :ref:`web-settings-conflict`).

.. _web-settings-quiet:

The quiet hours
~~~~~~~~~~~~~~~

The quiet hours are one setting with up to 3 choices. "No quiet hours", the ranges of the server and
the ranges of the site defaults are 3 different things:

* **No update restarts at these times**, with one field per range: this is the value of the server. A
  range is ``HH:MM-HH:MM`` in the clock of the host, the start included and the end not. A range whose
  end is not after its start goes over midnight, and ``24:00`` is the end of the day. **Add a time**
  adds a field; the cross at a field takes it away.
* **No quiet hours**: the server has none, also when the site defaults have some.
* **As the site defaults: 20:00-23:00**: the ranges of the site defaults count, and the server has no
  line of its own. This choice is there only when the site defaults have quiet hours.

A server with ranges of its own that chooses **No quiet hours** keeps them. The line says ``Switched
off: 20:00-23:00`` with **Switch on again**, and that button brings the same ranges back, as they
were.

.. _web-settings-defaults:

The site defaults
-----------------

The page without a server is **Site defaults**, at ``/b/<installation>/settings``. It needs
``config.edit``. Its values count for every server that does not say something else itself
(``defaults:`` in :doc:`configuration`). The page has no mods.

A value on it says where it comes from. ``auto, the default of dzo`` means that ``site.yaml`` says
nothing about that key. ``auto, own value`` means that it does, because every value of this page is a
value of ``site.yaml``. The quiet hours have 2 choices here: no quiet hours, and the ranges of
``site.yaml``.

.. figure:: images/site-defaults.webp
   :alt: The Site defaults page showing site-wide restart schedules, countdowns and quiet hours

   The Site defaults page.

**Site defaults** on the page of a server, and **Settings** on the dashboard beside **Start all** and
**Stop all…**, are the two ways to this page. **Site defaults** shows only to a person who can edit
that page. **Settings** on the dashboard shows for any ``admin`` on ``*`` (``config.edit``). The bar,
the review and the save work as on the page of a server.

The review shows the lines of ``site.yaml``, under the title ``site defaults (site.yaml)``. It also
says what the change does, for example ``at the next update check``. It names no server: a server
that says something of its own keeps it, and the new default counts for the servers that say nothing.
An ended save of this page gives the page of the site defaults back. **Open these changes again**
after a save that failed does the same.

Pages
-----

Dashboard
   The instances of the installation. The page shows the dzo-admin connection state, the world,
   the in-game time (sun or moon) and the players online. It also shows the vehicles, how long the
   game server has been up and the version of the dzo-admin mod. A second line below each instance shows its
   restarts: the time, the reason, the countdown and the mod updates that wait (see :ref:`web-restarts`). It also
   shows them when the mod is not connected. The page refreshes itself every 5 seconds. On a phone the table keeps
   the instance, the state, the players and the restarts. The
   map icon after an instance's name opens its map. The buttons for the restarts are described in
   :ref:`web-restart-buttons`, the notice above the table in :ref:`web-config-notice`.

Instance
   The page starts with the restarts of the server (see :ref:`web-restarts`) and their buttons. Below them it shows three things. Broadcast message is one: you can send to everyone, by chat colour,
   on screen or with RCon ``say``. When ``dzo-admin`` reports DayZ Expansion, you can also send it
   as an Expansion notification of a type you pick, with an optional title and duration. The player
   list (refreshed every 5 seconds) is another: it has a panel of actions per player. The actions
   are message, teleport to coordinates or to another player, heal, fix gear and kick with a reason.
   You can also kill after a confirmation and give item with a search over the server's item
   classes. The vehicle list with repair (everything, or only body, parts,
   wheels, fuel or missing parts), flip and delete is the third. Moving a
   vehicle is on the map. A vehicle with players inside cannot be deleted: its panel shows a disabled
   Delete button and the reason, because the game server crashes about 19 seconds after it deletes a
   vehicle that a player sits in (DayZ issue `DZG-3111
   <https://report.bistudio.com/issues/DZG-3111>`_, to be fixed in DayZ). The same holds on the map. The
   actions open directly under the player or vehicle they apply to. An open panel stays while the list
   refreshes: the refresh waits for it, and one that was already on its way is dropped. The same applies
   while a panel loads.

   The address of the page can name one vehicle: ``#vehicle-<id>`` opens the list at that vehicle. The
   page scrolls to the row, highlights it for a few seconds and opens its actions. The vehicle menu of
   the map has this link (see :doc:`admin-map`). When the list does not report the vehicle, the page
   shows the note ``This vehicle is no longer reported.``

   The vehicle list also shows who drove each vehicle last. The name
   links to that player, and the Steam ID is in the tooltip. It shows the
   time as "3d 0h ago" with the exact time (UTC) in the tooltip. Only the driver's
   seat counts, passengers do not. A vehicle nobody has been seen driving since dzo first saw it reads "not since" and that
   date (the day dzo first saw the vehicle). This needs a ``dzo-admin`` that reports drivers, and the column is
   empty without a record database. The position links to the map, which
   opens zoomed in on the vehicle
   with the class as the label. After the class, the label shows the owner (the Expansion keychain)
   and the last driver when they are known, for example
   ``Offroad_02 (owner Bob, last driver Dora)``. Owner and last driver are named apart, also when they are the same person.

   .. figure:: images/vehicles.webp
      :alt: The vehicle table and the vehicles in the Expansion garage

      The vehicles of an instance, and those in the garage of DayZ Expansion.

   Click a column header to sort a table in the browser. A second click on the same header reverses
   the order. Until you click a header, the vehicle table sorts by owner, then class, and the player
   and base tables sort by name. The table of stored vehicles sorts by class. Each table keeps the
   chosen order when it refreshes. Sorting the stored table does not sort the vehicle table.

   The player table sorts by Name, Health and Ping. The vehicle table sorts by Class, Kind, Health,
   Fuel, Owner, Last driver, Last driven and Crew. The base table sorts by Name, Player, When, Kind
   and State. The table of stored vehicles sorts by Class, Position, Stored by, Owners and Note.
   Its Position column sorts by X, then by Z, as numbers. Position does not sort in the player,
   vehicle and base tables, and the Actions column does not sort in any table.

   "Last driven" sorts by the time of the drive. A vehicle with "not since" has no drive, so it sorts
   as older than every driven vehicle. The "not since" vehicles sort among themselves by the date dzo
   first saw them. A vehicle with "-" has no record and sorts first in ascending order.

   Vehicles in the virtual garage of DayZ Expansion are not in the world. The list shows them apart,
   under **Stored in the Expansion garage**: class, position with the map link, stored by, owners and
   a note. The garage knows players by their BI GUID (the hashed Steam ID the game
   reports, not a Steam ID). Dzo therefore resolves them against the player database. "Stored
   by" and the owners show
   the player's name and
   link to the player's page (the GUID is in the tooltip). You can then act on them - message, kick, ban.
   A GUID of no known player reads ``unknown`` with the GUID in the tooltip. A garage owner is always
   connected to the server that keeps the garage, so this means a wiped or foreign database. The garage
   of a territory shows ``territory #<id>`` instead of a player. The position link opens the map on the
   stored position, with ``<class> (stored by <player>)`` as the label and that one vehicle as a marker.
   Otherwise, the map does not draw stored vehicles. A vehicle whose entity-storage file is missing
   can never come back; its note says ``no storage file``. The **Actions** button opens the vehicle
   panel. For a stored vehicle, it offers two forms to people who can teleport players. **Retrieve**
   takes the vehicle out of the garage and places it at an x/z position, standing on the ground
   there. The owners who are online are told in-game. **Move spawn point** changes where the vehicle
   comes back when an owner retrieves it. The vehicle stays in the
   garage, and its entry keeps the height of the ground. It then comes back standing on
   the ground, not in the air. The map marker of the position link offers the same two actions in
   its menu. The menu has **Retrieve to coordinates…** and **Move spawn point to coordinates…**
   beside **Remove marker**. You can also drag the marker to move the spawn point (see the Map
   page). The
   panel forms, the map menu and the drag call the same two actions, so all need the teleport
   permission. A viewer sees only **Remove marker** there. Both actions need a ``dzo-admin`` that
   reports the Expansion garage
   (the ``garage`` feature). With an
   older one the API refuses with ``the dzo-admin mod of this instance does not report the garage; update
   it`` (see :doc:`api`).

   DayZ Expansion can lock a vehicle and pair a key with it. When the ``dzo-admin`` mod reports the
   ``vehicle_keys`` feature (0.12.0 or newer, with the Expansion Vehicles module), the vehicle table marks
   a locked vehicle. A lock icon follows the owner's name, and its tooltip says ``Locked``. The panel of a
   live vehicle with a lock, a key or an owner shows a **Key** group. It reads ``Locked`` or ``Unlocked``,
   then ``key paired`` or ``no key``.

   The Key group offers two actions to people with the ``vehicle.delete`` permission: **Unlock…** and
   **Unregister key…**. Unlock opens the vehicle for everyone; the owner's key still locks it again.
   Unregister key unpairs the key and removes the lock. Both actions take protection away from the owner,
   so neither sends with one click.

   The button opens a box (the *arm step*): a second, deliberate click with the consequence in view. The
   box names the owner and says what happens. Then click **Unlock now** or **Unregister key now** to send
   the command. **Keep locked** and **Keep the key** close the box again. Nothing leaves the browser
   before that second click. The box is a ``<details>`` element: it opens with the keyboard too, and it
   needs no browser dialog.

   A covered vehicle has one action only. Its panel names the class under the cover and offers
   **Uncover** to people with the ``vehicle.repair`` permission. Uncover takes the cover off. The vehicle
   then gets a new id. When the uncover went through, the panel closes, the message of the page names the
   new id, and the list shows the vehicle at once. When it failed, the panel stays open and says why.
   This needs dzo-admin 0.13.2: an older mod reports the vehicle up to ``vehicles_s`` seconds later.

   These three actions need a ``dzo-admin`` that reports the ``vehicle_keys`` feature. With an older mod
   the panel shows no Key group and no Uncover, and the API refuses with ``the dzo-admin mod of this
   instance does not report vehicle keys; update it or load the Expansion module`` (see :doc:`api`).

   A vehicle that is more than 0.5 m below the ground surface is *under the map*: the players
   cannot reach it. dzo shows such a vehicle in a warning above the vehicle table. The warning reads
   ``N vehicles are under the map`` and lists each vehicle with its class, its kind, its crew and its
   position. The position links to the map. **Flip upright** lifts the vehicle to the surface. The
   button asks first, because it also lifts a vehicle that is parked in a bunker or a cave. Every role
   sees the warning; the button needs the ``vehicle.repair`` permission. The vehicle stays in the
   table, marked ``(under ground)``. A vehicle under a cover or in the Expansion garage is not in the
   warning: where Expansion put it is where it belongs. dzo cannot tell a vehicle in a bunker or a
   cave from a vehicle under the map, so the warning can list a vehicle that is not under the map.
   After a flip, the warning can stay for a short time. This does not mean that the flip failed. The mod
   reports the vehicles with the result of a vehicle command, and otherwise every ``vehicles_s`` seconds
   (60 by default, see :doc:`admin-map`), not at every sync. Before dzo-admin 0.13.2 it reported them only
   every ``vehicles_s`` seconds. The page then refreshes the list within 15 seconds, but not while the panel of a row is
   open. This needs a ``dzo-admin``
   that reports the ``underground`` field (0.13.1 or newer). An older mod reports no vehicle under the
   map, so the warning never shows.

   **Clean up** sits above the vehicle list. People who can delete vehicles see the button; a viewer
   sees no button and the two routes answer ``403``. The button deletes the vehicles nobody has driven
   for a chosen time, in two steps. First, you choose the threshold: 2 weeks
   (14 days), 1 month (30), 2 months (60) or a number of days from 1 to 3650. Anything else shows
   ``days must be a whole number from 1 to 3650``. The preview then lists, oldest first, the vehicles
   with no one inside that were last driven longer ago than that. Each row shows class, kind,
   position with the map link, last driver, last driven and health. A vehicle never
   seen driven counts from the day dzo first saw it. Vehicles with crew inside, covered and
   garage-stored Expansion vehicles are never listed and never deleted. With no match the page says ``No
   vehicle has gone unused for N days.``. The page adds
   ``dzo has been tracking vehicles on this instance only since <date>; no vehicle can be older
   than that yet.`` when dzo has tracked the instance for less than N days. Second, ``Delete N
   vehicles`` asks once more in a
   browser dialog (``This cannot be undone.``) and sends exactly the previewed vehicles. It sends at
   most 500 per cleanup: when more match, the preview lists the 500 longest unused
   and says how many match in all. The cleanup then runs again for the rest.

   The API checks every one again at that moment: a vehicle driven or boarded since the preview is
   skipped. The API sends the others to the game, and the page waits for the
   mod's answer (up to 25 seconds). The result reads ``Deleted N vehicles; skipped M:``
   followed by each skipped vehicle with its reason: N counts the vehicles the mod confirmed. A
   vehicle the mod refused is listed with the mod's message.
   Vehicles the mod did not answer for in time are listed apart, under ``No answer yet for K, the mod
   may still delete them; reload the vehicle list to see:``. Their deletes stay
   queued, so the vehicle list shows later whether they are gone.
   Deletions never use ``force``: a vehicle with crew inside is never deleted. Every vehicle writes an audit entry
   (``vehicle_delete``, detail ``cleanup: not driven for N days``; see :doc:`api`). The step needs a
   ``dzo-admin`` that reports drivers (0.8.0). With an older mod the page shows the API's refusal
   instead of a list, because every vehicle
   would look unused.

   With a ``dzo-admin`` that reports Expansion (the ``expansion`` feature) the step also offers an
   owner: **all** (the default), **only owned** or **only unowned**. Owned means that the Expansion
   keychain of the vehicle has an owner, unowned that it has none. The choice filters the preview, and
   the confirm form carries it, so a confirm checks the vehicles against the ownership of the preview.
   A vehicle that got an owner between preview and confirm is skipped with ``owner changed``. Any other
   value than these three shows ``owner must be all, owned or unowned``. Without Expansion the choice is
   absent, because no vehicle has an owner then; a request that carries an owner anyway reaches the
   API.

   The **Bases** section is below the vehicle list and refreshes every 15 seconds. It has one row per
   territory flag and per rebuilt house. Wells and tunnel entrances are not bases. The columns are
   Name, Player, When, Kind, Position and State. Only the roles that see the operator markers see
   this section: the ``operator`` role and up. A viewer sees no section, and the section's address
   answers with an empty list for a viewer.

   The name of a flag with an Expansion territory is the name of that territory. A flag without one
   reads ``Flag``. A house inside a territory takes the name of that territory, and a house outside
   every territory its class name, for example ``Land_House_1W01``. When two territories overlap, the
   nearer one counts.

   The Player column shows one player, in this order:

   * the owner of the territory, marked ``(owner)`` (a territory flag only),
   * else the player who built the flag,
   * else the player who last built or repaired a part of the house, marked ``(built)`` or
     ``(repaired)``.

   A house never shows its builder. The When column of a house is the time of its last work, so the
   Player column shows the player of that work. A flag without a territory shows the player who built
   it.

   A name links to the player's page, as everywhere else. The tooltip holds the BI GUID or the Steam
   ID. An owner that dzo does not know shows the name the mod reports, without a link, and the BI GUID
   in the tooltip. ``unknown`` means that dzo has no record of the object: either dzo did not see it
   since a ``dzo-admin`` with the ``builders`` feature reported builders (0.9.0), or it never saw a
   build or a repair of it. The builder of a territory flag stays in the record and in the API, but
   the table shows the owner instead.

   When is the time a flag was built, and for a house the time a part of it was last built or
   repaired. It reads ``3d 0h ago`` with the exact time (UTC) in the tooltip. The position links to the
   map, which opens on the base with its name as the label. Kind is ``flag`` or ``house`` with an icon.

   State is what the map also shows. A flag reads ``refresher 8h 12m`` (the time the refresher has
   left) or ``refresher expired``. While a base destroy runs, the state starts with
   ``destroying, 24 left``: the objects the mod still has to delete (see below). A house reads its
   parts, ``parts 3/7``, then ``decays in 2d 3h`` (the time until decay wears the first part down),
   ``decay off`` or ``worn down``. A row without a state reads ``-``.

   .. figure:: images/bases.webp
      :alt: The bases table with the open panel of a territory flag

      The bases of an instance, with the panel of a flag open.

   The section needs a ``dzo-admin`` that marks the flags, the territories and the rebuilt houses, and
   that reports builders (0.9.0). Without the records the rows show ``unknown`` and no time.

   .. figure:: images/players.webp
      :alt: The player table with the open panel of a player

      The players of an instance, with the panel of one player open.

   Banning is a link
   in the panel to the ban form with the player filled in. Hover over a player's name (or tap its
   ``i`` button on a phone). You see the Steam ID, the ping and, with the ``player.ip``
   permission (operators and admins), the address the player is connected from now. The history of
   addresses is not shown there; it needs ``ip.history`` (:doc:`moderation`). The country flag before a
   name and the country in that info come from the GeoIP databases (:doc:`geoip`). With ``player.ip``
   the info also shows the city,
   the approximate location and the provider. The
   panel's ``Profile`` button opens the player's page (see Players below). The panel shows the
   verdicts of BattlEye, Steam and our bans in one line before you act. A player who is flagged has
   a red marker after the name in the player table. The flag is a BattlEye global ban, a Steam ban
   or a ban of ours. The player table has no Steam ID column; the
   panel shows it. The position of a player links the map of the instance, opened on that player. A
   map marker button in the last cell does the same. A phone needs the button, because the table hides
   the position there. See :doc:`admin-map`, "Links to a player". On a phone the table shows only the
   name, the health and the actions.

Groups, factions and territories of a player
   These controls need a ``dzo-admin`` 0.11.0 or newer that reports the feature, and DayZ Expansion with
   the matching module. Each one shows only when the mod of the instance reports it. An older mod, or an
   instance without the module, has no column and no control.

   The player table gets up to three columns. **Group** shows the name of the Expansion group of the
   player, with ``(owner)`` for its owner, and ``-`` for a player in no group (module Groups).
   **Faction** shows the Expansion AI faction (module AI), and ``-`` for none. **Territories** lists
   the territories the player belongs to (module Base Building). This column needs a role that sees the territory flags (operator or admin); a viewer sees no Territories column and no territory section, because the flags are hidden from that role. A name opens the panel of its flag
   under the row, as the Actions button of the Bases list does; the tooltip shows the rank.

   The panel of a player has one section for each module, for a person who may edit:

   * **Group**: a select with every group of the instance, sorted by name, and **No group**. It starts
     on the group of the player. The **Move** button needs the permission ``group.edit`` (operators and
     admins).
   * **Faction**: a select with the factions of the instance, sorted by name, and **No faction**. It
     starts on the faction of the player. The **Set** button needs ``faction.edit`` (operators and
     admins). The section shows only when the mod reports a faction for that player.
   * **Territories**: the territories of the player with the rank, such as ``Camp (member)``. A
     **Remove** button takes the player out of a territory, except one the player owns. The **Join**
     select lists the other territories; the **Add** button makes the player a plain member of the one
     you pick. Both use the member endpoints of the base panel and need ``territory.edit``.

   Nothing changes by accident. The button of a select stays disabled until the selection differs from
   the value the panel showed. The confirmation names both values, for example ``Move Alice from Wolves
   to No group?``. The form also sends the value the panel showed, as a hidden ``expect`` field. For a faction, ``expect`` may be empty, because an empty value there means "no faction"; every other field must be present and not empty. The API
   and the mod compare it with the live value before they write anything. When the group or faction
   changed in the game since the panel opened, the mod refuses with ``group changed meanwhile`` or
   ``faction changed meanwhile`` and changes nothing. A form that arrives without a field, or with an
   empty one, is refused with ``missing <field>``, and the request never reaches the API. The choice
   **No group** is the value ``-1`` and **No faction** is the value ``none``. Only these exact values
   mean "none".

   The player must be online. A player who left between the render and the submit gets ``player not
   online``. The mod can also refuse with ``group not found``, ``group is full``, ``the player owns
   their group`` (the owner of a group cannot move to another group or out of it), ``unknown
   faction``, ``the player leads other group members`` (the choice **No faction** is refused for a
   player whose AI group has other members) and ``no change``. Setting a faction on a player who leads an AI
   group changes the faction of the whole group, as in Expansion and COT.
   The refusal shows as the text of the flash box of the panel. The panel shows the state of the render;
   open it again to see the new state.

The panel of a base
   A flag row has an **Actions** button. It opens a panel under the row, as the player table does. A
   house has no panel. The panel needs a ``dzo-admin`` that reports base actions (0.10.0); an older mod
   answers every action with ``the dzo-admin mod of this instance does not report base actions; update
   it``.

   The panel of a flag with an Expansion territory lists the members of that territory: the name, the
   rank (``owner``, ``moderator`` or ``member``) and, where the person may edit members, a **Remove**
   button for every member but the owner. A name links to the player page when dzo knows the Steam ID.
   A member dzo does not know keeps the name the mod reports, with the BI GUID as the tooltip.
   Expansion keeps the members by BI GUID; the panel shows the player behind it.

   The member form adds one player as a plain member. Type the Steam ID, or tap the name of an online
   player to fill it in. dzo derives the BI GUID from the Steam ID and names the member with the name
   of the player database. A player who is already a member is refused with ``already a member``. A
   removed player who is online keeps the territory until they reconnect, because Expansion sends a
   membership update only on connect.

   The **Owner** section changes the owner of the territory. It shows for a person with
   ``territory.edit`` when the mod reports ``territory_owner`` and the territory has an owner. Pick the
   new owner in the select. It lists the players who are online, except the owner. The new owner must be
   online; the old owner can be offline. The **Change owner** button stays disabled until you pick a
   player, and the confirmation says ``Change the owner of Bob's Keep from Robert to Dora?``. The old
   owner becomes a plain member of the territory. The form sends the BI GUID of the owner the panel
   showed as ``expect``. When the owner changed in the game since then, the mod refuses with ``owner
   changed meanwhile``. The mod also refuses with ``flag not found``, ``flag has no territory``,
   ``new owner not online`` and ``no change``.

   A flag without an Expansion territory has no members: vanilla knows no memberships. The panel says
   so, and shows the other buttons all the same.

   **Raise flag** fills the refresher timer of the flag, as the menu of the flag on the map does.

   **Charge codelocks** sets the battery of every vanilla ``DigitalCodeLock`` inside the radius of the
   flag to full. The radius is the size of the territory, or for a flag without one the radius the
   game itself uses for a refresher, 60 m; the panel shows it. The battery in the slot ``BatteryD`` or
   ``Battery9V`` of the lock is filled. A codelock without a battery gets none, and the answer counts
   them: ``charged 3 batteries; 1 codelocks without battery``. Expansion's own code lock has no battery
   and stays as it is. The same action is *Charge codelocks* in the menu of the flag on the map.

   **Destroy…** opens a dialog that names what goes. Type the name of the territory (or, for a flag
   without a territory, the id of the flag, ``f1.2.3.4``) to enable its button. A typo keeps it
   disabled: the name must match exactly, in the same case. The API checks the name a second time and
   the mod a third time, so a typed name that does not match destroys nothing. The mod then deletes
   everything inside the radius of the flag, in batches of 20 objects per second, and the flag last:

   * base parts: fences, watchtowers, walls and floors of Expansion, and the flag,
   * containers, tents, stashes and the loose items of the base,
   * dead bodies that belong to nobody who is connected,
   * vehicles without crew that are in the world (a vehicle Expansion keeps in its garage is not),
   * on a rebuildable house whose centre is inside the radius: the locks and the building materials
     attached to it, and the doors, barricades, walls and windows players built on it (needs dzo-admin
     0.10.1).

   Nothing alive is deleted. A vehicle with crew stays, because the DayZ 1.30 server crashes after the
   deletion of a vehicle a player sits in (DayZ issue DZG-3111). A player who is connected keeps their
   body until they respawn. Map buildings and the map itself stay, so a rebuilt house loses its built
   parts but not the house, and rubble that players cleared does not come back. The lock of a bunker
   is part of the map and stays. Deleting the flag of a territory deletes the Expansion territory
   too.

   The dialog closes, and the row of the flag counts the objects down in its State column
   (``destroying, 24 left``). The end of the destroy arrives in the Events page as ``destroyed base Bob's
   Keep (103 objects)``. There is no undo and no copy of the base; the storage backup of the game is
   the only way back. A restart of the game server while a destroy runs stops it, with the flag still
   standing and the base half gone; run **Destroy…** again then.

   The buttons follow the role: an operator raises, charges and edits members
   and the owner (``territory.edit``), and only an admin destroys a base (``base.destroy``). The API checks every
   action again, so a forged request gets its 403.

Events
   A live log of what happens in the game, in the style of ``tail -f`` (the ``Events`` tab). It
   shows kills (also by Expansion AI) with weapon and distance, deaths, joins and leaves, kicks, base
   building, repairs of base parts and raids,
   and combination locks cut. It also shows flags raised and lowered, stashes buried and dug up,
   in-game chat and the
   actions of the operators.
   The newest 200 events are there when the page opens. The feed is kept over restarts of ``dzo
   serve`` (see :ref:`event-feed`). New events are added
   at the bottom as they happen, and the page keeps at most 1000 rows. It follows the end of the
   log while you are there; if you scroll up to read, a "new events" button brings you back. A reconnect
   fetches what was missed. The checkboxes at the top hide groups of events (remembered in the browser).
   A player's name links to the player's row in the player list (``#player-<steamid>``). The row is
   then scrolled into view and highlighted for a few seconds. For a player who is not online, the
   page says so. A position links to the map, opened with the place marked
   (see :doc:`admin-map`).
   Needs the ``view`` role. Users who can broadcast (``operator`` and up) also get an input line: its text goes to all players as chat.
   Kills and deaths come from the dzo-admin mod (0.5.0 or newer). Chat comes from BattlEye's
   RCon, so RCon must be reachable, as it must for bans. The same feed is on the console with ``dzo events``
   (:doc:`cli`) and in Discord with the ``killfeed`` (:doc:`configuration`).

   .. figure:: images/events.webp
      :alt: The events page with kills, chat, joins and base building

      The event log of an instance.

Live map
   The map shows players, vehicles, active events and marker layers, and it updates as the server
   reports. The marker layers include the rebuilt houses and wells with the time until decay wears
   them down. They also include an active sandstorm as a thin sand-coloured wash. A player's icon
   goes from red to green with the player's health (a thick red ring: unconscious, dashed: dead).
   The instance bar shows the
   in-game time (with a sun or moon), the players online and the uptime (since ``dzo serve`` last
   saw the mod start). These facts are live on the map. On the overview and the events page they are from the
   moment when the page opened. The restarts in the bar are live on all three pages (see :ref:`web-restarts`).
   The map shows satellite imagery if you built it (see
   :doc:`admin-map`). It always fits the window and zooms in to a few
   pixels per metre; ``Fit`` shows the whole world again. Icons sit exactly on
   their position. **Drag a player's icon** and drop it to teleport the player
   there. The icon stays under the pointer and at the drop point until you answer (see
   :doc:`admin-map`). The crosshair and the
   coordinate readout show the landing place of the icon. You confirm before anything
   happens. **Drag a vehicle's icon** to move it the same way. Drag the marker of a
   stored vehicle to move its spawn point. The position link of the vehicle list opens the map with
   it. That is where the vehicle comes back when an owner retrieves it from the garage. When the
   answer says no, the marker snaps back. **Right-click** for the actions on a player, vehicle,
   event or marker. You can also click, or press the
   menu key on a focused icon. Right-click empty ground
   to teleport a player there. You can also spawn an item there (as many stacks as the quantity
   needs) or spawn a vehicle there. Menu entries
   you lack the role for are not shown. See :doc:`admin-map`.

   .. figure:: images/map.webp
      :alt: The live map of Chernarus with players, vehicles and events

      The live map. :doc:`admin-map` explains it in detail.

Players
   The player database of an installation (``Players`` in the header). It needs the ``player.history``
   permission, that is the moderator role or higher, :doc:`moderation`. The list has a search over
   every name a player ever used, the Steam ID, the BattlEye GUID and the BI GUID. The BI GUID is
   the hashed Steam ID the game reports (what DayZ Expansion knows players by - paste a garage GUID
   to find its player). The list also has an instance filter. It also has "Only
   online players" (who is on an instance now; with an instance chosen, on that one). It also has
   "Only flagged players", most recently seen first. Clicking
   the header of the Name, Last seen, First seen, BattlEye, Steam or Here column sorts the whole
   list (not only the page) by it. A second click reverses it. Name starts A to Z, the others with
   the newest or the flagged
   players first. The arrow in the header shows the order, and the choice is part of the page's
   address, so it survives paging and can be shared. Instances is
   not sortable. The list shows a red mark in the BattlEye, Steam and Here columns for a player
   something flags. For a player who is online now, the Last seen column says ``online`` and names
   the instances the player is on. Each instance links the map there, opened on the player (see
   :doc:`admin-map`, "Links to a player"). The online line of a player's page has the same links.
   ``online`` comes from the mod's player list, so it can be a few seconds behind the map.

   .. figure:: images/player-database.webp
      :alt: The list of all known players, two of them flagged

      The player database. Red marks show the players that something flags.

   A player's page shows, under the name
   with the other names used, the Steam ID and the BI GUID beside it in the header. The header also
   shows the ID types the game and its mods know the player by. Below that is a **verdict row** of
   three cells; each cell answers one question and says how old the answer is:

   * **BattlEye**: whether BattlEye's master server lists the GUID as globally banned, one line per game (DayZ first, then
     Arma 3 and Arma 2). A ban in an Arma game alone is shown in red with the game's name, because it is the same Steam
     account. "No answer" means the master did not answer and is never "not banned"; "Not asked yet" is a new player.
   * **Steam**: VAC, game and community bans. Without a Web API key that is "VAC banned" or "No bans" from the public
     profile; with one, the counts and the days since the last ban, also for private profiles.
     "Private profile, no ban data" appears when a private profile gives nothing more. A line below
     lists what Steam said about the account. It shows the name, public or private, since when, the
     country, the Steam level and the DayZ hours, whatever the source gave. It also lists the
     player's public
     Steam friends who also played on your servers.
   * **Here**: our own bans of the player: "Banned permanently" or "Banned until", with the ban number and scope, linked
     to the ban; a past ban shows muted as "Ban expired" or "Ban revoked".

   Only a cell that reports a ban is red; "not banned" is plain text, not green, because the sources cannot promise more.
   **Check now** asks BattlEye and Steam again and swaps the row (once per 10 minutes per player).
   dzo otherwise refreshes the answers in the background (:ref:`player-history`). Below the row
   are the instances played with first and last day,
   sessions and time, the names and the newest 50 sessions. When an instance reports Expansion groups,
   factions or territories, an **Expansion** table lists, for each such instance, the group (``Wolves``,
   with ``(owner)`` for its owner), the territories (``Camp (member)``) and the faction. The faction of
   an online player is the live one. For an offline player the table shows the last faction dzo saw,
   with the day dzo first saw the player with it: ``East, since 2026-12-01``. ``no faction`` means that the player had none. From the ban form's data it also shows
   where the player was seen (addresses only with ``ip.history``). **Ban…** opens the ban form with the
   player filled in. **Steam profile** opens
   the profile on steamcommunity.com in a new tab. On a phone the three cells stack in the same order. The Steam ID of a ban's
   target links to the player's page.

   .. figure:: images/player.webp
      :alt: The page of a player with a BattlEye ban and a ban of ours

      A player's page with the verdict row.

Bans
   One page per installation (``Bans`` in the header). It has
   the list of bans with a state filter and
   a search by Steam ID, GUID, IP, text or player name. It also has
   a ban page with its targets, scope, evidence,
   history, an edit form and revoke. A player's panel has a **Ban…** button. It opens the form with
   the Steam ID, the instance, the addresses the player was seen with and the evidence filed against
   them. The addresses show only with ``ip.history``, otherwise as "Address", with shared ones marked. The reason is a multi-line field and the duration defaults to permanent.
   "Where does the ban apply?" defaults to every instance of this installation (``ban.global``). The
   other choices are the instance the link came from and chosen instances. For roles without
   ``ban.global`` the default is the link's instance. On the ban page you manage the evidence. Add a note,
   log lines or a screenshot (filed against the banned
   player and linked to the ban). You can also unlink an item, or link other evidence filed against
   the player. See :doc:`moderation`.

   .. figure:: images/bans.webp
      :alt: The list of bans

      The bans of an installation.

Settings
   The mods of one server, and what the server does about them, with its restarts and update times below the list
   (see :ref:`web-settings` and :ref:`web-settings-times`). It needs the role ``operator`` and is there only when
   ``dzo serve`` offers the settings of the servers. An operator sees the page and cannot change it: that needs
   ``config.edit``, an admin on every instance. The page also shows the state of a save of the installation, and
   what came of it (see :ref:`web-settings-save-what`).

Site defaults
   The same page without a server: the values that count for every server that does not say something else itself
   (see :ref:`web-settings-defaults`). It needs ``config.edit``. The link to it is on the dashboard and on the page
   of a server.

Audit log
   Who did what, when, from where (web, CLI or API), and the result. Needs the
   ``admin`` role.

   .. figure:: images/audit.webp
      :alt: The audit log

      The audit log.

Documentation
   This documentation is served under ``/docs/`` without login.

.. _web-editor-free-setup:

Setting up a server without an editor
-------------------------------------

**No.** You cannot set up a new DayZ server completely without a text editor today.

What works without an editor today
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

* Host setup and downloads: ``dzo setup``, ``dzo steam login`` and ``dzo product install``.
* Web configuration of existing servers, with ``site.auto_push: true``: edit the ``mods:`` list of
  each server and its 18 ``restarts.*`` and ``updates.*`` settings on the **Settings** tab and on the
  **Site defaults** page. The review, the commit, the push and the apply are on the same page
  (:ref:`web-settings`, :ref:`web-settings-times`, :ref:`web-settings-defaults`).
* Mod list edits on the host: ``dzo mod add``, ``dzo mod remove``, ``dzo instance mods move`` and
  ``dzo site commit``.
* Web users, accounts and runtime controls: **People**, **Account**, **Apply** on the dashboard,
  **Fetch and apply**, and start, stop, restart and maintenance.

What still needs a text editor or the CLI
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

* ``/etc/dzo/config.yaml``: ``steam.account``, ``site.remote``, ``site.branch``, ``site.auto_push``,
  ``serve.web_url``, ``serve.enabled``, ``web.tls``, ``web.trusted_proxies`` and ``notify.discord``.
* The first commit of the site repository, and every ``site.yaml`` key outside the 18 restart and
  update defaults.
* Creating, cloning, upgrading or removing an instance: ``dzo instance create``, ``dzo instance
  remove``, and the fields of ``instances/<name>/instance.yaml`` such as ``product``, ``map``,
  ``mission_source``, ``ports``, ``network``, ``admin``, ``backup``, ``notify`` and ``container``.
* ``instances/<name>/serverDZ.cfg``, mission overlays and mod integrations.

What must be added for a setup without an editor
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

#. Host bootstrap commands, ``dzo init`` or ``dzo config set``, to write ``/etc/dzo/config.yaml`` and
   to make a local site checkout. Today ``dzo setup`` clones ``paths.site`` only when ``site.remote``
   is set in ``config.yaml``, so a host without a remote repository has no site checkout.
#. API routes and web forms to create, clone and delete an instance. They must also edit the remaining
   sections of ``instance.yaml`` and ``site.yaml``: ``product``, ``map``, ``mission_source``,
   ``ports``, ``network``, ``admin``, ``backup``, ``notify`` and ``container``.
#. A default template and an editor for ``instances/<name>/serverDZ.cfg``, and management for the
   overlays and the mod integrations.
#. API routes and web actions for ``dzo instance create``, ``dzo instance render``, ``dzo instance
   remove`` and ``dzo instance upgrade``.

Not available yet
-----------------

These are planned and are not part of the web interface today:

* single sign-on (the logins are Steam or a password, each with a second factor, see :ref:`web-login`)
* server messages at a time you pick: ``welcome`` and ``messages`` come from the site repository
  (:doc:`operations`, :doc:`configuration`)
* creating instances and editing configuration outside mods, restarts and updates (see
  :ref:`web-editor-free-setup`)
* editors for the other files of a server, for example ``serverDZ.cfg`` and ``types.xml``
* a page for backups (use ``dzo backup``, see :doc:`backups`)
