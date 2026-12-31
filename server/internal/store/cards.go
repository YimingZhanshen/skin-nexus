package store

import (
	"context"

	"skin-nexus/server/internal/dbx"
)

// HomeCounts counts all textures, including private rows, as before. The
// featured query below has different visibility and needs no paging total.
func (m *Mysql) HomeCounts(ctx context.Context) (users, players, textures int, err error) {
	err = m.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM users),
 (SELECT COUNT(*) FROM players),(SELECT COUNT(*) FROM textures)`).Scan(&users, &players, &textures)
	return
}

func (m *Mysql) FeaturedCards(ctx context.Context) ([]SkinlibRow, error) {
	return m.libraryCards(ctx, SkinlibOpts{PublicOnly: true, Page: 1, PerPage: 8, Sort: "likes"})
}

func (m *Mysql) libraryCards(ctx context.Context, opt SkinlibOpts) ([]SkinlibRow, error) {
	where, args := opt.where()
	order := "t.upload_at DESC, t.id DESC"
	if opt.Sort == "likes" {
		order = "(SELECT COUNT(*) FROM user_closet c WHERE c.texture_tid=t.id) DESC, " + order
	}
	rows, err := m.db.QueryContext(ctx, `SELECT t.id,COALESCE(t.description,''),t.type,t.hash,u.nickname
 FROM textures t JOIN users u ON u.id=t.uid WHERE `+where+" ORDER BY "+order+" LIMIT ? OFFSET ?", append(args, opt.PerPage, dbx.Offset(opt.Page, opt.PerPage))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SkinlibRow, 0, opt.PerPage)
	for rows.Next() {
		r := SkinlibRow{Public: true}
		if err := rows.Scan(&r.TID, &r.Name, &r.Type, &r.Hash, &r.Nickname); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
