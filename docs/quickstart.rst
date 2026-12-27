.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Quick start: the first server
=============================

This walk-through creates one vanilla Chernarus server. All commands run as the
service user (``sudo -iu dayz``). It follows what has been run end to end on a
development host; :doc:`cli` lists every command.

1. Point dzo at your site repository
------------------------------------

Create an empty git repository for your configuration and add it to
``/etc/dzo/config.yaml``:

.. code-block:: yaml

   site:
     remote: ssh://git@<git host>/<you>/dayz-site.git   # or https://, or a local path
     branch: main
     # a minimal file: every other key has a default, see Configuration for all of them

.. code-block:: sh

   dzo setup            # directories, container images, the site checkout
   dzo site validate    # loads the site and resolves every instance

``dzo site pull`` fetches changes you pushed to the site repository later.

2. Log in to Steam and install the server build
-----------------------------------------------

.. code-block:: sh

   dzo steam login --user <steam account>     # password and Steam Guard
   dzo product install dayz-stable            # about 3 GB

3. Describe the instance
------------------------

Create ``instances/chernarus/instance.yaml`` in the site repository:

.. code-block:: yaml

   name: chernarus
   product: dayz-stable
   map: dayzOffline.chernarusplus   # mission source: Bohemia's Central Economy repository
   ports: {game: 2302, rcon: 2303, query: 27016}
   network: host                   # required: host or publish
   mods: []
   restarts:
     schedule: ["00:00", "04:00", "08:00", "12:00", "16:00", "20:00"]    # every 4 hours

This is a minimal file; every key and its default is in :ref:`instance-yaml`. Creating
``instance.yaml`` and ``serverDZ.cfg`` still needs a text editor today (:ref:`web-editor-free-setup`).

Without ``mission_source`` the mission comes from the ``dayzOffline.chernarusplus``
folder of the Central Economy repository (see :doc:`missions`). Add a
``serverDZ.cfg`` next to it (your usual server settings, with a
``password``). dzo sets the mission ``template`` and the Steam query port
itself. Commit, push, then:

.. code-block:: sh

   dzo site pull
   dzo site validate

4. Render and start it
----------------------

.. code-block:: sh

   dzo instance render chernarus --dry-run   # what would be written
   dzo instance create chernarus             # subvolume, pristine mission, first live mission
   dzo instance apply chernarus              # writes the container units and timers
   dzo start chernarus
   dzo status chernarus

``dzo start`` returns once the container is healthy, that is when the server
answers Steam queries. Follow the console with ``dzo logs chernarus -f``.

5. Add a mod
------------

.. code-block:: sh

   dzo mod add 1559212036 --instance chernarus            # Community Framework
   dzo mod add 1828439124 --instance chernarus --server   # loaded with -servermod
   dzo mod add dzo-admin --instance chernarus             # a local servermod
   dzo instance mods list chernarus                       # the order is the load order
   dzo restart chernarus --minutes 5

``dzo mod add`` installs the mod and then adds it to ``instance.yaml`` of the site
checkout; commit and push that file. ``dzo instance mods move`` and ``dzo mod remove``
edit the list the same way.

The restart announces itself in game, locks the server, kicks the remaining
players and restarts with the new mod generations. See :doc:`operations`.

A web interface with logins
---------------------------

The web interface has real logins (:ref:`web-login`). On the host of ``dzo serve``, set the keys of
``config.yaml`` first: ``serve.web_url``, ``web.tls``, and ``web.trusted_proxies`` if a reverse proxy
stands in front. ``dzo units sync`` reloads only the site in a running ``dzo serve``, not ``config.yaml``. A later
change of these keys needs a restart of ``dzo-serve.service`` or ``dzo-web.service``.

.. code-block:: sh

   # config.yaml: serve.web_url: https://dzo.example.org  (where people open the web interface)
   sudo -iu dayz dzo token create web --role admin --web > /var/lib/dzo/secrets/web.token
   sudo -iu dayz dzo user grant <your Steam64 ID> --role admin --username <name>
   sudo -iu dayz dzo units sync

Then open the web interface. Sign in through Steam and set up your second factor: an authenticator
app or a passkey. If Steam sign-in does not work yet, give yourself a password with
``dzo user password <name>``. Put the web interface behind HTTPS: certificate files in ``web.tls``, or
a reverse proxy (:ref:`web-https`).

To change the mods and the times of a server in the web interface, set ``site.auto_push: true`` in
``config.yaml``. Then give the host the right to push to ``site.remote``. Each save is then one commit
in the site repository (:ref:`mods-and-times`).

What next
---------

* The :download:`cheat sheet (PDF) <cheatsheet/dzo-cheatsheet.pdf>`: these steps and the everyday
  commands on two A4 pages. The package installs it as ``/usr/share/doc/dzo/dzo-cheatsheet.pdf``.
* Mod integrations and mission overlays: :doc:`missions`
* How the server is stopped and restarted: :ref:`stopping-the-server`
* Automatic mod updates and server upgrades: :doc:`mods-and-updates`
* Snapshots and restores: :doc:`backups`
* The web interface and the live map: :doc:`web`
* Prometheus, Icinga and Discord: :doc:`monitoring`
