.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Configuration
=============

dzo has two kinds of configuration:

* the **operator configuration** in ``/etc/dzo/config.yaml``: paths, the site
  repository, products, notification targets, web and exporter settings;
* the **site repository**: everything about your servers, in git.

Secrets (Steam session, RCon passwords, webhook URLs, keys) are never in git.
They live in ``paths.secrets`` with mode 0600.

Operator configuration
----------------------

``/etc/dzo/config.yaml`` is optional: every key has a built-in default, and a file
only has to contain what you change. The example lists **every** key with its
built-in value (``# default`` marks a value that is the default, other values are
examples). Keys that are not set in the file keep the default; a key that is set
replaces it. For ``products``, dzo adds the entries of the file to the
built-in ones. An entry of the same name replaces the built-in entry as a whole.

.. code-block:: yaml

   binary: /usr/bin/dzo              # default

   paths:
     data: /var/lib/dzo              # default
     instances: ${data}/instances    # default
     snapshots: ${data}/snapshots    # default
     logs: ${data}/logs              # default
     cache: ${data}/cache            # default
     secrets: ${data}/secrets        # default
     db: ${data}/db                  # default
     site: ${data}/site              # default

   podman:
     mode: local                     # default

   site:
     remote: ssh://git@<git host>/<you>/dayz-site.git   # default: empty (not configured)
     branch: main                                 # default: empty, required with remote
     deploy_key_path: /var/lib/dzo/secrets/site_ed25519   # default: empty (ssh's own keys)
     auto_push: false                             # default: the web interface cannot save

   steam:
     account: <steam account name>   # default: empty
     profile_lookup: true            # default
     web_api_key_file: /var/lib/dzo/secrets/steam-web-api.key   # default: none (no Web API key)

   products:                         # the two entries below are built in
     dayz-stable:
       app_id: 223350
       workshop_app_id: 221100
       beta_branch: ""               # default: none (the public branch)
     dayz-experimental:
       app_id: 1042420
       workshop_app_id: 221100
       beta_branch: ""

   notify:
     discord:                        # default: none
       - {name: default, url: "https://discord.com/api/webhooks/<id>/<token>"}
       - {name: admins,  url: "https://discord.com/api/webhooks/<id>/<token>"}

   serve:                            # `dzo serve`, see the API page
     enabled: null                   # default: unset (see below)
     installation: default           # default
     listen: 127.0.0.1:8080          # default
     mod_listen: 127.0.0.1:2400      # default
     allow_insecure_http: false      # default
     ip_retention_days: 90           # default (unset = 90)
     vacuum_days: 7                  # default (unset = 7)
     db_backup_hours: 24             # default (unset = 24); 0 = off, at most 87600
     db_backup_keep: 7               # default (unset = 7)
     session_retention_days: 365     # default (unset = 365)
     audit_ip_retention_days: 90     # default (unset = 90)
     geoip_dir: /var/lib/GeoIP       # default
     geoip_legacy_dir: /usr/share/GeoIP   # default
     tls:                            # default: none (plain HTTP on listen)
       cert_file: /etc/dzo/tls/serve-cert.pem   # default: empty
       key_file: /etc/dzo/tls/serve-key.pem     # default: empty
       client_ca_file: /etc/dzo/tls/ca.pem      # default: empty (no client certificates)
     web_url: https://dzo.example.invalid       # default: none (user logins are off)
     login:
       session_idle_hours: 12        # default (unset = 12)
       session_max_days: 7           # default (unset = 7)

   web:                              # `dzo web`, see the web interface page
     enabled: null                   # default: unset (see below)
     listen: 127.0.0.1:8081          # default
     allow_insecure_http: false      # default
     assets: ""                      # default: none (the built-in copies)
     docs_dir: /usr/share/doc/dzo/html   # default
     flags_dir: ""                   # default: none (the built-in flags)
     tls:                            # default: none (plain HTTP on listen)
       cert_file: /etc/dzo/tls/web-cert.pem     # default: empty
       key_file: /etc/dzo/tls/web-key.pem       # default: empty
       client_ca_file: /etc/dzo/tls/ca.pem      # default: empty (no client certificates)
     api:                            # default: none (this host's API, see below)
       url: https://dzo.example.invalid:8080    # default: none
       token_file: /var/lib/dzo/secrets/web.token   # default: none
       ca_file: /etc/dzo/tls/serve-ca.pem       # default: none (the system's CAs)
     trusted_proxies: ["192.0.2.10", "198.51.100.0/24"]   # default: none

   map_tiles:                        # `dzo map tiles build`, see the admin map page
     maps:                           # default: none
       enoch: {source: /srv/dayz/mapsources/worlds_enoch_data.pbo}

   exporter:                         # `dzo exporter`, see the monitoring page
     listen: ":9464"                 # default
     tls:
       cert_file: /etc/dzo/tls/cert.pem    # default: empty (plain HTTP)
       key_file: /etc/dzo/tls/key.pem      # default: empty
       client_ca_file: /etc/dzo/tls/ca.pem # default: empty (no client certificates)
     allow: ["192.0.2.0/24"]         # default: none (every address can connect)
     bearer_token_file: /var/lib/dzo/secrets/exporter.token   # default: empty (no token)

dzo reads the settings of ``serve``, ``web`` and ``exporter`` when the service starts;
it reads the others when a command runs. ``dzo setup`` and ``dzo site validate`` check
the file and print what is wrong. A key dzo does not know is ignored.

``binary``
   The dzo executable the units run and mount into the containers. Must be an absolute path.
   A host that deploys by hand points it at a directory it can write. A new build then
   moves into place while the old one runs.

``paths``
   Every directory dzo manages; all must be absolute. ``data`` is the root. The other paths
   can contain ``${data}``; dzo replaces it with the value of ``paths.data``, so setting only
   ``data`` moves everything. ``instances`` and ``snapshots`` must be on the same btrfs
   filesystem (see :doc:`installation`). ``logs`` is the archive of rotated profile logs.
   ``cache`` holds downloaded server builds and mods. ``secrets`` holds the Steam session,
   RCon passwords and tokens (mode 0600). ``db`` holds the databases (bans, player
   sightings). ``site`` holds the checkout of the site repository.

``podman.mode``
   How the instances run. ``local`` (the default) runs each one as a quadlet of this host's podman.
   ``remote`` (the :doc:`container appliance <container>`) runs them as plain systemd units
   supervised by ``dzo instance supervise``, through the podman of ``CONTAINER_HOST``. dzo refuses
   any other value when the configuration loads, with ``podman.mode: must be "local" or "remote",
   got "<value>"``. A change takes effect at the next ``dzo units sync`` and, for a running
   instance, at its next restart; nothing is lost.
   In ``remote`` mode the game containers belong to the host's podman, which cannot see the
   appliance's own binary. So ``dzo units sync`` copies the ``binary`` to
   ``<paths.data>/bin/dzo`` and the containers mount that copy for their health checks.
   ``dzo units sync`` replaces the copy atomically and only when its content changed. A running
   container keeps the copy it started with, as it keeps ``/usr/bin/dzo`` on a native install.

``site``
   The site repository, see below.

   ``remote``
      The git URL (``ssh://git@host/path.git``, ``https://...``) or a local path of the site
      repository. The URL check refuses the scp-like form ``git@host:path``; write it as
      ``ssh://git@host/path``. Empty means "not configured yet":
      ``dzo setup`` and the diagnostic commands still run without it.
   ``branch``
      The branch to check out. Required when ``remote`` is set.
   ``deploy_key_path``
      An SSH private key (normally below ``paths.secrets``) used to fetch and push the
      site repository. Empty uses ssh's own keys and agent.
   ``auto_push``
      ``true`` pushes the commit of ``dzo site commit -m <message>`` to the checkout's ``origin`` remote at
      once. ``false`` only commits it in the checkout.

      ``dzo mod add``, ``dzo mod remove`` and ``dzo instance mods move`` edit
      ``instances/<name>/instance.yaml`` and leave the change uncommitted. Commit it with
      ``dzo site commit -m <message>``. With ``true`` that command also pushes it to ``origin``.

      The web interface needs ``true`` to change the site. A save always commits and pushes to ``remote``. With
      ``false`` the pages of the mods and the update times are read-only, and ``dzo site save`` and the save
      routes refuse to run with the reason and the key to set (:ref:`mods-and-times`).

      A save needs a remote that answers and credentials that can push to ``branch`` (for example,
      ``deploy_key_path``, SSH keys or HTTPS credentials). The save fetches the branch and makes the edited
      lines. It downloads the mods that the change needs and checks the whole site. Then it commits the edited
      files, pushes them and applies them on the servers. It writes one commit, with the name of the person who
      saved.

      A change of ``auto_push`` counts at the next look at the pages, without a restart. ``remote``,
      ``branch`` and ``deploy_key_path`` are read when ``dzo serve`` starts. A changed key or URL counts for
      web saves after a restart of ``dzo serve``; for ``dzo site commit``, also update the checkout's remote
      with ``git -C <paths.site> remote set-url origin <new URL>``.

``steam.account``
   The Steam account steamcmd logs in with for downloads. ``dzo steam login`` creates the
   session itself and keeps it in the steamcmd home; the password is never in this file.
   Required for every download (server builds and mods); empty makes those commands fail.

``steam.profile_lookup``
   Whether ``dzo serve`` asks Steam about the players in the player history
   (:ref:`player-history`). The answers give their Steam name, whether the profile is private,
   VAC and community bans and account facts, shown on the player page. ``true``
   (the default) or ``false``. Without a key (see below) dzo reads the public community profile page
   (``https://steamcommunity.com/profiles/<id>?xml=1``). It sends at most one request every 2 seconds
   and about one per player per day, for players seen in the last 30 days. That page is not an
   official API and can change; when it cannot be read the player page shows the profile link
   only. ``false`` sends nothing to Steam; the profile
   link is still shown, it is only a link. Takes effect when ``dzo serve`` starts.

``steam.web_api_key_file``
   The path of a file with a Steam Web API key (32 hex digits; get one at
   https://steamcommunity.com/dev/apikey). It must be absolute and readable by ``dzo serve`` only
   (mode 0600). A group- or world-readable file stops ``dzo serve`` with an error that names the
   file. Unset: no key. With a key the Web API replaces the community page. It adds the number of
   VAC and game bans and the days since the last ban. It adds community and economy bans
   (also for private profiles) and the account's age and country. It also adds the Steam level,
   the DayZ playtime and the player's public friends who also played on your servers.
   dzo sends the key to ``api.steampowered.com`` only, never writes it to a log and never shows it
   in an error. The file must stay out of version control (the repository's ``.gitignore`` lists
   ``*.key`` and ``secrets/``).
   Needs ``profile_lookup: true``. Takes effect when ``dzo serve`` starts.

``products``
   The server builds an instance can run, by name (the ``product:`` of ``instance.yaml``).
   ``dayz-stable`` and ``dayz-experimental`` are built in. Add an entry for another product, or
   give one of the two an entry of the same name to replace it. At least one
   product is needed.

   ``app_id``
      The Steam app id of the dedicated server. Required.
   ``workshop_app_id``
      The Steam app id the workshop mods are downloaded through (221100, the game).
      Required.
   ``beta_branch``
      A steamcmd beta branch for builds that are distributed as a beta of the same app
      id. Empty uses the default branch.

``notify.discord``
   The Discord webhooks, each with a ``name`` (unique) and the ``url`` of the webhook.
   The URL is a secret: restrict the permissions of ``config.yaml``. An instance selects
   webhooks by name with its ``notify.discord``; without a selection it uses the webhook
   named ``default``. See :doc:`monitoring`.

``serve``
   ``dzo serve``: the JSON API (:doc:`api`) and the endpoint the dzo-admin mods call.

   ``enabled``
      Whether ``dzo units sync`` runs ``dzo serve`` as a unit. Unset: when an instance runs the
      dzo-admin mod, which needs the endpoint. ``true`` and ``false`` force it.
   ``installation``
      The name of this installation in the API and in the web interface.
   ``listen``
      The address of ``/api/v1``. dzo accepts plain HTTP only on a loopback address unless
      ``allow_insecure_http`` is set. Otherwise put a reverse proxy with HTTPS in front.
   ``mod_listen``
      The address of ``/mod/v1/sync``, where the game servers' dzo-admin mods connect. The same
      loopback rule applies.
   ``allow_insecure_http``
      Allows plain HTTP on ``listen`` and ``mod_listen`` on a non-loopback address. It is not needed
      for ``listen`` when ``tls`` is set.
   ``tls``
      ``cert_file`` and ``key_file`` go together and switch the API listener (``listen``) to HTTPS,
      with TLS 1.2 or later. ``client_ca_file`` (needs the other two) makes client certificates
      mandatory (mutual TLS), for example so that only the web host can reach the API. ``mod_listen``
      stays plain HTTP: the game servers on this host call it. dzo accepts a non-loopback ``listen``
      without ``allow_insecure_http`` when ``tls`` is set.

      ``dzo serve`` checks the files on new connections (every few seconds at most) and on
      ``systemctl reload``. A renewed certificate or CA then takes effect without a restart and
      without dropping connections. ``dzo serve`` logs a replacement that does not load and keeps the
      old one active. Everything else in this block is read at start. If you give only one of the two
      files, or ``client_ca_file`` alone, dzo refuses it when the configuration loads.
   ``web_url``
      The address people open the web interface at, as scheme and host (and port) only, for example
      ``https://dzo.example.invalid``. User logins (:doc:`web`) need it: it fixes the return address
      of the Steam sign-in and the relying party of passkeys. Unset: logins are off and the web
      interface says so. ``web_url`` must be ``https``; dzo accepts plain ``http`` only for
      ``localhost``, ``127.0.0.1`` and ``[::1]``. dzo refuses a path, query, fragment or user name.

      ``dzo web`` learns the address from the API, so set it once, on the host of ``dzo serve``.
      Changing it takes effect when ``dzo serve`` starts, and passkeys registered under the old name
      stop working.
   ``login``
      ``session_idle_hours`` (unset: 12) is how long a web session can sit unused before it ends. A page that
      refreshes itself is no use of the session.
      ``session_max_days`` (unset: 7) is how long it lives at most however busy the person is. Both
      are whole numbers and must be at least 1; dzo refuses ``0`` and negative values when the
      configuration loads. A change affects the sessions that exist as soon as ``dzo serve``
      restarts.
   ``ip_retention_days``
      How many days the address of a player sighting is kept, unless a ban uses it. Unset: 90.
      ``0``: for ever. dzo refuses negative values.
   ``vacuum_days``
      How often, in days, the ban database file is rebuilt. Unset: 7. ``0``: never.
   ``db_backup_hours``, ``db_backup_keep``
      ``dzo serve`` writes a consistent copy of ``dzo.sqlite`` to
      ``<paths.db>/backup/dzo-<UTC time>.sqlite``, mode ``0600`` in a ``0750`` directory.
      SQLite's ``VACUUM INTO`` makes the copy, so it is valid while the server runs and needs no
      stop.

      ``db_backup_hours`` (unset: 24) is the interval in whole hours; ``0`` turns the copies
      off. dzo refuses a negative value with ``serve.db_backup_hours: must be 0
      (off) or a number of hours``. More than 87600 (ten years) is refused with
      ``serve.db_backup_hours: must be at most 87600``.

      ``db_backup_keep`` (unset: 7) is how many copies stay; dzo deletes older ones
      after each new copy. It must be at least 1, otherwise dzo reports ``serve.db_backup_keep: must be
      at least 1`` when the configuration loads. The time of the last copy is kept in the
      database, so a restart does not copy again early. dzo logs a failed copy and tries again at
      the next minute's upkeep.

      ``dzo serve`` reads both when it starts; a change takes effect after a restart. dzo passes the
      newest copy to ``post_backup`` hooks as ``extra.db_backup``, see :doc:`backups`.
   ``session_retention_days``
      How many days the sessions of the player history (who was on which instance, from when to when) are
      kept. Unset: 365. ``0``: for ever. dzo refuses negative values.

      The sessions go first. Then dzo deletes the players that were not seen for this time and that nothing
      refers to. A session, ban, evidence, note or web account counts as a reference. The names go with the
      players.

      The other players, their names and the times they were first and last seen stay
      (:ref:`player-history`). ``dzo serve`` applies it every minute with the other upkeep; a change takes
      effect when ``dzo serve`` starts.
   ``audit_ip_retention_days``
      How many days an entry of the audit log keeps the browser address (``client``) of a web action.
      Unset: 90. ``0``: for ever. dzo refuses negative values. Once a day ``dzo serve`` blanks the address
      of older entries; the entries themselves stay, as does the rest of the log. The address is personal
      data, so it expires like the sightings of ``ip_retention_days``.

      A change takes effect when ``dzo serve`` starts. The login lines in the service log (journald) are
      subject to the host's log retention, not to this setting. See :ref:`audit-log`.
   ``geoip_dir``, ``geoip_legacy_dir``
      Where the GeoLite2 databases (``GeoLite2-City``, ``-Country``, ``-ASN``, ``.mmdb``) and
      the legacy ``GeoIP.dat`` / ``GeoIPv6.dat`` (country only, the fallback) are looked up,
      see :doc:`geoip`.

``web``
   ``dzo web``, the web interface (:doc:`web`). One web interface serves one installation and reaches
   it only through its API.

   ``enabled``
      Whether ``dzo units sync`` runs ``dzo web`` as a unit. Unset: when the web interface is set
      up, that is when ``api`` is set or ``${paths.secrets}/web.token`` exists.
   ``listen``, ``allow_insecure_http``
      As for ``serve``.
   ``tls``
      As ``serve.tls``, for the web listener: ``cert_file`` and ``key_file`` switch it to HTTPS and
      allow a non-loopback ``listen`` without ``allow_insecure_http``; ``client_ca_file`` requires
      client certificates. The files reload as for ``serve.tls``.
   ``api``
      Where the installation's API is, when it is not this host's. ``url`` (``https``, or ``http`` for
      a loopback address) and ``token_file`` (an absolute path; a ``web`` token created on that
      installation) go together. dzo refuses one without the other, and ``ca_file`` without them.
      ``ca_file`` is a PEM file with the CA that signed the API's certificate, for a
      private CA; unset, dzo uses the system's CAs.

      dzo reads it at start, unlike the other TLS files. After you replace the CA, restart
      ``dzo web`` (a renewed certificate from the same CA needs nothing). Without ``api`` the web
      interface uses this host's API (``serve.listen``) with ``${paths.secrets}/web.token``. Read at
      start.
   ``trusted_proxies``
      Reverse proxies, as addresses or CIDR networks. dzo believes their ``X-Forwarded-For`` header
      when it works out the browser's address for the login log and the audit log. Default: none,
      then dzo uses the address of the connection and ignores forwarding headers. dzo refuses a
      value that is neither an address nor a CIDR network, naming it. Read at start.
   ``assets``
      An optional directory that overrides the web files compiled into dzo, file by file. htmx 2.0.4,
      Leaflet 1.7.1 and Fork Awesome 1.2.0 are built in. They are served under ``/vendor/``. A file the
      directory holds wins, and a file it lacks comes from the binary. So a directory with only
      ``htmx/htmx.min.js`` replaces htmx alone and keeps the rest.

      A directory that is not there, for
      example a stale ``/usr/share/javascript`` from an older configuration, is not an
      error. ``dzo web`` logs one warning at start and serves the built-in copies. Read at start of
      ``dzo web``; a change needs a restart. ``dzo site validate`` reads the same
      ``fork-awesome/css/fork-awesome.css``, so it warns about the admin-map icons of an override
      too (:ref:`map-icons`).
   ``docs_dir``
      The built documentation, served under ``/docs/``.
   ``flags_dir``
      The same for the country flags, ``<code>.svg``: the built-in set comes from
      ``iso-country-flags-svg-collection`` (commit ``f2cf92f``) in the 4:3 shape; dzo serves it
      under ``/flags/``. A directory overrides it file by file, a flag the directory lacks comes from the
      binary, and a missing directory only logs the warning above. Read at start of ``dzo web``.
   ``backends``, ``user_header``
      Removed. One web interface serves one installation (use ``api``), and ``dzo web`` has its own
      login. dzo refuses a configuration that still sets either key, with a pointer to the migration
      notes (:doc:`migration`).

``map_tiles.maps``
   The data PBO each map's tiles are built from, by the name of the mission's world
   (``chernarusplus``, ``enoch``, ``sakhal``, ``deerisle``). ``source`` is the DayZ client's
   ``worlds_<map>_data.pbo``, or a modded map's ``data.pbo``. The dedicated server's copy is not
   enough. See :doc:`admin-map`.

``exporter``
   ``dzo exporter``: ``/metrics`` for Prometheus and ``/status`` for Icinga (:doc:`monitoring`).

   ``listen``
      The address to listen on. Plain HTTP unless ``tls`` is set.
   ``tls``
      ``cert_file`` and ``key_file`` go together and switch on HTTPS; dzo reloads them when
      they change. ``client_ca_file`` (needs the other two) makes client certificates
      mandatory (mutual TLS). dzo reloads it the same way, so a replaced CA file takes effect
      without a restart. dzo logs a replacement that does not load, and the old one stays active.
   ``allow``
      The networks (CIDR) that can connect. Empty allows every address.
   ``bearer_token_file``
      If set, every request needs this token as ``Authorization: Bearer``.

Defaults for all instances (the ``defaults:`` block) are not set here: they are
in ``site.yaml`` in the site repository, see :ref:`site-yaml`.


Site repository layout
----------------------

.. code-block:: text

   site/
     site.yaml                      defaults for all instances
     integrations/
       mods/<modid>/integration.yaml   how a mod's files go into the mission
       mods/<modid>/files/…            local integration files
       mods/<modid>/hooks/…            scripts for this mod
       maps/<name>.yaml                mission source presets
     overlays/<name>/…              reusable mission overlays
     localmods/<name>/…             local servermods (see How dzo resolves an instance)
     keys/…                         extra signature keys (*.bikey) for every instance
     instances/<name>/
       instance.yaml
       serverDZ.cfg
       overlays/<name>/…            overlays for this instance only
       integrations/<modid>/…       per-instance override of an integration
       keys/…                       extra signature keys for this instance
       EditorFiles/…                .dze files for the mission's EditorFiles/ (see missions)
       MapStreamDZE/…               .dze files mirrored to profiles/dzo/mapstream/DZE (dzo_mapstream)
       hooks/…

``dzo site pull`` updates the checkout. Uncommitted local edits block the pull;
dzo reports them instead of overwriting them. ``dzo site validate`` checks all
files against their schemas.

.. _site-yaml:

site.yaml
---------

``site.yaml`` in the root of the site repository is optional. Its ``defaults:``
block pre-fills settings for every instance. How it combines with an instance:

* dzo takes a setting the instance leaves unset from ``defaults:``;
* a setting the instance does set replaces the default. dzo fills a nested block
  key by key, and replaces a list or a map as a whole (``[]`` clears it);
* exceptions: dzo adds ``logs.rotate`` to the instance's rules, and
  merges ``admin_map.watch`` rules by layer name. The instance's rule
  replaces the default rule of the same layer as a whole, see :doc:`admin-map`;
* keys set in neither place get dzo's built-in values.

A plain ``false``, ``0`` or empty string counts as "unset" for a setting that is not a
pointer. An instance cannot switch a default ``true`` off by writing ``false`` (this
affects ``container.core_dumps`` and ``updates.apply_with_scheduled_restart``). The
settings that take an explicit value for that are ``stop.ignore_asserts``, ``welcome``
(``""``), ``updates.restart_minute`` and ``admin_map.vanilla_events``.

The example lists **every** key. ``# default`` marks the built-in value, other values
are examples; the keys under ``defaults:`` are those of ``instance.yaml`` and are
explained there, see :ref:`instance-yaml`.

.. code-block:: yaml

   image: localhost/dzo-runtime:latest   # default: the runtime container image

   defaults:                             # everything below is optional
     rcon_bind: 127.0.0.1                # default
     params: {cpuCount: auto, limitFPS: 60, extra: ["-netlog"]}
     updates:
       policy: auto                      # default
       check_interval: 1h                # default; due up to 5 minutes early
       window: ["06:00-10:00"]
       quiet_hours: ["20:00-23:00"]      # no update restart, also not after max_delay
       min_restart_interval: 4h          # counts from the last restart in the history
       batch_delay: 20m
       apply_with_scheduled_restart: true
       max_delay: 12h                    # not stronger than quiet_hours
       restart_minute: 0
       restart_announce: {minutes: 30, lock: 7, kick: 3, text: "MOD UPDATE! Restart", ways: []}
     restarts:
       schedule: ["04:00", "16:00"]
       announce: {minutes: 30, lock: 7, kick: 3, text: "Restart", ways: []}
     health: {startup_timeout: 45m, interval: 60s, retries: 5}   # default
     restart_limit: {burst: 5, interval: 30m, cooldown: 1h}      # burst and interval: default
     stop: {method: rcon, timeout: 30s, ignore_asserts: true}    # default
     notify: {discord: [default]}
     container:
       env: {TZ: Europe/Berlin}
       mounts: ["/var/lib/GeoIP:/var/lib/GeoIP:ro"]
       logz_dir: /srv/logz
       cpus: "4"
       memory: 24G
       core_dumps: false                 # default
     backup:
       before: [update, mod_update, mission_update, config_change]   # default
       schedule: ["00:00", "12:00"]
       keep: 20                          # default
       keep_by_reason: {mod_update: 8}
       max_age: 30d
       min_keep: 3                       # default
       min_free_bytes: 50GiB
     logs:
       rotate: ['^RFMosquito_.*\.log$', {match: '\.mdmp$', max_age: 14d, keep_newest: 0}]
       keep_newest: 1
       min_age: 10m                      # default
       archive: {compress: gzip, max_age: 90d, max_size: 50GiB}
     admin_map:
       vanilla_events: true              # default
       watch:
         - {layer: ufo_crash, classes: ["UFO_Crash_Site*"], icon: rocket, color: "#8e44ad",
            visibility: moderator, label: "UFO", max: 50, cluster: 25}
     welcome: "Welcome to #name!"        # default
     messages:
       - {text: "Rules: example.org/rules", on_connect: true, delay: 1, repeat: 45, color: green}

   local_mods:                           # where servermods that are not in the site repo come from
     mymod: {url: https://example.org/mymod-1.0.zip, sha256: <sha256>}
     other: {path: /srv/build/@Other}

``image``
   The container image the instances run (built by ``dzo setup``). Default
   ``localhost/dzo-runtime:latest``.

``defaults``
   These settings can be defaulted: ``rcon_bind``, ``params``, ``updates``,
   ``restarts``, ``health``, ``restart_limit``, ``stop``, ``notify``, ``container``,
   ``backup``, ``logs``, ``admin_map``, ``welcome`` and ``messages``. They have the same
   keys as in ``instance.yaml`` below. The identity of an instance (``name``, ``product``,
   ``map``, ``mission_source``, ``fallback_mission``, ``mission``, ``ports``, ``network``,
   ``mods``, ``overlays``, ``hooks``, ``admin``, ``priority``) cannot be defaulted.
   Use ``dzo instance show <name>`` to see the result for an instance (see
   :doc:`resolved-instance`).

``local_mods``
   Where dzo imports a local servermod (``{local: <name>, server: true}`` in ``mods``) from.
   Each entry has exactly one of ``url`` (a release archive, which needs ``sha256``) or
   ``path`` (an absolute directory on the host). A local mod without an entry is read from
   ``localmods/<name>/`` in the site repository. See :doc:`mods-and-updates`.

Commit the change and run ``dzo site pull`` on the host. Then run ``dzo units sync``, or click
**Apply** in the web interface (:ref:`web-config-notice`). The sync writes the units and the timers,
and reloads ``dzo serve``, so both read the new defaults.

A server with a pending mod update keeps its unit: ``dzo units sync`` holds the unit it has, and
writes its timers as usual. Run ``dzo instance apply <name>`` or ``dzo units sync --deploy <name>`` to
deploy the pending generations and write the unit. A running server uses the new unit after
``dzo restart <name>`` or at its next restart.

.. _instance-yaml:

instance.yaml
-------------

One ``instances/<name>/instance.yaml`` per server. Unknown keys are errors. The example
lists **every** key; ``# default`` marks the built-in value, other values are examples.
Where a key can also be set under ``defaults:`` in ``site.yaml``, the instance's value
replaces the site's (see :ref:`site-yaml` for the rules). The notes below say
"site default" for that.

.. code-block:: yaml

   name: deerisle                  # required; must be the name of the directory
   product: dayz-stable            # required; a product of config.yaml: dayz-stable, dayz-experimental, ...
   map: empty.deerisle             # required; mission folder; must match serverDZ.cfg template
   mission_source:                 # default: the Central Economy repository, see below
     git: https://<git host>/<owner>/DeerIsle-mission.git   # or: preset: <name>, not both
     preset: null
     install: false                # default; true: copy the mission from the installed server build
     ref: main                     # a branch, tag or full commit ID; updated only with: dzo mission update
     path: "empty.deerisle"
   fallback_mission: dayzOffline.chernarusplus   # default: none
   mission:
     unmanaged: ["expansion/**"]   # default: none; never managed, even if the mission repo ships it
     drift: warn-backup-overwrite  # default
   ports: {game: 8302, rcon: 8303, query: 8716}   # game is required
   rcon_bind: 127.0.0.1            # default; 0.0.0.0 opens RCon to the network, see below
   network: host                   # required: host or publish
   params:
     cpuCount: auto                # default: unset (no -cpuCount)
     limitFPS: 60                  # default: unset (no -limitFPS)
     extra: ["-netlog", "-adminlog"]   # default: none
   mods:                           # default: none; order = merge precedence for mission files (later wins)
     - {id: 1559212036}                    # Community Framework
     - {id: 1828439124, server: true}      # loaded with -servermod
     - {local: dzo-admin, server: true}    # a local servermod
     - {local: my-client-mod, debug_client: true}   # debugging only
   overlays: [login-times, stamina]   # default: none
   updates:
     policy: auto                  # default; auto | notify | manual (mods only)
     check_interval: 1h            # default; a check is due up to 5 minutes early
     window: ["06:00-10:00", "14:00-16:00"]   # default: none (any time)
     quiet_hours: ["20:00-23:00"]  # default: none; no update restart, also not after max_delay
     min_restart_interval: 4h      # default: none; counts from the last restart in the history
     batch_delay: 20m              # default: none
     apply_with_scheduled_restart: true   # default: false
     max_delay: 12h                # default: none; ends every limit but quiet_hours
     restart_minute: 0             # default: unset
     restart_announce:             # default: none (no countdown fields set)
       minutes: 12                 # default: 0 (no countdown); at most 1440
       lock: 5
       kick: 2
       text: "MOD UPDATE! Restart" # default: none
       ways:                       # default: see the operations page
         - {within: 10m, way: notification, every: 1m, now: 10s}
   restarts:
     schedule: ["04:00", "Sat 16:00"]   # default: none (no maintenance restart)
     announce:                     # how it reaches the players, see operations
       minutes: 30                 # default: 0 (no countdown); at most 1440
       lock: 7
       kick: 3
       text: "Restart"
       ways:                       # default: see the operations page
         - {way: rcon, at: [30m, 20m, 15m]}
         - {within: 10m, way: expansion, type: baguette, every: 1m, now: 10s}
   welcome: "Welcome to #name!"    # default; "" for no welcome message
   messages:                       # default: none; more server messages, sent by dzo serve
     - {text: "Homepage: example.org, rules: example.org/rules", on_connect: true, delay: 1}
     - {text: "Please read the rules: example.org/rules", repeat: 45, color: green}
   priority:                       # default: none; Steam64 IDs that skip the login queue (priority.txt)
     - "76561198108512982"
   health:
     startup_timeout: 45m          # default
     interval: 60s                 # default
     retries: 5                    # default
   restart_limit:
     burst: 5                      # default
     interval: 30m                 # default
     cooldown: 1h                  # default: none
   stop:
     method: rcon                  # default; rcon | kill
     timeout: 30s                  # default
     ignore_asserts: true          # default
   notify:
     discord: [default, admins]    # default: [default]; [] sends nothing
   killfeed:                       # Discord killfeed of the game's kills, see below; needs dzo-admin 0.5.0
     discord: [pvp]                # default: none (the killfeed is off); webhooks of config.yaml notify.discord
     delay: 10m                    # default: 0 (at once); at most 24h
     ai_killers: true              # default; kills by Expansion AI
     ai_victims: false             # default; players killing AI
     deaths: false                 # default; also deaths without a killer (infected, animals, falls)
   container:
     env: {}                       # default: none
     mounts: ["/var/lib/GeoIP:/var/lib/GeoIP:ro"]   # default: none
     logz_dir: /srv/logz           # default: none
     cpus: "4"                     # default: no limit
     memory: 24G                   # default: no limit
     core_dumps: false             # default; true lets a crashing server write a core file
   hooks:                          # default: none; paths relative to instances/<name>/
     pre_start: ["hooks/traderstocks.sh"]
     post_stop: []
     pre_update: []
     post_update: []
     post_download: []
     post_merge: []
     post_render: []
     post_backup: []
   backup:
     before: [update, mod_update, mission_update, config_change]   # default
     schedule: ["00:00", "12:00"]  # default: none; periodic snapshots, same format as restarts.schedule
     keep: 20                      # default
     keep_by_reason: {mod_update: 8}   # default: none
     max_age: 30d                  # default: none
     min_keep: 3                   # default
     min_free_bytes: 50GiB         # default: none
   logs:                           # profile log rotation: added to the server's own files, see below
     rotate:                       # default: the server's own files
       - '^RFMosquito_.*\.log$'                    # a mod's log files (regular expression)
       - {match: '\.mdmp$', keep_newest: 0, max_age: 14d}   # with options
     keep_newest: 1                # default: 1
     min_age: 10m                  # default
     archive:
       compress: gzip              # default; gzip | none
       max_age: 90d                # default
       max_size: 50GiB             # default: none
   admin:                          # dzo-admin mod, see the admin map page
     disabled: false               # default
     sync_ms: 1000                 # default
     players_s: 5                  # default
     vehicles_s: 60                # default
     markers_s: 10                 # default
     events_s: 30                  # default
     allow_spawn: true             # default
     move_occupied_max: 200        # default; metres, 0 = no moves of vehicles with players inside
     allow_classes: []             # default: none
     deny_classes: ["Land_*"]      # default: none; items admins may not spawn (trailing * = prefix)
     vehicle_kinds: {bicycle: ["Bike_*"], helicopter: ["MyHeli_*"]}   # default: none
     vehicle_forget_days: 7        # default (1..3650); days a vehicle's record is kept after it stopped being reported
   admin_map:
     vanilla_events: true          # default
     watch:                        # default: none
       - {layer: ufo_crash, classes: ["UFO_Crash_Site*"], icon: rocket, color: "#8e44ad",
          visibility: moderator, label: "UFO", max: 50, cluster: 25}

Keys:

``name``
   The name of the instance; required, and it must be the name of the directory
   ``instances/<name>/``. It is the name in every command, the unit names
   (``dzo-<name>.service``) and the directory below ``paths.instances``. A name must not
   start with ``job@`` or ``apply@``, because dzo uses the units ``dzo-job@<name>.service``,
   ``dzo-apply@site.service`` and ``dzo-apply@save.service`` for its own jobs, or with ``-``,
   because commands read it as a flag. A name must not be ``watchdog``,
   because dzo uses the unit ``dzo-watchdog.service`` for its watchdog. The site does not load
   with such a name.

``product``
   Which server build family the instance runs. The exact build is chosen with
   ``dzo instance upgrade`` (see :doc:`mods-and-updates`).

``map``, ``mission_source``, ``fallback_mission`` and ``mission``
   The mission folder name and where its pristine copy comes from. Without a
   ``mission_source``, dzo takes a ``dayzOffline.<map>`` folder from Bohemia's Central
   Economy repository at ``master``. See :doc:`missions`. ``mission_source`` has either
   ``git`` (a repository URL, which needs ``ref`` and ``path``), ``preset`` (the name of an
   ``integrations/maps/<name>.yaml`` of the site repository) or ``install: true``, never
   two of them. ``ref`` and ``path`` override those of a preset and of the default. ``ref``
   is a branch, a tag or a full 40-character commit ID, not a short one. ``path`` must stay
   inside the repository: an absolute path, or one that climbs out with ``..``, is a
   validation error. A ``git`` URL must not start with ``-``. With ``install: true``, dzo
   takes ``<installed build>/mpmissions/<path>``. ``path`` defaults to ``map``. ``install``
   excludes ``git``, ``preset`` and ``ref``. It needs an installed server build. Without
   one, the render fails and points at ``dzo instance upgrade``. dzo copies the mission on
   the first render, on ``dzo mission update`` and on
   ``dzo instance render --update-pristine`` only. A build upgrade alone does not
   change it. ``fallback_mission`` names the
   ``dayzOffline.<map>`` folder of the installed server build from which dzo takes a base
   file the map lacks. ``mission.unmanaged`` lists glob patterns of files dzo never manages,
   even when the mission repository ships them. ``mission.drift`` says what happens to a
   managed file changed on disk since dzo wrote it. It has one value,
   ``warn-backup-overwrite`` (the default): warn, keep a copy, overwrite.

``ports``
   ``game`` (required), ``rcon`` and ``query``: the game, BattlEye RCon and Steam query
   port. dzo refuses a port that two instances use.

``rcon_bind``
   The address BattlEye's RCon (UDP, the ``ports.rcon`` port) is reachable on. The default is
   ``127.0.0.1``: only the host itself, which is all dzo needs (its own RCon client, the health
   checks and ``dzo rcon`` connect there). That way the password never has to protect a port on
   the internet. Many hosts want external RCon tools (BERCon, web panels) to connect. Then set an
   address of the host to bind to it only, or ``0.0.0.0`` (``::`` for IPv6) for every interface.
   It can be set once under ``defaults:`` in ``site.yaml`` for all instances. It applies with
   both ``network`` modes and takes effect at the next start. With ``publish`` it is the host
   address that dzo publishes the RCon port on. dzo connects to the address you bound, or to
   ``127.0.0.1`` for ``0.0.0.0``. dzo generates the RCon password per instance, and it protects
   the port, but BattlEye RCon has no encryption and no rate limit beyond its own. Allow the port
   only from the addresses that need it in your firewall.

``network``
   Required. ``host`` uses the host's network directly. ``publish`` gives the
   container its own network namespace and publishes only the game, query and RCon ports (UDP).
   The RCon port is published on the address of ``rcon_bind``.

``params``
   Launch parameters of ``DayZServer`` that dzo does not derive from other settings.
   ``cpuCount`` is a number (``-cpuCount=``) or ``auto``, which passes nothing and leaves the
   choice to the server. ``limitFPS`` is ``-limitFPS=``. ``extra`` is a list of further
   command-line arguments, appended as they are. Site default.

``container``
   Escape hatches for the container of the server; site default.

   ``env``
      Extra environment variables of the container, a map of name to value. dzo treats every
      value as a secret: it hides the values in its logs and in the web interface. It shows
      ``true``, ``false`` and each value shorter than four characters, because such a value
      matches too much text.
   ``mounts``
      Extra bind mounts, each ``source:destination`` or ``source:destination:ro``.
   ``logz_dir``
      A host directory mounted at the same path inside the container (for a mod that writes
      its logs there).
   ``cpus``
      A CPU limit for the container (``--cpus``), for example ``"4"``. Default: none.
   ``memory``
      A memory limit (``--memory``), for example ``24G``. Default: none.
   ``core_dumps``
      See below.

``container.core_dumps``
   ``false`` (default) sets ``Ulimit=core=0`` on the container. A DayZ server that
   crashes (or dies on shutdown) would otherwise write a core file of its whole memory,
   several GB. That disk load stalls every other server on the host for many seconds.
   Set ``true`` only to debug a crash, and mind the disk space. dzo rewrites the unit at
   the next render; a running server keeps its limit until it is restarted.

``mods``
   Workshop mods (``id``) and local servermods (``local``, a name, see ``local_mods`` in
   :ref:`site-yaml`); exactly one of the two per entry. ``server: true`` loads the mod
   with ``-servermod``; a local mod must set it. ``debug_client: true`` (local mods only,
   instead of ``server``) loads a local mod as a client mod for debugging. Players cannot
   download it and must install the same signed build by hand. The list
   order is also the order of the ``-mod=`` and ``-servermod=`` arguments. It decides which
   mod wins when two mods change the same mission file. dzo does
   not sort mods or check their dependencies: list a mod after the mods it needs.

``overlays``
   The names of the overlays (``overlays/<name>/`` of the site repository, or
   ``instances/<name>/overlays/<name>/``) merged into the mission, in list order, after the
   mods. See :doc:`missions`.

``logs``
   The log files in ``profiles/`` that dzo moves to the log archive (``paths.logs``), and how
   long dzo keeps the archive; site default. Details in :ref:`profile-log-rotation`.

   ``rotate``
      A list of regular expressions matched against the path below ``profiles/``. A rule is a
      plain string, or ``{match: ..., keep_newest: N, max_age: ...}`` for options.
      ``keep_newest`` overrides the setting below for this rule; ``max_age`` is how long its
      archived files are kept instead of ``archive.max_age``. **The default is the server's own files**:
      ``^DayZServer(_x64)?_.*\.RPT$``, ``^script_.*\.log$``, ``^crash_.*\.log$``,
      ``^error_.*\.log$``, ``^warning_.*\.log$``, ``^DayZServer(_x64)?_.*\.ADM$`` and
      ``\.mdmp$`` (``max_age: 14d``). dzo adds the rules of an instance to those of ``defaults:``
      in ``site.yaml``. As soon as one of them exists the default list is **not** used any
      more. So repeat the server's own rules you still want. A mod's logs, which land anywhere in
      ``profiles/``, need a rule. ``dzo logs rotate <name> --dry-run`` lists the large files no
      rule matches.
   ``keep_newest``
      How many of the newest files of a rule stay in place. Default 1; 0 archives all.
   ``min_age``
      dzo never touches a file changed more recently. Default ``10m``.
   ``archive``
      ``compress`` is ``gzip`` (default) or ``none``. ``max_age`` is how long archived files are
      kept (default ``90d``). ``max_size`` is the size of the archive above which the oldest files
      are deleted (``50GiB``, ``500MiB``, ... default: no limit).

``admin`` and ``admin_map``
   Settings of the :doc:`dzo-admin mod <admin-map>`, which an instance runs when
   ``{local: dzo-admin, server: true}`` is in ``mods``.

   ``admin.disabled``
      ``true`` switches the integration off although ``mods`` lists the mod.
   ``admin.sync_ms``, ``players_s``, ``vehicles_s``, ``markers_s``, ``events_s``
      How often the mod reports to ``dzo serve``. The periods: the sync in milliseconds
      (default 1000), players (5 s), vehicles (60 s), map markers (10 s) and events (30 s).
      After a vehicle command that worked (a move or an uncover, for example) the mod reports the vehicles
      at once and again 5 seconds later, whatever ``vehicles_s`` says. This needs dzo-admin 0.13.2.
      0 is the default; dzo refuses negative values.
   ``admin.allow_spawn``
      Whether admins can spawn items (default true).
   ``admin.move_occupied_max``
      The farthest, in metres (ground distance), an operator can move a vehicle that has players inside, on the map
      or with ``dzo vehicle move``. Default 200; 0 refuses every move of an occupied vehicle; a negative value is an
      error. Empty vehicles can be moved anywhere in the world. A short move keeps the terrain the players' game
      already has loaded. A long one can leave them looking at no world while it streams in. Needs dzo-admin 0.7.0
      (an older mod cannot move vehicles at all). Written to the mod's ``config.json`` by ``dzo instance render``, read when
      the server starts.
   ``admin.allow_classes``, ``admin.deny_classes``
      Class names admins can spawn or cannot spawn; a trailing ``*`` is a prefix.
   ``admin.vehicle_kinds``
      Class name patterns by kind, ``bicycle``, ``boat`` or ``helicopter``, of other mods, on top of the
      classes dzo knows. The map and the vehicle list show them with the icon of the kind. dzo matches the
      classes against the vehicles the mod reports as ``car`` or ``motorbike``.
   ``admin.vehicle_forget_days``
      How many days ``dzo serve`` keeps a vehicle's record: its last driver, the time of the last drive
      and when it was first seen. The record stays after the mod stops reporting the vehicle, for
      instance because it was destroyed, despawned or deleted. Default 7; an integer from 1 to 3650
      (ten years); dzo refuses anything else with
      ``admin.vehicle_forget_days must be at least 1`` or ``admin.vehicle_forget_days must be at most 3650``.
      dzo makes records only while the mod reports drivers (``dzo-admin`` 0.8.0, hello feature ``driver``).
      With an older mod it keeps none. They start once the mod is updated, so that no vehicle looks unused
      for longer than dzo can know. A vehicle that the mod reports again within that time gets its
      record back. One that comes back later starts a new record (no driver, a new age). Not a site default (the
      ``admin`` block is per instance). The records are kept in ``dzo.sqlite``; nothing on the vehicles in the game
      changes. dzo takes a change up on the next ``dzo serve`` reload or restart. The sweep that forgets
      records runs hourly, and dzo does not restore records already forgotten by a longer value.
      If you remove an instance from the site, dzo forgets its records after the default 7 days,
      whatever this value was. dzo removes the setting with the instance. That forgetting happens
      at the next reload or hourly sweep.
   ``admin_map.vanilla_events``
      Whether the map shows the events of the Central Economy as marker layers (default true). A
      rule with the same ``layer`` replaces one. Site default.
   ``admin_map.watch``
      Class watch rules, merged with those of the site by ``layer``, see :doc:`admin-map`. A rule
      has ``layer`` and ``classes`` (required), and ``icon`` (a Fork Awesome name) and ``color``
      (``#rgb``, ``#rrggbb`` or a colour name). ``visibility`` is the lowest role that sees the
      markers: ``viewer``, ``moderator``, ``operator`` or ``admin``, default admin. The rule can
      also have ``label``, ``max`` (the most markers) and ``cluster`` (a hint for the web map).
      dzo refuses ``only_if``: it is not supported yet.

``updates``
   The mod update pipeline of the instance (:doc:`mods-and-updates`); site default. The web interface can change
   these keys on the page of a server (:ref:`web-settings-times`), all of them except ``restart_announce.ways``.

   ``policy``
      What happens when a mod update is found. ``auto`` (default) restarts the server
      gracefully within the update windows, ``notify`` only reports, and ``manual`` only
      records it.
   ``check_interval``
      How often dzo asks Steam and the local sources for new mod versions. Default ``1h``; an empty value,
      ``0`` or a negative value also means ``1h``. A value that is not a duration is an error when dzo loads
      the site. A check is due a little early, because the timer is not exact: at most 5 minutes, or a
      quarter of the interval if that is less. With ``1h``, a run 59 minutes 30 seconds after the last one
      is due, and a run 50 minutes after it is not. The key does not limit anything else: on every run
      the check looks at the mod updates that wait, and applies the rules below. ``dzo-update-check.timer``
      runs every hour, also with a longer interval. It runs more often if the shortest ``check_interval`` of all
      instances is less than an hour and is a number of minutes that divides an hour (30m, 15m). So a check
      with ``24h`` asks Steam once a day, and still decides every hour about the update restarts. A change of
      the value applies at the next run; run ``dzo instance apply`` to change the timer.
   ``window``
      Time ranges (``HH:MM-HH:MM``, a range can span midnight) in which an automatic update
      restart can happen. Default: any time. The ranges count in the local time of the host, the
      start included and the end excluded, as in ``quiet_hours``. A range that dzo cannot read
      fails the check as a bad range of ``quiet_hours`` does.
   ``quiet_hours``
      Time ranges in which the update check starts no restart. Default: none. The form is that of
      ``window``: local time of the host, the start included, the end excluded, so ``23:00`` is outside of
      ``20:00-23:00``. The check looks at two times: now, and the time of the restart at the end of the
      ``restart_announce`` countdown. Both must be outside. With ``20:00-23:00`` and a countdown of 30
      minutes, a check starts a restart at 19:25, but not at 19:45 or 22:45. It can start one at 23:00.
      The job begins shortly after the check and does not look at the key again. So a countdown that ends
      just before ``20:00`` can end some seconds after it.
      ``max_delay`` does not override this key. Scheduled restarts and restarts by hand ignore it, and they
      install the updates. The check reads the key on every run.

      A range that dzo cannot read fails the check for the instance while a mod update waits:
      ``livonia: failed (the update schedule is invalid): product: quiet_hours: invalid range
      "18-24": invalid time "18", want "HH:MM"``. The instance then gets no update restart, and
      ``dzo update check`` exits with an error and names the instances that failed. ``dzo serve``
      runs the same check, so its log shows the same error. The mods are still downloaded, and the
      failure repeats at every check until the range is right.

      ``dzo site validate`` warns about every range of ``quiet_hours`` and ``window`` that dzo
      cannot read, as ``warning: livonia: updates.quiet_hours: ...``. It exits with 0, because a
      bad range stops no server. A value under ``defaults:`` in ``site.yaml`` gets its own
      warning, ``warning: site.yaml: defaults.updates.quiet_hours: ...``, also when no instance
      inherits it. An instance is not warned about a value that only comes from there.

      ``24:00`` is the end of the day. A range whose end is not after its start spans midnight.
   ``min_restart_interval``
      No automatic update restart less than this after the last restart. Default: none. dzo takes the
      time from the restart history of the server. Every restart :ref:`job <jobs>` and start job that is done counts,
      whatever its reason, and so does a crash. ``dzo instance start | restart``, ``dzo restore``, ``dzo wipe --restart``,
      ``dzo rcon rotate --restart`` and a start by systemd at the boot of the host do not count, because they are not in
      the history. A server without a history uses the last update restart that an older
      dzo recorded. A change applies at the next check.
   ``batch_delay``
      Wait this long after the first pending update for more, so they go in one restart.
   ``apply_with_scheduled_restart``
      ``true`` uses the next maintenance restart (``restarts.schedule``) for the update instead of
      a restart of its own. dzo asks systemd for the time, so run ``dzo instance apply`` after a change of
      the schedule. If the time is not known, the check decides as without a schedule and logs this.
   ``max_delay``
      The longest time an update waits for the other limits. Default: none. After this time, ``window``,
      ``batch_delay``, ``min_restart_interval``, ``apply_with_scheduled_restart`` and ``restart_minute`` do
      not hold the restart back. ``quiet_hours`` still does: with ``max_delay: 12h`` and quiet hours
      ``20:00-23:00``, an update that is 13 hours old at 21:00 waits until 23:00. The time counts from
      the check that found the update. It starts again after a restart :ref:`job <jobs>` or a start job, because that
      installs the updates. Other starts, for example by systemd after a crash, do not start it again. It does not end the hold after a
      cancelled countdown or a failed update restart, see :doc:`mods-and-updates`. A change applies at the
      next check.
   ``restart_minute``
      See below.
   ``restart_announce``
      The countdown of an update restart, the keys and the limit of ``restarts.announce``.

``welcome``
   The message every player gets when joining. The default is ``Welcome to #name!``. Set your
   own text, or ``""`` for none. ``#name``, the ``hostname`` of the instance's
   ``serverDZ.cfg`` (the instance name when it sets none) and ``#port``, the game port, work in
   it. The text can have up to 160 characters. Can be set under ``defaults:`` in ``site.yaml``.

``messages``
   Further messages the server sends on its own. A message has ``text`` (up to 160 characters).
   ``on_connect: true`` sends it once to a player who joins (``delay`` minutes after the player is
   in the game, default at once). ``repeat`` sends it to everybody every that many minutes.
   Optionally a message has ``color``: ``red`` (the default), ``green``, ``yellow`` or ``blue``
   (the chat's own colour, hard to read). All times are minutes. Good for the homepage and the
   rules. It can be set under ``defaults:`` in ``site.yaml``; an instance's own list replaces it.

   ``dzo serve`` sends the messages while the server runs, not DayZ. The server's own
   ``messages.xml`` sends nothing on a 1.30 server, so dzo always writes it empty. That also
   keeps the example messages of the pristine mission, with their shutdown countdown, from
   running. dzo refuses an ``instances/<name>/messages.xml``. With the dzo-admin mod connected
   (the default, see :doc:`admin-map`) a message goes out as a coloured chat line. A joining
   player gets it as soon as the player is in the game. Without the mod dzo sends it over RCon (``say``):
   without colour, and to a joining player 45 seconds after the connect. The character is still
   loading before then. ``dzo serve`` reads the messages when it starts and when the site is
   reloaded. Restarts and stops are announced by dzo itself, see ``restarts.announce`` and
   :doc:`operations`; there is no countdown in ``messages:``.

``priority``
   Steam64 IDs (17 digits) of players who skip the login queue when the server is full. dzo writes
   them to ``priority.txt`` in the server root (``/dayz`` in the container) as ``id1;id2;``, and
   the server reads it at start. Per instance, in ``instance.yaml``.

``updates.restart_minute``
   With ``policy: auto``, the minute of the hour at which update restarts happen: ``0`` is the
   full hour, ``30`` is XX:30. The update check then starts the announcement
   ``restart_announce.minutes`` earlier, so the server restarts exactly at the slot. With 30
   minutes, the update check starts ``0`` at XX:30 and ``30`` at XX:00. ``dzo instance apply``
   adds those minutes to ``dzo-update-check.timer``. A check that runs more than 10 minutes after
   the start of the slot waits for the next hour. Without it an update restart starts at the first
   check that the other rules allow. Together with ``min_restart_interval: 1h`` dzo restarts a server
   for updates at most once an hour.

``stop``
   How the server is brought down, for ``dzo instance stop``, every restart (maintenance,
   updates, ``dzo restart``) and a reboot of the host. ``method: rcon`` (the default)
   sends ``#shutdown`` over RCon, waits up to ``timeout`` (default ``30s``) for the
   process to exit, and kills it when it does not. A server whose RCon does not answer the
   login within 10 seconds is killed without that wait. One that took the login but does not answer
   ``#shutdown`` within 10 seconds can still be saving, so it gets the wait too. The restart that follows is
   immediate, and dzo does not announce it to players (use ``dzo restart``
   for a countdown). ``method: kill`` skips the request and kills the server at once.
   ``ignore_asserts`` (default ``true``) starts the server with a stdin that answers
   "Ignore" to the ``(A)bort (R)etry (I)gnore`` prompt of an assertion. The experimental
   builds raise one at every shutdown ("Script is leaking!"). With a stdin at end-of-file
   (any container) they spin forever and wait for the answer. Set it to ``false`` to start
   the server unchanged. See :doc:`operations`.

``restarts``
   Maintenance restarts; site default.

   ``schedule``
      The times of day as ``HH:MM`` or ``Mon,Thu HH:MM``, see :doc:`operations`. Default: none. The web interface can
      change this time on the page of a server (:ref:`web-settings-times`).
   ``announce``
      The countdown before the restart: ``minutes``, ``lock`` and ``kick`` (minutes before the
      restart, ``minutes`` >= ``lock`` >= ``kick``). The default is 0, no countdown. ``minutes`` can be 1440
      (one day) at most, because no restart takes a longer countdown. With a larger value on one server the whole site
      does not load, and the error names the key and the limit. Then ``dzo units sync`` changes nothing, ``dzo serve``
      does not start, and no server gets its scheduled restart. An older dzo accepted a larger value: correct it before
      the upgrade. After a change, run ``dzo
      instance apply <name>``: the timer starts ``minutes`` before the restart, and its service has ``minutes``, ``lock``
      and ``kick``. Until then, the timer keeps the earlier numbers. ``text`` is the message. ``ways`` sets how
      and when it reaches the players, with ``within``, ``way``, ``type``, ``every``, ``at`` and
      ``now``. The explanation is in :doc:`operations`. The web interface can change ``minutes``, ``lock``, ``kick``
      and ``text`` on the page of a server (:ref:`web-settings-times`); ``ways`` only in git.

``health``
   ``startup_timeout`` is how long a start can take (large mod lists load
   slowly; default ``45m``). ``interval`` (default ``60s``) × ``retries`` (default 5) is how
   long a hung server can stay hung before dzo kills it. Site default.

``restart_limit``
   Crash-loop brake: after ``burst`` (default 5) starts within ``interval`` (default ``30m``)
   the server stays stopped and dzo alerts you. The limit counts the starts after a crash, and those of
   ``dzo instance start`` and ``dzo instance restart``. ``dzo start``, ``dzo restart``, a scheduled restart and a
   restart of the web set the counter back to zero before they start the server. So they also work for a server that
   the limit stopped. For ``dzo instance start`` run ``dzo instance ack-failure <name>`` first. dzo accepts
   ``cooldown`` for a retry after that time but does not act on it yet. Site default.

``notify``
   ``discord`` lists the names of the webhooks of ``notify.discord`` in ``config.yaml``
   this instance reports to. Unset: the webhook named ``default``. ``[]``: none. Site default.

``killfeed``
   Posts the kills of the instance to Discord, so a community can follow its server. Off unless
   ``discord`` names at least one webhook. It needs the :doc:`dzo-admin mod <admin-map>` (0.5.0 or
   newer) on the instance, because the mod reports the kills (see :ref:`event-feed`); without the
   mod dzo posts nothing. Not a site default: set it per instance. The ``notify`` key is a
   different thing: it routes the operator's notifications (updates, restarts, crashes).
   The killfeed has its own targets, so a public channel can get the kills and a private one the
   operator messages.

   ``discord``
      The names of webhooks of ``notify.discord`` in ``config.yaml`` that get the kills; any number.
      A name that is not there is an error when dzo resolves the instance (``dzo instance render``,
      ``dzo serve``), not a silent no-op. Unset or ``[]``: the killfeed is off.
   ``delay``
      Holds every kill back for this long before dzo posts it (``10m``, ``1h``; default ``0``, at once;
      at most ``24h``). It is meant for PvP servers: a kill posted at once tells everybody where a fight
      happens. The delay counts from the moment ``dzo serve`` receives the kill. A changed ``delay``
      applies to the kills that come after the change; the ones already waiting keep their time.
   ``ai_killers``
      Include kills by DayZ Expansion AI (default ``true``). The killer appears as
      ``AI "Name" (faction)``: the AI's own name and its faction, each only when it has one
      (dzo-admin 0.6.1). Older mods send only the faction.
   ``ai_victims``
      Include players killing AI (default ``false``).
   ``deaths``
      Also post deaths without a killer: infected, animals, explosions, vehicles without a driver,
      falls, starvation and bleeding (default ``false``).

   .. code-block:: yaml

      killfeed:
        discord: [pvp]        # posts to the webhook named pvp
        delay: 10m            # a PvP server: kills appear ten minutes later
        deaths: true          # and what the infected did

   A kill is one line, for example ``💀 **Alice** killed **Bob** with M4-A1 (123 m)``, ``🤖 **AI "Frida" (East)**
   killed **Bob** with AKM (54 m)`` (melee has no distance) or, with ``deaths``, ``☠️ **Bob** was killed by
   infected``. dzo never posts positions. Names and weapons come from players and mods, so dzo escapes
   Discord markup and mentions in them: they show as text and ping nobody. dzo posts kills that are
   due together (a grenade, a raid) in as few messages as fit under Discord's limit of 2000
   characters, in order.

   The killfeed is best effort and never slows the game. dzo drops and logs a post that fails,
   that Discord refuses with its rate limit (429) or that takes longer than 5 seconds. It does
   not retry it. The later kills go out on time. At most 500 kills wait per instance; beyond that
   dzo drops the oldest. Kills that wait for their delay survive a reload of the site
   (``SIGHUP``) but not a restart of ``dzo serve``. dzo does not post kills that happened before
   ``dzo serve`` started. The same events, with chat and base
   building, are on the events page (:doc:`web`) and in ``dzo events`` (:doc:`cli`).

``hooks``
   Scripts for the hook points ``pre_start``, ``post_stop``, ``pre_update``, ``post_update``,
   ``post_download``, ``post_merge``, ``post_render`` and ``post_backup``: each a list of paths
   relative to ``instances/<name>/``. When they run, and what a failing script does, is in
   :doc:`missions`. Not a site default.

``backup``
   The snapshot policy, see :doc:`backups`; site default. ``before`` lists the changes that
   take a snapshot first (``update``, ``mod_update``, ``mission_update``, ``config_change``,
   ``render``; the first four are the default, ``[]`` none). ``schedule`` lists the times of the
   periodic snapshots, like ``restarts.schedule``. After a snapshot dzo prunes the oldest.
   ``keep`` is the number kept (default 20), ``keep_by_reason`` a limit per reason
   (``scheduled``, ``update``, ...). ``max_age`` is how old a snapshot can get
   (``30d``, ``12h``). ``min_keep`` is the number never to go below (default 3).
   ``min_free_bytes`` is the free space to keep by pruning the oldest first (``50GiB``).

serverDZ.cfg
------------

Keep your normal ``serverDZ.cfg`` in the instance directory. dzo sets the two keys
it owns: ``Missions/DayZ/template`` (the instance's ``map``) and ``steamQueryPort``
(``ports.query``). Everything else stays as you wrote it. dzo gives the game port on
the command line (``-port``). The render writes the result to the instance's
``runtime/serverDZ.cfg`` (see :doc:`missions`). ``dzo servercfg diff <old> <new>``
compares two files.
