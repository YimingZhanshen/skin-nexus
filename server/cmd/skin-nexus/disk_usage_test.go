package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestUsageIgnoresStagingAndHonorsCancellation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"published", ".texture-active", "nested/legacy"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte("data"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := textureDiskUsage(t.Context(), dir); n != 8 || err != nil {
		t.Fatal(n, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := textureDiskUsage(ctx, dir); err != context.Canceled {
		t.Fatal(err)
	}
}
