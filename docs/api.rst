.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

JSON API
========

``dzo serve`` provides a JSON API under ``/api/v1`` for scripts, bots, the
``dzo player`` and ``dzo vehicle`` commands, and the web interface. The API is
the only interface of an installation that clients need. It contains nothing
specific to the host: a client can use several installations and keeps one
base URL and one token for each.

Running it
----------

``dzo instance apply`` (``dzo units sync``) writes ``dzo-serve.service`` and enables it as soon as an
instance runs the dzo-admin mod, which needs the endpoint. ``serve.enabled: true`` or ``false`` in
``config.yaml`` forces it on or off. ``systemctl --user reload dzo-serve`` re-reads the site (the same as
``SIGHUP``). ``dzo instance apply`` and ``dzo units sync`` do this reload when ``dzo serve`` runs, see
:ref:`applying`.

``dzo serve`` listens on ``serve.listen`` (default ``127.0.0.1:8080``) for the
API and on ``serve.mod_listen`` (default ``127.0.0.1:2400``) for the
:doc:`dzo-admin mods <admin-map>`. Both refuse non-local addresses unless
``serve.allow_insecure_http`` is set: put a reverse proxy with HTTPS in front
of the API. Send ``SIGHUP`` after changing the site repository. New instances
then appear. The live state of the others is kept. An instance removed from the
site is gone. Its routes answer ``404``, its mod is turned away, and its vehicle
records are forgotten after 7 days.

Tokens
------

Every request needs ``Authorization: Bearer <token>``. Create tokens on the host:

.. code-block:: sh

   dzo token create deploy-bot --role operator --instance deerisle --ttl 720h
   dzo token list
   dzo token revoke <id>

A token has a role (:doc:`web`), optionally a list of instances it can touch,
and an expiry of at most one year. The secret is shown once; only a hash is
stored. A token created with ``--delegate`` (for scripts and tools) can name the
person it acts for in the ``X-Dzo-Actor`` header, and the origin in
``X-Dzo-Source``. Both go into the audit log. For other tokens these headers are
ignored.

A token has no list of permitted actions: its role and its instances are the only limits. So a token with the role
``operator`` or ``admin`` that exists already can also restart, stop and start its servers (``server.control``,
see :ref:`control-routes`) after the update to this version. A token with the role ``admin`` for every instance can also
apply the configuration (``config.apply``, see :ref:`config-routes`). If a script must not do that, give it a token with a
lower role.

A token created with ``--web`` is for ``dzo web`` and the only kind that acts for logged-in people
(:doc:`web`). On its own it can do nothing: every request must also carry the login session of a
person in ``X-Dzo-Session``. The token then acts as that person. Without the header the answer
is ``403 this token needs a user session``. The same ``403`` answers for a
disabled person, or one with no role on any existing instance. An unknown or
expired session answers ``401 session expired``. While ``serve.web_url`` is not
set (user logins are off), the answer is ``503 logins are not configured``. The audit actor is ``<token
name>:<Steam ID>``; ``X-Dzo-Actor`` is ignored. With the header ``X-Dzo-Poll: 1`` a request does not count as a use
of the session (``session_idle_hours``). ``dzo web`` sends it when a page refreshes itself. An open stream does not
count either. A token is either ``--delegate`` or ``--web``, and a web
token has the role viewer, moderator, operator or admin.

Roles per instance
~~~~~~~~~~~~~~~~~~

A person has grants: a role on an instance, or on ``*`` (every instance, also later ones). Their
effective role on an instance is the higher of the grant on the instance and the grant on ``*``,
**capped by the web token**. It is the lower of that and the token's role, and nothing at all on
instances the token's list does not include. An instance without a role does not exist for them
(``404``, and it is left out of lists). Being moderator on one instance never unlocks anything on
another. A token without a person is checked against its own role on the
instances it can touch, as before.

Routes without an instance in the path check the permission like this:

.. list-table::
   :header-rows: 1
   :widths: 35 65

   * - Route
     - Rule
   * - ``GET /audit``
     - ``audit.view`` is installation-wide: admin on ``*`` (and a token for every instance)
   * - ``POST /instances/stop``, ``POST /instances/start``
     - ``server.control_all`` is installation-wide: admin on ``*`` (and a token for every instance). An admin on
       each instance by name is not enough
   * - ``POST /config/apply``
     - ``config.apply`` is installation-wide, in the same way
   * - ``GET /config/defaults``, ``GET /config/mods/<id>``, ``POST /config/preview``, ``POST /config/save``,
       ``GET /config/save``, ``POST /config/save/cancel``
     - ``config.edit`` is installation-wide, in the same way: admin on ``*`` (and a token for every instance)
   * - ``GET /instances/<i>/config``
     - ``view`` on that instance and the role operator or admin there; what the answer has depends on the role,
       see :ref:`mods-and-times`
   * - ``GET /config/state``
     - ``view`` on at least one instance; what the answer has depends on the role, see :ref:`config-routes`
   * - ``GET /instances``, ``GET /``, ``GET /tiles/...``
     - ``view`` on at least one instance; the list holds the instances with any role
   * - ``POST /bans``
     - ``ban.instance`` on every instance of the ban; ``ban.permanent`` (bans over 7 days) and
       ``ban.ip`` on every one of them too; a global ban needs ``ban.global``, which is installation-wide
   * - ``GET /bans``, ``GET /bans/<id>``, ``GET /bans/<id>/history``
     - ``ban.view`` on at least one instance of the ban (a global ban: anywhere); the lists keep only
       those bans. IP addresses in a ban are shown only with ``ip.history`` on every instance of it
   * - ``PUT /bans/<id>``, ``POST /bans/<id>/revoke``
     - as for creating, on the old and the new instances; only the creator or whoever holds
       ``ban.revoke_any`` (installation-wide) can change a ban
   * - ``GET|POST /evidence``, ``GET /evidence/<id>[/file]``
     - ``ban.view`` and ``evidence.add`` on the evidence's instance; lists keep the instances where it holds
   * - ``GET /players/<steamid>/identities``
     - ``ban.view`` on at least one instance; sightings are kept for the instances where it holds, and
       their addresses are shown only with ``ip.history`` on that instance
   * - ``GET /players``, ``GET /players/<steamid>``, ``POST /players/<steamid>/lookup``
     - ``player.history`` on at least one instance; everything about instances where it does not hold is
       left out (sessions, names per instance, bans, friends seen there)

Login
~~~~~

Only ``dzo web`` logs people in, with its web token and no session. A login is always two steps: a
first factor (password or Steam) and a second factor (TOTP code, passkey or recovery code). A passkey is
never a first factor. The routes need ``serve.web_url`` (``503`` without) and answer ``403`` to any
other kind of token.

.. list-table::
   :header-rows: 1
   :widths: 40 60

   * - Request
     - Answer
   * - ``GET /auth/info``
     - ``{"installation","logins","web_url"}``: whether logins are on (``serve.web_url`` set) and the address.
       It works without ``serve.web_url``, so ``dzo web`` can tell the pages that logins are off
   * - ``POST /auth/password`` ``{"username","password"}``
     - ``{"pending":"dzp_…","factors":["totp","recovery"],"enrol":false}``. ``pending`` identifies the
       half-finished login for 5 minutes. ``factors`` lists what can finish it. ``enrol`` is true when the
       person has no second factor yet and has to set one up first.
   * - ``GET /auth/steam?return_to=<url>``
     - ``{"url":"…"}``: where to send the browser to sign in through Steam. ``return_to`` must be under
       ``serve.web_url``, else ``400``.
   * - ``POST /auth/steam`` ``{"params":{…},"return_to":"…"}``
     - the query Steam sent the browser back with. Serve has Steam check it (``check_authentication``),
       compares ``return_to`` and the fields, accepts the response nonce once, and answers as for the
       password. A Steam ID without a grant (or a disabled person) gets ``403``; nothing is stored for it.
   * - ``POST /auth/totp`` ``{"pending","code"}``, ``POST /auth/recovery`` ``{"pending","code"}``
     - ``{"session":"dzs_…","expires":"…"}``. A TOTP code and a recovery code work once. Recovery codes
       are compared ignoring case and dashes.
       Only a ``pending`` from a first factor (password or Steam) works. The ``pending`` of an account
       change (``/account/totp/begin``) gets ``401``.
   * - ``POST /auth/logout`` (with the session)
     - ``204``; the session is gone.

Passkeys are a second factor; dzo checks one with the WebAuthn library. The relying party ID is the
host of ``serve.web_url``. The only accepted origin is ``serve.web_url`` itself. The person's passkeys
are listed in ``allowCredentials``. User verification is ``preferred``. The options and the answers
are the JSON the browser's ``navigator.credentials`` takes and gives:

.. list-table::
   :header-rows: 1
   :widths: 40 60

   * - Request
     - Answer
   * - ``POST /auth/passkey/begin`` ``{"pending"}``
     - the WebAuthn request options (``400`` if the person has no passkey)
   * - ``POST /auth/passkey/finish`` ``{"pending","response"}``
     - ``{"session","expires"}``. The ceremony is good for one answer; a signature counter that did not
       increase (a cloned key) is refused. The counter and the time of use are stored.

A person who signs in and has **no second factor yet** gets ``"enrol": true``.
That person can enrol only one factor, with one of the following. Each
``finish`` ends the login with a session and shows the 10 recovery codes once
(``{"session","expires","recovery_codes":[…]}``). Any other pending login is
refused with ``403``.

.. list-table::
   :header-rows: 1
   :widths: 40 60

   * - Request
     - Answer
   * - ``POST /auth/enrol/totp/begin`` ``{"pending"}``
     - ``{"secret":"<base32>","uri":"otpauth://…"}`` (the address for the QR code)
   * - ``POST /auth/enrol/totp/finish`` ``{"pending","code"}``
     - a first code of the new secret proves the app; it is stored and that code is used up
   * - ``POST /auth/enrol/passkey/begin`` ``{"pending"}``
     - the WebAuthn creation options
   * - ``POST /auth/enrol/passkey/finish`` ``{"pending","response","name"}``
     - the passkey is stored under ``name``

A web token sends the browser's address in ``X-Dzo-Client``; dzo ignores the
header of other tokens. Behind a proxy, the proxy's address goes into
``X-Dzo-Proxy``. Without ``X-Dzo-Client`` dzo uses the connection's address.
dzo counts failed first and second factors per account and per address. The
first five are free; then the wait doubles from one second to 15 minutes. A
success clears the account. 1 hour without a failure clears all. While waiting
a request gets ``429`` with ``Retry-After``, with the same message whether or
not the username exists. The counters live in the memory of ``dzo serve``.
dzo counts a password attempt when it starts, so attempts that run at the same
time count too. A client address in IPv6 counts as its ``/64`` network. Each
password check needs 64 MiB of memory, so ``dzo serve`` runs only a few at the
same time (the larger of 2 and the number of CPUs). When all are busy, a
request gets ``429`` with ``Retry-After: 1`` at once, and the attempt does not
count as a failure.

Every step writes one line to the service log, never a secret. The line is
``login: <step> <ok|failed|refused> steamid=<id|unknown> client=<addr>
proxy=<addr|->``. A finished login or logout writes an audit entry
(``auth.login``, ``auth.logout``) with the client address. Every audit entry of
a web action has the client address in its ``client`` field.

Account
~~~~~~~

What a logged-in person (a web token with a session) does with their own login. The person needs no role
beyond the login; every change goes to the audit log (``account.*``) without secrets.

.. list-table::
   :header-rows: 1
   :widths: 42 58

   * - Request
     - Answer
   * - ``GET /account``
     - ``{"steam_id","name","username","has_password","totp":bool,"passkeys":[{"id","name","created","last_used"}],"recovery_left":n}``
   * - ``PUT /account/password`` ``{"current","new"}``
     - ``204``. ``current`` is needed when a password exists (``403`` if wrong, counted like a failed
       login). The password is 12 to 256 bytes (``400``). A person without a username cannot have a
       password (``409``): an administrator gives the username, a person never changes it. The person's
       other sessions end
   * - ``DELETE /account/password`` ``{"current"}``
     - ``204``; the other sessions end (the username stays). ``current`` is needed when a password
       exists (``403`` if wrong, counted like a failed login)
   * - ``POST /account/totp/begin``
     - ``{"pending","secret","uri"}``; ``POST /account/totp/finish`` ``{"pending","code"}`` → ``204``
       once the code of the new secret is right; the old secret is replaced
   * - ``DELETE /account/totp``
     - ``204`` (the other sessions end), or ``409`` if it is the last second factor
   * - ``POST /account/passkeys/begin``
     - ``{"pending","options"}``; ``POST /account/passkeys/finish`` ``{"pending","response","name"}`` →
       ``201`` with the passkey
   * - ``DELETE /account/passkeys/<id>``
     - ``204`` (the other sessions end), ``404``, or ``409`` for the last second factor
   * - ``POST /account/recovery``
     - ``{"recovery_codes":[…]}``: a new set of 10, which replaces the old one
   * - ``DELETE /account/sessions``
     - ``204``; the person's other sessions end

Users
~~~~~

Managing people needs ``users.manage``, which only an admin on ``*`` holds (through a token for every
instance). Every change goes to the audit log (``users.put``, ``users.delete``, ``users.reset``) with the
Steam ID and the grants.

.. list-table::
   :header-rows: 1
   :widths: 42 58

   * - Request
     - Answer
   * - ``GET /users``
     - the people: ``steam_id``, ``name``, ``username``, ``disabled``, ``created``, ``grants``; no secret
   * - ``PUT /users/<steamid>`` ``{"username","name","disabled","grants":[{"instance","role"}]}``
     - creates the person or replaces their username, name, disabled flag and grants, and answers the person.
       ``username`` is the login name and what people see: 3 to 32 characters of ``a-z 0-9 . _ -``
       (case-insensitive, stored in lower case, unique: ``409``), required for a new person (``400``), kept
       when empty; only this call (an administrator) changes it. ``name`` is optional and kept when empty. A role
       is ``viewer``, ``moderator``, ``operator`` or ``admin``; an instance is a name (letters, digits,
       ``_ . -``, at most 64) or ``*`` for every instance, also later ones; it need not exist yet. Anything
       else is ``400``. Credentials are not touched. Disabling a person, or leaving them without a grant,
       ends their sessions
   * - ``DELETE /users/<steamid>``
     - ``204``; the person and everything of theirs is gone
   * - ``POST /users/<steamid>/reset``
     - ``204``; password, TOTP, passkeys, recovery codes and sessions are removed (the username stays), the person
       and their grants stay. The person enrols again through Steam

Nobody can change their own access through the API. A ``PUT`` for oneself that changes the grants (up or
down) or the disabled flag answers ``409 you cannot change your
own access; another admin or dzo user on the serve host can``. A ``DELETE`` or
``reset`` for oneself answers the same. Changing only the display name is fine.
The rule also holds if a lower role ever gets ``users.manage``.

``GET /`` of a request that acts for a person has a ``user`` part: ``{"steam_id","name","username"(when set),"roles":{"<instance>":"<role>"},
"installation":["audit.view",…]}``. ``roles`` is the effective role on each existing instance the person has
one on. The web interface shows controls from it; the API checks every action regardless.
``installation`` is the installation-wide permissions they hold: ``audit.view``, ``ban.global``, ``ban.revoke_any``,
``users.manage``, ``server.control_all``, ``config.apply`` and ``config.edit``. ``role`` stays the highest role anywhere.

dzo re-checks the streams (``/stream``) of a person every 60 seconds. When the
session ended, the person was disabled or lost the right to view the instance,
the stream closes. At the same interval dzo closes every stream of an instance that
was removed from the site.

Reading
-------

All paths start with ``/api/v1``. Responses are JSON. The one exception is ``GET /healthz``, outside
``/api/v1`` and without a token: it answers ``ok`` while ``dzo serve`` runs.

.. list-table::
   :header-rows: 1
   :widths: 40 60

   * - Request
     - Answer
   * - ``GET /``
     - installation name, dzo version, API version, your role. ``settings`` is ``true`` when this ``dzo serve``
       offers the settings of the servers (:ref:`config-routes`). An older one does not send the field
   * - ``GET /instances``
     - instances you can see, each with the mod's connection state and counts, and the state of its restarts
       (see :ref:`restart-state`)
   * - ``GET /instances/<i>``
     - one instance's state, as in the list. ``restart`` is the state of its restarts, updates and maintenance, and
       ``next_restart`` is the time of the next restart (see :ref:`restart-state`)
   * - ``GET /instances/<i>/restarts[?limit=<n>]``
     - the restart history of the instance, newest first: its restart, stop and start :ref:`jobs <jobs>`, and its
       crashes. ``limit`` is 50 by default and 200
       at most, which is all that dzo keeps. An entry has the same fields as ``last`` in :ref:`restart-state`, and
       a role below ``operator`` does not see the names and the errors in it either. ``500`` when dzo cannot
       read the history
   * - ``GET /instances/<i>/players``
     - online players: Steam ID, name, position, health, ping, vehicle. With Expansion, three more fields
       (see :ref:`affiliations`): ``faction`` with ``faction_set`` (the AI faction; ``faction_set`` is false when the
       mod does not report it), ``group`` (``id``, ``name``, ``owner``; left out when the player is in no group or
       the mod has no ``expansion_groups`` feature) and ``territories`` (``flag``, ``name``, ``rank`` per territory
       the player belongs to; only for an operator, left out when empty)
   * - ``GET /instances/<i>/groups``
     - the Expansion groups (parties) of the instance, by id: ``id``, ``name``, ``owner`` (the BI GUID of the owner)
       and ``members`` (``guid``, ``name``, ``rank`` ``owner`` or ``member``). Needs the permission ``group.edit``
       (operators and admins). Answers ``409`` when the mod's hello
       lacks the ``expansion_groups`` feature, ``503`` when it is not connected
   * - ``GET /instances/<i>/vehicles``
     - persistent vehicles: id (``v`` and the persistent id of the vehicle; a vehicle that was just spawned has no persistent id yet and gets ``n`` and its network id, then changes once to the ``v`` form, and every vehicle command accepts both), kind (``car``, ``motorbike``, ``boat``, ``bicycle`` or ``helicopter``), class, position, health, fuel, crew, and with DayZ Expansion ``owner``, ``covered``, ``locked`` and ``keyed``. ``locked`` is true when the Expansion lock is set, and ``keyed`` when a key is paired with the vehicle. The mod reports the last two only with the ``vehicle_keys`` feature, and both are false for a vehicle without an Expansion lock, and for a covered one. ``underground`` is true when the mod finds the vehicle more than 0.5 m below the ground surface, where a player cannot reach it; a vehicle in an underground bunker or cave reads the same way. The field is left out (``omitempty``) when the vehicle is not under the map, and an older mod never sends it, so the web interface shows no warning (see :doc:`web`). Four more fields come from dzo's own vehicle records in ``dzo.sqlite``, not from the mod's snapshot: ``last_driver`` (Steam ID) and ``last_driver_name`` of the last player to take the driver's seat, ``last_driven`` (RFC 3339 time of that drive) and ``first_seen`` (when dzo first saw the vehicle). The three driver fields are left out of a vehicle that was never seen driven (``first_seen`` then dates it), and all four are left out when dzo has no record yet or runs without the database. Passengers do not count as drivers. The list and the ``vehicles`` stream event also carry the mod's raw fields ``driver`` (Steam ID of the driver now or last seen), ``driver_name`` and ``driven_ago`` (seconds since that driver was in the seat, ``0`` while somebody is seated; left out when the mod does not report drivers); dzo turns them into the ``last_*`` fields above. The ``vehicles`` stream event does not carry the four fields from the database. A vehicle stored in the Expansion virtual garage (``stored``) reports the garage as the mod sees it: ``stored_by`` (the BI GUID of the player whose garage holds it), ``territory_id``, ``owners`` (BI GUIDs) and ``broken``; the BI GUID is the hashed Steam ID ``PlayerIdentity.GetId()`` reports, not a plain Steam ID. With the player database three more fields resolve those GUIDs to players: ``stored_by_steam_id`` and ``stored_by_name`` of the garage holder, and ``resolved_owners`` (``guid``, ``steam_id`` and ``name`` per owner, in the order of ``owners``); an owner who never connected to these servers has only the ``guid``, and all three are left out without the database. A failing database read answers 500
   * - ``GET /instances/<i>/events``
     - active events (effect areas, markers from mods)
   * - ``GET /instances/<i>/bases``
     - the bases of the instance: its flags and its rebuilt houses, with the players who built them and the
       ones who last worked on them (see :ref:`bases`)
   * - ``GET /instances/<i>/layers``
     - marker layers you can see
   * - ``GET /instances/<i>/map/markers[?layer=<name>]``
     - markers you can see
   * - ``GET /instances/<i>/types[?q=<text>&limit=<n>]``
     - search the item classes the server reported: public (scope 2) items, weapons, magazines and clothing, without the classes that crash a vanilla server or raise script errors when they are created (found with ``scripts/test-spawnable.sh``; run it for a server with mods). The web interface offers them as you type, and ``spawn_item`` refuses any class that is not in the list
   * - ``GET /instances/<i>/vehicle-types[?q=<text>&limit=<n>]``
     - search the vehicle classes the server reported: public cars, boats and helicopters of the game and the loaded mods. ``spawn-vehicle`` refuses any class that is not in the list. The mod does not know which of a mod's vehicles are broken: try them on a test server
   * - ``GET /instances/<i>/stream``
     - server-sent events ``status``, ``players``, ``vehicles``, ``markers``,
       ``events``, ``result`` and ``feed``; the current state first, then every change.
       ``only`` limits the stream to some kinds of events: ``feed``, ``status`` or ``feed,status``. Any other value
       answers ``400``. With ``status``, the first event is the present status, at once. ``?only=feed``
       has no first state. A ``status`` event has the same content as ``GET /instances/<i>``. dzo sends one when
       the state of the restarts changes, also for a server that is down or has no mod. A client that reads slowly
       can miss events. It gets the last state of the restarts within 15 seconds
   * - ``GET /instances/<i>/feed[?after=<id>&limit=<n>]``
     - the game events (see :ref:`event-feed`), oldest first: those with an ``id`` above ``after``
       (at most ``limit``), or the newest ``limit`` without ``after``. A reader that remembers the last
       ``id`` it saw asks for everything after it, so it loses nothing while the events are still
       in the ring of 1000
   * - ``GET /audit[?instance=<i>&limit=<n>]``
     - audit entries, newest first (``admin`` role)

Players are identified by their Steam ID only.

.. _restart-state:

The state of the restarts
~~~~~~~~~~~~~~~~~~~~~~~~~

The status of an instance has the part ``restart``. ``dzo serve`` takes it from the files of the restart jobs, from
systemd and from the update check. It does not need the mod: a server that is down or has no ``dzo-admin`` has
this part too. This example shows a server that restarts for a mod update:

.. code-block:: json

   {
     "server": "active",
     "job": {
       "id": "9f2c41d07be6a835", "instance": "chernarus", "kind": "restart", "reason": "update",
       "mods": ["@CF"], "source": "cli",
       "minutes": 15, "lock": 5, "kick": 1, "text": "Update of the mods",
       "began": "2026-12-24T13:00:00+01:00", "lock_at": "2026-12-24T13:10:00+01:00",
       "kick_at": "2026-12-24T13:14:00+01:00", "down_at": "2026-12-24T13:15:00+01:00",
       "phase": "announcing", "updated": "2026-12-24T13:00:01+01:00"
     },
     "next": "2026-12-24T20:00:00+01:00",
     "waiting": ["@CF"],
     "waiting_at": "2026-12-24T20:00:00+01:00",
     "last": {"time": "2026-12-24T04:00:00+01:00", "kind": "restart", "reason": "scheduled", "result": "done", "seconds": 95},
     "announce": {"minutes": 30, "lock": 10, "kick": 3, "text": "Scheduled restart"}
   }

.. list-table::
   :header-rows: 1
   :widths: 25 75

   * - Field
     - Meaning
   * - ``server``
     - the state of the systemd unit of the server: ``active``, ``reloading``, ``inactive``, ``failed``,
       ``activating`` or ``deactivating``. ``queued`` means that systemd has a start or stop job for a unit that is
       down, and the unit waits for it. It is empty when systemd did not answer
   * - ``job``
     - the job that runs, or the last job when it failed or was interrupted. It is left out in all other cases: a job
       that is done or cancelled is only in ``last``
   * - ``next``
     - the next scheduled restart, in the time zone of the host. It is the time when the server goes down, not
       the start of the countdown. It comes from the systemd timer, not from the ``restarts.schedule`` of the site: a
       change of the site shows after ``dzo units sync``. It is left out while a stop runs, because the schedule
       skips a server in maintenance. In all other cases, no ``next`` and no ``next_unknown`` means that no restart
       is scheduled
   * - ``next_unknown``
     - ``true`` when dzo does not know the next scheduled restart. Then ``next`` is left out. The reasons are:
       systemd did not answer, dzo cannot read the record of the last job (a job can run then, and ``job`` is left
       out), or the server runs and dzo cannot read its maintenance mark (the scheduled restart fails then)
   * - ``waiting``
     - the mods with an installed update that the server does not use yet. The next restart job or start job installs them.
       Empty without ``waiting_unknown`` means that no update waits
   * - ``waiting_unknown``
     - ``true`` when dzo does not know which updates wait. Then ``waiting``, ``waiting_at`` and ``waiting_why`` are
       left out. The reasons are: the configuration of the server is not valid, dzo cannot read the record of what
       the server runs, or ``dzo serve`` has just started and has not looked yet. The log of ``dzo serve`` has the
       error
   * - ``waiting_at``
     - the scheduled restart that takes these updates into use. It is left out when there is none, or when it is
       not known
   * - ``waiting_why``
     - why the update check did not restart the server for the updates. The check runs at least once an
       hour. The field is left out when the reason can be wrong: a restart ran or the server started after the last
       check, ``dzo serve`` started or loaded the site again after it, the check is older than 90 minutes, or dzo
       cannot read the record of the last job or the history. The reason has no times: the time of a scheduled
       restart is in ``waiting_at``
   * - ``maintenance``
     - the server is stopped for maintenance: ``since``, ``by``, ``message`` and ``start_after_reboot``. The schedule
       skips such a server, so ``next`` and ``waiting_at`` are left out. When dzo cannot read the mark of a
       server that is down, only ``start_after_reboot`` is there, and it is ``false``
   * - ``last``
     - the newest entry of the restart history: ``id``, ``time``, ``kind``, ``reason``, ``mods``, ``build``,
       ``actor``, ``source``, ``result`` (a final phase), ``error``, ``note``, ``ended_by`` and ``seconds``.
       ``note`` is what the job said about a step that went wrong without ending it, for example that the
       snapshot before a changed mod list failed and the server started anyway.
       It is left out when the history is empty
   * - ``last_unknown``
     - ``true`` when dzo cannot read the history. Then ``last`` is left out
   * - ``announce``
     - the countdown that a restart of this server has by default: ``minutes``, ``lock``, ``kick`` and ``text``
   * - ``announce_unknown``
     - ``true`` when dzo does not know this countdown, because the configuration of the server is not valid. Then
       the numbers in ``announce`` are ``0``, and this does not mean a restart without a countdown

A job has these fields. Fields without a value are left out.

.. list-table::
   :header-rows: 1
   :widths: 25 75

   * - Field
     - Meaning
   * - ``kind``
     - ``restart``, ``stop`` or ``start``
   * - ``reason``
     - ``scheduled``, ``update``, ``manual``, ``upgrade``, ``reboot`` or ``crash``
   * - ``phase``
     - ``checking``, ``announcing``, ``locked``, ``kicked``, ``stopping``, ``deploying`` or ``starting`` while the
       job runs. ``failed`` or ``interrupted`` when it ended. A job whose process died without a word is
       ``interrupted`` too, and ``error`` names the phase
   * - ``queued``
     - ``true`` while the job waits for the start of another server
   * - ``began``, ``lock_at``, ``kick_at``, ``down_at``
     - when the job began, and when it locks the server, kicks the players and takes the server down
   * - ``minutes``, ``lock``, ``kick``, ``text``
     - the countdown and its message
   * - ``mods``, ``build``, ``prev_build``, ``installed``
     - the updates that the job is for, the build of the server that it installs and the one before, and the updates
       that it installed
   * - ``actor``, ``source``, ``ended_by``
     - who asked for the job and from where, and who ended it
   * - ``note``, ``error``
     - what the job says about itself, and why it failed. An error of the site that is not about this server is only
       named as such, because the reader may not know the other servers. An error of the host, for example a full
       disk, is named without its path. The log of the job on the host has the details (:ref:`jobs <jobs>`)
   * - ``id``, ``instance``, ``updated``
     - the id of the job, its server, and since when the job has this state

``next_restart`` in the status is ``down_at`` of the restart that runs, or else ``next``. It is left out when
neither is known, and while a stop runs.

A role below ``operator`` does not see who did something: ``actor``, ``by`` and ``ended_by`` are ``an admin``
(``ended_by`` stays ``system shutdown`` when no person ended the job). For it the messages (``text`` and
``message``), ``error`` and ``note`` are left out too.

From ``operator`` up these three fields name a person who used the web interface by their display name (``name`` in
``GET /users``). Without a display name, they have the newest name of this person in the player database. Without that,
they have ``<token name>:<Steam ID>``. This is also the text in the audit log and in the files of the jobs, which always
keep the Steam ID. The history of the restarts, the texts in ``error`` and the errors of the routes below have the same
names. dzo keeps a name for one minute, so a new name can show that much later.

dzo looks at the files of the jobs once a second. It asks systemd once a minute, and also after a change of these
files and after a reload of the site. While a server is ``activating``, ``deactivating`` or ``queued``, it asks
systemd every five seconds. So a change of a job shows after about a second, and a change of a timer after a
minute at most.

.. _control-routes:

Restarting, stopping and starting
---------------------------------

These routes do the same as ``dzo restart``, ``dzo stop`` and ``dzo start`` (:doc:`operations`). They need
``server.control`` (``operator`` and up, on that instance). The two routes for all servers need
``server.control_all`` (``admin`` on ``*``).

.. list-table::
   :header-rows: 1
   :widths: 45 55

   * - Request and JSON body
     - Does
   * - ``POST /instances/<i>/restart`` ``{"minutes", "lock", "kick", "text", "now"}``
     - restart the server after a countdown. The job first checks the configuration (phase ``checking``). If
       the check fails, the job ends as ``failed`` and the server keeps running
   * - ``POST /instances/<i>/stop`` ``{"minutes", "lock", "kick", "text", "now", "start_after_reboot"}``
     - stop the server after a countdown, and put it into maintenance. A stop replaces a restart that runs. A server
       that is down gets the maintenance mark too
   * - ``POST /instances/<i>/start``
     - install the updates that wait and start the server. This ends the maintenance. ``409`` when the server runs
       already. A start has no body: a body other than ``{}`` answers ``400``
   * - ``POST /instances/<i>/job/cancel`` ``{"id"}``
     - end a countdown and unlock the server. ``id`` is the ``id`` of the ``job`` in the state of the restarts, and
       it is required: a page that is old cannot cancel a later restart
   * - ``PUT /instances/<i>/maintenance`` ``{"start_after_reboot"}``
     - change whether a server in maintenance starts again after a reboot of the host. The answer is ``200`` with the
       new state of the restarts (see :ref:`restart-state`). ``409`` when the server is not in maintenance, or while a
       job runs for it
   * - ``POST /instances/stop`` (the body of a stop)
     - stop all servers of the installation, all at the same time. A server that is in maintenance already keeps
       ``since``, ``by`` and ``message``. Its ``start_after_reboot`` can only change from ``true`` to ``false``
   * - ``POST /instances/start``
     - start all servers that do not run, one after another. A server that runs is not in the answer. You cannot
       name servers in a body: a body other than ``{}`` answers ``400``

The body of a restart or a stop
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

All fields are optional, and so is the body. An unknown field answers ``400``.

* ``minutes``, ``lock`` and ``kick`` are whole numbers of minutes before the server goes down: when the countdown starts,
  when dzo locks the server, and when it kicks the players. ``1440 >= minutes >= lock >= kick >= 0`` must
  be true, else the answer is ``400``. A ``lock`` or ``kick`` that you leave out comes from ``restarts.announce`` of the
  server, and dzo changes it to fit the numbers that you give. It lowers both: ``{"minutes": 3}`` with a configured
  ``lock`` of 5 locks the server at 3. It raises ``lock`` to a higher ``kick`` that you give: ``{"kick": 9}`` with a
  configured ``lock`` of 5 locks the server at 9. ``minutes`` that you leave out comes from there too, but does not
  change to fit.
* ``text`` is the message to the players: at most 400 bytes, on one line, without control characters. Other
  texts answer ``400``. Without it, a restart uses ``restarts.announce.text``. A stop has no message then,
  because the configured one speaks of a restart.
* ``now: true`` means no countdown. Together with a number other than ``0`` it answers ``400``.
* ``start_after_reboot`` is for a stop only: whether the server starts again after a reboot of the host. The default
  is ``true``. In the body of a restart it answers ``400``.

When dzo does not know the configured countdown, because the configuration of the server is not valid, a body without
all three numbers and without ``now`` answers ``503``. dzo does not guess, and the server does not go down.

``POST /instances/stop`` uses the configured countdown of each server for what the body leaves out. If the numbers do
not fit one of the servers, the answer is ``400`` and no server stops.

The answer
~~~~~~~~~~

``202`` with ``{"instance", "job_id"}`` means that the job is launched, or that the cancel is sent. It does not mean that
the server is down or up. The state of the restarts and the stream say what the job does, and the history says how
it ended.

The routes for all servers answer ``200`` with a list. It has one ``{"instance", "job_id"}`` or ``{"instance", "error"}``
for each server. A server that fails does not stop the others, so read every entry.

``{"instance", "pending": true}`` means that the result is not known yet. A stop can wait up to 45 seconds
until the job that runs hands over. The API answers after 25 seconds at most, so that the answer comes before the
time limit of a reverse proxy (usually 60 seconds). dzo goes on with the request, for approximately two minutes at most.
It also goes on when the client closes the connection: this does not withdraw a stop. A request for all servers launches
the jobs of 16 servers at the same time, and the others wait for these. So with more than 16 servers it can take
longer: two more minutes for each 16 servers.

Look at the state of the restarts to see the job. If a restart, stop or start fails after this answer, the history of the
server gets an entry with the ``result`` ``failed`` and the reason in ``error``. This entry has no ``id``, because there
was no job. Then send the request again. The audit log and the log of ``dzo serve`` have the reason too. For a cancel
and for the maintenance they are the only place.

If ``dzo serve`` stops while a request waits, it takes back a request that no job has taken yet. The answer is
``503``, and its text says if the request was taken back or if this is not known.

The errors of these routes have ``{"error"}``:

* ``400``: the body is not valid, or the ``id`` of a cancel is missing.
* ``403``: the role lacks the permission. ``404``: no such instance, or a cancel while no job runs
  (``no job is running``).
* ``409``: another job runs. The text names its kind, phase, reason and the person who started it. For a cancel:
  ``this countdown is over`` for the ``id`` of an older job, or when a stop takes over, and ``too late to cancel``
  after the countdown.
* ``429``: the rate limit, see :ref:`acting`. All routes for one server share the limit of 30 per minute.
* ``502`` or ``504``: systemd refused to start the job or did not answer, or the job ended before it began (see
  :ref:`jobs`). An error of the host, for example a full disk, is named without its path; the log of ``dzo serve`` has
  it. ``503``: this ``dzo serve`` cannot control the servers, or it is shutting down. ``503`` with the text
  ``it is not known whether the stop was taken back in time``: the stop failed, but the job that runs can still do it. Look at the state of the restarts before you send it again.

dzo writes one audit entry for each server when the result is known, also for a refusal: ``server.restart``,
``server.stop``, ``server.start``, ``server.cancel``, ``server.maintenance``, ``server.stop_all`` and
``server.start_all``. The entry has the countdown, the message and the id of the job. A refusal of the whole
request for all servers is one entry without an instance.

.. _config-routes:

Changed configuration
---------------------

A change of the site has no effect until it is applied (:ref:`applying`). These routes tell if there is such a change,
and apply it.

``GET /config/state`` compares the checkout of the host (``paths.site``) with the site that ``dzo serve``
loaded. It answers ``200``:

.. code-block:: json

   {
     "changed": ["dzo-restart-chernarus.timer", "instances/chernarus/instance.yaml"],
     "last": {"time": "2026-12-24T18:48:00+01:00", "ok": true, "output": "units are up to date\n", "actor": "anna"},
     "announce": {"minutes": 30, "lock": 10, "kick": 3, "text": "Scheduled restart"}
   }

.. list-table::
   :header-rows: 1
   :widths: 20 80

   * - Field
     - Content
   * - ``changed``
     - the files that are not applied yet, at most 200 of them. These are the files of the site that are not the same as
       when ``dzo serve`` loaded it, with their path below the site directory. These are also the unit files that
       ``dzo units sync`` would write or remove, and the unit files that are written but that systemd did not read, enable
       or disable yet, because a step failed. An empty list means that everything is applied. A unit that
       dzo holds back because an update waits for the next restart job is not in the list
   * - ``more``
     - ``true`` when there are other changed files that are not in ``changed``: you cannot see them, or there are too many
   * - ``error``
     - why the configuration does not load, for example a syntax error in an ``instance.yaml``. The field is left out when
       there is no error. While there is one, you cannot apply the configuration
   * - ``applying``
     - ``true`` while ``POST /config/apply`` works
   * - ``last``
     - what came of the last ``POST /config/apply``: ``time``, ``ok``, ``output`` (the last 16 KiB) and ``actor``. ``ok`` is
       ``true`` only if each step worked: the write of the units, ``daemon-reload``, ``enable``, ``disable`` and the reload of
       ``dzo serve``. An update that waits is not an error, and a mod that is not downloaded yet is not one either:
       the server keeps the unit that it has, or gets none if it is new, and ``output`` has a warning. ``ok`` is
       ``false`` also when the unit did not start, when a signal or the time limit of 5 minutes ended it, and when it
       ended without a result. ``output`` has the reason. An apply on the command line is not here
   * - ``announce``
     - the countdown in ``defaults.restarts.announce`` of ``site.yaml``, for a form that stops all servers

``dzo serve`` compares the files when somebody asks, but at most once per minute, and again after a reload and
after an apply. So a change can show up to 1 minute late. It compares the content: a file with only a new time is not
changed. Files of git (``.git``) do not count.

dzo does not follow symbolic links, but a link to another target is a change. With more than 50000 files in the
site there is no comparison: ``error`` says so. Then apply the configuration on the command line.

dzo does not read a file above 64 MiB. In one look, it reads at most 256 MiB of files that are new or changed, the
smallest files first. For all other files it compares the size and the time of the last change.

So dzo does not notice a change of such a file if the size stays the same and a tool sets the old time again. If
only the time changes, such a file is in ``changed``. A look has 25 seconds for its answer (``504`` after that).
The next request continues with it.

What you see depends on your role:

* With a role on some instances only, ``changed`` has the files of these instances, and ``more`` tells that there are others.
* ``error`` has the full text for an ``operator`` or ``admin`` on ``*``. Others with ``operator`` or ``admin`` on an instance see
  the errors of that instance. In place of all other errors there is the text ``the configuration has an error, ask an admin``.
* ``output``, the name in ``actor`` and the text in ``announce`` are for an ``operator`` or ``admin`` on ``*``. For others, ``actor``
  is ``an admin``.

A person who used the web interface has their name in ``actor``, as in the state of the restarts (:ref:`restart-state`).
A person without a name stays ``<token name>:<Steam ID>``.

``POST /config/apply`` runs ``dzo units sync`` as the systemd unit ``dzo-apply@site.service``. It has no body and needs
``config.apply`` (``admin`` on ``*``). It writes the units and the timers, and ``dzo serve`` reads the site again. It
does not run ``dzo site pull``: a commit that somebody pushed to ``site.remote`` arrives with ``dzo site pull``, or in
the ``behind`` box of the **Settings** page (**Fetch and apply**, see :ref:`web-settings-behind`). It does not start,
stop or restart a game server.

dzo examines the configuration first. The answer is ``202`` with ``{"applying": true}`` when the unit has started. If
that takes more than 25 seconds, the answer is also ``202``, and dzo continues. The unit can then still fail to start,
for example because the configuration has an error. In both cases, ask for ``GET /config/state`` until ``applying`` is
gone. Then look at ``last``: it also has the reason why the unit did not start.

The errors have ``{"error"}``:

* ``409``: the configuration has an error (the text has it), or an apply already runs
* ``400``: a body other than ``{}``
* ``403``: no permission
* ``429``: the rate limit of 30 per minute
* ``502`` or ``504``: systemd did not start the unit
* ``503``: this ``dzo serve`` cannot do it

Each request with the permission writes an audit entry with the action ``config.apply``.

The unit runs ``dzo units sync --result <paths.db>/apply.json``. ``--result`` is an internal flag. It writes the result to the
file that ``last`` comes from.

dzo hides the passwords of the RCon, the URLs of the webhooks and the user in a URL in ``error`` and ``output``. The full log
is in ``journalctl --user -u dzo-apply@site``.


.. _mods-and-times:

The mods and the update times
-----------------------------

These routes show the mods of a server and its update times, review a change of them, and save it. A save makes one
commit on the branch of the site repository and applies it on the servers afterwards. The site repository stays the
only truth: a save needs ``site.remote`` and ``site.auto_push: true`` (:doc:`configuration`). Without them the
pages are read-only, and a save answers ``409``.

.. list-table::
   :header-rows: 1
   :widths: 38 22 40

   * - Request and JSON body
     - Needs
     - Does
   * - ``GET /instances/<i>/config``
     - ``view`` and the rank of an operator or admin on ``<i>``
     - the mods and the times of a server, the commit that they come from, and whether and why not they can be
       changed here
   * - ``GET /config/defaults``
     - ``config.edit``
     - the same for the site defaults
   * - ``GET /config/mods/<id>``
     - ``config.edit``
     - title, size and last update of a workshop item, before it is added
   * - ``POST /config/preview`` ``{"base", "edits", "message"}``
     - ``config.edit``
     - what a save would do, before anything is written: the changed lines, the effects, the warnings, the same
       change on other servers and the commits that come along; at most 256 KiB of body
   * - ``POST /config/save`` the same body
     - ``config.edit``
     - answers ``202`` with ``{"id": "..."}``, and starts the save
   * - ``GET /config/save``
     - ``config.edit``
     - the record of the current or the last save, and whether its service runs
   * - ``POST /config/save/cancel`` ``{"id"}``
     - ``config.edit``
     - asks the save with this id to end, and answers its state

``config.edit`` is installation-wide: an admin on ``*`` and a token for every instance. A save checks, pushes and
applies the whole site, and a wrong mod list can keep a server from starting.

The page of a server
~~~~~~~~~~~~~~~~~~~~

.. code-block:: json

   {
     "commit": "1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d",
     "editable": false,
     "why": ["the checkout of the servers has changed files: instances/alpha/instance.yaml; commit them with ..."],
     "blocked": "dirty",
     "zone": "Europe/Berlin (CET)",
     "mods": [{"mod": "3808737783", "id": 3808737783, "on": true, "n": 0, "name": "HASHIMA AGG Halloween"},
              {"mod": "dzo-admin", "id": 0, "server": true, "on": true, "n": 0, "name": "dzo-admin"}],
     "mods_why": "",
     "settings": [{"field": {"path": "updates.policy", "kind": "policy"}, "own": "notify", "default": "auto",
                   "default_from": "dzo"}],
     "ways": ["rcon", "chat"],
     "locals": ["dzo-admin"],
     "behind": [{"id": "ffeeddccbbaa99887766554433221100ffeeddcc", "author": "Ann", "subject": "fix"}]
   }

.. list-table::
   :header-rows: 1
   :widths: 20 80

   * - Field
     - Content
   * - ``commit``
     - the commit that the page shows: the newest one of the branch, or the one of the servers' checkout when the
       branch cannot be read
   * - ``editable``
     - ``true`` when a save can run now: ``blocked`` is empty
   * - ``why``
     - why not, in full: the files or commits in the way, and the command that solves it. A caller without
       ``config.edit`` gets one general sentence here instead, because files and commits can be about other servers
   * - ``blocked``
     - ``auto_push`` (``site.auto_push`` is false), ``remote`` (``site.remote`` is not set, or there is no checkout
       of the servers), ``unreachable`` (the remote did not answer), ``dirty`` (the checkout has changed files),
       ``ahead`` (the checkout has commits that the branch does not have), ``split`` (the branch and the checkout
       have parted). The field is left out when nothing stands in the way
   * - ``zone``
     - the time zone of the host of ``dzo serve``, as a person reads it: the name of the zone with its abbreviation
       now, for example ``Europe/Berlin (CET)``, else only the abbreviation, for example ``CET``. Left out when the
       host has no name for it
   * - ``mods``
     - every entry of the mods list of the file, switched on and off, in the order of the file: ``mod`` is the
       workshop id or the name of a local mod, ``id`` is ``0`` for a local mod, ``n`` says which entry of the same
       mod it is, ``on`` says whether it counts, and ``name`` is the note of the line, else the title from Steam,
       else the key. ``running`` says what the server itself runs: ``starts`` (in the list, not running yet),
       ``stops`` (still loaded until the next start), or nothing
   * - ``mods_why``
     - why the list cannot be changed here, for example a list in one line or a file that is a symbolic link. Then
       the change has to be made in git
   * - ``settings``
     - one entry per setting: ``own`` is the value of the file, ``off`` the value of a switched-off line of it, and
       ``default`` the value that counts when the file says nothing, from ``site`` (the defaults of ``site.yaml``)
       or ``dzo`` (what the code uses). The field is left out when there is none. A value that the kind of its
       setting cannot read comes as the text of the file, in quotes, so that a caller can show it and leave it as it
       is: do not take it for a value of that kind
   * - ``ways``
     - how the 2 restart countdowns reach the players: shown, not edited
   * - ``locals``
     - the local mods of the repository that the server does not list
   * - ``behind``
     - at most 50 commits that are in git and not on the servers yet, with author and subject
   * - ``servers``
     - the servers of the site, on the page of the site defaults

The body of a review and of a save
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

``edits`` is a list of changes, each for one server (``instance``) or for the site defaults (no ``instance``).
``action`` names what it does:

.. list-table::
   :header-rows: 1
   :widths: 20 80

   * - Action and fields
     - Does
   * - ``mod_add`` ``{"mod", "title", "server", "local"}``
     - adds ``- {id: 123}  # Title`` at the end of the active entries
   * - ``mod_remove`` ``{"mod", "n"}``
     - deletes the entry, switched on or off
   * - ``mod_off``, ``mod_on`` ``{"mod", "n"}``
     - switches the entry off (a ``#`` in front of the line) or on again
   * - ``mod_move`` ``{"mod", "n", "to"}``
     - moves the entry to its new place among all entries
   * - ``set`` ``{"setting", "value"}``
     - writes the value of the setting on its line, or into its block
   * - ``reset`` ``{"setting"}``
     - goes back to the default: the line goes
   * - ``quiet_off``, ``quiet_on`` ``{"setting"}``
     - comments the line out, or takes it back in

``base`` is the commit that the page was made from. dzo compares only what the edits change. If that part is the
same in the newest commit, the edits go on top of it, whatever else changed. ``message`` is the commit message:
valid UTF-8, at most 2000 bytes, no control characters but the ends of its lines. Without one dzo proposes it from
the changes. The author is the name of the person in dzo, else the name of the token: never the Steam ID.

The review
~~~~~~~~~~

.. code-block:: json

   {
     "files": [{"path": "instances/alpha/instance.yaml", "instance": "alpha",
                "lines": [{"op": "-", "text": "  - {id: 3808737783}  # HASHIMA"}, {"op": "+", "text": "#  - {id: 3808737783}  # HASHIMA"}]}],
     "effects": [{"instance": "alpha", "text": "at the next start, scheduled 03:00"}, {"text": "downloads 1.2 GB first (3 mods)"}],
     "warnings": [{"instance": "alpha", "text": "the items of a mod that goes disappear at the next start"}],
     "also_in": [{"instance": "beta", "title": "HASHIMA", "edit": {"instance": "beta", "action": "mod_off", "mod": "3808737783"}}],
     "along": [{"id": "ffeeddccbbaa99887766554433221100ffeeddcc", "author": "Ann", "subject": "fix"}],
     "message": "alpha: switch off HASHIMA"
   }

The lines are only the changed ones of each file: never other lines of a file, and never a secret of the site.
``effects`` say what happens and when. ``warnings`` say what a person must know. ``also_in`` is the same change on
another server, ready to add to the same save. ``along`` is the commits of others that come to the servers with
this save.

The save and its phases
~~~~~~~~~~~~~~~~~~~~~~~

``POST /config/save`` answers ``202 {"id": "..."}`` when the service of the save has started. The save runs as the
systemd unit ``dzo-apply@save.service`` and outlives the request and a restart of ``dzo serve``. One save runs at
a time. While its unit runs, a second one answers ``409`` with the record of the first, who began it and when.

``GET /config/save`` answers the record:

.. list-table::
   :header-rows: 1
   :widths: 20 80

   * - Field
     - Content
   * - ``id``, ``actor``, ``author``, ``message``, ``base``, ``edits``
     - the request of the save, as it was given
   * - ``phase``
     - ``fetching`` (fetch the branch, make the edits, check that the files load), ``downloading`` (the mods that are
       new or switched on, and the ones that the host lacks), ``checking`` (the whole site resolves, the unit sync
       and the render pass as a dry run), ``pushing`` (the commit on the branch, then the push), ``applying`` (the
       servers' checkout, then the units), and the end: ``done``, ``failed``, ``cancelled``
   * - ``began``, ``updated``, ``ended``
     - when the save began, when the record changed last, and when it ended
   * - ``download``
     - the mod that dzo downloads: ``mod``, ``title``, ``done``, ``total``, and ``waiting`` while it waits for
       another download of Steam
   * - ``round``
     - the second or third try, when the branch got a commit while the save worked on it
   * - ``commit``, ``pushed``
     - the commit of the save, and whether it is on the branch. A save that failed after its push says so: the
       change is in git, and not on the servers yet
   * - ``conflict``
     - the edits that somebody else changed in the meantime: ``edit``, ``by`` (the commit of the other), ``theirs``
       and ``yours`` (the lines of both sides)
   * - ``warnings``, ``error``
     - what the save kept going with, and why it failed. No secret is in them
   * - ``audited``
     - ``true`` when the audit log has the end of this save
   * - ``running``
     - ``true`` while the service of the save runs. It is ``true`` as well while systemd does not answer: nobody can
       be told that a save ended while it can still run. An ended save is not asked about: ``running`` is ``false``

``POST /config/save/cancel`` answers when the record says how the save ended, and after 10 seconds at the latest.
A save that has not ended then is no error: ``GET /config/save`` says how far it is. Until ``pushing`` a cancel
works, also while the save waits for Steam. From ``pushing`` on, and for an ended save, the answer is ``409``.

The errors
~~~~~~~~~~

The errors of these routes have ``{"error"}`` and, when it is known, the field of the body that is wrong:

.. list-table::
   :header-rows: 1
   :widths: 10 25 65

   * - Status
     - Fields
     - Why
   * - ``400``
     - ``field``, ``index``
     - a value or an edit that cannot be made, with the name of the field and which edit it is
   * - ``404``
     - none
     - a server that is not in the site, or a save id that no record has
   * - ``409``
     - ``blocked``, ``why``
     - the site cannot be saved from here: the values of ``blocked`` are those of the page
   * - ``409``
     - ``conflicts``
     - somebody else changed the same lines: the page shows both sides, and the person makes the change again
   * - ``409``
     - ``save``
     - another save runs, or this one is beyond its push: the record says which, and who began it
   * - ``502``, ``503``
     - none
     - the remote, Steam or the last save did not answer. Nothing was started
   * - ``503``
     - none
     - systemd did not say whether the save runs, and it can still run: ``GET /config/save`` says what its record holds,
       and ``dzo serve`` settles it
   * - ``500``
     - none
     - anything else. The text is general, and the error is in ``journalctl --user -u dzo-serve``

``403`` answers a caller without ``config.edit``, and one below the rank of an operator on the server of the page.
``429`` answers a client that asks without end: the review and the workshop item share the general limit of 120
requests a minute, the save, its cancel and the workshop item also the one of 30 a minute. ``503`` answers when this
``dzo serve`` has no pages of the site to offer.

The audit log has one entry for each save (``config.save``), each cancel (``config.save_cancel``) and each review
that was refused (``config.preview``), with the servers of the edits, the name of the person and the result. The
entry ``config.saved`` comes when the save ends, with its commit: also when it ends while ``dzo serve`` is down. A
review that works is not noted. Neither are the texts of the edits nor the values of the site.

An existing token with the role admin and no list of instances has ``config.edit`` after the upgrade. A ``dzo web``
of an older version does not use these routes, and shows no page for them.

.. _acting:

Acting
------

.. list-table::
   :header-rows: 1
   :widths: 45 25 30

   * - Request and JSON body
     - Needs
     - Does
   * - ``POST /instances/<i>/message`` ``{"text", "style", "notify_type", "title", "seconds"}``
     - ``operator``
     - message to everyone
   * - ``POST /instances/<i>/players/<steamid>/message`` ``{"text", "style", "notify_type", "title", "seconds"}``
     - ``moderator``
     - direct message. ``style``: ``chat`` (yellow), ``important`` (red), ``friendly`` (green), ``blue``, ``notification`` (on screen),
       ``expansion`` (an Expansion notification of ``notify_type``: ``toast`` (default), ``baguette``, ``activity``, ``killfeed``,
       ``market``, ``garage``; refused unless the instance's ``dzo-admin`` reports Expansion, see ``hello.features`` of the instance status),
       and for the message to everyone ``rcon`` (BattlEye ``say``, no mod needed). ``title`` (at most 64 bytes, default ``Server``) and
       ``seconds`` (default 10, at most 60) shape the two notification styles
   * - ``POST /instances/<i>/players/<steamid>/kick`` ``{"reason"}``
     - ``moderator``
     - kick an online player through BattlEye; the reason is shown to them (1 to 64 bytes). ``404`` if they are not online
   * - ``GET /instances/<i>/players/<steamid>/connection``
     - ``operator``
     - the address the player is connected from (``player.ip``)
   * - ``GET /instances/<i>/players/<steamid>/geo``
     - ``viewer``
     - where the player's current address is, from the GeoIP databases (:doc:`geoip`): ``{"country",
       "country_name"}``, and with ``player.ip`` also ``city``, ``lat``, ``lon``, ``asn`` and ``as_org``. Never
       the address itself; ``{}`` without databases or address
   * - ``POST /instances/<i>/players/<steamid>/heal``, ``.../fixgear``, ``.../kill``
     - ``operator``
     - heal the player (the diseases and the heatstroke are cured, the bleeding stops, food and water are filled,
       and a bolt that is stuck in them falls to the ground), repair everything they carry and wear, or kill them (no body). Each fails for a player who is not online, and heal and fix gear for a dead one
   * - ``POST /instances/<i>/players/<steamid>/teleport`` ``{"x", "z", "y"?}`` or ``{"to_steam_id"}``
     - ``operator``
     - teleport; without ``y`` the player lands on the surface
   * - ``POST /instances/<i>/players/<steamid>/give`` ``{"type", "quantity", "health", "target", "attachments"}``
     - ``operator``
     - spawn an item (``target``: ``inventory``, ``hands``, ``ground``;
       ``health`` 0 to 1; ``attachments`` true: the item gets the kit the game's own debug spawn
       gives it, such as a battery for a flashlight; when that leaves it bare, the mod fits the parts it
       found in the item configs, cached in ``profiles/dzo/admin/kits.json`` and scanned again when the
       class list changes or a part no longer fits). ``quantity`` is passed to the game's
       ``SetQuantity``: ``0`` makes the item empty (a class that cannot exist empty is deleted by the game),
       a number above what one stack holds makes as many stacks as it needs, at most 50. ``-1`` leaves the
       quantity at what the game makes of a new item (also when ``quantity`` is left out) and ``-2`` fills one
       stack to the class's maximum; the web forms and ``dzo player`` take ``default`` and ``max`` for them
   * - ``POST /instances/<i>/spawn`` ``{"type", "quantity", "health", "x", "z", "attachments"}``
     - ``operator``
     - spawn an item on the ground at a position, as ``give`` with ``target`` ``ground`` does at a player
   * - ``POST /instances/<i>/spawn-vehicle`` ``{"type", "x", "z"}``
     - ``operator``
     - spawn a vehicle on the ground at a position, with the parts and fuel of the game's debug spawn. A lifetime
       that ``types.xml`` gives its class and that is shorter than one day (86400 seconds) is raised to one day,
       so the economy does not delete it while players are online; a longer lifetime stays. Needs dzo-admin 0.13.0
   * - ``POST /instances/<i>/vehicles/<id>/repair`` ``{"scope"}``
     - ``operator``
     - ``all`` (repair, refuel and fit missing parts), ``engine``, ``parts``,
       ``wheels``, ``fluids`` (refuel) or ``missing`` (fit missing parts). ``parts`` and ``all`` fill every battery
       of the vehicle to full after the repair of its health; a damaged battery stores less, so a charge before the
       repair stays below full. ``wheels`` does not touch a battery: a battery is no wheel. Needs dzo-admin 0.13.0
       for the charge
   * - ``POST /instances/<i>/vehicles/<id>/flip``
     - ``operator``
     - stand the vehicle upright where it is and keep its heading, with speed and spin at zero. It keeps its own
       height when that is already above the surface, so one under a roof or under a bridge stays there. A vehicle
       that is more than 0.5 m below the ground (``underground``) goes to the highest surface over it, upright and
       above the ground, which also holds for one in a bunker or a cave. A boat goes 1 m above the water. An
       unoccupied motorbike or bicycle gets its kickstand. Needs dzo-admin 0.11.1 for the placement by the collision
       box, and 0.13.1 for the rest
   * - ``POST /instances/<i>/vehicles/<id>/uncover``
     - ``operator`` (``vehicle.repair``)
     - take an Expansion vehicle out from under its cover. The cover comes off and the vehicle stands where it stood. The
       vehicle gets a new id, and the result message names it: ``uncovered as <new id>``. The mod answers ``422`` with
       ``the vehicle is not covered`` for a vehicle without a cover, and with ``the cover could not be restored`` when the
       restore fails. Answers ``409``
       ``the dzo-admin mod of this instance does not report vehicle keys; update it or load the Expansion module`` when the mod's hello lacks the
       ``vehicle_keys`` feature, so an old mod is never sent a command it cannot run; ``503`` when the mod is not connected.
       Needs dzo-admin 0.12.0
   * - ``POST /instances/<i>/vehicles/<id>/unlock``
     - ``operator`` (``vehicle.delete``)
     - remove the Expansion lock of a vehicle: anyone can open and drive it, and the owner's key locks it again. dzo refuses
       a covered vehicle; uncover it first. The mod answers ``422`` with ``the vehicle has no Expansion lock`` or with
       ``the vehicle is not locked``. Same ``409`` and ``503`` as ``uncover``. Needs dzo-admin 0.12.0
   * - ``POST /instances/<i>/vehicles/<id>/unregister-key``
     - ``operator`` (``vehicle.delete``)
     - unpair the key of a vehicle and remove its lock; the lock state resets and the owner is removed. This cannot be undone.
       dzo refuses a covered vehicle; uncover it first. The mod answers ``422`` with ``the vehicle has no key``. Same ``409``
       and ``503`` as ``uncover``. Needs dzo-admin 0.12.0
   * - ``POST /instances/<i>/vehicles/<id>/move`` ``{"x", "z"}``
     - ``operator`` (``player.teleport``)
     - put the vehicle at ``x``/``z``, upright, at rest and with its heading, to pull a stuck one out. The underside of its collision box goes 0.3 m above the highest surface there (ground, water, road or roof); a boat goes 1 m above the water. Players inside
       stay seated and move with it, but only up to ``admin.move_occupied_max`` metres (default 200; 0 refuses those moves), with
       their damage and the vehicle's switched off for about 3 seconds. Refused: a position outside the world, a covered
       Expansion vehicle, a vehicle that is not there. Needs dzo-admin 0.7.0.
   * - ``POST /instances/<i>/vehicles/<id>/retrieve`` ``{"x", "z"}``
     - ``operator`` (``player.teleport``)
     - take a vehicle stored in the Expansion virtual garage out of it and place it on the ground at ``x``/``z``. Answers ``409``
       ``the dzo-admin mod of this instance does not report the garage; update it`` when the mod's hello lacks the ``garage``
       feature, so an old mod is never sent a command it cannot run; ``503`` when the mod is not connected
   * - ``POST /instances/<i>/vehicles/<id>/spawnmove`` ``{"x", "z"}``
     - ``operator`` (``player.teleport``)
     - move the garage spawn point of a stored vehicle to ``x``/``z``: it stays stored and comes back there when its owner
       retrieves it. Same ``409`` and ``503`` as ``retrieve``
   * - ``POST /instances/<i>/flags/<id>/raise``
     - ``operator``
     - raise a territory flag to the top of its pole and fill its timer (the 40 days a freshly raised flag has); ``<id>`` is the id of its marker on the ``Flags`` layer
   * - ``POST /instances/<i>/flags/<id>/charge``
     - ``operator``
     - fill the battery of every vanilla codelock inside the radius of a flag: the ``Battery9V`` in its battery slot is set to full and its energy manager is switched on again. The radius is the size of the flag's Expansion territory, else the 60 metres the game itself uses for a flag. A codelock without a battery stays without one. The result message is ``charged N batteries; M codelocks without battery``. Answers ``409`` when the mod's hello lacks the ``base_actions`` feature, ``503`` when it is not connected
   * - ``POST /instances/<i>/flags/<id>/members`` ``{"steam_id"}``
     - ``operator`` (``territory.edit``)
     - add a player to the Expansion territory of a flag as a plain member. dzo derives the BI GUID Expansion keys a member by from the Steam ID and names the member with the name the player database knows, or with the Steam ID when it knows none. A Steam ID that is not one answers ``400``; a player who already is a member, and a flag without a territory, answer ``422`` with the mod's message (``already a member``, ``flag has no territory``). Same ``409`` and ``503`` as ``charge``. Needs dzo-admin 0.10.0
   * - ``DELETE /instances/<i>/flags/<id>/members/<guid>``
     - ``operator`` (``territory.edit``)
     - remove a member of the territory by their BI GUID (44 characters of URL-safe base64). The owner (rank ``admin``) cannot be removed: the mod answers ``422`` ``the owner cannot be removed``, and ``not a member`` for a GUID that is none. Same ``409`` and ``503`` as ``charge``
   * - ``POST /instances/<i>/players/<steamid>/group`` ``{"group_id", "expect"}``
     - ``operator`` (``group.edit``)
     - move an online player into the Expansion group ``group_id``, or out of every group with ``-1``. ``expect`` is
       the group the caller saw, as a string (``"7"``, or ``"-1"`` for none). The mod checks it before it writes and
       refuses with ``422`` when the player is in another group by now. Both fields are required: a body without
       ``group_id`` or ``expect`` answers ``400`` ``missing group_id`` or ``missing expect``, and nothing is queued.
       A missing ``group_id`` never means ``0``. The call answers ``409`` ``player not online`` for a Steam ID that is
       not in the player list, and ``409`` when the mod's hello lacks ``expansion_groups``. A group id below ``-1``, an
       ``expect`` that is no number, and a change to the group the player is in already answer ``400``. Same ``503``
       as ``charge``. Audited as ``player.group``
   * - ``POST /instances/<i>/players/<steamid>/faction`` ``{"faction", "expect"}``
     - ``operator`` (``faction.edit``)
     - set the Expansion AI faction of an online player. ``"faction": ""`` removes the faction. ``expect`` is the
       faction the caller saw (``""`` for none). Both fields are required, and an empty string is a value: a body
       without ``faction`` answers ``400`` ``missing faction``, one without ``expect`` ``400`` ``missing expect``.
       A name the mod did not list in its hello, and a change to the faction the player has already, answer
       ``400``. The mod refuses with ``422`` when the faction changed meanwhile. Same ``409`` as ``group``, with the
       ``expansion_factions`` feature. Audited as ``player.faction``
   * - ``POST /instances/<i>/flags/<id>/owner`` ``{"steam_id", "expect"}``
     - ``operator`` (``territory.edit``)
     - make an online player the owner of the territory of a flag. dzo derives the BI GUID from ``steam_id``. ``expect``
       is the BI GUID of the owner the caller saw. The old owner becomes a plain member, and the mod refuses with
       ``422`` when the owner changed meanwhile. Both fields are required (``400`` ``missing steam_id`` or
       ``missing expect``). A Steam ID that is not one, an ``expect`` that is no BI GUID, and the owner who is the
       owner already answer ``400``. ``409`` ``player not online`` when the new owner is not in the player list; only
       the new owner has to be online. ``409`` when the mod's hello lacks ``territory_owner``. Audited as
       ``territory.owner``
   * - ``POST /instances/<i>/flags/<id>/destroy`` ``{"confirm"}``
     - ``admin`` (``base.destroy``)
     - delete everything in scope inside the radius of the flag (as for ``charge``) and the flag last: loose items and containers, dead bodies, vehicles without crew, the parts of the base, and, from dzo-admin 0.10.1, the attachments and the built parts of rebuildable houses (the houses stay). ``confirm`` has to be the name of the territory, or the id of the flag when it has no territory, with surrounding spaces ignored: anything else answers ``400`` ``confirm does not match the territory name`` or ``confirm does not match the flag id``, and an unknown flag ``404``. The call answers at once with ``destroying N objects``; the mod then deletes 20 objects a second and reports the end as a ``base_destroyed`` event (see :ref:`event-feed`). A flag that is already being destroyed answers ``422`` ``already being destroyed``. Same ``409`` and ``503`` as ``charge``
   * - ``GET /instances/<i>/vehicles/unused?days=<n>&owner=<o>``
     - ``operator`` (``vehicle.delete``)
     - the preview of a cleanup: the vehicles nobody has driven for more than ``days`` days, oldest first, as ``{"days", "owner", "tracked_since", "vehicles"}``. ``days`` is a whole number from 1 to 3650; anything else answers ``400`` ``days must be a whole number from 1 to 3650``. ``owner`` selects by ownership: ``all`` (the default, also for an empty value) takes every vehicle, ``owned`` only a vehicle that has an owner, ``unowned`` only a vehicle without one. A vehicle is owned when its ``owner`` field is not empty, which is the name on the Expansion key chain, so the filter needs the Expansion mod. Any other value answers ``400`` ``owner must be all, owned or unowned``. The answer echoes the filter it applied as ``owner``. A vehicle counts as unused from its ``last_driven`` time, or from ``first_seen`` when it was never seen driven (so a new vehicle is not offered before ``days`` days after dzo first saw it). Vehicles with someone inside, covered or garage-stored Expansion vehicles and vehicles without any recorded time are never listed. ``tracked_since`` is the oldest ``first_seen`` among all vehicles on the map, not only the matching ones: dzo cannot know about drives before it. Answers ``409`` ``the dzo-admin mod of this instance does not report drivers; update it to 0.8.0`` when the mod's hello lacks the ``driver`` feature, because every vehicle would look never driven; ``503`` when the mod is not connected; ``500`` when the records cannot be read. The list is not capped by the API (the web preview shows the 500 longest unused, as a cleanup takes at most 500 ids). Needs dzo-admin 0.8.0
   * - ``POST /instances/<i>/vehicles/cleanup`` ``{"days", "owner", "ids"}``
     - ``operator`` (``vehicle.delete``)
     - delete the vehicles of a confirmed preview: ``ids`` holds 1 to 500 vehicle ids (``400`` ``at most 500 vehicles per cleanup`` otherwise), ``days`` and ``owner`` are as above, and an empty ``owner`` is ``all``. The request checks ``owner`` again for every id: a vehicle whose ownership changed since the preview is skipped with the reason ``owner changed``. Every id is checked again against the current vehicle list at this moment, and one that is no longer unused is skipped, the others are deleted. It never uses ``force``. The answer is ``{"deleted": [ids], "skipped": [{"id", "reason"}], "pending": [{"id", "command"}]}`` with the reasons ``not on the map``, ``stored in the Expansion garage``, ``crew inside``, ``covered by Expansion``, ``owner changed`` and ``used since the preview`` (driven or first seen again within ``days`` days); a command that cannot be queued is skipped with its error. The answer is the mod's: the request queues one ``vehicle_delete`` per remaining id and waits for all of the answers under one deadline of 25 seconds. A vehicle is in ``deleted`` only when the mod answered OK; one the mod refused (a player got in, the vehicle is in use) is in ``skipped`` with the mod's message as the reason, and one the mod did not answer in time is in ``pending`` with the id of its ``vehicle_delete`` command: it stays queued and can still be deleted, and ``GET /instances/<i>/commands/<command>`` tells the outcome later (the hub gives up on a command after 30 seconds unanswered and reports ``admin: the mod did not answer in time``). The request counts once against the rate limit of the token, not once per vehicle. Each id writes an audit entry with the action ``vehicle_delete``, the vehicle as target and the detail ``cleanup: not driven for <days> days``; each entry is written from the real answer: ``ok`` with the mod's message for a deleted vehicle, not ``ok`` with the reason (ours or the mod's) as result for a skipped one, and not ``ok`` with ``no answer yet, the mod may still delete it (command <command>)`` for a pending one. A request refused by the rate limit (``429``) writes one entry with the target ``<n> vehicles`` and the result ``rate limit reached, try again in a minute``. The ``409`` and ``503`` answers are as for the preview
   * - ``DELETE /instances/<i>/vehicles/<id>``
     - ``operator``
     - delete a vehicle. A vehicle with crew inside is never deleted: the call answers ``422`` with the message ``vehicle has crew inside`` and the vehicle stays, because the DayZ 1.30 server crashes about 19 seconds after it deletes a vehicle that a player sits in. An old ``?force=1`` in the query is ignored. dzo never sends ``force`` to the mod, so an older dzo-admin refuses the delete too; dzo-admin 0.9.1 also ignores ``force`` from an older dzo

The game server carries out the actions, so the call waits for its answer:

* ``200`` with ``{"id", "ok": true}``: done.
* ``422`` with ``{"ok": false, "message"}``: the game server refused (for
  example the player is not online).
* ``503``: the instance's dzo-admin is not connected. ``504``: it did not answer
  in time.
* ``400``: the request is invalid, or the class is denied on this instance.
* ``429``: rate limit (120 actions per minute per token, 30 per minute per
  target).
* ``?wait=<seconds>`` changes how long to wait (default 10, at most 25).
  ``?wait=0`` returns ``202`` with a command ``id`` at once; poll
  ``GET /instances/<i>/commands/<id>`` (``202`` while pending). A result stays
  readable for 10 minutes after the mod answered (or the command timed out after
  30 seconds). After that, and for an id that was never given out, the answer is
  ``404`` ``unknown command (results are kept for 10 minutes)``.

dzo writes every action, including refused and rate-limited ones, to the audit
log (``${paths.db}/audit.jsonl``) with the actor, the source, the target and the
result.

.. _event-feed:

Event feed
----------

``dzo serve`` keeps the newest 1000 game events of every instance and serves them on
``GET /instances/<i>/feed`` and the ``feed`` events of the stream. dzo also writes them to
``${paths.db}/feed/<instance>.jsonl`` (mode ``0600``, one JSON object per line), so the feed is not empty
after ``dzo serve`` restarts. The file holds chat and positions, which is personal data. It keeps at most
the newest 1000 events per instance, and it is safe to delete; the feed then starts empty. dzo cuts the
text fields of an event from the mod to a fixed length and marks the cut with ``…``: ``text`` 512
characters, ``name`` and ``target_name`` 64, ``weapon``, ``object`` and ``cause`` 128, and ``kind``,
``channel`` and the Steam IDs 32. When dzo reads the file at start, it skips a line that is
longer than 1 MiB or does not parse, and still reads the lines after it.

Every event has an ``id`` (dzo's, increasing per instance), a ``time`` and a ``kind``. The other fields are
present when they apply:

.. list-table::
   :header-rows: 1
   :widths: 25 75

   * - Field
     - Meaning
   * - ``steam_id``, ``name``, ``ai``
     - the actor: the killer, the player who built, joined, chatted. ``ai`` is true for an Expansion AI (no Steam ID)
   * - ``target_steam_id``, ``target_name``, ``target_ai``
     - the victim of a ``kill`` or ``death``, or the player an admin action was for
   * - ``has_pos``, ``x``, ``y``, ``z``
     - where it happened (the victim's position for a kill)
   * - ``weapon``, ``distance``
     - a ``kill``: the weapon (``fists`` without one, a vehicle for a road kill) and the distance in metres, 0 for melee
   * - ``cause``
     - a ``death``: ``self``, ``infected``, ``animal``, ``explosion``, ``vehicle`` or ``other``
   * - ``object``, ``channel``, ``text``
     - the part, item or killer class; the chat channel; the chat text, kick reason or the details of the event
   * - ``oid``
     - the id the base object has on the map, the same id as in the bases list and in the markers: a ``build``
       or ``repair`` of a territory flag or of a rebuilt house carries it, so dzo can record who built or
       repaired that object. Left out for a fence, a watchtower or a tent, which have no base record. Needs
       dzo-admin 0.9.0

The kinds:

.. list-table::
   :header-rows: 1
   :widths: 25 75

   * - Kind
     - Happened
   * - ``kill``, ``death``
     - a player or an AI was killed by someone, or died without a killer
   * - ``connect``, ``disconnect``
     - a player joined or left
   * - ``chat``, ``kick``
     - in-game chat and BattlEye kicks, from BattlEye RCon (needs RCon, as bans do). BattlEye gives only the name of a chat sender, so a chat event has a ``steam_id`` only when one online player has that name. It has none when another online name could also have sent the line (for example the players ``Victim`` and ``Victim: x`` for the line ``Victim: x: text``)
   * - ``build``, ``repair``, ``dismantle``, ``destroy``, ``lock_cut``
     - base building and raiding: a part built or repaired, a part taken apart or destroyed, a combination lock
       cut. A ``repair`` needs dzo-admin 0.9.0
   * - ``base_destroyed``
     - a base destroy that dzo started came to its end: ``text`` is the confirmation (the name of the territory,
       or the id of the flag), ``object`` the number of objects the mod deleted, and the position the place of
       the flag. A flag that is gone without such an event was deleted by hand, or a server restart stopped the job
   * - ``flag_raised``, ``flag_lowered``
     - a territory flag moved
   * - ``stash_buried``, ``stash_dug_up``
     - a stash buried or dug up
   * - ``admin``
     - an action of an operator that changes the world, from the audit log: teleport, spawn, vehicle and flag actions, kill, heal and fix gear, and kicks and bans (create, edit, revoke) with their reasons. Messages (private and broadcast), evidence and lookups are not in the feed, because the feed needs only ``view``. They stay in the audit log (``audit.view``). A ban shows only on the feed of its instance; a ban on more than one instance, or a global ban, is only in the audit log
   * - ``dropped``
     - the mod's buffer overflowed; ``text`` is the number of events lost

.. _affiliations:

Groups, factions and territories of a player
--------------------------------------------

With DayZ Expansion, dzo-admin reports the groups (parties), the AI factions and the territory owners. The
instance lists and the player detail show them. The mod announces each part in its hello:
``expansion_groups``, ``expansion_factions`` and ``territory_owner``. An instance without the feature shows
nothing and answers ``409`` to the edit calls.

``affiliations`` in ``GET /players/<steamid>`` has one item per instance. Each item has:

.. list-table::
   :widths: 25 75

   * - ``instance``
     - the instance name
   * - ``group``
     - ``id``, ``name`` and ``owner`` (true when the player owns the group). Left out when the player is in no group
   * - ``territories``
     - ``flag``, ``name`` and ``rank`` (``owner``, ``moderator`` or ``member``) of each territory the player
       belongs to. dzo matches the player by the BI GUID in the member lists. Only a caller with the ``operator``
       role sees it, as for the bases list
   * - ``faction``
     - the AI faction. For an online player it is the live one. For an offline player it is the last faction dzo saw
       on that instance. An empty string means no faction. Left out when dzo knows none
   * - ``faction_seen``
     - when dzo first saw the player with this faction (RFC 3339). Only for an offline player; left out for a live
       faction

Every edit call needs the value the caller saw in ``expect``. The mod compares it with the live value before it
writes. A page that is out of date gets a refusal, and nothing changes.

.. _bases:

Bases
-----

``GET /instances/<i>/bases`` lists the bases of an instance. One item is one territory flag or one rebuilt
house. The route needs ``view``. dzo-admin marks a base for operators only, so a viewer gets ``[]``.

.. list-table::
   :header-rows: 1
   :widths: 22 78

   * - Field
     - Meaning
   * - ``id``
     - the id of the object on the map: ``f`` and the persistent id of a flag, ``r`` and the persistent id
       of a house. A flag or a house without a persistent id gets ``f<type>@<x>,<z>`` or ``r<type>@<x>,<z>``
   * - ``kind``
     - ``flag`` or ``house``
   * - ``name``
     - the name of the base, from the naming rules below
   * - ``territory``
     - the name of the Expansion territory the base lies in. Left out when it lies in none
   * - ``type``
     - the class of the object: the class of the flag for a flag, ``TerritoryFlag`` or a subclass such as
       ``DayZed_TerritoryFlag``, and the class of the building for a house, for example ``Land_House_1W01``
   * - ``x``, ``z``
     - the position of the object on the ground, in map coordinates
   * - ``ttl``
     - the time left in seconds. For a flag the refresher time, for a house the time until decay wears its
       first part down to the floor. Left out when no time is left, or when the object does not decay
   * - ``expired``
     - set for a flag whose refresher expired
   * - ``parts``
     - for a house, the parts built of the parts of the building, for example ``3/7``
   * - ``decay``
     - for a house, ``off`` when the server turns decay off, else ``worn down`` when there is no time to
       count down
   * - ``owner``
     - for a flag with a territory, the owner of the territory: ``guid`` (the BI GUID, the hashed Steam ID
       the game reports), and ``steam_id`` and ``name`` of that player when the player database knows the
       GUID. dzo leaves ``steam_id`` out for an owner who never connected to these servers, and then takes
       the name the mod reports
   * - ``members``
     - the members of the flag's Expansion territory: ``guid`` (the BI GUID), ``rank`` (``owner``, ``moderator``
       or ``member``) and ``name``, plus ``steam_id`` when the player database knows the GUID. Left out for a
       flag without a territory
   * - ``territory_id``
     - the Expansion territory of the flag, left out when it has none
   * - ``destroying``
     - how many objects a running base destroy still has to delete, left out when none runs
   * - ``radius``
     - the radius of the flag's base actions in metres: the size of its territory, else the 60 metres the game
       itself uses for a flag
   * - ``built_by``, ``built_at``
     - the player who built the object and the time of that build (RFC 3339), from the structure records
   * - ``worked_by``, ``worked_at``, ``work_kind``
     - the player who last built or repaired a part of the object, that time, and ``build`` or ``repair``

The naming rules:

* A flag with a territory takes the name of the territory.
* A house takes the name of the territory it lies in.
* Any other flag is a ``Flag``.
* Any other house takes the class of the building.

A house lies in a territory when the distance on the ground from its position to the centre of the territory
circle is at most the radius of the circle. When two territories overlap, the nearer centre wins.

dzo sorts the list by ``name``, and by ``id`` when two names are equal. A rebuilt well and a tunnel entrance
are no bases, and the list leaves them out.

``built_by``, ``built_at``, ``worked_by``, ``worked_at`` and ``work_kind`` come from the structure records in
``dzo.sqlite``. dzo records them from dzo-admin 0.9.0 on, and only from a mod that reports the ``builders``
feature. An object that nobody built or repaired since then has no record, and the fields are left out. The
fields are also left out when ``dzo serve`` runs without the database. A failing read of the records answers
``500`` with ``the structure records could not be read``.

Bans and evidence
-----------------

These routes need the ban database of ``dzo serve`` (``503`` without it);
:doc:`moderation` describes them. A restricted token sees and changes only the
bans that apply to its instances.

.. list-table::
   :header-rows: 1
   :widths: 45 20 35

   * - Request and JSON body
     - Needs
     - Does
   * - ``GET /bans[?state=active|expired|revoked&instance=&q=&limit=]``
     - ``moderator``
     - bans, newest first (``q``: Steam ID, GUID, IP, text in the reason or a player name; ``limit`` at most 1000)
   * - ``POST /bans`` ``{"steam_id", "guids", "ips", "reason", "message", "expires_at", "scope", "instances", "evidence"}``
     - ``moderator``
     - create a ban; ``expires_at`` null is permanent. ``201`` with ``{"ban", "sync"}``, where ``sync`` says ``ok`` or
       ``pending: <why>`` per instance. A moderator gives bans of up to 7 days; longer ones and IPs need
       ``operator``, ``scope`` ``global`` needs ``admin`` and a token for every instance
   * - ``GET /bans/<id>``
     - ``moderator``
     - one ban
   * - ``PUT /bans/<id>`` (the full ban, as for ``POST``)
     - ``moderator``
     - change a ban; only its creator or an ``admin`` can
   * - ``POST /bans/<id>/revoke`` ``{"reason"}``
     - ``moderator``
     - end a ban now; it stays in the list and the history
   * - ``GET /bans/<id>/history``
     - ``moderator``
     - every change with the actor and the old and new values
   * - ``GET /evidence?steam_id=&guid=&ip=``
     - ``moderator``
     - evidence filed against a player
   * - ``POST /evidence`` ``{"steam_id" or "guid" or "ip", "instance", "kind", "body"}`` or ``multipart/form-data`` with the same fields and a ``file``
     - ``detector``
     - file a log (``kind`` ``log``, ``body`` at most 64 KiB), a note, or an image (PNG, JPEG or WebP, at most 5 MiB; ``body`` is the caption)
   * - ``GET /evidence/<id>``, ``GET /evidence/<id>/file``
     - ``moderator``
     - one item, and its image (always served as an image type, with ``nosniff``)
   * - ``GET /players/<steamid>/identities``
     - ``moderator``
     - the GUIDs and IPs the player was seen with, per instance, and how many other Steam IDs share each IP
   * - ``GET /players?q=&instance=&flagged=&online=&sort=&dir=&limit=&offset=``
     - ``moderator`` (``player.history``)
     - the player database: ``{"players": [...], "total": n}``, most recently seen first. ``q`` is a Steam ID, a BattlEye GUID, a
       BI GUID (the hashed Steam ID the game reports, what DayZ Expansion knows players by) or a
       part of any name the player used; ``flagged=1`` keeps players with a BattlEye ban, a Steam ban or a ban of ours; ``online=1`` keeps the players who are on an
       instance now (with ``instance`` set, on that one);
       ``sort`` orders by ``name``, ``last`` (last seen), ``first`` (first seen), ``be`` (BattlEye ban), ``steam`` (Steam
       ban) or ``here`` (banned on our servers), ascending, or descending with ``dir=desc``; another value is a 400. Without ``sort``
       the newest come first. ``limit`` defaults to 50 and is at most 200. A token for some instances only sees players seen on them.
       Every player carries ``instances`` (the instances the player played on) and ``online``. ``online_on`` lists the
       instances the player is on now, newest session first. It names only instances the token may see, and it is
       absent for a player who is offline
   * - ``GET /players/<steamid>``
     - ``moderator`` (``player.history``)
     - one player: names, per-instance totals, the newest 50 sessions, BattlEye's answer per game (``be``), what Steam
       said, our bans that name the player (``bans``), where the player was seen (``identities``, addresses only with
       ``ip.history``), the Steam friends who also played here (``friends_seen``, at most 10) and the Steam ``profile_url``.
       Every player carries both GUIDs next to the Steam ID: ``guid`` (BattlEye's) and ``bi_guid`` (the hashed Steam ID the
       game reports, what DayZ Expansion knows players by). ``affiliations`` lists, for each instance you may view
       whose mod reports Expansion groups, factions or territory owners, what that instance says about the player
       (see :ref:`affiliations`)
   * - ``POST /players/<steamid>/lookup``
     - ``moderator`` (``player.history``)
     - ask BattlEye and Steam about the player now and answer the fresh record (audited as ``player.lookup``). ``429`` for a
       player looked up in the last 10 minutes, ``502`` when a source fails, ``503`` without lookups

Errors
------

Errors are ``{"error": "<text>"}`` with a matching status:

* ``401`` for a missing or invalid token
* ``403`` for a role without the permission
* ``404`` for an unknown instance or one the token cannot use

Markers and roles
-----------------

A marker is shown to roles at least as high as its ``visibility``. Markers
without one are visible to ``admin`` only.
