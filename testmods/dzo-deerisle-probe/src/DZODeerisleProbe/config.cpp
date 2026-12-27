// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

class CfgPatches
{
	class DZODeerisleProbe
	{
		units[] = {};
		weapons[] = {};
		requiredVersion = 0.1;
		requiredAddons[] = {"DZ_Data", "DZ_Scripts"};
	};
};

class CfgMods
{
	class DZODeerisleProbe
	{
		dir = "DZODeerisleProbe";
		name = "DZODeerisleProbe";
		author = "Bernd Zeimetz";
		type = "servermod";
		dependencies[] = {"Game", "World", "Mission"};

		class defs
		{
			class worldScriptModule
			{
				value = "";
				files[] = {"DZODeerisleProbe/scripts/4_World"};
			};
			class missionScriptModule
			{
				value = "";
				files[] = {"DZODeerisleProbe/scripts/5_Mission"};
			};
		};
	};
};
