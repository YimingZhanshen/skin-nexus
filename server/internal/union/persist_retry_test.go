package union

import (
	"crypto/rsa"
	"errors"
	"testing"
)

func TestUnchangedPollRetriesOnlyFailedPersistence(t *testing.T) {
	key := genRSA(t, 2048)
	for _, manual := range []bool{false, true} {
		hub := newKeyHub(t, []*rsa.PrivateKey{key, key, key})
		s := newTestSigner(t, hub.URL, nil)
		wantVersion := "v1"
		if manual {
			wantVersion = "manual"
		}
		calls := 0
		s.OnKeyPersist = func(material, version string) error {
			calls++
			if material != privPEM(t, key) || version != wantVersion {
				t.Error("changed pair during retry", version)
			}
			if calls <= 2 {
				return errors.New("write unavailable")
			}
			return nil
		}
		if manual {
			if err := s.SetKey(privPEM(t, key), wantVersion); err == nil {
				t.Fatal("missing persistence error")
			}
		} else if changed, err := s.ForceRotation(t.Context()); !changed || err == nil {
			t.Fatal(changed, err)
		}
		before := s.cur.Load()
		budget := s.changes
		for i := range 3 {
			changed, err := s.ForceRotation(t.Context())
			if changed || (err != nil) != (i == 0) || s.cur.Load() != before || s.changes != budget || calls != min(i+2, 3) {
				t.Fatalf("manual=%v pass=%d: changed=%v err=%v attempts=%d", manual, i, changed, err, calls)
			}
		}
	}
}
