package webapi

// Skinlib API — blessing SkinlibController parity surface for the public
// texture library page. Like = closet add (legacy semantics: the heart
// button on the old site writes user_closet, Texture.php:65 likers()).
// Visibility/filter/sort/paging live in store.SkinlibList.

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/avatargen"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/seo"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ugctext"
	"skin-nexus/server/internal/ygg"
)

// previewThumbURL is the small server-rendered skin preview. Capes have no body
// render, so callers must not ask for one. The URL shape — including the
// renderer version that busts the year-long immutable cache — lives in
// avatargen, where the panel and the detail page read the same one.
func previewThumbURL(tid int64) string { return avatargen.PreviewThumb(tid) }

// GET /api/v1/skinlib?filter=&keyword=&uploader=&sort=&page=
// Public endpoint: anonymous sees public textures only; the store layer
// applies visibility from the session (absent = anonymous).
func (b *Backend) handleSkinlibList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	uid, _ := b.currentUser(r) // 0 when anonymous — fine
	var admin bool
	if uid != 0 {
		perm, err := b.Store.UserPermission(r.Context(), uid)
		if err == nil && perm > 0 {
			admin = true
		}
	}
	page, _ := strconv.Atoi(q.Get("page"))
	uploader, _ := strconv.ParseInt(q.Get("uploader"), 10, 64)
	rows, total, err := b.Store.SkinlibList(r.Context(), store.SkinlibOpts{
		OmitDetail:  true,
		ViewerUID:   uid,
		ViewerAdmin: admin,
		Type:        q.Get("filter"),
		Keyword:     q.Get("keyword"),
		Uploader:    uploader,
		Sort:        q.Get("sort"),
		Page:        page,
	})
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		var uploadAt any
		if row.UploadAt.Valid {
			uploadAt = row.UploadAt.Time.UTC().Format("2006-01-02T15:04:05Z")
		}
		item := map[string]any{
			"tid":        row.TID,
			"name":       row.Name,
			"type":       row.Type,
			"model":      row.Model,
			"hash":       row.Hash,
			"public":     row.Public,
			"uploader":   row.UID,
			"nickname":   row.Nickname,
			"likes":      row.Likes,
			"liked":      row.Liked,
			"uploadAt":   uploadAt,
			"source":     row.Source,
			"sourceUrl":  row.SourceURL,
			"textureURL": b.textureURL(r.Context(), row.Hash, row.Type),
		}
		// Renderer version in the URL: previews are immutable-cached for a
		// year, so a rasterizer fix (e.g. HD-sheet sampling, v2) must change
		// the URL or browsers keep serving the old render.
		if row.Type == "skin" {
			item["previewURL"] = previewThumbURL(row.TID)
		}
		items = append(items, item)
	}
	perPage := 20
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": total, "page": max(1, page), "perPage": perPage,
	})
}

// POST /api/v1/skinlib/{tid}/like — add to closet (idempotent).
func (b *Backend) handleSkinlibLike(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	tid, perr := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if perr != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad tid", i18n.MsgTextureBadID)
		return
	}
	created, err := b.Store.AddClosetEntry(r.Context(), uid, tid, "")
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "texture not found", i18n.MsgTextureNotFound)
		return
	}
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	likes, _ := b.Store.ClosetLikes(r.Context(), tid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "created": created, "likes": likes})
}

// DELETE /api/v1/skinlib/{tid}/like — remove from closet (unlike).
func (b *Backend) handleSkinlibUnlike(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	tid, perr := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if perr != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad tid", i18n.MsgTextureBadID)
		return
	}
	if err := b.Store.RemoveClosetEntryByTID(r.Context(), uid, tid); errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not favourited yet", i18n.MsgLikeMissing)
		return
	} else if err != nil {
		writeInternal(r, w, err)
		return
	}
	likes, _ := b.Store.ClosetLikes(r.Context(), tid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "likes": likes})
}

// PATCH /api/v1/skinlib/{tid} — owner renames / toggles visibility
// (blessing SkinlibController rename + privacy).
func (b *Backend) handleSkinlibPatch(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	tid, perr := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if perr != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad tid", i18n.MsgTextureBadID)
		return
	}
	var req struct {
		Name      *string `json:"name"`
		Detail    *string `json:"detail"`
		Source    *string `json:"source"`
		SourceURL *string `json:"sourceUrl"`
		Public    *bool   `json:"public"`
		Model     *string `json:"model"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if req.Name != nil {
		*req.Name = ugctext.Visible(strings.TrimSpace(*req.Name))
		if len([]rune(*req.Name)) > 50 {
			writeErrCode(w, http.StatusBadRequest, "name is too long", i18n.MsgTooLong)
			return
		}
		// The naming rule guards the name, not the door it came through: without
		// this, a legal upload followed by a rename is a way around it.
		if *req.Name != "" {
			if re, _, _ := b.Store.GetOption(r.Context(), "texture_name_regexp"); re != "" {
				if rx, err := regexp.Compile(re); err == nil && !rx.MatchString(*req.Name) {
					writeErrCode(w, http.StatusBadRequest, "texture name breaks the site naming rule", account.CodeMetadata)
					return
				}
			}
		}
	}
	if req.Detail != nil {
		*req.Detail = ugctext.Visible(strings.TrimSpace(*req.Detail))
		if len([]rune(*req.Detail)) > 4000 {
			writeErrCode(w, http.StatusBadRequest, "description is limited to 4000 characters", i18n.MsgTooLong)
			return
		}
	}
	if req.Source != nil {
		*req.Source = strings.ToLower(strings.TrimSpace(*req.Source))
		switch *req.Source {
		case "", "original":
			if req.SourceURL != nil {
				*req.SourceURL = ""
			}
		case "derivative", "repost":
			if req.SourceURL == nil || strings.TrimSpace(*req.SourceURL) == "" {
				writeErrCode(w, http.StatusBadRequest, "reposts and derivative works need the original URL", account.CodeSourceURLReq)
				return
			}
			if !validSourceURL(*req.SourceURL) {
				writeErrCode(w, http.StatusBadRequest, "the original URL must be an http(s) link", account.CodeSourceURLBad)
				return
			}
		default:
			writeErrCode(w, http.StatusBadRequest, "texture source is not one of the allowed values", account.CodeSourceBad)
			return
		}
	}
	if req.SourceURL != nil {
		*req.SourceURL = strings.TrimSpace(*req.SourceURL)
		if len(*req.SourceURL) > 512 {
			writeErrCode(w, http.StatusBadRequest, "source URL is too long", i18n.MsgTooLong)
			return
		}
		// Validate the link itself, not only the derivative/repost pairing below:
		// the detail page renders source_url into an href, so a row whose
		// provenance says "original" must not be able to carry "javascript:…"
		// just because the provenance field was not part of this PATCH.
		if *req.SourceURL != "" && !validSourceURL(*req.SourceURL) {
			writeErrCode(w, http.StatusBadRequest, "the original URL must be an http(s) link", account.CodeSourceURLBad)
			return
		}
	}
	// Owner-scoped unless admin (admins may fix any row).
	owner := uid
	if perm, err := b.Store.UserPermission(r.Context(), uid); err == nil && perm > 0 {
		owner = 0
	}
	// Validate the resulting provenance even when only one of
	// source/sourceUrl is being edited.
	cur, curErr := b.Store.SkinlibOne(r.Context(), tid, uid, owner == 0)
	if curErr == nil {
		src := cur.Source
		srcURL := cur.SourceURL
		if req.Source != nil {
			src = *req.Source
		}
		if req.SourceURL != nil {
			srcURL = *req.SourceURL
		}
		if (src == "derivative" || src == "repost") && !validSourceURL(srcURL) {
			writeErrCode(w, http.StatusBadRequest, "reposts and derivative works need a valid original URL", account.CodeSourceURLBad)
			return
		}
	}
	patch := store.TextureMetaPatch{
		Name: req.Name, DetailMD: req.Detail, Source: req.Source, SourceURL: req.SourceURL, Public: req.Public,
	}
	if req.Model != nil {
		m := strings.TrimSpace(*req.Model)
		if m != "default" && m != "slim" {
			writeErrCode(w, http.StatusBadRequest, "arm model must be default or slim", account.CodeModelBad)
			return
		}
		patch.Model = &m
	}
	if err := b.Store.UpdateTextureMeta(r.Context(), tid, owner, patch); errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "texture not found", i18n.MsgTextureNotFound)
		return
	} else if errors.Is(err, store.ErrForbidden) {
		writeErrCode(w, http.StatusForbidden, "only the uploader may change this", i18n.MsgTextureNotOwner)
		return
	} else if errors.Is(err, store.ErrModerationBan) {
		writeErrCode(w, http.StatusForbidden, "this texture was ruled a violation and may not be made public", i18n.MsgTextureModeration)
		return
	} else if err != nil {
		writeInternal(r, w, err)
		return
	}
	// Visibility and arm model are moderation-relevant changes: without this
	// line the panel cannot tell a republished texture from one that never left
	// the library, nor who corrected a legacy skin.
	if req.Public != nil {
		event := "texture_make_private"
		if *req.Public {
			event = "texture_make_public"
		}
		b.Store.InsertAudit(r.Context(), uid, event, map[string]any{"tid": tid, "hash": cur.Hash})
		// The page's crawlability just changed in either direction — tell the
		// engines to re-check (IndexNow is best-effort, async, and off by default).
		b.indexNowPush(tid)
	}
	if patch.Model != nil {
		b.Store.InsertAudit(r.Context(), uid, "texture_model_update", map[string]any{
			"tid": tid, "hash": cur.Hash, "model": *patch.Model,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func validSourceURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 512 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// handleTextureDeleteSelf deletes the caller's own texture. ?force=1 unbinds the
// characters, closet entries and avatar that still point at it — the first
// attempt without it answers 409 with that list so the user sees what it costs.
func (b *Backend) handleTextureDeleteSelf(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	tid, err := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if err != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "texture id is not valid", i18n.MsgTextureBadID)
		return
	}
	force := r.URL.Query().Get("force") == "1"
	if aerr := b.Account.DeleteTexture(r.Context(), uid, tid, uid, force, "", account.CallMeta{IP: ygg.ClientIP(r)}); aerr != nil {
		writeAccountErr(w, aerr)
		return
	}
	b.indexNowPush(tid)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

var reportReasons = map[string]bool{
	"copyright": true, "sexual": true, "violence": true,
	"hate": true, "spam": true, "other": true,
}

func (b *Backend) handleTextureReport(w http.ResponseWriter, r *http.Request) {
	uid, err := b.currentUser(r)
	if err != nil {
		writeErrCode(w, http.StatusUnauthorized, "not logged in", i18n.MsgUnauthorized)
		return
	}
	tid, perr := strconv.ParseInt(r.PathValue("tid"), 10, 64)
	if perr != nil || tid <= 0 {
		writeErrCode(w, http.StatusBadRequest, "bad tid", i18n.MsgTextureBadID)
		return
	}
	var req struct {
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	req.Reason = strings.ToLower(strings.TrimSpace(req.Reason))
	req.Detail = strings.TrimSpace(req.Detail)
	if !reportReasons[req.Reason] {
		writeErrCode(w, http.StatusBadRequest, "report reason is not one of the allowed values", i18n.MsgInvalidValue)
		return
	}
	if len([]rune(req.Detail)) > 500 {
		writeErrCode(w, http.StatusBadRequest, "report note is limited to 500 characters", i18n.MsgTooLong)
		return
	}
	pub, err := b.Store.TextureIsPublic(r.Context(), tid)
	if err != nil || !pub {
		writeErrCode(w, http.StatusNotFound, "texture does not exist or is private", i18n.MsgTextureNotVisible)
		return
	}
	owner, err := b.Store.TextureOwner(r.Context(), tid)
	if err != nil {
		writeErrCode(w, http.StatusNotFound, "texture not found", i18n.MsgTextureNotFound)
		return
	}
	if owner == uid {
		writeErrCode(w, http.StatusBadRequest, "you cannot report your own texture", i18n.MsgReportSelf)
		return
	}
	since := time.Now().Add(-24 * time.Hour)
	if n, err := b.Store.CountReportsByUserSince(r.Context(), uid, since); err == nil && n >= 10 {
		writeErrCode(w, http.StatusTooManyRequests, "too many reports today, try again later", i18n.MsgReportQuota)
		return
	}
	if n, err := b.Store.CountReportsByTextureSince(r.Context(), tid, since); err == nil && n >= 50 {
		writeErrCode(w, http.StatusTooManyRequests, "this texture has too many reports today", i18n.MsgReportQuota)
		return
	}
	if _, err := b.Store.CreateReport(r.Context(), tid, uid, req.Reason, req.Detail); errors.Is(err, store.ErrDuplicateReport) {
		writeErrCode(w, http.StatusConflict, "you already reported this texture", i18n.MsgReportDuplicate)
		return
	} else if err != nil {
		writeLogged(r, w, http.StatusInternalServerError, i18n.MsgReportFailed, "could not submit the report", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true})
}

// indexNowPush records search-engine notifications for public detail pages
// that changed (publish / unpublish / delete). The dispatcher enqueues them in
// the submit ledger first and then attempts them on a bounded background
// goroutine; failures stay queued for the retry sweep, and nothing reaches the
// user.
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
