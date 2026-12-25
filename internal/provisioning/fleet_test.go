package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/ipam"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// Integration tests of the fleet reconciler (ADR-0048 Phase 3, step 3D).
// They skip without ROUTEVPN_TEST_DATABASE_URL.

var (
	fleetAll   = FleetSettings{Mode: FleetModeAll}
	fleetStaff = FleetSettings{Mode: FleetModeStaff}
	fleetOff   = FleetSettings{Mode: FleetModeOff}
)

// readyFleetNode is a fleet node whose Agent has stored a first snapshot
// and is healthy.
func readyFleetNode(t *testing.T, pool *pgxpool.Pool) uuid.UUID {
	t.Helper()
	node := fleetNode(t, pool)
	snapshotStored(t, pool, node)
	if _, err := pool.Exec(context.Background(), `UPDATE vpn_node_status SET health = 'healthy' WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	return node
}

func snapshotStored(t *testing.T, pool *pgxpool.Pool, node uuid.UUID) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE vpn_node_sync SET desired_revision = GREATEST(desired_revision, 1),
		snapshot_revision = GREATEST(desired_revision, 1) WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
}

// fleetCustomer is an active account with an active subscription (tier
// standard, every region, 30 days left) and one device; staff gives the
// account the support role; addr allocates the device's fleet address.
type fleetCustomer struct {
	fleetDevice
	sub uuid.UUID
}

func newFleetCustomer(t *testing.T, pool *pgxpool.Pool, staff, addr bool) fleetCustomer {
	t.Helper()
	ctx := context.Background()
	c := fleetCustomer{fleetDevice: newFleetDevice(t, pool)}
	if _, err := pool.Exec(ctx, `UPDATE users SET status = 'active', email_verified_at = now() WHERE id = $1`, c.user); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `
		WITH p AS (INSERT INTO plans (code, name, duration_days, device_limit, bandwidth_limit_bytes) VALUES ($2, 'Fleet', 30, 5, 1000000)
		           RETURNING id)
		INSERT INTO subscriptions (user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit,
			bandwidth_limit_bytes, tier, allowed_regions, starts_at, ends_at)
		SELECT $1, p.id, 'active', 'admin', $2, 'Fleet', 30, 5, 1000000, 'standard', '{}', now() - interval '1 day',
		       date_trunc('second', now()) + interval '29 days' FROM p
		RETURNING id`, c.user, "f-"+uuid.NewString()[:8]).Scan(&c.sub); err != nil {
		t.Fatal(err)
	}
	if staff {
		if _, err := pool.Exec(ctx, `INSERT INTO user_roles (user_id, role_id) SELECT $1, id FROM roles WHERE name = 'support'`, c.user); err != nil {
			t.Fatal(err)
		}
	}
	if addr {
		inTx(t, pool, func(tx pgx.Tx) error {
			_, err := ipam.AllocateFleet(ctx, tx, c.device, ipam.IPv4)
			return err
		})
	}
	return c
}

// fleetRows returns the device's live installations by node.
func fleetRows(t *testing.T, pool *pgxpool.Pool, device uuid.UUID) map[uuid.UUID]*Peer {
	t.Helper()
	list, err := FleetPeersForDevice(context.Background(), pool, device)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uuid.UUID]*Peer{}
	for _, p := range list {
		if p.Status == PeerProvisioning || p.Status == PeerActive {
			out[p.NodeID] = p
		}
	}
	return out
}

// fleetHistory returns all of the device's installations, oldest first.
func fleetHistory(t *testing.T, pool *pgxpool.Pool, device uuid.UUID) []*Peer {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT id FROM vpn_peers WHERE device_id = $1 AND scope = 'fleet' ORDER BY created_at, id`, device)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		t.Fatal(err)
	}
	out := make([]*Peer, len(ids))
	for i, id := range ids {
		if out[i], err = GetPeer(context.Background(), pool, id, false); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func reconcile(t *testing.T, pool *pgxpool.Pool, s FleetSettings) FleetRun {
	t.Helper()
	run, err := ReconcileFleet(context.Background(), pool, s, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// lastChange is the newest change row of the peer.
func lastChange(t *testing.T, pool *pgxpool.Pool, peer uuid.UUID) changeRow {
	t.Helper()
	var c changeRow
	if err := pool.QueryRow(context.Background(), `SELECT peer_id, generation, kind, priority, revision FROM vpn_node_changes
		WHERE peer_id = $1 ORDER BY id DESC LIMIT 1`, peer).Scan(&c.Peer, &c.Gen, &c.Kind, &c.Priority, &c.Revision); err != nil {
		t.Fatal(err)
	}
	return c
}

// TestFleetModesMatchConfig: the provisioning modes are the config values.
func TestFleetModesMatchConfig(t *testing.T) {
	if FleetModeOff != config.FleetModeOff || FleetModeStaff != config.FleetModeStaff || FleetModeAll != config.FleetModeAll {
		t.Fatal("fleet modes differ from the config package's")
	}
	for in, want := range map[string]string{"": FleetModeOff, "off": FleetModeOff, "bogus": FleetModeOff, "staff": FleetModeStaff, "all": FleetModeAll} {
		if got := (FleetSettings{Mode: in}).EffectiveMode(); got != want {
			t.Errorf("mode %q: %q, want %q", in, got, want)
		}
	}
	for _, r := range []FleetReconcile{{Reason: FleetJobAddress}, {UserID: &uuid.Nil, Reason: FleetJobAddress},
		{UserID: new(uuid.New()), DeviceID: new(uuid.New()), Reason: FleetJobAddress}, {DeviceID: new(uuid.New()), Reason: "x"}} {
		if err := r.validate(); !errors.Is(err, ErrInvalidRevocation) {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// TestFleetReconcileCreatesAndGates: the periodic run installs every
// eligible device holding an address on every ready fleet node (one
// requested event and one priority-0 upsert change each, not_after the
// exact ends_at), nothing on a node without a first snapshot, nothing for a
// device without an address, and nothing twice; staff mode installs staff
// accounts only and removes the rest (fleet_disabled, priority 0); off
// removes everything.
func TestFleetReconcileCreatesAndGates(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	waiting := fleetNode(t, pool) // no snapshot yet
	ready := readyFleetNode(t, pool)
	plain := newFleetCustomer(t, pool, false, true)
	noAddr := newFleetCustomer(t, pool, false, false)
	staff := newFleetCustomer(t, pool, true, true)
	session := mailboxNode(t, pool, true) // an ordinary node gets nothing

	run := reconcile(t, pool, fleetAll)
	if run.Created != 2 || run.Eligible != 2 || run.Gated[fleetGateSnapshot] != 1 || run.Revoked != 0 {
		t.Fatalf("first run: %+v", run)
	}
	for _, c := range []fleetCustomer{plain, staff} {
		rows := fleetRows(t, pool, c.device)
		p := rows[ready]
		if len(rows) != 1 || p == nil {
			t.Fatalf("installations of %v: %v", c.device, rows)
		}
		var endsAt time.Time
		if err := pool.QueryRow(ctx, `SELECT ends_at FROM subscriptions WHERE id = $1`, c.sub).Scan(&endsAt); err != nil {
			t.Fatal(err)
		}
		addr, err := ipam.DeviceFleetAddress(ctx, pool, c.device, ipam.IPv4)
		if err != nil {
			t.Fatal(err)
		}
		if p.Status != PeerProvisioning || p.Generation != 1 || p.EngineID != DefaultEngineID || p.Scope != ScopeFleet ||
			p.NotAfter == nil || !p.NotAfter.Equal(endsAt) || p.Address != addr.Address || p.DeviceKeyID != c.key {
			t.Fatalf("installation: %+v (ends_at %v, address %v)", p, endsAt, addr.Address)
		}
		if ch := lastChange(t, pool, p.ID); ch.Kind != ChangeUpsert || ch.Priority != 0 || ch.Gen != 1 {
			t.Fatalf("change row: %+v", ch)
		}
		if n := events(t, pool, p.ID, "requested"); n != 1 {
			t.Fatalf("requested events: %d", n)
		}
	}
	if rows := fleetRows(t, pool, noAddr.device); len(rows) != 0 {
		t.Fatalf("a device without an address was installed: %v", rows)
	}
	var onSession int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peers WHERE node_id = $1`, session).Scan(&onSession); err != nil || onSession != 0 {
		t.Fatalf("rows on an ordinary node: %d %v", onSession, err)
	}

	// Idempotent.
	if run := reconcile(t, pool, fleetAll); run.Created != 0 || run.Revoked != 0 {
		t.Fatalf("second run: %+v", run)
	}
	// The first snapshot opens the gate.
	snapshotStored(t, pool, waiting)
	if run := reconcile(t, pool, fleetAll); run.Created != 2 || len(run.Gated) != 0 {
		t.Fatalf("after the snapshot: %+v", run)
	}

	// Staff mode: the non-staff installations go, fleet_disabled, priority 0.
	run = reconcile(t, pool, fleetStaff)
	if run.Revoked != 2 || run.Created != 0 {
		t.Fatalf("staff mode: %+v", run)
	}
	if len(fleetRows(t, pool, plain.device)) != 0 || len(fleetRows(t, pool, staff.device)) != 2 {
		t.Fatal("staff mode kept the wrong installations")
	}
	gone := fleetHistory(t, pool, plain.device)
	if len(gone) != 2 {
		t.Fatalf("history: %d", len(gone))
	}
	for _, p := range gone {
		if p.Status != PeerRevoking || p.RevokeReason == nil || *p.RevokeReason != RevokeFleetDisabled || p.Generation != 2 {
			t.Fatalf("staff-mode removal: %+v", p)
		}
		if ch := lastChange(t, pool, p.ID); ch.Kind != ChangeRemove || ch.Priority != 0 || ch.Gen != 2 {
			t.Fatalf("staff-mode removal change: %+v", ch)
		}
	}
	// Off: everything goes.
	if run := reconcile(t, pool, fleetOff); run.Revoked != 2 || run.Created != 0 || run.Eligible != 0 {
		t.Fatalf("off: %+v", run)
	}
	if len(fleetRows(t, pool, staff.device)) != 0 {
		t.Fatal("off kept installations")
	}
	if run := reconcile(t, pool, fleetOff); run.Revoked != 0 {
		t.Fatalf("off again: %+v", run)
	}
}

// TestFleetRevocationReasons: each way an installation stops being wanted
// is revoked with its reason at RevokePriority (entitlements 1, the
// fleet's own reasons 0), and nothing is created again for it.
func TestFleetRevocationReasons(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	cases := []struct {
		reason string
		apply  string
	}{
		{ReasonDeviceRevoked, `UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE id = $2`},
		{ReasonKeyRotated, `UPDATE device_keys SET revoked_at = now(), revoked_reason = 'rotated' WHERE device_id = $2`},
		{ReasonAccountSuspended, `UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`},
		{ReasonAccountDeleted, `UPDATE users SET status = 'deleted', deleted_at = now() WHERE id = $1`},
		{ReasonSubscriptionSuspended, `UPDATE subscriptions SET status = 'suspended', suspended_at = now(), suspend_reason = 'x' WHERE user_id = $1`},
		{ReasonSubscriptionEnded, `UPDATE subscriptions SET status = 'expired', ended_at = now(), end_reason = 'expired' WHERE user_id = $1`},
		{ReasonBandwidthExceeded, `INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes, exceeded_at)
			SELECT id, 0, 1000000, 1000000, now() FROM subscriptions WHERE user_id = $1`},
		// The days before the first full term of a changed plan (ADR-0056).
		{ReasonBandwidthExceeded, `, c AS (UPDATE subscriptions SET terms_from = now() + interval '5 days', terms_base = 2, terms_first_bytes = 10 WHERE user_id = $1 RETURNING id)
			INSERT INTO usage_terms (subscription_id, term, bytes, limit_bytes, exceeded_at) SELECT id, 1, 10, 10, now() FROM c`},
		{RevokeIdle, `UPDATE device_addresses SET reclaim_requested_at = now() WHERE device_id = $2`},
		{RevokeNodeDrained, `UPDATE subscriptions SET tier = 'premium' WHERE user_id = $1`},
		{RevokeNodeDrained, `UPDATE subscriptions SET allowed_regions = '{de}' WHERE user_id = $1`},
	}
	custs := make([]fleetCustomer, len(cases))
	for i := range cases {
		custs[i] = newFleetCustomer(t, pool, false, true)
	}
	keep := newFleetCustomer(t, pool, false, true)
	if run := reconcile(t, pool, fleetAll); run.Created != int64(len(cases)+1) {
		t.Fatalf("created %+v", run)
	}
	for i, c := range cases {
		if _, err := pool.Exec(ctx, `WITH typed AS (SELECT $1::uuid, $2::uuid) `+c.apply, custs[i].user, custs[i].device); err != nil {
			t.Fatalf("%s: %v", c.reason, err)
		}
	}
	run := reconcile(t, pool, fleetAll)
	if run.Revoked != int64(len(cases)) || run.Created != 0 {
		t.Fatalf("run: %+v", run)
	}
	for i, c := range cases {
		list := fleetHistory(t, pool, custs[i].device)
		if len(list) != 1 {
			t.Fatalf("%s: %v", c.reason, list)
		}
		p := list[0]
		if p.Status != PeerRevoking || p.RevokeReason == nil || *p.RevokeReason != c.reason {
			t.Errorf("case %d: %s, got %+v", i, c.reason, p.RevokeReason)
			continue
		}
		if ch := lastChange(t, pool, p.ID); ch.Kind != ChangeRemove || ch.Priority != RevokePriority(c.reason) {
			t.Errorf("%s: change %+v, want priority %d", c.reason, ch, RevokePriority(c.reason))
		}
	}
	if RevokePriority(RevokeNodeDrained) != 0 || RevokePriority(RevokeFleetDisabled) != 0 || RevokePriority(ReasonDeviceRevoked) != 1 {
		t.Fatal("fleet reasons must be priority 0, entitlements 1")
	}
	if len(fleetRows(t, pool, keep.device)) != 1 {
		t.Fatal("an eligible device lost its installation")
	}
	if run := reconcile(t, pool, fleetAll); run.Created != 0 || run.Revoked != 0 {
		t.Fatalf("again: %+v", run)
	}

	// The node drains: node_drained, priority 0; maintenance keeps them.
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET admin_state = 'maintenance' WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if run := reconcile(t, pool, fleetAll); run.Revoked != 0 {
		t.Fatalf("maintenance: %+v", run)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_nodes SET admin_state = 'draining' WHERE id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if run := reconcile(t, pool, fleetAll); run.Revoked != 1 || run.Eligible != 0 {
		t.Fatalf("draining: %+v", run)
	}
	list := fleetHistory(t, pool, keep.device)
	if len(list) != 1 || *list[0].RevokeReason != RevokeNodeDrained || lastChange(t, pool, list[0].ID).Priority != 0 {
		t.Fatalf("drained: %+v", list)
	}
}

// bulkFleetDevices creates n fleet-eligible accounts (active, subscribed,
// one device with a key and a fleet address from offset first on) in one
// statement and returns how many it made.
func bulkFleetDevices(t *testing.T, pool *pgxpool.Pool, n, first int) int {
	t.Helper()
	tag := uuid.NewString()[:8]
	var made int
	if err := pool.QueryRow(context.Background(), `
		WITH p AS (INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('b-' || $2, 'Bulk', 30, 5) RETURNING id),
		u AS (INSERT INTO users (email, password_hash, status, email_verified_at)
		      SELECT 'b' || g || '-' || $2 || '@example.com', '!', 'active', now() FROM generate_series(1, $1) g RETURNING id),
		s AS (INSERT INTO subscriptions (user_id, plan_id, status, source, plan_code, plan_name, duration_days, device_limit,
		          tier, allowed_regions, starts_at, ends_at)
		      SELECT u.id, p.id, 'active', 'admin', 'b-' || $2, 'Bulk', 30, 5, 'standard', '{}', now() - interval '1 day',
		             date_trunc('second', now()) + interval '29 days' FROM u, p RETURNING user_id),
		d AS (INSERT INTO devices (user_id, name, platform) SELECT user_id, 'd', 'linux' FROM s RETURNING id),
		k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5(id::text) || md5(id::text), 'hex') FROM d
		      RETURNING device_id),
		a AS (INSERT INTO device_addresses (device_id, family, pool_id, address)
		      SELECT device_id, 4, (SELECT id FROM vpn_fleet_pools WHERE family = 4),
		             set_masklen('10.200.0.0'::inet + ($3 + row_number() OVER (ORDER BY device_id) - 1), 32) FROM k
		      RETURNING device_id)
		SELECT count(*) FROM a`, n, tag, first).Scan(&made); err != nil {
		t.Fatal(err)
	}
	return made
}

// TestFleetThrottle: a node takes at most FleetPendingLimit provisioning
// installations; once the Agent applies some, the next run fills up again.
func TestFleetThrottle(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	total := FleetPendingLimit + 10
	if n := bulkFleetDevices(t, pool, total, 2); n != total {
		t.Fatalf("made %d", n)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != FleetPendingLimit {
		t.Fatalf("first run: %+v", run)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != 0 || run.Gated[fleetGateThrottled] != 1 {
		t.Fatalf("throttled run: %+v", run)
	}
	h, err := ReadFleetHealth(ctx, pool, fleetAll)
	if err != nil || h.Missing != 10 || h.CoverageGap != int64(total) || h.Installations[PeerProvisioning] != FleetPendingLimit {
		t.Fatalf("health: %+v %v", h, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'active', applied_generation = generation, activated_at = now()
		WHERE id IN (SELECT id FROM vpn_peers WHERE node_id = $1 ORDER BY id LIMIT 4)`, node); err != nil {
		t.Fatal(err)
	}
	if run := reconcile(t, pool, fleetAll); run.Created != 4 {
		t.Fatalf("after 4 applied: %+v", run)
	}
}

// TestFleetRenewal: a renewal bumps the generation, sets not_after to the
// new ends_at and writes a renewed event and a priority-0 upsert; repeated,
// it does nothing. The device job renews too; a late installation counts.
func TestFleetRenewal(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	reconcile(t, pool, fleetAll)
	p := fleetRows(t, pool, c.device)[node]
	if p == nil {
		t.Fatal("not installed")
	}
	if due, err := FleetRenewalDue(ctx, pool, fleetAll); err != nil || due != 0 {
		t.Fatalf("due before: %d %v", due, err)
	}
	var endsAt time.Time
	if err := pool.QueryRow(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days' WHERE id = $1 RETURNING ends_at`,
		c.sub).Scan(&endsAt); err != nil {
		t.Fatal(err)
	}
	if due, err := FleetRenewalDue(ctx, pool, fleetAll); err != nil || due != 1 {
		t.Fatalf("due: %d %v", due, err)
	}
	if n, err := RenewFleet(ctx, pool, fleetAll); err != nil || n != 1 {
		t.Fatalf("renew: %d %v", n, err)
	}
	got, err := GetPeer(ctx, pool, p.ID, false)
	if err != nil || got.Generation != 2 || !got.NotAfter.Equal(endsAt) || got.Status != PeerProvisioning {
		t.Fatalf("renewed: %+v %v", got, err)
	}
	if ch := lastChange(t, pool, p.ID); ch.Kind != ChangeUpsert || ch.Priority != 0 || ch.Gen != 2 {
		t.Fatalf("renewal change: %+v", ch)
	}
	var detail string
	if err := pool.QueryRow(ctx, `SELECT detail FROM vpn_peer_events WHERE peer_id = $1 AND event = 'renewed'`, p.ID).Scan(&detail); err != nil ||
		!strings.HasPrefix(detail, "not_after "+endsAt.UTC().Format("2006-01-02T15:04:05")) {
		t.Fatalf("renewed event: %q %v", detail, err)
	}
	if n, err := RenewFleet(ctx, pool, fleetAll); err != nil || n != 0 {
		t.Fatalf("renew again: %d %v", n, err)
	}

	// The device job, through the Provisioner (a job of Extend or Fulfil).
	reg := prometheus.NewRegistry()
	prov, err := NewProvisioner(pool, NewMailbox(pool), logger.Discard(), reg)
	if err != nil {
		t.Fatal(err)
	}
	prov.Fleet = fleetAll
	if err := pool.QueryRow(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '1 day' WHERE id = $1 RETURNING ends_at`,
		c.sub).Scan(&endsAt); err != nil {
		t.Fatal(err)
	}
	runJob(t, ctx, prov, KindFleetReconcileDevice, FleetReconcile{UserID: &c.user, Reason: FleetJobRenewed})
	if got, _ := GetPeer(ctx, pool, p.ID, false); got.Generation != 3 || !got.NotAfter.Equal(endsAt) {
		t.Fatalf("job renewal: %+v", got)
	}
	if v := testutil.ToFloat64(prov.fleet.changes.WithLabelValues("renewed")); v != 1 {
		t.Fatalf("renewed counter %v", v)
	}
	// A bad payload is permanent.
	raw, _ := json.Marshal(FleetReconcile{Reason: FleetJobRenewed})
	if err := prov.Handle(ctx, &queue.Job{ID: uuid.New(), Kind: KindFleetReconcileDevice, Payload: raw, Attempt: 1, MaxAttempts: 3}); !queue.IsPermanent(err) {
		t.Fatalf("bad payload: %v", err)
	}

	// Late: not_after within the hour while the subscription runs on.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET not_after = now() + interval '30 minutes' WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if h, err := ReadFleetHealth(ctx, pool, fleetAll); err != nil || h.RenewalLate != 1 {
		t.Fatalf("late: %+v %v", h, err)
	}
	if n, _ := RenewFleet(ctx, pool, fleetAll); n != 1 {
		t.Fatal("the sweep did not renew the late installation")
	}
	if h, _ := ReadFleetHealth(ctx, pool, fleetAll); h.RenewalLate != 0 {
		t.Fatalf("still late: %+v", h)
	}
}

// TestFleetDeviceJob: the device job installs one device on every ready
// node at once (not on a node waiting for its snapshot), queued by
// EnqueueFleetReconcile (one job per call); with
// the mode off it removes the device's installations.
func TestFleetDeviceJob(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	n1, n2 := readyFleetNode(t, pool), readyFleetNode(t, pool)
	waiting := fleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	other := newFleetCustomer(t, pool, false, true)
	inTx(t, pool, func(tx pgx.Tx) error {
		for range 3 {
			if err := EnqueueFleetReconcile(ctx, tx, FleetReconcile{DeviceID: &c.device, Reason: FleetJobAddress}); err != nil {
				return err
			}
		}
		return nil
	})
	var jobs, prio int
	if err := pool.QueryRow(ctx, `SELECT count(*), max(priority) FROM jobs WHERE kind = $1`, KindFleetReconcileDevice).Scan(&jobs, &prio); err != nil ||
		jobs != 3 || prio != fleetJobPriority {
		t.Fatalf("jobs %d priority %d %v", jobs, prio, err)
	}
	out, err := ReconcileFleetDevices(ctx, pool, fleetAll, []uuid.UUID{c.device})
	if err != nil || out.Created != 2 {
		t.Fatalf("device job: %+v %v", out, err)
	}
	rows := fleetRows(t, pool, c.device)
	if rows[n1] == nil || rows[n2] == nil || rows[waiting] != nil {
		t.Fatalf("installations: %v", rows)
	}
	if len(fleetRows(t, pool, other.device)) != 0 {
		t.Fatal("the job installed another device")
	}
	if out, err := ReconcileFleetDevices(ctx, pool, fleetAll, []uuid.UUID{c.device}); err != nil || out != (FleetDeviceRun{}) {
		t.Fatalf("again: %+v %v", out, err)
	}
	if out, err := ReconcileFleetDevices(ctx, pool, fleetOff, []uuid.UUID{c.device}); err != nil || out.Revoked != 2 || out.Created != 0 {
		t.Fatalf("off: %+v %v", out, err)
	}
}

// TestFleetAddressReclaim: an idle device is marked and its installations
// revoked (idle) in one step, nothing is installed while it is marked, and
// the address is released into quarantine only once no installation is
// live; a device used again is unmarked and installed again; a revoked
// device's address is released once its installations are gone.
func TestFleetAddressReclaim(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	idle, back, gone := newFleetCustomer(t, pool, false, true), newFleetCustomer(t, pool, false, true), newFleetCustomer(t, pool, false, true)
	fresh := newFleetCustomer(t, pool, false, true)
	reconcile(t, pool, fleetAll)
	for _, c := range []fleetCustomer{idle, back} {
		if _, err := pool.Exec(ctx, `UPDATE device_addresses SET allocated_at = now() - interval '31 days' WHERE device_id = $1`, c.device); err != nil {
			t.Fatal(err)
		}
	}
	// back had a handshake 31 days ago, after the allocation.
	handshake(t, pool, fleetRows(t, pool, back.device)[node], time.Now().Add(-31*24*time.Hour+time.Hour))
	if _, err := pool.Exec(ctx, `UPDATE devices SET status = 'revoked', revoked_at = now(), revoked_reason = 'user' WHERE id = $1`, gone.device); err != nil {
		t.Fatal(err)
	}
	const after = 30 * 24 * time.Hour
	out, err := ReclaimFleetAddresses(ctx, pool, after)
	if err != nil || out.Marked != 2 || out.Revoked != 2 || out.Released != 0 || out.RevokedDevices != 0 {
		t.Fatalf("first run: %+v %v", out, err)
	}
	for _, c := range []fleetCustomer{idle, back} {
		list := fleetHistory(t, pool, c.device)
		if len(list) != 1 || list[0].Status != PeerRevoking || *list[0].RevokeReason != RevokeIdle || lastChange(t, pool, list[0].ID).Priority != 0 {
			t.Fatalf("idle removal: %+v", list)
		}
	}
	if len(fleetRows(t, pool, fresh.device)) != 1 {
		t.Fatal("a fresh device lost its installation")
	}
	// Marked: the reconciler installs nothing and the address stays; it
	// revokes the revoked device's installation (the outbox's safety net).
	if run := reconcile(t, pool, fleetAll); run.Created != 0 || run.Revoked != 1 {
		t.Fatalf("installed while marked: %+v", run)
	}
	if out, err := ReclaimFleetAddresses(ctx, pool, after); err != nil || out.Released != 0 || out.RevokedDevices != 0 {
		t.Fatalf("released while revoking: %+v %v", out, err)
	}
	// back is used again (a handshake now) before the removal finishes.
	handshake(t, pool, fleetRows(t, pool, fresh.device)[node], time.Now()) // unrelated device: no effect
	if _, err := pool.Exec(ctx, `UPDATE vpn_sessions SET last_handshake_at = now() WHERE device_id = $1`, back.device); err != nil {
		t.Fatal(err)
	}
	// The Agent confirms the removals.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'revoked', revoked_at = now(), applied_generation = generation
		WHERE scope = 'fleet' AND status = 'revoking'`); err != nil {
		t.Fatal(err)
	}
	out, err = ReclaimFleetAddresses(ctx, pool, after)
	if err != nil || out.Released != 1 || out.Cancelled != 1 || out.RevokedDevices != 1 {
		t.Fatalf("second run: %+v %v", out, err)
	}
	for _, c := range []fleetCustomer{idle, gone} {
		if _, err := ipam.DeviceFleetAddress(ctx, pool, c.device, ipam.IPv4); !errors.Is(err, ipam.ErrNoDeviceAddress) {
			t.Fatalf("still holds an address: %v", err)
		}
	}
	var quarantined bool
	if err := pool.QueryRow(ctx, `SELECT quarantine_until > now() + interval '23 hours' FROM device_addresses WHERE device_id = $1`,
		idle.device).Scan(&quarantined); err != nil || !quarantined {
		t.Fatalf("quarantine: %v %v", quarantined, err)
	}
	// back is installed again; idle is not, until it asks.
	if run := reconcile(t, pool, fleetAll); run.Created != 1 || fleetRows(t, pool, back.device)[node] == nil {
		t.Fatalf("reinstall: %+v", run)
	}
}

// TestKeySharing: handshakes on two nodes in two windows in a row count as
// shared; one window does not; a gap restarts the streak.
func TestKeySharing(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	n1, n2 := readyFleetNode(t, pool), readyFleetNode(t, pool)
	shared, single, switcher := newFleetCustomer(t, pool, false, true), newFleetCustomer(t, pool, false, true), newFleetCustomer(t, pool, false, true)
	reconcile(t, pool, fleetAll)
	now := time.Now()
	for _, c := range []fleetCustomer{shared, switcher} {
		rows := fleetRows(t, pool, c.device)
		handshake(t, pool, rows[n1], now.Add(-time.Minute))
		handshake(t, pool, rows[n2], now.Add(-30*time.Second))
	}
	handshake(t, pool, fleetRows(t, pool, single.device)[n1], now)
	run, err := DetectKeySharing(ctx, pool)
	if err != nil || run.Seen != 2 || run.Confirmed != 0 || run.Shared != 0 {
		t.Fatalf("first window: %+v %v", run, err)
	}
	// A run within the same window changes nothing.
	if run, err := DetectKeySharing(ctx, pool); err != nil || run.Confirmed != 0 || run.Shared != 0 {
		t.Fatalf("same window: %+v %v", run, err)
	}
	// One window later: shared is seen again, switcher only on one node.
	if _, err := pool.Exec(ctx, `UPDATE vpn_key_share_suspects SET last_seen_at = last_seen_at - make_interval(secs => $1),
		first_seen_at = first_seen_at - make_interval(secs => $1)`, (KeyShareWindow + 10*time.Second).Seconds()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_sessions SET started_at = now() - interval '10 minutes', last_handshake_at = now() - interval '10 minutes'
		WHERE device_id = $1 AND node_id = $2`, switcher.device, n1); err != nil {
		t.Fatal(err)
	}
	run, err = DetectKeySharing(ctx, pool)
	if err != nil || run.Seen != 1 || run.Confirmed != 1 || run.Shared != 1 {
		t.Fatalf("second window: %+v %v", run, err)
	}
	var streak int
	var user uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT streak, user_id FROM vpn_key_share_suspects WHERE device_id = $1`, shared.device).
		Scan(&streak, &user); err != nil || streak != 2 || user != shared.user {
		t.Fatalf("streak %d user %v %v", streak, user, err)
	}
	// A long gap restarts the streak.
	if _, err := pool.Exec(ctx, `UPDATE vpn_key_share_suspects SET last_seen_at = now() - interval '1 hour',
		first_seen_at = now() - interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if run, err := DetectKeySharing(ctx, pool); err != nil || run.Shared != 0 || run.Confirmed != 0 {
		t.Fatalf("after a gap: %+v %v", run, err)
	}
	if err := pool.QueryRow(ctx, `SELECT streak FROM vpn_key_share_suspects WHERE device_id = $1`, shared.device).Scan(&streak); err != nil || streak != 1 {
		t.Fatalf("restarted streak %d %v", streak, err)
	}
	// Old rows are pruned.
	if _, err := pool.Exec(ctx, `UPDATE vpn_key_share_suspects SET last_seen_at = now() - interval '25 hours',
		first_seen_at = now() - interval '26 hours'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_sessions SET started_at = now() - interval '1 hour', last_handshake_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectKeySharing(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_key_share_suspects`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("not pruned: %d %v", left, err)
	}
}

// TestFleetMetricsPreinitialised: every fleet series exists at zero before
// the first run, so absent() alerts and rate() see them.
func TestFleetMetricsPreinitialised(t *testing.T) {
	m := newFleetMetrics()
	reg := prometheus.NewRegistry()
	reg.MustRegister(m.collectors()...)
	n, err := testutil.GatherAndCount(reg)
	if err != nil {
		t.Fatal(err)
	}
	// addresses 2x2, capacity 2, installations 3, nodes 4, gap 1, backlog
	// 3, duration 1, changes 3, renewal due 1, late 1, shared 1, detections
	// 1, reclaims 4, mailbox live 1.
	if n != 30 {
		t.Fatalf("%d series", n)
	}
	for _, name := range []string{"routevpn_vpn_fleet_renewal_late", "routevpn_vpn_fleet_coverage_gap", "routevpn_vpn_fleet_key_shared_devices"} {
		if c, err := testutil.GatherAndCount(reg, name); err != nil || c != 1 {
			t.Fatalf("%s: %d %v", name, c, err)
		}
	}
}

// TestFleetRepeatedRemoveOK (Agent fact 2): an Agent that applied a
// REMOVE_ONLY and later sees the same remove again in a delta reports
// REMOVE ok twice for one (peer, generation). The second is a stale no-op:
// no event, no failure, no second revocation, nothing counted but
// Dropped[stale]. A fleet activation is reported as a fleet ready time.
func TestFleetRepeatedRemoveOK(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	c := newFleetCustomer(t, pool, false, true)
	reconcile(t, pool, fleetAll)
	p := fleetRows(t, pool, c.device)[node]
	out := apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	if out.Activated != 1 || len(out.ReadyFleetSeconds) != 1 || len(out.ReadySeconds) != 0 {
		t.Fatalf("activate: %+v", out)
	}
	reconcile(t, pool, fleetOff) // fleet_disabled, generation 2
	out = apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""))
	if out.Revoked != 1 || applyState(t, pool, p.ID).Status != PeerRevoked {
		t.Fatalf("remove: %+v", out)
	}
	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peer_events WHERE peer_id = $1`, p.ID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out = apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""))
		if out.Revoked+out.Activated+out.Failed+out.Applied != 0 || out.Dropped[DropStale] != 1 || len(out.Dropped) != 1 ||
			len(out.RevokeSeconds) != 0 {
			t.Fatalf("repeated remove ok: %+v", out)
		}
	}
	var after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_peer_events WHERE peer_id = $1`, p.ID).Scan(&after); err != nil || after != before {
		t.Fatalf("events %d -> %d %v", before, after, err)
	}
	if st := applyState(t, pool, p.ID); st.Status != PeerRevoked || st.Applied != 2 || st.ApplyError != nil {
		t.Fatalf("state: %+v", st)
	}
}

// TestIdleSweepUsesTheSessionIndex: with many active fleet installations
// and few session peers, the idle sweep reads the session-only index of
// migration 00059 rather than walking every active row.
func TestIdleSweepUsesTheSessionIndex(t *testing.T) {
	pool, dsn := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := readyFleetNode(t, pool)
	bulkFleetDevices(t, pool, 2000, 2)
	reconcile(t, pool, fleetAll)
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'active', applied_generation = generation, activated_at = now()
		WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	analyzeFleet(t, dsn)
	inTx(t, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `EXPLAIN `+idleSweepSQL, 3600.0, idleSweepBatch, StreamFreshness.Seconds())
		if err != nil {
			return err
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		plan := strings.Join(lines, "\n")
		if !strings.Contains(plan, "vpn_peers_session_active_last_used_idx") {
			t.Errorf("the idle sweep does not use the session index:\n%s", plan)
		}
		return nil
	})
}

// TestFleetThroughput: 2,000 devices on 3 fleet nodes (6,000
// installations). Records the time of the creating run, a run with
// nothing to do, a renewal of every installation, the health read and the
// removal of everything (mode off). The bounds are loose (a shared CI
// database); the timings are logged.
func TestFleetThroughput(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	for range 3 {
		readyFleetNode(t, pool)
	}
	const devices = 2000
	if n := bulkFleetDevices(t, pool, devices, 2); n != devices {
		t.Fatalf("made %d", n)
	}
	timed := func(name string, f func()) time.Duration {
		t.Helper()
		start := time.Now()
		f()
		d := time.Since(start)
		t.Logf("%s: %v", name, d)
		if d > 60*time.Second {
			t.Errorf("%s took %v", name, d)
		}
		return d
	}
	timed("create 6000", func() {
		if run := reconcile(t, pool, fleetAll); run.Created != 3*devices {
			t.Fatalf("created %+v", run)
		}
	})
	timed("no-op run", func() {
		if run := reconcile(t, pool, fleetAll); run.Created != 0 || run.Revoked != 0 {
			t.Fatalf("no-op %+v", run)
		}
	})
	if _, err := pool.Exec(ctx, `UPDATE subscriptions SET ends_at = ends_at + interval '30 days'`); err != nil {
		t.Fatal(err)
	}
	timed("renew 6000", func() {
		if n, err := RenewFleet(ctx, pool, fleetAll); err != nil || n != 3*devices {
			t.Fatalf("renewed %d %v", n, err)
		}
	})
	timed("health", func() {
		h, err := ReadFleetHealth(ctx, pool, fleetAll)
		if err != nil || h.Missing != 0 || h.CoverageGap != 3*devices || h.Installations[PeerProvisioning] != 3*devices {
			t.Fatalf("health %+v %v", h, err)
		}
	})
	timed("revoke 6000", func() {
		if run := reconcile(t, pool, fleetOff); run.Revoked != 3*devices {
			t.Fatalf("revoked %+v", run)
		}
	})
}
