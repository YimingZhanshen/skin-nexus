package webapi

// captcha.go: the site's bot check on the three unauthenticated form doors
// (register, password login, forgot-password) — M4.
//
// Ordering is part of the contract: each handler calls checkCaptcha after
// decoding (and, for forgot-password, after the address-format check) and
// BEFORE the shared rate limiter, any hashing, or any DB write. A visitor who
// fails the check therefore never consumes a rate-limit slot or a password
// attempt; a provider outage answers 503 (fail-closed) instead of letting the
// request through.

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"skin-nexus/server/internal/captcha"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/ygg"
)

// captchaConfig resolves the saved captcha settings per request (option-first,
// defaults from captcha.Defaults) so a panel save takes effect immediately.
func (b *Backend) captchaConfig(ctx context.Context) captcha.Config {
	return captcha.Load(func(key string) (string, bool) {
		v, ok, err := b.Store.GetOption(ctx, key)
		return v, ok && err == nil
	})
}

// publicCaptcha is the site-config view of the captcha settings; nil when the
// check is off (the frontend then loads no third-party script at all).
func (b *Backend) publicCaptcha(ctx context.Context) map[string]interface{} {
	cfg := b.captchaConfig(ctx)
	if !captcha.Enabled(cfg) {
		return nil
	}
	return map[string]interface{}{
		"provider":  cfg.Provider,
		"site_key":  cfg.SiteKey,
		"invisible": cfg.Invisible,
	}
}

// checkCaptcha answers the response itself and returns false when the request
// must stop here; true means "proceed" (disabled, or token verified).
func (b *Backend) checkCaptcha(w http.ResponseWriter, r *http.Request) bool {
	cfg := b.captchaConfig(r.Context())
	if !captcha.Enabled(cfg) {
		return true
	}
	token := strings.TrimSpace(r.Header.Get("X-Captcha-Response"))
	if token == "" {
		writeErrCode(w, http.StatusBadRequest, "complete the captcha first", i18n.MsgCaptchaRequired)
		return false
	}
	res, err := captcha.Verify(r.Context(), cfg, token, ygg.ClientIP(r), captcha.HostnameOf(b.BaseURL))
	if err != nil {
		slog.Warn("captcha: verification unavailable", "provider", cfg.Provider, "category", string(captcha.Unavailable))
		writeErrCode(w, http.StatusServiceUnavailable, "captcha verification is unavailable, try again later", i18n.MsgCaptchaUnavailable)
		return false
	}
	switch res.Category {
	case captcha.OK:
		return true
	case captcha.Failed:
		slog.Warn("captcha: verification failed", "provider", cfg.Provider, "category", string(res.Category),
			"code", res.ProviderCode, "hostname", res.Hostname)
		writeErrCode(w, http.StatusForbidden, "captcha verification failed, try again", i18n.MsgCaptchaFailed)
	default:
		slog.Warn("captcha: verification unavailable", "provider", cfg.Provider, "category", string(res.Category), "code", res.ProviderCode)
		writeErrCode(w, http.StatusServiceUnavailable, "captcha verification is unavailable, try again later", i18n.MsgCaptchaUnavailable)
	}
	return false
}
