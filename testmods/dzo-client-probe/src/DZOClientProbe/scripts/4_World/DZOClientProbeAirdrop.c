// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

// What the probe needs of DayZ Expansion's airdrop, in the module that the modded class of the mod lives in: a
// modded class of the mission module does not reach it ("Unknown type").

#ifdef EXPANSIONMODMISSIONS
// DZOAdminExpansionPlanned is the place where the crate of this plane comes down, the zero vector while the plane
// has none. Expansion keeps it in a protected field, so the probe reads it here instead of trusting the place of
// the trigger. dzo-admin reads the same field for its marker, on purpose: the check is that the marker of the mod
// and the field of the plane agree.
modded class ExpansionAirdropPlaneBase
{
	vector DZOAdminExpansionPlanned()
	{
		return m_Expansion_AirdropPosition;
	}
}
#endif
