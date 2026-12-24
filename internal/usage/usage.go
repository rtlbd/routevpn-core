// Package usage accounts for VPN traffic per peer, device, user and
// subscription term, and enforces plans' bandwidth limits.
//
// Agents report each peer's cumulative byte counters with an epoch and a
// sequence (PeerUsage). For each accepted sample the delta against the last
// accepted one goes to the append-only ledger:
//
//   - first sample of a peer: the whole value (counters start at zero);
//   - lower epoch than the last accepted: stale, ignored;
//   - same epoch, sequence not above the last: duplicate, ignored;
//   - higher epoch: the counters restarted, the delta is the new value;
//   - same epoch, a counter went down (reset or wrap-around): that counter's
//     delta is its new value, counted from zero; never negative.
//
// A redelivered report therefore never counts twice. Deltas also update the
// per-day totals and the current subscription term's total; when a term
// reaches the plan's bandwidth limit, the user's peers are revoked
// (bandwidth_exceeded), the user is notified, and connecting is refused
// until the next term starts.
//
// Design: docs/modules/usage.md.
package usage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// PermRead lets administrators read usage.
const PermRead authctx.Permission = "usage:read"

// MaxBatch bounds one report.
const MaxBatch = 1000

// MaxCounter is the largest counter value accepted (2^62-1 bytes, about
// 4.6 EB). Samples above it are invalid; the bound keeps every sum of two
// counters within int64.
const MaxCounter = 1<<62 - 1

// maxBytes saturates byte totals.
const maxBytes = math.MaxInt64

// addSat adds two non-negative byte counts without overflowing.
func addSat(a, b int64) int64 {
	if a > maxBytes-b {
		return maxBytes
	}
	return a + b
}

// ErrBatchTooLarge rejects oversized reports.
var ErrBatchTooLarge = fmt.Errorf("usage: at most %d samples per report", MaxBatch)

// ErrForbidden is returned without the permission.
var ErrForbidden = errors.New("usage: forbidden")

// Sample is one peer's counters as reported.
type Sample struct {
	PeerID   uuid.UUID
	RxBytes  uint64
	TxBytes  uint64
	Epoch    uint64
	Sequence uint64
}

func (a Sample) after(b Sample) bool {
	return a.Epoch > b.Epoch || (a.Epoch == b.Epoch && a.Sequence > b.Sequence)
}

// Service records usage.
type Service struct {
	pool     *pgxpool.Pool
	log      *slog.Logger
	bytes    *prometheus.CounterVec
	ignored  *prometheus.CounterVec
	exceeded prometheus.Counter
}

// NewService returns the service; reg may be nil.
func NewService(pool *pgxpool.Pool, log *slog.Logger, reg prometheus.Registerer) (*Service, error) {
	s := &Service{pool: pool, log: log,
		bytes: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "usage", Name: "bytes_total",
			Help: "Accounted VPN traffic by direction (rx: from clients, tx: to clients)."}, []string{"direction"}),
		ignored: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "usage", Name: "samples_ignored_total",
			Help: "Usage samples ignored, by reason (invalid, foreign_peer, stale, duplicate)."}, []string{"reason"}),
		exceeded: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "usage", Name: "limits_reached_total",
			Help: "Subscription terms that reached their bandwidth limit."}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{s.bytes, s.ignored, s.exceeded} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

type dailyKey struct{ user, device uuid.UUID }

type termDelta struct {
	subID  uuid.UUID
	userID uuid.UUID
	term   int
	bytes  int64
	limit  *int64
	plan   string
	ends   time.Time
}

// Record applies a node's usage report. Samples for peers that are not on
// that node are ignored. It returns the number of samples accepted.
func (s *Service) Record(ctx context.Context, nodeID uuid.UUID, samples []Sample) (int, error) {
	if len(samples) > MaxBatch {
		return 0, ErrBatchTooLarge
	}
	// Keep the latest sample per peer; reject values beyond int64.
	latest := map[uuid.UUID]Sample{}
	for _, sm := range samples {
		if sm.PeerID == uuid.Nil || sm.RxBytes > MaxCounter || sm.TxBytes > MaxCounter ||
			sm.Epoch > math.MaxInt64 || sm.Sequence > math.MaxInt64 {
			s.ignored.WithLabelValues("invalid").Inc()
			continue
		}
		if cur, ok := latest[sm.PeerID]; !ok || sm.after(cur) {
			latest[sm.PeerID] = sm
		}
	}
	ids := make([]uuid.UUID, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	// Rows are locked in ID order, like every other multi-peer transaction.
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })

	accepted := 0
	var rxTotal, txTotal int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		accepted, rxTotal, txTotal = 0, 0, 0
		terms := map[uuid.UUID]*termDelta{}
		daily := map[dailyKey]*[2]int64{}
		for _, id := range ids {
			sm := latest[id]
			var userID, deviceID uuid.UUID
			err := tx.QueryRow(ctx, `SELECT user_id, device_id FROM vpn_peers WHERE id = $1 AND node_id = $2`, id, nodeID).Scan(&userID, &deviceID)
			if errors.Is(err, pgx.ErrNoRows) {
				s.ignored.WithLabelValues("foreign_peer").Inc()
				continue
			}
			if err != nil {
				return err
			}
			// Before writing anything, lock the peer's rows in the global
			// order user → subscription → device → peer used by vpn.Connect,
			// Disconnect and administrative actions. KEY SHARE is what the
			// foreign-key checks of the inserts below would take anyway;
			// taking it explicitly, in this order, keeps those checks from
			// locking the peer or device first (deadlocks otherwise, see
			// TestUsageLockOrderAgainstOtherTransactions). KEY SHARE on the
			// subscription also serialises with vpn.Connect, which holds it
			// FOR UPDATE while it checks the limit: Connect either sees a
			// limit reached here, or its peer exists before the revocation
			// below is requested and is revoked with the others.
			if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR KEY SHARE`, userID); err != nil {
				return err
			}
			var td termDelta
			// The term index is clamped at the first one: a subscription
			// committed after this transaction's start has starts_at > now().
			err = tx.QueryRow(ctx, `SELECT id, term, CASE WHEN term < terms_base THEN terms_first_bytes ELSE bandwidth_limit_bytes END, plan_name,
				    LEAST(terms_from + make_interval(days => duration_days * (term - terms_base + 1)), GREATEST(ends_at, now()))
				FROM (SELECT id, bandwidth_limit_bytes, terms_first_bytes, plan_name, duration_days, ends_at, terms_base, COALESCE(terms_from, starts_at) AS terms_from,
				             terms_base + GREATEST(CASE WHEN terms_from IS NULL THEN 0 ELSE -1 END, floor(extract(epoch FROM now() - COALESCE(terms_from, starts_at)) / (duration_days * 86400.0)))::int AS term
				      FROM subscriptions WHERE user_id = $1 AND status IN ('active', 'suspended') FOR KEY SHARE) s`, userID).
				Scan(&td.subID, &td.term, &td.limit, &td.plan, &td.ends)
			hasSub := err == nil
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT 1 FROM devices WHERE id = $1 FOR KEY SHARE`, deviceID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT 1 FROM vpn_peers WHERE id = $1 FOR KEY SHARE`, id); err != nil {
				return err
			}

			rx, txb, reset, ok, err := s.delta(ctx, tx, sm)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			accepted++
			if rx == 0 && txb == 0 {
				continue
			}
			var subID *uuid.UUID
			if hasSub {
				subID = &td.subID
				if cur, ok := terms[td.subID]; ok {
					cur.bytes = addSat(cur.bytes, rx+txb)
				} else {
					td.userID, td.bytes = userID, rx+txb
					terms[td.subID] = &td
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO usage_ledger (peer_id, user_id, device_id, node_id, subscription_id, epoch, sequence, rx_bytes, tx_bytes, reset)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
				id, userID, deviceID, nodeID, subID, int64(sm.Epoch), int64(sm.Sequence), rx, txb, reset); err != nil { //nolint:gosec // bounded above
				return err
			}
			k := dailyKey{userID, deviceID}
			d, ok := daily[k]
			if !ok {
				d = &[2]int64{}
				daily[k] = d
			}
			d[0], d[1] = addSat(d[0], rx), addSat(d[1], txb)
			rxTotal = addSat(rxTotal, rx)
			txTotal = addSat(txTotal, txb)
		}
		// Daily rows, then terms, each in key order: concurrent reports
		// from different nodes for the same users lock them in one order.
		keys := make([]dailyKey, 0, len(daily))
		for k := range daily {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b dailyKey) int {
			if c := bytes.Compare(a.user[:], b.user[:]); c != 0 {
				return c
			}
			return bytes.Compare(a.device[:], b.device[:])
		})
		for _, k := range keys {
			d := daily[k]
			if _, err := tx.Exec(ctx, `INSERT INTO usage_daily (user_id, device_id, day, rx_bytes, tx_bytes)
				VALUES ($1, $2, (now() AT TIME ZONE 'UTC')::date, $3, $4)
				ON CONFLICT (user_id, day, device_id) DO UPDATE
				SET rx_bytes = LEAST(usage_daily.rx_bytes, 9223372036854775807 - EXCLUDED.rx_bytes) + EXCLUDED.rx_bytes,
				    tx_bytes = LEAST(usage_daily.tx_bytes, 9223372036854775807 - EXCLUDED.tx_bytes) + EXCLUDED.tx_bytes`,
				k.user, k.device, d[0], d[1]); err != nil {
				return err
			}
		}
		return s.applyTerms(ctx, tx, terms)
	})
	if err != nil {
		return 0, err
	}
	s.bytes.WithLabelValues("rx").Add(float64(rxTotal))
	s.bytes.WithLabelValues("tx").Add(float64(txTotal))
	return accepted, nil
}

// delta compares a sample with the peer's last accepted one, stores it and
// returns the deltas; ok is false for stale and duplicate samples.
//
// The first sample is stored with INSERT … ON CONFLICT DO NOTHING: a
// concurrent report for the same peer waits on the unique key and then
// compares against this one, so two reports can never both count as the
// first.
func (s *Service) delta(ctx context.Context, tx pgx.Tx, sm Sample) (rx, txb int64, reset, ok bool, err error) {
	rxNow, txNow := int64(sm.RxBytes), int64(sm.TxBytes) //nolint:gosec // bounded by the caller
	epoch, seq := int64(sm.Epoch), int64(sm.Sequence)    //nolint:gosec // bounded by the caller
	tag, err := tx.Exec(ctx, `INSERT INTO usage_counters (peer_id, epoch, sequence, rx_bytes, tx_bytes, reported_at)
		VALUES ($1, $2, $3, $4, $5, now()) ON CONFLICT (peer_id) DO NOTHING`, sm.PeerID, epoch, seq, rxNow, txNow)
	if err != nil {
		return 0, 0, false, false, err
	}
	if tag.RowsAffected() == 1 {
		return rxNow, txNow, false, true, nil // first sample: counters start at zero
	}
	var lastRx, lastTx, lastEpoch, lastSeq int64
	if err := tx.QueryRow(ctx, `SELECT epoch, sequence, rx_bytes, tx_bytes FROM usage_counters WHERE peer_id = $1 FOR UPDATE`, sm.PeerID).
		Scan(&lastEpoch, &lastSeq, &lastRx, &lastTx); err != nil {
		return 0, 0, false, false, err
	}
	last := Sample{Epoch: uint64(lastEpoch), Sequence: uint64(lastSeq)} //nolint:gosec // non-negative (CHECK)
	switch {
	case sm.Epoch < last.Epoch:
		s.ignored.WithLabelValues("stale").Inc()
		return 0, 0, false, false, nil
	case !sm.after(last):
		s.ignored.WithLabelValues("duplicate").Inc()
		return 0, 0, false, false, nil
	case sm.Epoch > last.Epoch:
		rx, txb = rxNow, txNow
	default:
		rx, txb = rxNow-lastRx, txNow-lastTx
		if rx < 0 {
			rx, reset = rxNow, true
		}
		if txb < 0 {
			txb, reset = txNow, true
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE usage_counters SET epoch = $2, sequence = $3, rx_bytes = $4, tx_bytes = $5, reported_at = now()
		WHERE peer_id = $1`, sm.PeerID, epoch, seq, rxNow, txNow); err != nil {
		return 0, 0, false, false, err
	}
	return rx, txb, reset, true, nil
}

// applyTerms adds the deltas to the subscriptions' current terms (in ID
// order) and enforces the limits.
func (s *Service) applyTerms(ctx context.Context, tx pgx.Tx, terms map[uuid.UUID]*termDelta) error {
	ids := make([]uuid.UUID, 0, len(terms))
	for id := range terms {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	for _, id := range ids {
		td := terms[id]
		var total int64
		var exceeded *time.Time
		if err := tx.QueryRow(ctx, `INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes) VALUES ($1, $2, $3, $4)
			ON CONFLICT (subscription_id, term) DO UPDATE
			SET bytes = LEAST(usage_terms.bytes, 9223372036854775807 - EXCLUDED.bytes) + EXCLUDED.bytes,
			    limit_bytes = EXCLUDED.limit_bytes, updated_at = now()
			RETURNING bytes, exceeded_at`, id, td.term, td.bytes, td.limit).Scan(&total, &exceeded); err != nil {
			return err
		}
		if td.limit == nil || total < *td.limit || exceeded != nil {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE usage_terms SET exceeded_at = now() WHERE subscription_id = $1 AND term = $2`, id, td.term); err != nil {
			return err
		}
		uid := td.userID
		if err := provisioning.EnqueueRevokePeers(ctx, tx, provisioning.RevokePeers{UserID: &uid, Reason: provisioning.ReasonBandwidthExceeded}); err != nil {
			return err
		}
		if _, err := notifications.Notify(ctx, tx, td.userID, notifications.BandwidthLimitReached, fmt.Sprintf("%s:%d", id, td.term),
			map[string]string{"plan_name": td.plan, "term_ends_at": td.ends.UTC().Format(time.RFC3339)}); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "usage.limit_reached"}.
			Target("subscription", id.String()).With("user_id", td.userID.String()).With("term", td.term).
			With("bytes", total).With("limit_bytes", *td.limit)); err != nil {
			return err
		}
		s.exceeded.Inc()
		s.log.InfoContext(ctx, "bandwidth limit reached", slog.String("subscription_id", id.String()), slog.Int("term", td.term))
	}
	return nil
}

// Term is the traffic of one subscription term.
type Term struct {
	SubscriptionID uuid.UUID
	Term           int
	StartsAt       time.Time
	EndsAt         time.Time
	Bytes          int64
	LimitBytes     *int64
	ExceededAt     *time.Time
}

// CurrentTerm returns the traffic of the subscription's current term (zero
// if nothing was counted yet). After a plan change (ADR-0056) full terms
// count from terms_from; the days before it are a term of their own.
func CurrentTerm(ctx context.Context, db database.DBTX, subscriptionID uuid.UUID) (*Term, error) {
	var t Term
	err := db.QueryRow(ctx, `
		WITH s AS (
		    SELECT id, starts_at, duration_days, bandwidth_limit_bytes, terms_first_bytes, ends_at, terms_base, COALESCE(terms_from, starts_at) AS terms_from,
		           terms_base + GREATEST(CASE WHEN terms_from IS NULL THEN 0 ELSE -1 END, floor(extract(epoch FROM now() - COALESCE(terms_from, starts_at)) / (duration_days * 86400.0)))::int AS term
		    FROM subscriptions WHERE id = $1)
		SELECT s.id, s.term, LEAST(now(), GREATEST(s.starts_at, s.terms_from + make_interval(days => s.duration_days * (s.term - s.terms_base)))),
		       LEAST(s.terms_from + make_interval(days => s.duration_days * (s.term - s.terms_base + 1)), GREATEST(s.ends_at, now())),
		       COALESCE(u.bytes, 0), CASE WHEN s.term < s.terms_base THEN s.terms_first_bytes ELSE s.bandwidth_limit_bytes END, u.exceeded_at
		FROM s LEFT JOIN usage_terms u ON u.subscription_id = s.id AND u.term = s.term`, subscriptionID).
		Scan(&t.SubscriptionID, &t.Term, &t.StartsAt, &t.EndsAt, &t.Bytes, &t.LimitBytes, &t.ExceededAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

// LimitReached reports whether the subscription's current term has reached
// its bandwidth limit (connect refuses then).
func LimitReached(ctx context.Context, db database.DBTX, subscriptionID uuid.UUID) (bool, error) {
	t, err := CurrentTerm(ctx, db, subscriptionID)
	if err != nil || t == nil {
		return false, err
	}
	return t.LimitBytes != nil && t.Bytes >= *t.LimitBytes, nil
}

// Day is one device's traffic on one UTC day.
type Day struct {
	Day      time.Time
	DeviceID uuid.UUID
	RxBytes  int64
	TxBytes  int64
}

// MaxDays bounds a daily listing.
const MaxDays = 366

// Daily returns the user's per-device daily traffic from..to (inclusive,
// UTC dates).
func Daily(ctx context.Context, db database.DBTX, userID uuid.UUID, from, to time.Time) ([]Day, error) {
	rows, err := db.Query(ctx, `SELECT day, device_id, rx_bytes, tx_bytes FROM usage_daily
		WHERE user_id = $1 AND day BETWEEN $2::date AND $3::date ORDER BY day, device_id`, userID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Day{}
	for rows.Next() {
		var d Day
		if err := rows.Scan(&d.Day, &d.DeviceID, &d.RxBytes, &d.TxBytes); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Summary is a user's usage overview.
type Summary struct {
	Term  *Term
	Daily []Day
}

// ForUser returns the user's current term (nil without a current
// subscription) and daily traffic from..to.
func ForUser(ctx context.Context, db database.DBTX, userID uuid.UUID, from, to time.Time) (*Summary, error) {
	out := &Summary{}
	var subID uuid.UUID
	err := db.QueryRow(ctx, `SELECT id FROM subscriptions WHERE user_id = $1 AND status IN ('active', 'suspended')`, userID).Scan(&subID)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, err
	default:
		if out.Term, err = CurrentTerm(ctx, db, subID); err != nil {
			return nil, err
		}
	}
	if out.Daily, err = Daily(ctx, db, userID, from, to); err != nil {
		return nil, err
	}
	return out, nil
}

// AdminForUser returns a user's usage (usage:read).
func (s *Service) AdminForUser(ctx context.Context, actor *authctx.Principal, userID uuid.UUID, from, to time.Time) (*Summary, error) {
	if !actor.Has(PermRead) {
		return nil, ErrForbidden
	}
	return ForUser(ctx, s.pool, userID, from, to)
}

// Own returns the caller's usage.
func (s *Service) Own(ctx context.Context, p *authctx.Principal, from, to time.Time) (*Summary, error) {
	return ForUser(ctx, s.pool, p.UserID, from, to)
}
