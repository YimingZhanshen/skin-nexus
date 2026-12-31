//go:build integration

package store

import (
	"errors"
	"testing"
	"time"

	"skin-nexus/server/internal/jobs"
)

func TestIntegrationPurgePluginData(t *testing.T) {
	s := openTestStore(t)
	q := jobs.New(s.DBX())
	ctx := t.Context()
	for _, name := range []string{"sample", "sample-other"} {
		if err := s.UpsertPluginMeta(ctx, PluginMeta{Name: name, Version: "1.0.0", HookAPI: 2, Config: []byte(`{"title":"before"}`)}); err != nil {
			t.Fatal(err)
		}
		if err := s.SetOption(ctx, "plugin_enabled:"+name, "1"); err != nil {
			t.Fatal(err)
		}
		if err := q.Create(ctx, jobs.Job{ID: name, Plugin: name, Handler: "work", State: "queued", OwnerUID: 1, Payload: []byte("{}")}); err != nil {
			t.Fatal(err)
		}
	}
	j, err := q.Claim(ctx, "worker", time.Now(), 90*time.Second)
	if err != nil || j == nil {
		t.Fatal("missing claim", err)
	}
	other := "sample"
	if j.Plugin == other {
		other = "sample-other"
	}
	if err := s.DeletePluginData(ctx, j.Plugin); err != nil {
		t.Fatal(err)
	}
	if err := q.Requeue(ctx, j.ID, "worker"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Get(ctx, j.ID); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatal("lease survived purge", err)
	}
	if _, err := s.GetPluginMeta(ctx, j.Plugin); !errors.Is(err, ErrNotFound) {
		t.Fatal("metadata survived purge", err)
	}
	if _, ok, err := s.GetOption(ctx, "plugin_enabled:"+j.Plugin); err != nil || ok {
		t.Fatal("enabled flag survived purge", err)
	}
	if v, err := q.Get(ctx, other); err != nil || v.State != "queued" {
		t.Fatal("unrelated job modified", err)
	}
	if _, err := s.GetPluginMeta(ctx, other); err != nil {
		t.Fatal("unrelated plugin modified", err)
	}
}
