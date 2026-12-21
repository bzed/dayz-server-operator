// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Test aid for the end-to-end run of the vehicle locks, keys and covers of dzo-admin, never for
// production. A lock, a key and a cover are made by a player with a key item and a camo net, so this
// probe makes them without one: 25 s after mission start (the Expansion settings are loaded by then)
// it creates a CivilianSedan at 7632 7520, pairs a key to it the way Expansion's own spawn helper does
// (ExpansionVehicle.PairKey, then ExpansionVehicle.Lock, which only asks for the lock; the vehicle's
// next update makes it LOCKED), and a Hatchback_02 at 7644 7520 that it covers the way Expansion's
// auto cover does (ExpansionVehicle.Cover without a player: the vehicle goes into an entity-storage
// file and a cover placeholder takes its place). The vehicle ids a run needs are read from the list
// of the API; the probe prints where they stand:
//   DZO-PROBE keys car=<type> x=<x> z=<z>
//   DZO-PROBE keys cover=<type> x=<x> z=<z>
// Without Expansion Vehicles the probe is inert.
#ifdef EXPANSIONMODVEHICLE
modded class MissionServer
{
	override void OnInit()
	{
		super.OnInit();
		GetGame().GetCallQueue(CALL_CATEGORY_SYSTEM).CallLater(DZOKeysProbeMake, 25000, false);
	}

	void DZOKeysProbeMake()
	{
		DZOKeysProbeCar("CivilianSedan", 7632, 7520);
		DZOKeysProbeCover("Hatchback_02", 7644, 7520);
	}

	// A car with a paired key (lying on the ground next to it), asked to lock.
	void DZOKeysProbeCar(string type, float x, float z)
	{
		vector pos = Vector(x, GetGame().SurfaceY(x, z), z);
		EntityAI car = EntityAI.Cast(GetGame().CreateObjectEx(type, pos, ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS | ECE_UPDATEPATHGRAPH));
		ExpansionVehicle ev;
		if (!car || !ExpansionVehicle.Get(ev, car))
		{
			Print("DZO-PROBE keys FAILED car " + type + " " + car);
			return;
		}
		car.OnDebugSpawn(); // wheels, battery, fluids
		ExpansionCarKey key = ExpansionCarKey.Cast(GetGame().CreateObjectEx("ExpansionCarKey", pos + "3 0 0", ECE_PLACE_ON_SURFACE));
		if (!key || !ev.CanBeLocked())
		{
			Print("DZO-PROBE keys FAILED key " + key + " canlock " + ev.CanBeLocked());
			return;
		}
		ev.PairKey(key);
		ev.Lock(key);
		Print("DZO-PROBE keys car=" + type + " x=" + x + " z=" + z);
		GetGame().GetCallQueue(CALL_CATEGORY_SYSTEM).CallLater(DZOKeysProbeState, 8000, false, ev);
	}

	// The lock state a while after the ask to lock (LOCKED when the vehicle's update ran).
	void DZOKeysProbeState(ExpansionVehicle ev)
	{
		if (ev)
			Print("DZO-PROBE keys state=" + typename.EnumToString(ExpansionVehicleLockState, ev.GetLockState()) + " haskey=" + ev.HasKey());
	}

	// A vehicle that is covered: stored in an entity-storage file, a cover placeholder in its place.
	void DZOKeysProbeCover(string type, float x, float z)
	{
		vector pos = Vector(x, GetGame().SurfaceY(x, z), z);
		EntityAI car = EntityAI.Cast(GetGame().CreateObjectEx(type, pos, ECE_PLACE_ON_SURFACE | ECE_CREATEPHYSICS | ECE_UPDATEPATHGRAPH));
		ExpansionVehicle ev;
		ExpansionEntityStoragePlaceholder placeholder;
		if (!car || !ExpansionVehicle.Get(ev, car))
		{
			Print("DZO-PROBE keys FAILED cover vehicle " + type + " " + car);
			return;
		}
		car.OnDebugSpawn();
		if (!ev.Cover(null, placeholder) || !placeholder)
		{
			Print("DZO-PROBE keys FAILED cover " + type);
			return;
		}
		Print("DZO-PROBE keys cover=" + type + " x=" + x + " z=" + z);
	}
}
#endif
