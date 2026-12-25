// Package devices owns client devices and their public keys: registration
// within the subscription's device limit, key rotation, revocation and
// listing. A device either registers its own X25519 public key (its private
// key never reaches the Core), or registers without one and the Core
// generates the key pair and keeps the private key sealed (ADR-0034,
// sealed.go), so its configuration can be shown again at any time.
// Design: docs/modules/devices.md.
//
// Locking order (to stay deadlock-free with other modules): the owning user
// row first (FOR SHARE for the user's own requests, FOR UPDATE through
// users.Service.CheckManage for administrators), then the subscription or
// device row, and audit.Record last.
package devices

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/ratelimit"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/sessions"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Platform of a device.
type Platform string

// Supported platforms.
const (
	PlatformAndroid Platform = "android"
	PlatformIOS     Platform = "ios"
	PlatformWindows Platform = "windows"
	PlatformMacOS   Platform = "macos"
	PlatformLinux   Platform = "linux"
)

// ValidPlatform reports whether p is supported.
func ValidPlatform(p Platform) bool {
	switch p {
	case PlatformAndroid, PlatformIOS, PlatformWindows, PlatformMacOS, PlatformLinux:
		return true
	}
	return false
}

// Status of a device.
type Status string

// Device statuses.
const (
	StatusActive  Status = "active"
	StatusRevoked Status = "revoked"
)

// Permissions used by this module (members of the admin catalogue).
const (
	PermRead   authctx.Permission = "devices:read"
	PermRevoke authctx.Permission = "devices:revoke"
)

// Rate limits (fail closed: device churn enqueues revocation work).
var (
	ruleRegister = ratelimit.Rule{Name: "devices.register.user", Limit: 10, Window: time.Hour}
	ruleRotate   = ratelimit.Rule{Name: "devices.rotate_key.user", Limit: 10, Window: time.Hour}
)

// Errors.
var (
	ErrNotFound             = errors.New("devices: device not found")
	ErrKeyInUse             = errors.New("devices: this public key is already registered (keys are never reused)")
	ErrLimitReached         = errors.New("devices: the subscription's device limit is reached")
	ErrSubscriptionRequired = errors.New("devices: an active subscription is required")
	ErrRevoked              = errors.New("devices: the device is revoked")
	ErrForbidden            = errors.New("devices: forbidden")
)

// LimitError is ErrLimitReached with the limit that applied.
type LimitError struct{ Limit int }

func (e *LimitError) Error() string { return fmt.Sprintf("%v (%d)", ErrLimitReached, e.Limit) }

// Is makes errors.Is(err, ErrLimitReached) true.
func (e *LimitError) Is(target error) bool { return target == ErrLimitReached }

// Device is a registered client with its current public key (nil once
// revoked).
type Device struct {
	ID            uuid.UUID
	UserID        uuid.UUID
	Name          string
	Platform      Platform
	AppVersion    *string
	Status        Status
	RevokedAt     *time.Time
	RevokedReason *string
	RevokedBy     *uuid.UUID
	LastSeenAt    *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	KeyID         *uuid.UUID
	PublicKey     []byte
	KeyCreatedAt  *time.Time
	// PrivateKeyStored reports that the Core holds the current key's private
	// key (a Core-generated key, ADR-0034).
	PrivateKeyStored bool
	// LastIP and LastViaNode: the address of the last successful connect
	// and whether it came through a node (ADR-0049). LastCountry, LastCity
	// and LastLocationAt: the last connect that had a location. The last
	// point (last_lat, last_lon) steers placement only and is not read
	// here.
	LastIP         *string
	LastViaNode    *bool
	LastCountry    *string
	LastCity       *string
	LastLocationAt *time.Time
	// VPNIP, VPNCountry and VPNSeenAt: where the device's tunnel came from,
	// as its node reported it (ADR-0058): the latest address of its latest
	// session that has one, and that session's latest handshake.
	VPNIP      *string
	VPNCountry *string
	VPNSeenAt  *time.Time
}

// Manager authorises administrative actions (implemented by *users.Service).
type Manager interface {
	CheckManage(ctx context.Context, tx pgx.Tx, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
	// CheckRead is CheckManage's read-only form (no lock, self allowed),
	// for what is recorded about where a user's devices connect from.
	CheckRead(ctx context.Context, db database.DBTX, actor *authctx.Principal, target uuid.UUID, perm authctx.Permission) (*users.User, error)
}

// Service implements device use cases.
type Service struct {
	pool    *pgxpool.Pool
	manager Manager
	limiter ratelimit.Hitter
	events  *prometheus.CounterVec
	// sealer seals Core-generated private keys; nil means a device must
	// bring its own public key (ErrKeyGeneration).
	sealer *KeySealer
}

// NewService returns the service. reg and sealer may be nil.
func NewService(pool *pgxpool.Pool, manager Manager, limiter ratelimit.Hitter, reg prometheus.Registerer, sealer *KeySealer) *Service {
	s := &Service{pool: pool, manager: manager, limiter: limiter, sealer: sealer}
	s.events = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "routevpn", Subsystem: "device", Name: "events_total",
		Help: "Device registrations, key rotations and revocations.",
	}, []string{"event"})
	if reg != nil {
		reg.MustRegister(s.events)
	}
	return s
}

const deviceColumns = `d.id, d.user_id, d.name, d.platform, d.app_version, d.status, d.revoked_at, d.revoked_reason,
	d.revoked_by, d.last_seen_at, d.created_at, d.updated_at, k.id, k.public_key, k.created_at,
	k.private_key_sealed IS NOT NULL, host(d.last_ip), d.last_via_node, d.last_country, d.last_city, d.last_location_at,
	host(v.last_ip), v.last_country, v.last_handshake_at`

// deviceFrom reads the latest session with an address from
// vpn_sessions_device_origin_idx.
const deviceFrom = ` FROM devices d LEFT JOIN device_keys k ON k.device_id = d.id AND k.revoked_at IS NULL
	LEFT JOIN LATERAL (SELECT s.last_ip, s.last_country, s.last_handshake_at FROM vpn_sessions s
		WHERE s.device_id = d.id AND s.last_ip IS NOT NULL ORDER BY s.last_handshake_at DESC LIMIT 1) v ON true`

func scanDevice(row pgx.Row) (*Device, error) {
	var d Device
	var platform, status string
	err := row.Scan(&d.ID, &d.UserID, &d.Name, &platform, &d.AppVersion, &status, &d.RevokedAt, &d.RevokedReason,
		&d.RevokedBy, &d.LastSeenAt, &d.CreatedAt, &d.UpdatedAt, &d.KeyID, &d.PublicKey, &d.KeyCreatedAt, &d.PrivateKeyStored,
		&d.LastIP, &d.LastViaNode, &d.LastCountry, &d.LastCity, &d.LastLocationAt, &d.VPNIP, &d.VPNCountry, &d.VPNSeenAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("devices: scan: %w", err)
	}
	d.Platform, d.Status = Platform(platform), Status(status)
	return &d, nil
}

func get(ctx context.Context, db database.DBTX, id uuid.UUID) (*Device, error) {
	return scanDevice(db.QueryRow(ctx, `SELECT `+deviceColumns+deviceFrom+` WHERE d.id = $1`, id))
}

// lockOwned locks the user row (shared) and then the device row, which must
// belong to the user.
func lockOwned(ctx context.Context, tx pgx.Tx, userID, id uuid.UUID) (Status, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR SHARE`, userID); err != nil {
		return "", err
	}
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM devices WHERE id = $1 AND user_id = $2 FOR UPDATE`, id, userID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return Status(status), err
}

// Input is a registration request. An empty PublicKey asks the Core to
// generate the key pair and keep the private key (ADR-0034).
type Input struct {
	Name       string
	Platform   Platform
	AppVersion string
	PublicKey  string
}

const publicKeyReason = "must be a 32-byte X25519 public key in standard base64 (not a low-order or non-canonical point)"

// parseOptionalKey parses a client's public key; "" means a Core-generated
// key and returns nil.
func parseOptionalKey(s string) ([]byte, error) {
	if s == "" {
		return nil, nil
	}
	return ParsePublicKey(s)
}

var appVersionPattern = regexp.MustCompile(`^[0-9A-Za-z.+_-]{1,32}$`)

func validName(s string) (string, bool) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	return s, n >= 1 && n <= 64 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (in *Input) validate() ([]byte, error) {
	var fe []users.FieldError
	var ok bool
	if in.Name, ok = validName(in.Name); !ok {
		fe = append(fe, users.FieldError{Field: "name", Reason: "must be 1-64 characters without control characters"})
	}
	if !ValidPlatform(in.Platform) {
		fe = append(fe, users.FieldError{Field: "platform", Reason: "must be one of android, ios, windows, macos, linux"})
	}
	if in.AppVersion != "" && !appVersionPattern.MatchString(in.AppVersion) {
		fe = append(fe, users.FieldError{Field: "app_version", Reason: "must be 1-32 characters: letters, digits, '.', '+', '_' or '-'"})
	}
	key, err := parseOptionalKey(in.PublicKey)
	if err != nil {
		if !errors.Is(err, ErrInvalidPublicKey) {
			return nil, err
		}
		fe = append(fe, users.FieldError{Field: "public_key", Reason: publicKeyReason})
	}
	if len(fe) > 0 {
		return nil, &users.ValidationError{Fields: fe}
	}
	return key, nil
}

// Validate checks a registration request without registering it (field
// errors as *users.ValidationError). RegisterTx checks it again.
func (in Input) Validate() error {
	_, err := in.validate()
	return err
}

func keyInUse(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.ConstraintName == "device_keys_public_key_uq"
}

// insertKey adds the device's active key. A nil key makes the Core generate
// the key pair and store the private key sealed (ADR-0034).
func (s *Service) insertKey(ctx context.Context, tx pgx.Tx, deviceID uuid.UUID, key []byte) (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	var sealed []byte
	if key == nil {
		if s.sealer == nil {
			return uuid.Nil, ErrKeyGeneration
		}
		private, public, err := GenerateKeyPair()
		if err != nil {
			return uuid.Nil, fmt.Errorf("devices: generate key: %w", err)
		}
		sealed, err = s.sealer.Seal(id, private)
		clear(private)
		if err != nil {
			return uuid.Nil, fmt.Errorf("devices: seal key: %w", err)
		}
		key = public
	}
	if _, err := tx.Exec(ctx, `INSERT INTO device_keys (id, device_id, public_key, private_key_sealed) VALUES ($1, $2, $3, $4)`,
		id, deviceID, key, sealed); err != nil {
		if keyInUse(err) {
			return uuid.Nil, ErrKeyInUse
		}
		return uuid.Nil, fmt.Errorf("devices: insert key: %w", err)
	}
	return id, nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Register adds a device for the caller. It requires an active subscription
// and enforces its device limit; the subscription row is locked, so
// concurrent registrations cannot exceed the limit. A card account
// (ADR-0031) has at most one active device, whatever its plan allows.
func (s *Service) Register(ctx context.Context, p *authctx.Principal, in Input) (*Device, error) {
	key, err := in.validate()
	if err != nil {
		return nil, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRegister, "user:"+p.UserID.String()); err != nil {
		return nil, err
	}
	var out *Device
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		out, err = s.register(ctx, tx, p.UserID, in, key)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("registered").Inc()
	return out, nil
}

// RegisterTx adds a device for userID inside tx, under the same rules as
// Register but without its rate limit: the card activation that calls it
// is rate limited itself. The metric is not updated here, because tx can
// still roll back: the caller calls Counted once tx has committed.
func (s *Service) RegisterTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, in Input) (*Device, error) {
	key, err := in.validate()
	if err != nil {
		return nil, err
	}
	return s.register(ctx, tx, userID, in, key)
}

// Counted updates the device event metric for changes that RegisterTx
// (event "registered") and RevokeAllTx (event "revoked") made in a
// transaction that has since committed.
func (s *Service) Counted(event string, n int) {
	if n > 0 {
		s.events.WithLabelValues(event).Add(float64(n))
	}
}

func (s *Service) register(ctx context.Context, tx pgx.Tx, userID uuid.UUID, in Input, key []byte) (*Device, error) {
	// The account row is locked for share so a concurrent deletion waits;
	// a card account has its plan's device limit, like an e-mail account
	// (amendment of 2026-12-18 to ADR-0031).
	var kind string
	err := tx.QueryRow(ctx, `SELECT kind FROM users WHERE id = $1 FOR SHARE`, userID).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSubscriptionRequired // no account, so no subscription (as before kinds)
	}
	if err != nil {
		return nil, err
	}
	sub, err := subscriptions.ActiveForUpdate(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if sub == nil {
		return nil, ErrSubscriptionRequired
	}
	limit := sub.DeviceLimit
	var active int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM devices WHERE user_id = $1 AND status = 'active'`, userID).Scan(&active); err != nil {
		return nil, err
	}
	if active >= limit {
		return nil, &LimitError{Limit: limit}
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO devices (id, user_id, name, platform, app_version) VALUES ($1, $2, $3, $4, $5)`,
		id, userID, in.Name, string(in.Platform), nullable(in.AppVersion)); err != nil {
		return nil, fmt.Errorf("devices: insert: %w", err)
	}
	if _, err := s.insertKey(ctx, tx, id, key); err != nil {
		return nil, err
	}
	out, err := get(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	return out, audit.Record(ctx, tx, audit.User(userID, "devices.registered").Target("device", id.String()).
		With("platform", string(in.Platform)).With("subscription_id", sub.ID.String()).With("key_custody", custody(key)))
}

// RevokeAllTx revokes every active device of userID inside tx and queues
// their peers for removal. reason is a devices.revoked_reason value.
// It returns how many devices were revoked; the caller passes that to
// Counted once tx has committed.
func (s *Service) RevokeAllTx(ctx context.Context, tx pgx.Tx, userID uuid.UUID, reason string, by *uuid.UUID) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM devices WHERE user_id = $1 AND status = 'active' ORDER BY id FOR UPDATE`, userID)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := revokeLocked(ctx, tx, id, reason, by); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// List returns the caller's devices, newest first (status "" = all).
func (s *Service) List(ctx context.Context, p *authctx.Principal, status Status) ([]*Device, error) {
	return list(ctx, s.pool, p.UserID, status)
}

func list(ctx context.Context, db database.DBTX, userID uuid.UUID, status Status) ([]*Device, error) {
	q := `SELECT ` + deviceColumns + deviceFrom + ` WHERE d.user_id = $1`
	args := []any{userID}
	if status != "" {
		q += ` AND d.status = $2`
		args = append(args, string(status))
	}
	q += ` ORDER BY d.created_at DESC, d.id DESC LIMIT 500`
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("devices: list: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Device, error) { return scanDevice(r) })
}

// Get returns one of the caller's devices. Another user's device is
// reported as not found.
func (s *Service) Get(ctx context.Context, p *authctx.Principal, id uuid.UUID) (*Device, error) {
	d, err := get(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	if d.UserID != p.UserID {
		return nil, ErrNotFound
	}
	return d, nil
}

// Patch edits a device's name or reported app version.
type Patch struct {
	Name            *string
	AppVersion      *string
	ClearAppVersion bool
}

// Update applies a patch to one of the caller's active devices.
func (s *Service) Update(ctx context.Context, p *authctx.Principal, id uuid.UUID, patch Patch) (*Device, error) {
	var fe []users.FieldError
	if patch.Name != nil {
		v, ok := validName(*patch.Name)
		if !ok {
			fe = append(fe, users.FieldError{Field: "name", Reason: "must be 1-64 characters without control characters"})
		}
		patch.Name = &v
	}
	if patch.AppVersion != nil && !appVersionPattern.MatchString(*patch.AppVersion) {
		fe = append(fe, users.FieldError{Field: "app_version", Reason: "must be 1-32 characters: letters, digits, '.', '+', '_' or '-'"})
	}
	if len(fe) > 0 {
		return nil, &users.ValidationError{Fields: fe}
	}
	var out *Device
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := lockOwned(ctx, tx, p.UserID, id)
		if err != nil {
			return err
		}
		if status != StatusActive {
			return ErrRevoked
		}
		var fields []string
		if patch.Name != nil {
			if _, err := tx.Exec(ctx, `UPDATE devices SET name = $2 WHERE id = $1`, id, *patch.Name); err != nil {
				return err
			}
			fields = append(fields, "name")
		}
		if patch.ClearAppVersion || patch.AppVersion != nil {
			var v *string
			if !patch.ClearAppVersion {
				v = patch.AppVersion
			}
			if _, err := tx.Exec(ctx, `UPDATE devices SET app_version = $2 WHERE id = $1`, id, v); err != nil {
				return err
			}
			fields = append(fields, "app_version")
		}
		if out, err = get(ctx, tx, id); err != nil {
			return err
		}
		if len(fields) == 0 {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "devices.updated").Target("device", id.String()).With("fields", fields))
	})
	return out, err
}

// custody names who holds a new key's private key, for the audit log.
func custody(key []byte) string {
	if key == nil {
		return "core"
	}
	return "device"
}

// RotateKey replaces the device's key: with publicKey, or with a key pair the
// Core generates when publicKey is "" (ADR-0034). The old key is revoked
// (its stored private key, if any, is wiped by the database) and its peers
// are queued for removal. An active subscription is not required: rotating
// a key must always be possible.
func (s *Service) RotateKey(ctx context.Context, p *authctx.Principal, id uuid.UUID, publicKey string) (*Device, error) {
	key, err := parseOptionalKey(publicKey)
	if err != nil {
		if errors.Is(err, ErrInvalidPublicKey) {
			return nil, &users.ValidationError{Fields: []users.FieldError{{Field: "public_key", Reason: publicKeyReason}}}
		}
		return nil, err
	}
	if err := ratelimit.Enforce(ctx, s.limiter, ruleRotate, "user:"+p.UserID.String()); err != nil {
		return nil, err
	}
	var out *Device
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := lockOwned(ctx, tx, p.UserID, id)
		if err != nil {
			return err
		}
		if status != StatusActive {
			return ErrRevoked
		}
		var oldKey uuid.UUID
		err = tx.QueryRow(ctx, `
			UPDATE device_keys SET revoked_at = now(), revoked_reason = 'rotated'
			WHERE device_id = $1 AND revoked_at IS NULL RETURNING id`, id).Scan(&oldKey)
		if err != nil {
			return fmt.Errorf("devices: revoke old key: %w", err)
		}
		newKey, err := s.insertKey(ctx, tx, id, key)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE devices SET updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		if err := provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{DeviceKeyID: &oldKey, Reason: provisioning.ReasonKeyRotated}); err != nil {
			return err
		}
		if out, err = get(ctx, tx, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(p.UserID, "devices.key_rotated").Target("device", id.String()).
			With("old_key_id", oldKey.String()).With("new_key_id", newKey.String()).With("key_custody", custody(key)))
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("key_rotated").Inc()
	return out, nil
}

// revokeLocked revokes a locked active device and queues its peers for
// removal.
func revokeLocked(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string, by *uuid.UUID) error {
	if _, err := tx.Exec(ctx, `
		UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = $2, revoked_by = $3
		WHERE id = $1 AND status = 'active'`, id, reason, by); err != nil {
		return fmt.Errorf("devices: revoke: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE device_keys SET revoked_at = now(), revoked_reason = 'device_revoked'
		WHERE device_id = $1 AND revoked_at IS NULL`, id); err != nil {
		return fmt.Errorf("devices: revoke key: %w", err)
	}
	return provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{DeviceID: &id, Reason: provisioning.ReasonDeviceRevoked})
}

// Revoke revokes one of the caller's devices. Revoking an already revoked
// device succeeds without changes.
func (s *Service) Revoke(ctx context.Context, p *authctx.Principal, id uuid.UUID) error {
	changed := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		status, err := lockOwned(ctx, tx, p.UserID, id)
		if err != nil {
			return err
		}
		if status != StatusActive {
			return nil
		}
		uid := p.UserID
		if err := revokeLocked(ctx, tx, id, "user", &uid); err != nil {
			return err
		}
		changed = true
		return audit.Record(ctx, tx, audit.User(p.UserID, "devices.revoked").Target("device", id.String()))
	})
	if err == nil && changed {
		s.events.WithLabelValues("revoked").Inc()
	}
	return err
}

// AdminList returns a user's devices (status "" = all). When the user is
// more privileged than the actor (users.Service.CheckRead) the devices are
// listed without their addresses and locations (ADR-0049, ADR-0058).
func (s *Service) AdminList(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, status Status) ([]*Device, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	sees, err := s.seesWhereabouts(ctx, actor, userID)
	if err != nil {
		return nil, err
	}
	out, err := list(ctx, s.pool, userID, status)
	if err != nil {
		return nil, err
	}
	if !sees {
		for _, d := range out {
			d.hideWhereabouts()
		}
	}
	return out, nil
}

// AdminGet returns one device, without its addresses and locations when its
// owner is more privileged than the actor (as AdminList).
func (s *Service) AdminGet(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Device, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	d, err := get(ctx, s.pool, id)
	if err != nil {
		return nil, err
	}
	sees, err := s.seesWhereabouts(ctx, actor, d.UserID)
	if err != nil {
		return nil, err
	}
	if !sees {
		d.hideWhereabouts()
	}
	return d, nil
}

// seesWhereabouts reports whether actor, who holds PermRead, may see where
// owner's devices connected from: the read-only privilege hierarchy
// (Manager.CheckRead), so support staff never learn where a superadmin is.
// Their own devices are always shown. users.ErrNotFound: no such account.
func (s *Service) seesWhereabouts(ctx context.Context, actor *authctx.Principal, owner uuid.UUID) (bool, error) {
	_, err := s.manager.CheckRead(ctx, s.pool, actor, owner, PermRead)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, users.ErrForbidden):
		return false, nil
	default:
		return false, err
	}
}

// hideWhereabouts clears the last address and location (ADR-0049) and
// where the VPN connection came from (ADR-0058).
func (d *Device) hideWhereabouts() {
	d.LastIP, d.LastViaNode, d.LastCountry, d.LastCity, d.LastLocationAt = nil, nil, nil, nil, nil
	d.VPNIP, d.VPNCountry, d.VPNSeenAt = nil, nil, nil
}

// AdminRevoke revokes another user's device, subject to the privilege
// hierarchy (users.Service.CheckManage). The device is returned without its
// addresses and locations to staff who may revoke devices but not read them.
func (s *Service) AdminRevoke(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Device, error) {
	if !actor.Has(PermRevoke) {
		return nil, ErrForbidden
	}
	changed := false
	var out *Device
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var owner uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT user_id FROM devices WHERE id = $1`, id).Scan(&owner); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := s.manager.CheckManage(ctx, tx, actor, owner, PermRevoke); err != nil {
			return err
		}
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM devices WHERE id = $1 FOR UPDATE`, id).Scan(&status); err != nil {
			return err
		}
		if Status(status) == StatusActive {
			by := actor.UserID
			if err := revokeLocked(ctx, tx, id, "admin", &by); err != nil {
				return err
			}
			changed = true
		}
		var err error
		if out, err = get(ctx, tx, id); err != nil {
			return err
		}
		if !actor.Has(PermRead) {
			out.hideWhereabouts()
		}
		if !changed {
			return nil
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.device_revoked").Target("device", id.String()).
			With("user_id", owner.String()))
	})
	if err == nil && changed {
		s.events.WithLabelValues("revoked").Inc()
	}
	return out, err
}

// CountActive returns how many active devices a user has.
func (s *Service) CountActive(ctx context.Context, userID uuid.UUID) (int, error) {
	return ActiveCount(ctx, s.pool, userID)
}

// ActiveCount returns the number of the user's active devices.
func ActiveCount(ctx context.Context, db database.DBTX, userID uuid.UUID) (int, error) {
	var n int
	err := db.QueryRow(ctx, `SELECT count(*) FROM devices WHERE user_id = $1 AND status = 'active'`, userID).Scan(&n)
	return n, err
}

// AccountSuspended implements users.LifecycleHook: the user's peers are
// queued for removal; devices stay registered for when the account is
// reactivated. Hooks never write audit records (see subscriptions).
func (s *Service) AccountSuspended(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	return provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{UserID: &userID, Reason: provisioning.ReasonAccountSuspended})
}

// AccountDeleted implements users.LifecycleHook: every device is revoked and
// its name, app version and last address and location are erased, its
// connect history is deleted (ADR-0049 §6) and the addresses of its VPN
// sessions are erased (ADR-0058 §7); public keys are kept so they can never
// be registered again.
func (s *Service) AccountDeleted(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `
		UPDATE device_keys SET revoked_at = now(), revoked_reason = 'device_revoked'
		WHERE revoked_at IS NULL AND device_id IN (SELECT id FROM devices WHERE user_id = $1)`, userID); err != nil {
		return fmt.Errorf("devices: revoke keys: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'account_deleted'
		WHERE user_id = $1 AND status = 'active'`, userID); err != nil {
		return fmt.Errorf("devices: revoke devices: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE devices SET name = 'deleted device', app_version = NULL,
		last_ip = NULL, last_via_node = NULL, last_country = NULL, last_city = NULL, last_lat = NULL, last_lon = NULL,
		last_location_at = NULL
		WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("devices: anonymise: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM device_connections WHERE user_id = $1`, userID); err != nil {
		return fmt.Errorf("devices: delete connect history: %w", err)
	}
	if err := sessions.EraseOrigin(ctx, tx, userID); err != nil {
		return err
	}
	return provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{UserID: &userID, Reason: provisioning.ReasonAccountDeleted})
}

// PrivateKey returns the private key the Core holds for an active device
// key, in WireGuard base64. stored is false for a key the device generated
// itself, and for a revoked key (its private key is wiped).
func (s *Service) PrivateKey(ctx context.Context, db database.DBTX, keyID uuid.UUID) (private string, stored bool, err error) {
	var sealed []byte
	err = db.QueryRow(ctx, `SELECT private_key_sealed FROM device_keys WHERE id = $1 AND revoked_at IS NULL`, keyID).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && sealed == nil) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if s.sealer == nil {
		return "", false, ErrKeyGeneration
	}
	raw, err := s.sealer.Open(keyID, sealed)
	if err != nil {
		return "", false, err
	}
	defer clear(raw)
	return EncodePrivateKey(raw), true, nil
}
