// Package account is the shared, uid-scoped character/texture service used by
// the browser API and the plugin account bridge. Every mutation validates
// ownership, runs the same guards/events/audit, and never trusts a caller-
// supplied uid.
package account

import (
	"context"
	"net/http"
	"skin-nexus/server/internal/i18n"
	"skin-nexus/server/internal/plugin"
	"skin-nexus/server/internal/siteurl"
	"skin-nexus/server/internal/store"
	"skin-nexus/server/internal/texture"
)

// Error is a stable, transport-neutral failure. Web handlers map Code to HTTP
// statuses and show Message; the launcher plugin maps Code to its own JSON.
type Error struct {
	Code    string
	Message string
	Err     error
	Details map[string]any
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// Status is the HTTP code a transport should answer with. The player API and
// the management API both go through it, so one code cannot mean 409 on one
// surface and 500 on the other. Unrecognised codes fall back to 500: silently
// answering 400 for a code we do not know would blame the client for our gap.
func (e *Error) Status() int {
	switch e.Code {
	case CodeNotFound, CodeLibraryNotFnd, i18n.MsgTextureNotFound:
		return http.StatusNotFound
	case CodeLimit, CodeNotOwned, CodeForbidden, CodeViolationReupload:
		return http.StatusForbidden
	case CodeNameTaken, CodeDuplicatePub, CodeInUse, CodeBusy, i18n.MsgConflict:
		return http.StatusConflict
	case CodeInvalidName, CodeInvalid, CodeTypeMismatch,
		CodeSourceURLReq, CodeSourceURLBad,
		CodeDimensions, CodePixelBomb, CodeMetadata, CodeModelBad, CodeSourceBad:
		return http.StatusBadRequest
	case CodeTooLarge:
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusInternalServerError
}

// Body is the wire envelope `{error, code, message}`. Some codes also flatten
// their details: the duplicate points at the page the user should use instead,
// the in-use answer names what still blocks a deletion, and a rejected size is
// meaningless without the numbers the uploader actually sent — each is
// unactionable as prose alone.
func (e *Error) Body() map[string]any {
	body := map[string]any{"error": e.Code, "code": e.Code, "message": e.Message}
	switch e.Code {
	case CodeDuplicatePub, CodeInUse, CodeDimensions:
		for k, v := range e.Details {
			body[k] = v
		}
	}
	return body
}

// The wire codes this package emits. CodeModelBad/CodeSourceBad live here
// rather than in i18n because this package decides the HTTP status: a code the
// status table does not know falls back to 500, which would blame the server
// for the player's typo.
const (
	CodeNotFound      = "player.not_found"
	CodeLimit         = "player.limit"
	CodeInvalidName   = "player.name_invalid"
	CodeNameTaken     = "player.name_taken"
	CodeInvalid       = "texture.invalid"
	CodeDimensions    = "texture.dimensions_invalid"
	CodePixelBomb     = "texture.pixel_bomb"
	CodeMetadata      = "texture.metadata_invalid"
	CodeModelBad      = "texture.model_invalid"  // the arm model field, on upload
	CodeSourceBad     = "texture.source_invalid" // the source field, on upload
	CodeTooLarge      = "texture.too_large"
	CodeNotOwned      = "texture.not_owned"
	CodeTypeMismatch  = "texture.type_mismatch"
	CodeLibraryNotFnd = "library.not_found"
	CodeForbidden     = "account.forbidden"
	CodeDuplicatePub  = "texture.duplicate_public"
	CodeSourceURLReq  = "texture.source_url_required"
	CodeSourceURLBad  = "texture.source_url_invalid"
	CodeInUse         = "texture.in_use"
	CodeBusy          = "texture.busy"
	// Not texture.moderation_ban ("may not be made public"): these bytes were struck
	// and hard-deleted, so re-uploading them is refused publicly and privately both.
	CodeViolationReupload = "texture.violation_reupload"
	CodeInternal          = "internal"
)

func errf(code, msg string, err error) *Error {
	return &Error{Code: code, Message: msg, Err: err}
}

func errDetails(code, msg string, details map[string]any) *Error {
	return &Error{Code: code, Message: msg, Details: details}
}

// errDomain builds an error whose message IS the given error's text, for the
// failures whose reason was written for the person who hit it: a plugin guard's
// denial, a player-name rule, a rejected upload. Every other error keeps its own
// prose and carries the cause in Err, so a driver string stays in the log.
func errDomain(code string, err error) *Error {
	return &Error{Code: code, Message: err.Error(), Err: err}
}

// CallMeta carries request context that must not come from plugin JavaScript.
// The host adapter fills Plugin/Version/Signer from the loaded manifest.
type CallMeta struct {
	IP         string
	Filename   string
	PluginData map[string]any
	Plugin     string
	Version    string
	Signer     string
}

func (m CallMeta) via() string {
	if m.Plugin != "" {
		return "plugin"
	}
	return "web"
}

// UploadMeta is the user-editable metadata accepted on upload/import.
type UploadMeta struct {
	Name      string
	DetailMD  string
	Source    string
	SourceURL string
	Public    bool
}

// Player is the neutral row shape shared by both transports.
type Player struct {
	ID        int64
	UID       int64
	Name      string
	UUID      string
	SkinTID   int64
	CapeTID   int64
	SkinHash  string
	CapeHash  string
	SkinModel string
}

// TextureView is the launcher-facing texture projection.
type TextureView struct {
	ID          int64  `json:"textureId"`
	Type        string `json:"type"`
	Hash        string `json:"hash"`
	Model       string `json:"model,omitempty"`
	Description string `json:"description,omitempty"`
	DetailMD    string `json:"detail,omitempty"`
	Source      string `json:"source,omitempty"`
	SourceURL   string `json:"sourceUrl,omitempty"`
	URL         string `json:"url"`
	PreviewURL  string `json:"previewUrl,omitempty"`
	AvatarURL   string `json:"avatarUrl,omitempty"`
	UploadedAt  string `json:"uploadedAt,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
}

type PlayerView struct {
	ID   int64        `json:"id"`
	Name string       `json:"name"`
	UUID string       `json:"uuid"`
	Skin *TextureView `json:"skin"`
	Cape *TextureView `json:"cape"`
}

type AccountView struct {
	ID           int64  `json:"id"`
	Nickname     string `json:"nickname"`
	Permission   int    `json:"permission"`
	PlayerLimit  int    `json:"playerLimit"`
	PlayerCount  int    `json:"playerCount"`
	AvatarURL    string `json:"avatarUrl"`
	StorageBytes int64  `json:"storageBytes"`
}

type SiteLimits struct {
	MaxUploadBytes int64 `json:"maxUploadBytes"`
	MaxPlayers     int   `json:"maxPlayers"`
	OIDCEnabled    bool  `json:"oidc"`
}

type LibraryItem struct {
	TID        int64  `json:"tid"`
	Name       string `json:"name"`
	Source     string `json:"source,omitempty"`
	SourceURL  string `json:"sourceUrl,omitempty"`
	DetailMD   string `json:"detail,omitempty"`
	Type       string `json:"type"`
	Model      string `json:"model"`
	Hash       string `json:"hash"`
	Uploader   string `json:"uploader"`
	Likes      int64  `json:"likes"`
	Liked      bool   `json:"liked"`
	Public     bool   `json:"public"`
	Owned      bool   `json:"owned"`
	TextureURL string `json:"textureUrl"`
	PreviewURL string `json:"previewUrl,omitempty"`
	AvatarURL  string `json:"avatarUrl,omitempty"`
	UploadedAt string `json:"uploadedAt,omitempty"`
}

type LibraryPage struct {
	Items   []LibraryItem `json:"items"`
	Total   int           `json:"total"`
	Page    int           `json:"page"`
	PerPage int           `json:"perPage"`
}

// Service owns all character/texture mutations. Callers pass the authenticated
// uid explicitly; the plugin bridge takes it from the route identity.
type Service struct {
	Store             *store.Mysql
	Textures          *texture.Store
	MaxChars          int
	OIDCEnabled       bool
	CheckGuard        func(ctx context.Context, kind string, p plugin.EventPayload) error
	EmitEvent         func(ctx context.Context, kind string, p plugin.EventPayload)
	OnTextureUploaded func(ctx context.Context, e plugin.TextureUploadedEvent)
	Audit             func(ctx context.Context, uid int64, action string, detail map[string]any)
	// The three Union announcements. The hub publishes profiles by name, so a
	// member that renames or retires a character silently keeps advertising it
	// there; the reference implementation fires all three legs from core player
	// events (yggdrasil-connect bootstrap.php:84-119). nil = Union off.
	UnionCreate func(ctx context.Context, uuid, name string)
	UnionRename func(ctx context.Context, uuid, name string)
	UnionRetire func(ctx context.Context, uuid, name string)
}

func (s *Service) ensure() *Error {
	if s == nil || s.Store == nil {
		return errf(CodeInternal, "account service is unavailable", nil)
	}
	return nil
}

// Absolute URLs come from internal/siteurl, never from a value this service
// captured at construction: the site base is resolved from the database after
// config load, and a Yggdrasil signature covers the exact URL that was signed.
func (s *Service) textureURL(hash string) string { return siteurl.Texture(hash) }

// previewURL is empty for a cape: the renderer only draws skins, and a client
// pointed at /preview/<cape> gets a 404 it cannot explain.
func (s *Service) previewURL(tid int64, typ string) string {
	if typ != "skin" {
		return ""
	}
	return siteurl.Preview(tid)
}

func (s *Service) avatarURL(hash string) string { return siteurl.Avatar(hash) }
