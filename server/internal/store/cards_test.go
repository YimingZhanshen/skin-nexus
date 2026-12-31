package store

import "testing"

func TestPageProjections(t *testing.T) {
	s := openSQLiteStore(t)
	ctx := t.Context()
	if err := s.SetOption(ctx, "key", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetOption(ctx, "ignored", "other"); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetOptions(ctx, []string{"key", "missing"})
	if v, ok := got["key"]; err != nil || len(got) != 1 || !ok || v != "" {
		t.Fatalf("unexpected options %v %v", got, err)
	}
	uid, err := s.CreateUser(ctx, "demo@example.org", "demo", "x", 3, "")
	if err != nil {
		t.Fatal(err)
	}
	id, err := s.AddTexture(ctx, uid, "skin", hashOf("public"), "default", TextureMeta{Description: "pub", DetailMD: "long"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.AddTexturePrivate(ctx, uid, "skin", hashOf("private"), "default", TextureMeta{Description: "priv"}); err != nil {
		t.Fatal(err)
	}
	if users, players, textures, err := s.HomeCounts(ctx); err != nil || users != 1 || players != 0 || textures != 2 {
		t.Fatalf("counts %d %d %d %v", users, players, textures, err)
	}
	if cards, err := s.FeaturedCards(ctx); err != nil || len(cards) != 1 || cards[0].TID != id || !cards[0].Public {
		t.Fatalf("featured %+v %v", cards, err)
	}
	for _, o := range []SkinlibOpts{{CardsOnly: true, PublicOnly: true}, {OmitDetail: true}, {CardsOnly: true, PublicOnly: true, Keyword: "pub"}, {}} {
		rows, n, err := s.SkinlibList(ctx, o)
		if err != nil || len(rows) != 1 || n != 1 || rows[0].Name != "pub" || rows[0].Nickname != "demo" || rows[0].Hash != hashOf("public") || (rows[0].DetailMD == "") != (o.CardsOnly || o.OmitDetail) {
			t.Fatalf("list %+v %d %v", rows, n, err)
		}
	}
}
