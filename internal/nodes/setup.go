package nodes

import (
	"context"
	"errors"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// One-command node setup and the connection probe (ADR-0030,
// docs/modules/nodes.md#one-command-setup).

// Defaults for attributes a setup request may leave out.
const (
	DefaultVPNPort       = 443
	DefaultMaxPeers      = 1000
	DefaultBandwidthMbps = 1000
)

// Probe retry after a failure while a node waits to be enabled: doubling
// from ProbeRetryMin up to ProbeRetryMax.
const (
	ProbeRetryMin = 30 * time.Second
	ProbeRetryMax = 10 * time.Minute
)

// ErrInvalidSetupToken is returned for a setup or enrolment token that is
// unknown, used, revoked or expired; the cases are indistinguishable.
var ErrInvalidSetupToken = errors.New("nodes: the setup token is not valid")

// SetupOptions configures Setup.
type SetupOptions struct {
	// Supernet is where the node's IPv4 pool is chosen
	// (ipam.DefaultAutoSupernet when invalid).
	Supernet netip.Prefix
	// AutoEnable lets the worker enable the node after a successful
	// connection probe.
	AutoEnable bool
}

// SetupResult is a node created by Setup, with its pool and the
// enrolment token its setup command carries (shown once).
type SetupResult struct {
	Node  *Node
	Pool  *ipam.Pool
	Token *EnrolmentToken
}

// Setup creates a node ready for the one-command setup: the node, an IPv4
// pool of ipam.AutoPrefixBits chosen by the Core for its default engine,
// and an enrolment token. The node's server creates its AmneziaWG inbound
// with exactly that subnet. The port, capacity and bandwidth default to
// DefaultVPNPort, DefaultMaxPeers and DefaultBandwidthMbps.
func (s *Service) Setup(ctx context.Context, actor *authctx.Principal, f Fields, o SetupOptions) (*SetupResult, error) {
	if !actor.Has(PermWrite) || !actor.Has(PermEnrol) {
		return nil, ErrForbidden
	}
	for _, d := range []struct {
		p *(*int)
		v int
	}{{&f.VPNPort, DefaultVPNPort}, {&f.MaxPeers, DefaultMaxPeers}, {&f.BandwidthMbps, DefaultBandwidthMbps}} {
		if *d.p == nil {
			v := d.v
			*d.p = &v
		}
	}
	if err := f.checkCreate(); err != nil {
		return nil, err
	}
	supernet := o.Supernet
	if !supernet.IsValid() {
		supernet = ipam.DefaultAutoSupernet
	}
	var out SetupResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id, err := insertNode(ctx, tx, actor, f, o.AutoEnable)
		if err != nil {
			return err
		}
		n, err := get(ctx, tx, id, true)
		if err != nil {
			return err
		}
		// One automatic choice at a time, so that concurrent setups get
		// different blocks.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('routevpn.ipam.auto_prefix'))`); err != nil {
			return err
		}
		prefix, err := ipam.AutoPrefix(ctx, tx, supernet, ipam.AutoPrefixBits)
		if err != nil {
			return err
		}
		if out.Pool, _, err = ipam.Set(ctx, tx, id, DefaultEngineID, prefix, actor.UserID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_created").Target("vpn_node", id.String()).
			With("name", *f.Name).With("region_code", *f.RegionCode).With("tiers", *f.Tiers).
			With("setup", true).With("ipv4_pool", prefix.String()).With("auto_enable", o.AutoEnable)); err != nil {
			return err
		}
		if out.Token, err = issueToken(ctx, tx, actor, n); err != nil {
			return err
		}
		out.Node, err = getAdmin(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.events.WithLabelValues("created").Inc()
	return &out, nil
}

// SetupToken issues a new enrolment token for a node's setup command (the
// earlier one stops working). The node needs the IPv4 pool of its default
// engine, which its server's inbound is created with.
func (s *Service) SetupToken(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) (*SetupResult, error) {
	if !actor.Has(PermEnrol) {
		return nil, ErrForbidden
	}
	var out SetupResult
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := get(ctx, tx, nodeID, true)
		if err != nil {
			return err
		}
		if n.DecommissionedAt != nil {
			return ErrDecommissioned
		}
		if out.Pool, err = ipam.Get(ctx, tx, nodeID, DefaultEngineID, ipam.IPv4, false); err != nil {
			return err
		}
		out.Node = n
		out.Token, err = issueToken(ctx, tx, actor, n)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// InstallTarget is what a node's setup script needs, found by the
// enrolment token the script carries.
type InstallTarget struct {
	NodeID    uuid.UUID
	Name      string
	VPNPort   int
	IPv4Pool  netip.Prefix
	ExpiresAt time.Time
}

// InstallTarget looks up a valid (unused, unrevoked, unexpired) enrolment
// token without consuming it: the setup script downloads the Agent with it
// before the Agent enrols with it.
func (s *Service) InstallTarget(ctx context.Context, token string) (*InstallTarget, error) {
	if !tokenPattern.MatchString(token) {
		return nil, ErrInvalidSetupToken
	}
	var t InstallTarget
	var pool *netip.Prefix
	err := s.pool.QueryRow(ctx, `
		SELECT n.id, n.name, n.vpn_port, p.cidr, t.expires_at
		FROM vpn_node_enrolment_tokens t
		JOIN vpn_nodes n ON n.id = t.node_id
		LEFT JOIN ip_pools p ON p.node_id = n.id AND p.engine_id = 'default' AND p.family = 4
		WHERE t.token_hash = $1 AND t.used_at IS NULL AND t.revoked_at IS NULL AND t.expires_at > now()`,
		hashToken(token)).Scan(&t.NodeID, &t.Name, &t.VPNPort, &pool, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidSetupToken
	}
	if err != nil {
		return nil, err
	}
	if pool == nil {
		return nil, ipam.ErrNoPool
	}
	t.IPv4Pool = *pool
	return &t, nil
}

// RequestProbe asks the worker to probe an enrolled node with a real
// connection now. The first probe of a node adds its permanent probe peer
// (ADR-0039); on a node with customers that briefly interrupts their
// sessions (ADR-0028), as every peer change does. Later probes change
// nothing on the node.
func (s *Service) RequestProbe(ctx context.Context, actor *authctx.Principal, nodeID uuid.UUID) (*Node, error) {
	if !actor.Has(PermWrite) {
		return nil, ErrForbidden
	}
	var out *Node
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := get(ctx, tx, nodeID, true)
		if err != nil {
			return err
		}
		if n.DecommissionedAt != nil {
			return ErrDecommissioned
		}
		if n.EnrolmentStatus != EnrolmentEnrolled {
			return ErrNotEnrolled
		}
		if _, err := tx.Exec(ctx, `UPDATE vpn_node_status SET probe_requested_at = now(), probe_next_at = NULL WHERE node_id = $1`,
			nodeID); err != nil {
			return err
		}
		if out, err = getAdmin(ctx, tx, nodeID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.node_probe_requested").Target("vpn_node", nodeID.String()))
	})
	return out, err
}

// probePeerInstalled is true when node n holds its permanent probe peer
// for the default engine's current pools (ADR-0039). The address
// expressions mirror ipam.ProbeAddress and provisioning's reconciliation.
const probePeerInstalled = `EXISTS (
	SELECT 1 FROM vpn_probe_peers pp
	CROSS JOIN LATERAL (SELECT pp.node_id, pp.engine_id) pr
	LEFT JOIN LATERAL ` + provisioning.ProbeRanges + ` r ON true
	WHERE pp.node_id = n.id AND pp.engine_id = 'default' AND pp.installed_at IS NOT NULL AND r.r4 IS NOT NULL
	  AND pp.address = set_masklen(broadcast(r.r4) - 1, 32)
	  AND pp.address_v6 IS NOT DISTINCT FROM CASE WHEN r.r6 IS NULL THEN NULL ELSE set_masklen(broadcast(r.r6), 128) END)`

// ProbeTarget is a node due for a connection probe.
type ProbeTarget struct {
	NodeID     uuid.UUID
	PublicHost string
	VPNPort    int
	// Engine is the node's default engine (nil if it has not reported it).
	Engine *Engine
	// Pool4 and Pool6 are the default engine's pools (Pool6 invalid
	// without one; Pool4 invalid if the node has none), or on a fleet
	// engine the fleet ranges (provisioning.ProbeRanges).
	Pool4, Pool6 netip.Prefix
	// Fleet: the default engine is a fleet engine without a pool (its
	// subnet is the IPv4 fleet range); Pool4 and Pool6 are the fleet
	// ranges, so the probe peer gets the fleet probe address.
	Fleet bool
	// ProbeAddressTaken is set when a peer holds the probe address (a pool
	// from before ADR-0030 that a peer filled up to its last address).
	ProbeAddressTaken bool
	AutoEnable        bool
	Requested         bool
	// Routine is set for an enabled node's routine probe (NODE_PROBE_EVERY).
	Routine bool
}

// ProbeFailingAfter consecutive failed probes of an enabled node mean its
// tunnel is failing: customers probably cannot connect although the Agent
// reports. The node is not disabled for it (a false alarm would move every
// customer); operators are alerted.
const ProbeFailingAfter = 2

// ProbeTargets returns up to limit nodes due for a probe, in this order:
//
//   - nodes whose probe an operator requested;
//   - nodes waiting to be enabled whose Agent is connected and healthy
//     (after the retry delay of a failed probe);
//   - with every > 0, enabled nodes that hold their permanent probe peer
//     (ADR-0039), whose Agent is connected and healthy and whose last probe
//     is older than every, or whose failed probe is due for its retry (the
//     routine probe), the longest unprobed first. A node without the peer
//     is not probed routinely: adding the peer resets the inbound's
//     sessions once, which an operator's probe does.
func (s *Service) ProbeTargets(ctx context.Context, limit int, streamFreshness, every time.Duration) ([]*ProbeTarget, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT n.id, n.public_host, n.vpn_port, n.auto_enable, s.probe_requested_at IS NOT NULL,
		       s.probe_requested_at IS NULL AND n.admin_state = 'enabled', r.r4, r.r6, COALESCE(r.fleet, false),
		       EXISTS (SELECT 1 FROM vpn_peers v WHERE v.node_id = n.id AND v.status IN ('provisioning', 'active', 'revoking')
		               AND (v.address = set_masklen(broadcast(r.r4) - 1, 32)
		                    OR (r.r6 IS NOT NULL AND v.address_v6 = set_masklen(broadcast(r.r6), 128))))
		FROM vpn_nodes n
		JOIN vpn_node_status s ON s.node_id = n.id
		CROSS JOIN LATERAL (SELECT n.id AS node_id, 'default'::text AS engine_id) pr
		LEFT JOIN LATERAL `+provisioning.ProbeRanges+` r ON true
		WHERE n.enrolment_status = 'enrolled' AND n.decommissioned_at IS NULL AND (
		      s.probe_requested_at IS NOT NULL
		   OR (s.health = 'healthy'
		       AND COALESCE(s.stream_seen_at > now() - make_interval(secs => $2), false)
		       AND EXISTS (SELECT 1 FROM vpn_node_engines e WHERE e.node_id = n.id AND e.engine_id = 'default' AND e.withdrawn_at IS NULL)
		       AND (    (n.auto_enable AND n.admin_state = 'disabled'
		                 AND (s.probe_next_at IS NULL OR s.probe_next_at <= now()))
		             OR ($3 > 0 AND n.admin_state = 'enabled' AND `+probePeerInstalled+`
		                 AND (s.probe_next_at <= now()
		                      OR (s.probe_next_at IS NULL
		                          AND (s.last_probe_at IS NULL OR s.last_probe_at <= now() - make_interval(secs => $3))))))))
		ORDER BY s.probe_requested_at NULLS LAST, n.admin_state = 'enabled', s.last_probe_at NULLS FIRST, n.id
		LIMIT $1`, limit, streamFreshness.Seconds(), every.Seconds())
	if err != nil {
		return nil, err
	}
	var out []*ProbeTarget
	for rows.Next() {
		var t ProbeTarget
		var p4, p6 *netip.Prefix
		if err := rows.Scan(&t.NodeID, &t.PublicHost, &t.VPNPort, &t.AutoEnable, &t.Requested, &t.Routine, &p4, &p6, &t.Fleet,
			&t.ProbeAddressTaken); err != nil {
			rows.Close()
			return nil, err
		}
		if p4 != nil {
			t.Pool4 = *p4
		}
		if p6 != nil {
			t.Pool6 = *p6
		}
		out = append(out, &t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, t := range out {
		e, err := GetEngine(ctx, s.pool, t.NodeID, DefaultEngineID)
		if err != nil {
			return nil, err
		}
		if e != nil && e.WithdrawnAt == nil {
			t.Engine = e
		}
	}
	return out, nil
}

// ProbeOutcome is a completed probe to record.
type ProbeOutcome struct {
	StartedAt time.Time
	OK        bool
	Stage     string
	Error     string
	Duration  time.Duration
}

// probeRetry is the delay after the given number of consecutive failures.
func probeRetry(failures int) time.Duration {
	d := ProbeRetryMin
	for i := 1; i < failures && d < ProbeRetryMax; i++ {
		d *= 2
	}
	return min(d, ProbeRetryMax)
}

// RecordProbe stores a probe's outcome. A successful probe of a node
// waiting to be enabled enables it (audited as the system). A failed probe
// of a node waiting to be enabled, or of an enabled node, schedules the
// next attempt (an enabled node's routine probe retries sooner than its
// interval, so a failing tunnel is confirmed quickly). It reports whether
// the node was enabled.
func (s *Service) RecordProbe(ctx context.Context, nodeID uuid.UUID, o ProbeOutcome) (enabled bool, err error) {
	var errText *string
	if !o.OK {
		e := o.Error
		if e == "" {
			e = "the probe failed"
		}
		errText = &e
	}
	ms := min(max(o.Duration.Milliseconds(), 0), 600_000)
	failing := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		failing = false
		n, err := get(ctx, tx, nodeID, true)
		if err != nil {
			return err
		}
		failures := 0
		var next *time.Time
		if !o.OK {
			failures = min(n.Status.Probe.Failures+1, 1_000_000)
			if n.AutoEnable || n.AdminState == StateEnabled {
				t := time.Now().Add(probeRetry(failures))
				next = &t
			}
			failing = n.AdminState == StateEnabled && failures == ProbeFailingAfter
		}
		// A request that arrived while the probe ran stays pending.
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_node_status SET last_probe_at = now(), last_probe_ok = $2, last_probe_stage = $3, last_probe_error = $4,
			       last_probe_ms = $5, probe_failures = $6, probe_next_at = $7,
			       probe_requested_at = CASE WHEN probe_requested_at <= $8 THEN NULL ELSE probe_requested_at END
			WHERE node_id = $1`, nodeID, o.OK, o.Stage, errText, ms, failures, next, o.StartedAt); err != nil {
			return err
		}
		if !o.OK || !n.AutoEnable || n.AdminState != StateDisabled || n.EnrolmentStatus != EnrolmentEnrolled || n.DecommissionedAt != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE vpn_nodes SET admin_state = 'enabled', admin_state_reason = NULL, admin_state_changed_at = now(), auto_enable = false
			WHERE id = $1`, nodeID); err != nil {
			return err
		}
		enabled = true
		return audit.Record(ctx, tx, audit.Event{ActorType: audit.ActorSystem, Action: "system.node_auto_enabled"}.
			Target("vpn_node", nodeID.String()).With("probe_ms", ms))
	})
	if err != nil {
		return false, err
	}
	if o.OK {
		s.events.WithLabelValues("probe_succeeded").Inc()
	} else {
		s.events.WithLabelValues("probe_failed").Inc()
	}
	if failing {
		// Counted once per episode, when an enabled node starts failing.
		s.events.WithLabelValues("tunnel_failing").Inc()
	}
	if enabled {
		s.events.WithLabelValues("auto_enabled").Inc()
	}
	return enabled, nil
}
