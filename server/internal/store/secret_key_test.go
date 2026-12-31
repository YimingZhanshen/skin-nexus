package store

import (
	"errors"
	"testing"
)

func TestSecretKeyCaseAndLegacy(t *testing.T) {
	testSecretKeyCaseAndLegacy(t, openSQLiteStore(t))
}

func testSecretKeyCaseAndLegacy(t *testing.T, s *Mysql) {
	t.Helper()
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO plugin_secrets(plugin,k,ciphertext,nonce,key_version,updated_at) VALUES(?,?,?,?,?,?)`, "case", "Token", []byte{1}, make([]byte, 12), 1, s.now()); err != nil {
		t.Fatal(err)
	}
	check := func(key string, want byte) {
		t.Helper()
		v, err := s.GetPluginSecret(ctx, "case", key)
		if want == 0 {
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("%s: unwanted match %v", key, err)
			}
		} else if err != nil || len(v.Ciphertext) != 1 || v.Ciphertext[0] != want {
			t.Fatalf("%s: wrong ciphertext %v", key, err)
		}
	}
	check("Token", 1)
	check("token", 0)
	for i, key := range []string{"token", "Token"} {
		if err := s.SetPluginSecret(ctx, "case", key, PluginSecret{Ciphertext: []byte{byte(i + 2)}, Nonce: make([]byte, 12)}); err != nil {
			t.Fatal(err)
		}
		check("token", 2)
		if i == 0 {
			check("Token", 1)
		}
	}
	check("Token", 3)
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM plugin_secrets WHERE plugin=?", "case").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if err := s.DeletePluginSecret(ctx, "case", "Token"); err != nil {
		t.Fatal(err)
	}
	check("Token", 0)
	check("token", 2)
}
