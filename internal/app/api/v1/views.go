package v1

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// JSON representations. Field names are part of the public contract
// (api/openapi/openapi.yaml).

type tokenView struct {
	TokenType             string    `json:"token_type"`
	AccessToken           string    `json:"access_token"`
	ExpiresIn             int64     `json:"expires_in"`
	AccessTokenExpiresAt  time.Time `json:"access_token_expires_at"`
	RefreshToken          string    `json:"refresh_token"`
	RefreshTokenExpiresAt time.Time `json:"refresh_token_expires_at"`
	SessionID             uuid.UUID `json:"session_id"`
}

func newTokenView(p *auth.TokenPair, now time.Time) tokenView {
	exp := int64(p.AccessExpiresAt.Sub(now).Seconds())
	if exp < 0 {
		exp = 0
	}
	return tokenView{TokenType: "Bearer", AccessToken: p.AccessToken, ExpiresIn: exp,
		AccessTokenExpiresAt: p.AccessExpiresAt.UTC(), RefreshToken: p.RefreshToken,
		RefreshTokenExpiresAt: p.RefreshExpiresAt.UTC(), SessionID: p.SessionID}
}

type mfaChallengeView struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

type loginView struct {
	MFARequired bool              `json:"mfa_required"`
	Tokens      *tokenView        `json:"tokens,omitempty"`
	MFA         *mfaChallengeView `json:"mfa,omitempty"`
}

type acceptedView struct {
	Message string `json:"message"`
}

type profileView struct {
	ID            uuid.UUID    `json:"id"`
	Kind          users.Kind   `json:"kind"`
	Email         string       `json:"email"`
	EmailVerified bool         `json:"email_verified"`
	CardLast4     *string      `json:"card_last4"`
	Status        users.Status `json:"status"`
	DisplayName   *string      `json:"display_name"`
	Locale        string       `json:"locale"`
	Timezone      string       `json:"timezone"`
	MFAEnabled    bool         `json:"mfa_enabled"`
	// PasskeySession: this session was started with a passkey that still
	// exists (ADR-0043); it counts as two-factor authentication.
	PasskeySession bool                 `json:"passkey_session"`
	Roles          []string             `json:"roles"`
	Permissions    []authctx.Permission `json:"permissions"`
	CreatedAt      time.Time            `json:"created_at"`
	LastLoginAt    *time.Time           `json:"last_login_at"`
}

func newProfileView(u *users.User, p *authctx.Principal, roles []string) profileView {
	perms := p.Permissions
	if perms == nil {
		perms = []authctx.Permission{}
	}
	if roles == nil {
		roles = []string{}
	}
	return profileView{ID: u.ID, Kind: u.Kind, Email: u.Email, EmailVerified: u.EmailVerified(), Status: u.Status,
		DisplayName: u.Profile.DisplayName, Locale: u.Profile.Locale, Timezone: u.Profile.Timezone,
		MFAEnabled: p.MFAEnabled, PasskeySession: p.PasskeySession, Roles: roles, Permissions: perms, CreatedAt: u.CreatedAt.UTC(), LastLoginAt: utcPtr(u.LastLoginAt)}
}

type adminUserView struct {
	ID              uuid.UUID      `json:"id"`
	Kind            users.Kind     `json:"kind"`
	Email           string         `json:"email"`
	EmailVerifiedAt *time.Time     `json:"email_verified_at"`
	Status          users.Status   `json:"status"`
	DisplayName     *string        `json:"display_name"`
	Locale          string         `json:"locale"`
	Timezone        string         `json:"timezone"`
	Metadata        map[string]any `json:"metadata"`
	HasPassword     bool           `json:"has_password"`
	LastLoginAt     *time.Time     `json:"last_login_at"`
	SuspendedAt     *time.Time     `json:"suspended_at"`
	SuspendedReason *string        `json:"suspended_reason"`
	DeletedAt       *time.Time     `json:"deleted_at"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
	// Card is the card that created a card account (ADR-0041), for
	// callers with cards:read; null otherwise.
	Card *accountCardView `json:"card"`
}

// accountCardView names a card account's first card.
type accountCardView struct {
	ID        uuid.UUID `json:"id"`
	Serial    int       `json:"serial"`
	Hint      string    `json:"hint"`
	BatchID   uuid.UUID `json:"batch_id"`
	BatchName string    `json:"batch_name"`
}

func newAdminUserView(u *users.User) adminUserView {
	md := u.Metadata
	if md == nil {
		md = map[string]any{}
	}
	var reason *string
	if u.SuspendedReason != "" {
		r := u.SuspendedReason
		reason = &r
	}
	return adminUserView{ID: u.ID, Kind: u.Kind, Email: u.Email, EmailVerifiedAt: utcPtr(u.EmailVerifiedAt), Status: u.Status,
		DisplayName: u.Profile.DisplayName, Locale: u.Profile.Locale, Timezone: u.Profile.Timezone, Metadata: md,
		HasPassword: u.PasswordHash != users.NoPassword, LastLoginAt: utcPtr(u.LastLoginAt),
		SuspendedAt: utcPtr(u.SuspendedAt), SuspendedReason: reason, DeletedAt: utcPtr(u.DeletedAt),
		CreatedAt: u.CreatedAt.UTC(), UpdatedAt: u.UpdatedAt.UTC()}
}

// sessionView is a session as shown to its owner and to staff
// (sessions:read). Country and city are as reported by Cloudflare
// (ADR-0049).
type sessionView struct {
	ID             uuid.UUID  `json:"id"`
	CreatedAt      time.Time  `json:"created_at"`
	LastSeenAt     time.Time  `json:"last_seen_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	UserAgent      *string    `json:"user_agent"`
	IP             *string    `json:"ip"`
	Country        *string    `json:"country"`
	City           *string    `json:"city"`
	LastIP         *string    `json:"last_ip"`
	LastCountry    *string    `json:"last_country"`
	LastCity       *string    `json:"last_city"`
	LastLocationAt *time.Time `json:"last_location_at"`
	Current        bool       `json:"current"`
}

func newSessionViews(list []auth.Session, current uuid.UUID) []sessionView {
	out := make([]sessionView, len(list))
	for i, s := range list {
		out[i] = sessionView{ID: s.ID, CreatedAt: s.CreatedAt.UTC(), LastSeenAt: s.LastSeenAt.UTC(),
			ExpiresAt: s.ExpiresAt.UTC(), UserAgent: strPtr(s.UserAgent), IP: strPtr(s.IP),
			Country: strPtr(s.Country), City: strPtr(s.City), LastIP: strPtr(s.LastIP), LastCountry: strPtr(s.LastCountry),
			LastCity: strPtr(s.LastCity), LastLocationAt: utcPtr(s.LastLocationAt), Current: s.ID == current}
	}
	return out
}

type mfaStatusView struct {
	Enabled                bool `json:"enabled"`
	Pending                bool `json:"pending"`
	RecoveryCodesRemaining int  `json:"recovery_codes_remaining"`
}

type mfaSetupView struct {
	Secret     string `json:"secret"`
	OTPAuthURI string `json:"otpauth_uri"`
}

type recoveryCodesView struct {
	RecoveryCodes []string `json:"recovery_codes"`
}

type roleView struct {
	ID          uuid.UUID            `json:"id"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	IsSystem    bool                 `json:"is_system"`
	Permissions []authctx.Permission `json:"permissions"`
	CreatedAt   time.Time            `json:"created_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
}

func newRoleView(r *admin.Role) roleView {
	perms := r.Permissions
	if perms == nil {
		perms = []authctx.Permission{}
	}
	return roleView{ID: r.ID, Name: r.Name, Description: r.Description, IsSystem: r.IsSystem,
		Permissions: perms, CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC()}
}

type permissionView struct {
	Name        authctx.Permission `json:"name"`
	Description string             `json:"description"`
}

type userRolesView struct {
	Roles []string `json:"roles"`
}

type revokedView struct {
	Revoked int64 `json:"revoked"`
}

type auditEntryView struct {
	ID            int64           `json:"id"`
	OccurredAt    time.Time       `json:"occurred_at"`
	ActorType     audit.ActorType `json:"actor_type"`
	ActorID       *uuid.UUID      `json:"actor_id"`
	Action        string          `json:"action"`
	TargetType    *string         `json:"target_type"`
	TargetID      *string         `json:"target_id"`
	RequestID     *string         `json:"request_id"`
	CorrelationID *string         `json:"correlation_id"`
	ClientIP      *string         `json:"client_ip"`
	// ClientCountry and ClientCity: as reported by Cloudflare (ADR-0049).
	ClientCountry *string         `json:"client_country"`
	ClientCity    *string         `json:"client_city"`
	UserAgent     *string         `json:"user_agent"`
	Metadata      json.RawMessage `json:"metadata"`
}

func newAuditEntryView(e audit.Entry) auditEntryView {
	md := e.Metadata
	if len(bytes.TrimSpace(md)) == 0 {
		md = json.RawMessage(`{}`)
	}
	return auditEntryView{ID: e.ID, OccurredAt: e.OccurredAt.UTC(), ActorType: e.ActorType, ActorID: e.ActorID,
		Action: e.Action, TargetType: strPtr(e.TargetType), TargetID: strPtr(e.TargetID), RequestID: strPtr(e.RequestID),
		CorrelationID: strPtr(e.CorrelationID), ClientIP: strPtr(e.ClientIP), ClientCountry: strPtr(e.ClientCountry),
		ClientCity: strPtr(e.ClientCity), UserAgent: strPtr(e.UserAgent), Metadata: md}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// optString is a JSON field that distinguishes "absent", null and a value.
type optString struct {
	Set   bool
	Null  bool
	Value string
}

func (o *optString) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.Value)
}

// passkeyView is a passkey as its owner sees it (never the credential ID or
// the public key).
type passkeyView struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Synced     bool       `json:"synced"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func newPasskeyView(p *auth.Passkey) passkeyView {
	return passkeyView{ID: p.ID, Name: p.Name, Synced: p.Synced, CreatedAt: p.CreatedAt.UTC(), LastUsedAt: utcPtr(p.LastUsedAt)}
}

// ceremonyView is the first half of a WebAuthn ceremony.
type ceremonyView struct {
	CeremonyID string `json:"ceremony_id"`
	PublicKey  any    `json:"public_key"`
}

func newCeremonyView(c *auth.Ceremony) ceremonyView {
	return ceremonyView{CeremonyID: c.ID, PublicKey: c.PublicKey}
}
