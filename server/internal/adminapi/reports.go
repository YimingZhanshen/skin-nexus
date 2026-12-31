package adminapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/avatargen"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/seo"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

// indexNowPush records search-engine notifications for the detail pages the
// admin strike and delete paths removed from the public library — the same
// ledger-first path and canonical `?hl=` form as the owner-side flips in webapi.
func (b *Backend) indexNowPush(tids ...int64) {
	if b.IndexNow == nil || len(tids) == 0 {
		return
	}
	base := strings.TrimRight(siteurl.Get(), "/")
	urls := make([]string, 0, len(tids))
	for _, tid := range tids {
		urls = append(urls, seo.XDefaultLocaleURL(base+"/skinlib/"+strconv.FormatInt(tid, 10)))
	}
	b.IndexNow.PushAsync(urls)
}

// previewThumb is the server-rendered body view with the renderer's version
// stamp, matching the player-facing lists (webapi's previewThumbURL) so both
// surfaces invalidate together after a rasterizer change.
func previewThumb(tid int64) string {
	return "/preview/" + strconv.FormatInt(tid, 10) + "?v=" + avatargen.RenderVersion + "&small=1"
}

type reportView struct {
	ID          int64  `json:"id"`
	TextureID   int64  `json:"textureId"`
	TextureName string `json:"textureName"`
	TextureType string `json:"textureType"`
	// PreviewURL is built here rather than in the page: the version stamp is the
	// renderer's, and a literal in the SPA would keep pointing at a stale cached
	// image after every rasterizer bump.
	PreviewURL string `json:"previewURL,omitempty"`
	Uploader   string `json:"uploader"`
	Reporter   string `json:"reporter"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail,omitempty"`
	Status     string `json:"status"`
	Public     bool   `json:"public"`
	Moderation string `json:"moderation,omitempty"`
	CreatedAt  string `json:"createdAt"`
	HandledAt  string `json:"handledAt,omitempty"`
}

func reportToView(r store.ReportRow) reportView {
	v := reportView{
		ID: r.ID, TextureID: r.TextureID, TextureName: r.TextureName,
		TextureType: r.TextureType, Uploader: r.Uploader, Reporter: r.Reporter,
		Reason: r.Reason, Detail: r.Detail, Status: r.Status, Public: r.Public,
		Moderation: r.Moderation,
		CreatedAt:  r.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if r.TextureType == "skin" {
		v.PreviewURL = previewThumb(r.TextureID)
	}
	if r.HandledAt.Valid {
		v.HandledAt = r.HandledAt.Time.UTC().Format("2006-01-02T15:04:05Z")
	}
	return v
}

func (b *Backend) handleReportsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	perPage, _ := strconv.Atoi(q.Get("perPage"))
	rows, total, err := b.Store.ListReports(r.Context(), store.ReportOpts{
		Status: strings.TrimSpace(q.Get("status")), Page: page, PerPage: perPage,
	})
	if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "reports query failed", i18n.MsgInternal)
		return
	}
	out := make([]reportView, 0, len(rows))
	for _, row := range rows {
		out = append(out, reportToView(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"reports": out, "total": total, "page": max(1, page)})
}

func (b *Backend) handleReportResolve(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad report id", i18n.MsgBadID)
		return
	}
	var body struct {
		Action string `json:"action"`
		// Optional. The panel asks for one before it dismisses a report; it is
		// kept in the audit entry, next to who decided and when.
		Reason string `json:"reason"`
	}
	if err := jsonDecode(r, &body); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if r := []rune(reason); len(r) > 500 {
		reason = string(r[:500])
	}
	row, err := b.Store.GetReport(r.Context(), id)
	if err != nil {
		writeErrCode(w, http.StatusNotFound, "report not found", i18n.MsgReportNotFound)
		return
	}
	handledBy := actorUID(r)
	switch body.Action {
	case "resolve", "dismiss":
		status := "resolved"
		if body.Action == "dismiss" {
			status = "dismissed"
		}
		if err := b.Store.ResolveReport(r.Context(), id, status, handledBy); err != nil {
			writeErrCode(w, http.StatusConflict, "report already handled", i18n.MsgAlreadyDone)
			return
		}
		event := "texture_report_resolve"
		if status == "dismissed" {
			event = "texture_report_dismiss"
		}
		detail := map[string]any{"report": row.ID, "texture": row.TextureID}
		if reason != "" {
			detail["reason"] = reason
		}
		b.Store.InsertAudit(r.Context(), handledBy, event, detail)
		kind := store.NotifReportResolved
		if status == "dismissed" {
			kind = store.NotifReportDismissed
		}
		b.notifyTextureOwner(r.Context(), kind, row.TextureID)
	case "hide":
		if err := b.Store.StrikeTexture(r.Context(), row.TextureID, id, handledBy); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeErrCode(w, http.StatusConflict, "report already handled", i18n.MsgAlreadyDone)
				return
			}
			writeErrCode(w, http.StatusInternalServerError, "hide texture failed", i18n.MsgInternal)
			return
		}
		b.Store.InsertAudit(r.Context(), handledBy, "texture_report_hide", map[string]any{
			"report": row.ID, "texture": row.TextureID, "moderation": "violation",
		})
		b.notifyTextureOwner(r.Context(), store.NotifTextureHidden, row.TextureID)
	default:
		writeErrCode(w, http.StatusBadRequest, "action must be resolve|dismiss|hide", i18n.MsgUnknownAction)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleTextureStrike is the verdict an operator reaches on their own — a
// banned skin spotted in the library, with no player having reported it. The
// only way to strike before this was to wait for a report, so the library view
// could show something that should not be there and offer no action but delete,
// which is the irreversible one. Same store call the report queue uses, so the
// verdict, the un-publishing and the tombstone behaviour cannot drift apart.
func (b *Backend) handleTextureStrike(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad texture id", i18n.MsgTextureBadID)
		return
	}
	handledBy := actorUID(r)
	if err := b.Store.StrikeTexture(r.Context(), tid, 0, handledBy); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "texture not found", i18n.MsgTextureNotFound)
			return
		}
		writeErrCode(w, http.StatusInternalServerError, "strike texture failed", i18n.MsgInternal)
		return
	}
	b.Store.InsertAudit(r.Context(), handledBy, "texture_strike", map[string]any{"texture": tid})
	b.notifyTextureOwner(r.Context(), store.NotifTextureHidden, tid)
	b.indexNowPush(tid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleTextureModeration lifts a violation verdict. Lifting restores the
// right to publish, not the publication itself — the owner decides that.
func (b *Backend) handleTextureModeration(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad texture id", i18n.MsgTextureBadID)
		return
	}
	var body struct {
		Moderation string `json:"moderation"`
	}
	if err := jsonDecode(r, &body); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if body.Moderation != "" {
		writeErrCode(w, http.StatusBadRequest, "only an empty moderation value can be set here", i18n.MsgInvalidValue)
		return
	}
	handledBy := actorUID(r)
	if err := b.Store.LiftTextureModeration(r.Context(), tid); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "texture not found", i18n.MsgTextureNotFound)
			return
		}
		writeErrCode(w, http.StatusInternalServerError, "moderation update failed", i18n.MsgInternal)
		return
	}
	b.Store.InsertAudit(r.Context(), handledBy, "texture_moderation_lift", map[string]any{"texture": tid})
	b.notifyTextureOwner(r.Context(), store.NotifModerationLifted, tid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleTextureDelete removes a texture for good: row, evidence copy, and the
// file when nothing else shares the content address. ?force=1 unbinds the
// characters/closet/avatar that still refer to it; without it the answer is 409
// naming them.
func (b *Backend) handleTextureDelete(w http.ResponseWriter, r *http.Request) {
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad texture id", i18n.MsgTextureBadID)
		return
	}
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	if len([]rune(reason)) > 500 {
		writeErrCode(w, http.StatusBadRequest, "reason too long", i18n.MsgTooLong)
		return
	}
	force := r.URL.Query().Get("force") == "1"
	if b.Account == nil {
		writeErrCode(w, http.StatusInternalServerError, "texture service unavailable", i18n.MsgUnavailable)
		return
	}
	aerr := b.Account.DeleteTexture(r.Context(), actorUID(r), tid, 0, force, reason, account.CallMeta{IP: ygg.ClientIP(r)})
	if aerr == nil {
		b.indexNowPush(tid)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	writeAccountErr(w, aerr)
}
