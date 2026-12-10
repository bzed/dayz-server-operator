-- SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- The last Expansion AI faction a player was seen with on an instance. faction is empty when the player was
-- seen with no faction. seen_at is unix seconds.

CREATE TABLE player_factions (
	instance TEXT    NOT NULL,
	steam_id TEXT    NOT NULL,
	faction  TEXT    NOT NULL,
	seen_at  INTEGER NOT NULL,
	PRIMARY KEY (instance, steam_id)
);
