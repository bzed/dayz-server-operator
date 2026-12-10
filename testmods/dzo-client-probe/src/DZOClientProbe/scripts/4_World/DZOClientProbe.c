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

// Test aid, never for production: makes Expansion groups (parties) without an online owner, the way
// scripts/test-client.sh needs them. Expansion reads a group from its file at mission start with the members
// as stored data only (UID, name, permissions, no PlayerBase): OnStoreLoad, then InitMaps, then AddParty. The
// probe builds the same shape in memory.
#ifdef EXPANSIONMODGROUPS
modded class ExpansionPartyData
{
	// Adds a stored member (UID and name, no player entity) and makes it the owner when asked.
	void DZOProbeAddMember(string uid, string memberName, bool owner)
	{
		ExpansionPartyPlayerData member = new ExpansionPartyPlayerData(this);
		member.UID = uid;
		member.Name = memberName;
		if (owner)
		{
			member.SetPermissions(ExpansionPartyPlayerPermissions.CAN_EDIT | ExpansionPartyPlayerPermissions.CAN_INVITE | ExpansionPartyPlayerPermissions.CAN_KICK | ExpansionPartyPlayerPermissions.CAN_DELETE | ExpansionPartyPlayerPermissions.CAN_WITHDRAW_MONEY);
			OwnerUID = uid;
			OwnerName = memberName;
		}
		Players.Insert(member);
		PlayersMap.Insert(uid, member);
	}
}

modded class ExpansionPartyModule
{
	// RPC_CreatePartyServer without the sender: a new party under m_NextPartyID, saved to its file and added with
	// the module's own AddParty. The owner is a fake BI GUID that no player has. Returns the party id.
	int DZOProbeCreateParty(string partyName, string partyTag, string ownerUID, string ownerName)
	{
		ExpansionPartyData party = new ExpansionPartyData(m_NextPartyID);
		party.SetPartyName(partyName);
		party.SetPartyTag(partyTag);
		party.DZOProbeAddMember(ownerUID, ownerName, true);
		party.Save();
		AddParty(m_NextPartyID, party);
		return m_NextPartyID++;
	}
}
#endif
