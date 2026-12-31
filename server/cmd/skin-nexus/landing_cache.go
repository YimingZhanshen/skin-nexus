package main

// landing_cache.go — the landing page's aggregate stats (three COUNTs plus the
// likes-ordered featured library) are decorative and were recomputed on every
// request; S23 measured the likes query sorting the whole public library per
// hit. A short TTL with single-flight turns that into one computation per
// window. On a fetch failure the last good numbers are served: a blank landing
// page is worse than minute-old counts.

import (
	"context"
	"time"

	"skin-nexus/server/internal/pagecache"
)

// landingStatsTTL is a var so tests can shrink the window.
var landingStatsTTL = 60 * time.Second

type landingStats struct {
	Users    int
	Players  int
	Textures int
	Featured []landingTexture
}

type landingStatsCache struct {
	cache pagecache.Cache[landingStats]
}

func (c *landingStatsCache) get(ctx context.Context, fetch func(context.Context) (landingStats, error)) (landingStats, error) {
	return c.cache.Get(ctx, landingStatsTTL, fetch)
}
