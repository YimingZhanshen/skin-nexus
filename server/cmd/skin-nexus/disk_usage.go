package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// File.ReadDir avoids the full, sorted list that WalkDir retains in a
// flat, content-addressed directory. Never count an in-flight upload.
func textureDiskUsage(ctx context.Context, dir string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	f, err := os.Open(dir)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var total int64
	for {
		entries, readErr := f.ReadDir(256)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			if entry.IsDir() {
				n, err := textureDiskUsage(ctx, filepath.Join(dir, entry.Name()))
				if err != nil {
					return 0, err
				}
				total += n
			} else if !strings.HasPrefix(entry.Name(), ".texture-") {
				if info, err := entry.Info(); err == nil {
					total += info.Size()
				}
			}
		}
		if readErr == io.EOF {
			return total, nil
		}
		if readErr != nil {
			return 0, readErr
		}
	}
}
