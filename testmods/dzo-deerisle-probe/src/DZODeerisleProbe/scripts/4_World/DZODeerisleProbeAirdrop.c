// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// The airdrop of Deer Isle for the map checks of dzo's test script. This mod is loaded only with the mod of Deer
// Isle (scripts/test-client.sh --deerisle), because it names its classes: it lives apart from the other probes, whose
// code is compiled in every run. The define DEERISLE of the mod does not reach another addon, and a probe cannot set
// it for itself without naming the classes on a server that has no Deer Isle.

// DZOAdminStopInterval takes the interval of the mod off the call queue, as its InitializeTimer puts it there, so
// that only the airdrop of the test is on the map.
modded class Airdrop
{
	void DZOAdminStopInterval()
	{
		GetGame().GetCallQueue(CALL_CATEGORY_GAMEPLAY).Remove(this.PrepareEvent);
	}

	// DZOAdminPlanAt puts the next drop at that place and makes the flight short and slow: the plane starts at a
	// corner of a square of MapSize, the nearest one, and the mod drops the crate only when it looks within 10 m of
	// the place (once per 500 ms), so a fast flight passes that window. 7600 puts one corner 181 m from the place of
	// the test, which is 12 s of flight at 15 m/s, 7.5 m per look.
	void DZOAdminPlanAt(vector target, float speed)
	{
		m_Settings.FlightSpeed = speed;
		m_Settings.MapSize = 7600;
		m_Settings.FlyFromFurthest = false;
		SetCustomTarget(target[0], target[2]);
	}

	// DZOAdminFlare is the flare of the next drop and DZOAdminJet the plane of the flight: the test names their
	// markers on the map after their ids, so that a marker of another airdrop of the mod cannot pass a check.
	jmc_airdrop_target DZOAdminFlare()
	{
		return m_DropTargetVisual;
	}

	jmc_plane DZOAdminJet()
	{
		return m_Plane;
	}
}
