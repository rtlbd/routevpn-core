// Package authctx carries the authenticated principal through a request
// context. It is a leaf package shared by the auth, users and admin modules so
// that none of them has to import another just to learn who the caller is.
package authctx

import (
	"context"
	"slices"

	"github.com/google/uuid"
)

// Permission is a fine-grained capability such as "users:read". The full
// catalogue lives in internal/admin (permissions.go).
type Permission string

// Principal is an authenticated user acting through one session.
type Principal struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
	Email     string
	// Status is the account status at authentication time
	// (pending_verification or active; suspended and deleted accounts never
	// authenticate).
	Status string
	// MFAEnabled reports whether the account has confirmed TOTP enrolment.
	MFAEnabled bool
	// PasskeySession reports whether this session was started with a
	// passkey that still exists (ADR-0043). User verification was required,
	// so it counts as two-factor authentication like MFAEnabled.
	PasskeySession bool
	// Permissions is the union of the permissions of all the user's roles,
	// loaded from the database on every request (so revocation is immediate).
	Permissions []Permission
}

// Has reports whether the principal holds p.
func (p *Principal) Has(perm Permission) bool {
	return p != nil && slices.Contains(p.Permissions, perm)
}

// StrongSession reports whether the session counts as two-factor
// authentication: the account has TOTP enabled, or the session was started
// with a passkey (ADR-0043).
func (p *Principal) StrongSession() bool {
	return p != nil && (p.MFAEnabled || p.PasskeySession)
}

// HasAll reports whether the principal holds every permission in perms.
func (p *Principal) HasAll(perms []Permission) bool {
	for _, perm := range perms {
		if !p.Has(perm) {
			return false
		}
	}
	return true
}

type ctxKey struct{}

// With returns a copy of ctx carrying p.
func With(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From returns the principal stored in ctx, if any.
func From(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(ctxKey{}).(*Principal)
	return p, ok && p != nil
}
