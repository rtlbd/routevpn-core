// Package users owns user accounts and profiles (tables users and
// user_profiles): the account lifecycle, profile editing and administrative
// user management. Credentials are handled by internal/auth; roles by
// internal/admin. Design: docs/modules/users.md.
package users

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	// The runtime image is distroless and has no zoneinfo; embed it so
	// timezone validation works everywhere.
	_ "time/tzdata"

	"github.com/google/uuid"
)

// Status is the lifecycle state of an account.
type Status string

// Account statuses. Transitions:
//
//	pending_verification → active        (e-mail verified)
//	pending_verification|active → suspended → pending_verification|active
//	any → deleted                       (anonymised, terminal)
const (
	StatusPendingVerification Status = "pending_verification"
	StatusActive              Status = "active"
	StatusSuspended           Status = "suspended"
	StatusDeleted             Status = "deleted"
)

// ValidStatus reports whether s is a known status.
func ValidStatus(s Status) bool {
	switch s {
	case StatusPendingVerification, StatusActive, StatusSuspended, StatusDeleted:
		return true
	}
	return false
}

// NoPassword is the password_hash value of an account without a usable
// password; it never matches any password.
const NoPassword = "!"

// Kind tells e-mail accounts from card accounts (ADR-0031).
type Kind string

// Account kinds.
const (
	// KindEmail accounts sign in with their e-mail address.
	KindEmail Kind = "email"
	// KindCard accounts were created by activating a scratch card. They
	// have no e-mail address and no password; their plan sets their device
	// limit, as for an e-mail account (amendment of 2026-12-18 to ADR-0031).
	KindCard Kind = "card"
)

// CardEmail is the placeholder address of a card account. The .invalid
// domain is reserved (RFC 2606), so nothing is ever delivered to it.
func CardEmail(id uuid.UUID) string { return fmt.Sprintf("card-%s@card.invalid", id) }

// Mailable reports whether an address can receive mail: card accounts and
// anonymised accounts have placeholders in the reserved .invalid domain.
func Mailable(email string) bool { return !strings.HasSuffix(email, ".invalid") }

// User is an account with its profile.
type User struct {
	ID              uuid.UUID
	Kind            Kind
	Email           string
	EmailVerifiedAt *time.Time
	PasswordHash    string
	Status          Status
	Metadata        map[string]any
	LastLoginAt     *time.Time
	SuspendedAt     *time.Time
	SuspendedReason string
	DeletedAt       *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Profile         Profile
}

// EmailVerified reports whether the e-mail address has been confirmed.
func (u *User) EmailVerified() bool { return u.EmailVerifiedAt != nil }

// Profile is the user-editable part of an account.
type Profile struct {
	DisplayName *string
	Locale      string
	Timezone    string
}

// Errors.
var (
	ErrNotFound     = errors.New("users: user not found")
	ErrEmailTaken   = errors.New("users: e-mail address already registered")
	ErrInvalidEmail = errors.New("users: invalid e-mail address")
	ErrInvalidState = errors.New("users: operation not allowed in the account's current state")
)

// NormalizeEmail trims and lower-cases an address and checks it is a single,
// bare address with a dotted domain. Lower-casing the local part is a
// deliberate product decision: it prevents look-alike duplicate accounts.
func NormalizeEmail(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) < 3 || len(s) > 254 || strings.ContainsAny(s, " \t\r\n<>,;\"") {
		return "", ErrInvalidEmail
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s {
		return "", ErrInvalidEmail
	}
	at := strings.LastIndexByte(s, '@')
	local, domain := s[:at], s[at+1:]
	if local == "" || len(local) > 64 || !strings.Contains(domain, ".") ||
		strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") || strings.Contains(domain, "..") {
		return "", ErrInvalidEmail
	}
	// The reserved .invalid domain holds the placeholders of card and
	// anonymised accounts; nobody can own an address there.
	if domain == "invalid" || strings.HasSuffix(domain, ".invalid") {
		return "", ErrInvalidEmail
	}
	return s, nil
}

// FieldError describes one invalid input field.
type FieldError struct {
	Field  string
	Reason string
}

// ValidationError lists invalid fields.
type ValidationError struct{ Fields []FieldError }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + " " + f.Reason
	}
	return "users: invalid input: " + strings.Join(parts, "; ")
}

var localePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// ProfilePatch is a partial profile update. Nil fields are unchanged;
// ClearDisplayName removes the display name.
type ProfilePatch struct {
	DisplayName      *string
	ClearDisplayName bool
	Locale           *string
	Timezone         *string
}

// Empty reports whether the patch changes nothing.
func (p ProfilePatch) Empty() bool {
	return p.DisplayName == nil && !p.ClearDisplayName && p.Locale == nil && p.Timezone == nil
}

// displayNameProblem checks a trimmed display name; "" means valid.
func displayNameProblem(v string) string {
	switch {
	case v == "":
		return "must not be empty"
	case utf8.RuneCountInString(v) > 100:
		return "must be at most 100 characters"
	case strings.IndexFunc(v, unicode.IsControl) >= 0:
		return "must not contain control characters"
	}
	return ""
}

// ValidDisplayName trims a display name and checks it by the profile's
// rules (1 to 100 characters, no control characters). Problems are
// reported under field.
func ValidDisplayName(name, field string) (string, error) {
	v := strings.TrimSpace(name)
	if reason := displayNameProblem(v); reason != "" {
		return "", &ValidationError{Fields: []FieldError{{Field: field, Reason: reason}}}
	}
	return v, nil
}

// Validate normalises and checks the patch.
func (p *ProfilePatch) Validate() error {
	var fe []FieldError
	if p.DisplayName != nil {
		v := strings.TrimSpace(*p.DisplayName)
		switch reason := displayNameProblem(v); {
		case v == "":
			fe = append(fe, FieldError{"display_name", "must not be empty (send null to clear it)"})
		case reason != "":
			fe = append(fe, FieldError{"display_name", reason})
		default:
			p.DisplayName = &v
		}
	}
	if p.Locale != nil && (len(*p.Locale) > 35 || !localePattern.MatchString(*p.Locale)) {
		fe = append(fe, FieldError{"locale", "must be a BCP 47 language tag such as en or bn-BD"})
	}
	if p.Timezone != nil {
		if !ValidTimezone(*p.Timezone) {
			fe = append(fe, FieldError{"timezone", "must be an IANA time zone such as Asia/Dhaka"})
		}
	}
	if len(fe) > 0 {
		return &ValidationError{Fields: fe}
	}
	return nil
}

// ValidTimezone reports whether tz is a loadable IANA zone name.
func ValidTimezone(tz string) bool {
	if tz == "" || len(tz) > 64 || tz == "Local" {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

// ValidateMetadata checks admin-supplied metadata: a JSON object of at most
// 16 KiB with keys of at most 64 characters.
func ValidateMetadata(m map[string]any) error {
	if m == nil {
		return &ValidationError{Fields: []FieldError{{"metadata", "must be a JSON object"}}}
	}
	for k := range m {
		if k == "" || len(k) > 64 {
			return &ValidationError{Fields: []FieldError{{"metadata", "keys must be 1-64 characters"}}}
		}
	}
	b, err := json.Marshal(m)
	if err != nil || len(b) > 16384 {
		return &ValidationError{Fields: []FieldError{{"metadata", "must encode to at most 16 KiB of JSON"}}}
	}
	return nil
}

// ValidateReason checks a free-text administrative reason.
func ValidateReason(reason string) (string, error) {
	r := strings.TrimSpace(reason)
	if r == "" || utf8.RuneCountInString(r) > 500 || strings.IndexFunc(r, unicode.IsControl) >= 0 {
		return "", &ValidationError{Fields: []FieldError{{"reason", "is required, at most 500 characters, without control characters"}}}
	}
	return r, nil
}

func (s Status) String() string { return string(s) }

// anonymisedEmail is the unique placeholder address of a deleted account.
func anonymisedEmail(id uuid.UUID) string { return fmt.Sprintf("deleted-%s@deleted.invalid", id) }
