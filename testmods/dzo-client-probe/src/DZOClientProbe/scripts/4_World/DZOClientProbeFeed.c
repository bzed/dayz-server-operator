// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Test aid, never for production: makes the game events dzo-admin's event feed reports happen without a
// player at the keyboard (see scripts/test-client.sh). The players are characters without an identity, so
// the events are told apart by their positions: the kill is at 7100 7000, the base at 7000 7200, the
// flag kit at 7250 7200.
class DZOProbeFeed
{
	// How many component indices of an object the part lookup below reads. A component index is not
	// listed anywhere; an index the object does not have gives no names, so the walk just ends there.
	protected static const int MAX_COMPONENTS = 128;

	protected static PlayerBase Spawn(string type, vector at)
	{
		return PlayerBase.Cast(GetGame().CreatePlayer(null, type, at, 0, "NONE"));
	}

	// The component index of a built part, the way the repair action's target carries it: vanilla
	// ActionRepairPart and dzo-admin's hook take the first component name of the index that is a
	// constructed part of the target, so this does the same and keeps the index only for that part.
	// There is no lookup from a part name to an index, so the indices are read one after the other.
	protected static int ComponentOf(EntityAI ent, ConstructionBase con, string part)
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
	protected static string Components(EntityAI ent)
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

	static void Run()
	{
		vector killerAt = Vector(7000, GetGame().SurfaceY(7000, 7000), 7000);
		vector victimAt = Vector(7100, GetGame().SurfaceY(7100, 7000), 7000);
		PlayerBase killer = Spawn("SurvivorM_Mirek", killerAt);
		PlayerBase victim = Spawn("SurvivorF_Eva", victimAt);
		PlayerBase loner = Spawn("SurvivorM_Boris", Vector(7050, GetGame().SurfaceY(7050, 7050), 7050));
		if (!killer || !victim || !loner)
		{
			Print("DZO-PROBE feed: no characters");
			return;
		}
		// A rifle shot 100 m away.
		EntityAI rifle = killer.GetHumanInventory().CreateInHands("M4A1");
		victim.SetHealth("GlobalHealth", "Health", 1);
		victim.ProcessDirectDamage(DamageType.FIRE_ARM, rifle, "Torso", "Bullet_556x45", "0 0 0", 1);
		// Death without a killer.
		loner.SetHealth("", "", 0);
#ifdef EXPANSIONMODAI
		// The same shot at an Expansion AI, 150 m away: the victim is named, its faction is not a raw key.
		eAIBase bot = eAIBase.Cast(GetGame().CreateObject(eAISurvivor.GetQuasiRandom(), Vector(7150, GetGame().SurfaceY(7150, 7000), 7000)));
		if (bot)
		{
			Print("DZO-PROBE feed: ai '" + bot.GetCachedName() + "'");
			bot.SetHealth("GlobalHealth", "Health", 1);
			bot.ProcessDirectDamage(DamageType.FIRE_ARM, rifle, "Torso", "Bullet_556x45", "0 0 0", 1);
		}
#endif
		Print("DZO-PROBE feed: shot " + victim.IsAlive() + " alone " + loner.IsAlive());

		// A fence: its base, a wall on it, then a raid on the base takes the wall with it.
		vector baseAt = Vector(7000, GetGame().SurfaceY(7000, 7200), 7200);
		Fence fence = Fence.Cast(GetGame().CreateObjectEx("Fence", baseAt, ECE_PLACE_ON_SURFACE));
		if (fence && killer)
		{
			ConstructionBase cons = fence.GetConstruction();
			cons.BuildPartServerEx(killer, "wall_base_down", AT_BUILD_PART);
			cons.BuildPartServerEx(killer, "wall_wood_down", AT_BUILD_PART);
			cons.DismantlePartServerEx(killer, "wall_wood_down", AT_DISMANTLE_PART);
			cons.BuildPartServerEx(killer, "wall_wood_down", AT_BUILD_PART);
			cons.DestroyPartServer(killer, "wall_base_down", AT_DESTROY_PART);
		}
		Print("DZO-PROBE feed: fence " + fence);

		// A flag raised and lowered by a player.
		vector flagAt = Vector(7200, GetGame().SurfaceY(7200, 7200), 7200);
		TerritoryFlag flag = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", flagAt, ECE_PLACE_ON_SURFACE));
		if (flag && killer)
		{
			flag.AnimateFlagEx(0, killer);
			flag.AnimateFlagEx(1, killer);
		}
		Print("DZO-PROBE feed: flag " + flag);

		// A flag kit built part by part by a character without an identity: dzo-admin gives every build
		// of a flag part the flag's own id (DZOAdminFlags.FlagId), which dzo records as the builder's
		// base. The flag stands at 7250 7200, away from the other probe objects.
		vector kitAt = Vector(7250, GetGame().SurfaceY(7250, 7200), 7200);
		TerritoryFlag kit = TerritoryFlag.Cast(GetGame().CreateObjectEx("TerritoryFlag", kitAt, ECE_PLACE_ON_SURFACE));
		if (kit && killer)
		{
			ConstructionBase kcons = kit.GetConstruction();
			if (kcons)
			{
				map<string, ref ConstructionPart> kparts = kcons.GetConstructionParts();
				string first = "";
				string built = "";
				foreach (string name, ConstructionPart kpart : kparts)
				{
					if (kpart.IsUtilityPart())
						continue;
					kcons.BuildPartServerEx(killer, name, AT_BUILD_PART);
					if (first == "")
						first = name;
					built = built + name + " ";
				}
				Print("DZO-PROBE feed: flagkit " + kit + " parts " + built);

				// One of those parts repaired through the action itself, so that dzo-admin's modded
				// ActionRepairPart.OnFinishProgressServer runs and reports it. The part is damaged
				// first, so the repair changes something; a hammer is the tool a player repairs a part
				// with, and the target names the component the part is in, as the cursor would.
				if (first != "")
				{
					float hpMax = kit.GetMaxHealth("", "Health");
					kit.SetHealth("", "", hpMax * 0.4);
					int comp = ComponentOf(kit, kcons, first);
					// The rifle of the shot is in the hands and a character without an identity has no
					// cargo for another item, so the rifle goes and the hammer comes into the hands.
					if (rifle)
						rifle.Delete();
					ItemBase hammer = ItemBase.Cast(killer.GetHumanInventory().CreateInHands("Hammer"));
					if (!hammer)
						hammer = ItemBase.Cast(GetGame().CreateObjectEx("Hammer", Vector(7251, 0, 7200), ECE_PLACE_ON_SURFACE));
					if (comp < 0 || !hammer)
					{
						Print("DZO-PROBE feed: repair " + first + " not tried: component " + comp + " hammer " + hammer + " hp " + kit.GetHealth("", "Health") + "/" + hpMax + ", indices " + Components(kit));
					}
					else
					{
						Print("DZO-PROBE feed: repair " + first + " component " + comp + " hp " + kit.GetHealth("", "Health") + "/" + hpMax);
						ActionRepairPart repair = new ActionRepairPart();
						ActionData data = repair.CreateActionData();
						data.m_Player = killer;
						data.m_MainItem = hammer;
						data.m_Target = new ActionTarget(kit, null, comp, vector.Zero, 0.0);
						repair.OnFinishProgressServer(data);
						Print("DZO-PROBE feed: repaired " + first + " hp " + kit.GetHealth("", "Health") + "/" + hpMax);
					}
				}
			}
			else
			{
				Print("DZO-PROBE feed: flagkit " + kit + " has no construction");
			}
		}

		Print("DZO-PROBE feed: done");
	}
}
