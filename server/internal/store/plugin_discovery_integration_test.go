//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Exercise the real transaction isolation and column types on every engine.
// The first enablement has no option row to lock before the writer commits.
func TestIntegrationPluginDiscoveryLocks(t *testing.T) {
	writer := openTestStore(t)
	reader, err := Open("", os.Getenv("SKIN_TEST_DSN"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const name = "inventory"
	id := strings.Repeat("7", 32)
	if err := writer.CreateInstallTx(ctx, InstallTxRecord{ID: id, Plugin: name, Kind: "activate", State: "verifying"}); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"activation", "configuration"} {
		done := make(chan error, 1)
		err := writer.DBX().InTransaction(ctx, func(tx context.Context) error {
			if phase == "activation" {
				// Neither row exists yet. A locking lookup of a missing
				// option or metadata row alone cannot settle this on PostgreSQL.
				if err := writer.UpsertPluginMeta(tx, PluginMeta{Name: name, Version: "1", State: "enabled",
					Manifest: []byte(`{"config":{"schema":{"minimum":1e-3}}}`), Config: []byte(`{"label":"old"}`)}); err != nil {
					return err
				}
				if err := writer.SetOption(tx, "plugin_enabled:"+name, "1"); err != nil {
					return err
				}
				if err := writer.UpdateInstallTx(tx, id, "loaded", ""); err != nil {
					return err
				}
			} else if err := writer.SetPluginConfig(tx, name, []byte(`{"label":"saved"}`)); err != nil {
				return err
			}
			go func() {
				if phase == "activation" {
					names, err := reader.ListEnabledPlugins(ctx)
					if err == nil && !slices.Contains(names, name) {
						err = errors.New("missed committed option")
					}
					if err == nil {
						meta, readErr := reader.GetPluginMeta(ctx, name)
						var manifest struct {
							Config struct{ Schema struct{ Minimum float64 } }
						}
						if readErr != nil || meta.State != "enabled" || json.Unmarshal(meta.Manifest, &manifest) != nil || manifest.Config.Schema.Minimum != 0.001 {
							err = errors.Join(errors.New("missed committed metadata"), readErr)
						} else {
							t.Logf("stored numeric fixture: %s", meta.Manifest)
						}
					}
					done <- err
					return
				}
				done <- reader.DBX().InTransaction(ctx, func(snapshot context.Context) error {
					meta, err := reader.GetPluginMeta(snapshot, name)
					if err != nil {
						return err
					}
					var values struct{ Label string }
					if err := json.Unmarshal(meta.Config, &values); err != nil {
						return err
					}
					if values.Label != "saved" {
						return errors.New("read stale configuration")
					}
					return nil
				})
			}()
			// Release the writer only once the independent pool is in use.
			for reader.DB().Stats().InUse == 0 {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case err := <-done:
					return errors.Join(errors.New("read escaped the pending write"), err)
				case <-time.After(time.Millisecond):
				}
			}
			select {
			case err := <-done:
				return errors.Join(errors.New("read did not wait for commit"), err)
			case <-time.After(25 * time.Millisecond):
				return nil
			}
		})
		if err != nil {
			t.Fatal(phase, err)
		}
		if err := <-done; err != nil {
			t.Fatal(phase, err)
		}
	}
}
