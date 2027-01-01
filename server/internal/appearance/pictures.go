package appearance

import (
	"context"

	"skin-nexus/server/internal/theme"
)

// activePack returns the active theme pack, or nil.
func (e *Engine) activePack(ctx context.Context) *theme.Theme {
	if e == nil || e.themes == nil {
		return nil
	}
	id := e.Settings(ctx).ActiveTheme
	if id == "" {
		return nil
	}
	t, err := e.themes.Get(id)
	if err != nil {
		return nil
	}
	return t
}

// LandingBackgrounds returns the active pack's landing pictures by sky.
func (e *Engine) LandingBackgrounds(ctx context.Context) map[string]string {
	if t := e.activePack(ctx); t != nil {
		return t.LandingBackgrounds()
	}
	return nil
}

// BrandLogo returns the active pack's topbar logo, "" for the built-in mark.
func (e *Engine) BrandLogo(ctx context.Context) string {
	if t := e.activePack(ctx); t != nil {
		return t.BrandLogo()
	}
	return ""
}
