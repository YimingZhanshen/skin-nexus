package adminapi

// captchatest.go: the settings panel's "test captcha" action (M4).
//
// It runs the very same captcha.Verify call the player endpoints run, against
// the saved settings, and answers with the classification: ok, failed (the
// token or hostname was rejected) or unavailable (transport, provider outage,
// or the station's own keys refused). An operator can therefore tell a bad key
// from a bad token from an unreachable provider without reading the server log.
// Nothing is audited: the result is a diagnostic, not a state change. The log
// line carries the provider and the category only — never the token or secret.

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"skin-nexus/server/internal/captcha"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/ygg"
)

// captchaConfig resolves the saved captcha settings: the panel and the player
// surface read the same option keys with the same defaults.
func (b *Backend) captchaConfig(ctx context.Context) captcha.Config {
	return captcha.Load(func(key string) (string, bool) {
		v, ok, err := b.Store.GetOption(ctx, key)
		return v, ok && err == nil
	})
}

// handleCaptchaTest: POST /api/admin/v1/captcha/test {token}.
func (b *Backend) handleCaptchaTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	cfg := b.captchaConfig(r.Context())
	if !captcha.Enabled(cfg) {
		writeErrCode(w, http.StatusConflict, "choose a provider and save both keys first", i18n.MsgCaptchaNotConfigured)
		return
	}
	token := strings.TrimSpace(req.Token)
	if token == "" {
		writeErrCode(w, http.StatusBadRequest, "complete the captcha first", i18n.MsgCaptchaRequired)
		return
	}
	res, err := captcha.Verify(r.Context(), cfg, token, ygg.ClientIP(r), captcha.HostnameOf(b.BaseURL))
	if err != nil {
		slog.Warn("admin captcha-test", "uid", actorUID(r), "provider", cfg.Provider, "error", err)
		writeErrCode(w, http.StatusServiceUnavailable, "captcha verification is unavailable", i18n.MsgCaptchaUnavailable)
		return
	}
	slog.Info("admin captcha-test", "uid", actorUID(r), "provider", cfg.Provider, "category", res.Category, "code", res.ProviderCode)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            res.Category == captcha.OK,
		"category":      string(res.Category),
		"provider_code": res.ProviderCode,
		"hostname":      res.Hostname,
	})
}
