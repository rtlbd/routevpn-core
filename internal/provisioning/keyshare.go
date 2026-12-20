package provisioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Key-sharing detection (ADR-0048 decision 38, threat T70).
//
// A device key that is used on two or more nodes at the same time is most
// likely copied to another device (a fleet installation exists on every
// node, so a shared key works everywhere). The rule: handshakes on two or
// more nodes within one KeyShareWindow, in two windows in a row. Session
// overlap is not used (a session stays open sessions.Timeout after the
// device switched node). The handshake times are the ones the Agents
// report (vpn_sessions.last_handshake_at: the newest handshake of each open
// session), so "a handshake in the window" is exact: a session's newest
// handshake is in the window if and only if it had one there.
//
// The vpn_fleet_key_share task runs every minute and looks at the window
// that ends now. A device seen in it is recorded in vpn_key_share_suspects
// (migration 00061); the windows of two counted runs must not overlap, so
// a run less than one window after the device's last counted one leaves
// the row alone, and a run between one and two windows after it continues
// the streak (the windows are adjacent, or one run apart); anything later
// starts again at one. A streak of two or more counts as shared
// (routevpn_vpn_fleet_key_shared_devices, alert RouteVPNFleetKeyShared);
// nothing is blocked. A switch from one node to another shows both nodes
// in at most one window, because the old node reports no handshake after
// the switch. A device switching back and forth within about six minutes
// can still count; the alert asks for a look, not an action. Rows not
// seen for a day are deleted.

// KeyShareWindow is the window of decision 38.
const KeyShareWindow = 3 * time.Minute

// keyShareRetention: a suspect row not seen for this long is deleted.
const keyShareRetention = 24 * time.Hour

// KeyShareRun is what one detection run found.
type KeyShareRun struct {
	// Seen: devices with handshakes on two or more nodes in this window.
	Seen int
	// Confirmed: devices whose streak reached two in this run.
	Confirmed int
	// Shared: devices that count as shared now.
	Shared int
}

// DetectKeySharing runs the detection once.
func DetectKeySharing(ctx context.Context, pool *pgxpool.Pool) (KeyShareRun, error) {
	var out KeyShareRun
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// vpn_sessions_open_handshake_idx: open sessions by newest
		// handshake. ended_at IS NULL is enough: a session the sweep
		// closed had no handshake for sessions.Timeout.
		if err := tx.QueryRow(ctx, `
			WITH seen AS (
				SELECT device_id, (array_agg(user_id))[1] AS user_id, count(DISTINCT node_id)::int AS nodes
				FROM vpn_sessions WHERE ended_at IS NULL AND last_handshake_at > now() - make_interval(secs => $1)
				GROUP BY device_id HAVING count(DISTINCT node_id) >= 2),
			up AS (
				INSERT INTO vpn_key_share_suspects AS k (device_id, user_id, nodes)
				SELECT device_id, user_id, nodes FROM seen ORDER BY device_id
				ON CONFLICT (device_id) DO UPDATE SET
					streak = CASE WHEN k.last_seen_at > now() - make_interval(secs => $1) THEN k.streak
					              WHEN k.last_seen_at > now() - make_interval(secs => 2 * $1) THEN k.streak + 1
					              ELSE 1 END,
					first_seen_at = CASE WHEN k.last_seen_at > now() - make_interval(secs => 2 * $1) THEN k.first_seen_at ELSE now() END,
					confirmed_at = CASE WHEN k.last_seen_at > now() - make_interval(secs => $1) THEN k.confirmed_at
					                    WHEN k.last_seen_at > now() - make_interval(secs => 2 * $1) THEN COALESCE(k.confirmed_at, now())
					                    ELSE NULL END,
					last_seen_at = CASE WHEN k.last_seen_at > now() - make_interval(secs => $1) THEN k.last_seen_at ELSE now() END,
					nodes = EXCLUDED.nodes
				RETURNING confirmed_at)
			SELECT (SELECT count(*) FROM seen), (SELECT count(*) FROM up WHERE confirmed_at = now())`,
			KeyShareWindow.Seconds()).Scan(&out.Seen, &out.Confirmed); err != nil {
			return fmt.Errorf("provisioning: record key sharing: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM vpn_key_share_suspects WHERE last_seen_at < now() - make_interval(secs => $1)`,
			keyShareRetention.Seconds()); err != nil {
			return fmt.Errorf("provisioning: prune key sharing: %w", err)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	n, err := KeyShareDevices(ctx, pool)
	out.Shared = n
	return out, err
}

// KeyShareDevices counts the devices that count as sharing their key now:
// a streak of two or more, last seen within two windows.
func KeyShareDevices(ctx context.Context, db *pgxpool.Pool) (int, error) {
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM vpn_key_share_suspects
		WHERE streak >= 2 AND last_seen_at > now() - make_interval(secs => $1)`, (2 * KeyShareWindow).Seconds()).Scan(&n); err != nil {
		return 0, fmt.Errorf("provisioning: count key sharing: %w", err)
	}
	return n, nil
}

// detectKeySharing is one vpn_fleet_key_share run.
func (p *Provisioner) detectKeySharing(ctx context.Context) error {
	out, err := DetectKeySharing(ctx, p.pool)
	if err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	p.fleet.keyDetections.Add(float64(out.Confirmed))
	p.fleet.keyShared.Set(float64(out.Shared))
	if out.Confirmed > 0 {
		p.log.WarnContext(ctx, "device keys used on several nodes at once", slog.Int("devices", out.Confirmed))
	}
	return err
}
