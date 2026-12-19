package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Management from the dashboard (ADR-0042). The API only records what an
// administrator asked for: destinations, the schedule, and operations in a
// queue. The backup runner, a root service on the database host
// (scripts/backup-runner.sh), takes the operations one at a time, checks
// them again and runs the backup scripts. Nothing here runs a command.

// Permissions (seeded by migration 00043; superadmin and admin).
const (
	PermRead    authctx.Permission = "backups:read"
	PermManage  authctx.Permission = "backups:manage"
	PermRestore authctx.Permission = "backups:restore"
)

// Errors of the management service.
var (
	ErrForbidden = errors.New("backups: forbidden")
	ErrNotFound  = errors.New("backups: not found")
	// ErrRunnerOffline: the runner has not reported for RunnerTimeout, so
	// nothing would run the operation.
	ErrRunnerOffline = errors.New("backups: the backup runner is not running")
	// ErrStale: the destination or the settings changed since the caller
	// read them.
	ErrStale = errors.New("backups: changed meanwhile")
	// ErrNameTaken: another destination has this name.
	ErrNameTaken = errors.New("backups: a destination with this name exists")
	// ErrTooManyDestinations: at most MaxDestinations.
	ErrTooManyDestinations = errors.New("backups: too many destinations")
	// ErrRestorePending: a restore is already waiting or running.
	ErrRestorePending = errors.New("backups: a restore is already waiting or running")
	// ErrVerifyPending: a test restore is already waiting or running.
	ErrVerifyPending = errors.New("backups: a test restore is already waiting or running")
	// ErrNotCancellable: only a queued operation can be cancelled.
	ErrNotCancellable = errors.New("backups: the operation is no longer queued")
	// ErrDatabaseMismatch: the typed database name is not the database.
	ErrDatabaseMismatch = errors.New("backups: the database name does not match")
)

// Limits.
const (
	// RunnerTimeout: the runner counts as offline after this long without
	// a heartbeat (it reports every 15 s, also while it runs an operation).
	RunnerTimeout = 2 * time.Minute
	// MaxDestinations bounds the off-host destinations.
	MaxDestinations = 8
	// maxReason bounds a reason (the column's CHECK).
	maxReason = 500
)

// Providers of S3-compatible storage.
const (
	ProviderR2     = "cloudflare_r2"
	ProviderGarage = "garage"
	ProviderS3     = "s3"
)

// Operation kinds (backup_operations_kind_valid).
const (
	KindBackupLogical     = "backup_logical"
	KindBackupFull        = "backup_full"
	KindBackupIncremental = "backup_incremental"
	KindOffsiteCopy       = "offsite_copy"
	KindDestinationTest   = "destination_test"
	KindDestinationList   = "destination_list"
	KindRestoreLogical    = "restore_logical"
	KindRestorePITR       = "restore_pitr"
	// KindVerifyLogical is a test restore of a dump into a scratch
	// database (migration 00046); the database is not touched.
	KindVerifyLogical = "verify_logical"
)

// Operation statuses.
const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"
)

// Restore sources and targets.
const (
	SourceLocal       = "local"
	SourceDestination = "destination"
	TargetLatest      = "latest"
	TargetTime        = "time"
)

// StepUp re-checks the caller's password and a current authenticator code
// (auth.Service.ConfirmStaffAction).
type StepUp interface {
	ConfirmStaffAction(ctx context.Context, p *authctx.Principal, password, code string) error
}

// Manager is the management service (API process).
type Manager struct {
	pool   *pgxpool.Pool
	box    *SecretBox
	stepUp StepUp
	log    *slog.Logger
	now    func() time.Time
}

// NewManager returns the management service.
func NewManager(pool *pgxpool.Pool, box *SecretBox, stepUp StepUp, log *slog.Logger) *Manager {
	return &Manager{pool: pool, box: box, stepUp: stepUp, log: log, now: time.Now}
}

// Destination is an off-host destination. The secret is never returned.
type Destination struct {
	ID          uuid.UUID
	Name        string
	Provider    string
	Endpoint    string
	Bucket      string
	Prefix      string
	Region      string
	AccessKeyID string
	Enabled     bool
	Version     int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// LastCopy and LastWALCopy are the newest recorded copies to it.
	LastCopy    *time.Time
	LastWALCopy *time.Time
}

// DestinationInput is a new or changed destination. SecretAccessKey is
// required for a new one; nil keeps the stored one.
type DestinationInput struct {
	Name            string
	Provider        string
	Endpoint        string
	Bucket          string
	Prefix          string
	Region          string
	AccessKeyID     string
	SecretAccessKey *string
	Enabled         bool
}

// Settings is the schedule and retention (backup_settings). Times are
// "HH:MM" in the host's time zone, as systemd reads them.
type Settings struct {
	LogicalKeepDays   int
	PITRKeepFull      int
	FullWeekday       int
	PITRTime          string
	PruneTime         string
	LogicalTime       string
	OffsiteTime       string
	OffsiteWALMinutes int
	Version           int
	UpdatedAt         time.Time
	UpdatedBy         *uuid.UUID
}

// Runner is what the backup runner last reported.
type Runner struct {
	Online          bool
	HeartbeatAt     time.Time
	StartedAt       time.Time
	Hostname        string
	Version         string
	AgeRecipient    *string
	SettingsVersion *int
	SettingsError   *string
	Inventory       Inventory
}

// Inventory is what the runner found on the host.
type Inventory struct {
	Logical []LocalDump `json:"logical"`
	Base    []LocalBase `json:"base"`
	// Free bytes of the backup directory's and of the archive's file
	// systems; nil when unknown.
	BackupDirFree *int64 `json:"backup_dir_free_bytes,omitempty"`
	ArchiveFree   *int64 `json:"archive_free_bytes,omitempty"`
}

// LocalDump is a logical dump in the backup directory.
type LocalDump struct {
	Name       string    `json:"name"`
	Bytes      int64     `json:"bytes"`
	Encrypted  bool      `json:"encrypted"`
	ModifiedAt time.Time `json:"modified_at"`
}

// LocalBase is a base backup in the archive.
type LocalBase struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	ModifiedAt time.Time `json:"modified_at"`
}

// Params are an operation's parameters, as stored (backup_operations.params).
type Params struct {
	DestinationID *uuid.UUID `json:"destination_id,omitempty"`
	Source        string     `json:"source,omitempty"`
	Dump          string     `json:"dump,omitempty"`
	Target        string     `json:"target,omitempty"`
	TargetTime    *time.Time `json:"target_time,omitempty"`
	PreBackup     bool       `json:"pre_backup,omitempty"`
}

// Operation is one queued, running or finished operation.
type Operation struct {
	ID               uuid.UUID
	Kind             string
	Params           Params
	Status           string
	Step             *string
	LogTail          *string
	Result           json.RawMessage
	Error            *string
	Reason           *string
	RequestedBy      *uuid.UUID
	RequestedByEmail *string
	CreatedAt        time.Time
	StartedAt        *time.Time
	FinishedAt       *time.Time
	UpdatedAt        time.Time
}

// Overview is everything the backups page shows.
type Overview struct {
	Database     string
	Archive      State
	Runner       *Runner
	Settings     Settings
	Destinations []Destination
	Active       *Operation
	Recent       []Operation
	// LastVerified is the newest test restore that succeeded; nil if none.
	LastVerified *Operation
}

// RestoreRequest asks for a restore. Password and Code re-confirm the
// caller; ConfirmDatabase must be the database's name.
type RestoreRequest struct {
	Method          string // logical or pitr
	Source          string
	DestinationID   *uuid.UUID
	Dump            string
	Target          string
	TargetTime      *time.Time
	Reason          string
	ConfirmDatabase string
	Password        string
	Code            string
	// AgeIdentity opens encrypted backups; used once and wiped.
	AgeIdentity string
}

func invalid(field, reason string) error {
	return &users.ValidationError{Fields: []users.FieldError{{Field: field, Reason: reason}}}
}

// ---------------------------------------------------------------- reading

// Overview returns the backups page.
func (m *Manager) Overview(ctx context.Context, actor *authctx.Principal) (*Overview, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	o := &Overview{}
	if err := m.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&o.Database); err != nil {
		return nil, fmt.Errorf("backups: database name: %w", err)
	}
	st, err := Observe(ctx, m.pool)
	if err != nil {
		return nil, err
	}
	o.Archive = st
	if o.Runner, err = m.runner(ctx); err != nil {
		return nil, err
	}
	if o.Settings, err = loadSettings(ctx, m.pool); err != nil {
		return nil, err
	}
	if o.Destinations, err = listDestinations(ctx, m.pool); err != nil {
		return nil, err
	}
	if o.Recent, err = m.operations(ctx, uuid.Nil, 10); err != nil {
		return nil, err
	}
	if o.LastVerified, err = lastVerified(ctx, m.pool); err != nil {
		return nil, err
	}
	for i := range o.Recent {
		if s := o.Recent[i].Status; s == StatusQueued || s == StatusRunning {
			op := o.Recent[i]
			o.Active = &op
			if s == StatusRunning {
				break
			}
		}
	}
	return o, nil
}

func (m *Manager) runner(ctx context.Context) (*Runner, error) {
	r := &Runner{}
	var inv []byte
	err := m.pool.QueryRow(ctx, `SELECT heartbeat_at, started_at, hostname, runner_version, age_recipient,
		settings_version, settings_error, inventory FROM backup_runner_state`).
		Scan(&r.HeartbeatAt, &r.StartedAt, &r.Hostname, &r.Version, &r.AgeRecipient, &r.SettingsVersion, &r.SettingsError, &inv)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backups: runner state: %w", err)
	}
	r.Online = m.now().Sub(r.HeartbeatAt) < RunnerTimeout
	if err := json.Unmarshal(inv, &r.Inventory); err != nil {
		// What the runner wrote is not usable: show none rather than fail
		// the page.
		m.log.WarnContext(ctx, "backup runner inventory unreadable", slog.String("error", err.Error()))
		r.Inventory = Inventory{}
	}
	if r.Inventory.Logical == nil {
		r.Inventory.Logical = []LocalDump{}
	}
	if r.Inventory.Base == nil {
		r.Inventory.Base = []LocalBase{}
	}
	return r, nil
}

const settingsColumns = `logical_keep_days, pitr_keep_full, full_weekday, to_char(pitr_time, 'HH24:MI'),
	to_char(prune_time, 'HH24:MI'), to_char(logical_time, 'HH24:MI'), to_char(offsite_time, 'HH24:MI'),
	offsite_wal_minutes, version, updated_at, updated_by`

func scanSettings(row pgx.Row) (Settings, error) {
	var s Settings
	err := row.Scan(&s.LogicalKeepDays, &s.PITRKeepFull, &s.FullWeekday, &s.PITRTime, &s.PruneTime, &s.LogicalTime,
		&s.OffsiteTime, &s.OffsiteWALMinutes, &s.Version, &s.UpdatedAt, &s.UpdatedBy)
	return s, err
}

func loadSettings(ctx context.Context, db database.DBTX) (Settings, error) {
	s, err := scanSettings(db.QueryRow(ctx, `SELECT `+settingsColumns+` FROM backup_settings`))
	if err != nil {
		return s, fmt.Errorf("backups: settings: %w", err)
	}
	return s, nil
}

const destinationColumns = `d.id, d.name, d.provider, d.endpoint, d.bucket, d.prefix, d.region, d.access_key_id, d.enabled,
	d.version, d.created_at, d.updated_at,
	(SELECT max(finished_at) FROM backup_runs r WHERE r.destination_id = d.id AND r.kind = 'offsite'),
	(SELECT max(finished_at) FROM backup_runs r WHERE r.destination_id = d.id AND r.kind = 'offsite_wal')`

func scanDestination(row pgx.Row) (Destination, error) {
	var d Destination
	err := row.Scan(&d.ID, &d.Name, &d.Provider, &d.Endpoint, &d.Bucket, &d.Prefix, &d.Region, &d.AccessKeyID, &d.Enabled,
		&d.Version, &d.CreatedAt, &d.UpdatedAt, &d.LastCopy, &d.LastWALCopy)
	return d, err
}

func listDestinations(ctx context.Context, db database.DBTX) ([]Destination, error) {
	rows, err := db.Query(ctx, `SELECT `+destinationColumns+` FROM backup_destinations d ORDER BY lower(d.name)`)
	if err != nil {
		return nil, fmt.Errorf("backups: destinations: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Destination, error) { return scanDestination(r) })
}

func getDestination(ctx context.Context, db database.DBTX, id uuid.UUID, lock bool) (Destination, error) {
	q := `SELECT ` + destinationColumns + ` FROM backup_destinations d WHERE d.id = $1`
	if lock {
		q += ` FOR UPDATE OF d`
	}
	d, err := scanDestination(db.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

const operationColumns = `o.id, o.kind, o.params, o.status, o.step, o.log_tail, o.result, o.error, o.reason, o.requested_by,
	u.email, o.created_at, o.started_at, o.finished_at, o.updated_at`

func scanOperation(row pgx.Row) (Operation, error) {
	var o Operation
	var params []byte
	var result []byte
	err := row.Scan(&o.ID, &o.Kind, &params, &o.Status, &o.Step, &o.LogTail, &result, &o.Error, &o.Reason, &o.RequestedBy,
		&o.RequestedByEmail, &o.CreatedAt, &o.StartedAt, &o.FinishedAt, &o.UpdatedAt)
	if err != nil {
		return o, err
	}
	if len(result) > 0 {
		o.Result = result
	}
	if err := json.Unmarshal(params, &o.Params); err != nil {
		return o, fmt.Errorf("backups: operation %s parameters: %w", o.ID, err)
	}
	return o, nil
}

// MaxListed bounds a page of operations.
const MaxListed = 100

// operations returns operations newest first, after the operation before
// (uuid.Nil: from the newest).
func (m *Manager) operations(ctx context.Context, before uuid.UUID, limit int) ([]Operation, error) {
	q := `SELECT ` + operationColumns + ` FROM backup_operations o LEFT JOIN users u ON u.id = o.requested_by`
	args := []any{limit}
	if before != uuid.Nil {
		q += ` WHERE (o.created_at, o.id) < (SELECT b.created_at, b.id FROM backup_operations b WHERE b.id = $2)`
		args = append(args, before)
	}
	q += ` ORDER BY o.created_at DESC, o.id DESC LIMIT $1`
	rows, err := m.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("backups: operations: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Operation, error) { return scanOperation(r) })
}

// ListOperations returns a page of operations, newest first, after the
// operation before (uuid.Nil: from the newest).
func (m *Manager) ListOperations(ctx context.Context, actor *authctx.Principal, before uuid.UUID, limit int) ([]Operation, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return m.operations(ctx, before, limit)
}

// GetOperation returns one operation.
func (m *Manager) GetOperation(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Operation, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	o, err := scanOperation(m.pool.QueryRow(ctx, `SELECT `+operationColumns+`
		FROM backup_operations o LEFT JOIN users u ON u.id = o.requested_by WHERE o.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

// ------------------------------------------------------------ destinations

var (
	nameRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,39}$`)
	endpointRe = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?$`)
	bucketRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	prefixRe   = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	regionRe   = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	accessRe   = regexp.MustCompile(`^[A-Za-z0-9+/=_.-]{1,128}$`)
	// The secret reaches the runner as a file and rclone as an environment
	// variable: a conservative alphabet that covers R2, Garage, AWS and
	// MinIO keys.
	secretRe = regexp.MustCompile(`^[A-Za-z0-9+/=_.~-]{8,128}$`)
)

func validateDestination(in *DestinationInput, creating bool) error {
	in.Name = strings.TrimSpace(in.Name)
	in.Endpoint = strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	in.Bucket = strings.TrimSpace(in.Bucket)
	in.Prefix = strings.Trim(strings.TrimSpace(in.Prefix), "/")
	in.Region = strings.TrimSpace(in.Region)
	in.AccessKeyID = strings.TrimSpace(in.AccessKeyID)
	var fields []users.FieldError
	bad := func(f, r string) { fields = append(fields, users.FieldError{Field: f, Reason: r}) }
	if !nameRe.MatchString(in.Name) {
		bad("name", "1-40 letters, digits, spaces, '.', '_' or '-', starting with a letter or digit")
	}
	switch in.Provider {
	case ProviderR2, ProviderGarage, ProviderS3:
	default:
		bad("provider", "must be cloudflare_r2, garage or s3")
	}
	if !endpointRe.MatchString(in.Endpoint) {
		bad("endpoint", "must be an http(s) URL with a host name and an optional port, without a path")
	} else if in.Provider == ProviderR2 && !strings.HasPrefix(in.Endpoint, "https://") {
		bad("endpoint", "Cloudflare R2 is reached over https")
	}
	if !bucketRe.MatchString(in.Bucket) {
		bad("bucket", "3-63 lower-case letters, digits, '.' or '-'")
	}
	if in.Prefix == "" {
		in.Prefix = "routevpn"
	}
	if len(in.Prefix) > 200 || !prefixRe.MatchString(in.Prefix) || hasDotSegment(in.Prefix) {
		bad("prefix", "a relative path of letters, digits, '.', '_', '-' and '/', without '.' or '..' segments")
	}
	if in.Region == "" {
		switch in.Provider {
		case ProviderR2:
			in.Region = "auto"
		case ProviderGarage:
			in.Region = "garage"
		default:
			in.Region = "us-east-1"
		}
	}
	if !regionRe.MatchString(in.Region) {
		bad("region", "1-32 lower-case letters, digits or '-'")
	}
	if !accessRe.MatchString(in.AccessKeyID) {
		bad("access_key_id", "1-128 characters of A-Z a-z 0-9 + / = _ . -")
	}
	switch {
	case in.SecretAccessKey == nil && creating:
		bad("secret_access_key", "required")
	case in.SecretAccessKey != nil && !secretRe.MatchString(*in.SecretAccessKey):
		bad("secret_access_key", "8-128 characters of A-Z a-z 0-9 + / = _ . ~ -")
	}
	if len(fields) > 0 {
		return &users.ValidationError{Fields: fields}
	}
	return nil
}

func hasDotSegment(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func destinationAudit(e audit.Event, d *DestinationInput) audit.Event {
	return e.With("name", d.Name).With("provider", d.Provider).With("endpoint", d.Endpoint).With("bucket", d.Bucket).
		With("prefix", d.Prefix).With("region", d.Region).With("enabled", d.Enabled)
}

func nameConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "backup_destinations_name_uq" {
		return ErrNameTaken
	}
	return err
}

// CreateDestination adds an off-host destination.
func (m *Manager) CreateDestination(ctx context.Context, actor *authctx.Principal, in DestinationInput) (*Destination, error) {
	if !actor.Has(PermManage) {
		return nil, ErrForbidden
	}
	if err := validateDestination(&in, true); err != nil {
		return nil, err
	}
	id := uuid.New()
	sealed, err := m.box.seal(destinationSecrets, id, []byte(*in.SecretAccessKey))
	if err != nil {
		return nil, err
	}
	var out Destination
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// One creation at a time, so the limit holds.
		if _, err := tx.Exec(ctx, `LOCK TABLE backup_destinations IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM backup_destinations`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxDestinations {
			return ErrTooManyDestinations
		}
		_, err := tx.Exec(ctx, `INSERT INTO backup_destinations (id, name, provider, endpoint, bucket, prefix, region,
			access_key_id, secret_sealed, enabled, created_by, updated_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11)`,
			id, in.Name, in.Provider, in.Endpoint, in.Bucket, in.Prefix, in.Region, in.AccessKeyID, sealed, in.Enabled, actor.UserID)
		if err != nil {
			return nameConflict(err)
		}
		if out, err = getDestination(ctx, tx, id, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, destinationAudit(audit.User(actor.UserID, "backups.destination_created").
			Target("backup_destination", id.String()), &in))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateDestination changes a destination edited at baseVersion. A nil
// secret keeps the stored one.
func (m *Manager) UpdateDestination(ctx context.Context, actor *authctx.Principal, id uuid.UUID, baseVersion int,
	in DestinationInput) (*Destination, error) {
	if !actor.Has(PermManage) {
		return nil, ErrForbidden
	}
	if err := validateDestination(&in, false); err != nil {
		return nil, err
	}
	var sealed []byte
	if in.SecretAccessKey != nil {
		var err error
		if sealed, err = m.box.seal(destinationSecrets, id, []byte(*in.SecretAccessKey)); err != nil {
			return nil, err
		}
	}
	var out Destination
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		cur, err := getDestination(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.Version != baseVersion {
			return ErrStale
		}
		_, err = tx.Exec(ctx, `UPDATE backup_destinations SET name = $2, provider = $3, endpoint = $4, bucket = $5,
			prefix = $6, region = $7, access_key_id = $8, secret_sealed = coalesce($9, secret_sealed), enabled = $10,
			version = version + 1, updated_by = $11, updated_at = now() WHERE id = $1`,
			id, in.Name, in.Provider, in.Endpoint, in.Bucket, in.Prefix, in.Region, in.AccessKeyID, sealed, in.Enabled, actor.UserID)
		if err != nil {
			return nameConflict(err)
		}
		if out, err = getDestination(ctx, tx, id, false); err != nil {
			return err
		}
		return audit.Record(ctx, tx, destinationAudit(audit.User(actor.UserID, "backups.destination_updated").
			Target("backup_destination", id.String()), &in).With("secret_replaced", sealed != nil))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteDestination removes a destination. Nothing in its bucket is
// deleted; the copies recorded for it stay in the catalogue without it.
func (m *Manager) DeleteDestination(ctx context.Context, actor *authctx.Principal, id uuid.UUID) error {
	if !actor.Has(PermManage) {
		return ErrForbidden
	}
	return pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		d, err := getDestination(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM backup_destinations WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "backups.destination_deleted").
			Target("backup_destination", id.String()).With("name", d.Name).With("bucket", d.Bucket))
	})
}

// ---------------------------------------------------------------- settings

var hhmm = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// SaveSettings replaces the schedule and retention edited at baseVersion.
func (m *Manager) SaveSettings(ctx context.Context, actor *authctx.Principal, baseVersion int, in Settings) (*Settings, error) {
	if !actor.Has(PermManage) {
		return nil, ErrForbidden
	}
	var fields []users.FieldError
	bad := func(f, r string) { fields = append(fields, users.FieldError{Field: f, Reason: r}) }
	if in.LogicalKeepDays < 1 || in.LogicalKeepDays > 365 {
		bad("logical_keep_days", "1-365")
	}
	if in.PITRKeepFull < 1 || in.PITRKeepFull > 52 {
		bad("pitr_keep_full", "1-52")
	}
	if in.FullWeekday < 0 || in.FullWeekday > 6 {
		bad("full_weekday", "0 (Sunday) to 6")
	}
	for f, v := range map[string]string{"pitr_time": in.PITRTime, "prune_time": in.PruneTime, "logical_time": in.LogicalTime,
		"offsite_time": in.OffsiteTime} {
		if !hhmm.MatchString(v) {
			bad(f, "HH:MM, 24-hour")
		}
	}
	if in.OffsiteWALMinutes < 1 || in.OffsiteWALMinutes > 60 {
		bad("offsite_wal_minutes", "1-60")
	}
	if len(fields) > 0 {
		return nil, &users.ValidationError{Fields: fields}
	}
	var out Settings
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		cur, err := scanSettings(tx.QueryRow(ctx, `SELECT `+settingsColumns+` FROM backup_settings FOR UPDATE`))
		if err != nil {
			return err
		}
		if cur.Version != baseVersion {
			return ErrStale
		}
		out, err = scanSettings(tx.QueryRow(ctx, `UPDATE backup_settings SET logical_keep_days = $1, pitr_keep_full = $2,
			full_weekday = $3, pitr_time = $4::time, prune_time = $5::time, logical_time = $6::time, offsite_time = $7::time,
			offsite_wal_minutes = $8, version = version + 1, updated_by = $9, updated_at = now()
			RETURNING `+settingsColumns,
			in.LogicalKeepDays, in.PITRKeepFull, in.FullWeekday, in.PITRTime, in.PruneTime, in.LogicalTime, in.OffsiteTime,
			in.OffsiteWALMinutes, actor.UserID))
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "backups.settings_changed").Target("backup_settings", "default").
			With("version", out.Version).With("logical_keep_days", out.LogicalKeepDays).With("pitr_keep_full", out.PITRKeepFull).
			With("full_weekday", out.FullWeekday).With("pitr_time", out.PITRTime).With("prune_time", out.PruneTime).
			With("logical_time", out.LogicalTime).With("offsite_time", out.OffsiteTime).
			With("offsite_wal_minutes", out.OffsiteWALMinutes))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// -------------------------------------------------------------- operations

// requireRunner fails unless the runner reported within RunnerTimeout.
func requireRunner(ctx context.Context, tx pgx.Tx, now time.Time) error {
	var hb time.Time
	err := tx.QueryRow(ctx, `SELECT heartbeat_at FROM backup_runner_state`).Scan(&hb)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && now.Sub(hb) >= RunnerTimeout) {
		return ErrRunnerOffline
	}
	return err
}

func insertOperation(ctx context.Context, tx pgx.Tx, id uuid.UUID, kind string, p Params, reason *string, sealed []byte,
	actor uuid.UUID) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO backup_operations (id, kind, params, reason, secret_sealed, requested_by)
		VALUES ($1, $2, $3, $4, $5, $6)`, id, kind, raw, reason, sealed, actor)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "backup_operations_one_restore" {
		return ErrRestorePending
	}
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "backup_operations_one_verify" {
		return ErrVerifyPending
	}
	return err
}

// StartOperation queues a backup, an off-host copy, or a test or listing
// of a destination (backups:manage). destinationID is required for a test
// or a listing and optional for a copy (nil: every enabled destination).
func (m *Manager) StartOperation(ctx context.Context, actor *authctx.Principal, kind string, destinationID *uuid.UUID) (*Operation, error) {
	if !actor.Has(PermManage) {
		return nil, ErrForbidden
	}
	var p Params
	switch kind {
	case KindBackupLogical, KindBackupFull, KindBackupIncremental:
		if destinationID != nil {
			return nil, invalid("destination_id", "not used by this kind")
		}
	case KindOffsiteCopy:
		p.DestinationID = destinationID
	case KindDestinationTest, KindDestinationList:
		if destinationID == nil {
			return nil, invalid("destination_id", "required")
		}
		p.DestinationID = destinationID
	default:
		return nil, invalid("kind", "must be backup_logical, backup_full, backup_incremental, offsite_copy, destination_test or destination_list")
	}
	id := uuid.New()
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := requireRunner(ctx, tx, m.now()); err != nil {
			return err
		}
		if p.DestinationID != nil {
			d, err := getDestination(ctx, tx, *p.DestinationID, false)
			if errors.Is(err, ErrNotFound) {
				return invalid("destination_id", "no such destination")
			}
			if err != nil {
				return err
			}
			if !d.Enabled && kind == KindOffsiteCopy {
				return invalid("destination_id", "the destination is disabled")
			}
		}
		if err := insertOperation(ctx, tx, id, kind, p, nil, nil, actor.UserID); err != nil {
			return err
		}
		e := audit.User(actor.UserID, "backups.operation_queued").Target("backup_operation", id.String()).With("kind", kind)
		if p.DestinationID != nil {
			e = e.With("destination_id", p.DestinationID.String())
		}
		return audit.Record(ctx, tx, e)
	})
	if err != nil {
		return nil, err
	}
	return m.GetOperation(ctx, actor, id)
}

var (
	dumpRe     = regexp.MustCompile(`^routevpn-[0-9]{8}T[0-9]{6}Z$`)
	identityRe = regexp.MustCompile(`^AGE-SECRET-KEY-(PQ-)?1[0-9A-Z]{58}$`)
)

// checkRestore validates a request (not the caller's credentials) and
// returns the parameters to store.
func checkRestore(req *RestoreRequest, now time.Time) (string, Params, error) {
	var fields []users.FieldError
	bad := func(f, r string) { fields = append(fields, users.FieldError{Field: f, Reason: r}) }
	var p Params
	kind := ""
	switch req.Method {
	case "logical":
		kind = KindRestoreLogical
		if !dumpRe.MatchString(req.Dump) {
			bad("dump", "a dump name, routevpn-YYYYMMDDTHHMMSSZ")
		}
		p.Dump = req.Dump
		if req.Target != "" || req.TargetTime != nil {
			bad("target", "not used by a logical restore")
		}
	case "pitr":
		kind = KindRestorePITR
		switch req.Target {
		case TargetLatest:
			if req.TargetTime != nil {
				bad("target_time", "not used with target latest")
			}
		case TargetTime:
			switch {
			case req.TargetTime == nil:
				bad("target_time", "required with target time")
			case !req.TargetTime.Before(now):
				bad("target_time", "must be in the past")
			default:
				t := req.TargetTime.UTC().Truncate(time.Second)
				p.TargetTime = &t
			}
		default:
			bad("target", "must be latest or time")
		}
		p.Target = req.Target
		if req.Dump != "" {
			bad("dump", "not used by a point-in-time restore")
		}
	default:
		bad("method", "must be logical or pitr")
	}
	switch req.Source {
	case SourceLocal:
		if req.DestinationID != nil {
			bad("destination_id", "not used with source local")
		}
	case SourceDestination:
		if req.DestinationID == nil {
			bad("destination_id", "required with source destination")
		}
		p.DestinationID = req.DestinationID
	default:
		bad("source", "must be local or destination")
	}
	p.Source = req.Source
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" || len(req.Reason) > maxReason {
		bad("reason", "1-500 characters")
	}
	req.AgeIdentity = strings.TrimSpace(req.AgeIdentity)
	if req.AgeIdentity != "" && !identityRe.MatchString(req.AgeIdentity) {
		bad("age_identity", "an age identity, AGE-SECRET-KEY-1... or AGE-SECRET-KEY-PQ-1...")
	}
	if req.Source == SourceDestination && req.AgeIdentity == "" {
		bad("age_identity", "required: off-host copies are encrypted")
	}
	if len(fields) > 0 {
		return "", p, &users.ValidationError{Fields: fields}
	}
	// The runner always takes a logical backup of the current database
	// first.
	p.PreBackup = true
	return kind, p, nil
}

// StartRestore queues a restore (backups:restore) after re-checking the
// caller's password and authenticator code. Every superadmin and the
// caller are e-mailed.
func (m *Manager) StartRestore(ctx context.Context, actor *authctx.Principal, req RestoreRequest) (*Operation, error) {
	if !actor.Has(PermRestore) {
		return nil, ErrForbidden
	}
	kind, p, err := checkRestore(&req, m.now())
	if err != nil {
		return nil, err
	}
	var dbName string
	if err := m.pool.QueryRow(ctx, `SELECT current_database()`).Scan(&dbName); err != nil {
		return nil, err
	}
	if req.ConfirmDatabase != dbName {
		return nil, ErrDatabaseMismatch
	}
	identity := req.AgeIdentity != ""
	// Everything that can be checked is checked before the authenticator
	// code is consumed, and again where the operation is queued.
	check := func(tx pgx.Tx) error {
		if err := requireRunner(ctx, tx, m.now()); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM backup_operations
			WHERE kind IN ('restore_logical', 'restore_pitr') AND status IN ('queued', 'running'))`).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrRestorePending
		}
		if p.DestinationID != nil {
			if _, err := getDestination(ctx, tx, *p.DestinationID, false); errors.Is(err, ErrNotFound) {
				return invalid("destination_id", "no such destination")
			} else if err != nil {
				return err
			}
		}
		if p.Source == SourceLocal {
			return checkLocal(ctx, tx, kind, &p, identity)
		}
		return nil
	}
	if err := pgx.BeginTxFunc(ctx, m.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, check); err != nil {
		return nil, err
	}
	if err := m.stepUp.ConfirmStaffAction(ctx, actor, req.Password, req.Code); err != nil {
		return nil, err
	}
	id := uuid.New()
	var sealed []byte
	if identity {
		if sealed, err = m.box.seal(operationSecrets, id, []byte(req.AgeIdentity)); err != nil {
			return nil, err
		}
	}
	err = pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		if err := check(tx); err != nil {
			return err
		}
		if err := insertOperation(ctx, tx, id, kind, p, &req.Reason, sealed, actor.UserID); err != nil {
			return err
		}
		e := audit.User(actor.UserID, "backups.restore_requested").Target("backup_operation", id.String()).
			With("kind", kind).With("source", p.Source).With("reason", req.Reason).With("identity_given", sealed != nil)
		if p.DestinationID != nil {
			e = e.With("destination_id", p.DestinationID.String())
		}
		if p.Dump != "" {
			e = e.With("dump", p.Dump)
		}
		if p.TargetTime != nil {
			e = e.With("target_time", p.TargetTime.Format(time.RFC3339))
		} else if p.Target != "" {
			e = e.With("target", p.Target)
		}
		if err := audit.Record(ctx, tx, e); err != nil {
			return err
		}
		return NotifyRestore(ctx, tx, id, kind, "requested", actor.UserID, actor.Email, m.now())
	})
	clear(sealed)
	if err != nil {
		return nil, err
	}
	m.log.WarnContext(ctx, "database restore requested", slog.String("operation_id", id.String()), slog.String("kind", kind))
	return m.GetOperation(ctx, actor, id)
}

// checkLocal checks a local restore against what the runner reported: the
// dump must be there (and its identity given when it is encrypted), and a
// point-in-time restore needs a base backup.
func checkLocal(ctx context.Context, tx pgx.Tx, kind string, p *Params, identity bool) error {
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT inventory FROM backup_runner_state`).Scan(&raw); err != nil {
		return err
	}
	var inv Inventory
	if err := json.Unmarshal(raw, &inv); err != nil {
		return invalid("source", "the runner's list of local backups is unreadable")
	}
	if kind == KindRestorePITR {
		if len(inv.Base) == 0 {
			return invalid("source", "there is no base backup on the host")
		}
		return nil
	}
	for _, d := range inv.Logical {
		if d.Name == p.Dump {
			if d.Encrypted && !identity {
				return invalid("age_identity", "required: the dump is encrypted")
			}
			return nil
		}
	}
	return invalid("dump", "no such dump on the host")
}

// CancelOperation cancels a queued operation (backups:manage, or
// backups:restore for a restore or a test restore).
func (m *Manager) CancelOperation(ctx context.Context, actor *authctx.Principal, id uuid.UUID) (*Operation, error) {
	if !actor.Has(PermManage) && !actor.Has(PermRestore) {
		return nil, ErrForbidden
	}
	err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		var kind, status string
		err := tx.QueryRow(ctx, `SELECT kind, status FROM backup_operations WHERE id = $1 FOR UPDATE`, id).Scan(&kind, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		restore := kind == KindRestoreLogical || kind == KindRestorePITR || kind == KindVerifyLogical
		if (restore && !actor.Has(PermRestore)) || (!restore && !actor.Has(PermManage)) {
			return ErrForbidden
		}
		if status != StatusQueued {
			return ErrNotCancellable
		}
		if _, err := tx.Exec(ctx, `UPDATE backup_operations SET status = 'cancelled', secret_sealed = NULL,
			finished_at = now(), updated_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "backups.operation_cancelled").
			Target("backup_operation", id.String()).With("kind", kind))
	})
	if err != nil {
		return nil, err
	}
	return m.GetOperation(ctx, actor, id)
}

// NotifyRestore e-mails every active superadmin, and the requester, about
// a restore (outcome requested, succeeded or failed).
func NotifyRestore(ctx context.Context, tx pgx.Tx, opID uuid.UUID, kind, outcome string, requester uuid.UUID,
	requesterEmail string, at time.Time) error {
	method := "logical"
	if kind == KindRestorePITR {
		method = "pitr"
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT u.id FROM users u
		JOIN user_roles ur ON ur.user_id = u.id JOIN roles r ON r.id = ur.role_id
		WHERE (r.name = 'superadmin' AND u.status = 'active') OR u.id = $1`, requester)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	data := map[string]string{"occurred_at": at.UTC().Format(time.RFC3339), "outcome": outcome, "method": method,
		"requested_by": requesterEmail, "operation_id": opID.String()}
	for _, id := range ids {
		if _, err := notifications.Notify(ctx, tx, id, notifications.DatabaseRestore, "restore:"+opID.String()+":"+outcome, data); err != nil {
			return err
		}
	}
	return nil
}
