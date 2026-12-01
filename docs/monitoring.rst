.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Monitoring and notifications
============================

You can watch dzo from another machine: Prometheus scrapes metrics,
Icinga checks a status endpoint, and Discord gets notifications.

The exporter
------------

``dzo-exporter.service`` serves

* ``GET /metrics`` in Prometheus format,
* ``GET /status`` and ``GET /status/<instance>`` as JSON for Icinga.

It listens on ``:9464`` over plain HTTP by default. It exposes no secrets and no
player IP addresses.

.. code-block:: yaml

   exporter:
     listen: ":9464"
     tls:
       cert_file: /etc/dzo/tls/cert.pem      # default: empty (plain HTTP); with key_file
       key_file: /etc/dzo/tls/key.pem        # default: empty
       client_ca_file: /etc/dzo/tls/ca.pem   # default: empty; set for mutual TLS (needs cert_file)
     allow: ["192.0.2.0/24"]       # default: none = every address; otherwise a CIDR allow-list
     bearer_token_file: /var/lib/dzo/secrets/exporter.token   # default: empty = no token

**Certificates are reloaded without restarts.** Replace the files (for example
from a certbot or lego deploy hook) and run
``systemctl --user reload dzo-exporter``. Or just wait: the exporter picks up changed
files automatically. A certificate change never involves game servers and never restarts a server.
The exporter rejects an invalid new certificate, and the old one stays
active.

Run it with ``dzo exporter`` (the unit does that). It answers from a snapshot that a background task
refreshes every 15 seconds, so a scrape never waits for a game server. The exporter refreshes the
expensive values, the size of the cache and the mission drift count, every 10 minutes. ``dzo status [<instance>] [--json]`` prints what the
exporter would report, and ``dzo status --write /run/dzo/status`` also writes the
local status files, one per instance, for debugging.

What it reads: systemd (``ActiveState``, restart count, start time), podman (the
container's health) and the Steam query on the instance's query port (players, round trip). It also
reads the mission manifest and the record of the last render failure of the
instance, the snapshot index (backups) and the Steam login status. The restart
counter is systemd's own, reported as ``reason="all"``: the reasons ``crash``,
``health``, ``scheduled``, ``update`` and ``manual`` are not told apart yet.
In-game metrics from MetricZ are not included.

Main metrics
------------

.. list-table::
   :header-rows: 1

   * - Metric
     - Meaning
   * - ``dzo_instance_up``
     - server running and answering
   * - ``dzo_instance_health{state}``
     - ``starting``, ``healthy`` or ``unhealthy``
   * - ``dzo_instance_players``
     - players online
   * - ``dzo_instance_restarts_total{reason}``
     - restarts by ``crash``, ``health``, ``scheduled``, ``update``, ``manual``
   * - ``dzo_instance_last_render_success``
     - 0 when the last render failed
   * - ``dzo_instance_mission_drift_files``
     - managed mission files changed outside dzo
   * - ``dzo_instance_mods_pending_update``
     - mod updates waiting for a restart
   * - ``dzo_backup_count{instance}``
     - complete snapshots
   * - ``dzo_backup_last_success_timestamp{instance,reason}``
     - time of the newest snapshot per reason
   * - ``dzo_logs_archive_bytes{instance}``
     - size of the archive of rotated profile logs
   * - ``dzo_profile_unmatched_bytes{instance}``
     - large files in ``profiles/`` that no log rotation rule matches (a new mod log shows up here)
   * - ``dzo_product_update_available``
     - a new server build is available (manual upgrade needed)
   * - ``dzo_steam_session_valid``
     - 0 when a Steam login is needed
   * - ``dzo_disk_free_bytes``, ``dzo_cache_bytes``
     - disk usage

Icinga
------

Install the ``dzo`` package on the Icinga host or satellite as well. It provides
monitoring plugins that follow the usual OK/WARNING/CRITICAL/UNKNOWN rules:

.. code-block:: sh

   # everything dzo knows about one instance, with players/uptime/restarts as perfdata
   dzo check remote --url https://<game host>:9464/status --instance deerisle

   # global checks
   dzo check remote --url https://<game host>:9464/status --updates
   dzo check remote --url https://<game host>:9464/status --steam
   dzo check remote --url https://<game host>:9464/status --disk

   # the game server itself, independent of dzo
   dzo check a2s <game host>:8716

Icinga 2 ``CheckCommand`` definitions and example services are shipped in
``/usr/share/doc/dzo/examples/icinga2/``.

Discord
-------

Configure a default webhook and, optionally, named webhooks with event filters
in ``/etc/dzo/config.yaml``. Each instance uses the default unless its
``notify.discord`` lists other targets (``[]`` disables notifications).

Events include mod updates, available server builds, restarts, health changes,
crash loops, failed renders, mission drift, Steam login required, and failed
jobs. dzo combines bursts into one message ("12 mods updated, 3 servers
restarting").

No Discord message pings anyone: dzo sends ``allowed_mentions: {parse: []}``, so a player name or a
chat line with ``@everyone`` in it shows as text. The webhook calls have a timeout of 10 seconds.

The killfeed, which posts the kills of a game server, is a separate setting of the instance
(``killfeed``, see :doc:`configuration`) and uses the same webhooks. Give it its own webhook for
the public channel; ``notify.discord`` stays for the operator.

.. code-block:: sh

   dzo notify test [--target admins]

Logs in Loki
------------

dzo does not ship logs itself. It writes them to stable places that a log agent
(Grafana Alloy, promtail, vector) can collect:

* journald: ``dzo-<name>.service`` (server console) and ``dzo-*`` jobs, as
  structured JSON with ``instance``, ``job`` and ``event`` fields.

For the game's own logs we recommend the
`dzo_logz <https://steamcommunity.com/sharedfiles/filedetails/?id=3818110406>`_
mod together with a Loki installation. The logs stay searchable, and you can keep
them for as long as you want. This is a setup you do yourself:

* install and configure the dzo_logz mod as described on its Workshop page;
* run Loki (with the retention and disk space that the log volume needs) and a
  log agent that ships the mod's log files, plus the journald logs above, to it.

dzo does not configure the mod, does not generate any agent or Loki
configuration, and does not read these logs.

If you configure an OTLP endpoint, dzo can also export operator jobs (update check, download,
render, restart) as OpenTelemetry traces.
