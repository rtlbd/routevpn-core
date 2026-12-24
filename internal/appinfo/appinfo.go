// Package appinfo holds the links and texts the mobile apps show (renewal,
// support, FAQ, privacy policy, terms, website, tagline, company), the
// notice and banner on their login screen (ADR-0050), the banner on their
// main screen (ADR-0051), and the FAQ, privacy policy and terms of
// service (ADR-0053), so that administrators can change them without an
// app release (ADR-0038).
// GET /api/v1/app/config and /app/pages/{page} serve them; PUT
// /api/v1/admin/app-info and /admin/app-pages/{page} change them.
// Design: docs/modules/app-info.md.
package appinfo

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead  authctx.Permission = "app:read"
	PermWrite authctx.Permission = "app:write"
)

// DefaultName names the one record the apps are served. Migration 00037
// seeds it; the application role can neither insert nor delete rows.
const DefaultName = "default"

// Limits (mirrored by CHECK constraints in migration 00037).
const (
	// MaxLinkBytes bounds a link, in bytes.
	MaxLinkBytes = 2048
	// MaxTaglineChars bounds each tagline, in Unicode code points.
	MaxTaglineChars = 160
	// MaxCompanyChars bounds the company name, in Unicode code points.
	MaxCompanyChars = 100
)

// Errors of the service.
var (
	// ErrForbidden: the caller lacks app:read or app:write.
	ErrForbidden = errors.New("appinfo: forbidden")
	// ErrStale: the record changed since the caller read it.
	ErrStale = errors.New("appinfo: the record was changed meanwhile")
	// ErrMissing: the seeded record is gone (deleted by hand by an
	// operator; the application cannot delete it).
	ErrMissing = errors.New(`appinfo: the "default" record is missing (migration 00037 seeds it)`)
	// ErrPageNotFound: there is no such page or, for the public, it is not
	// written yet.
	ErrPageNotFound = errors.New("appinfo: no such page")
)

// Links are what the apps open. Nil means not set: the app hides the entry.
type Links struct {
	Renew   *string
	Support *string
	FAQ     *string
	Privacy *string
	Terms   *string
	Website *string
}

// Tagline is a one-line tagline per language the apps ship.
type Tagline struct {
	EN *string
	BN *string
}

// About are texts about the service.
type About struct {
	Tagline Tagline
	Company *string
}

// Content is everything the apps are shown.
type Content struct {
	Links Links
	About About
	Login Login
	Home  Home
}

// Record is the stored content and its version.
type Record struct {
	Content
	// Generation grows by one with every change; 1 for the seeded row.
	Generation int64
	// UpdatedAt and UpdatedBy are nil until an administrator saves;
	// UpdatedBy also once that account is deleted.
	UpdatedAt *time.Time
	UpdatedBy *uuid.UUID
}
