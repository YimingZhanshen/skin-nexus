package adminapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"skin-nexus/server/internal/account"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

// Admin player management (B3, blessing 玩家管理 parity): list / rename /
// re-home / texture swap / delete. All writes audit-attributed; destructive
// actions are confirm-gated in the frontend.

// OnPlayerDeleted fires after a successful admin player deletion with the
// (uuid, name) pair captured BEFORE the transactional delete — main wires
// the best-effort union hub announcement (same semantics as OnUserDeleted).
type OnPlayerDeletedHook func(uuid, name string)

// uidExists is a minimal target-user check for the owner change.
func (b *Backend) uidExists(r *http.Request, uid int64) bool {
	_, err := b.Store.UserPermission(r.Context(), uid)
	return err == nil
}

// pidParam reads the {pid} the four player routes bind. It is deliberately not
// idParam (which reads "id"): the routes and the readers once disagreed, every
// PathValue answered "", and rename / owner / textures / delete all failed with
// bad id. internal/adminapi/routeparams_test.go keeps the two in sync.
func pidParam(r *http.Request) (int64, bool) {
	pid, err := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	return pid, err == nil && pid > 0
}

// GET /api/admin/v1/players?q=&page=&uid= — paged player list (PID / name /
// owner / UUID / texture hashes for thumbnail previews / updated time).
func (b *Backend) handleAdminPlayers(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	uidFilter, _ := strconv.ParseInt(r.URL.Query().Get("uid"), 10, 64)
	rows, total, err := b.Store.AdminPlayers(r.Context(), r.URL.Query().Get("q"), uidFilter, page, 50)
	if err != nil {
		writeInternal(r, w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"players": rows, "total": total, "page": page})
}

// PUT /api/admin/v1/players/{pid}/name {name} — rename. UUID ZERO-DRIFT:
// the store method never touches uuid_map.uuid, only the name columns.
func (b *Backend) handleAdminPlayerRename(w http.ResponseWriter, r *http.Request) {
	pid, ok := pidParam(r)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "bad id", i18n.MsgBadID)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	// Same configurable rule group as user-side creation (blessing parity;
	// legacy imported names are never re-validated).
	if err := b.Store.ValidatePlayerName(r.Context(), req.Name); err != nil {
		writeDomain(w, http.StatusBadRequest, err, i18n.MsgPlayerNameRuleBad)
		return
	}
	before, err := b.Store.PlayerByID(r.Context(), pid)
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "player not found", account.CodeNotFound)
		return
	} else if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "db error", i18n.MsgInternal)
		return
	}
	if b.plugins != nil && b.plugins.Host != nil {
		if err := b.plugins.Host.CheckGuard(r.Context(), "player.rename.check", plugin.EventPayload{
			UserID: before.UID, PlayerID: pid, PlayerName: req.Name, IP: ygg.ClientIP(r),
			Data: map[string]any{"oldName": before.Name},
		}); err != nil {
			writeDomain(w, http.StatusForbidden, err, account.CodeForbidden)
			return
		}
	}
	write, published := store.OrderProfileCommit(r.Context())
	defer published()
	rename, err := b.Store.RenameOwnedPlayerReturningProfile(write, pid, before.UID, before.Name, req.Name)
	if errors.Is(err, store.ErrPlayerNameChanged) {
		writeErrCode(w, http.StatusConflict, "player name changed, retry the rename", i18n.MsgConflict)
		return
	}
	if errors.Is(err, store.ErrDuplicate) {
		writeErrCode(w, http.StatusConflict, "player name already taken", account.CodeNameTaken)
		return
	} else if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "player not found", account.CodeNotFound)
		return
	} else if errors.Is(err, store.ErrPlayerUUIDDrift) {
		writeErrCode(w, http.StatusInternalServerError, "UUID drift guard: the rename failed the zero-drift check", i18n.MsgPlayerUUIDDrift)
		return
	} else if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "rename failed", i18n.MsgInternal)
		return
	}
	after := rename.Player
	if b.OnPlayerRenamed != nil && after.UUID != "" {
		b.OnPlayerRenamed(after.UUID, after.Name)
	}
	published()
	if b.plugins != nil && b.plugins.Host != nil {
		// Admin panel renames are the same player.renamed event as the user
		// path (account.Service.RenamePlayer): plugins must not miss a rename
		// just because an administrator performed it.
		b.plugins.Host.EmitEvent(r.Context(), "player.renamed", plugin.EventPayload{
			UserID: before.UID, PlayerID: pid, PlayerName: after.Name, IP: ygg.ClientIP(r),
			Data: map[string]any{"oldName": rename.PreviousName},
		})
	}
	b.Store.InsertAudit(r.Context(), actorUID(r), "admin_player_rename",
		map[string]any{"pid": pid, "from": rename.PreviousName, "to": after.Name, "uuid": after.UUID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "uuid": after.UUID})
}

// PUT /api/admin/v1/players/{pid}/owner {uid} — re-home a character. The
// old owner's ygg tokens are revoked (their launcher selection pointed
// here); the new owner must exist.
func (b *Backend) handleAdminPlayerOwner(w http.ResponseWriter, r *http.Request) {
	pid, ok := pidParam(r)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "bad id", i18n.MsgBadID)
		return
	}
	var req struct {
		UID int64 `json:"uid"`
	}
	if err := jsonDecode(r, &req); err != nil || req.UID <= 0 {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if !b.uidExists(r, req.UID) {
		writeErrCode(w, http.StatusNotFound, "target user not found", i18n.MsgUserNotFound)
		return
	}
	before, err := b.Store.PlayerByID(r.Context(), pid)
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "player not found", account.CodeNotFound)
		return
	} else if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "db error", i18n.MsgInternal)
		return
	}
	if before.UID == req.UID {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "unchanged": true})
		return
	}
	if b.plugins != nil && b.plugins.Host != nil {
		// Re-homing a character hands another account its skin, cape and
		// username across servers; plugins get the same veto they already
		// have over renames.
		if err := b.plugins.Host.CheckGuard(r.Context(), "player.owner.check", plugin.EventPayload{
			UserID: before.UID, PlayerID: pid, PlayerName: before.Name, IP: ygg.ClientIP(r),
			Data: map[string]any{"fromUID": before.UID, "toUID": req.UID},
		}); err != nil {
			writeDomain(w, http.StatusForbidden, err, account.CodeForbidden)
			return
		}
	}
	if err := b.Store.AdminSetPlayerOwner(r.Context(), pid, req.UID); err != nil {
		writeErrCode(w, http.StatusInternalServerError, "update failed", i18n.MsgInternal)
		return
	}
	// Old owner's launcher profile selection dies with the re-home.
	b.revokeUserTokens(r.Context(), actorUID(r), before.UID, "admin_player_owner_update_token_revoke_failed", map[string]any{"pid": pid, "to": req.UID})
	b.Store.InsertAudit(r.Context(), actorUID(r), "admin_player_owner_update",
		map[string]any{"pid": pid, "name": before.Name, "from": before.UID, "to": req.UID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// PUT /api/admin/v1/players/{pid}/textures {type, textureId} — mount/unmount
// a texture (type ∈ skin|cape, textureId 0 = clear). Admin surface: any
// EXISTING texture id is assignable (admins curate the shared library —
// ownership is a user-path rule, see webapi.setPlayerTexture).
func (b *Backend) handleAdminPlayerTextures(w http.ResponseWriter, r *http.Request) {
	pid, ok := pidParam(r)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "bad id", i18n.MsgBadID)
		return
	}
	var req struct {
		Type      string `json:"type"`
		TextureID int64  `json:"textureId"`
	}
	if err := jsonDecode(r, &req); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid JSON", i18n.MsgBadBody)
		return
	}
	if req.Type != "skin" && req.Type != "cape" {
		writeErrCode(w, http.StatusBadRequest, "type must be skin or cape", i18n.MsgInvalidValue)
		return
	}
	if err := b.Store.SetPlayerSlot(r.Context(), pid, 0, req.Type, req.TextureID); errors.Is(err, store.ErrSlotTextureMissing) {
		writeErrCode(w, http.StatusNotFound, "texture not found", i18n.MsgTextureNotFound)
		return
	} else if errors.Is(err, store.ErrSlotTypeMismatch) {
		writeErrCode(w, http.StatusUnprocessableEntity, "texture type does not match this slot", account.CodeTypeMismatch)
		return
	} else if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "player not found", account.CodeNotFound)
		return
	} else if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "update failed", i18n.MsgInternal)
		return
	}
	b.Store.InsertAudit(r.Context(), actorUID(r), "admin_player_textures_update",
		map[string]any{"pid": pid, "type": req.Type, "textureId": req.TextureID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// DELETE /api/admin/v1/players/{pid} — remove a character (uuid_map row +
// token selections cleaned in one transaction; textures kept — shared
// library semantics). Frontend double-confirms; union hub announcement is
// best-effort via the main-wired OnPlayerDeleted hook.
func (b *Backend) handleAdminPlayerDelete(w http.ResponseWriter, r *http.Request) {
	pid, ok := pidParam(r)
	if !ok {
		writeErrCode(w, http.StatusBadRequest, "bad id", i18n.MsgBadID)
		return
	}
	// Read the owner before the row disappears so player.deleted carries the
	// same userId the user-initiated delete emits.
	before, err := b.Store.PlayerByID(r.Context(), pid)
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "player not found", account.CodeNotFound)
		return
	} else if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "db error", i18n.MsgInternal)
		return
	}
	write, published := store.OrderProfileCommit(r.Context())
	defer published()
	uuid, name, err := b.Store.AdminDeletePlayer(write, pid)
	if errors.Is(err, store.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "player not found", account.CodeNotFound)
		return
	} else if err != nil {
		writeErrCode(w, http.StatusInternalServerError, "delete failed", i18n.MsgInternal)
		return
	}
	if b.OnPlayerDeleted != nil && uuid != "" {
		b.OnPlayerDeleted(uuid, name)
	}
	published()
	if b.plugins != nil && b.plugins.Host != nil {
		b.plugins.Host.EmitEvent(r.Context(), "player.deleted", plugin.EventPayload{
			UserID: before.UID, PlayerID: pid, PlayerName: name, UUID: uuid, IP: ygg.ClientIP(r),
		})
	}
	b.Store.InsertAudit(r.Context(), actorUID(r), "admin_player_delete",
		map[string]any{"pid": pid, "name": name, "uuid": uuid})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
