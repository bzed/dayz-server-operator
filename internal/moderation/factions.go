// SPDX-FileCopyrightText: 2026 Bernd Zeimetz <bernd@bzed.de>
// SPDX-License-Identifier: AGPL-3.0-or-later

package moderation

import (
	"context"
	"fmt"
	"time"
)

const maxFaction = 64

// FactionSeen is the last Expansion faction a player was seen with on one instance ("" for none).
type FactionSeen struct {
	Instance, Faction string
	SeenAt            time.Time
}

// SeenFaction records the faction a player was seen with. A Steam ID that is not one is ignored (the mod's
// report is untrusted); the faction is cut to 64 bytes.
func (s *Store) SeenFaction(ctx context.Context, instance, steamID, faction string, now time.Time) error {
	if !ValidSteamID(steamID) {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO player_factions (instance, steam_id, faction, seen_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (instance, steam_id) DO UPDATE SET seen_at = CASE WHEN faction = excluded.faction THEN seen_at ELSE excluded.seen_at END,
			faction = excluded.faction`,
		instance, steamID, clip(faction, maxFaction), now.Unix()); err != nil {
		return fmt.Errorf("moderation: seen faction: %w", err)
	}
	return nil
}

// Factions returns the last faction of a player per instance, ordered by instance.
func (s *Store) Factions(ctx context.Context, steamID string) ([]FactionSeen, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT instance, faction, seen_at FROM player_factions WHERE steam_id = ? ORDER BY instance`, steamID)
	if err != nil {
		return nil, fmt.Errorf("moderation: factions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []FactionSeen
	for rows.Next() {
		var f FactionSeen
		var at int64
		if err := rows.Scan(&f.Instance, &f.Faction, &at); err != nil {
			return nil, fmt.Errorf("moderation: factions: %w", err)
		}
		f.SeenAt = time.Unix(at, 0).UTC()
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("moderation: factions: %w", err)
	}
	return out, nil
}
