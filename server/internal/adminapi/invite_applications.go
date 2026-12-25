package adminapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"skin-nexus/server/internal/accesslog"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/ratelimit"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

const submissionPath = "/internal/v1/invite-applications"
const receiptPath = "/api/v1/invite-applications/receipt"
const reviewPath = "/api/admin/v1/invite-applications"

var sourcePattern = regexp.MustCompile("^[a-z0-9-]{1,32}$")

func hexField(s string, n int) bool {
	if len(s) != n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func digestHex(raw []byte) string {
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func invitePrivate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		accesslog.SuppressCapture(r.Context())
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.URL.RawQuery != "" && r.Method == "POST" {
			badApplication(w)
			return
		}
		next(w, r)
	}
}

func badApplication(w http.ResponseWriter) {
	writeErrCode(w, 400, "Invalid application request", i18n.MsgBadBody)
}

func applicationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrApplicationConflict):
		writeErrCode(w, 409, "Application conflict or replay", i18n.MsgConflict)
	case errors.Is(err, store.ErrNotFound):
		writeErrCode(w, 404, "Not found", i18n.MsgInviteMissing)
	default:
		// A driver error may contain values. Never log the submitted payload or the receipt.
		writeErrCode(w, 503, "Application service unavailable", i18n.MsgUnavailable)
	}
}

func inviteBody(r *http.Request, v any) ([]byte, bool) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(raw) > 4096 || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return raw, d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func validText(s string, max int) bool {
	return s != "" && !strings.ContainsRune(s, 0) && utf8.RuneCountInString(s) <= max
}

// MountApplications keeps the machine and receipt routes separate from admin auth.
// Call the returned function during shutdown to release the limiter.
func (b *Backend) MountApplications(root *http.ServeMux, source, secret string) func() {
	lim := ratelimit.New(60, time.Minute, 0, 0)
	root.HandleFunc("POST "+receiptPath, invitePrivate(func(w http.ResponseWriter, r *http.Request) {
		if !lim.Allow("ip:" + ygg.ClientIP(r)) {
			writeErrCode(w, 429, "Too many requests", i18n.MsgRateLimited)
			return
		}
		var req struct {
			Token string `json:"token"`
		}
		if _, ok := inviteBody(r, &req); !ok || !hexField(req.Token, 64) {
			badApplication(w)
			return
		}
		hash := digestHex([]byte(req.Token))
		if !lim.Take("token:"+hash[:24], 12, time.Minute) {
			writeErrCode(w, 429, "Too many requests", i18n.MsgRateLimited)
			return
		}
		result, err := b.Store.ApplicationReceipt(r.Context(), hash)
		if err != nil {
			applicationError(w, err)
			return
		}
		if result.Code != "" {
			result.RegisterURL = siteurl.Page("register")
		}
		writeJSON(w, 200, result)
	}))
	key, _ := hex.DecodeString(secret)
	enabled := sourcePattern.MatchString(source) && hexField(secret, 64)
	root.HandleFunc("POST "+submissionPath, invitePrivate(func(w http.ResponseWriter, r *http.Request) {
		if !enabled {
			writeErrCode(w, 503, "Submission disabled", i18n.MsgUnavailable)
			return
		}
		if len(r.Header.Values("Cookie")) > 0 || len(r.Header.Values("X-Admin-Token")) > 0 || r.URL.EscapedPath() != submissionPath {
			writeErrCode(w, 403, "Machine requests only", i18n.MsgForbidden)
			return
		}
		var a store.ApplicationInput
		raw, ok := inviteBody(r, &a)
		if !ok {
			badApplication(w)
			return
		}
		ts := r.Header.Get("X-Invite-Time")
		stamp, err := strconv.ParseInt(ts, 10, 64)
		now := time.Now().Unix()
		nonce := r.Header.Get("X-Invite-Nonce")
		idem := r.Header.Get("Idempotency-Key")
		hash := digestHex(raw)
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(strings.Join([]string{source, ts, nonce, r.Method, submissionPath, idem, hash}, "\n")))
		sig := r.Header.Get("X-Invite-Signature")
		if err != nil || stamp < now-300 || stamp > now+300 ||
			r.Header.Get("X-Invite-Key") != source || !hexField(nonce, 32) || !hexField(idem, 32) ||
			!hmac.Equal([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil)))) {
			writeErrCode(w, 401, "Invalid signature", i18n.MsgUnauthorized)
			return
		}
		a.DisplayName = strings.TrimSpace(a.DisplayName)
		a.Email = strings.TrimSpace(a.Email)
		a.Reason = strings.TrimSpace(a.Reason)
		if !validText(a.DisplayName, 40) || !validText(a.Reason, 500) || !hexField(a.ReceiptHash, 64) {
			badApplication(w)
			return
		}
		if a.Email != "" {
			addr, e := mail.ParseAddress(a.Email)
			if e != nil || addr.Address != a.Email || len(a.Email) > 254 {
				badApplication(w)
				return
			}
		}
		if err := b.Store.ClaimInviteNonce(r.Context(), nonce); err != nil {
			applicationError(w, err)
			return
		}
		ref, err := b.Store.SubmitApplication(r.Context(), source, idem, hash, a)
		if err != nil {
			applicationError(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"ref": ref})
	}))
	return lim.Stop
}

func (b *Backend) mountReviews(mux *http.ServeMux) {
	review := func(w http.ResponseWriter, r *http.Request) {
		uid := actorUID(r)
		if uid <= 0 {
			writeErrCode(w, 403, "Admin session required", i18n.MsgWebSessionRequired)
			return
		}
		ref := r.PathValue("ref")
		if ref == "" {
			q := r.URL.Query()
			status := q.Get("status")
			switch status {
			case "", "pending", "approved", "rejected", "expired":
			default:
				badApplication(w)
				return
			}
			page, size := 1, 20
			if q.Has("page") {
				page, _ = strconv.Atoi(q.Get("page"))
			}
			if q.Has("perPage") {
				size, _ = strconv.Atoi(q.Get("perPage"))
			}
			if page < 1 || page > 1000000 || size < 1 || size > 100 {
				badApplication(w)
				return
			}
			items, total, err := b.Store.Applications(r.Context(), status, page, size)
			if err != nil {
				applicationError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": page, "perPage": size})
			return
		}
		if !hexField(ref, 16) {
			badApplication(w)
			return
		}
		if r.Method == "POST" {
			var req struct {
				Decision string `json:"decision"`
				Reason   string `json:"publicReason"`
			}
			_, ok := inviteBody(r, &req)
			req.Reason = strings.TrimSpace(req.Reason)
			if !ok || !(req.Decision == "approved" && req.Reason == "" || req.Decision == "rejected" && validText(req.Reason, 300)) {
				badApplication(w)
				return
			}
			if err := b.Store.DecideApplication(r.Context(), ref, req.Decision, req.Reason, uid); err != nil {
				applicationError(w, err)
				return
			}
		}
		a, err := b.Store.Application(r.Context(), ref)
		if err != nil {
			applicationError(w, err)
			return
		}
		writeJSON(w, 200, a)
	}
	mux.HandleFunc("GET /api/admin/v1/invite-applications", b.auth(review))
	mux.HandleFunc("GET /api/admin/v1/invite-applications/{ref}", b.auth(review))
	mux.HandleFunc("POST /api/admin/v1/invite-applications/{ref}/decision", b.auth(review))
}
