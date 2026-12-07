// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// Test aid, never for production: makes an Expansion territory without a player (see scripts/test-client.sh).
#ifdef EXPANSIONMODBASEBUILDING
modded class ExpansionTerritoryModule
{
	// The owner of the probe's territory: a BI GUID, the only ID Expansion and dzo know a player by, and a valid
	// one, so that dzo sends the removal of the owner to the mod instead of refusing the GUID (the owner cannot
	// be removed, which scripts/test-client.sh checks).
	static const string DZO_PROBE_OWNER = "eefYhIqC5ndgKAdRbn734m97dKO9vzwH9fjYnqr5DXU=";

	// Exec_CreateTerritory without the sender: the owner is the probe's GUID, named "probe".
	void DZOProbeCreate(string territoryName, TerritoryFlag flag)
	{
		string texturePath = flag.GetFlagTexturePath();
		ExpansionTerritory territory = new ExpansionTerritory(m_NextTerritoryID, territoryName, 1, DZO_PROBE_OWNER, flag.GetPosition(), texturePath);
		flag.SetIsExpansionTerritoryFlag(true);
		flag.SetTerritoryID(m_NextTerritoryID);
		flag.SetOwnerID(DZO_PROBE_OWNER);
		territory.AddMember(DZO_PROBE_OWNER, "probe", true);
		flag.SetTerritory(territory);
		m_TerritoryFlags.Insert(m_NextTerritoryID, flag);
		UpdateClient(m_NextTerritoryID);
		m_NextTerritoryID++;
	}
}
#endif
