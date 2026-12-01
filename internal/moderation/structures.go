// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package moderation

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"
)

const (
	maxStructureID = 64
	// rekeyDist is how far on the ground a marker may stand from the record of the same object, in metres.
	// A flag and a rebuilt house never move, so the position is a safe second key.
	rekeyDist = 2.0
)

// The kinds of work a structure record keeps; the mod sends one of them with every build and repair.
const (
	WorkBuild  = "build"
	WorkRepair = "repair"
)

// StructureWork is a build or a repair the mod reported for a base object.
type StructureWork struct {
	ID, Type, Kind, SteamID, Name string // Kind: WorkBuild or WorkRepair
	X, Z                          float64
}

// StructureSeen is a base object of a snapshot, with where it stands on the ground.
type StructureSeen struct {
	ID, Type string
	X, Z     float64
}

// StructureRecord is what dzo remembers of a base object: who built it first and who worked on it last.
type StructureRecord struct {
	ID, Type           string
	BuiltBy, BuiltName string    // first recorded build
	BuiltAt            time.Time // zero: none recorded
	WorkBy, WorkName   string    // last build or repair
	WorkKind           string
	WorkAt             time.Time // zero: none recorded
}

// firstBuild is the SQL condition under which a row takes the reported build: only the first one of the
// object, because dzo did not see the parts a builder placed earlier.
const firstBuild = `(excluded.work_kind = 'build' AND structures.built_at IS NULL)`

// RecordStructureWork records a build or a repair of a base object: work_* always takes the reported one, and
// built_* takes the first recorded build only. The row becomes visible and its last_seen moves to now. An
// object id that is empty or longer than 64 bytes, a Steam ID that is not one, and a kind other than build
// or repair are ignored: the mod's report is untrusted.
func (s *Store) RecordStructureWork(ctx context.Context, instance string, w StructureWork, now time.Time) error {
	if w.ID == "" || len(w.ID) > maxStructureID || !ValidSteamID(w.SteamID) {
		return nil
	}
	if w.Kind != WorkBuild && w.Kind != WorkRepair {
		return nil
	}
	name := clip(w.Name, maxName)
	var builtBy, builtName string
	var builtAt any
	if w.Kind == WorkBuild {
		builtBy, builtName, builtAt = w.SteamID, name, now.Unix()
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO structures (instance, structure_id, type, built_steam_id, built_name, built_at, work_steam_id, work_name, work_at, work_kind, x, z, last_seen, hidden_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
		ON CONFLICT (instance, structure_id) DO UPDATE SET
			built_steam_id = CASE WHEN `+firstBuild+` THEN excluded.built_steam_id ELSE structures.built_steam_id END,
			built_name = CASE WHEN `+firstBuild+` THEN excluded.built_name ELSE structures.built_name END,
			built_at = CASE WHEN `+firstBuild+` THEN excluded.built_at ELSE structures.built_at END,
			work_steam_id = excluded.work_steam_id,
			work_name = excluded.work_name,
			work_at = excluded.work_at,
			work_kind = excluded.work_kind,
			type = excluded.type,
			x = excluded.x,
			z = excluded.z,
			last_seen = excluded.last_seen,
			hidden_since = NULL`,
		instance, w.ID, clip(w.Type, maxName), builtBy, builtName, builtAt, w.SteamID, name, now.Unix(), w.Kind,
		w.X, w.Z, now.Unix()); err != nil {
		return fmt.Errorf("moderation: record structure work: %w", err)
	}
	return nil
}

// StructureRecords returns the visible (not hidden) records of an instance by structure id.
func (s *Store) StructureRecords(ctx context.Context, instance string) (map[string]StructureRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT structure_id, type, built_steam_id, built_name, built_at, work_steam_id, work_name, work_at, work_kind
		FROM structures WHERE instance = ? AND hidden_since IS NULL`, instance)
	if err != nil {
		return nil, fmt.Errorf("moderation: structures: %w", err)
	}
	out := map[string]StructureRecord{}
	for rows.Next() {
		var r StructureRecord
		var built, worked sql.NullInt64
		if err := rows.Scan(&r.ID, &r.Type, &r.BuiltBy, &r.BuiltName, &built, &r.WorkBy, &r.WorkName, &worked, &r.WorkKind); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("moderation: structures: %w", err)
		}
		if built.Valid {
			r.BuiltAt = time.Unix(built.Int64, 0).UTC()
		}
		if worked.Valid {
			r.WorkAt = time.Unix(worked.Int64, 0).UTC()
		}
		out[r.ID] = r
	}
	if err := closeRows(rows); err != nil {
		return nil, err
	}
	return out, nil
}

// SyncStructures records a snapshot of the base objects of an instance. Rows whose object is missing from it
// are hidden, not deleted. An object may change its id: a flag or a building without a persistent id reports a
// made-up one, and the marker carries the real one after the first save. A row hidden by this very snapshot
// whose id no marker carries is therefore re-keyed to the nearest marker of the same type within rekeyDist on
// the ground, if that marker has no record yet; the nearest row wins when two compete for one marker.
func (s *Store) SyncStructures(ctx context.Context, instance string, seen []StructureSeen, now time.Time) error {
	err := s.tx(ctx, func(tx *sql.Tx) error {
		// Hide every visible row first; the updates below make the seen ones visible again.
		if _, err := tx.ExecContext(ctx, `UPDATE structures SET hidden_since = ? WHERE instance = ? AND hidden_since IS NULL`, now.Unix(), instance); err != nil {
			return err
		}
		markers := make([]StructureSeen, 0, len(seen))
		for _, v := range seen {
			if v.ID == "" || len(v.ID) > maxStructureID {
				continue
			}
			markers = append(markers, v)
		}
		for _, v := range markers {
			if _, err := tx.ExecContext(ctx, `UPDATE structures SET last_seen = ?, hidden_since = NULL WHERE instance = ? AND structure_id = ?`,
				now.Unix(), instance, v.ID); err != nil {
				return err
			}
		}
		// Read what the re-keying works on before updating, so that no cursor is open while it runs.
		rows, err := tx.QueryContext(ctx, `SELECT structure_id, type, x, z FROM structures WHERE instance = ? AND hidden_since = ? ORDER BY structure_id`, instance, now.Unix())
		if err != nil {
			return err
		}
		hidden := []StructureSeen{}
		for rows.Next() {
			var v StructureSeen
			if err := rows.Scan(&v.ID, &v.Type, &v.X, &v.Z); err != nil {
				_ = rows.Close()
				return err
			}
			hidden = append(hidden, v)
		}
		if err := closeRows(rows); err != nil {
			return err
		}
		if len(hidden) == 0 {
			return nil
		}
		rows, err = tx.QueryContext(ctx, `SELECT structure_id FROM structures WHERE instance = ?`, instance)
		if err != nil {
			return err
		}
		taken := map[string]bool{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return err
			}
			taken[id] = true
		}
		if err := closeRows(rows); err != nil {
			return err
		}
		type rekey struct {
			dist     float64
			from, to string
			x, z     float64
		}
		var moves []rekey
		for _, h := range hidden {
			for _, v := range markers {
				if v.Type != h.Type || taken[v.ID] {
					continue
				}
				dx, dz := h.X-v.X, h.Z-v.Z
				if d := dx*dx + dz*dz; d <= rekeyDist*rekeyDist {
					moves = append(moves, rekey{dist: d, from: h.ID, to: v.ID, x: v.X, z: v.Z})
				}
			}
		}
		// The nearest marker goes to the nearest row; a marker serves one row only.
		slices.SortFunc(moves, func(a, b rekey) int {
			switch {
			case a.dist != b.dist:
				if a.dist < b.dist {
					return -1
				}
				return 1
			case a.from != b.from:
				return cmp.Compare(a.from, b.from)
			}
			return cmp.Compare(a.to, b.to)
		})
		done := map[string]bool{}
		for _, m := range moves {
			if done[m.from] || done[m.to] {
				continue
			}
			done[m.from], done[m.to] = true, true
			if _, err := tx.ExecContext(ctx, `UPDATE structures SET structure_id = ?, x = ?, z = ?, last_seen = ?, hidden_since = NULL
				WHERE instance = ? AND structure_id = ?`, m.to, m.x, m.z, now.Unix(), instance, m.from); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("moderation: sync structures: %w", err)
	}
	return nil
}

// ForgetStructures deletes the rows of an instance hidden before cutoff and returns how many.
func (s *Store) ForgetStructures(ctx context.Context, instance string, cutoff time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM structures WHERE instance = ? AND hidden_since IS NOT NULL AND hidden_since < ?`, instance, cutoff.Unix())
	if err != nil {
		return 0, fmt.Errorf("moderation: forget structures: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("moderation: forget structures: %w", err)
	}
	return n, nil
}
