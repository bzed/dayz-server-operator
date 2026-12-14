// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Test aid, never for production: the vehicles of the world, kept by hooks on creation and deletion (a scan of
// the world for them would hang the server), for the "vehicles" trigger of the probe. Cars are CarScript,
// the 1.30 boats are BoatScript.
class DZOProbeRegistry
{
	static ref array<Transport> s_All = new array<Transport>;
}

modded class CarScript
{
	override void EEInit()
	{
		super.EEInit();
		if (GetGame().IsServer())
			DZOProbeRegistry.s_All.Insert(this);
	}

	override void EEDelete(EntityAI parent)
	{
		DZOProbeRegistry.s_All.RemoveItem(this);
		super.EEDelete(parent);
	}
}

modded class BoatScript
{
	override void EEInit()
	{
		super.EEInit();
		if (GetGame().IsServer())
			DZOProbeRegistry.s_All.Insert(this);
	}

	override void EEDelete(EntityAI parent)
	{
		DZOProbeRegistry.s_All.RemoveItem(this);
		super.EEDelete(parent);
	}
}
