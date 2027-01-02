.. SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
.. SPDX-License-Identifier: AGPL-3.0-or-later

Admin map and the dzo-admin mod
===============================

The web interface has a live map of each server: players, vehicles, active
events and markers from other mods. Dragging a player's icon teleports the player, and
the context menu of every icon offers its actions.

.. figure:: images/map.webp
   :alt: The live map of Chernarus with players, vehicles and events

   The whole map. The colour of a player's icon shows the health. The players are invented.

Teleporting by drag
-------------------

Press a player's icon (operators and admins only) and drag it. From the moment you press until you confirm or
cancel, the icon does not follow the live updates. So it does not jump away, and nothing replaces it under the
pointer. The latest report of the player is kept and applied afterwards. The icon sits exactly under the pointer,
also when you move fast. The drop point is where you let go (clamped to the world). Other icons ignore the pointer
while you drag, so crossing them neither opens their tooltips nor interrupts the drag. A confirmation asks
``Teleport <name>?`` with the coordinates. You can pan and zoom to check the drop point before you answer; the
confirmation stays with the icon. Teleport sends the command. When the teleport is done, the icon goes to the
player's reported position. If the game server refuses, or you cancel, the icon goes back to where the player is
now. It does not go back to where the drag began. If the player disconnects while you decide, the confirmation
closes and nothing is sent. A plain click on an icon opens its menu as before.

The dzo-admin server mod
------------------------

Everything that changes the game goes through **dzo-admin**, a small server-side
mod (clients do not need it). It reports players and vehicles and carries out
admin actions:

* direct messages and broadcasts (in chat in yellow, red or green, or as an
  on-screen notification),
* teleport (to a map position or to another player),
* heal a player (every damage zone, blood, shock, broken bones, bleeding, diseases,
  heatstroke, stamina and unconsciousness; food and water are filled, and a bolt that
  is stuck in the player falls to the ground), repair everything a player carries and
  wears, or kill them,
* spawn items into a player's inventory, hands or on the ground, and items and vehicles at a point of the map,
* repair vehicles (including refuelling and fitting missing parts), flip them upright, move them (to get a stuck one out), or delete them (never with crew inside),
* raise a territory flag (fills its timer),
* charge the codelocks inside a base, edit the members of an Expansion territory and destroy a whole base.

The mod connects *out* to dzo. About once a second it posts what changed and the
results of finished actions to ``dzo serve``, and gets the next actions in the
reply. Nothing connects into the game server. The mod knows persistent
vehicles of the car type (``CarScript``, which includes most modded cars),
motorbikes (``MotorbikeScript``) and boats (``BoatScript``). All of them can be spawned, repaired, flipped, moved and deleted.
Each vehicle has a kind, ``car``, ``motorbike``, ``boat``, ``bicycle`` or ``helicopter``, shown in the vehicle list, with an icon of its own on the map.
With DayZ Expansion loaded the mod also reports the vehicle's owner (the name on its
key chain). It also reports the vehicles under an Expansion cover (``*_Cover``)
as ``covered`` vehicles (drawn in amber instead of white). Expansion stores these
vehicles; they are not in the world as cars. They are on the map and in the list
with their class, place and owner. They have no health, fuel or crew and no repair,
flip or delete actions. Without Expansion nothing changes. The bicycles of the DayZBicycle mod are motorbikes to the
game (their ``Bicycle_Base`` derives from ``MotorbikeScript``; older versions of the mod were cars). The
helicopters of mods are cars. dzo gives a car or a motorbike the kind whose class list has its class.
``bicycle`` is the kind for the DayZBicycle mod and the mods built on it (``Old_Bike*``,
``Lady_Bicycle*``, ``MMTArma``, the classes of its event). Their bicycles need dzo-admin 0.8.0, the
first release that reports motorbikes. ``helicopter`` is the kind for the
helicopters of DayZ Expansion (``ExpansionMh6*``, ``ExpansionMerlin*``, ``ExpansionUh1h*``,
``ExpansionGyrocopter*``) and the Mosquito of Deer Isle (``RFMosquito``).
``admin.vehicle_kinds`` adds the classes of other mods.

Boats are vanilla ``Boat_01_*`` and the Expansion boats, whose Zodiac is a car to the game and
Boat_01 a ``BoatScript``. The mod itself reports them as kind ``boat``, with a ship icon. A boat has fuel
and parts but no wheels: ``wheels`` repairs nothing on it and ``fluids`` fills its tank.
The mod puts a spawned or moved boat on the surface of the water, not on the seabed. (The height
of the water above the ground is added where there is water.) Boats need dzo-admin 0.7.0.
``vehicle_kinds: {boat: [...]}`` adds the boat classes of other mods that are cars or motorbikes to the game.

Markers have no frame, so that the icon gets all the room. The map tells them apart by shape and edge: players are round dots
in the colour of their health, with a white ring. Vehicles are white icons with a dark edge. Events and other markers are
icons in the colour of their layer with a light edge. Zoomed out they shrink, the players least.

Installing it
~~~~~~~~~~~~~

dzo-admin is a local server mod, not a Steam Workshop mod. The dzo package ships
the packed mod in ``/usr/share/dzo/servermods/dzo-admin``. A source checkout
builds it with ``make servermods`` into ``dist/servermods/dzo-admin``. The
output is reproducible, so the PBO hash is the same on every build. The
directory also holds ``compat.yaml``, which records the commit of the dzo-admin
source and the hash of every PBO that was built from it. ``dzo mod add`` and
``dzo mod update`` check the packed mod against it and refuse a PBO that
differs. ``--ignore-compat`` uses it anyway, for example for a build of your
own. Point ``site.yaml`` at it and enable it per instance:

.. code-block:: yaml

   # site.yaml
   local_mods:
     dzo-admin: {path: /usr/share/dzo/servermods/dzo-admin}

   # instances/deerisle/instance.yaml
   mods:
     - {local: dzo-admin, server: true}
   admin:                         # every key is optional
     disabled: false              # default; true switches the integration off
     sync_ms: 1000                # defaults: 1000 ms, then seconds below
     players_s: 5
     vehicles_s: 60
     markers_s: 10
     events_s: 30
     allow_spawn: true            # default
     move_occupied_max: 200       # default; metres, 0 = never move a vehicle with players inside
     allow_classes: []            # default: none
     deny_classes: ["Land_*"]     # trailing * = prefix
     vehicle_kinds: {bicycle: ["Bike_*"], helicopter: ["MyHeli_*"]}   # default: none
     vehicle_forget_days: 7       # default; 1..3650; days a vehicle's record is kept after it stopped being reported

Run ``dzo mod add dzo-admin --instance deerisle --server`` to install it, then
start the instance. dzo recognises the mod by the name ``dzo-admin``.

``dzo instance render`` compares the installed copy of dzo-admin with the build in
``compat.yaml`` next to the packaged mod. When they differ, it prints a warning,
with the ``dzo mod update`` to run. A package upgrade does not touch the copies
in the instances. An older mod can then look for its config in another place
and sit idle without a word.

Every time the instance starts, ``dzo instance render``
writes the mod's configuration to ``profiles/dzo/admin/config.json`` with a
**new token**. The file is readable by the owner only and is not part of the
site repository. The token is the only protection of the endpoint, so keep ``serve.mod_listen`` on
the local host. With ``network: host`` the mod connects to ``127.0.0.1``; with
``network: publish`` to ``host.containers.internal``.

Settings in ``instance.yaml`` under ``admin`` (see :doc:`configuration`):

* ``sync_ms``, ``players_s``, ``vehicles_s``, ``markers_s``, ``events_s``: how
  often the mod polls for actions and pushes each kind of state;
* ``allow_spawn``, ``allow_classes``, ``deny_classes``: which item classes
  admins can spawn. A class must be a valid class name, must not match a deny
  entry, and, if an allow list exists, must match it. dzo also rejects classes
  the server did not report;
* ``move_occupied_max``: the farthest, in metres, the mod can move a vehicle with players inside (see
  *Moving vehicles*); default 200, 0 refuses those moves, negative values are refused. The mod reads it at the
  start of the server, so a change takes effect with the next ``dzo instance render`` and restart;
* ``vehicle_kinds``: class names (one ``*`` allowed) by kind, ``bicycle``, ``boat`` or ``helicopter``, of other
  mods, on top of the classes dzo knows:
  ``vehicle_kinds: {helicopter: ["MyHeli_*"], bicycle: ["Tandem*"]}``. dzo matches the classes against the
  vehicles the mod reports as ``car`` or ``motorbike``;
* ``vehicle_forget_days``: how long ``dzo serve`` keeps the record of a vehicle that is no longer reported
  (default 7, at least 1). ``dzo serve`` keeps one record per vehicle in its database, taken from the vehicle
  snapshots of the mod. The record holds the type and, when the mod reports them, the last driver and the time
  of the last drive. It also holds when the vehicle was first seen. A vehicle missing from a snapshot (a
  restart, a storage problem) is only hidden and comes back with its record. ``dzo serve`` forgets
  it after this many days. A vehicle back after longer starts a new record. Nothing on the vehicles in the game
  changes. Records start once the mod reports drivers (``dzo-admin`` 0.8.0, hello feature ``driver``). With
  an older mod nothing is recorded. So the age of a vehicle does not start long before the mod can tell who
  drove it. Recording begins when you update the mod. The value is an integer from 1 to 3650 (ten years).
  Taken up on the next ``dzo serve`` reload. ``dzo serve`` also forgets the records of an instance that was
  removed from the site (its own setting is gone with it). It forgets them after the default of 7 days, at the
  next reload or hourly sweep of ``dzo serve``.

Without dzo-admin the web interface cannot show the map or run actions. Other
features that do not need it (status, RCon) are unaffected.

Check that it works: ``dzo player list <instance>`` shows the online players
once the mod has connected. The instance page shows "dzo-admin connected".

``dzo serve`` logs the connections (``journalctl --user -u dzo-serve``, or its stderr). At start and
after a reload it says per instance whether the token file exists. While running it logs ``mod
connected``, ``mod reconnected``, ``mod restarted`` (the server restarted and sent its hello) and
``mod lost`` (no sync for 10 seconds). It also logs the refusals, once a minute per address and
reason: a token that matches no instance, a protocol mismatch, an unreadable body. The line for
a token that matches no instance names the instances without a token file. Tokens are never
logged. An instance that stays silent in this log has a mod that does not reach the endpoint at
all. Check ``endpoint`` in the mod's ``$profile:dzo/admin/config.json`` and that the instance
really runs with the mod.

The mod endpoint limits what one sync may carry. These limits are fixed. They are far above what
the mod sends.

* A blocked address gets ``429`` before dzo reads the body. Ten wrong tokens block an address for a
  minute.
* A body is at most 16 MiB. A larger body gets ``413`` when its ``Content-Length`` says so, and
  ``400`` otherwise. A sync at every count limit below, with DayZ Expansion vehicles, is about
  9 MB, so the count limits apply first.
* dzo reads only the token first. A body with a wrong token gets ``401`` and is not decoded.
* One sync carries at most 256 players, 8192 vehicles, 8192 markers, 256 layers, 4096 events,
  1024 results, 512 feed events and 2048 class names. A sync over one of these limits gets
  ``400`` and dzo ignores all of it.
* A class list (spawnable items or vehicles) has at most 100000 names. Each name must be a class name
  (letters, digits and ``_``, at most 128 characters). A chunk that breaks a rule, or that holds more
  names than the list ``total``, empties the list. dzo then asks the mod to send the list again.

Moving vehicles
---------------

To get a stuck car out, press its icon and drag it. This is for operators and admins only,
and not for a covered Expansion vehicle. A confirmation asks ``Move <class>?`` with the coordinates.
As with players you can pan and zoom to check the drop point, and
the icon stays where you dropped it until the answer. The vehicle menu also has **Move to coordinates…**, and
``dzo vehicle move`` and ``POST /vehicles/<id>/move`` do the same (:doc:`api`).

The highest surface at the point is the ground, the water, or a road, rock or roof on top of it.
The mod puts the underside of the collision box of a car, truck, motorbike or Expansion helicopter 0.3 metres
above that surface. The vehicle is upright, keeps its heading and has its speed and spin set to zero.
A vehicle put inside an object is thrown out or falls through the world, where the game deletes it.
A point on a building therefore puts the vehicle on its roof. A vehicle without a collision box goes 1 metre
above the surface instead. A boat goes 1 metre above the water, also under a bridge, and its speed and spin
are not reset, because the collision box of a boat does not give its floating height. A vehicle spawned at a
point (not a boat) is placed the same way. This needs dzo-admin 0.11.1; an older mod puts the vehicle 1 metre
above the surface (0.8.1) or at the terrain height alone.

The origin of a wheeled vehicle (ATV, bicycle, motorbike, car) is at the ground where its wheels touch it, and
its collision box starts above the origin. The mod gives that box at least 0 metres of lift, so the wheels keep
their 0.3 metres above the surface. Without that limit, such a vehicle sat lower than 0.3 metres, or in the
ground. This needs dzo-admin 0.13.1.

A vehicle with **players inside** keeps them seated and moves them with it, under these rules:

* the move can be at most ``admin.move_occupied_max`` metres (default 200, ground distance); a longer one is refused with
  ``too far with players inside`` and 0 refuses every such move. An empty vehicle can go anywhere in the world;
* the mod switches the damage of the players and of the vehicle off just before the move and back on three seconds
  later, so the landing and the physics settling cannot hurt anyone. The damage goes on again whatever happens to the
  players or the vehicle in between;
* a position outside the world is refused.

This needs dzo-admin 0.7.0. The actions of the map show up in the audit log as ``vehicle_move``.

Flipping a vehicle
~~~~~~~~~~~~~~~~~~

**Flip upright** in the vehicle menu, ``dzo vehicle flip`` (:doc:`cli`) and
``POST /instances/<i>/vehicles/<id>/flip`` (:doc:`api`) do the same. The mod stands the vehicle upright where
it is and keeps its heading. For land and air vehicles it sets the speed and the spin to zero. Nothing else
about the vehicle changes.

The vehicle keeps its own height when that height is already above the surface. A vehicle under a bridge or
under a roof therefore stays there. The mod looks for a road or a bridge directly under the vehicle, not for
the highest surface over it. Before dzo-admin 0.13.1 a flip lifted every vehicle to the highest surface, which
put a vehicle parked under a bridge onto the bridge.

A vehicle more than 0.5 m below the ground is *under the map* (:doc:`web`). A flip lifts it to the highest
surface over its position, upright and above the ground. That is how you recover a vehicle that fell through
the world. The lift puts the wheels on that surface, so an ATV, a bicycle, a motorbike or a car no longer stays
in the ground.

dzo cannot tell a vehicle in a bunker or in a cave of the map from a vehicle under the map. A flip lifts both.
Do not flip a vehicle that stands in a bunker or in a cave, unless you want it above the ground. Move it out
instead.

A boat goes to the water surface that it floats on, 1 metre above it, and keeps its speed and spin: the
collision box of a boat does not give its floating height. Before dzo-admin 0.13.1 a flip put a boat on the
ground under the water.

A motorbike or a bicycle that a flip or a move stands up while nobody sits on it gets the kickstand set. A bike
that lies on its side is picked up first, because the new pose alone does not clear its fallen state. The mod
looks at the bike again 2 seconds later, because a light bicycle can lie down while it settles on a slope. A
bike with a player on it is left alone: the kickstand of a bike with crew is the rider's business. This needs
dzo-admin 0.13.1.

After a flip or a move the mod tells the players near the vehicle where it is now. It repeats this every half
second until the vehicle is at rest, for 10 seconds at most. This also works with players inside. Before
dzo-admin 0.13.2 the players could still see a parked car at its old place.

Known issue: in test runs, a ``Truck_01`` disappeared 10 to 20 seconds after a flip, while a player was near.
The cause is not known. A flipped vanilla boat did the same until dzo-admin 0.13.1, which puts it on the water.

A vehicle that was just spawned has no persistent id yet. Its id is ``n<low>.<high>`` (its network id) until the
game gives it one. Then it is ``v<b1>.<b2>.<b3>.<b4>``. Every vehicle command accepts both forms.

Deleting vehicles
-----------------

**Delete…** in the vehicle menu asks once and then removes the vehicle from the world.
A vehicle with players inside is never deleted. Its **Delete…** entry is greyed out with the reason, and
the game refuses a request that comes another way with ``vehicle has crew inside``.

The reason is a crash of the game: DayZ 1.30 crashes its server about 19 seconds after it deletes a
vehicle that a player sits in. Bohemia tracks the crash as `DZG-3111
<https://report.bistudio.com/issues/DZG-3111>`_, and it must be fixed in DayZ. There is no option to
force such a delete, in dzo, in the mod or on the map. Move the players out first. An older mod
also refuses the delete, because dzo never sends ``force``. Only a dzo before 0.10.0 can still force
it. dzo-admin 0.9.1 ignores ``force`` as well.

Links to a place
----------------

The map page opens on a place when the link has the world coordinates in metres: ``/b/<backend>/i/<instance>/map?x=7500&z=7600&label=Kill``.
``x`` is east, ``z`` is north, ``label`` is optional, up to 80 characters. The place gets a marker with the label as its tooltip
and the map zooms to it. Click the marker for "Remove marker", zoom and copy. The events page
(:doc:`web`) links the position of every event this way, and the link can be shared. A link whose ``x`` and ``z`` are not plain numbers
inside the world is ignored and the map opens as usual.

The vehicle list links a stored vehicle this way too, with ``sv=<vehicle id>`` added: its marker is the
garage's archive icon instead of the crosshairs. Its menu offers, beside
"Remove marker" and **Open in vehicle list**, the two garage actions of the vehicle panel:
**Retrieve to coordinates…** and **Move spawn point to coordinates…**. They are for people who can
teleport players. The marker is not moved by the vehicle stream: it stays until it is removed.

Links to a vehicle
------------------

**Open in vehicle list** in the menu of a vehicle opens the instance page at the row of that vehicle.
The page scrolls to the row, highlights it for a few seconds and opens its actions. The menu of a
stored vehicle marker has the entry too, and so has the menu of a covered vehicle.

The address of the page names the vehicle (``/b/<backend>/i/<instance>#vehicle-<id>``), so you can
share the link. When the list no longer reports the vehicle, the page says ``This vehicle is no
longer reported.``

Links to a player
-----------------

The player tables and the global player list link a player to the map of an instance:
``/b/<backend>/i/<instance>/map?player=<steam id>&name=<name>``. ``player`` is the Steam ID of the
player, 1 to 20 digits. ``name`` is optional, shows in the note and is cut to 80 characters.
Without it the note says ``Player <steam id>``. The map marks the player with a ring around the dot
and zooms to the marker.

The map then keeps the player in the middle while the player moves. A drag of the map stops this
following for the rest of the page's life; reload the page to follow again.

The map judges the player on every report of the mod. The result decides what it shows:

* **The player is on the map and alive.** The map zooms to the marker, opens its tooltip and
  follows the player. There is no note.
* **The player is on the map and dead.** A player who died and did not respawn keeps the body on
  the map. The map zooms to the body and the note says ``<name> is dead and has not respawned
  yet. The marker shows the body.``
* **The player is in no list.** The player respawns, still loads in, or left the server. The map
  does not move and the note says ``<name> is not on the map right now: respawning, still loading
  in, or no longer on the server. The map zooms to them when they appear.``

The note clears and the map zooms in again when the player appears. A player who respawns gets the
zoom again too, and the map follows the player again. The note is text only: a name from the link
never becomes markup of the page.

.. figure:: images/map-player.webp
   :alt: The map zoomed to a player, with the menu of the player open

   The map on a player from a link: the ring marks the player, and a click opens the menu.
   The circle is the territory of the flag.

A ``player`` value that is not 1 to 20 digits is ignored. The map opens as usual and shows no note.
The place link (``x`` and ``z``, see above) still works in the same address. The map shows both
markers. The zoom to the player comes last, so the player wins. While the player is in no list, the
map stays on the place.

The link needs the same permission as the map, that is the ``viewer`` role or higher
(:doc:`web`).

Map background
--------------

The map shows the map's own satellite imagery, built by dzo from the game's
data. Without it the map draws a plain 1 km grid; everything else works the
same.

The world name decides which imagery a map uses. The dzo-admin mod reports the
world of the running server (``chernarusplus``, ``enoch``, ``sakhal``, ``deerisle``, ...). The
web interface uses the tile set of that name, lower-cased, if one has been built
(``dzo map tiles status`` lists them). The choice is not per instance and the
tiles are not built by themselves. ``map_tiles.maps.<name>.source`` below only tells
``dzo map tiles build <name>`` where the source file is. Until it has been run, the map shows the plain grid and the title
says "no map imagery". The map needs the instance to be running with dzo-admin, because the world
name comes from it.

The imagery comes from the data PBO of the map, which holds the satellite tiles
and, for each, the world rectangle it covers. dzo reads the position, the
orientation and the overlap of every tile from that. So it does not matter which
corner a map numbers its tiles from, or how large the map is. The PBO is:

* **vanilla maps**: the DayZ *client's* ``worlds_<map>_data.pbo``
  (``Addons/worlds_chernarusplus_data.pbo``, ``Addons/worlds_enoch_data.pbo`` for
  Livonia, ``sakhal/Addons/worlds_sakhal_data.pbo``). The dedicated server's
  copy of these files only has stubs, and dzo refuses it with a message that says
  so.
* **modded maps**: the map mod's data PBO, for example DeerIsle's ``Addons/data.pbo``.

.. code-block:: sh

   dzo map tiles build enoch /path/to/DayZ/Addons/worlds_enoch_data.pbo
   dzo map tiles status

or name the file once in ``/etc/dzo/config.yaml`` (the key is the world name of
the mission) and run ``dzo map tiles build <map>``:

.. code-block:: yaml

   map_tiles:
     maps:
       enoch: {source: /srv/dayz/mapsources/worlds_enoch_data.pbo}

Building takes a few seconds and about 60 MB of disk per map. dzo
skips a source that was built before unless you pass ``--force``; ``dzo map
tiles status`` says when the source file changed since. ``dzo serve`` keeps the tiles below
``paths.cache`` and serves them to authenticated users only. So the web interface
shows them to everyone who can see the map, and to nobody
else. The imagery is Bohemia Interactive's artwork, which is why dzo builds
it on your host from your own game files and does not ship the tiles. The screenshots in
this documentation show it scaled down.

Active events
-------------

dzo-admin reports effect areas (contaminated zones) with their position and
radius, and events that other mods publish through the marker API. They are shown
as a map layer and available at ``/events`` in the API.

The events of the Central Economy are shown the way mods show theirs: by the class of
an object that belongs to the event. An event places a distinct object in the world: the
wreck of the helicopter, the police car, the tank, a locked container. A class watch
rule (see below) turns every object of such a class into a marker with an icon. dzo ships
rules for the events of the vanilla missions, so nothing has to be configured, and no
spawn positions or event files are involved. dzo finds an event that a mission or a mod
adds, or reconfigures through other files, as soon as a rule names its class. The
watch covers items, vehicles and buildings (which is what the wrecks, crashes, containers and
cisterns are). A marker is gone when its object is.

The shipped rules, one layer each (the layer is switched on and off in the map's layer
control):

.. list-table::
   :header-rows: 1

   * - Layer
     - Icon
     - Classes (subclasses match too)
   * - Helicopter crashes
     - helicopter
     - ``Wreck_UH1Y``, ``Wreck_Mi8_Crashed``, ``StaticObj_Wreck_Mi24_TK*``, ``StaticObj_Wreck_Chinook*`` (the ``_DE`` event variants too)
   * - Santa's sleigh
     - gift
     - ``Wreck_SantasSleigh``
   * - Airdrop planes
     - plane
     - ``jmc_plane`` (Deer Isle), ``ExpansionAirdropPlane*``, ``ExpansionAirdropStarDestroyer`` (DayZ Expansion)
   * - Airdrop targets
     - bullseye
     - ``jmc_airdrop_target``, the flare at the next drop position of Deer Isle
   * - Airdrop crates
     - cube
     - ``jmc_airdrop_crate*`` (Deer Isle: the falling and the landed crate), ``ExpansionAirdropContainer*`` (DayZ Expansion)
   * - Airplane crates
     - archive
     - ``StaticObj_Misc_SupplyBox*_DE``
   * - Trains
     - train
     - ``StaticObj_Wreck_Train_*_DE``
   * - Police cars
     - car
     - the police wrecks of the maps (``Land_Wreck_sed01_aban1_police*`` and its siblings)
   * - Ambulances
     - ambulance
     - ``Land_Wreck_S1023_Medic_Beige_DE``, ``Land_jmc_van_ambulance`` (Deer Isle)
   * - Water trucks
     - tint
     - ``Land_Wreck_Truck01_Aban1_Cistern*``, ``…Aban2_Cistern*`` (the ``_DE`` event variants too)
   * - Military wrecks
     - truck
     - ``StaticObj_Wreck_*_DE``, ``Land_Wreck_*_TK_DE``, ``Land_Wreck_Uaz`` (convoys)
   * - Roadblock wrecks
     - bullhorn
     - ``Land_Wreck_*_DE``, ``Land_wreck_*_DE`` (roadblocks, abandoned vehicles)
   * - Locked containers
     - lock
     - ``ContainerLockedBase``, ``Land_Mil_Container*_DE`` (the military containers of Nasdara)
   * - Fishing boats, military boats
     - ship, anchor
     - ``Land_Boat_Small9_DE``, ``StaticObj_PatrolBoat_Military_DE``
   * - Scientists
     - flask
     - ``StaticObj_FrozenScientist_DE``
   * - Survivor camps
     - fire
     - ``Land_jmc_ce_oven``, the camp fire of the Deer Isle survivor camps
   * - Submarines, Pinkies van, skeletons
     - anchor, birthday-cake, frown-o
     - ``Land_STAG_Submarine*``, ``Land_jmc_van_pinkies``, ``Land_jmc_skeleton_*`` (Deer Isle)
   * - Bonfires, Christmas trees
     - fire, tree
     - ``Bonfire``, ``ChristmasTree``
   * - Brick piles, plank piles
     - cubes
     - ``PileOfBricks``, ``PileOfWoodenPlanks``

A plane moves on the map. Every marker sync sends the current position of each watched object, so the plane of
Deer Isle and the plane of DayZ Expansion move while they fly. The marker is gone when the game deletes the plane.
The flare of Deer Isle and the crates of both mods work the same way: each marker shows its object at the position
that the object has at that moment.

These three layers are for operators and admins: a crate brings the best loot of the map, and the plane marks where
it comes down before any player sees a crate. Their visibility is ``operator``. A rule of your own for one of these
layers with another ``visibility`` changes it, for the markers of the mod as for the objects it watches.

DayZ Expansion plans the place where its crate comes down before the plane starts, and no object stands there. The
mod reports that place on the layer ``Airdrop targets``, with the icon and the colour of the flare of Deer Isle, as
long as the plane has not dropped its crate: the marker is gone when the crate is out and when the plane is. The
mod needs dzo-admin 0.13.0 for it, and DayZ Expansion with the missions module.

The first rule that matches a class wins, so the specific rules stand before the
catch-alls. A rule of your own with the same layer name (in ``admin_map: watch`` of an
instance or ``defaults:``) replaces the shipped one. ``admin_map: {vanilla_events: false}``
turns all of them off for an instance. Vehicles that events spawn are in the vehicle
layer, and infected, animals and the berries and mushrooms are not shown.

Contaminated areas are events of the mod itself. The mod reports a static or
dynamic gas zone (a thrown M18 smoke grenade) as soon as it exists. It reports
the radius of the zone (120 m for a dynamic one), and the map draws that circle
around the icon.

Event feed
----------

From version 0.5.0 the mod also reports what happens in the game:

* kills (Expansion AI too, with the weapon and the distance),
* deaths and their cause,
* joins and leaves,
* base building, part repairs and raids,
* combination locks cut,
* flags raised and lowered, and
* stashes buried and dug up.

Which fields each kind has is in the mod's README. What dzo does with them is in
:ref:`event-feed` (the API and the file kept on disk). It is also in the events page
(:doc:`web`), ``dzo events`` (:doc:`cli`) and the ``killfeed`` of an instance
(:doc:`configuration`). The mod buffers at most 256 events while dzo cannot be reached and sends them with
the next sync; dzo counts each event once. Chat and BattlEye kicks come from RCon, not from the mod.
dzo drops every event of a sync with another kind than the ones listed above, so ``admin``, ``kick`` and ``chat`` events always come from dzo itself. Cutting
a combination lock is deprecated in 1.30 and no item offers it, so ``lock_cut`` appears only with a mod that brings
the action back.

A ``build`` and a ``repair`` of a territory flag or of a rebuilt house carry the id the object has on the map in
the field ``oid``. It is the id of its marker, so dzo puts the builder next to that base. A fence, a watchtower
and a tent have no such id. This needs dzo-admin 0.9.0; the mod announces it with the feature ``builders``.

Flags and territories
---------------------

Every territory flag (the flagpole of base building) is a marker on the **Flags** layer, drawn
with the ``flag`` icon. Hovering over it shows how long the flag has left. The hover text
*goes down in 23d 4h* is the time the flag's refresher still runs; that is what ``dzo-admin``
reads from the game (``TerritoryFlag.m_RefresherTimeRemaining``).
The game adds one final refresh of 5 days after it, and dzo does not count it. A flag whose
refresher is used up says *goes down now*.

With DayZ Expansion loaded, a flag that is an Expansion territory also gets a thin circle on the
**Territories** layer. The circle has the territory's size (``TerritorySize`` of the Expansion
territory settings). The circle is only an outline: it has no name or tooltip on the map and clicks pass through it.
The name of the territory is the title of the menu of its flag (right-click the flag).
Without Expansion there is no Territories layer.

Such a flag also names the owner of its territory in the props of its marker: ``owner_id`` is the BI GUID of that
player (the hashed Steam ID the game reports) and ``owner_name`` the name of that member. dzo shows the owner on
the instance page, in the bases section. This needs dzo-admin 0.9.0; an older mod sends the territory name only.

Every flag marker also carries the class of its flag in the prop ``type``, for example ``DayZed_TerritoryFlag``
for a flag of a subclass of ``TerritoryFlag``. dzo shows that class as the type of the base, and it finds the
record of the flag again when the id of the flag changes. This needs dzo-admin 0.9.0; without the prop dzo reads
every flag as a ``TerritoryFlag``.

Operators (and admins) can right-click a flag and choose **Raise flag (fills the timer)**. The
flag goes to the top of its pole, and the action fills its timer to the full 40 days. That
is as if a player had raised a new flag (``dzo flag raise``, ``POST /instances/<i>/flags/<id>/raise`` in
the API, permission ``flag.raise``). The menu of the flag has **Charge codelocks (fills the batteries)** too
(see Base actions below).
The flag's id is the id of its marker; it is stable over restarts of the server. A flag that the game has not
written to its storage yet has no persistent id. Its id is then its class and its place, ``f`` and the class of
the flag, ``@``, the x and the z coordinate (``fTerritoryFlag@7320,7412``). dzo moves the records of that flag to
the persistent id once the game has one. This needs dzo-admin 0.9.0; an older mod sends ``f0.0.0.0``.

Both layers are visible to the roles ``operator`` and ``admin`` only, since they show where the
bases are. They appear in ``/map/markers`` and ``/layers`` of the API for those roles, and carry
the remaining time as ``ttl`` (seconds). This needs dzo-admin 0.4.0; an older mod shows no flags.

Base actions
~~~~~~~~~~~~

``dzo-admin`` 0.10.0 adds actions on a flag and on what stands around it. The mod announces them with the hello
feature ``base_actions``. The charge and the destroy work with and without Expansion; the member edits need
Expansion, because a vanilla flag has no members.

Every flag marker carries the radius of those actions in the prop ``radius``, in metres: the ``TerritorySize`` of
its Expansion territory, or, for a flag without one, ``REFRESHER_RADIUS``, the radius the game itself uses for a
flag (60 m). A flag whose base is being destroyed carries the prop ``destroying`` with the number of objects the
job still has to delete. The flag of an Expansion territory also carries ``territory_id`` and one prop ``member``
per member, ``<BI GUID> <rank> <name>``, with the rank ``2`` (owner), ``1`` (moderator) or ``0`` (member). dzo
shows them in the panel of the base (see :doc:`web`).

* ``flag_charge`` fills the battery of every vanilla ``DigitalCodeLock`` inside the radius: the ``BatteryD`` slot
  of a lock that lies there, or of a lock attached to what stands there (a fence part, a gate, the door of a map
  building). It answers ``charged 3 batteries; 1 codelocks without battery``. An Expansion code lock has no
  battery and is not touched. Permission ``flag.raise``; the same as *Charge codelocks* in the map menu.
* ``territory_member_add`` adds a player to the territory as a plain member (``c.guid`` is the BI GUID, ``c.text``
  the name), ``territory_member_remove`` removes one. The owner (rank ``2``) cannot be removed: a territory
  without an owner is not a state the game can handle. Both refuse a flag without a territory with ``flag has no
  territory``. Permission ``territory.edit`` (operator and admin).
* ``base_destroy`` deletes everything inside the radius in batches of 20 objects every second, the flag last: base
  parts, containers, tents, loose items, dead bodies of characters without an identity, codelocks on the doors of
  map buildings, and vehicles without crew. Nothing alive is deleted, a vehicle with crew stays (DayZ 1.30
  crashes the server after the deletion of a vehicle a player sits in, DZG-3111), and map buildings stay.
  From dzo-admin 0.10.1, a rebuildable house of DayZ 1.30 whose centre is inside the radius loses what players
  left on it: first its attachments (codelocks, combination locks, building materials; a codelock that leaves
  unlocks its door), then every part they built (doors, barricades, walls, windows), torn down as the game
  destroys a part. The house itself stays, and cleared rubble does not come back. The lock of a bunker of the map
  (``DigitalCodeLock_Bunker``) is part of the map: the destroy and the charge leave it alone.
  ``c.text`` has to be the name of the territory, or the id of the flag for a flag without a territory; a
  mismatch is refused with ``confirmation does not match``. Deleting the flag of an Expansion territory deletes
  that territory too. The command answers ``destroying N objects`` at once, and the end arrives in the feed as
  ``base_destroyed``. A restart of the game server in the middle stops the job; the flag still stands then, so
  the destroy can be run again. Permission ``base.destroy`` (admin only).

Groups, factions and territory owners
~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~~

``dzo-admin`` 0.11.0 reports the Expansion groups and AI factions, and it changes them. The protocol version
stays 1, because every change is additive. The mod announces each part with a hello feature, and it sets the
feature only when the module is loaded:

* ``expansion_groups`` needs Expansion Groups (``EXPANSIONMODGROUPS``). It means the sync part ``parties`` and
  the command ``player_group_set``.
* ``expansion_factions`` needs Expansion AI (``EXPANSIONMODAI``). It means ``faction`` and ``faction_set`` on
  every player, ``factions`` in the hello, and the command ``player_faction_set``.
* ``territory_owner`` needs Expansion Base Building (``EXPANSIONMODBASEBUILDING``). It means the command
  ``territory_owner_set``.

dzo checks the feature before it queues a command. A mod without the feature gets no command, and the API
answers ``409``.

The sync carries these fields:

* ``factions`` is in the hello only. It lists the names of the registered AI factions, sorted, without the
  ``eAIFaction`` prefix (``Raiders``, ``West``). dzo refuses a faction name that is not in this list, before it
  queues the command.
* Each player has ``faction``, the faction name, and ``faction_set``. ``faction`` is an empty string for a player
  without a faction. ``faction_set`` is ``true`` when the mod reports a faction. dzo does not read ``faction``
  without the feature ``expansion_factions``.
* ``parties`` is a sync part. It is in ``has`` and the mod sends it in full with every sync. Each party has
  ``id``, ``name``, ``owner`` (the BI GUID of the owner) and ``members`` (``guid`` and ``name``). The GUIDs are
  the ones Expansion stores, the same ones that the territory members use. dzo limits a sync to 1024 parties,
  256 members for each party and 256 factions, and it refuses a larger sync (``CheckCounts``).

Three commands change the affiliations. Each command checks ``expect`` against the current value first. When the
value is different, the command refuses with a message and writes nothing. dzo sends ``expect`` as the value the
operator saw. Each command runs all its checks before its first write. A refusal never leaves a change half done.

* ``player_group_set`` moves a player to a group. The fields are ``steam_id``, ``group_id`` (the target group,
  ``-1`` for no group) and ``expect`` (the current group id as text, ``-1`` for no group). The player must be
  online. The checks run in this order, and the first one that fails gives the message:

  #. ``player not online``.
  #. ``group changed meanwhile``: ``expect`` is not the current group id.
  #. ``no change``: the target is the current group.
  #. ``group not found``: Expansion Groups is not available, or the target group does not exist.
  #. ``the player owns their group``: a group owner cannot leave. The owner has to hand the group over in
     game first.
  #. ``group is full``: the target has as many members as ``MaxMembersInParty``. A value below 1 means no limit.

  The mod then removes the player from the old group, adds the player to the new group as a plain member, saves
  both groups, and tells the clients of both groups and the player. A group is saved at once, so a crash of the
  server does not lose the change.

* ``player_faction_set`` sets the AI faction of a player. The fields are ``steam_id``, ``faction`` (a name from
  ``factions``, or an empty string for none) and ``expect`` (the current faction name, or an empty string). The
  player must be online. The checks run in this order:

  #. ``player not online``.
  #. ``faction changed meanwhile``: ``expect`` is not the current faction.
  #. ``no change``.
  #. ``unknown faction``: the name is not a registered faction.
  #. ``the player leads other group members``: the target is none, and the AI group of the player has other
     members. Removing the faction would take the player out of that group.

  A new faction goes to the AI group of the player. A player without an AI group gets a new one with the
  faction. When the player leads an AI group with followers, the faction of the whole group changes, as in
  Expansion and COT. Only the faction none is refused in that case. The faction none removes the player from the AI group. Expansion saves the faction with the
  character, so a crash of the server before the next save of the character loses the change. With Hardline
  faction persistence, Expansion swaps the reputation of the player to the one of the new faction. This is
  a side effect of the game. dzo does not prevent it.

* ``territory_owner_set`` makes a player the owner of the territory of a flag. The fields are ``flag`` (the id
  of the flag), ``guid`` (the BI GUID of the new owner) and ``expect`` (the BI GUID of the current owner). Only
  the new owner must be online. The checks run in this order:

  #. ``flag not found``.
  #. ``flag has no territory``.
  #. ``owner changed meanwhile``: ``expect`` is not the current owner.
  #. ``no change``: the new owner is the current owner.
  #. ``new owner not online``.

  The mod adds the new owner as a member when the player is not one yet, and gives the player the rank ``2``
  (owner). The old owner stays in the territory with the rank ``0`` (member). The mod then sets the owner of the
  territory and of the flag, and sends the new member list to the clients. The change reaches the storage of the
  territory with the next save of the world. A crash of the server before that save loses the change.

The API and the web interface use the permissions ``group.edit`` and ``faction.edit`` for the first two commands,
and ``territory.edit`` for the owner change. Operators and admins have all three. Every API body field is
required: a request without ``expect`` answers ``400``, never "none". See :doc:`api` and :doc:`web`.

Rebuilt houses and wells
------------------------

DayZ 1.30 lets players rebuild some map buildings (houses, and wells where the game has them) part by part with the
rebuilding mechanic. Every such building with at least one part built appears as a marker.
It sits on the **Rebuilt houses** layer (``home`` icon) or the **Rebuilt wells** layer
(``tint`` icon), visible to ``operator`` and ``admin`` like the flags. Hovering
over one shows:

* ``worn down in 2h 3m``: the time until decay has worn the first of its parts down to its floor (the marker's ``ttl``, in
  seconds). **Decay does not remove the building or its parts.** A decaying part loses health until it reaches a fraction of
  its full health (its floor). Then it stays there, weakened. The time is for the weakest decaying part to get there. It is
  shorter while a sandstorm is active (decay runs 1.5 times as fast, and the marker says ``sandstorm: decaying faster``). It is
  missing when nothing is left to decay. That is ``decay: worn down`` when every built part is
  at its floor, and ``decay: off`` when
  the server has ``disableBaseDecay`` set in ``cfggameplay.json``.
* ``parts: 3/12``: built parts of all parts, ``weakest: wall_1 64%``: the built part with the lowest health, and ``floor: 40%``:
  the health at which its decay stops.
* ``locks: 2 code locks, 1 combination lock`` when the building carries any.
* for a well, ``water: drinkable`` or ``water: none yet``: the brick well only gives water once its roof is built.

A building with no part built is not shown. The map draws a house only while its decay timer runs (it has a ``worn down in``
time). A house whose parts are all worn down already gets no ``worn down in`` time. So do a
house where only the rubble was cleared, and any house on a server with
``disableBaseDecay``. The map leaves them off, so that it stays readable (the API still lists them). A well is shown as long as a part is built. The first rebuildable well of the game is ``Land_WaterWell_Brick``, the houses
are the ``Land_House_*`` types. This needs dzo-admin 0.6.0; an older mod shows nothing on these layers.

The marker also carries the class of the building in the prop ``type``, for example ``Land_House_1W01``. dzo uses
it as the name of the house where the house lies in no territory. This needs dzo-admin 0.9.0.

Tunnel entrances
~~~~~~~~~~~~~~~~

The tunnel entrances of the irrigation tunnels (Nasdara) are holes a rope ladder can be built on. The **Tunnel entrances**
layer marks every one of them for every role with a small dot without an outline. The dot is
blue, and green with ``ladder: usable`` once a ladder is built on
it (``ladder: none`` otherwise). Needs dzo-admin 0.6.0.

Sandstorms
----------

While a sandstorm is active (DayZ 1.30, on maps that have them), the **Sandstorm** layer shows where it is.
It shows a thin sand-coloured wash under everything else, and one marker at its centre. The wash has two strengths: a light one where
the storm is felt at all and a darker one where it is strong. It is sampled from the game on a grid of about 320 m, so its
edge is approximate and blocky. The wash takes no clicks or hovers, so it never gets in the way of players and vehicles.
The centre marker has an arrow that points the way the storm moves. Hovering over it shows ``heading`` (a compass direction
with the degrees), ``speed`` (km/h), ``strength`` (percent) and ``reaches its end in 25m``. That is the time
until the storm arrives at the end of its path at its current speed (``arrived`` once it has). The layer is visible to every role and is empty
when there is no storm. It needs dzo-admin 0.6.0; maps without sandstorms never show it.

Markers from other mods
-----------------------

Other mods can put their content on the admin map (UFO crashes, AI convoys,
camp fires, trader zones, …) without depending on dzo-admin. They keep working
when dzo-admin is not installed. There are three ways, from easiest to most
flexible.

1. Watch rules (no code)
~~~~~~~~~~~~~~~~~~~~~~~~

Configure per instance which object classes appear on the map:

.. code-block:: yaml

   admin_map:
     watch:
       # all keys: layer and classes are required
       - {layer: campfire,  classes: ["FireplaceBase"], icon: fire, color: "#e67e22", max: 200,
          label: "Campfire", visibility: viewer, cluster: 0}
       - {layer: ufo_crash, classes: ["UFO_Crash_Site*"], icon: rocket, color: "#8e44ad", label: "UFO"}
       - {layer: ai_convoy, classes: ["eAIBase"], icon: android, color: red, cluster: 50}

``icon`` and ``color`` give the markers of the layer their look, see :ref:`map-icons`.
``visibility`` (``viewer``, ``moderator``, ``operator`` or ``admin``) is the lowest role that sees the
markers of the layer; without it they are admin-only. The shipped event rules use ``viewer``, except the three
airdrop layers, which use ``operator``: a rule of your own for such a layer replaces that visibility.
Watch rules can also be set once for all instances, under ``defaults:`` in ``site.yaml``
(``defaults: admin_map: watch: [...]``). dzo merges them with the rules of an instance
**by layer name, and the instance wins**. A rule of the instance replaces the default rule
of the same layer as a whole. Its ``classes``, ``icon``, ``color`` and the rest are not
mixed with the default's. Default rules for other layers stay, and the instance's own
layers come after them. There is
no way to remove a default rule for one instance. If you have to, give the layer an
instance rule that matches nothing you care about (for example ``classes: ["NoSuchClass"]``).
``dzo instance show <name>`` prints the merged list.

Rules apply to items (including fireplaces) and cars; buildings, animals and
players cannot be watched this way yet. Subclasses match too, and one ``*`` in a class name stands for any text (``Wreck_*``, ``*_DE``, ``StaticObj_Wreck_*_DE``).
``max`` limits the markers of a layer. ``cluster`` is a hint for the map
display. dzo does not support ``only_if`` yet. It rejects ``only_if``, so that it
is never silently ignored.

2. Script API
~~~~~~~~~~~~~

A mod calls the API only when dzo-admin is present:

.. code-block:: c

   DZOAdmin_Map.Upsert("ufo_crash", m_CrashId, GetPosition(), "rocket", "UFO crash", props, 3600);
   DZOAdmin_Map.Track("ai_convoy", convoyLeader, "truck", "Convoy " + m_Name);  // follows the entity
   DZOAdmin_Map.Remove("ufo_crash", m_CrashId);

Functions: ``Upsert``, ``Circle``, ``Path``, ``Track``, ``Untrack``, ``Remove``,
``ClearLayer`` and ``DefineLayer``. dzo-admin defines ``DZO_ADMIN`` for scripts,
so the ``#ifdef`` above compiles only when it is installed. Do not list it in
your mod's ``requiredAddons``. The dzo-admin repository has a small example mod
(``examples/marker-demo``) that shows how to call the API without a hard
dependency.

3. File drop
~~~~~~~~~~~~

Write ``$profile:dzo/admin/markers/<layer>.json``, either a JSON list of
markers or ``{"markers": [...]}``. The layer name defaults to the file name,
and dzo re-reads the files every few seconds. This works for any mod or
external tool, and also when the mod cannot use ``#ifdef``.

dzo reads only regular files of at most 1 MiB. It skips symbolic links, FIFOs and larger files.

Marker fields
~~~~~~~~~~~~~

.. list-table::
   :header-rows: 1

   * - Field
     - Meaning
   * - ``layer``
     - category; each layer is a toggle on the map
   * - ``id``
     - unique within the layer
   * - ``shape``
     - ``point`` (default), ``circle``, ``polygon`` or ``polyline``
   * - ``position`` / ``points``
     - world coordinates (x, z)
   * - ``entity``
     - follow an object; the marker moves with it and disappears with it
   * - ``icon``, ``color``, ``label``
     - presentation: an icon name (:ref:`map-icons`) and a colour; a marker that sets neither gets those of its layer
   * - ``props``
     - key/value pairs shown in the tooltip
   * - ``ttl``
     - lifetime in seconds
   * - ``visibility``
     - lowest role that sees the marker (``admin`` by default)

.. _map-icons:

Icons and colours
~~~~~~~~~~~~~~~~~

A point marker is drawn as a round badge with an icon in it, in the marker's colour.
The icons are those of `Fork Awesome <https://forkaweso.me/Fork-Awesome/icons/>`_ (a
community fork of Font Awesome 4.7, SIL OFL). dzo compiles that font with
the rest of the web interface. ``icon`` is the icon's name without the ``fa-``
prefix: for example ``fire``, ``car``, ``truck``, ``plane``, ``ambulance``, ``bus``,
``tree``, ``bomb``, ``crosshairs``. There are more: ``user-secret``, ``rocket``,
``android``, ``flag``, ``home``, ``medkit``, ``key``, ``gift``, ``trophy``, ``wrench``,
``star``, ``bolt``, ``eye`` and about nine hundred more. Plus ``helicopter``:
Fork Awesome has none; dzo ships the Font Awesome Free one, CC BY 4.0.
Browse the gallery on the Fork Awesome site, or list
the names of the ``fork-awesome.css`` of a dzo source tree or of a ``web.assets``
directory:

.. code-block:: sh

   grep -o '^\.fa-[a-z0-9-]*' internal/web/vendor/fork-awesome/css/fork-awesome.css | sed 's/^\.fa-//' | sort -u

``color`` is a CSS colour: ``#rgb``, ``#rrggbb`` (``#rrggbbaa`` with transparency), or a name
such as ``red`` or ``orange``. Circles, polygons and lines use it for their outline.

Where the look comes from, first match wins:

1. the marker itself (``icon`` and ``color`` in the API, the file drop or the script API);
2. the ``icon`` and ``color`` of the ``admin_map.watch`` rule for its layer in ``instance.yaml``;
3. the layer the mod defined with ``DZOAdmin_Map.DefineLayer(name, icon, color)``.

A marker with no icon, or with a name the font does not have, is a plain dot, and with no
colour the default purple. ``dzo site validate`` warns about an icon name of a watch rule that
the font dzo serves does not know. The font is the built-in one, or the ``fork-awesome.css``
of a ``web.assets`` directory. ``dzo site validate`` rejects a malformed name or colour.
Lines, circles and
polygons have no icon. Icons shipped inside mod PBOs are not supported.
