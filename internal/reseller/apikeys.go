package reseller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// API keys (ADR-0052): a reseller's website or bot uses the reseller API
// with a key instead of a session. An administrator turns the API on per
// reseller, with the most all its keys may spend in any 24 hours; each key
// has its own permissions, limit and, optionally, networks.

// Scopes a key may have. Every key may read (authctx.ScopeRead).
const (
	// ScopeCards: make card batches and export their unused cards.
	ScopeCards = "cards"
	// ScopeCustomers: add customers and sell them plan terms.
	ScopeCustomers = "customers"
)

// KeyPrefix starts every reseller API key, so that one is never mistaken
// for an access token and secret scanners can find leaked keys.
const KeyPrefix = "rvk_"

// Limits.
const (
	// MaxAPIKeys bounds a reseller's keys that are not revoked.
	MaxAPIKeys = 10
	// MaxAllowedIPs bounds one key's networks.
	MaxAllowedIPs = 10
	// MaxAPILimit bounds a 24-hour spending limit (minor units).
	MaxAPILimit = 1_000_000_000_000

	maxKeyNameChars   = 60
	maxReferenceChars = 100
	maxKeysListed     = 100
	keyBytes          = 32
	spendWindow       = 24 * time.Hour
	lastUsedEvery     = time.Minute
)

// Errors.
var (
	// ErrInvalidAPIKey: unknown or revoked, the reseller's API is off, its
	// account is not active, or the address is not one of the key's. One
	// error for all, so the caller cannot probe which.
	ErrInvalidAPIKey = errors.New("reseller: the API key is not valid")
	ErrAPIDisabled   = errors.New("reseller: the API is not turned on for this reseller")
	ErrTooManyKeys   = errors.New("reseller: too many API keys")
	ErrSpendLimit    = errors.New("reseller: the 24-hour spending limit is reached")
	// ErrReferenceUsed: the reference belongs to a different order.
	ErrReferenceUsed = errors.New("reseller: the reference was used for a different order")
)

// Reauther re-checks who is asking before a key is made: the password, and
// an authenticator code when two-factor authentication is on
// (*auth.Passkeys).
type Reauther interface {
	Reauthenticate(ctx context.Context, p *authctx.Principal, re auth.Reauth) error
	// LockLiveSession locks the caller's users row and refuses a session
	// that ended meanwhile, so that no key is made after a password reset.
	LockLiveSession(ctx context.Context, tx pgx.Tx, p *authctx.Principal) error
}

// WithReauth sets what confirms the caller of CreateAPIKey. Without it no
// key can be made.
func (s *Service) WithReauth(r Reauther) *Service {
	s.reauth = r
	return s
}

// APIKey is a key as its owner and administrators see it; never the key.
type APIKey struct {
	ID   uuid.UUID
	Name string
	// Hint is the key's last four characters.
	Hint   string
	Scopes []string
	// LimitMinor is the most the key may spend in any 24 hours; nil for a
	// key that only reads.
	LimitMinor *int64
	AllowedIPs []netip.Prefix
	// SpentMinor is what it spent in the last 24 hours.
	SpentMinor int64
	CreatedAt  time.Time
	// LastUsedAt is at most a minute behind.
	LastUsedAt *time.Time
	LastUsedIP *netip.Addr
	RevokedAt  *time.Time
}

// APIAccess is a reseller's use of the API.
type APIAccess struct {
	Enabled bool
	// LimitMinor is the most all keys together may spend in any 24 hours;
	// nil until an administrator set it.
	LimitMinor *int64
	// SpentMinor is what they spent in the last 24 hours.
	SpentMinor int64
	Currency   string
	// Keys: keys in use first, then revoked ones, each newest first.
	Keys []*APIKey
}

// NewAPIKey describes a key to make.
type NewAPIKey struct {
	Name       string
	Scopes     []string
	LimitMinor *int64
	AllowedIPs []string
}

// hashKey is what is stored of a key. Keys are 256 random bits, so a plain
// hash cannot be reversed by guessing.
func hashKey(key string) []byte {
	h := sha256.Sum256([]byte(key))
	return h[:]
}

func newKey() (string, error) {
	b := make([]byte, keyBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return KeyPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// IsAPIKey reports whether a bearer token is meant as a reseller API key.
func IsAPIKey(token string) bool { return strings.HasPrefix(token, KeyPrefix) }

// AuthenticateKey returns the principal of a request made with an API key:
// the reseller's account, limited to the key's scopes and without any of
// the account's staff permissions, or *ratelimit.ExceededError when the key
// was used too often. The key, the reseller's API switch and
// the account are read from the database every time, so turning any of them
// off works at once.
func (s *Service) AuthenticateKey(ctx context.Context, token string) (*authctx.Principal, error) {
	if !IsAPIKey(token) || len(token) != len(KeyPrefix)+base64.RawURLEncoding.EncodedLen(keyBytes) {
		return nil, ErrInvalidAPIKey
	}
	var (
		p       authctx.Principal
		k       authctx.APIKey
		allowed []netip.Prefix
		stale   bool
	)
	err := s.pool.QueryRow(ctx, `SELECT k.id, k.scopes, k.allowed_ips,
			k.last_used_at IS NULL OR k.last_used_at < now() - make_interval(secs => $2::float8), u.id, u.email, u.status
		FROM reseller_api_keys k JOIN resellers r ON r.id = k.reseller_id JOIN users u ON u.id = r.user_id
		WHERE k.key_hash = $1 AND k.revoked_at IS NULL AND r.api_enabled AND u.status = 'active'`,
		hashKey(token), lastUsedEvery.Seconds()).Scan(&k.ID, &k.Scopes, &allowed, &stale, &p.UserID, &p.Email, &p.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidAPIKey
	}
	if err != nil {
		return nil, fmt.Errorf("reseller: look up API key: %w", err)
	}
	ip, known := reqctx.ClientIP(ctx)
	ip = ip.Unmap()
	if len(allowed) > 0 && (!known || !slices.ContainsFunc(allowed, func(n netip.Prefix) bool { return n.Contains(ip) })) {
		return nil, ErrInvalidAPIKey
	}
	// Counted once the key and the address are right, so nobody else can use
	// up a key's requests.
	if err := ratelimit.Enforce(ctx, s.limiter, ruleAPIKey, k.ID.String()); err != nil {
		return nil, err
	}
	if stale {
		var from *netip.Addr
		if known {
			from = &ip
		}
		if _, err := s.pool.Exec(ctx, `UPDATE reseller_api_keys SET last_used_at = now(), last_used_ip = $2 WHERE id = $1`, k.ID, from); err != nil {
			// Only information: the request goes on.
			s.log.WarnContext(ctx, "could not record the use of an API key", slog.String("reseller_key_id", k.ID.String()), slog.Any("error", err))
		}
	}
	p.APIKey = &k
	return &p, nil
}

// keyID returns the ID of the API key p acts with, if any.
func keyID(p *authctx.Principal) *uuid.UUID {
	if p.APIKey == nil {
		return nil
	}
	return &p.APIKey.ID
}

// liveKey checks, on a locked reseller, that the key p acts with (if any)
// still works: revoking a key and turning the API off take the same lock,
// so once they return no purchase of the key can follow.
func liveKey(ctx context.Context, tx pgx.Tx, r *Reseller, p *authctx.Principal) error {
	if p.APIKey == nil {
		return nil
	}
	if !r.APIEnabled {
		return ErrInvalidAPIKey
	}
	var live bool
	err := tx.QueryRow(ctx, `SELECT revoked_at IS NULL FROM reseller_api_keys WHERE id = $1 AND reseller_id = $2`, p.APIKey.ID, r.ID).Scan(&live)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live) {
		return ErrInvalidAPIKey
	}
	return err
}

// checkSpend refuses a purchase of amount with an API key that would take
// the key, or all of the reseller's keys together, over their limit for any
// 24 hours. The reseller row must be locked, so purchases cannot pass the
// limit side by side. Purchases made in the dashboard do not count.
func checkSpend(ctx context.Context, tx pgx.Tx, r *Reseller, p *authctx.Principal, amount int64) error {
	if p.APIKey == nil {
		return nil
	}
	var (
		limit        *int64
		byKey, byAll int64
	)
	if err := tx.QueryRow(ctx, `SELECT k.daily_limit_minor,
			COALESCE(sum(-t.amount_minor) FILTER (WHERE t.api_key_id = k.id), 0)::bigint, COALESCE(sum(-t.amount_minor), 0)::bigint
		FROM reseller_api_keys k LEFT JOIN reseller_transactions t ON t.reseller_id = k.reseller_id AND t.api_key_id IS NOT NULL
			AND t.created_at > now() - make_interval(secs => $3::float8)
		WHERE k.id = $1 AND k.reseller_id = $2 GROUP BY k.id`, p.APIKey.ID, r.ID, spendWindow.Seconds()).Scan(&limit, &byKey, &byAll); err != nil {
		return err
	}
	if limit == nil || r.APILimitMinor == nil {
		return ErrForbidden
	}
	if amount > *limit-byKey || amount > *r.APILimitMinor-byAll {
		return ErrSpendLimit
	}
	return nil
}

// boughtWithKey reports whether p's API key bought the batch. A key gives
// out only the numbers it paid for: the reseller's other stock is not
// covered by its spending limit.
func (s *Service) boughtWithKey(ctx context.Context, p *authctx.Principal, resellerID, batchID uuid.UUID) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM reseller_transactions
		WHERE reseller_id = $1 AND card_batch_id = $2 AND api_key_id = $3)`, resellerID, batchID, p.APIKey.ID).Scan(&ok)
	return ok, err
}

// apiAccess loads a reseller's API settings and keys.
func (s *Service) apiAccess(ctx context.Context, r *Reseller) (*APIAccess, error) {
	out := &APIAccess{Enabled: r.APIEnabled, LimitMinor: r.APILimitMinor, Currency: r.Currency, Keys: []*APIKey{}}
	if err := s.pool.QueryRow(ctx, `SELECT COALESCE(sum(-amount_minor), 0)::bigint FROM reseller_transactions
		WHERE reseller_id = $1 AND api_key_id IS NOT NULL AND created_at > now() - make_interval(secs => $2::float8)`,
		r.ID, spendWindow.Seconds()).Scan(&out.SpentMinor); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+keyColumns+` FROM reseller_api_keys k WHERE k.reseller_id = $1
		ORDER BY k.revoked_at IS NOT NULL, k.created_at DESC, k.id LIMIT $2`, r.ID, maxKeysListed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out.Keys = append(out.Keys, k)
	}
	return out, rows.Err()
}

const keyColumns = `k.id, k.name, k.key_hint, k.scopes, k.daily_limit_minor, k.allowed_ips, k.created_at, k.last_used_at, k.last_used_ip, k.revoked_at,
	COALESCE((SELECT sum(-t.amount_minor) FROM reseller_transactions t WHERE t.reseller_id = k.reseller_id AND t.api_key_id = k.id
		AND t.created_at > now() - interval '24 hours'), 0)::bigint`

func scanKey(row pgx.Row) (*APIKey, error) {
	var k APIKey
	err := row.Scan(&k.ID, &k.Name, &k.Hint, &k.Scopes, &k.LimitMinor, &k.AllowedIPs, &k.CreatedAt, &k.LastUsedAt, &k.LastUsedIP, &k.RevokedAt, &k.SpentMinor)
	return &k, err
}

// APIAccess returns the caller's API settings and keys.
func (s *Service) APIAccess(ctx context.Context, p *authctx.Principal) (*APIAccess, error) {
	if p.APIKey != nil {
		return nil, ErrForbidden
	}
	r, err := s.mine(ctx, p)
	if err != nil {
		return nil, err
	}
	return s.apiAccess(ctx, r)
}

// validate checks a new key and returns its networks.
func (n *NewAPIKey) validate() ([]netip.Prefix, error) {
	var fe []users.FieldError
	bad := func(field, reason string) { fe = append(fe, users.FieldError{Field: field, Reason: reason}) }
	var ok bool
	if n.Name, ok = cleanText(n.Name, maxKeyNameChars); !ok {
		bad("name", fmt.Sprintf("is required: at most %d characters without control characters", maxKeyNameChars))
	}
	n.Scopes = slices.Clone(n.Scopes) // the caller's slice stays as it was
	slices.Sort(n.Scopes)
	n.Scopes = slices.Compact(n.Scopes)
	for _, sc := range n.Scopes {
		if sc != ScopeCards && sc != ScopeCustomers {
			bad("scopes", "must be cards or customers")
			break
		}
	}
	switch {
	case len(n.Scopes) == 0 && n.LimitMinor != nil:
		bad("daily_limit_minor", "is only for a key that can spend")
	case len(n.Scopes) > 0 && (n.LimitMinor == nil || *n.LimitMinor < 1 || *n.LimitMinor > MaxAPILimit):
		bad("daily_limit_minor", fmt.Sprintf("is required: 1 to %d (minor units)", int64(MaxAPILimit)))
	}
	nets := []netip.Prefix{}
	if len(n.AllowedIPs) > MaxAllowedIPs {
		bad("allowed_ips", fmt.Sprintf("must have at most %d entries", MaxAllowedIPs))
	} else {
		for _, raw := range n.AllowedIPs {
			net, ok := parseNetwork(raw)
			if !ok {
				bad("allowed_ips", "must be IP addresses or networks such as 203.0.113.7 or 203.0.113.0/24")
				break
			}
			if !slices.Contains(nets, net) {
				nets = append(nets, net)
			}
		}
	}
	if len(fe) > 0 {
		return nil, &users.ValidationError{Fields: fe}
	}
	return nets, nil
}

// parseNetwork reads an address or a CIDR network (host bits are cleared).
// A network of every address is refused: leave the list empty instead.
func parseNetwork(s string) (netip.Prefix, bool) {
	s = strings.TrimSpace(s)
	if a, err := netip.ParseAddr(s); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	n, err := netip.ParsePrefix(s)
	if err != nil || n.Bits() == 0 || n.Addr().Is4In6() {
		return netip.Prefix{}, false
	}
	return n.Masked(), true
}

// cleanText trims s and reports whether it has 1 to limit characters and no
// control characters.
func cleanText(s string, limit int) (string, bool) {
	s = strings.TrimSpace(s)
	return s, s != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0
}

// CreateAPIKey makes a key for the caller and returns it: the only time it
// is shown. The caller confirms with their password (and an authenticator
// code when two-factor authentication is on) and is told by e-mail. A key
// cannot make keys.
func (s *Service) CreateAPIKey(ctx context.Context, p *authctx.Principal, n NewAPIKey, re auth.Reauth) (string, *APIKey, error) {
	if p.APIKey != nil || s.reauth == nil {
		return "", nil, ErrForbidden
	}
	nets, err := n.validate()
	if err != nil {
		return "", nil, err
	}
	// Checked again under the lock; here first, so that an authenticator
	// code is not used up for nothing.
	r, err := s.mine(ctx, p)
	if err != nil {
		return "", nil, err
	}
	if err := s.mayCreateKey(ctx, s.pool, r, n); err != nil {
		return "", nil, err
	}
	if err := s.reauth.Reauthenticate(ctx, p, re); err != nil {
		return "", nil, err
	}
	key, err := newKey()
	if err != nil {
		return "", nil, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return "", nil, err
	}
	var out *APIKey
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.reauth.LockLiveSession(ctx, tx, p); err != nil {
			return err
		}
		r, err := active(ctx, tx, p)
		if err != nil {
			return err
		}
		if err := s.mayCreateKey(ctx, tx, r, n); err != nil {
			return err
		}
		if out, err = scanKey(tx.QueryRow(ctx, `WITH k AS (
				INSERT INTO reseller_api_keys (id, reseller_id, name, key_hash, key_hint, scopes, daily_limit_minor, allowed_ips)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *)
			SELECT `+keyColumns+` FROM k`, id, r.ID, n.Name, hashKey(key), key[len(key)-4:], nonNil(n.Scopes), n.LimitMinor, nets)); err != nil {
			return fmt.Errorf("reseller: insert API key: %w", err)
		}
		if _, err := notifications.Notify(ctx, tx, p.UserID, notifications.ResellerAPIKeyCreated, id.String(),
			map[string]string{"occurred_at": out.CreatedAt.UTC().Format(time.RFC3339), "name": n.Name}); err != nil {
			return err
		}
		e := audit.User(p.UserID, "reseller.key_created").Target("reseller_key", id.String()).
			With("reseller_id", r.ID.String()).With("name", n.Name).With("scopes", nonNil(n.Scopes)).With("allowed_ips", len(nets))
		if n.LimitMinor != nil {
			e = e.With("daily_limit_minor", *n.LimitMinor)
		}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return "", nil, err
	}
	return key, out, nil
}

// mayCreateKey checks what the reseller's settings allow for a new key.
func (s *Service) mayCreateKey(ctx context.Context, db database.DBTX, r *Reseller, n NewAPIKey) error {
	if r.Status != StatusActive {
		return ErrSuspended
	}
	if !r.APIEnabled || r.APILimitMinor == nil {
		return ErrAPIDisabled
	}
	if n.LimitMinor != nil && *n.LimitMinor > *r.APILimitMinor {
		return &users.ValidationError{Fields: []users.FieldError{{Field: "daily_limit_minor",
			Reason: fmt.Sprintf("must be at most the reseller's own limit, %d (minor units)", *r.APILimitMinor)}}}
	}
	var live int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM reseller_api_keys WHERE reseller_id = $1 AND revoked_at IS NULL`, r.ID).Scan(&live); err != nil {
		return err
	}
	if live >= MaxAPIKeys {
		return ErrTooManyKeys
	}
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// RevokeAPIKey turns one of the caller's keys off for good. Revoking a
// revoked key changes nothing.
func (s *Service) RevokeAPIKey(ctx context.Context, p *authctx.Principal, id uuid.UUID) (*APIKey, error) {
	if p.APIKey != nil {
		return nil, ErrForbidden
	}
	var out *APIKey
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := me(ctx, tx, p, true)
		if err != nil {
			return err
		}
		out, err = revokeKey(ctx, tx, r, p, id, "reseller.key_revoked")
		return err
	})
	return out, err
}

// revokeKey revokes a key of a locked reseller and audits it as action.
func revokeKey(ctx context.Context, tx pgx.Tx, r *Reseller, p *authctx.Principal, id uuid.UUID, action string) (*APIKey, error) {
	tag, err := tx.Exec(ctx, `UPDATE reseller_api_keys SET revoked_at = now(), revoked_by = $3
		WHERE id = $1 AND reseller_id = $2 AND revoked_at IS NULL`, id, r.ID, p.UserID)
	if err != nil {
		return nil, err
	}
	k, err := scanKey(tx.QueryRow(ctx, `SELECT `+keyColumns+` FROM reseller_api_keys k WHERE k.id = $1 AND k.reseller_id = $2`, id, r.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil || tag.RowsAffected() == 0 {
		return k, err
	}
	return k, audit.Record(ctx, tx, audit.User(p.UserID, action).Target("reseller_key", id.String()).
		With("reseller_id", r.ID.String()).With("name", k.Name))
}

// revokeAll revokes every key of the reseller with account userID, whose
// users row the caller holds locked, and returns how many.
func revokeAll(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE reseller_api_keys SET revoked_at = now()
		WHERE revoked_at IS NULL AND reseller_id = (SELECT id FROM resellers WHERE user_id = $1)`, userID)
	return tag.RowsAffected(), err
}

// PasswordReset revokes the account's API keys (auth.PasswordResetHook):
// whoever knew the old password may have made one.
func (s *Service) PasswordReset(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	n, err := revokeAll(ctx, tx, userID)
	if err != nil || n == 0 {
		return err
	}
	return audit.Record(ctx, tx, audit.User(userID, "reseller.keys_revoked").Target("user", userID.String()).
		With("count", n).With("reason", "password_reset"))
}

// --- administration ------------------------------------------------------------

// AdminAPIAccess returns a reseller's API settings and keys (resellers:read).
func (s *Service) AdminAPIAccess(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*APIAccess, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	r, err := get(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	return s.apiAccess(ctx, r)
}

// SetAPIAccess turns a reseller's use of the API on or off and sets what
// all its keys together may spend in any 24 hours (resellers:write). Off,
// none of its keys works; they work again when it is turned on.
func (s *Service) SetAPIAccess(ctx context.Context, actor *authctx.Principal, id uuid.UUID, enabled bool, limitMinor *int64, reason string) (*APIAccess, error) {
	reason, err := users.ValidateReason(reason)
	if err != nil {
		return nil, err
	}
	if limitMinor != nil && (*limitMinor < 1 || *limitMinor > MaxAPILimit) || enabled && limitMinor == nil {
		return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "daily_limit_minor",
			Reason: fmt.Sprintf("is required to turn the API on: 1 to %d (minor units)", int64(MaxAPILimit))}}}
	}
	var out *Reseller
	err = s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		var err error
		if out, err = scanReseller(tx.QueryRow(ctx, `UPDATE resellers SET api_enabled = $2, api_daily_limit_minor = COALESCE($3, api_daily_limit_minor)
			WHERE id = $1 RETURNING `+resellerColumns, id, enabled, limitMinor)); err != nil {
			return err
		}
		e := audit.User(actor.UserID, "admin.reseller_api_changed").Target("reseller", id.String()).
			With("enabled", enabled).With("enabled_before", r.APIEnabled).With("reason", reason)
		if out.APILimitMinor != nil {
			e = e.With("daily_limit_minor", *out.APILimitMinor)
		}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	return s.apiAccess(ctx, out)
}

// AdminRevokeAPIKey turns one of a reseller's keys off for good
// (resellers:write).
func (s *Service) AdminRevokeAPIKey(ctx context.Context, actor *authctx.Principal, id, keyID uuid.UUID) (*APIKey, error) {
	var out *APIKey
	err := s.manage(ctx, actor, id, func(tx pgx.Tx, r *Reseller) error {
		var err error
		out, err = revokeKey(ctx, tx, r, actor, keyID, "admin.reseller_key_revoked")
		return err
	})
	return out, err
}
