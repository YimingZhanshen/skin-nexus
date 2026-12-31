package account

import (
	"context"
	"errors"
	"os"
	"strings"

	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/ygg"
)

func (s *Service) ownershipError() *Error {
	return errf(CodeNotFound, "player not found", nil)
}

func (s *Service) guard(ctx context.Context, kind string, p plugin.EventPayload) *Error {
	if s.CheckGuard == nil {
		return nil
	}
	if err := s.CheckGuard(ctx, kind, p); err != nil {
		return errDomain(CodeForbidden, err)
	}
	return nil
}

func (s *Service) audit(ctx context.Context, uid int64, meta CallMeta, webAction, pluginAction string, detail map[string]any) {
	if s.Audit == nil {
		return
	}
	action := webAction
	if meta.Plugin != "" {
		action = pluginAction
		if detail == nil {
			detail = map[string]any{}
		}
		detail["via"] = "plugin"
		detail["plugin"] = meta.Plugin
		detail["pluginVersion"] = meta.Version
		detail["signer"] = meta.Signer
	}
	if action == "" {
		return
	}
	s.Audit(ctx, uid, action, detail)
}

func (s *Service) ListPlayers(ctx context.Context, uid int64) ([]Player, *Error) {
	if e := s.ensure(); e != nil {
		return nil, e
	}
	rows, err := s.Store.PlayersByUID(ctx, uid)
	if err != nil {
		return nil, errf(CodeInternal, "could not read the player", err)
	}
	out := make([]Player, 0, len(rows))
	for _, p := range rows {
		out = append(out, s.playerRow(ctx, p))
	}
	return out, nil
}

func (s *Service) playerRow(ctx context.Context, p ygg.Player) Player {
	// The same join supplies texture ids and hashes for list and detail.
	return Player{
		ID: p.ID, UID: p.UID, Name: p.Name, UUID: p.UUID,
		SkinTID: p.SkinTID, CapeTID: p.CapeTID,
		SkinHash: p.SkinHash, CapeHash: p.CapeHash, SkinModel: p.SkinModel,
	}
}

func (s *Service) GetPlayer(ctx context.Context, uid, pid int64) (Player, *Error) {
	if e := s.ensure(); e != nil {
		return Player{}, e
	}
	p, err := s.Store.PlayerByID(ctx, pid)
	if errors.Is(err, store.ErrNotFound) || (err == nil && p.UID != uid) {
		return Player{}, s.ownershipError()
	}
	if err != nil {
		return Player{}, errf(CodeInternal, "could not read the player", err)
	}
	return s.playerRow(ctx, p), nil
}

func (s *Service) PlayerView(ctx context.Context, uid, pid int64) (PlayerView, *Error) {
	p, e := s.GetPlayer(ctx, uid, pid)
	if e != nil {
		return PlayerView{}, e
	}
	return s.view(p), nil
}

// PlayerViewOf exposes the URL projection for callers that already hold a row.
func (s *Service) PlayerViewOf(p Player) PlayerView { return s.view(p) }

func (s *Service) view(p Player) PlayerView {
	v := PlayerView{ID: p.ID, Name: p.Name, UUID: p.UUID}
	if p.SkinTID != 0 && p.SkinHash != "" {
		v.Skin = &TextureView{
			ID: p.SkinTID, Type: "skin", Hash: p.SkinHash, Model: p.SkinModel,
			URL: s.textureURL(p.SkinHash), PreviewURL: s.previewURL(p.SkinTID, "skin"),
			AvatarURL: s.avatarURL(p.SkinHash),
		}
	}
	if p.CapeTID != 0 && p.CapeHash != "" {
		v.Cape = &TextureView{
			ID: p.CapeTID, Type: "cape", Hash: p.CapeHash,
			URL: s.textureURL(p.CapeHash),
		}
	}
	return v
}

func (s *Service) CreatePlayer(ctx context.Context, uid int64, name string, meta CallMeta) (PlayerView, bool, *Error) {
	if e := s.ensure(); e != nil {
		return PlayerView{}, false, e
	}
	name = strings.TrimSpace(name)
	if err := s.Store.ValidatePlayerName(ctx, name); err != nil {
		return PlayerView{}, false, errDomain(CodeInvalidName, err)
	}
	write, published := store.OrderProfileCommit(ctx)
	defer published()
	pid, uuid, err := s.Store.CreatePlayerWithLimit(write, uid, name, s.MaxChars)
	if errors.Is(err, store.ErrPlayerLimit) {
		return PlayerView{}, false, errf(CodeLimit, "player limit reached", err)
	}
	if err != nil {
		if p, qerr := s.Store.PlayerByName(ctx, name); qerr == nil && p.UID == uid {
			return s.view(s.playerRow(ctx, p)), false, nil
		}
		if errors.Is(err, store.ErrDuplicate) {
			return PlayerView{}, false, errf(CodeNameTaken, "player name already taken", err)
		}
		return PlayerView{}, false, errf(CodeInternal, "could not create the player", err)
	}
	if s.UnionCreate != nil {
		s.UnionCreate(ctx, uuid, name)
	}
	published()
	s.audit(ctx, uid, meta, "", "plugin_player_create", map[string]any{"pid": pid, "name": name})
	if s.EmitEvent != nil {
		s.EmitEvent(ctx, "player.added", plugin.EventPayload{
			UserID: uid, PlayerID: pid, PlayerName: name, UUID: uuid, IP: meta.IP,
		})
	}
	v, e := s.PlayerView(ctx, uid, pid)
	return v, true, e
}

func (s *Service) RenamePlayer(ctx context.Context, uid, pid int64, name string, meta CallMeta) (PlayerView, bool, *Error) {
	if e := s.ensure(); e != nil {
		return PlayerView{}, false, e
	}
	name = strings.TrimSpace(name)
	if err := s.Store.ValidatePlayerName(ctx, name); err != nil {
		return PlayerView{}, false, errDomain(CodeInvalidName, err)
	}
	p, e := s.GetPlayer(ctx, uid, pid)
	if e != nil {
		return PlayerView{}, false, e
	}
	if p.Name == name {
		return s.view(p), false, nil
	}
	if ge := s.guard(ctx, "player.rename.check", plugin.EventPayload{
		UserID: uid, PlayerID: pid, PlayerName: name, IP: meta.IP,
		Data: map[string]any{"oldName": p.Name},
	}); ge != nil {
		return PlayerView{}, false, ge
	}
	write, published := store.OrderProfileCommit(ctx)
	defer published()
	rename, err := s.Store.RenameOwnedPlayerReturningProfile(write, pid, uid, p.Name, name)
	if err != nil {
		if errors.Is(err, store.ErrPlayerNameChanged) {
			return PlayerView{}, false, errf(i18n.MsgConflict, "player name changed, retry the rename", err)
		}
		if errors.Is(err, store.ErrDuplicate) {
			return PlayerView{}, false, errf(CodeNameTaken, "player name already taken", err)
		}
		if errors.Is(err, store.ErrNotFound) {
			return PlayerView{}, false, s.ownershipError()
		}
		return PlayerView{}, false, errf(CodeInternal, "could not rename the player", err)
	}
	if s.UnionRename != nil && rename.Player.UUID != "" {
		s.UnionRename(ctx, rename.Player.UUID, rename.Player.Name)
	}
	published()
	s.audit(ctx, uid, meta, "player_rename_self", "plugin_player_rename", map[string]any{
		"pid": pid, "name": name, "oldName": rename.PreviousName,
	})
	if s.EmitEvent != nil {
		s.EmitEvent(ctx, "player.renamed", plugin.EventPayload{
			UserID: uid, PlayerID: pid, PlayerName: name, IP: meta.IP,
			Data: map[string]any{"oldName": rename.PreviousName},
		})
	}
	return s.view(s.playerRow(ctx, rename.Player)), true, nil
}

func (s *Service) DeletePlayer(ctx context.Context, uid, pid int64, meta CallMeta) *Error {
	if e := s.ensure(); e != nil {
		return e
	}
	write, published := store.OrderProfileCommit(ctx)
	defer published()
	uuid, name, err := s.Store.DeleteOwnedPlayer(write, pid, uid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return s.ownershipError()
		}
		return errf(CodeInternal, "delete failed", err)
	}
	if s.UnionRetire != nil {
		s.UnionRetire(ctx, uuid, name)
	}
	published()
	s.audit(ctx, uid, meta, "player_delete_self", "plugin_player_delete", map[string]any{
		"pid": pid, "name": name, "uuid": uuid,
	})
	if s.EmitEvent != nil {
		s.EmitEvent(ctx, "player.deleted", plugin.EventPayload{
			UserID: uid, PlayerID: pid, PlayerName: name, UUID: uuid, IP: meta.IP,
		})
	}
	return nil
}

func (s *Service) SetTexture(ctx context.Context, uid, pid int64, kind string, tid int64, meta CallMeta) (PlayerView, *Error) {
	if e := s.ensure(); e != nil {
		return PlayerView{}, e
	}
	if kind != "skin" && kind != "cape" {
		return PlayerView{}, errf(CodeTypeMismatch, "texture type must be skin or cape", nil)
	}
	if err := s.Store.SetPlayerSlotFromCloset(ctx, pid, uid, kind, tid); err != nil {
		if errors.Is(err, store.ErrForbidden) || errors.Is(err, store.ErrSlotTextureMissing) {
			return PlayerView{}, errf(CodeNotOwned, "this texture is not in your closet", nil)
		}
		if errors.Is(err, store.ErrSlotTypeMismatch) {
			return PlayerView{}, errf(CodeTypeMismatch, "texture type does not match this operation", nil)
		}
		if errors.Is(err, store.ErrNotFound) {
			return PlayerView{}, s.ownershipError()
		}
		return PlayerView{}, errf(CodeInternal, "could not update the appearance", err)
	}
	s.audit(ctx, uid, meta, "", "plugin_player_texture", map[string]any{
		"pid": pid, "kind": kind, "textureId": tid,
	})
	v, e := s.PlayerView(ctx, uid, pid)
	return v, e
}

func (s *Service) Account(ctx context.Context, uid int64) (AccountView, *Error) {
	if e := s.ensure(); e != nil {
		return AccountView{}, e
	}
	u, err := s.Store.AccountSummary(ctx, uid)
	if err != nil {
		return AccountView{}, errf(CodeInternal, "could not read the account", err)
	}
	avatar := s.avatarURL(u.AvatarHash)
	if avatar == "" {
		avatar = siteurl.AvatarUser(uid)
	}
	return AccountView{
		ID: u.ID, Nickname: u.Nickname, Permission: u.Permission,
		PlayerLimit: store.EffectivePlayerLimit(u.PlayerLimit, s.MaxChars), PlayerCount: u.PlayerCount,
		AvatarURL: avatar, StorageBytes: s.storageBytes(ctx, uid),
	}, nil
}

func (s *Service) Limits(ctx context.Context) SiteLimits {
	maxKB := s.Store.MaxUploadKB(ctx, 1024)
	return SiteLimits{
		MaxUploadBytes: int64(maxKB) << 10,
		MaxPlayers:     s.MaxChars,
		OIDCEnabled:    s.OIDCEnabled,
	}
}

func (s *Service) storageBytes(ctx context.Context, uid int64) int64 {
	if s.Textures == nil {
		return 0
	}
	var total, after int64
	for {
		hashes, next, err := s.Store.TextureUsagePage(ctx, uid, after)
		if err != nil {
			return 0
		}
		after = next
		for _, hash := range hashes {
			if ctx.Err() != nil {
				return 0
			}
			if p, err := s.Textures.Path(hash); err == nil {
				if fi, err := os.Stat(p); err == nil {
					total += fi.Size()
				}
			}
		}
		if next == 0 {
			return total
		}
	}
}
