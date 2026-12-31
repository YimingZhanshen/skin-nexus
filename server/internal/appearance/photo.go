package appearance

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"skin-nexus/server/internal/maint"
	"skin-nexus/server/internal/theme"
)

const maxPhotoURLBytes = 1000

// GroupPhoto is the public configuration of the group-photo page.
type GroupPhoto struct {
	Scenes []theme.PhotoScene `json:"scenes"`
}

// photoSkyNames maps what an operator may type to the keys the page uses. The
// Chinese names are the ones on the sky picker.
var photoSkyNames = map[string]string{
	"": "any", "any": "any", "day": "day", "dusk": "dusk", "rain": "rain", "night": "night",
	"晴日": "day", "傍晚": "dusk", "雨天": "rain", "晴夜": "night",
}

// SceneLineError is a setting the admin has to fix, and the line it is on.
type SceneLineError struct {
	Line   int
	Reason string
}

func (e *SceneLineError) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Reason) }

func lineErr(n int, format string, args ...any) error {
	return &SceneLineError{Line: n, Reason: fmt.Sprintf(format, args...)}
}

// ParsePhotoScenes reads the site setting: one picture per line,
//
//	name | image address | sky (optional)
//
// Lines with the same name are one scene under different skies. The full-width
// bar counts too: it is what a Chinese input method types.
func ParsePhotoScenes(text string) ([]theme.PhotoScene, error) {
	var out []theme.PhotoScene
	index := map[string]int{}
	n := 0
	for line := range strings.Lines(strings.ReplaceAll(text, "｜", "|")) {
		n++
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) < 2 || len(parts) > 3 {
			return nil, lineErr(n, "write it as name | image address | sky")
		}
		if !validPhotoURL(parts[1]) {
			return nil, lineErr(n, "the image address must be http(s) or start with /")
		}
		typed := ""
		if len(parts) == 3 {
			typed = strings.ToLower(parts[2])
		}
		sky, ok := photoSkyNames[typed]
		if !ok {
			return nil, lineErr(n, "the sky must be day, dusk, rain or night")
		}
		i, seen := index[parts[0]]
		if !seen {
			if len(out) == theme.MaxPhotoScenes {
				return nil, lineErr(n, "at most %d scenes", theme.MaxPhotoScenes)
			}
			i = len(out)
			index[parts[0]] = i
			out = append(out, theme.PhotoScene{Name: parts[0], Images: map[string]string{}})
		}
		if _, dup := out[i].Images[sky]; dup {
			return nil, lineErr(n, "%s already has a picture for that sky", parts[0])
		}
		out[i].Images[sky] = parts[1]
		if err := theme.CheckPhotoScene(out[i]); err != nil {
			return nil, lineErr(n, "%v", err)
		}
	}
	return out, nil
}

// validPhotoURL admits what an <img> may load: an absolute http(s) address or
// a path on this site. "//host" and "/\host" look like paths and are not.
func validPhotoURL(raw string) bool {
	if raw == "" || len(raw) > maxPhotoURLBytes || strings.ContainsAny(raw, "\\ \t\"'<>") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme == "" && u.Host == "" {
		return strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//")
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// GroupPhotoEnabled reads the switch. Off unless an administrator turned it on.
func (e *Engine) GroupPhotoEnabled(ctx context.Context) bool {
	v, _, err := e.opts.GetOption(ctx, "group_photo_enabled")
	return err == nil && maint.Truthy(v)
}

// GroupPhoto returns the page's configuration, or nil while it is switched
// off. The site's own scenes come first, then the active pack's; with neither
// the page falls back to the drawn landscape every page already has.
func (e *Engine) GroupPhoto(ctx context.Context) *GroupPhoto {
	if !e.GroupPhotoEnabled(ctx) {
		return nil
	}
	gp := &GroupPhoto{Scenes: []theme.PhotoScene{}}
	if raw, _, err := e.opts.GetOption(ctx, "group_photo_scenes"); err == nil {
		// Checked when it was saved. A row edited by hand that no longer parses
		// costs the site its own scenes, not the page.
		if scenes, err := ParsePhotoScenes(raw); err == nil {
			gp.Scenes = append(gp.Scenes, scenes...)
		}
	}
	if s := e.Settings(ctx); s.ActiveTheme != "" {
		if t, err := e.themes.Get(s.ActiveTheme); err == nil {
			gp.Scenes = append(gp.Scenes, t.PhotoScenes()...)
		}
	}
	return gp
}
