.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

dzo — DayZ server operator
==========================

dzo runs and maintains DayZ dedicated servers on a Linux host. It installs the
server and workshop mods, and prepares each server's mission. Every server runs
as a rootless podman container managed by systemd. dzo restarts servers
gracefully and keeps mods up to date. It takes btrfs snapshots before changes,
and exports monitoring data. An optional web interface adds player management, moderation and a live
admin map. Debian 13 is the reference distribution; :doc:`installation` lists the
other distributions and the level each one is tested at.

.. figure:: images/map.webp
   :alt: The live map of Chernarus with players, vehicles and events

   The live map of the web interface. :doc:`web` shows the other pages.

.. note::

   dzo is under active development. These pages describe how dzo works and is
   meant to be used. Commands and options can still change from one release to
   the next. The changelog of the package (``/usr/share/doc/dzo/changelog.Debian.gz``
   on Debian) says what changed.

Where to start
--------------

* New to dzo: read :doc:`overview`, then follow :doc:`installation` and
  :doc:`quickstart`.
* On a host that runs nothing but containers:
  :doc:`container`.
* In a hurry: the :download:`two-page cheat sheet (PDF) <cheatsheet/dzo-cheatsheet.pdf>` has
  the setup steps and the everyday commands.
* Coming from ``dayzdockerserver``: see :doc:`migration`.
* Something is broken: see :doc:`troubleshooting`.

.. toctree::
   :maxdepth: 2
   :caption: Getting started

   overview
   installation
   container
   dev-host
   quickstart
   migration

.. toctree::
   :maxdepth: 2
   :caption: Administration

   configuration
   resolved-instance
   missions
   mods-and-updates
   operations
   backups
   monitoring
   troubleshooting

.. toctree::
   :maxdepth: 2
   :caption: Web interface

   web
   geoip
   moderation
   api
   admin-map

.. toctree::
   :maxdepth: 2
   :caption: Reference

   cli
   development
   faq
