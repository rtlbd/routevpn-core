// Package audit records an attributable, append-only, hash-chained audit
// trail of security-relevant actions. Design: docs/modules/audit-logs.md.
//
// Each record's hash is SHA-256(prev_hash || canonical record). The
// canonical form has versions (audit_logs.hash_version, ADR-0049 §4):
// version 1 covers the record as before migration 00069; version 2 also
// covers client_country and client_city. New records are version 2 only
// when the process enabled it (AUDIT_RECORD_LOCATION, carried in ctx by
// WithLocation); otherwise they are version 1 without a location, which a
// release before ADR-0049 still verifies. The verifier picks the form by
// the stored version. Records are written inside
// the caller's transaction, after a transaction-scoped
// advisory lock that serialises audit writes so the chain is linear. Write
// the audit record as the last statement before commit to keep the lock short.
package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/origin"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/reqctx"
)

// ActorType identifies who performed an action.
type ActorType string

// Actor types.
const (
	ActorUser      ActorType = "user"
	ActorSystem    ActorType = "system"
	ActorAnonymous ActorType = "anonymous"
)

// Event is an audit record to write.
type Event struct {
	ActorType ActorType
	// ActorID is required for ActorUser and must be empty otherwise.
	ActorID    uuid.UUID
	Action     string // e.g. "auth.login_succeeded"
	TargetType string // e.g. "user"
	TargetID   string
	// Metadata is stored as a JSON object. Keys that look sensitive
	// (password, token, secret, ...) are redacted before storage.
	Metadata map[string]any
}

// User returns an event attributed to the given user.
func User(id uuid.UUID, action string) Event {
	return Event{ActorType: ActorUser, ActorID: id, Action: action}
}

// Target sets the event target.
func (e Event) Target(typ, id string) Event {
	e.TargetType, e.TargetID = typ, id
	return e
}

// With adds metadata.
func (e Event) With(key string, value any) Event {
	m := make(map[string]any, len(e.Metadata)+1)
	for k, v := range e.Metadata {
		m[k] = v
	}
	m[key] = value
	e.Metadata = m
	return e
}

// lockKey serialises audit writes (pg_advisory_xact_lock).
const lockKey int64 = 0x524f555445415544 // "ROUTEAUD"

var (
	actionPattern     = regexp.MustCompile(`^[a-z]+(\.[a-z_]+)+$`)
	targetTypePattern = regexp.MustCompile(`^[a-z_]{1,50}$`)
	genesis           = make([]byte, sha256.Size)
)

// ErrInvalidEvent reports an event that violates the audit schema.
var ErrInvalidEvent = errors.New("audit: invalid event")

// locationKey is the context key of WithLocation.
type locationKey struct{}

// WithLocation returns a copy of ctx in which Record writes version-2
// records with the client's country and city when on is true
// (AUDIT_RECORD_LOCATION). Each process sets it once on its root or
// request context. Without it Record writes version 1, the safe default.
func WithLocation(ctx context.Context, on bool) context.Context {
	return context.WithValue(ctx, locationKey{}, on)
}

func recordsLocation(ctx context.Context) bool {
	on, _ := ctx.Value(locationKey{}).(bool)
	return on
}

// Record writes e inside tx. Request metadata (request and correlation IDs,
// client IP, user agent, and, when WithLocation enabled it, the country and
// city Cloudflare reported when the request did not come through a node:
// origin.From) is taken from ctx.
func Record(ctx context.Context, tx pgx.Tx, e Event) error {
	if err := validate(e); err != nil {
		return err
	}
	// What a reseller's API key did is attributed to the account and names
	// the key (ADR-0052).
	if p, ok := authctx.From(ctx); ok && p.APIKey != nil {
		e = e.With("reseller_key_id", p.APIKey.ID.String())
	}
	meta, err := sanitizeMetadata(e.Metadata)
	if err != nil {
		return fmt.Errorf("audit: metadata: %w", err)
	}
	r := row{
		OccurredAt:    time.Now().UTC().Truncate(time.Microsecond),
		ActorType:     string(e.ActorType),
		Action:        e.Action,
		TargetType:    e.TargetType,
		TargetID:      e.TargetID,
		RequestID:     reqctx.RequestID(ctx),
		CorrelationID: reqctx.CorrelationID(ctx),
		UserAgent:     reqctx.UserAgent(ctx),
		Metadata:      meta,
		Version:       1,
	}
	if recordsLocation(ctx) {
		r.Version = hashVersion
		if o := origin.From(ctx); !o.ViaNode {
			r.ClientCountry, r.ClientCity = o.Country, o.City
		}
	}
	if e.ActorType == ActorUser {
		r.ActorID = e.ActorID.String()
	}
	if ip, ok := reqctx.ClientIP(ctx); ok {
		// Use PostgreSQL's own text form so the hash can be recomputed from
		// the stored inet value regardless of address-formatting rules.
		if err := tx.QueryRow(ctx, `SELECT host($1::inet)`, ip.String()).Scan(&r.ClientIP); err != nil {
			return fmt.Errorf("audit: normalise client ip: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockKey); err != nil {
		return fmt.Errorf("audit: lock: %w", err)
	}
	prev := genesis
	err = tx.QueryRow(ctx, `SELECT hash FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&prev)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("audit: read chain head: %w", err)
	}
	hash, err := r.hash(prev)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_logs (occurred_at, actor_type, actor_id, action, target_type, target_id,
		                        request_id, correlation_id, client_ip, client_country, client_city, user_agent, metadata,
		                        hash_version, prev_hash, hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::inet, $10, $11, $12, $13::jsonb, $14, $15, $16)`,
		r.OccurredAt, r.ActorType, nullStr(r.ActorID), r.Action, nullStr(r.TargetType), nullStr(r.TargetID),
		nullStr(r.RequestID), nullStr(r.CorrelationID), nullStr(r.ClientIP), nullStr(r.ClientCountry), nullStr(r.ClientCity),
		nullStr(r.UserAgent), string(r.Metadata), r.Version, prev, hash)
	if err != nil {
		return fmt.Errorf("audit: insert: %w", err)
	}
	return nil
}

func validate(e Event) error {
	switch e.ActorType {
	case ActorUser:
		if e.ActorID == uuid.Nil {
			return fmt.Errorf("%w: user actor requires an ID", ErrInvalidEvent)
		}
	case ActorSystem, ActorAnonymous:
		if e.ActorID != uuid.Nil {
			return fmt.Errorf("%w: %s actor must not have an ID", ErrInvalidEvent, e.ActorType)
		}
	default:
		return fmt.Errorf("%w: unknown actor type %q", ErrInvalidEvent, e.ActorType)
	}
	if len(e.Action) > 100 || !actionPattern.MatchString(e.Action) {
		return fmt.Errorf("%w: action %q", ErrInvalidEvent, e.Action)
	}
	if e.TargetType != "" && !targetTypePattern.MatchString(e.TargetType) {
		return fmt.Errorf("%w: target type %q", ErrInvalidEvent, e.TargetType)
	}
	if len(e.TargetID) > 200 || (e.TargetID != "" && e.TargetType == "") {
		return fmt.Errorf("%w: target id requires a target type and at most 200 bytes", ErrInvalidEvent)
	}
	return nil
}

// hashVersion is the canonical form new records use when the location is
// recorded (ADR-0049 §4).
const hashVersion = 2

// row is the canonical content covered by the hash.
type row struct {
	OccurredAt    time.Time
	ActorType     string
	ActorID       string
	Action        string
	TargetType    string
	TargetID      string
	RequestID     string
	CorrelationID string
	ClientIP      string
	// ClientCountry and ClientCity are covered from version 2 on.
	ClientCountry string
	ClientCity    string
	UserAgent     string
	Metadata      json.RawMessage
	// Version is the canonical form (1 or 2).
	Version int
}

// errUnknownVersion: a stored hash_version this code has no form for.
var errUnknownVersion = errors.New("audit: unknown hash version")

func (r row) hash(prev []byte) ([]byte, error) {
	occurred := r.OccurredAt.UTC().Format("2006-01-02T15:04:05.000000Z")
	// Field order is fixed by the structs; encoding/json emits it as
	// declared. Never change a released form: stored hashes depend on it.
	var c any
	switch r.Version {
	case 1:
		c = struct {
			V             int             `json:"v"`
			OccurredAt    string          `json:"occurred_at"`
			ActorType     string          `json:"actor_type"`
			ActorID       string          `json:"actor_id"`
			Action        string          `json:"action"`
			TargetType    string          `json:"target_type"`
			TargetID      string          `json:"target_id"`
			RequestID     string          `json:"request_id"`
			CorrelationID string          `json:"correlation_id"`
			ClientIP      string          `json:"client_ip"`
			UserAgent     string          `json:"user_agent"`
			Metadata      json.RawMessage `json:"metadata"`
		}{1, occurred, r.ActorType, r.ActorID, r.Action,
			r.TargetType, r.TargetID, r.RequestID, r.CorrelationID, r.ClientIP, r.UserAgent, r.Metadata}
	case 2:
		c = struct {
			V             int             `json:"v"`
			OccurredAt    string          `json:"occurred_at"`
			ActorType     string          `json:"actor_type"`
			ActorID       string          `json:"actor_id"`
			Action        string          `json:"action"`
			TargetType    string          `json:"target_type"`
			TargetID      string          `json:"target_id"`
			RequestID     string          `json:"request_id"`
			CorrelationID string          `json:"correlation_id"`
			ClientIP      string          `json:"client_ip"`
			ClientCountry string          `json:"client_country"`
			ClientCity    string          `json:"client_city"`
			UserAgent     string          `json:"user_agent"`
			Metadata      json.RawMessage `json:"metadata"`
		}{2, occurred, r.ActorType, r.ActorID, r.Action,
			r.TargetType, r.TargetID, r.RequestID, r.CorrelationID, r.ClientIP, r.ClientCountry, r.ClientCity,
			r.UserAgent, r.Metadata}
	default:
		return nil, fmt.Errorf("%w %d", errUnknownVersion, r.Version)
	}
	b, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("audit: canonicalise: %w", err)
	}
	h := sha256.New()
	h.Write(prev)
	h.Write(b)
	return h.Sum(nil), nil
}

// sanitizeMetadata converts m to plain JSON values (so structs, typed slices
// and maps are all visible to redaction), redacts sensitive keys at any depth
// and returns the canonical encoding.
func sanitizeMetadata(m map[string]any) (json.RawMessage, error) {
	if m == nil {
		m = map[string]any{}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var plain map[string]any
	if err := dec.Decode(&plain); err != nil {
		return nil, err
	}
	return canonicalMetadata(redact(plain))
}

// canonicalMetadata produces a deterministic JSON encoding that can be
// reproduced from the stored jsonb value: decode with UseNumber (keeps
// numbers exact) and re-encode (encoding/json sorts map keys).
func canonicalMetadata(m map[string]any) (json.RawMessage, error) {
	if m == nil {
		m = map[string]any{}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return canonicalJSON(b)
}

func canonicalJSON(b []byte) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, errors.New("metadata must be a JSON object")
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	if len(out) > 16384 {
		return nil, errors.New("metadata exceeds 16 KiB")
	}
	return out, nil
}

// redact replaces values of sensitive keys at any depth.
func redact(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if logger.IsSensitiveKey(k) {
			out[k] = logger.RedactedValue
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

// redactValue descends into objects and arrays (arrays of objects would
// otherwise hide sensitive keys from redaction).
func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return redact(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = redactValue(e)
		}
		return out
	default:
		return v
	}
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// Entry is a stored audit record.
type Entry struct {
	ID            int64
	OccurredAt    time.Time
	ActorType     ActorType
	ActorID       *uuid.UUID
	Action        string
	TargetType    string
	TargetID      string
	RequestID     string
	CorrelationID string
	ClientIP      string
	// ClientCountry and ClientCity are as Cloudflare reported them
	// (ADR-0049); "" when unknown, through a node, or recorded before
	// they were.
	ClientCountry string
	ClientCity    string
	UserAgent     string
	Metadata      json.RawMessage
}

// Filter selects audit entries, newest first.
type Filter struct {
	ActorID    *uuid.UUID
	Action     string
	TargetType string
	TargetID   string
	From, To   *time.Time
	// BeforeID is the pagination cursor: only entries with id < BeforeID.
	BeforeID int64
	Limit    int
}

// Querier is satisfied by pools, connections and transactions.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// List returns entries matching f, newest first, and the cursor for the
// next page (0 when there is none).
func List(ctx context.Context, db Querier, f Filter) ([]Entry, int64, error) {
	if f.Limit < 1 || f.Limit > 100 {
		return nil, 0, fmt.Errorf("%w: limit must be 1-100", ErrInvalidEvent)
	}
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.ActorID != nil {
		add("actor_id = $%d", *f.ActorID)
	}
	if f.Action != "" {
		add("action = $%d", f.Action)
	}
	if f.TargetType != "" {
		add("target_type = $%d", f.TargetType)
	}
	if f.TargetID != "" {
		add("target_id = $%d", f.TargetID)
	}
	if f.From != nil {
		add("occurred_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("occurred_at < $%d", *f.To)
	}
	if f.BeforeID > 0 {
		add("id < $%d", f.BeforeID)
	}
	q := `SELECT id, occurred_at, actor_type, actor_id, action, COALESCE(target_type, ''), COALESCE(target_id, ''),
	             COALESCE(request_id, ''), COALESCE(correlation_id, ''), COALESCE(host(client_ip), ''),
	             COALESCE(client_country, ''), COALESCE(client_city, ''), COALESCE(user_agent, ''), metadata::text
	      FROM audit_logs`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	args = append(args, f.Limit+1)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := db.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("audit: list: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
		var e Entry
		var meta string
		err := row.Scan(&e.ID, &e.OccurredAt, &e.ActorType, &e.ActorID, &e.Action, &e.TargetType, &e.TargetID,
			&e.RequestID, &e.CorrelationID, &e.ClientIP, &e.ClientCountry, &e.ClientCity, &e.UserAgent, &meta)
		e.Metadata = json.RawMessage(meta)
		return e, err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("audit: list scan: %w", err)
	}
	var next int64
	if len(entries) > f.Limit {
		entries = entries[:f.Limit]
		next = entries[len(entries)-1].ID
	}
	return entries, next, nil
}

// VerifyResult reports the outcome of a chain verification.
type VerifyResult struct {
	Checked int64
	// BrokenAt is the id of the first record whose link or hash is wrong.
	BrokenAt int64
	Reason   string
	lastID   int64
}

// OK reports whether the whole chain verified.
func (v VerifyResult) OK() bool { return v.BrokenAt == 0 }

// verifyBatch bounds each query of Verify, so that verifying a long chain
// never runs into the statement timeout.
var verifyBatch = 5000

// Verify recomputes every hash in id order and checks every link. It reads
// the chain in batches; records appended meanwhile are verified too.
func Verify(ctx context.Context, db Querier) (VerifyResult, error) {
	var res VerifyResult
	prev := genesis
	var after int64
	for {
		n, broken, err := verifyFrom(ctx, db, after, &prev, &res)
		if err != nil || broken {
			return res, err
		}
		if n < verifyBatch {
			return res, nil
		}
		after = res.lastID
	}
}

// verifyFrom verifies up to verifyBatch records after id after, continuing
// from prev. It returns how many it read and whether the chain broke.
func verifyFrom(ctx context.Context, db Querier, after int64, prev *[]byte, res *VerifyResult) (int, bool, error) {
	rows, err := db.Query(ctx, `
		SELECT id, occurred_at, actor_type, COALESCE(actor_id::text, ''), action, COALESCE(target_type, ''),
		       COALESCE(target_id, ''), COALESCE(request_id, ''), COALESCE(correlation_id, ''),
		       COALESCE(host(client_ip), ''), COALESCE(client_country, ''), COALESCE(client_city, ''),
		       COALESCE(user_agent, ''), metadata::text, hash_version, prev_hash, hash
		FROM audit_logs WHERE id > $1 ORDER BY id LIMIT $2`, after, verifyBatch)
	if err != nil {
		return 0, false, fmt.Errorf("audit: verify: %w", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var r row
		var id int64
		var meta string
		var storedPrev, storedHash []byte
		var version int16
		if err := rows.Scan(&id, &r.OccurredAt, &r.ActorType, &r.ActorID, &r.Action, &r.TargetType, &r.TargetID,
			&r.RequestID, &r.CorrelationID, &r.ClientIP, &r.ClientCountry, &r.ClientCity, &r.UserAgent, &meta,
			&version, &storedPrev, &storedHash); err != nil {
			return n, false, fmt.Errorf("audit: verify scan: %w", err)
		}
		n++
		res.Checked++
		res.lastID = id
		if !bytes.Equal(storedPrev, *prev) {
			res.BrokenAt, res.Reason = id, "prev_hash does not match the preceding record (record removed or reordered)"
			return n, true, nil
		}
		canon, err := canonicalJSON([]byte(meta))
		if err != nil {
			res.BrokenAt, res.Reason = id, "metadata is not canonicalisable"
			return n, true, nil
		}
		r.Metadata = canon
		r.Version = int(version)
		if r.Version == 1 && (r.ClientCountry != "" || r.ClientCity != "") {
			// Version 1 does not cover the location: a record that has
			// one was changed after it was written.
			res.BrokenAt, res.Reason = id, "hash does not match the record content (record modified)"
			return n, true, nil
		}
		want, err := r.hash(*prev)
		if errors.Is(err, errUnknownVersion) {
			res.BrokenAt, res.Reason = id, "unknown hash_version (record modified)"
			return n, true, nil
		}
		if err != nil {
			return n, false, err
		}
		if !bytes.Equal(want, storedHash) {
			res.BrokenAt, res.Reason = id, "hash does not match the record content (record modified)"
			return n, true, nil
		}
		*prev = storedHash
	}
	if err := rows.Err(); err != nil {
		return n, false, fmt.Errorf("audit: verify rows: %w", err)
	}
	return n, false, nil
}

// VerifyTask verifies the whole chain once a day in the worker and exports
// the outcome (alert: RouteVPNAuditChainBroken). reg may be nil.
func VerifyTask(db Querier, log *slog.Logger, reg prometheus.Registerer) (periodic.Task, error) {
	intact := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "audit", Name: "chain_intact",
		Help: "1 when the last verification found the audit hash chain intact, 0 when it found it broken."})
	checked := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "audit", Name: "chain_records",
		Help: "Audit records checked by the last verification."})
	at := prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "audit", Name: "chain_verified_timestamp_seconds",
		Help: "When the audit chain was last verified (Unix time)."})
	if reg != nil {
		for _, c := range []prometheus.Collector{intact, checked, at} {
			if err := reg.Register(c); err != nil {
				return periodic.Task{}, err
			}
		}
	}
	// Unknown until the first run, which starts at once; the timestamp tells
	// the two apart, and the alert keeps firing across a restart
	// (keep_firing_for).
	intact.Set(1)
	return periodic.Task{Name: "audit_chain_verify", Interval: 24 * time.Hour, Run: func(ctx context.Context) error {
		res, err := Verify(ctx, db)
		if err != nil {
			return err
		}
		checked.Set(float64(res.Checked))
		at.SetToCurrentTime()
		if !res.OK() {
			intact.Set(0)
			log.ErrorContext(ctx, "audit log chain broken", slog.Int64("broken_at", res.BrokenAt), slog.String("reason", res.Reason))
			return nil
		}
		intact.Set(1)
		log.InfoContext(ctx, "audit log chain verified", slog.Int64("records", res.Checked))
		return nil
	}}, nil
}
