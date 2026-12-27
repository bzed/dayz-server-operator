// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// The triggers of the airdrop of Deer Isle, for the map checks of dzo's test script: a file
// $profile:dzo_probe/airdroptarget puts the flare of the next drop at a place of the test and prints it
// ("DZO-PROBE airdrop target at <x> <z>"), and a file $profile:dzo_probe/airdropfly starts its plane, so that no
// run waits the 20 minutes of the interval of the mod and the 30 of its announcement. The methods have names of
// their own, not the DZOProbeTick of testmods/dzo-client-probe: a second modded class of MissionServer with a method
// of the same name replaces the first, and the triggers of that probe would stop.
modded class MissionServer
{
	override void OnInit()
	{
		super.OnInit();
		GetGame().GetCallQueue(CALL_CATEGORY_SYSTEM).CallLater(DZOProbeAirdropTick, 3000, true);
	}

	void DZOProbeAirdropTick()
	{
		if (FileExist("$profile:dzo_probe/airdroptarget"))
		{
			DeleteFile("$profile:dzo_probe/airdroptarget");
			DZOAdminFlare();
		}
		if (FileExist("$profile:dzo_probe/airdropfly"))
		{
			DeleteFile("$profile:dzo_probe/airdropfly");
			DZOAdminFly();
		}
	}

	// The place of the test, or the next free one 15 m east: the mod refuses a drop position with a car or a crate
	// within 10 m.
	void DZOAdminFlare()
	{
		vector target = Vector(7620, 0, 7420);
		for (int i = 0; i < 20; i++)
		{
			if (!GetAirdrop().IsDropPointOccupied(target))
				break;
			target[0] = target[0] + 15;
		}
		GetAirdrop().DZOAdminStopInterval();
		GetAirdrop().DZOAdminPlanAt(target, 15);
		GetAirdrop().PrepareEvent();
		// The id of the flare that the event put there: dzo-admin names its marker "w" and that id.
		string id = "";
		jmc_airdrop_target flare = GetAirdrop().DZOAdminFlare();
		if (flare)
			id = flare.GetID().ToString();
		Print("DZO-PROBE airdrop target at " + Math.Round(target[0]).ToString() + " " + Math.Round(target[2]).ToString() + " id=" + id);
	}

	// The plane of that airdrop: its own update drops the crate when it passes the place, and the flare is deleted
	// with the drop.
	void DZOAdminFly()
	{
		GetAirdrop().StartFlight();
		string id = "";
		jmc_plane plane = GetAirdrop().DZOAdminJet();
		if (plane)
			id = plane.GetID().ToString();
		Print("DZO-PROBE airdrop flight plane=" + id);
	}
}
