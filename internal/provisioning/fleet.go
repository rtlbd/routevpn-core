package provisioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// The fleet reconciler (ADR-0048 Phase 3, step 3D).
//
// Desired state: every fleet-eligible device has one live fleet
// installation (scope 'fleet', provisioning or active) on the "default"
// engine of every fleet-eligible node (FleetNodeStates) that serves its
// subscription's tier and lies in its allowed regions, with the device's
// fleet address and not_after = the subscription's exact ends_at
// (decision 37). A device is fleet-eligible when:
//
//   - VPN_FLEET_MODE is all, or staff and the account holds a permission
//     (a staff account, as the dashboard defines it); off installs nothing
//     (decision 32);
//   - the device is active and has an active key; the account is active;
//     the subscription is active, not past ends_at, and its current term
//     has not reached its data limit (bandwidth_exceeded);
//   - the device holds a live IPv4 fleet address that is not being
//     reclaimed. Addresses are allocated only by a connect on the fleet path
//     (decision 30 as amended by decision 51: a profile request no longer
//     allocates one, so an app that only polls profiles holds no address):
//     the reconciler never allocates one, so a device that never connected
//     through the fleet holds no address and gets no installation, and a
//     device whose address was reclaimed after 30 days without a handshake
//     gets none until it connects again.
//
// The reconciler converges towards that state from three places, all
// idempotent:
//
//   - the periodic task vpn_fleet_reconcile (every minute) walks the nodes:
//     it removes installations that are no longer wanted and creates
//     missing ones, at most FleetBatch removals and FleetPendingLimit
//     provisioning installations per node, and nothing at all on a node
//     whose first snapshot the Agent has not stored yet (plan section 3);
//   - the job vpn.fleet_reconcile_device (one device or every device of a
//     user; priority 30) after a renewal (Extend, Fulfil), a connect, and
//     FleetRevokeFollowUp after every revocation fan-out (handleRevokePeers):
//     it renews, removes and creates for those devices at once;
//   - the periodic task vpn_fleet_renewal_sweep (every 15 minutes) renews
//     whatever the jobs missed.
//
// A renewal bumps the installation's generation, sets not_after, writes a
// priority-0 upsert change row and a 'renewed' peer event; the Agent must
// not recreate the engine peer for it (Agent requirement A2).
//
// Removal reasons: an installation that is no longer wanted because of an
// entitlement (device revoked, key rotated, account suspended or deleted,
// subscription suspended or ended, data limit) is revoked with that
// reason, at priority 1, exactly as the revocation outbox does: the outbox
// stays the primary path and the reconciler only catches installations
// the outbox could not see (created concurrently with the change). Mode
// off, or a staff-mode account that is no longer staff: fleet_disabled. A
// node that left the fleet (disabled, draining, capability lost after the
// hysteresis, engine changed, no longer in sync), or no longer serves the
// device's tier or regions: node_drained. A reclaimed address: idle. All
// of these but the entitlement reasons are priority 0 (decision 26).
//
// Locks (no deadlock with Decommission, Connect, LeaveSync or each
// other):
//
//   - creating on a node: the node's sync row FOR KEY SHARE
//     (LockNodeSyncShared), the node's creation lock (lockFleetCreation, a
//     transaction-level advisory lock that serialises the pending-limit
//     check and the inserts of the creators of one node, decision 43),
//     then the candidates' entitlement rows (device, account, subscription
//     and key) FOR SHARE SKIP LOCKED (a device a connect, a key rotation or
//     a suspension holds is skipped until the next run), then the new rows
//     (INSERT ... ON CONFLICT DO NOTHING). Nothing waits for a row lock.
//   - the device job's creation: the accounts, then the active
//     subscriptions, then the devices, then the keys FOR SHARE, each in ID
//     order and waiting (Connect's order: account, subscription, device),
//     then each node's sync row and creation lock in node ID order, then
//     the new rows.
//
// Holding the entitlement rows FOR SHARE until commit closes the race of
// security review B1 for suspensions, revocations and key rotations: such
// a change (an UPDATE of the row) waits for a creator that already read
// the device as eligible, so its revocation job, queued in the change's
// transaction, runs after the creator committed and sees the new rows; a
// creator that locks after the change rereads the row and skips the
// device. The data limit (usage_terms) is not locked; the revocation's
// follow-up device job (FleetRevokeFollowUp) covers it and anything else.
// Every creator's transaction is bounded (boundFleetTx), so the follow-up
// always runs after any creator that could have read the old state.
//   - Connect: the device FOR UPDATE, its fleet address, then the node's
//     sync row and the new row (vpn.Service.Connect).
//   - Decommission: the node's sync row FOR UPDATE first (it waits for
//     every creator holding KEY SHARE, and later creators find no sync
//     row), then the node's peers, then the node row.
//   - renewals and removals lock existing peer rows in ID order and take
//     no sync-row lock; they read vpn_node_sync without locking it, as
//     every other change-row writer does.

// Fleet modes (VPN_FLEET_MODE; equal to the config package's FleetMode*
// values, a test keeps them equal).
const (
	FleetModeOff   = "off"
	FleetModeStaff = "staff"
	FleetModeAll   = "all"
)

// FleetSettings are the deployment's fleet settings the provisioning
// paths read.
type FleetSettings struct {
	// Mode is VPN_FLEET_MODE; anything but staff or all means off.
	Mode string
	// PendingLimit overrides FleetPendingLimit when positive (tests).
	PendingLimit int
}

// pendingLimit is the per-node limit of provisioning installations.
func (s FleetSettings) pendingLimit() int {
	if s.PendingLimit > 0 {
		return s.PendingLimit
	}
	return FleetPendingLimit
}

// EffectiveMode is Mode, with any unknown value treated as off.
func (s FleetSettings) EffectiveMode() string {
	switch s.Mode {
	case FleetModeStaff, FleetModeAll:
		return s.Mode
	}
	return FleetModeOff
}

// On reports whether fleet installations are made at all.
func (s FleetSettings) On() bool { return s.EffectiveMode() != FleetModeOff }

// Limits and intervals of the fleet reconciler.
const (
	// KindFleetReconcileDevice reconciles the fleet installations of one
	// device, or of every device of a user.
	KindFleetReconcileDevice = "vpn.fleet_reconcile_device"
	// FleetPendingLimit: no installation is created on a node that holds
	// this many provisioning fleet installations (the Agent has not
	// applied them yet), so a backfill of up to 65,532 rows reaches a node
	// as about 16 deltas of MaxDeltaRevisions and never delays its
	// enforcement removes or its first snapshot for long (plan section 3).
	FleetPendingLimit = MaxDeltaRevisions
	// FleetBatch bounds the removals per node and the renewals per
	// transaction, per run.
	FleetBatch = MaxDeltaRevisions
	// FleetReconcileInterval is how often vpn_fleet_reconcile runs.
	FleetReconcileInterval = time.Minute
	// FleetRenewalInterval is how often vpn_fleet_renewal_sweep runs.
	FleetRenewalInterval = 15 * time.Minute
	// FleetRenewalWarning: a live installation whose not_after is less
	// than this away while its subscription runs longer is late
	// (routevpn_vpn_fleet_renewal_late).
	FleetRenewalWarning = time.Hour
	// FleetCreatorStatementTimeout and FleetCreatorTxTimeout bound every
	// transaction that creates fleet installations (statement_timeout and
	// transaction_timeout, SET LOCAL): a creator that read a device as
	// eligible before a revocation committed is over before
	// FleetRevokeFollowUp (security review B1).
	FleetCreatorStatementTimeout = 5 * time.Second
	FleetCreatorTxTimeout        = 8 * time.Second
	// FleetRevokeFollowUp is the delay of the vpn.fleet_reconcile_device
	// job a revocation fan-out queues for its target: it removes any fleet
	// installation a creator committed after the fan-out read the target's
	// rows. It must exceed FleetCreatorTxTimeout.
	FleetRevokeFollowUp = 10 * time.Second
	// fleetJobPriority is the priority of vpn.fleet_reconcile_device
	// (below the revocation outbox's 50 and the provisioning jobs' 40).
	fleetJobPriority = 30
)

// Reasons of a vpn.fleet_reconcile_device job.
const (
	FleetJobRenewed = "renewed"
	// FleetJobAddress: queued by a profile request of a release before
	// decision 51 (profile requests no longer allocate); still accepted.
	FleetJobAddress = "address"
	FleetJobConnect = "connect"
	// FleetJobRevoked: the follow-up of a revocation fan-out.
	FleetJobRevoked = "revoked"
)

// FleetReconcile is the payload of a vpn.fleet_reconcile_device job.
// Exactly one target is set.
type FleetReconcile struct {
	UserID   *uuid.UUID `json:"user_id,omitempty"`
	DeviceID *uuid.UUID `json:"device_id,omitempty"`
	Reason   string     `json:"reason"`
}

func (r FleetReconcile) validate() error {
	n := 0
	for _, id := range []*uuid.UUID{r.UserID, r.DeviceID} {
		if id != nil {
			if *id == uuid.Nil {
				return fmt.Errorf("%w: nil target id", ErrInvalidRevocation)
			}
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%w: exactly one target is required", ErrInvalidRevocation)
	}
	switch r.Reason {
	case FleetJobRenewed, FleetJobAddress, FleetJobConnect, FleetJobRevoked:
		return nil
	}
	return fmt.Errorf("%w: unknown fleet reconcile reason %q", ErrInvalidRevocation, r.Reason)
}

// EnqueueFleetReconcile queues a vpn.fleet_reconcile_device job in db's
// transaction (outbox). The idempotency key carries the microsecond of the
// call: a key is unique per kind for good (a finished job keeps it), so a
// coarser key would make a second renewal in the same second find the
// first, possibly finished, job and queue nothing. It is queued whatever
// VPN_FLEET_MODE is: with the mode off the job only removes the target's
// installations.
func EnqueueFleetReconcile(ctx context.Context, db database.DBTX, r FleetReconcile) error {
	return enqueueFleetReconcile(ctx, db, r, 0)
}

// enqueueFleetReconcile is EnqueueFleetReconcile with the job delayed by
// delay from the database clock.
func enqueueFleetReconcile(ctx context.Context, db database.DBTX, r FleetReconcile, delay time.Duration) error {
	if err := r.validate(); err != nil {
		return err
	}
	var now time.Time
	if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	var runAt time.Time
	if delay > 0 {
		runAt = now.Add(delay)
	}
	target := "device:"
	if r.UserID != nil {
		target = "user:" + r.UserID.String()
	} else {
		target += r.DeviceID.String()
	}
	_, err := queue.Enqueue(ctx, db, queue.EnqueueParams{
		Kind: KindFleetReconcileDevice, Queue: Queue, Payload: r,
		Priority: fleetJobPriority, MaxAttempts: 20, Timeout: 2 * time.Minute, RunAt: runAt,
		IdempotencyKey: fmt.Sprintf("fleet:%s:%s:%d", target, r.Reason, now.UnixMicro()),
	})
	return err
}

// --- SQL ---------------------------------------------------------------------------

// fleetStaffSQL is true when d's account holds a permission (staff).
const fleetStaffSQL = `EXISTS (SELECT 1 FROM user_roles ur JOIN role_permissions rp ON rp.role_id = ur.role_id WHERE ur.user_id = d.user_id)`

// fleetLimitSQL is true when s's current term has reached its data limit
// (usage.LimitReached, set-based).
const fleetLimitSQL = `EXISTS (SELECT 1 FROM usage_terms t WHERE t.subscription_id = s.id AND s.bandwidth_limit_bytes IS NOT NULL
	AND t.term = GREATEST(0, floor(extract(epoch FROM now() - s.starts_at) / (s.duration_days * 86400.0)))::int
	AND t.bytes >= s.bandwidth_limit_bytes)`

// fleetEntitledSQL is true when fleet installation p's device may hold
// installations as far as entitlement goes (the conditions whose loss the
// revocation outbox reports): the device is active, p's key is not
// revoked, the account is active and has an active subscription whose
// current term has data left. Mode, tier, regions, node and address are
// the reconciler's matter.
const fleetEntitledSQL = `EXISTS (SELECT 1 FROM devices d JOIN users u ON u.id = d.user_id
	JOIN device_keys k ON k.id = p.device_key_id AND k.device_id = d.id
	JOIN subscriptions s ON s.user_id = d.user_id AND s.status = 'active' AND s.ends_at > now()
	WHERE d.id = p.device_id AND d.status = 'active' AND u.status = 'active' AND k.revoked_at IS NULL AND NOT ` + fleetLimitSQL + `)`

// fleetModeSQL is true when the mode in parameter $<n> includes d's account.
func fleetModeSQL(n int) string {
	m := fmt.Sprintf("$%d", n)
	return `(` + m + ` = 'all' OR (` + m + ` = 'staff' AND ` + fleetStaffSQL + `))`
}

// fleetServesSQL is true when node n serves subscription s's tier and lies
// in its allowed regions.
const fleetServesSQL = `(s.tier = ANY(n.tiers) AND (cardinality(s.allowed_regions) = 0 OR n.region_code = ANY(s.allowed_regions)))`

// fleetDevicesFrom selects the fleet-eligible devices d with their
// account u, subscription s, active key k and fleet address a; the mode
// is parameter $<mode>. Callers append "AND ..." conditions.
func fleetDevicesFrom(mode int) string {
	return ` FROM devices d
	JOIN users u ON u.id = d.user_id AND u.status = 'active'
	JOIN subscriptions s ON s.user_id = d.user_id AND s.status = 'active' AND s.ends_at > now()
	JOIN device_keys k ON k.device_id = d.id AND k.revoked_at IS NULL
	JOIN device_addresses a ON a.device_id = d.id AND a.family = 4 AND a.released_at IS NULL AND a.reclaim_requested_at IS NULL
	WHERE d.status = 'active' AND ` + fleetModeSQL(mode) + ` AND NOT ` + fleetLimitSQL
}

// fleetUnwantedSQL selects the live fleet installations p (joined to their
// node n) that are no longer wanted, with the revocation reason, in ID
// order; the mode is $1 and the caller's filter on p follows "AND".
const fleetUnwantedSQL = `
	SELECT p.id, CASE
		WHEN d.status <> 'active' THEN 'device_revoked'
		WHEN k.revoked_at IS NOT NULL THEN 'key_rotated'
		WHEN u.status = 'deleted' THEN 'account_deleted'
		WHEN u.status <> 'active' THEN 'account_suspended'
		WHEN s.id IS NULL THEN CASE WHEN EXISTS (SELECT 1 FROM subscriptions x WHERE x.user_id = p.user_id AND x.status = 'suspended')
		                            THEN 'subscription_suspended' ELSE 'subscription_ended' END
		WHEN ` + fleetLimitSQL + ` THEN 'bandwidth_exceeded'
		WHEN NOT ` + fleetMode1 + ` THEN 'fleet_disabled'
		WHEN a.device_id IS NULL OR a.reclaim_requested_at IS NOT NULL OR a.address <> p.address THEN 'idle'
		ELSE 'node_drained' END
	FROM vpn_peers p
	JOIN devices d ON d.id = p.device_id
	JOIN users u ON u.id = p.user_id
	JOIN device_keys k ON k.id = p.device_key_id
	JOIN vpn_nodes n ON n.id = p.node_id
	LEFT JOIN subscriptions s ON s.user_id = p.user_id AND s.status = 'active' AND s.ends_at > now()
	LEFT JOIN device_addresses a ON a.device_id = p.device_id AND a.family = 4 AND a.released_at IS NULL
	WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active')
	  AND NOT (d.status = 'active' AND k.revoked_at IS NULL AND u.status = 'active' AND s.id IS NOT NULL
	           AND NOT ` + fleetLimitSQL + ` AND ` + fleetMode1 + `
	           AND a.device_id IS NOT NULL AND a.reclaim_requested_at IS NULL AND a.address = p.address
	           AND ` + fleetServesSQL + `)`

// fleetMode1 is fleetModeSQL(1) (a constant, for fleetUnwantedSQL).
const fleetMode1 = `($1 = 'all' OR ($1 = 'staff' AND ` + fleetStaffSQL + `))`

// --- removal ---------------------------------------------------------------------

// revokeFleetRows moves the given provisioning or active fleet
// installations to revoking with a new generation and their reason
// (pairwise), set-based, in tx: one revoke_requested event each and, on a
// sync node, one remove change row at the reason's priority
// (RevokePriority). Rows are locked in ID order; rows that are no longer
// live are skipped. No job is queued (fleet rows live on sync nodes). It
// returns the number revoked.
func revokeFleetRows(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, reasons []string) (int64, error) {
	if len(ids) != len(reasons) {
		return 0, errors.New("provisioning: one reason per fleet installation")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	prios := make([]int16, len(reasons))
	for i, r := range reasons {
		prios[i] = RevokePriority(r)
	}
	var n int64
	err := tx.QueryRow(ctx, `
		WITH t AS (SELECT * FROM unnest($1::uuid[], $2::text[], $3::smallint[]) AS t(id, reason, priority)),
		old AS (SELECT v.id, v.status, t.reason, t.priority FROM vpn_peers v JOIN t ON t.id = v.id
		        WHERE v.scope = 'fleet' AND v.status IN ('provisioning', 'active') ORDER BY v.id FOR UPDATE OF v),
		upd AS (UPDATE vpn_peers p SET status = 'revoking', generation = p.generation + 1, revoke_requested_at = now(),
		               revoke_reason = old.reason
		        FROM old WHERE p.id = old.id AND p.status IN ('provisioning', 'active')
		        RETURNING p.id, p.node_id, p.generation, old.status AS from_status, old.reason, old.priority),
		ev AS (INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
		       SELECT id, 'revoke_requested', from_status, 'revoking', generation, reason FROM upd ORDER BY id),
		ch AS (INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, priority)
		       SELECT u.node_id, u.id, u.generation, 'remove', u.priority FROM upd u
		       WHERE EXISTS (SELECT 1 FROM vpn_node_sync y WHERE y.node_id = u.node_id) ORDER BY u.id)
		SELECT count(*) FROM upd`, ids, reasons, prios).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("provisioning: revoke fleet installations: %w", err)
	}
	return n, nil
}

// unwantedFleetRows lists the live fleet installations matching filter (a
// condition on p after "AND", its arguments from $2 on) that are no longer
// wanted under mode, with their reasons, in ID order.
func unwantedFleetRows(ctx context.Context, db database.DBTX, mode, filter string, args ...any) ([]uuid.UUID, []string, error) {
	rows, err := db.Query(ctx, fleetUnwantedSQL+` AND `+filter+` ORDER BY p.id`, append([]any{mode}, args...)...)
	if err != nil {
		return nil, nil, fmt.Errorf("provisioning: find unwanted fleet installations: %w", err)
	}
	defer rows.Close()
	var ids []uuid.UUID
	var reasons []string
	for rows.Next() {
		var id uuid.UUID
		var r string
		if err := rows.Scan(&id, &r); err != nil {
			return nil, nil, fmt.Errorf("provisioning: find unwanted fleet installations: %w", err)
		}
		ids, reasons = append(ids, id), append(reasons, r)
	}
	return ids, reasons, rows.Err()
}

// liveFleetRowsOnNode lists up to limit live fleet installations of the
// node, in ID order.
func liveFleetRowsOnNode(ctx context.Context, db database.DBTX, nodeID uuid.UUID, limit int) ([]uuid.UUID, error) {
	rows, err := db.Query(ctx, `SELECT id FROM vpn_peers WHERE node_id = $1 AND scope = 'fleet' AND status IN ('provisioning', 'active')
		ORDER BY id LIMIT $2`, nodeID, limit)
	if err != nil {
		return nil, fmt.Errorf("provisioning: read fleet installations: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("provisioning: read fleet installations: %w", err)
	}
	return ids, nil
}

func repeat(s string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = s
	}
	return out
}

// --- creation --------------------------------------------------------------------

// fleetCandidate is a device to install on a node.
type fleetCandidate struct {
	userID, deviceID, keyID, poolID uuid.UUID
	address                         netip.Prefix
	notAfter                        time.Time
}

// insertFleetRows inserts provisioning fleet installations of the given
// candidates on the node's "default" engine, in tx, with their requested
// events and upsert change rows (priority 0, generation 1). The caller
// holds the node's sync row (LockNodeSyncShared) and the devices' rows
// (FOR KEY SHARE). A candidate that already has a live installation on
// the node (a concurrent writer) is skipped (ON CONFLICT DO NOTHING). It
// returns the new installations' IDs.
func insertFleetRows(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, cands []fleetCandidate) ([]uuid.UUID, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(cands))
	users := make([]uuid.UUID, len(cands))
	devs := make([]uuid.UUID, len(cands))
	keys := make([]uuid.UUID, len(cands))
	pools := make([]uuid.UUID, len(cands))
	addrs := make([]netip.Prefix, len(cands))
	nas := make([]time.Time, len(cands))
	for i, c := range cands {
		id, err := uuid.NewV7()
		if err != nil {
			return nil, err
		}
		ids[i], users[i], devs[i], keys[i], pools[i], addrs[i], nas[i] = id, c.userID, c.deviceID, c.keyID, c.poolID, c.address, c.notAfter
	}
	rows, err := tx.Query(ctx, `
		WITH ins AS (
			INSERT INTO vpn_peers (id, user_id, device_id, device_key_id, node_id, engine_id, scope, fleet_pool_id, address, not_after)
			SELECT t.id, t.user_id, t.device_id, t.key_id, $1, $2, 'fleet', t.pool_id, t.address, t.not_after
			FROM unnest($3::uuid[], $4::uuid[], $5::uuid[], $6::uuid[], $7::uuid[], $8::inet[], $9::timestamptz[])
			     AS t(id, user_id, device_id, key_id, pool_id, address, not_after)
			ORDER BY t.id
			ON CONFLICT DO NOTHING
			RETURNING id),
		ev AS (INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation)
		       SELECT id, 'requested', NULL, 'provisioning', 1 FROM ins ORDER BY id),
		ch AS (INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, priority)
		       SELECT $1, id, 1, 'upsert', 0 FROM ins ORDER BY id)
		SELECT id FROM ins ORDER BY id`,
		nodeID, DefaultEngineID, ids, users, devs, keys, pools, addrs, nas)
	if err != nil {
		return nil, fmt.Errorf("provisioning: create fleet installations: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("provisioning: create fleet installations: %w", err)
	}
	return out, nil
}

// fleetNodeGate reads, in tx, whether the node may receive new
// installations now: it still is fleet-eligible, it has been in revision
// sync for FleetSyncHold, its Agent has stored a first snapshot
// (snapshot_revision > 0), and how many more provisioning installations it
// may take (the pending limit minus those it holds). The caller holds the
// node's sync row (LockNodeSyncShared); the gate takes the node's creation
// lock first (lockFleetCreation), so the count holds until the caller's
// inserts commit: concurrent creators of one node cannot pass the limit
// together (security review L4).
func fleetNodeGate(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, limit int) (ok bool, room int, why string, err error) {
	if err := lockFleetCreation(ctx, tx, nodeID); err != nil {
		return false, 0, "", err
	}
	states, err := FleetNodeStates(ctx, tx, nodeID)
	if err != nil {
		return false, 0, "", err
	}
	if len(states) != 1 {
		return false, 0, FleetDecommissioned, nil
	}
	if r := states[0].Ineligible(FleetOptions{}); r != "" {
		return false, 0, r, nil
	}
	if !states[0].SyncHeld {
		return false, 0, fleetGateSyncHold, nil
	}
	var snap bool
	var pending int
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT snapshot_revision > 0 FROM vpn_node_sync WHERE node_id = $1), false),
		(SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND status = 'provisioning' AND scope = 'fleet')`,
		nodeID).Scan(&snap, &pending); err != nil {
		return false, 0, "", fmt.Errorf("provisioning: read fleet node gate: %w", err)
	}
	if !snap {
		return false, 0, fleetGateSnapshot, nil
	}
	if pending >= limit {
		return false, 0, fleetGateThrottled, nil
	}
	return true, limit - pending, "", nil
}

// fleetCreationLockClass is the first key of the per-node creation lock
// (pg_advisory_xact_lock(int, int)), a key space of its own: the
// one-bigint locks of the periodic tasks and the app_info row do not meet
// it.
const fleetCreationLockClass = 480043

// lockFleetCreation takes the node's fleet creation lock for the rest of
// tx: a transaction-level advisory lock keyed by the node, held by the
// reconciler and the device job from their pending-limit count to their
// commit. It does not touch the sync row, so the sealer (FOR NO KEY
// UPDATE) is never delayed by it; creators take it after the node's sync
// row, and a creator of several nodes takes them in node ID order. Two
// nodes whose keys collide (a 32-bit hash) only share the lock.
func lockFleetCreation(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2::text))`, fleetCreationLockClass, nodeID); err != nil {
		return fmt.Errorf("provisioning: take fleet creation lock: %w", err)
	}
	return nil
}

// boundFleetTx bounds the rest of a transaction that creates fleet
// installations (SET LOCAL statement_timeout and transaction_timeout,
// FleetCreator*Timeout). PostgreSQL 17 and later start the transaction
// timer when it is set inside the transaction.
func boundFleetTx(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true), set_config('transaction_timeout', $2, true)`,
		fmt.Sprintf("%dms", FleetCreatorStatementTimeout.Milliseconds()),
		fmt.Sprintf("%dms", FleetCreatorTxTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("provisioning: bound fleet transaction: %w", err)
	}
	return nil
}

// Why a node took no new installation in a run (besides the Fleet*
// eligibility reasons).
const (
	fleetGateSnapshot  = "waiting_snapshot"
	fleetGateThrottled = "throttled"
	fleetGateNoSync    = "not_synced"
	// fleetGateSyncHold: in revision sync for less than FleetSyncHold.
	fleetGateSyncHold = "sync_hold"
)

// createOnNode creates up to the node's room in missing installations of
// fleet-eligible devices (at most limit; 0: the room), in one
// transaction, and returns how many it created and, when it created none
// because of a gate, why.
func createOnNode(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID, s FleetSettings, limit int) (int, string, error) {
	created := 0
	why := ""
	mode := s.EffectiveMode()
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		created, why = 0, ""
		if err := boundFleetTx(ctx, tx); err != nil {
			return err
		}
		ok, err := LockNodeSyncShared(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		if !ok {
			why = fleetGateNoSync
			return nil
		}
		ok, room, reason, err := fleetNodeGate(ctx, tx, nodeID, s.pendingLimit())
		if err != nil || !ok {
			why = reason
			return err
		}
		if limit > 0 && limit < room {
			room = limit
		}
		// The entitlement rows are locked FOR SHARE until commit (see the
		// lock notes above) with SKIP LOCKED: a device a connect holds, or
		// one whose account, subscription or key is being changed, is left
		// for the next run instead of being waited for while the sync row
		// is held; a row changed and committed since the statement began is
		// read again and the device dropped if it is no longer eligible.
		rows, err := tx.Query(ctx, `SELECT d.user_id, d.id, k.id, a.pool_id, a.address, s.ends_at`+fleetDevicesFrom(2)+`
			AND EXISTS (SELECT 1 FROM vpn_nodes n WHERE n.id = $1 AND `+fleetServesSQL+`)
			AND NOT EXISTS (SELECT 1 FROM vpn_peers p WHERE p.device_id = d.id AND p.node_id = $1 AND p.engine_id = $3
			                AND p.scope = 'fleet' AND p.status IN ('provisioning', 'active'))
			ORDER BY d.id LIMIT $4
			FOR SHARE OF d, u, s, k SKIP LOCKED`, nodeID, mode, DefaultEngineID, room)
		if err != nil {
			return fmt.Errorf("provisioning: find missing fleet installations: %w", err)
		}
		cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (fleetCandidate, error) {
			var c fleetCandidate
			err := r.Scan(&c.userID, &c.deviceID, &c.keyID, &c.poolID, &c.address, &c.notAfter)
			return c, err
		})
		if err != nil {
			return fmt.Errorf("provisioning: find missing fleet installations: %w", err)
		}
		ids, err := insertFleetRows(ctx, tx, nodeID, cands)
		created = len(ids)
		return err
	})
	if err != nil {
		return 0, "", err
	}
	return created, why, nil
}

// --- renewal ---------------------------------------------------------------------

// renewFleet renews up to FleetBatch live installations of fleet-eligible
// devices whose not_after differs from their subscription's ends_at, in
// one transaction: generation + 1, not_after = ends_at, a renewed event
// and, on a sync node, a priority-0 upsert change row. devices narrows it
// to the given devices (nil: all). It returns the number renewed.
func renewFleet(ctx context.Context, pool *pgxpool.Pool, mode string, devices []uuid.UUID) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			WITH e AS (SELECT d.id AS device_id, k.id AS key_id, s.ends_at`+fleetDevicesFrom(1)+`
			           AND ($3::uuid[] IS NULL OR d.id = ANY($3))),
			old AS (SELECT p.id, p.status, e.ends_at FROM vpn_peers p JOIN e ON e.device_id = p.device_id AND e.key_id = p.device_key_id
			        WHERE p.scope = 'fleet' AND p.status IN ('provisioning', 'active') AND p.not_after IS DISTINCT FROM e.ends_at
			        ORDER BY p.id LIMIT $2 FOR UPDATE OF p),
			upd AS (UPDATE vpn_peers p SET generation = p.generation + 1, not_after = old.ends_at
			        FROM old WHERE p.id = old.id AND p.status IN ('provisioning', 'active')
			        RETURNING p.id, p.node_id, p.generation, p.status, p.not_after),
			ev AS (INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
			       SELECT id, 'renewed', status, status, generation,
			              'not_after ' || to_char(not_after AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"')
			       FROM upd ORDER BY id),
			ch AS (INSERT INTO vpn_node_changes (node_id, peer_id, generation, kind, priority)
			       SELECT u.node_id, u.id, u.generation, 'upsert', 0 FROM upd u
			       WHERE EXISTS (SELECT 1 FROM vpn_node_sync y WHERE y.node_id = u.node_id) ORDER BY u.id)
			SELECT count(*) FROM upd`, mode, FleetBatch, devices).Scan(&n)
	})
	if err != nil {
		return 0, fmt.Errorf("provisioning: renew fleet installations: %w", err)
	}
	return n, nil
}

// --- the periodic run ------------------------------------------------------------

// FleetRun is what one vpn_fleet_reconcile run did.
type FleetRun struct {
	Created, Revoked int64
	// RevokeBacklog counts unwanted installations left for later runs
	// (more than FleetBatch on a node).
	RevokeBacklog int64
	// Gated counts the eligible nodes that took no new installation, by
	// why (waiting_snapshot, throttled, not_synced or an eligibility
	// reason found in the transaction).
	Gated map[string]int
	// Eligible counts the fleet-eligible nodes.
	Eligible int
}

// ReconcileFleet runs the fleet reconciler once over every node (not
// decommissioned), in node ID order, one short transaction per step: on a
// node that is not fleet-eligible, or with the mode off, up to FleetBatch
// live installations are revoked (node_drained; fleet_disabled); on an
// eligible node the installations no longer wanted are revoked (up to
// FleetBatch) and missing ones created (up to the node's room).
func ReconcileFleet(ctx context.Context, pool *pgxpool.Pool, s FleetSettings, log *slog.Logger) (FleetRun, error) {
	run := FleetRun{Gated: map[string]int{}}
	mode := s.EffectiveMode()
	states, err := FleetNodeStates(ctx, pool)
	if err != nil {
		return run, err
	}
	var errs []error
	for _, st := range states {
		if err := ctx.Err(); err != nil {
			return run, err
		}
		reason := st.Ineligible(FleetOptions{})
		switch {
		case mode == FleetModeOff || reason != "":
			revokeAs := RevokeFleetDisabled
			if mode != FleetModeOff {
				revokeAs = RevokeNodeDrained
			}
			n, more, err := revokeAllOnNode(ctx, pool, st.NodeID, revokeAs)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if n > 0 && reason == FleetNotSynced {
				// LeaveSync revokes a node's installations when it leaves
				// revision sync, and creators need the sync row: a live one
				// here breaks that invariant.
				log.WarnContext(ctx, "live fleet installations on a node without a sync row revoked",
					slog.String("node_id", st.NodeID.String()), slog.Int64("installations", n))
			}
			run.Revoked += n
			run.RevokeBacklog += more
		default:
			run.Eligible++
			ids, reasons, err := unwantedFleetRows(ctx, pool, mode, `p.node_id = $2`, st.NodeID)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if len(ids) > FleetBatch {
				run.RevokeBacklog += int64(len(ids) - FleetBatch)
				ids, reasons = ids[:FleetBatch], reasons[:FleetBatch]
			}
			if len(ids) > 0 {
				var n int64
				if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
					n, err = revokeFleetRows(ctx, tx, ids, reasons)
					return err
				}); err != nil {
					errs = append(errs, err)
					continue
				}
				run.Revoked += n
			}
			created, why, err := createOnNode(ctx, pool, st.NodeID, s, 0)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			run.Created += int64(created)
			if why != "" {
				run.Gated[why]++
			}
		}
	}
	return run, errors.Join(errs...)
}

// revokeAllOnNode revokes up to FleetBatch live installations of the node
// with reason, and reports how many it revoked and how many are left.
func revokeAllOnNode(ctx context.Context, pool *pgxpool.Pool, nodeID uuid.UUID, reason string) (int64, int64, error) {
	ids, err := liveFleetRowsOnNode(ctx, pool, nodeID, FleetBatch+1)
	if err != nil || len(ids) == 0 {
		return 0, 0, err
	}
	var more int64
	if len(ids) > FleetBatch {
		ids, more = ids[:FleetBatch], 1
	}
	var n int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
		n, err = revokeFleetRows(ctx, tx, ids, repeat(reason, len(ids)))
		return err
	})
	return n, more, err
}

// RenewFleet renews every live installation whose not_after differs from
// its subscription's ends_at (vpn_fleet_renewal_sweep), in batches of
// FleetBatch, and returns the number renewed.
func RenewFleet(ctx context.Context, pool *pgxpool.Pool, s FleetSettings) (int64, error) {
	var total int64
	for {
		n, err := renewFleet(ctx, pool, s.EffectiveMode(), nil)
		total += n
		if err != nil || n < FleetBatch {
			return total, err
		}
	}
}

// --- the device job ----------------------------------------------------------------

// FleetDeviceRun is what a vpn.fleet_reconcile_device job did.
type FleetDeviceRun struct {
	Renewed, Revoked, Created int64
}

// ReconcileFleetDevices reconciles the fleet installations of the given
// devices (a vpn.fleet_reconcile_device job): renewals first, then
// removals of installations no longer wanted (entitlement, mode, tier
// and regions; with the mode off every live installation, fleet_disabled),
// then the missing installations on every eligible node whose gate is
// open, node by node in ID order. A node over its pending limit is left to
// the periodic run.
func ReconcileFleetDevices(ctx context.Context, pool *pgxpool.Pool, s FleetSettings, devices []uuid.UUID) (FleetDeviceRun, error) {
	var out FleetDeviceRun
	if len(devices) == 0 {
		return out, nil
	}
	mode := s.EffectiveMode()
	if mode != FleetModeOff {
		n, err := renewFleet(ctx, pool, mode, devices)
		if err != nil {
			return out, err
		}
		out.Renewed = n
	}
	var ids []uuid.UUID
	var reasons []string
	if mode == FleetModeOff {
		rows, err := pool.Query(ctx, `SELECT id FROM vpn_peers WHERE device_id = ANY($1) AND scope = 'fleet'
			AND status IN ('provisioning', 'active') ORDER BY id`, devices)
		if err != nil {
			return out, fmt.Errorf("provisioning: read fleet installations: %w", err)
		}
		if ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
			return out, fmt.Errorf("provisioning: read fleet installations: %w", err)
		}
		reasons = repeat(RevokeFleetDisabled, len(ids))
	} else {
		var err error
		if ids, reasons, err = unwantedFleetRows(ctx, pool, mode, `p.device_id = ANY($2)`, devices); err != nil {
			return out, err
		}
	}
	if len(ids) > 0 {
		if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) (err error) {
			out.Revoked, err = revokeFleetRows(ctx, tx, ids, reasons)
			return err
		}); err != nil {
			return out, err
		}
	}
	if mode == FleetModeOff {
		return out, nil
	}
	nodes, err := FleetEligibleNodes(ctx, pool, FleetOptions{})
	if err != nil {
		return out, err
	}
	if len(nodes) == 0 {
		return out, nil
	}
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		out.Created = 0
		if err := boundFleetTx(ctx, tx); err != nil {
			return err
		}
		// The entitlement rows first (waiting: the transaction holds
		// nothing yet), in Connect's order, then each node's sync row and
		// creation lock in node ID order.
		locked, err := lockFleetEntitlement(ctx, tx, devices)
		if err != nil {
			return err
		}
		for _, n := range nodes {
			ok, err := LockNodeSyncShared(ctx, tx, n.NodeID)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			ok, room, _, err := fleetNodeGate(ctx, tx, n.NodeID, s.pendingLimit())
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			rows, err := tx.Query(ctx, `SELECT d.user_id, d.id, k.id, a.pool_id, a.address, s.ends_at`+fleetDevicesFrom(2)+`
				AND d.id = ANY($4)
				AND EXISTS (SELECT 1 FROM vpn_nodes n WHERE n.id = $1 AND `+fleetServesSQL+`)
				AND NOT EXISTS (SELECT 1 FROM vpn_peers p WHERE p.device_id = d.id AND p.node_id = $1 AND p.engine_id = $3
				                AND p.scope = 'fleet' AND p.status IN ('provisioning', 'active'))
				ORDER BY d.id LIMIT $5`, n.NodeID, mode, DefaultEngineID, locked, room)
			if err != nil {
				return fmt.Errorf("provisioning: find missing fleet installations: %w", err)
			}
			cands, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (fleetCandidate, error) {
				var c fleetCandidate
				err := r.Scan(&c.userID, &c.deviceID, &c.keyID, &c.poolID, &c.address, &c.notAfter)
				return c, err
			})
			if err != nil {
				return fmt.Errorf("provisioning: find missing fleet installations: %w", err)
			}
			created, err := insertFleetRows(ctx, tx, n.NodeID, cands)
			if err != nil {
				return err
			}
			out.Created += int64(len(created))
		}
		return nil
	})
	return out, err
}

// lockFleetEntitlement locks, in tx and waiting, the entitlement rows of
// the given devices FOR SHARE: their accounts, the accounts' active
// subscriptions, the devices and their active keys, each in ID order
// (Connect's order: account, subscription, device). It returns the
// devices it locked.
func lockFleetEntitlement(ctx context.Context, tx pgx.Tx, devices []uuid.UUID) ([]uuid.UUID, error) {
	for _, q := range []string{
		`SELECT u.id FROM users u WHERE u.id IN (SELECT user_id FROM devices WHERE id = ANY($1)) ORDER BY u.id FOR SHARE`,
		`SELECT s.id FROM subscriptions s WHERE s.status = 'active' AND s.user_id IN (SELECT user_id FROM devices WHERE id = ANY($1))
			ORDER BY s.id FOR SHARE`,
	} {
		if _, err := tx.Exec(ctx, q, devices); err != nil {
			return nil, fmt.Errorf("provisioning: lock fleet entitlement: %w", err)
		}
	}
	rows, err := tx.Query(ctx, `SELECT id FROM devices WHERE id = ANY($1) ORDER BY id FOR SHARE`, devices)
	if err != nil {
		return nil, fmt.Errorf("provisioning: lock devices: %w", err)
	}
	locked, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("provisioning: lock devices: %w", err)
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM device_keys WHERE device_id = ANY($1) AND revoked_at IS NULL ORDER BY id FOR SHARE`,
		locked); err != nil {
		return nil, fmt.Errorf("provisioning: lock device keys: %w", err)
	}
	return locked, nil
}

// fleetJobDevices resolves a job's target to device IDs (a user's devices,
// active or not, in ID order).
func fleetJobDevices(ctx context.Context, db database.DBTX, r FleetReconcile) ([]uuid.UUID, error) {
	if r.DeviceID != nil {
		return []uuid.UUID{*r.DeviceID}, nil
	}
	rows, err := db.Query(ctx, `SELECT id FROM devices WHERE user_id = $1 ORDER BY id`, *r.UserID)
	if err != nil {
		return nil, fmt.Errorf("provisioning: read devices: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// --- connect ------------------------------------------------------------------------

// FleetIncludes reports whether the mode includes the account: all, or
// staff and the account holds a permission.
func FleetIncludes(ctx context.Context, db database.DBTX, s FleetSettings, userID uuid.UUID) (bool, error) {
	switch s.EffectiveMode() {
	case FleetModeAll:
		return true, nil
	case FleetModeStaff:
		var ok bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_roles ur JOIN role_permissions rp ON rp.role_id = ur.role_id
			WHERE ur.user_id = $1)`, userID).Scan(&ok); err != nil {
			return false, fmt.Errorf("provisioning: read staff roles: %w", err)
		}
		return ok, nil
	}
	return false, nil
}

// FleetConnectNode is a fleet node a client may use now.
type FleetConnectNode struct {
	NodeID     uuid.UUID
	RegionCode string
}

// FleetUsableNodes returns the fleet-eligible nodes (in ID order) a
// client on the given tier and allowed regions may use now, optionally in
// one region: admin state enabled (not maintenance), healthy, in revision
// sync for FleetSyncHold, and holding a first snapshot. Health gates this
// list only, never the installations.
func FleetUsableNodes(ctx context.Context, db database.DBTX, tier string, allowed []string, region string) ([]FleetConnectNode, error) {
	all, err := FleetEligibleNodes(ctx, db, FleetOptions{})
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(all))
	for i, s := range all {
		ids[i] = s.NodeID
	}
	if allowed == nil {
		allowed = []string{}
	}
	rows, err := db.Query(ctx, `SELECT n.id, n.region_code FROM vpn_nodes n
		JOIN vpn_node_status st ON st.node_id = n.id
		JOIN vpn_node_sync y ON y.node_id = n.id
		WHERE n.id = ANY($1) AND n.admin_state = 'enabled' AND st.health = 'healthy' AND y.snapshot_revision > 0
		  AND y.created_at <= now() - make_interval(secs => $5)
		  AND $2 = ANY(n.tiers) AND (cardinality($3::text[]) = 0 OR n.region_code = ANY($3)) AND ($4 = '' OR n.region_code = $4)
		ORDER BY n.id`, ids, tier, allowed, region, FleetSyncHold.Seconds())
	if err != nil {
		return nil, fmt.Errorf("provisioning: read usable fleet nodes: %w", err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (FleetConnectNode, error) {
		var n FleetConnectNode
		err := r.Scan(&n.NodeID, &n.RegionCode)
		return n, err
	})
}

// RecentFleetPeerOn returns the device's most recently used live
// installation with the given key among the given nodes, active ones
// first (ErrPeerNotFound if it has none); forUpdate locks it.
func RecentFleetPeerOn(ctx context.Context, db database.DBTX, deviceID, keyID uuid.UUID, nodes []uuid.UUID, forUpdate bool) (*Peer, error) {
	q := `SELECT ` + peerColumns + peerFrom + `
		WHERE p.device_id = $1 AND p.device_key_id = $2 AND p.node_id = ANY($3) AND p.scope = 'fleet'
		  AND p.status IN ('provisioning', 'active')
		ORDER BY (p.status = 'active') DESC, ` + recentFleetOrder + ` LIMIT 1`
	if forUpdate {
		q += ` FOR UPDATE OF p`
	}
	return scanPeer(db.QueryRow(ctx, q, deviceID, keyID, nodes))
}

// NewFleetPeer describes one fleet installation a connect creates.
type NewFleetPeer struct {
	UserID, DeviceID, DeviceKeyID, NodeID uuid.UUID
	// PoolID and Address are the device's IPv4 fleet address.
	PoolID   uuid.UUID
	Address  netip.Prefix
	NotAfter time.Time
}

// CreateFleetPeer creates one provisioning fleet installation on the
// node's "default" engine, in tx, if the node still syncs by revision (it
// locks the sync row, LockNodeSyncShared), has done so for FleetSyncHold
// and has a first snapshot; it returns ErrPeerNotFound when it may not,
// and the existing installation when one was created concurrently. The
// caller holds the account FOR SHARE, the subscription and the device row
// FOR UPDATE and has checked the device's eligibility; no job is queued.
// It bounds the rest of tx (boundFleetTx). A connect creates one row the
// user waits for and is rate limited: it does not take the node's
// creation lock and is not held back by the pending limit, but its rows
// count against it.
func CreateFleetPeer(ctx context.Context, tx pgx.Tx, n NewFleetPeer) (*Peer, error) {
	if err := boundFleetTx(ctx, tx); err != nil {
		return nil, err
	}
	ok, err := LockNodeSyncShared(ctx, tx, n.NodeID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrPeerNotFound
	}
	var snap bool
	if err := tx.QueryRow(ctx, `SELECT snapshot_revision > 0 AND created_at <= now() - make_interval(secs => $2)
		FROM vpn_node_sync WHERE node_id = $1`, n.NodeID, FleetSyncHold.Seconds()).Scan(&snap); err != nil {
		return nil, fmt.Errorf("provisioning: read node sync row: %w", err)
	}
	if !snap {
		return nil, ErrPeerNotFound
	}
	if _, err := insertFleetRows(ctx, tx, n.NodeID, []fleetCandidate{{userID: n.UserID, deviceID: n.DeviceID, keyID: n.DeviceKeyID,
		poolID: n.PoolID, address: n.Address, notAfter: n.NotAfter}}); err != nil {
		return nil, err
	}
	return LiveFleetPeer(ctx, tx, n.DeviceID, n.NodeID, DefaultEngineID, false)
}
