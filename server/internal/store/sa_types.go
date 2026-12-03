package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// NullTime is sql.NullTime with the JSON shape the API promises: null or an
// RFC3339 string. The raw struct leaks {Time,Valid} into every response and
// the portal rendered each such timestamp as "[object Object]".
type NullTime struct{ sql.NullTime }

// NullTimeOf is the constructor for a present value.
func NullTimeOf(t time.Time) NullTime { return NullTime{sql.NullTime{Time: t, Valid: true}} }

func (n NullTime) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return json.Marshal(n.Time.UTC().Format(time.RFC3339))
}

// UnmarshalJSON completes the round trip; tests decode API fixtures straight
// into these structs.
func (n *NullTime) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		n.NullTime = sql.NullTime{}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	n.NullTime = sql.NullTime{Time: t, Valid: true}
	return nil
}

var (
	ErrLastOwner            = errors.New("store: last tenant owner")
	ErrQuota                = errors.New("store: server access quota exceeded")
	ErrDeletionNotDue       = errors.New("store: tenant deletion is not due")
	ErrDeletionInProgress   = errors.New("store: tenant deletion is in progress")
	ErrConfirmationMismatch = errors.New("store: tenant deletion confirmation does not match tenant name")
)

type SATenant struct {
	ID                  int64      `json:"id"`
	Name                string     `json:"name"`
	Status              string     `json:"status"`
	ServerLimit         int        `json:"serverLimit"`
	CreatedAt           time.Time  `json:"createdAt"`
	DeletedAt           NullTime   `json:"deletedAt,omitempty"`
	DeletionRequestedAt *time.Time `json:"deletionRequestedAt"`
	DeletionDueAt       *time.Time `json:"deletionDueAt"`
}

type SATenantMember struct {
	TenantID  int64     `json:"tenantId"`
	UID       int64     `json:"uid"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
	Nickname  string    `json:"nickname"`
}

type SATenantInvite struct {
	ID         int64     `json:"id"`
	TenantID   int64     `json:"tenantId"`
	Email      string    `json:"email"`
	Role       string    `json:"role"`
	ExpiresAt  time.Time `json:"expiresAt"`
	AcceptedAt NullTime  `json:"acceptedAt,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

type SAServer struct {
	ID         int64     `json:"id"`
	TenantID   int64     `json:"-"`
	PublicID   string    `json:"publicId"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	SourceMode string    `json:"sourceMode"`
	CreatedAt  time.Time `json:"createdAt"`
}

// SAOwnerServerPatch contains only fields an owner/admin may change. Nil
// pointers preserve the locked row's current value, including platform quotas
// and owner switches that the request did not mention.
type SAOwnerServerPatch struct {
	Name                   *string
	Status                 *string
	WhitelistEnabled       *bool
	PremiumFallbackEnabled *bool
}

type SACredential struct {
	ID         int64     `json:"id"`
	TenantID   int64     `json:"-"`
	ServerID   int64     `json:"serverId"`
	Mode       string    `json:"mode"`
	SecretHash string    `json:"-"`
	Scopes     string    `json:"scopes"`
	Status     string    `json:"status"`
	ExpiresAt  NullTime  `json:"expiresAt,omitempty"`
	LastUsedAt NullTime  `json:"lastUsedAt,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

type SAServerPolicy struct {
	ServerID               int64 `json:"serverId"`
	WhitelistEnabled       bool  `json:"whitelistEnabled"`
	PremiumFallbackEnabled bool  `json:"premiumFallbackEnabled"`
	VerifyRateLimit        int   `json:"verifyRateLimit"`
	VerifyBurst            int   `json:"verifyBurst"`
	MaxConcurrent          int   `json:"maxConcurrent"`
	WhitelistLimit         int   `json:"whitelistLimit"`
	EventRetentionDays     int   `json:"eventRetentionDays"`
}

// SAServerPolicySummary is the platform list's read-only policy projection.
// It deliberately excludes serverId because the enclosing server already has it.
type SAServerPolicySummary struct {
	WhitelistEnabled       bool `json:"whitelistEnabled"`
	PremiumFallbackEnabled bool `json:"premiumFallbackEnabled"`
	VerifyRateLimit        int  `json:"verifyRateLimit"`
	VerifyBurst            int  `json:"verifyBurst"`
	MaxConcurrent          int  `json:"maxConcurrent"`
	WhitelistLimit         int  `json:"whitelistLimit"`
	EventRetentionDays     int  `json:"eventRetentionDays"`
}

// SACredentialSummary contains selection and audit metadata only. Secret
// hashes, scopes and creation metadata never enter the platform list response.
type SACredentialSummary struct {
	ID         int64      `json:"id"`
	Mode       string     `json:"mode"`
	Status     string     `json:"status"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`
}

type PlatformSAServer struct {
	SAServer
	Policy      SAServerPolicySummary `json:"policy"`
	Credentials []SACredentialSummary `json:"credentials"`
}

type SAServerWhitelist struct {
	ID        int64     `json:"id"`
	ServerID  int64     `json:"-"`
	UID       int64     `json:"uid"`
	Note      string    `json:"note"`
	CreatedBy int64     `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

type SAServerBan struct {
	ID        int64     `json:"id"`
	ServerID  int64     `json:"-"`
	UID       int64     `json:"uid"`
	Reason    string    `json:"reason"`
	ExpiresAt NullTime  `json:"expiresAt,omitempty"`
	CreatedBy int64     `json:"createdBy"`
	CreatedAt time.Time `json:"createdAt"`
}

type SAJoinEvent struct {
	ID            int64         `json:"id"`
	TenantID      int64         `json:"-"`
	ServerID      int64         `json:"-"`
	JoinSessionID sql.NullInt64 `json:"joinSessionId,omitempty"`
	UID           sql.NullInt64 `json:"uid,omitempty"`
	UUID          string        `json:"uuid"`
	PlayerName    string        `json:"playerName"`
	Outcome       string        `json:"outcome"`
	ReasonCode    string        `json:"reasonCode"`
	SourceMode    string        `json:"sourceMode"`
	DurationMS    int64         `json:"durationMs"`
	RequestID     string        `json:"requestId"`
	CreatedAt     time.Time     `json:"createdAt"`
}

// SAPlayerIdentity is the complete owner-facing result of a player lookup.
// Texture, profile, email and permission data never cross this boundary.
type SAPlayerIdentity struct {
	UID  int64  `json:"uid"`
	Name string `json:"name"`
	UUID string `json:"uuid"`
}

// SAOwnerJoinEvent is the allowlisted timeline projection. Keeping a separate
// type prevents a future store field from becoming an accidental owner API leak.
type SAOwnerJoinEvent struct {
	ID         int64     `json:"id"`
	CreatedAt  time.Time `json:"createdAt"`
	Outcome    string    `json:"outcome"`
	ReasonCode string    `json:"reasonCode"`
	DurationMS int64     `json:"durationMs"`
	SourceMode string    `json:"sourceMode"`
}

// TrustLevel derives the S3 trust label from the persisted source mode. Both
// supported modes prove possession of a credential only; neither is attested.
func (e SAJoinEvent) TrustLevel() string {
	switch e.SourceMode {
	case "url_secret":
		return "possessed_credential"
	case "header":
		return "header_credential"
	default:
		return "untrusted"
	}
}
