package store

import (
	"context"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/ygg"
)

// LookupProfiles fetches only the two fields in the bulk response. Each
// branch uses the same collation as PlayerByName. The ordinal preserves
// input order and distinct spellings even on accent-insensitive databases.
func (m *Mysql) LookupProfiles(ctx context.Context, names []string) ([]ygg.Player, error) {
	const batch = 64 // bound parameters and stay below SQLite's compound SELECT limit
	out := make([]ygg.Player, 0, len(names))
	for len(names) > 0 {
		n := min(batch, len(names))
		var query strings.Builder
		args := make([]any, n)
		for i, name := range names[:n] {
			if i > 0 {
				query.WriteString(" UNION ALL ")
			}
			query.WriteString("SELECT " + strconv.Itoa(i) + " AS input_pos, p.name, COALESCE(u.uuid,'') FROM players p LEFT JOIN uuid_map u ON u.player_id = p.id WHERE ")
			query.WriteString(m.db.Dialect().CIEquals("p.name"))
			args[i] = name
		}
		query.WriteString(" ORDER BY input_pos")
		rows, err := m.db.QueryContext(ctx, query.String(), args...)
		if err != nil {
			return nil, err
		}
		last := -1
		for rows.Next() {
			var pos int
			var p ygg.Player
			if err := rows.Scan(&pos, &p.Name, &p.UUID); err != nil {
				rows.Close()
				return nil, err
			}
			if pos != last {
				out = append(out, p)
				last = pos
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		names = names[n:]
	}
	return out, nil
}

// MatchLiveJoin scans newest first and stops at the first usable row.
// Recheck serverID byte-for-byte because some collations ignore case or
// trailing spaces. IP normalization remains the protocol layer's decision.
func (m *Mysql) MatchLiveJoin(ctx context.Context, uuid, serverID string, now time.Time, acceptIP func(string) bool) (ygg.JoinSession, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id,server_id,server_ip FROM ygg_join_sessions
 WHERE uuid=? AND server_id=? AND expires_at>? ORDER BY id DESC`, uuid, serverID, now)
	if err != nil {
		return ygg.JoinSession{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var j ygg.JoinSession
		if err := rows.Scan(&j.ID, &j.ServerID, &j.ServerIP); err != nil {
			return ygg.JoinSession{}, err
		}
		if j.ServerID == serverID && acceptIP(j.ServerIP) {
			j.UUID = uuid
			return j, nil
		}
	}
	if err := rows.Err(); err != nil {
		return ygg.JoinSession{}, err
	}
	return ygg.JoinSession{}, ygg.ErrSessionNotFound
}
