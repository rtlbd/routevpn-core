// Package sessions records when devices are actually connected, from the
// handshake telemetry Agents report (never from provisioning success or
// client claims). A session opens at the first handshake seen while no
// session is open, is "connected" while the latest handshake is under
// IdleAfter old (WireGuard re-handshakes about every two minutes during
// traffic), "idle" until Timeout, and is then closed by the sweep. A node
// can only report handshakes of its own peers. Design: docs/modules/sessions.md.
package sessions

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Timing.
const (
	IdleAfter = 3 * time.Minute
	Timeout   = 10 * time.Minute
	// MaxFutureSkew tolerates node clocks slightly ahead of the database.
	MaxFutureSkew = 2 * time.Minute
	// MaxBatch bounds one report (the protocol allows 1000 per message).
	MaxBatch = 1000
)

// End reasons.
const (
	EndTimeout     = "timeout"
	EndPeerRevoked = "peer_revoked"
)

// Status of a session.
type Status string

// Session statuses.
const (
	StatusConnected    Status = "connected"
	StatusIdle         Status = "idle"
	StatusDisconnected Status = "disconnected"
)

// ErrBatchTooLarge rejects oversized reports.
var ErrBatchTooLarge = fmt.Errorf("sessions: at most %d handshakes per report", MaxBatch)

// Session is one connected period of a peer.
type Session struct {
	ID              uuid.UUID
	PeerID          uuid.UUID
	UserID          uuid.UUID
	DeviceID        uuid.UUID
	NodeID          uuid.UUID
	StartedAt       time.Time
	LastHandshakeAt time.Time
	EndedAt         *time.Time
	EndReason       *string
}

// StatusAt derives the status at now.
func (s *Session) StatusAt(now time.Time) Status {
	switch {
	case s.EndedAt != nil:
		return StatusDisconnected
	case now.Sub(s.LastHandshakeAt) <= IdleAfter:
		return StatusConnected
	case now.Sub(s.LastHandshakeAt) <= Timeout:
		return StatusIdle
	}
	return StatusDisconnected
}

// Handshake is one peer's latest handshake as reported by its node.
type Handshake struct {
	PeerID uuid.UUID
	At     time.Time
}

// ConnectLatencyBuckets returns the buckets, in seconds, of the connect
// latency histograms: routevpn_vpn_first_handshake_seconds here and
// routevpn_vpn_peer_ready_seconds in provisioning (the same buckets, so the
// two stages can be compared).
func ConnectLatencyBuckets() []float64 {
	return []float64{0.25, 0.5, 1, 2, 3, 5, 10, 15, 20, 30, 60, 120}
}

// Service records sessions.
type Service struct {
	pool           *pgxpool.Pool
	opened         prometheus.Counter
	ignored        *prometheus.CounterVec
	open           prometheus.Gauge
	firstHandshake prometheus.Histogram
}

// NewService returns a Service; reg may be nil.
func NewService(pool *pgxpool.Pool, reg prometheus.Registerer) (*Service, error) {
	s := &Service{pool: pool,
		opened: prometheus.NewCounter(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "sessions_opened_total",
			Help: "VPN sessions opened from handshake telemetry."}),
		ignored: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "handshakes_ignored_total",
			Help: "Reported handshakes ignored, by reason (invalid, foreign_peer, future, stale)."}, []string{"reason"}),
		open: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "sessions_open",
			Help: "Open VPN sessions (refreshed by the worker's session sweep)."}),
		firstHandshake: prometheus.NewHistogram(prometheus.HistogramOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "first_handshake_seconds",
			Help: "Seconds from a VPN peer's activation to the start of its first session (first reported handshake), observed once per " +
				"peer that was active before it. A handshake time before the activation (node clock behind the database) is observed as 0.",
			Buckets: ConnectLatencyBuckets()}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{s.opened, s.ignored, s.open, s.firstHandshake} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// Observe applies a node's handshake report. Handshakes of peers that are
// not live on that node, from the future (beyond MaxFutureSkew) or older
// than Timeout are ignored. It returns the number of sessions opened.
func (s *Service) Observe(ctx context.Context, nodeID uuid.UUID, hs []Handshake) (int, error) {
	if len(hs) > MaxBatch {
		return 0, ErrBatchTooLarge
	}
	// Keep the latest handshake per peer.
	latest := map[uuid.UUID]time.Time{}
	for _, h := range hs {
		if h.PeerID == uuid.Nil || h.At.IsZero() {
			s.ignored.WithLabelValues("invalid").Inc()
			continue
		}
		if t, ok := latest[h.PeerID]; !ok || h.At.After(t) {
			latest[h.PeerID] = h.At
		}
	}
	// Peers are locked in ID order, like every other multi-peer transaction,
	// each after its user and its device.
	ids := make([]uuid.UUID, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	opened := 0
	seen := map[uuid.UUID]time.Time{} // device -> latest accepted handshake
	var firsts []float64              // seconds from activation to a peer's first session
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		clear(seen)
		opened = 0
		firsts = firsts[:0]
		var now time.Time
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
			return err
		}
		for _, peerID := range ids {
			at := latest[peerID]
			switch {
			case at.After(now.Add(MaxFutureSkew)):
				s.ignored.WithLabelValues("future").Inc()
				continue
			case now.Sub(at) > Timeout:
				s.ignored.WithLabelValues("stale").Inc()
				continue
			}
			// The peer's user and device never change, so they are read
			// without a lock; whether the peer still counts is decided
			// under its lock below.
			var userID, deviceID uuid.UUID
			err := tx.QueryRow(ctx, `SELECT user_id, device_id FROM vpn_peers
				WHERE id = $1 AND node_id = $2 AND status IN ('provisioning', 'active')`, peerID, nodeID).Scan(&userID, &deviceID)
			if errors.Is(err, pgx.ErrNoRows) {
				// Another node's peer, or a revoked one: never trusted.
				s.ignored.WithLabelValues("foreign_peer").Inc()
				continue
			}
			if err != nil {
				return err
			}
			// Lock the customer's rows in the global order user → device →
			// peer used by vpn.Connect, device revocation and
			// administrative actions. KEY SHARE is what the foreign-key
			// checks of a new session row take anyway; taken explicitly,
			// before the peer, they cannot wait for a transaction that
			// holds the device or the user and waits for this peer
			// (deadlocks otherwise, see
			// TestObserveLockOrderAgainstOtherTransactions; usage.Record
			// does the same).
			if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR KEY SHARE`, userID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `SELECT 1 FROM devices WHERE id = $1 FOR KEY SHARE`, deviceID); err != nil {
				return err
			}
			// FOR SHARE: a concurrent revocation (which closes the open
			// session) either commits first, and the peer no longer
			// qualifies, or waits until this session exists.
			var live bool
			err = tx.QueryRow(ctx, `SELECT true FROM vpn_peers
				WHERE id = $1 AND node_id = $2 AND status IN ('provisioning', 'active') FOR SHARE`, peerID, nodeID).Scan(&live)
			if errors.Is(err, pgx.ErrNoRows) {
				// Revoked while this report waited for the locks.
				s.ignored.WithLabelValues("foreign_peer").Inc()
				continue
			}
			if err != nil {
				return err
			}
			// A handshake already covered by a closed session does not reopen it.
			var covered bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_sessions
				WHERE peer_id = $1 AND ended_at IS NOT NULL AND last_handshake_at >= $2)`, peerID, at).Scan(&covered); err != nil {
				return err
			}
			if covered {
				s.ignored.WithLabelValues("stale").Inc()
				continue
			}
			var sessionID uuid.UUID
			var inserted bool
			if err := tx.QueryRow(ctx, `
				INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
				VALUES ($1, $2, $3, $4, $5, $5)
				ON CONFLICT (peer_id) WHERE ended_at IS NULL
				DO UPDATE SET last_handshake_at = GREATEST(vpn_sessions.last_handshake_at, EXCLUDED.last_handshake_at)
				RETURNING id, xmax = 0`, peerID, userID, deviceID, nodeID, at).Scan(&sessionID, &inserted); err != nil {
				return err
			}
			if inserted {
				opened++
				secs, first, err := firstSessionDelay(ctx, tx, sessionID)
				if err != nil {
					return err
				}
				if first {
					firsts = append(firsts, secs)
				}
			}
			if t, ok := seen[deviceID]; !ok || at.After(t) {
				seen[deviceID] = at
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.opened.Add(float64(opened))
	for _, secs := range firsts {
		s.firstHandshake.Observe(secs)
	}
	// Device activity is updated separately, in device ID order, without
	// holding peer locks (connect locks a device before its peer).
	devs := make([]uuid.UUID, 0, len(seen))
	for id := range seen {
		devs = append(devs, id)
	}
	slices.SortFunc(devs, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, id := range devs {
			if _, err := tx.Exec(ctx, `UPDATE devices SET last_seen_at = $2
				WHERE id = $1 AND (last_seen_at IS NULL OR last_seen_at < $2)`, id, seen[id]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return opened, err
	}
	return opened, nil
}

// firstSessionDelay returns the seconds from the peer's activation to the
// start of the session just opened, if that session is the peer's first
// and the peer has been activated (a handshake can arrive while it is
// still provisioning). Both times are the stored ones; a negative
// difference (the node's clock behind the database's) counts as 0, so a
// skewed node lowers the figures instead of hiding samples. Sessions are
// pruned after RETENTION_VPN_SESSIONS_DAYS, which is never shorter than
// the idle TTL, so a peer still active has a session left unless its node
// stopped reporting for that long.
func firstSessionDelay(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) (float64, bool, error) {
	var secs float64
	err := tx.QueryRow(ctx, `
		SELECT GREATEST(extract(epoch FROM s.started_at - p.activated_at)::float8, 0)
		FROM vpn_sessions s JOIN vpn_peers p ON p.id = s.peer_id
		WHERE s.id = $1 AND p.activated_at IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM vpn_sessions o
		                  WHERE o.device_id = s.device_id AND o.peer_id = s.peer_id AND o.id <> s.id)`, sessionID).Scan(&secs)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("sessions: first session delay: %w", err)
	}
	return secs, true, nil
}

// CloseForPeer ends the peer's open session (the peer was revoked).
func CloseForPeer(ctx context.Context, db database.DBTX, peerID uuid.UUID) error {
	_, err := db.Exec(ctx, `UPDATE vpn_sessions SET ended_at = GREATEST(now(), last_handshake_at), end_reason = 'peer_revoked'
		WHERE peer_id = $1 AND ended_at IS NULL`, peerID)
	return err
}

// Sweep closes sessions without a handshake for Timeout (ended at their
// last handshake) and refreshes the open-sessions gauge.
func (s *Service) Sweep(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE vpn_sessions SET ended_at = last_handshake_at, end_reason = 'timeout'
		WHERE ended_at IS NULL AND last_handshake_at < now() - make_interval(secs => $1)`, Timeout.Seconds())
	if err != nil {
		return 0, err
	}
	var open int64
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM vpn_sessions WHERE ended_at IS NULL`).Scan(&open); err != nil {
		return tag.RowsAffected(), err
	}
	s.open.Set(float64(open))
	return tag.RowsAffected(), nil
}

// SweepTask runs Sweep every minute in the worker.
func (s *Service) SweepTask() periodic.Task {
	return periodic.Task{Name: "vpn_session_sweep", Interval: time.Minute, Run: func(ctx context.Context) error {
		_, err := s.Sweep(ctx)
		return err
	}}
}

// Filter narrows List. Zero values match everything.
type Filter struct {
	UserID   uuid.UUID
	DeviceID uuid.UUID
	NodeID   uuid.UUID
	PeerID   uuid.UUID
	OpenOnly bool
	Limit    int
}

// MaxListed bounds List.
const MaxListed = 200

const columns = `id, peer_id, user_id, device_id, node_id, started_at, last_handshake_at, ended_at, end_reason`

// List returns sessions, newest first.
func List(ctx context.Context, db database.DBTX, f Filter) ([]*Session, error) {
	if f.Limit <= 0 || f.Limit > MaxListed {
		f.Limit = MaxListed
	}
	rows, err := db.Query(ctx, `SELECT `+columns+` FROM vpn_sessions
		WHERE ($1 = '00000000-0000-0000-0000-000000000000'::uuid OR user_id = $1)
		  AND ($2 = '00000000-0000-0000-0000-000000000000'::uuid OR device_id = $2)
		  AND ($3 = '00000000-0000-0000-0000-000000000000'::uuid OR node_id = $3)
		  AND ($4 = '00000000-0000-0000-0000-000000000000'::uuid OR peer_id = $4)
		  AND (NOT $5 OR ended_at IS NULL)
		ORDER BY started_at DESC, id DESC LIMIT $6`, f.UserID, f.DeviceID, f.NodeID, f.PeerID, f.OpenOnly, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Session{}
	for rows.Next() {
		var x Session
		if err := rows.Scan(&x.ID, &x.PeerID, &x.UserID, &x.DeviceID, &x.NodeID, &x.StartedAt, &x.LastHandshakeAt, &x.EndedAt, &x.EndReason); err != nil {
			return nil, err
		}
		out = append(out, &x)
	}
	return out, rows.Err()
}
