-- SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
-- SPDX-License-Identifier: AGPL-3.0-or-later

-- One row per base object of an instance that somebody built or worked on: who built it, who last built or
-- repaired a part of it and when. built_* takes the first recorded build and never changes (dzo did not see
-- the earlier parts); work_* takes the last build or repair. x and z are where the object stands on the
-- ground, the second key after the id: a flag or a building gets its persistent id after the first save, so
-- its id changes, and the record is re-keyed to the marker within 2 m then. A row whose object is missing
-- from a snapshot is hidden (hidden_since), not deleted, so it keeps its history when it comes back; rows
-- hidden for long are forgotten. Times are unix seconds; built_at and work_at are NULL while nothing was
-- recorded.

CREATE TABLE structures (
	instance       TEXT    NOT NULL,
	structure_id   TEXT    NOT NULL,
	type           TEXT    NOT NULL DEFAULT '',
	built_steam_id TEXT    NOT NULL DEFAULT '',
	built_name     TEXT    NOT NULL DEFAULT '',
	built_at       INTEGER,
	work_steam_id  TEXT    NOT NULL DEFAULT '',
	work_name      TEXT    NOT NULL DEFAULT '',
	work_at        INTEGER,
	work_kind      TEXT    NOT NULL DEFAULT '',
	x              REAL    NOT NULL DEFAULT 0,
	z              REAL    NOT NULL DEFAULT 0,
	last_seen      INTEGER NOT NULL,
	hidden_since   INTEGER,
	PRIMARY KEY (instance, structure_id)
);

CREATE INDEX structures_hidden ON structures (instance, hidden_since);
