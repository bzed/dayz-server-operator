// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Test aid for scripts/test-client.sh, never for production. Every 3 s it logs what each connected
// player has, as one line
//   DZO-PROBE player <name> items=<count> chemlight=<count> hands=<type> kit=<Type:Part+Part; of the items that carry attachments> transport=<0|1> crew=<vehicle>/<seat0>
// followed by hp=<health> blood=<blood> gear=<health of the worst item in percent> energy=<energy> water=<water>
// bleed=<bleeding sources> sick=<0|1> heat=<0|1> arrows=<stuck bolts> bolt=<0|1|2|3, 1 stuck, 2 on the ground next to the player, 3 loose elsewhere>
// alive=<0|1>; every number is non-negative, a file
// $profile:dzo_probe/hurt injures the first player (health, blood, every item they carry, it empties food and
// water, it starts one bleeding source, an influenza and a heatstroke), a file $profile:dzo_probe/bolt sticks a
// hunting bolt into the first player without a bleeding source, a file $profile:dzo_probe/board puts the first
// player into the driver seat of a new Offroad_02,
// so dzo-admin's vehicle crew can be checked, a file $profile:dzo_probe/boardat does the same in the radius of
// the base the "destroyflag" trigger makes, and a file $profile:dzo_probe/base builds a flag kit with the
// first player as its builder, so the bases list names them. The player is the only thing the probe touches.
// Without a player, a codelock with a battery ("codelock", for the charge of a flag) and a plain flag with a
// crate and an uncrewed car inside its radius ("destroyflag", for the destroy) go up, and a file
// $profile:dzo_probe/battery makes a car at 7700 7700 whose battery is at 20 % and half of its health
// ("DZO-PROBE battery made ..."); a file $profile:dzo_probe/charge reports that battery again, after dzo
// repaired the car ("DZO-PROBE battery after ... charge=1.00").
// With DayZ Expansion's missions module (EXPANSIONMODMISSIONS) a file $profile:dzo_probe/expairdrop starts a real
// airdrop of Expansion ("DZO-PROBE airdrop expansion at <x> <z> ...", the place that its plane has), at a speed that
// spares the ten minutes of a flight. The airdrop of Deer Isle has its own probe,
// testmods/dzo-deerisle-probe.
// For the vehicle placement checks, the "vehicles" line carries top= (the highest surface at x/z, so that y - top is
// the height of a vehicle's origin above it, on a slope as well as on flat ground) and fallen=/kickstand= of a
// Motorbike. A file $profile:dzo_probe/sink_vehicle holding "<type> <x> <z>" sinks the vehicle of that type nearest
// to x/z 3 m below the ground and switches its physics off, the way a vehicle that fell through the world lies
// there, and a file $profile:dzo_probe/topple_vehicle does the same to a motorbike (Motorbike.FallOver). Both print
// a DZO-PROBE line of their own.
modded class MissionServer
{
	// How many component indices of an object the part lookup below reads. A component index is not
	// listed anywhere; an index the object does not have gives no names, so the walk just ends there.
	protected static const int MAX_COMPONENTS = 128;

	protected ref array<Object> m_BareCars;
	protected EntityAI m_Tunnel;
	// The rebuilt house of the last "rebuild" trigger: the repair trigger repairs one of its parts. A map
	// building does not move, and only a house carries the id dzo-admin's "Rebuilt houses" marker has.
	protected EntityAI m_Rebuilt;
	// The house and the bunker of the "destroyhouse" trigger, for the check after the destroy.
	protected EntityAI m_DestroyHouse;
	protected EntityAI m_DestroyBunker;
	// The bolt of the last "bolt" trigger: the player line reports whether it is still stuck (it has a parent)
	// or lies on the ground.
	protected EntityAI m_Bolt;
	// The car of the "battery" trigger: its battery starts at 20 % and half of its health, and the "charge"
	// trigger reports it after dzo repaired the car. A damaged battery stores less, so a charge before the
	// repair would stay below full.
	protected EntityAI m_BatteryCar;
#ifdef EXPANSIONMODMISSIONS
	// The plane of the "expairdrop" trigger: its drop position is the marker of dzo's "Airdrop targets" layer.
	protected ExpansionAirdropPlaneBase m_AirdropPlane;
#endif

	override void OnInit()
	{
		super.OnInit();
		MakeDirectory("$profile:dzo_probe");
		GetGame().GetCallQueue(CALL_CATEGORY_SYSTEM).CallLater(DZOProbeTick, 3000, true);
	}

	void DZOProbeTick()
	{
		// These two need no player: the server-only run of test-client.sh (--no-client) uses them.
		if (FileExist("$profile:dzo_probe/event"))
		{
			DeleteFile("$profile:dzo_probe/event");
			DZOProbeEvent();
		}
		if (FileExist("$profile:dzo_probe/feed"))
		{
			DeleteFile("$profile:dzo_probe/feed");
			DZOProbeFeed.Run();
		}
		if (FileExist("$profile:dzo_probe/gas"))
		{
			DeleteFile("$profile:dzo_probe/gas");
			// What a thrown M18 smoke grenade ends up with: the dynamic area.
			Object gas = GetGame().CreateObjectEx("ContaminatedArea_Dynamic", Vector(7300, GetGame().SurfaceY(7300, 7300), 7300), ECE_PLACE_ON_SURFACE);
			Print("DZO-PROBE gas: " + gas);
		}
		if (FileExist("$profile:dzo_probe/flag"))
		{
			DeleteFile("$profile:dzo_probe/flag");
			// A territory flag with half of its refresher time left (20 days).
			TerritoryFlag flag = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", Vector(7600, GetGame().SurfaceY(7600, 7600), 7600), ECE_PLACE_ON_SURFACE));
			if (flag)
				flag.SetRefreshTimer01(0.5);
			Print("DZO-PROBE flag: " + flag);
		}
		if (FileExist("$profile:dzo_probe/codelock"))
		{
			DeleteFile("$profile:dzo_probe/codelock");
			DZOProbeCodelock();
		}
		if (FileExist("$profile:dzo_probe/destroyflag"))
		{
			DeleteFile("$profile:dzo_probe/destroyflag");
			DZOProbeDestroyBase();
		}
		if (FileExist("$profile:dzo_probe/destroyhouse"))
		{
			DeleteFile("$profile:dzo_probe/destroyhouse");
			DZOProbeDestroyHouse();
		}
		if (FileExist("$profile:dzo_probe/destroyhousecheck"))
		{
			DeleteFile("$profile:dzo_probe/destroyhousecheck");
			DZOProbeDestroyHouseCheck();
		}
#ifdef EXPANSIONMODBASEBUILDING
		if (FileExist("$profile:dzo_probe/territory"))
		{
			DeleteFile("$profile:dzo_probe/territory");
			// An Expansion territory without a player: what the territory module does on a client's request.
			TerritoryFlag tflag = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", Vector(7700, GetGame().SurfaceY(7700, 7700), 7700), ECE_PLACE_ON_SURFACE));
			ExpansionTerritoryModule tmod;
			CF_Modules<ExpansionTerritoryModule>.Get(tmod);
			if (tflag && tmod)
				tmod.DZOProbeCreate("Probe Camp", tflag);
			Print("DZO-PROBE territory: " + tflag + " " + tmod);
		}
#endif
#ifdef EXPANSIONMODGROUPS
		if (FileExist("$profile:dzo_probe/groups"))
		{
			DeleteFile("$profile:dzo_probe/groups");
			// Two Expansion groups without an online owner, each owned by a fake BI GUID.
			ExpansionPartyModule pmod;
			CF_Modules<ExpansionPartyModule>.Get(pmod);
			if (pmod)
			{
				int wolves = pmod.DZOProbeCreateParty("Probe Wolves", "WOLF", "WolvesOwnerWolvesOwnerWolvesOwnerWolvesOwne=", "wolf");
				int bears = pmod.DZOProbeCreateParty("Probe Bears", "BEAR", "BearsOwnerBearsOwnerBearsOwnerBearsOwnerBea=", "bear");
				Print("DZO-PROBE groups: " + wolves + " " + bears);
			}
		}
#endif
		if (FileExist("$profile:dzo_probe/rebuild"))
		{
			DeleteFile("$profile:dzo_probe/rebuild");
			DZOProbeRebuild(false);
		}
		if (FileExist("$profile:dzo_probe/rebuildwell"))
		{
			DeleteFile("$profile:dzo_probe/rebuildwell");
			DZOProbeRebuild(true);
		}
		if (FileExist("$profile:dzo_probe/rebuildrepair"))
		{
			DeleteFile("$profile:dzo_probe/rebuildrepair");
			DZOProbeRebuildRepair();
		}
		if (FileExist("$profile:dzo_probe/tunnel"))
		{
			DeleteFile("$profile:dzo_probe/tunnel");
			// A tunnel entrance without its rope ladder.
			m_Tunnel = EntityAI.Cast(GetGame().CreateObjectEx("Land_IrrigationTunnel_Entrance_01", Vector(8000, GetGame().SurfaceY(8000, 8000), 8000), ECE_PLACE_ON_SURFACE));
			Print("DZO-PROBE tunnel: " + m_Tunnel);
		}
		if (FileExist("$profile:dzo_probe/tunnelladder"))
		{
			DeleteFile("$profile:dzo_probe/tunnelladder");
			ConstructionBase tcon;
			if (m_Tunnel && Class.CastTo(tcon, m_Tunnel.GetConstructionBasic()))
				tcon.BuildPartServerEx(null, "ladder_rebuild", -1);
			Print("DZO-PROBE tunnel ladder built");
		}
		if (FileExist("$profile:dzo_probe/storm"))
		{
			DeleteFile("$profile:dzo_probe/storm");
			// A sandstorm for 30 s of fade-in, as the console's weather tab starts one.
			Print("DZO-PROBE storm: start " + GetGame().GetWeather().GetSandstorm().Start(30, false) + " active " + GetGame().GetWeather().GetSandstorm().IsActive());
		}
		if (FileExist("$profile:dzo_probe/stormstop"))
		{
			DeleteFile("$profile:dzo_probe/stormstop");
			GetGame().GetWeather().GetSandstorm().Stop(5, false);
			Print("DZO-PROBE storm: stop");
		}
		if (FileExist("$profile:dzo_probe/bike"))
		{
			DeleteFile("$profile:dzo_probe/bike");
			DZOProbeBike();
		}
		if (FileExist("$profile:dzo_probe/bare"))
		{
			DeleteFile("$profile:dzo_probe/bare");
			DZOProbeBareCars();
		}
		if (FileExist("$profile:dzo_probe/parts"))
		{
			DeleteFile("$profile:dzo_probe/parts");
			DZOProbeParts(Vector(7400, 0, 7400), "bare");
			DZOProbeParts(Vector(7600, 0, 7600), "spawned");
		}
		if (FileExist("$profile:dzo_probe/battery"))
		{
			DeleteFile("$profile:dzo_probe/battery");
			DZOProbeBatteryMake();
		}
		if (FileExist("$profile:dzo_probe/charge"))
		{
			DeleteFile("$profile:dzo_probe/charge");
			DZOProbeBatteryCharge();
		}
#ifdef EXPANSIONMODMISSIONS
		// A real airdrop of DayZ Expansion: its plane, the place it drops at, and the container.
		if (FileExist("$profile:dzo_probe/expairdrop"))
		{
			DeleteFile("$profile:dzo_probe/expairdrop");
			DZOProbeExpansionAirdrop();
		}
#endif
		if (FileExist("$profile:dzo_probe/ground"))
		{
			DeleteFile("$profile:dzo_probe/ground");
			DZOProbeGround();
		}
		if (FileExist("$profile:dzo_probe/vehicles"))
		{
			DeleteFile("$profile:dzo_probe/vehicles");
			DZOProbeVehicles();
		}
		if (FileExist("$profile:dzo_probe/road"))
		{
			// DZO-PROBE road <x> <z> surface=<m> road=<m>: a flat piece of road west of Chernogorsk for the truck check: the
			// first point (x step 4, z step 4) whose road surface is 0.1 to 1 m above the ground, and the same within 0.05 m
			// 5 m to each side of it. Nothing is printed when there is none.
			DeleteFile("$profile:dzo_probe/road");
			DZOProbeRoad();
		}
		if (FileExist("$profile:dzo_probe/flat"))
		{
			DeleteFile("$profile:dzo_probe/flat");
			DZOProbeFlat();
		}
		if (FileExist("$profile:dzo_probe/slope"))
		{
			DeleteFile("$profile:dzo_probe/slope");
			DZOProbeSlope();
		}
		// These two carry a request in the file ("<type> <x> <z>"), so it is read before the file goes.
		if (FileExist("$profile:dzo_probe/sink_vehicle"))
		{
			string sink = DZOProbeRequestLine("$profile:dzo_probe/sink_vehicle");
			DeleteFile("$profile:dzo_probe/sink_vehicle");
			DZOProbeSinkVehicle(sink);
		}
		if (FileExist("$profile:dzo_probe/topple_vehicle"))
		{
			string topple = DZOProbeRequestLine("$profile:dzo_probe/topple_vehicle");
			DeleteFile("$profile:dzo_probe/topple_vehicle");
			DZOProbeToppleVehicle(topple);
		}
		if (FileExist("$profile:dzo_probe/items"))
		{
			DeleteFile("$profile:dzo_probe/items");
			DZOProbeItems();
		}
		array<Man> men = new array<Man>;
		GetGame().GetPlayers(men);
		foreach (Man m : men)
		{
			PlayerBase p = PlayerBase.Cast(m);
			if (!p)
				continue;
			if (FileExist("$profile:dzo_probe/board"))
			{
				DeleteFile("$profile:dzo_probe/board");
				DZOProbeBoard(p);
			}
			if (FileExist("$profile:dzo_probe/boardat"))
			{
				DeleteFile("$profile:dzo_probe/boardat");
				DZOProbeBoardAt(p);
			}
			if (FileExist("$profile:dzo_probe/base"))
			{
				DeleteFile("$profile:dzo_probe/base");
				DZOProbeBase(p);
			}
			array<EntityAI> items = new array<EntityAI>;
			p.GetInventory().EnumerateInventory(InventoryTraversalType.PREORDER, items);
			if (FileExist("$profile:dzo_probe/hurt"))
			{
				DeleteFile("$profile:dzo_probe/hurt");
				p.SetHealth("", "Health", 40);
				p.SetHealth("", "Blood", 3000);
				foreach (EntityAI hurt : items)
				{
					if (hurt.GetMaxHealth("", "") > 0)
						hurt.SetHealth("", "", hurt.GetMaxHealth("", "") * 0.1);
				}
				// Starving and parched, so a heal has to fill food and water again.
				if (p.GetStatEnergy())
					p.GetStatEnergy().Set(0);
				if (p.GetStatWater())
					p.GetStatWater().Set(0);
				// A wound that bleeds, so a heal has to stop the bleeding again. "LeftArm" is one of the zones
				// BleedingSourcesManagerBase registers.
				BleedingSourcesManagerServer bleeding = p.GetBleedingManagerServer();
				if (bleeding)
					bleeding.AttemptAddBleedingSourceBySelection("LeftArm");
				// An influenza above its activation threshold (InfluenzaMdfr.AGENT_THRESHOLD_ACTIVATE is 600 of
				// a maximum 1200), so a heal has to remove the agents.
				p.InsertAgent(eAgents.INFLUENZA, 700);
				// A thermal bias of 0.5: heatstroke stage 1 and 2 (the stages activate above 0, 0.4, 0.6 and
				// 0.85, and stage 4 makes the player unconscious).
				ThermalBiasHandler bias = p.GetThermalBiasHandler();
				if (bias)
					bias.Set(0.5);
			}
			// A bolt stuck in the player, for the heal. It brings no bleeding source of its own: vanilla drops
			// the bolts only when the last bleeding source goes, so this one stays stuck until the heal drops
			// it.
			if (FileExist("$profile:dzo_probe/bolt"))
			{
				DeleteFile("$profile:dzo_probe/bolt");
				DZOProbeBolt(p);
			}
			int worst = 100;
			foreach (EntityAI gear : items)
			{
				if (gear.GetMaxHealth("", "") > 0 && !gear.IsInherited(Man))
					worst = Math.Min(worst, Math.Round(gear.GetHealth01("", "") * 100));
			}
			int alive = 0;
			if (p.IsAlive())
				alive = 1;
			// Food and water, for the heal check: the maximum of both is 5000.
			float energy = 0;
			if (p.GetStatEnergy())
				energy = p.GetStatEnergy().Get();
			float water = 0;
			if (p.GetStatWater())
				water = p.GetStatWater().Get();
			// What a heal has to clear, all of it as a non-negative number: the bleeding sources, any agent in
			// the pool (every disease except heatstroke activates from one), a heatstroke stage 1 to 4, and the
			// bolts of the arrow manager.
			int bleed = p.GetBleedingSourceCount();
			int sick = 0;
			if (p.GetAgents() != 0)
				sick = 1;
			int heat = 0;
			ModifiersManager modifiers = p.GetModifiersManager();
			if (modifiers && (modifiers.IsModifierActive(eModifiers.MDF_HEAT_STROKE1) || modifiers.IsModifierActive(eModifiers.MDF_HEAT_STROKE2) || modifiers.IsModifierActive(eModifiers.MDF_HEAT_STROKE3) || modifiers.IsModifierActive(eModifiers.MDF_HEAT_STROKE4)))
				heat = 1;
			int arrows = 0;
			ArrowManagerBase arrowManager = p.GetArrowManager();
			if (arrowManager)
				arrows = arrowManager.GetArrowsCount();
			// The probe's own bolt: 0 without one, 1 while it is stuck in the player, 2 once it lies on the
			// ground next to the player (within 5 m), 3 when it is loose but somewhere else.
			int bolt = 0;
			if (m_Bolt)
			{
				if (m_Bolt.GetParent())
					bolt = 1;
				else if (vector.Distance(m_Bolt.GetPosition(), p.GetPosition()) < 5)
					bolt = 2;
				else
					bolt = 3;
			}
			int light = 0;
			foreach (EntityAI e : items)
			{
				if (e.GetType() == "Chemlight_Red")
					light++;
			}
			string hands = "none";
			EntityAI inHands = p.GetHumanInventory().GetEntityInHands();
			if (inHands)
				hands = inHands.GetType();
			// "Type:Part+Part;" for every item that carries attachments (the player's clothes are skipped by the grep).
			string kit = "";
			foreach (EntityAI k : items)
			{
				if (k.GetInventory().AttachmentCount() == 0 || k.IsClothing())
					continue;
				kit = kit + k.GetType() + ":";
				for (int a = 0; a < k.GetInventory().AttachmentCount(); a++)
					kit = kit + k.GetInventory().GetAttachmentFromIndex(a).GetType() + "+";
				kit = kit + ";";
			}
			string crew = "";
			Transport t = Transport.Cast(p.GetParent());
			if (t)
			{
				string driver = "none";
				Human h = t.CrewMember(0);
				if (h)
					driver = h.GetIdentity().GetName();
				crew = t.GetType() + "/" + driver;
			}
			Print("DZO-PROBE player " + p.GetIdentity().GetName() + " items=" + items.Count() + " chemlight=" + light + " hands=" + hands + " kit=" + kit + " transport=" + p.IsInTransport() + " crew=" + crew + " hp=" + Math.Round(p.GetHealth("", "Health")) + " blood=" + Math.Round(p.GetHealth("", "Blood")) + " gear=" + worst + " energy=" + Math.Round(energy) + " water=" + Math.Round(water) + " bleed=" + bleed + " sick=" + sick + " heat=" + heat + " arrows=" + arrows + " bolt=" + bolt + " alive=" + alive);
		}
	}

	// A Central Economy event object as the CE places it: a police car wreck, a plain engine object that has
	// no script class. The test's watch rule selects its class.
	void DZOProbeEvent()
	{
		Object o = GetGame().CreateObjectEx("Land_Wreck_sed01_aban1_police", Vector(7500, GetGame().SurfaceY(7500, 7500), 7500), ECE_PLACE_ON_SURFACE);
		Print("DZO-PROBE event: " + o + " at " + o.GetPosition());
	}

	// The first rebuildable type of the game (a cfgVehicles type with a Construction class that is not base
	// building), a well or not.
	string DZOProbeRebuildableType(bool well)
	{
		string basePath = "cfgVehicles";
		string typeName;
		string found = "";
		int count = GetGame().ConfigGetChildrenCount(basePath);
		for (int q = 0; q < count; q++)
		{
			GetGame().ConfigGetChildName(basePath, q, typeName);
			if (!GetGame().ConfigIsExisting("cfgVehicles " + typeName + " Construction") || GetGame().IsKindOf(typeName, "BaseBuildingBase"))
				continue;
			typename tn = typeName.ToType();
			bool isWell = tn && tn.IsInherited(Well);
			Print("DZO-PROBE rebuildable type " + typeName + " well=" + isWell.ToString());
			// a house is preferred to the other buildings (a ladder, a tunnel), they have more parts
			if (isWell == well && (found == "" || (typeName.IndexOf("Land_House") == 0 && found.IndexOf("Land_House") != 0)))
				found = typeName;
		}
		return found;
	}

	// A rebuildable building with two of its parts built, for dzo-admin's rebuilt layers.
	void DZOProbeRebuild(bool well)
	{
		string type = DZOProbeRebuildableType(well);
		Print("DZO-PROBE rebuild: type " + type);
		if (type == "")
			return;
		vector pos = Vector(7900, 0, 7900);
		pos[1] = GetGame().SurfaceY(pos[0], pos[2]);
		EntityAI b = EntityAI.Cast(GetGame().CreateObjectEx(type, pos, ECE_PLACE_ON_SURFACE));
		ConstructionBase con;
		if (!b || !Class.CastTo(con, b.GetConstructionBasic()))
		{
			Print("DZO-PROBE rebuild: no construction on " + b);
			return;
		}
		int built = 0;
		map<string, ref ConstructionPart> parts = con.GetConstructionParts();
		foreach (string name, ConstructionPart part : parts)
		{
			if (part.IsUtilityPart() || con.HasConflictPart(name))
				continue;
			con.BuildPartServerEx(null, name, -1);
			built++;
			if (built >= 2)
				break;
		}
		Print("DZO-PROBE rebuild: " + b + " built " + built);
		// The repair trigger works on the house: a well has its own layer and id, and the check looks for the
		// house's marker.
		if (!well)
			m_Rebuilt = b;
		foreach (string pname, ConstructionPart p : parts)
		{
			string zone;
			DamageSystem.GetDamageZoneFromComponentName(b, p.GetPartName(), zone);
			Print("DZO-PROBE rebuild part " + pname + "/" + p.GetPartName() + " built=" + p.IsBuilt().ToString() + " decay=" + p.CanPartDecay().ToString() + " rate=" + p.GetPartDecayRate().ToString() + " floor=" + p.GetPartDecayThreshold().ToString() + " zone=" + zone + " hp=" + b.GetHealth(zone, "Health").ToString() + "/" + b.GetMaxHealth(zone, "Health").ToString());
		}
	}

	// The component index of a built part, the way the repair action's target carries it: vanilla
	// ActionRepairPart and dzo-admin's hook take the first component name of the index that is a
	// constructed part of the target, so this does the same and keeps the index only for that part.
	// There is no lookup from a part name to an index, so the indices are read one after the other.
	int ComponentOf(EntityAI ent, ConstructionBase con, string part)
	{
		array<string> names = new array<string>();
		for (int i = 0; i < MAX_COMPONENTS; i++)
		{
			names.Clear();
			if (ent.GetActionComponentNameList(i, names) < 0)
				continue;
			foreach (string name : names)
			{
				if (!con.IsPartConstructed(name))
					continue;
				if (name == part)
					return i;
				break; // the index names another part: the action would report that one
			}
		}
		return -1;
	}

	// What the indices of an object hold, for the script log when no index names the part.
	string Components(EntityAI ent)
	{
		string line = "";
		array<string> names = new array<string>();
		for (int i = 0; i < 8; i++)
		{
			names.Clear();
			ent.GetActionComponentNameList(i, names);
			line = line + i.ToString() + "=" + names.Count().ToString() + ":";
			foreach (string name : names)
				line = line + name + ",";
			line = line + " ";
		}
		return line;
	}

	// A part of the rebuilt house repaired through the action itself, so that dzo-admin's modded
	// ActionRepairPart.OnFinishProgressServer runs and reports it. A house part has a damage zone, so vanilla
	// offers the repair to a player who stands at the house with a tool and the materials it takes; the
	// character here does the same without a keyboard. The part is damaged first, or the repair would change
	// nothing.
	void DZOProbeRebuildRepair()
	{
		BuildingBase b = BuildingBase.Cast(m_Rebuilt);
		ConstructionBase con;
		if (!b || !Class.CastTo(con, b.GetConstructionBasic()))
		{
			Print("DZO-PROBE rebuildrepair: no rebuilt house, touch $profile:dzo_probe/rebuild first");
			return;
		}
		// A part that is built and has a damage zone: the repair reads the zone of the part, and a part that
		// is not built cannot be repaired.
		map<string, ref ConstructionPart> parts = con.GetConstructionParts();
		string name = "";
		ConstructionPart part;
		string zone = "";
		foreach (string pname, ConstructionPart p : parts)
		{
			string z;
			if (!p || p.IsUtilityPart() || !p.IsBuilt())
				continue;
			if (!DamageSystem.GetDamageZoneFromComponentName(b, p.GetPartName(), z) || z == "")
				continue;
			name = pname;
			part = p;
			zone = z;
			break;
		}
		if (!part)
		{
			Print("DZO-PROBE rebuildrepair: no built part with a damage zone");
			return;
		}
		// A hammer is the tool a player repairs a part with, and a character without an identity spawns with
		// nothing, so it comes into the hands.
		vector at = b.GetPosition() + "4 0 0";
		at[1] = GetGame().SurfaceY(at[0], at[2]);
		PlayerBase player = PlayerBase.Cast(GetGame().CreatePlayer(null, "SurvivorM_Mirek", at, 0, "NONE"));
		if (!player)
		{
			Print("DZO-PROBE rebuildrepair: no character");
			return;
		}
		ItemBase hammer = ItemBase.Cast(player.GetHumanInventory().CreateInHands("Hammer"));
		if (!hammer)
		{
			Print("DZO-PROBE rebuildrepair: no hammer in the hands");
			return;
		}
		// A player brings the materials a repair consumes (15% of what the part is built from, at least one)
		// and puts them in while building; they sit in the building, not in the player, so they go in here.
		string mats = "";
		array<ref ConstructionMaterialData> needed = part.GetMaterialsData();
		if (needed)
		{
			foreach (ConstructionMaterialData d : needed)
			{
				if (d.m_MaterialQuantity == 0.0)
					continue; // the part ignores the quantity: nothing to bring
				if (d.m_SkipOnRepair)
				{
					mats = mats + d.m_MaterialType + "=skipped ";
					continue;
				}
				float need = Math.Max(Math.Floor(d.m_MaterialQuantity * ConstructionBase.REPAIR_MATERIAL_PERCENTAGE), 1);
				ItemBase have = ItemBase.Cast(b.FindAttachmentBySlotName(d.m_MaterialSlotName));
				if (!have)
					have = ItemBase.Cast(b.GetInventory().CreateAttachmentEx(d.m_MaterialType, d.m_MaterialSlotID));
				if (have && have.HasQuantity() && have.GetQuantity() < need)
					have.SetQuantity(need);
				mats = mats + d.m_MaterialType + "=" + have + " ";
			}
		}
		// Badly damaged: one repair raises the zone by one health level, and it is away from the boundaries
		// the health levels are read at.
		b.SetHealthLevel(GameConstants.STATE_BADLY_DAMAGED, zone);
		int comp = ComponentOf(b, con, part.GetPartName());
		// Vanilla's own condition for the action (ActionRepairPart.RepairCondition -> ConstructionBase.
		// CanRepairPart): the zone is damaged, the part can be repaired and the materials are there. The end of
		// CanRepairPart hands the target part to the player's construction action data, which the game fills for
		// a client and not for a character of a dedicated server (1.30 reads it there without a check, at line
		// 963, and raises a null pointer): such a player is checked without the facing checks and the materials
		// after them.
		bool can;
		if (player.GetConstructionActionData())
			can = con.CanRepairPart(part.GetPartName(), hammer, player, false);
		else
			can = con.CanRepairPart(part.GetPartName(), hammer, null, false) && con.HasMaterials(part.GetPartName(), true);
		float before = b.GetHealth(zone, "Health");
		if (comp < 0)
		{
			Print("DZO-PROBE rebuildrepair: " + name + " zone " + zone + " can=" + can.ToString() + " has no component index, indices " + Components(b));
			return;
		}
		ActionRepairPart repair = new ActionRepairPart();
		ActionData data = repair.CreateActionData();
		data.m_Player = player;
		data.m_MainItem = hammer;
		data.m_Target = new ActionTarget(b, null, comp, vector.Zero, 0.0);
		repair.OnFinishProgressServer(data);
		Print("DZO-PROBE rebuildrepair: " + name + " zone " + zone + " can=" + can.ToString() + " hp " + before.ToString() + " -> " + b.GetHealth(zone, "Health").ToString() + "/" + b.GetMaxHealth(zone, "Health").ToString());
		if (!can)
			Print("DZO-PROBE rebuildrepair: " + name + " is not offered to the player: materials '" + mats + "' level " + b.GetHealthLevel(zone) + " component " + comp);
	}

	// 1.30: a parked motorbike, for dzo-admin's vehicle list.
	void DZOProbeBike()
	{
		Object bike = GetGame().CreateObjectEx("Motorbike_01_Blue", "7520 0 7500", ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS);
		Print("DZO-PROBE bike: " + bike);
	}

	// Cars without parts, as the economy leaves them, for dzo-admin's "add missing parts".
	void DZOProbeBareCars()
	{
		TStringArray types = {"Offroad_02", "Hatchback_02", "CivilianSedan", "OffroadHatchback"};
		for (int i = 0; i < types.Count(); i++)
		{
			vector pos = Vector(7400 + i * 8, 0, 7400);
			pos[1] = GetGame().SurfaceY(pos[0], pos[2]);
			Object car = GetGame().CreateObjectEx(types.Get(i), pos, ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS);
			Print("DZO-PROBE bare: " + types.Get(i) + " " + car);
			// types.xml gives most of them 3 seconds: the economy would delete them while the test waits, no player is near
			EntityAI.Cast(car).SetLifetimeMax(3600);
			EntityAI.Cast(car).SetLifetime(3600);
			// the position query below does not always find every one of them
			if (!m_BareCars)
				m_BareCars = new array<Object>;
			m_BareCars.Insert(car);
		}
	}

	// DZO-PROBE parts <tag> <type> <Part+Part+...>: the attachments of every car around pos.
	void DZOProbeParts(vector pos, string tag)
	{
		array<Object> objs = new array<Object>;
		array<CargoBase> proxies = new array<CargoBase>;
		pos[1] = GetGame().SurfaceY(pos[0], pos[2]);
		GetGame().GetObjectsAtPosition(pos, 40, objs, proxies);
		if (tag == "bare" && m_BareCars)
		{
			foreach (Object b : m_BareCars)
			{
				if (b && objs.Find(b) < 0)
					objs.Insert(b);
			}
		}
		foreach (Object o : objs)
		{
			CarScript car = CarScript.Cast(o);
			if (!car)
				continue;
			string parts = "";
			for (int a = 0; a < car.GetInventory().AttachmentCount(); a++)
				parts = parts + car.GetInventory().GetAttachmentFromIndex(a).GetType() + "+";
			Print("DZO-PROBE parts " + tag + " " + car.GetType() + " " + parts);
		}
	}

	// The battery of a car of this mod: every battery of a vehicle is a VehicleBattery in the scripts (CarBattery,
	// TruckBattery, AircraftBattery, and the vehicles of the Expansion pack carry the vanilla ones). The cast
	// decides, not IsKindOf: the config has no class of that name, so IsKindOf is false for every battery.
	VehicleBattery DZOProbeBattery(EntityAI car)
	{
		if (!car)
			return null;
		GameInventory inv = car.GetInventory();
		for (int i = 0; inv && i < inv.AttachmentCount(); i++)
		{
			VehicleBattery battery = VehicleBattery.Cast(inv.GetAttachmentFromIndex(i));
			if (battery)
				return battery;
		}
		return null;
	}

	// DZO-PROBE battery <tag> <type> charge=<0..1> health=<0..1> max=<j>: the battery of the car of the
	// "battery" trigger. A damaged battery stores less (reduceMaxEnergyByDamageCoef), so "charge" must be 1.00
	// only when the charge came after the repair.
	void DZOProbeBatteryLine(string tag, EntityAI car, VehicleBattery battery)
	{
		string type = "none";
		if (car)
			type = car.GetType();
		// One statement per line: Enforce Script ends a statement at the end of its line.
		string text = "DZO-PROBE battery " + tag + " " + type;
		text = text + " charge=" + DZOProbeF2(battery.GetCompEM().GetEnergy0To1());
		text = text + " health=" + DZOProbeF2(battery.GetHealth01("", "")) + " max=" + DZOProbeF2(battery.GetCompEM().GetEnergyMax());
		Print(text);
	}

	// The "battery" trigger: a car at 7700 7700 whose battery is at 20 % of its health-limited maximum, and at
	// half of its health.
	void DZOProbeBatteryMake()
	{
		vector pos = Vector(7700, 0, 7700);
		pos[1] = GetGame().SurfaceY(pos[0], pos[2]);
		Object car = GetGame().CreateObjectEx("CivilianSedan", pos, ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS);
		m_BatteryCar = EntityAI.Cast(car);
		if (!m_BatteryCar)
		{
			Print("DZO-PROBE battery made none");
			return;
		}
		m_BatteryCar.OnDebugSpawn();
		// types.xml gives these cars 3 seconds, and no player is near to keep them alive.
		m_BatteryCar.SetLifetimeMax(3600);
		m_BatteryCar.SetLifetime(3600);
		VehicleBattery battery = DZOProbeBattery(m_BatteryCar);
		if (!battery)
		{
			Print("DZO-PROBE battery made " + m_BatteryCar.GetType() + " without a battery");
			return;
		}
		battery.SetHealth("", "", battery.GetMaxHealth("", "") * 0.5);
		battery.GetCompEM().SetEnergy0To1(0.2);
		DZOProbeBatteryLine("made", m_BatteryCar, battery);
	}

	// The "charge" trigger: the battery of that car again, after dzo repaired the car.
	void DZOProbeBatteryCharge()
	{
		VehicleBattery battery = DZOProbeBattery(m_BatteryCar);
		if (!battery)
		{
			Print("DZO-PROBE battery after none");
			return;
		}
		DZOProbeBatteryLine("after", m_BatteryCar, battery);
	}


#ifdef EXPANSIONMODMISSIONS
	// The place of the airdrop of DayZ Expansion, far from the places of the other triggers.
	static const float DZO_PROBE_EXPAIRDROP_X = 7660;
	static const float DZO_PROBE_EXPAIRDROP_Z = 7420;

	// DZO-PROBE airdrop expansion at <x> <z> requested <x> <z> plane=<pointer>: a real airdrop of the mod at that
	// place. Its own update drops the container when the plane passes the place, and the plane removes itself when
	// it leaves the map. The radius is 0, so the plane drops exactly there; the speed is higher than the 35 m/s of
	// the settings, so a test run does not wait ten minutes. "at" is the place where the crate comes down, as the
	// plane has it: dzo's check compares the marker of dzo-admin with it.
	void DZOProbeExpansionAirdrop()
	{
		vector target = Vector(DZO_PROBE_EXPAIRDROP_X, 0, DZO_PROBE_EXPAIRDROP_Z);
		// The loot list is empty and not null: Expansion's SpawnLoot walks it, and a null list is a null pointer
		// there (SpawnLoot prints that it could not pick an item and stops, which is what a test wants). The list
		// is a ref array, as Expansion declares its own.
		ref array<ref ExpansionLoot> loot = new array<ref ExpansionLoot>();
		ExpansionLootContainer container = new ExpansionLootContainer("ExpansionAirdropContainer", 1, 1, loot, null, 6, 0, false, 20);
		m_AirdropPlane = ExpansionAirdropPlaneBase.Expansion_CreatePlane("ExpansionAirdropPlane", target, "dzo test airdrop", 0, 150, 100, 250, 250, container);
		vector planned = "0 0 0";
		string id = "";
		if (m_AirdropPlane)
		{
			planned = m_AirdropPlane.DZOAdminExpansionPlanned();
			id = m_AirdropPlane.GetID().ToString();
		}
		// "plane" is the id of the plane and not its pointer: dzo-admin names the markers of the plane and of its
		// drop position after it ("w" and "p" before the id), so the test reads its own markers and not those of
		// an airdrop that Expansion's own missions start on the same map.
		Print("DZO-PROBE airdrop expansion at " + DZOProbeF2(planned[0]) + " " + DZOProbeF2(planned[2]) + " requested " + DZOProbeF2(target[0]) + " " + DZOProbeF2(target[2]) + " plane=" + id);
	}

#endif

	// DZO-PROBE vehicle <type> x=<x> z=<z> clearance=<m> tilt=<deg> boxy=<m> y=<m> ground=<m> top=<m> fallen=<0|1>
	// kickstand=<f> max=<s> rest=<s>: every Transport in the world. clearance is the lowest world y of the 8 corners
	// of the collision box (so a tilted vehicle is measured right) minus top, the same as dzo-admin's TopY: the
	// highest surface at x/z (the ground or the water, or a road or a rock on top of it). y - top is therefore the
	// height of the vehicle's origin above that surface, which a placement check can compare on a slope too, while
	// ground= is the terrain there. tilt is max(|pitch|, |roll|) of GetOrientation(). A vehicle without a collision
	// box has clearance=nan. fallen and kickstand are for a Motorbike (a bicycle of the workshop mods is one), - for
	// every other vehicle.
	void DZOProbeVehicles()
	{
		foreach (Transport t : DZOProbeRegistry.s_All)
		{
			if (!t)
				continue;
			vector pos = t.GetPosition();
			float ground = GetGame().SurfaceY(pos[0], pos[2]);
			float top = ground;
			float depth = GetGame().GetWaterDepth(Vector(pos[0], ground, pos[2]));
			if (depth > 0)
				top += depth;
			top = Math.Max(top, GetGame().SurfaceRoadY(pos[0], pos[2]));
			string clearance = "nan";
			vector box[2];
			if (t.GetCollisionBox(box))
			{
				vector m[4];
				t.GetTransform(m);
				float low = 100000;
				for (int i = 0; i < 8; i++)
				{
					vector c = Vector(box[i & 1][0], box[(i >> 1) & 1][1], box[(i >> 2) & 1][2]);
					float wy = m[3][1] + c[0] * m[0][1] + c[1] * m[1][1] + c[2] * m[2][1];
					if (wy < low)
						low = wy;
				}
				clearance = DZOProbeF2(low - top);
			}
			vector ori = t.GetOrientation();
			float tilt = Math.Max(Math.AbsFloat(ori[1]), Math.AbsFloat(ori[2]));
			// A bike that lies on its side is what the flip has to stand up again, and its kickstand has to be
			// down for it to stand: both are reported for it and for nothing else.
			string fallen = "-";
			string kickstand = "-";
			Motorbike bike = Motorbike.Cast(t);
			if (bike)
			{
				int down = 0;
				if (bike.IsFallen())
					down = 1;
				fallen = "" + down;
				kickstand = DZOProbeF2(bike.GetKickstand());
			}
			// max= and rest= are the lifetime the economy gives the vehicle and what it has left (EntityAI
			// GetLifetimeMax/GetLifetime, seconds): dzo's spawn raises a short one to a day and leaves a longer one.
			Print("DZO-PROBE vehicle " + t.GetType() + " x=" + DZOProbeF2(pos[0]) + " z=" + DZOProbeF2(pos[2]) + " clearance=" + clearance + " tilt=" + DZOProbeF2(tilt) + " boxy=" + DZOProbeF2(box[0][1]) + " y=" + DZOProbeF2(pos[1]) + " ground=" + DZOProbeF2(ground) + " top=" + DZOProbeF2(top) + " fallen=" + fallen + " kickstand=" + kickstand + " max=" + DZOProbeF2(t.GetLifetimeMax()) + " rest=" + DZOProbeF2(t.GetLifetime()));
		}
	}

	// The request of a vehicle trigger, the first line of its file ("<type> <x> <z>"), or "" when the file cannot be
	// read. The triggers that only need a marker are touched, not written to.
	string DZOProbeRequestLine(string path)
	{
		FileHandle fh = OpenFile(path, FileMode.READ);
		if (fh == 0)
			return "";
		string line;
		if (FGets(fh, line) < 0)
			line = "";
		CloseFile(fh);
		return line.Trim();
	}

	// "<type> <x> <z>" (the request of the sink and topple triggers) as its type and place. False when it is not
	// three words, and on a type that no line could name.
	bool DZOProbeRequest(string line, out string type, out float x, out float z)
	{
		TStringArray words = new TStringArray;
		line.Split(" ", words);
		if (words.Count() < 3)
			return false;
		type = words.Get(0);
		x = words.Get(1).ToFloat();
		z = words.Get(2).ToFloat();
		return type != "";
	}

	// The distance of a vehicle's origin from x/z on the map, in metres.
	float DZOProbeDistance(Transport t, float x, float z)
	{
		vector pos = t.GetPosition();
		float dx = pos[0] - x;
		float dz = pos[2] - z;
		return Math.Sqrt(dx * dx + dz * dz);
	}

	// The Transport of that type nearest to x/z within 15 m, boats and vehicles with crew left out: a vehicle a
	// player sits in must not be sunk or thrown by a test. Null when there is none.
	Transport DZOProbeNearestTransport(string type, float x, float z)
	{
		Transport found = null;
		float best = 0;
		foreach (Transport t : DZOProbeRegistry.s_All)
		{
			if (!t || t.GetType() != type || BoatScript.Cast(t) || t.HasCrew())
				continue;
			float d = DZOProbeDistance(t, x, z);
			if (d > 15)
				continue;
			if (found && d >= best)
				continue;
			found = t;
			best = d;
		}
		return found;
	}

	// The Motorbike of that type nearest to x/z within 15 m, a bike with a rider left out. Null when there is none.
	Motorbike DZOProbeNearestBike(string type, float x, float z)
	{
		Motorbike found = null;
		float best = 0;
		foreach (Transport t : DZOProbeRegistry.s_All)
		{
			Motorbike bike = Motorbike.Cast(t);
			if (!bike || bike.GetType() != type || bike.HasCrew())
				continue;
			float d = DZOProbeDistance(bike, x, z);
			if (d > 15)
				continue;
			if (found && d >= best)
				continue;
			found = bike;
			best = d;
		}
		return found;
	}

	// DZO-PROBE sink <type> y=<y> ground=<ground>: the "sink_vehicle" trigger ("<type> <x> <z>") takes the vehicle
	// of that type nearest to x/z and sinks it 3 m below the ground of its own place, at rest and with its physics
	// off (dBodyActive INACTIVE, as a sleeping body): what a vehicle that fell through the world looks like, and
	// what dzo's flip has to bring back. No line names what to sink when the file is wrong or nothing is there.
	void DZOProbeSinkVehicle(string line)
	{
		string type;
		float x, z;
		if (!DZOProbeRequest(line, type, x, z))
		{
			Print("DZO-PROBE sink none: '" + line + "' is not '<type> <x> <z>'");
			return;
		}
		Transport t = DZOProbeNearestTransport(type, x, z);
		if (!t)
		{
			Print("DZO-PROBE sink " + type + " none within 15 m of " + DZOProbeF2(x) + " " + DZOProbeF2(z));
			return;
		}
		vector pos = t.GetPosition();
		float ground = GetGame().SurfaceY(pos[0], pos[2]);
		pos[1] = ground - 3.0;
		t.SetPosition(pos);
		Physics ph = t.GetPhysics();
		if (ph)
			ph.SetVelocity("0 0 0");
		dBodySetAngularVelocity(t, "0 0 0");
		dBodyActive(t, ActiveState.INACTIVE);
		t.Synchronize();
		Print("DZO-PROBE sink " + t.GetType() + " y=" + DZOProbeF2(pos[1]) + " ground=" + DZOProbeF2(ground));
	}

	// DZO-PROBE topple <type> fallen=<0|1>: the "topple_vehicle" trigger ("<type> <x> <z>") throws the motorbike of
	// that type nearest to x/z over (Motorbike.FallOver, which ejects a rider), so that a flip of dzo has a fallen
	// bike to stand up again. A fallen bike stays fallen until something picks it up.
	void DZOProbeToppleVehicle(string line)
	{
		string type;
		float x, z;
		if (!DZOProbeRequest(line, type, x, z))
		{
			Print("DZO-PROBE topple none: '" + line + "' is not '<type> <x> <z>'");
			return;
		}
		Motorbike bike = DZOProbeNearestBike(type, x, z);
		if (!bike)
		{
			Print("DZO-PROBE topple " + type + " none within 15 m of " + DZOProbeF2(x) + " " + DZOProbeF2(z));
			return;
		}
		bike.FallOver();
		int down = 0;
		if (bike.IsFallen())
			down = 1;
		Print("DZO-PROBE topple " + bike.GetType() + " fallen=" + down);
	}

	// The road surface above the ground at x/z (0 when there is no road).
	float DZOProbeRoadHeight(float x, float z)
	{
		return GetGame().SurfaceRoadY(x, z) - GetGame().SurfaceY(x, z);
	}

	void DZOProbeRoad()
	{
		for (float x = 5000; x < 6500; x += 4)
		{
			for (float z = 2200; z < 2800; z += 4)
			{
				float h = DZOProbeRoadHeight(x, z);
				if (h < 0.1 || h > 1)
					continue;
				float ry = GetGame().SurfaceRoadY(x, z);
				if (DZOProbeRoadHeight(x + 5, z) < 0.1 || DZOProbeRoadHeight(x - 5, z) < 0.1 || DZOProbeRoadHeight(x, z + 5) < 0.1 || DZOProbeRoadHeight(x, z - 5) < 0.1)
					continue;
				if (Math.AbsFloat(GetGame().SurfaceRoadY(x + 5, z) - ry) > 0.05 || Math.AbsFloat(GetGame().SurfaceRoadY(x - 5, z) - ry) > 0.05)
					continue;
				if (Math.AbsFloat(GetGame().SurfaceRoadY(x, z + 5) - ry) > 0.05 || Math.AbsFloat(GetGame().SurfaceRoadY(x, z - 5) - ry) > 0.05)
					continue;
				Print("DZO-PROBE road " + x + " " + z + " surface=" + DZOProbeF2(GetGame().SurfaceY(x, z)) + " road=" + DZOProbeF2(ry));
				return;
			}
		}
	}

	// DZO-PROBE flat <x> <z>: a flat open field for the helicopter checks: the first point (step 100 m) such that the
	// ground within x..x+250 and z-30..z+30 (every 25 m) stays within 0.4 m of the height at x/z, and has no water or road.
	void DZOProbeFlat()
	{
		for (float x = 2000; x < 13000; x += 100)
		{
			for (float z = 2000; z < 13000; z += 100)
			{
				float y0 = GetGame().SurfaceY(x, z);
				bool flat = true;
				for (float dx = 0; dx <= 250 && flat; dx += 25)
				{
					for (float dz = -30; dz <= 30 && flat; dz += 30)
					{
						float px = x + dx;
						float pz = z + dz;
						float py = GetGame().SurfaceY(px, pz);
						if (Math.AbsFloat(py - y0) > 0.4 || GetGame().GetWaterDepth(Vector(px, py, pz)) > 0 || GetGame().SurfaceRoadY(px, pz) - py > 0.02)
							flat = false;
					}
				}
				if (flat)
				{
					Print("DZO-PROBE flat " + x + " " + z);
					return;
				}
			}
		}
	}

	// DZO-PROBE slope <x> <z> rise=<m>: a hillside for the placement checks, the first point (step 100 m) whose
	// ground is 1.5 to 3 m higher 20 m east of it and about half of that 10 m east, with no water or road at either
	// point. A vehicle placed there stands on a slope and not on a road, which has a surface of its own.
	void DZOProbeSlope()
	{
		for (float x = 2000; x < 13000; x += 100)
		{
			for (float z = 2000; z < 13000; z += 100)
			{
				float y0 = GetGame().SurfaceY(x, z);
				float y10 = GetGame().SurfaceY(x + 10, z) - y0;
				float rise = GetGame().SurfaceY(x + 20, z) - y0;
				if (rise < 1.5 || rise > 3.0)
					continue;
				if (y10 < rise * 0.4 || y10 > rise * 0.6)
					continue;
				if (GetGame().GetWaterDepth(Vector(x, y0, z)) > 0 || GetGame().GetWaterDepth(Vector(x + 20, y0 + rise, z)) > 0)
					continue;
				if (GetGame().SurfaceRoadY(x, z) - y0 > 0.02 || GetGame().SurfaceRoadY(x + 20, z) - (y0 + rise) > 0.02)
					continue;
				Print("DZO-PROBE slope " + x + " " + z + " rise=" + DZOProbeF2(rise));
				return;
			}
		}
	}

	// A float with two decimals ("%.2f"; the script string has no such format).
	string DZOProbeF2(float v)
	{
		int h = Math.Round(Math.AbsFloat(v) * 100);
		string frac = (h % 100).ToString();
		if (frac.Length() < 2)
			frac = "0" + frac;
		string sign = "";
		if (v < 0 && h > 0)
			sign = "-";
		return sign + (h / 100).ToString() + "." + frac;
	}

	// DZO-PROBE ground <type> stacks=<n> quantity=<sum>: Nail items lying around 7450/7450.
	void DZOProbeGround()
	{
		array<Object> objs = new array<Object>;
		array<CargoBase> proxies = new array<CargoBase>;
		GetGame().GetObjectsAtPosition(Vector(7450, GetGame().SurfaceY(7450, 7450), 7450), 20, objs, proxies);
		int stacks = 0;
		float qty = 0;
		foreach (Object o : objs)
		{
			ItemBase ib = ItemBase.Cast(o);
			if (!ib || ib.GetType() != "Nail")
				continue;
			stacks++;
			qty = qty + ib.GetQuantity();
		}
		Print("DZO-PROBE ground Nail stacks=" + stacks + " quantity=" + qty);
	}

	// DZO-PROBE items <type>=<quantity>/<max> ...: the items lying within 12 m of 7480/7480 and of 7460/7460.
	void DZOProbeItems()
	{
		array<vector> spots = {Vector(7480, 0, 7480), Vector(7460, 0, 7460)};
		foreach (vector spot : spots)
		{
			array<Object> objs = new array<Object>;
			array<CargoBase> proxies = new array<CargoBase>;
			GetGame().GetObjectsAtPosition(Vector(spot[0], GetGame().SurfaceY(spot[0], spot[2]), spot[2]), 12, objs, proxies);
			string list = "";
			foreach (Object o : objs)
			{
				ItemBase ib = ItemBase.Cast(o);
				if (ib)
					list = list + ib.GetType() + "=" + ib.GetQuantity() + "/" + ib.GetQuantityMax() + " ";
			}
			Print("DZO-PROBE items " + spot[0] + " " + list);
		}
	}

	void DZOProbeBoard(PlayerBase p)
	{
		Transport car = Transport.Cast(GetGame().CreateObjectEx("Offroad_02", p.GetPosition() + "4 0 0", ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS));
		if (!car)
		{
			Print("DZO-PROBE board FAIL: could not create the car");
			return;
		}
		p.StartCommand_Vehicle(car, 0, 0);
		Print("DZO-PROBE board: " + p.GetIdentity().GetName() + " into " + car.GetType());
	}

	// boardat puts the player into the driver seat of a new car inside the radius of the destroy flag (see
	// DZOProbeDestroyBase): a base destroy has to leave that car (a delete of a car with crew crashes the 1.30
	// server, DZG-3111) and the player alone.
	void DZOProbeBoardAt(PlayerBase p)
	{
		vector at = Vector(7650, GetGame().SurfaceY(7650, 7662), 7662);
		Transport car = Transport.Cast(GetGame().CreateObjectEx("Offroad_02", at, ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS));
		if (!car)
		{
			Print("DZO-PROBE boardat FAIL: could not create the car");
			return;
		}
		p.StartCommand_Vehicle(car, 0, 0);
		Print("DZO-PROBE boardat: " + p.GetIdentity().GetName() + " into " + car.GetType());
	}

	// A codelock with a battery in it, for dzo-admin's charge: the lock lies on the ground, so it is an object
	// of its own, and the battery is its attachment. It lies 6 m from the plain flag at 7600 7600 (the "flag"
	// trigger), with its battery at a fifth.
	void DZOProbeCodelock()
	{
		vector at = Vector(7600, GetGame().SurfaceY(7600, 7606), 7606);
		DigitalCodeLock lock = DigitalCodeLock.Cast(GetGame().CreateObjectEx("DigitalCodeLock", at, ECE_PLACE_ON_SURFACE));
		if (!lock)
		{
			Print("DZO-PROBE codelock: no lock");
			return;
		}
		Battery9V battery = Battery9V.Cast(lock.GetInventory().CreateAttachment("Battery9V"));
		if (battery)
			battery.GetCompEM().SetEnergy0To1(0.2);
		Print("DZO-PROBE codelock: lock " + lock + " battery " + battery + " energy " + Math.Round(lock.GetBatteryEnergy()) + "%");
	}

	// A plain territory flag with what a base holds inside its radius (a crate 2 m away, a car without crew
	// 20 m), for dzo-admin's destroy. It stands at 7650 7650, 70 m from the other probe objects; their types.xml
	// lifetimes are raised, so that the economy does not take them before the destroy does.
	void DZOProbeDestroyBase()
	{
		vector at = Vector(7650, GetGame().SurfaceY(7650, 7650), 7650);
		TerritoryFlag flag = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", at, ECE_PLACE_ON_SURFACE));
		if (!flag)
		{
			Print("DZO-PROBE destroyflag: no flag");
			return;
		}
		EntityAI crate = EntityAI.Cast(GetGame().CreateObjectEx("WoodenCrate", at + "2 0 0", ECE_PLACE_ON_SURFACE));
		if (crate)
		{
			crate.SetLifetimeMax(3600);
			crate.SetLifetime(3600);
		}
		EntityAI car = EntityAI.Cast(GetGame().CreateObjectEx("OffroadHatchback", at + "0 0 20", ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS));
		if (car)
		{
			car.SetLifetimeMax(3600);
			car.SetLifetime(3600);
		}
		Print("DZO-PROBE destroyflag: " + flag + " crate " + crate + " car " + car);
	}

	// A rebuildable house with two parts built, a bunker (it makes its own DigitalCodeLock_Bunker) and a plain
	// flag between them near 7300 7300, for dzo-admin's destroy of a house: the parts go, the house and the
	// bunker's lock stay.
	void DZOProbeDestroyHouse()
	{
		vector at = Vector(7300, GetGame().SurfaceY(7300, 7300), 7300);
		string type = DZOProbeRebuildableType(false);
		m_DestroyHouse = EntityAI.Cast(GetGame().CreateObjectEx(type, at, ECE_PLACE_ON_SURFACE));
		ConstructionBase con;
		int built = 0;
		if (m_DestroyHouse && Class.CastTo(con, m_DestroyHouse.GetConstructionBasic()))
		{
			map<string, ref ConstructionPart> parts = con.GetConstructionParts();
			foreach (string name, ConstructionPart part : parts)
			{
				if (part.IsUtilityPart() || con.HasConflictPart(name))
					continue;
				if (ConstructionPartRebuildRubble.Cast(part) || ConstructionPartRebuildInverted.Cast(part))
					continue;
				con.BuildPartServerEx(null, name, -1);
				built++;
				if (built >= 2)
					break;
			}
		}
		vector bat = Vector(7325, GetGame().SurfaceY(7325, 7300), 7300);
		m_DestroyBunker = EntityAI.Cast(GetGame().CreateObjectEx("Land_Bunker_Shelter_Office", bat, ECE_PLACE_ON_SURFACE));
		vector fat = Vector(7310, GetGame().SurfaceY(7310, 7310), 7310);
		TerritoryFlag flag = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", fat, ECE_PLACE_ON_SURFACE));
		Print("DZO-PROBE destroyhouse: flag " + flag + " house " + type + " built " + built + " bunker " + m_DestroyBunker + " lock " + DZOProbeBunkerLock());
	}

	// DZOProbeBunkerLock is 1 while the probe's bunker still has its lock, else 0.
	int DZOProbeBunkerLock()
	{
		if (!m_DestroyBunker || !m_DestroyBunker.GetInventory())
			return 0;
		for (int i = 0; i < m_DestroyBunker.GetInventory().AttachmentCount(); i++)
		{
			if (DigitalCodeLock_Bunker.Cast(m_DestroyBunker.GetInventory().GetAttachmentFromIndex(i)))
				return 1;
		}
		return 0;
	}

	void DZOProbeDestroyHouseCheck()
	{
		int built = 0;
		ConstructionBase con;
		if (m_DestroyHouse && Class.CastTo(con, m_DestroyHouse.GetConstructionBasic()))
		{
			map<string, ref ConstructionPart> parts = con.GetConstructionParts();
			foreach (string name, ConstructionPart part : parts)
			{
				if (part.IsBuilt())
					built++;
			}
		}
		int house = 0;
		if (m_DestroyHouse)
			house = 1;
		int bunker = 0;
		if (m_DestroyBunker)
			bunker = 1;
		Print("DZO-PROBE destroyhouse after: house " + house + " built " + built + " bunker " + bunker + " lock " + DZOProbeBunkerLock());
	}

	// A base with a builder: dzo records who built a flag part only for a valid Steam ID
	// (moderation.ValidSteamID), and only a connected player has one, so the flag kit goes up with the client's
	// own player as the builder. The flag stands at 7300 7400, away from the other probe objects.
	void DZOProbeBase(PlayerBase p)
	{
		vector at = Vector(7300, GetGame().SurfaceY(7300, 7400), 7400);
		TerritoryFlag flag = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", at, ECE_PLACE_ON_SURFACE));
		if (!flag)
		{
			Print("DZO-PROBE base: no flag");
			return;
		}
		ConstructionBase cons = flag.GetConstruction();
		if (!cons)
		{
			Print("DZO-PROBE base: " + flag + " has no construction");
			return;
		}
		// The parts go up in the order the parts ask for (see DZOProbeFeed.BuildKit).
		Print("DZO-PROBE base: " + flag + " " + p.GetIdentity().GetName() + " parts " + DZOProbeFeed.BuildKit(cons, p));
	}

	// A hunting bolt stuck in the player, the way the bolt that hit them is: in the hierarchy (AddChild), which
	// registers it with the player's arrow manager (Bolt_Base.EEParentedTo). It brings no bleeding source of its
	// own, so vanilla keeps it stuck until the heal drops it (ArrowManagerBase.DropAllArrows).
	void DZOProbeBolt(PlayerBase p)
	{
		if (m_Bolt)
			m_Bolt.DeleteSafe();
		m_Bolt = EntityAI.Cast(GetGame().CreateObjectEx("Ammo_HuntingBolt", p.GetPosition(), ECE_PLACE_ON_SURFACE));
		if (!m_Bolt)
		{
			Print("DZO-PROBE bolt: no bolt");
			return;
		}
		// One bolt, not the full count of the magazine.
		Magazine stack = Magazine.Cast(m_Bolt);
		if (stack)
			stack.ServerSetAmmoCount(1);
		// AddChild takes the child's transform as relative to the parent (PlayerBase does the same conversion
		// for a bolt that hits): one metre above the player's origin, not the world position it was made at.
		vector rel[4];
		Math3D.MatrixIdentity4(rel);
		rel[3] = "0 1 0";
		m_Bolt.SetTransform(rel);
		p.AddChild(m_Bolt, -1);
		Print("DZO-PROBE bolt: " + m_Bolt + " stuck in " + p.GetIdentity().GetName());
	}
}
