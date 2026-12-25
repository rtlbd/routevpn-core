package provisioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/sessions"
)

// Executor sends a command to a node and waits for the result (*Mailbox;
// tests substitute their own).
type Executor interface {
	Execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error)
}

// Provisioner runs the provisioning jobs in the worker.
type Provisioner struct {
	// IdleTTL is the idle peer sweep's threshold (DefaultIdleTTL unless
	// set before Tasks is called).
	IdleTTL time.Duration
	// Fleet are the fleet settings (VPN_FLEET_MODE; mode off unless set
	// before Register and Tasks are used).
	Fleet       FleetSettings
	fleet       *fleetMetrics
	pool        *pgxpool.Pool
	exec        Executor
	log         *slog.Logger
	transitions *prometheus.CounterVec
	commands    *prometheus.CounterVec
	ready       *prometheus.HistogramVec
	// Revision sync (ADR-0048), as of the last node_sync_seal run.
	syncNodes   prometheus.Gauge
	syncPending prometheus.Gauge
	syncLag     prometheus.Gauge
	syncRevoke  prometheus.Gauge
	syncRevokeP prometheus.Gauge
	mailRevokeP prometheus.Gauge
	syncSkipped *prometheus.CounterVec
}

// Values of the path label of routevpn_vpn_peer_ready_seconds: the job
// that activated the peer.
const (
	readyProvision = "provision"
	readyReconcile = "reconcile"
)

// activateSQL makes a provisioning peer of the given generation active and
// returns, on the database clock, the seconds from its creation to now.
const activateSQL = `UPDATE vpn_peers SET status = 'active', activated_at = now(), applied_generation = $2, last_error = NULL
	WHERE id = $1 AND status = 'provisioning' AND generation = $2
	RETURNING extract(epoch FROM activated_at - created_at)::float8`

// NewProvisioner returns a Provisioner; reg may be nil.
func NewProvisioner(pool *pgxpool.Pool, exec Executor, log *slog.Logger, reg prometheus.Registerer) (*Provisioner, error) {
	p := &Provisioner{IdleTTL: DefaultIdleTTL, pool: pool, exec: exec, log: log, fleet: newFleetMetrics(),
		transitions: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "peer_transitions_total",
			Help: "VPN peer status changes made by provisioning jobs, by new status."}, []string{"status"}),
		commands: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "agent_commands_total",
			Help: "Agent commands by kind and outcome (ok, rejected, failed, offline, timeout, expired, error)."}, []string{"kind", "outcome"}),
		ready: prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "peer_ready_seconds",
			Help: "Seconds from a VPN peer's creation to its activation (database clock), observed once per peer when it becomes active, " +
				"by the job that activated it (path: provision, reconcile).",
			Buckets: sessions.ConnectLatencyBuckets()}, []string{"path"}),
		syncNodes: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "node_sync_nodes",
			Help: "Nodes that sync by revision (ADR-0048), as of the last node_sync_seal run."}),
		syncPending: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "node_sync_oldest_pending_seconds",
			Help: "Age of the oldest unsealed change of any sync node (database clock), as of the last node_sync_seal run; 0 when none."}),
		syncLag: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "node_sync_lag_seconds",
			Help: "Largest age, over the sync nodes with an open Agent stream, of the oldest sealed change the node has not " +
				"durably stored, as of the last node_sync_seal run; 0 when none."}),
		syncRevoke: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "node_sync_revoke_unconfirmed_seconds",
			Help: "Age of the oldest revoking peer of a sync node with an open Agent stream whose remove the node has durably stored " +
				"but whose engine result has not arrived (from the later of the revocation request and the sealing), as of the last " +
				"node_sync_seal run; 0 when none."}),
		syncRevokeP: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "node_sync_revoke_pending_seconds",
			Help: "Age of the oldest revoking peer of any sync node, connected or not, from its revocation request (read from vpn_peers " +
				"only: neither the node's cursor nor the change log matters), as of the last node_sync_seal run; 0 when none. While it " +
				"is above zero the revoked key may still be configured on the node."}),
		mailRevokeP: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "mailbox_revoke_pending_seconds",
			Help: "Age of the oldest revoking peer of any node without a sync row (the mailbox path), connected or not, from its " +
				"revocation request (read from vpn_peers only), as of the last node_sync_seal run; 0 when none. While it is above " +
				"zero the revoked key may still be configured on the node."}),
		syncSkipped: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "node_sync_jobs_total",
			Help: "Provisioning jobs for peers of sync nodes, which use the change log instead of the mailbox, by kind and outcome " +
				"(present: the change row existed; written: the job wrote the missing row; fleet_refused: a fleet installation's " +
				"job on a node without a sync row, ended without a mailbox command)."}, []string{"kind", "outcome"}),
	}
	if reg != nil {
		for _, c := range append([]prometheus.Collector{p.transitions, p.commands, p.ready, p.syncNodes, p.syncPending, p.syncLag,
			p.syncRevoke, p.syncRevokeP, p.mailRevokeP, p.syncSkipped}, p.fleet.collectors()...) {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

func (p *Provisioner) handlers() map[string]queue.HandlerFunc {
	return map[string]queue.HandlerFunc{
		KindProvisionPeer: p.handleProvision,
		KindRevokePeer:    p.handleRevoke,
		KindRevokePeers:   p.handleRevokePeers,
		KindReconcileNode: p.handleReconcile,
		// Fleet installations (ADR-0048 Phase 3D).
		KindFleetReconcileDevice: p.handleFleetReconcile,
	}
}

// Register adds the handlers for the provisioning queue.
func (p *Provisioner) Register(reg *queue.Registry) error {
	for kind, h := range p.handlers() {
		if err := reg.Register(kind, h); err != nil {
			return err
		}
	}
	return nil
}

// Handle runs one job of a provisioning kind (tests and tools; the worker
// uses Register).
func (p *Provisioner) Handle(ctx context.Context, job *queue.Job) error {
	h, ok := p.handlers()[job.Kind]
	if !ok {
		return fmt.Errorf("provisioning: no handler for %q", job.Kind)
	}
	return h(ctx, job)
}

// The Agent capability for several engines, and the engine of Agents
// without it. They equal nodes.CapabilityEngines and nodes.DefaultEngineID
// (nodes imports this package; a test keeps them equal).
const (
	CapabilityEngines = "engines.v1"
	DefaultEngineID   = "default"
)

func protoPeer(peer *Peer) *agentv1.Peer {
	// An Agent with one engine knows only "default" and may not know the
	// field at all; it is sent for every other engine.
	engine := ""
	if peer.EngineID != DefaultEngineID {
		engine = peer.EngineID
	}
	return &agentv1.Peer{PeerId: peer.ID.String(), PublicKey: peer.PublicKey, EngineId: engine,
		AllowedIps: peer.AllowedIPs(), Generation: uint64(peer.Generation)} //nolint:gosec // generation >= 1 (CHECK)
}

// execute runs a command and classifies the outcome. A nil error means the
// Agent answered (res may be non-OK).
func (p *Provisioner) execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	res, err := p.exec.Execute(ctx, nodeID, kind, msg)
	switch {
	case errors.Is(err, ErrNodeOffline):
		p.commands.WithLabelValues(kind, "offline").Inc()
		// The Agent reconnects on its own; check again in a while.
		return nil, queue.RetryAfter(err, 30*time.Second)
	case errors.Is(err, ErrCommandTimeout):
		p.commands.WithLabelValues(kind, "timeout").Inc()
		return nil, err
	case errors.Is(err, ErrCommandExpired):
		// The gateway expired it unsent: the node joined revision sync
		// meanwhile. The retry takes the job fallback (or the mailbox
		// again), at once.
		p.commands.WithLabelValues(kind, "expired").Inc()
		return nil, queue.RetryAfter(err, 0)
	case err != nil:
		p.commands.WithLabelValues(kind, "error").Inc()
		return nil, err
	}
	switch res.GetStatus() {
	case agentv1.CommandStatus_COMMAND_STATUS_OK:
		p.commands.WithLabelValues(kind, "ok").Inc()
	case agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT:
		p.commands.WithLabelValues(kind, "rejected").Inc()
	default:
		p.commands.WithLabelValues(kind, "failed").Inc()
	}
	return res, nil
}

func commandError(res *agentv1.CommandResult) error {
	return fmt.Errorf("agent: %s: %s", res.GetStatus(), res.GetMessage())
}

func (p *Provisioner) noteError(ctx context.Context, peerID uuid.UUID, gen int64, status PeerStatus, cause error) {
	msg := truncateUTF8(cause.Error(), maxDetail)
	_ = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE vpn_peers SET last_error = $3 WHERE id = $1 AND generation = $2`, peerID, gen, msg)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return recordEvent(ctx, tx, peerID, "command_failed", &status, status, gen, msg)
	})
}

// handleProvision sends EnsurePeer and activates the peer on success.
func (p *Provisioner) handleProvision(ctx context.Context, job *queue.Job) error {
	var pl peerJob
	if err := job.DecodePayload(&pl); err != nil {
		return err
	}
	peer, err := GetPeer(ctx, p.pool, pl.PeerID, false)
	if errors.Is(err, ErrPeerNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if peer.Status != PeerProvisioning || peer.Generation != pl.Generation {
		return nil // superseded (revoked, moved, or a newer generation)
	}
	// A node that syncs by revision gets the peer from the change log
	// (decision 28); the peer becomes active from the engine's result.
	if synced, err := p.syncFallback(ctx, peer, KindProvisionPeer, ChangeUpsert, PriorityNormal); err != nil || synced {
		return err
	}
	if peer.Scope == ScopeFleet {
		return p.refuseFleetMailbox(ctx, peer, KindProvisionPeer)
	}
	res, err := p.execute(ctx, peer.NodeID, CommandEnsurePeer, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_EnsurePeer{EnsurePeer: &agentv1.EnsurePeer{Peer: protoPeer(peer)}},
	})
	if errors.Is(err, ErrCommandExpired) {
		return err // not a failure of the peer: retried at once
	}
	if err != nil {
		p.noteError(ctx, peer.ID, peer.Generation, peer.Status, err)
		return p.failIfExhausted(ctx, job, peer, err)
	}
	switch res.GetStatus() {
	case agentv1.CommandStatus_COMMAND_STATUS_OK:
	case agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT:
		cause := commandError(res)
		if err := p.markFailed(ctx, peer, cause.Error()); err != nil {
			return err
		}
		return queue.Permanent(cause)
	default:
		cause := commandError(res)
		p.noteError(ctx, peer.ID, peer.Generation, peer.Status, cause)
		return p.failIfExhausted(ctx, job, peer, cause)
	}
	applied := int64(res.GetEnsurePeer().GetAppliedGeneration()) //nolint:gosec // compared below
	if applied < peer.Generation {
		cause := fmt.Errorf("agent applied generation %d, want %d", applied, peer.Generation)
		p.noteError(ctx, peer.ID, peer.Generation, peer.Status, cause)
		return p.failIfExhausted(ctx, job, peer, cause)
	}
	var activated bool
	var readySecs float64
	if err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		activated = false
		err := tx.QueryRow(ctx, activateSQL, peer.ID, peer.Generation).Scan(&readySecs)
		if errors.Is(err, pgx.ErrNoRows) {
			// Revoked while EnsurePeer was in flight. The revoke job removes
			// the peer; a reconciliation also removes it should this
			// EnsurePeer reach the Agent after the RevokePeer.
			return EnqueueReconcileNodeDebounced(ctx, tx, peer.NodeID, ReconcileNodeSuperseded, ReconcileDebounce)
		}
		if err != nil {
			return err
		}
		activated = true
		p.transitions.WithLabelValues(string(PeerActive)).Inc()
		from := PeerProvisioning
		return recordEvent(ctx, tx, peer.ID, "activated", &from, PeerActive, peer.Generation, "")
	}); err != nil {
		return err
	}
	if activated {
		// Observed after the commit, so a rolled-back activation is not counted.
		p.ready.WithLabelValues(readyProvision).Observe(readySecs)
	}
	return nil
}

// failIfExhausted marks the peer failed on the job's last attempt (the
// address stays quarantined; reconciliation removes any partial state).
func (p *Provisioner) failIfExhausted(ctx context.Context, job *queue.Job, peer *Peer, cause error) error {
	if job.Attempt < job.MaxAttempts {
		return cause
	}
	if err := p.markFailed(ctx, peer, cause.Error()); err != nil {
		return err
	}
	return queue.Permanent(cause)
}

func (p *Provisioner) markFailed(ctx context.Context, peer *Peer, reason string) error {
	reason = truncateUTF8(reason, maxDetail)
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE vpn_peers SET status = 'failed', last_error = $3
			WHERE id = $1 AND status = 'provisioning' AND generation = $2`, peer.ID, peer.Generation, reason)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		p.transitions.WithLabelValues(string(PeerFailed)).Inc()
		p.log.WarnContext(ctx, "peer provisioning failed", slog.String("peer_id", peer.ID.String()),
			slog.String("node_id", peer.NodeID.String()), slog.String("error", reason))
		from := PeerProvisioning
		return recordEvent(ctx, tx, peer.ID, "failed", &from, PeerFailed, peer.Generation, reason)
	})
}

// handleRevoke sends RevokePeer and marks the peer revoked on success.
func (p *Provisioner) handleRevoke(ctx context.Context, job *queue.Job) error {
	var pl peerJob
	if err := job.DecodePayload(&pl); err != nil {
		return err
	}
	peer, err := GetPeer(ctx, p.pool, pl.PeerID, false)
	if errors.Is(err, ErrPeerNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if peer.Status != PeerRevoking || peer.Generation != pl.Generation {
		return nil
	}
	// A node that syncs by revision gets the removal from the change log
	// (decision 28); the peer becomes revoked from the engine's result.
	reason := ""
	if peer.RevokeReason != nil {
		reason = *peer.RevokeReason
	}
	if synced, err := p.syncFallback(ctx, peer, KindRevokePeer, ChangeRemove, RevokePriority(reason)); err != nil || synced {
		return err
	}
	if peer.Scope == ScopeFleet {
		return p.refuseFleetMailbox(ctx, peer, KindRevokePeer)
	}
	res, err := p.execute(ctx, peer.NodeID, CommandRevokePeer, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_RevokePeer{RevokePeer: &agentv1.RevokePeer{
			PeerId: peer.ID.String(), Generation: uint64(peer.Generation)}}, //nolint:gosec // generation >= 1
	})
	if errors.Is(err, ErrCommandExpired) {
		return err // not a failure of the peer: retried at once
	}
	if err != nil {
		p.noteError(ctx, peer.ID, peer.Generation, peer.Status, err)
		return err
	}
	if res.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK {
		cause := commandError(res)
		p.noteError(ctx, peer.ID, peer.Generation, peer.Status, cause)
		if res.GetStatus() == agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT {
			// The peer stays revoking; reconciliation removes it.
			return queue.Permanent(cause)
		}
		return cause
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		return p.markRevoked(ctx, tx, peer.ID, peer.Generation, "")
	})
}

func (p *Provisioner) markRevoked(ctx context.Context, tx pgx.Tx, peerID uuid.UUID, gen int64, detail string) error {
	ok, _, err := confirmRevoked(ctx, tx, peerID, gen, uuid.Nil, detail)
	if err != nil || !ok {
		return err
	}
	p.transitions.WithLabelValues(string(PeerRevoked)).Inc()
	return nil
}

// syncFallback runs the job fallback (sync.go) for the job's peer and
// generation and counts it; synced reports that the node syncs by revision
// and the job is done.
func (p *Provisioner) syncFallback(ctx context.Context, peer *Peer, kind, change string, priority int16) (bool, error) {
	synced, wrote, err := syncFallback(ctx, p.pool, peer.NodeID, peer.ID, peer.Generation, change, priority)
	if err != nil || !synced {
		return false, err
	}
	outcome := "present"
	if wrote {
		outcome = "written"
		p.log.InfoContext(ctx, "change row written by the job fallback", slog.String("peer_id", peer.ID.String()),
			slog.String("node_id", peer.NodeID.String()), slog.Int64("generation", peer.Generation), slog.String("kind", change))
	}
	p.syncSkipped.WithLabelValues(kind, outcome).Inc()
	return true, nil
}

// refuseFleetMailbox ends a per-peer job of a fleet installation whose node
// does not sync by revision, without a mailbox command (ADR-0048 Phase 3,
// plan section 3 item 1). Fleet rows get no per-peer jobs (RequestRevoke)
// and live only on sync nodes, so this is a job queued by an older release
// or a node that has left revision sync; LeaveSync revoked that node's
// fleet rows, and its mailbox reconciliation removes and confirms them
// (handleReconcile). The job is done: retrying cannot help.
func (p *Provisioner) refuseFleetMailbox(ctx context.Context, peer *Peer, kind string) error {
	p.syncSkipped.WithLabelValues(kind, "fleet_refused").Inc()
	p.log.WarnContext(ctx, "no mailbox command for a fleet installation of a node that does not sync by revision",
		slog.String("peer_id", peer.ID.String()), slog.String("node_id", peer.NodeID.String()),
		slog.Int64("generation", peer.Generation), slog.String("kind", kind))
	return nil
}

// handleRevokePeers fans a user-, device- or key-level revocation out to
// that target's live peers. Targets without peers (everything queued
// before Phase 5) are done at once.
//
// Session peers: those created before the request (created_at <=
// RequestedAt): a session peer created later was placed by a connect that
// saw the new state under Connect's locks.
//
// Fleet installations (security review B1): every live one of the target
// whose device is not entitled now (fleetEntitledSQL: device, key, account,
// subscription and data limit as they are when the job runs), whatever its
// creation time, revoked with the job's reason in one statement. A fleet
// creator (the reconciler, a device job, a connect) that read the device
// as eligible before the change committed may commit its row after this
// read; the creators hold the entitlement rows FOR SHARE, so a suspension,
// a device revocation or a key rotation waits for them, and every creator
// transaction is bounded (boundFleetTx). In the same transaction a
// vpn.fleet_reconcile_device job is queued for the target to run
// FleetRevokeFollowUp later: it removes whatever such a creator left
// (the data limit, which no row lock covers, included).
func (p *Provisioner) handleRevokePeers(ctx context.Context, job *queue.Job) error {
	var r RevokePeers
	if err := job.DecodePayload(&r); err != nil {
		return err
	}
	if err := r.validate(); err != nil {
		return queue.Permanent(err)
	}
	col, target := "", uuid.Nil
	switch {
	case r.UserID != nil:
		col, target = "user_id", *r.UserID
	case r.DeviceID != nil:
		col, target = "device_id", *r.DeviceID
	default:
		col, target = "device_key_id", *r.DeviceKeyID
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM vpn_peers WHERE `+col+` = $1 AND scope = 'session'
			AND status IN ('provisioning', 'active') AND created_at <= $2 ORDER BY id FOR UPDATE`, target, r.RequestedAt)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := RequestRevoke(ctx, tx, id, r.Reason); err != nil {
				return err
			}
		}
		rows, err = tx.Query(ctx, `SELECT p.id FROM vpn_peers p WHERE p.`+col+` = $1 AND p.scope = 'fleet'
			AND p.status IN ('provisioning', 'active') AND NOT `+fleetEntitledSQL+` ORDER BY p.id`, target)
		if err != nil {
			return fmt.Errorf("provisioning: find unentitled fleet installations: %w", err)
		}
		fleet, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return fmt.Errorf("provisioning: find unentitled fleet installations: %w", err)
		}
		n, err := revokeFleetRows(ctx, tx, fleet, repeat(r.Reason, len(fleet)))
		if err != nil {
			return err
		}
		p.fleet.changes.WithLabelValues("revoked").Add(float64(n))
		follow := FleetReconcile{Reason: FleetJobRevoked}
		switch {
		case r.UserID != nil:
			follow.UserID = r.UserID
		case r.DeviceID != nil:
			follow.DeviceID = r.DeviceID
		default:
			var dev uuid.UUID
			err := tx.QueryRow(ctx, `SELECT device_id FROM device_keys WHERE id = $1`, *r.DeviceKeyID).Scan(&dev)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // no such key: nothing can be installed with it
			}
			if err != nil {
				return fmt.Errorf("provisioning: read device key: %w", err)
			}
			follow.DeviceID = &dev
		}
		return enqueueFleetReconcile(ctx, tx, follow, FleetRevokeFollowUp)
	})
}

// handleReconcile sends the node's full desired peer set and applies the
// result: provisioning peers the Agent applied become active, revoking
// peers of the snapshot become revoked.
func (p *Provisioner) handleReconcile(ctx context.Context, job *queue.Job) error {
	var r ReconcileNode
	if err := job.DecodePayload(&r); err != nil {
		return err
	}
	// A node that syncs by revision is not reconciled by the mailbox: its
	// anti-entropy is the desired-set digest (ADR-0048 item 3). An
	// operator's reconciliation and a re-enrolment ask for a full snapshot;
	// the other reasons (periodic, agent_connected, engine_restarted,
	// peer_drift, node_recovered, snapshot_superseded) need nothing.
	if synced, err := NodeSyncs(ctx, p.pool, r.NodeID); err != nil || synced {
		if err != nil {
			return err
		}
		if r.Reason == ReconcileNodeAdmin || r.Reason == ReconcileNodeReEnrolled {
			if _, err := RequestFullSync(ctx, p.pool, r.NodeID, SyncReasonAdmin); err != nil {
				return err
			}
			p.log.InfoContext(ctx, "full snapshot requested for a sync node", slog.String("node_id", r.NodeID.String()),
				slog.String("reason", r.Reason))
		}
		return nil
	}
	// An Agent without engines.v1 (one that was downgraded, for example)
	// has one engine and ignores engine_id: it would put every peer on that
	// engine, with other engines' addresses. Peers of other engines are left
	// out for it, so it removes them; their devices are placed again on
	// their next connect.
	var multiEngine bool
	if err := p.pool.QueryRow(ctx, `SELECT COALESCE((SELECT $2 = ANY(capabilities) FROM vpn_node_status WHERE node_id = $1), false)`,
		r.NodeID, CapabilityEngines).Scan(&multiEngine); err != nil {
		return err
	}
	// Session peers only. Fleet installations (ADR-0048 Phase 3) are never
	// sent by the mailbox: on a node that left revision sync LeaveSync made
	// them revoking, and they are left out of the desired set (the Agent
	// removes them) and confirmed together after the result
	// (confirmFleetRemoved). A live one here breaks the invariant that
	// fleet rows live on sync nodes: it is left out too, and logged.
	rows, err := p.pool.Query(ctx, `SELECT `+peerColumns+peerFrom+`
		WHERE p.node_id = $1 AND p.scope = 'session' AND p.status IN ('provisioning', 'active', 'revoking') ORDER BY p.id`, r.NodeID)
	if err != nil {
		return err
	}
	var desired []*agentv1.Peer
	var snap []*Peer // every peer of the snapshot, in ID order
	for rows.Next() {
		peer, err := scanPeer(rows)
		if err != nil {
			rows.Close()
			return err
		}
		snap = append(snap, peer)
		if peer.Status != PeerRevoking && (multiEngine || peer.EngineID == DefaultEngineID) {
			desired = append(desired, protoPeer(peer))
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	fleetIDs, fleetGens, fleetLive, err := nodeFleetRows(ctx, p.pool, r.NodeID)
	if err != nil {
		return err
	}
	if fleetLive > 0 {
		p.fleet.mailboxLive.Add(float64(fleetLive))
		p.log.WarnContext(ctx, "live fleet installations on a node that does not sync by revision; left out of the reconciliation",
			slog.String("node_id", r.NodeID.String()), slog.Int("installations", fleetLive))
	}
	// The customer peers alone: the superseded check below compares them
	// with vpn_peers, which has no row for a probe peer.
	peerCount := len(desired)
	// The permanent probe peers (ADR-0039) belong on the node too: left
	// out, the Agent would remove them and the next probe would reset the
	// inbound's sessions to add them again.
	probes, err := desiredProbePeers(ctx, p.pool, r.NodeID)
	if err != nil {
		return err
	}
	for _, pp := range probes {
		if multiEngine || pp.EngineID == DefaultEngineID {
			desired = append(desired, pp.Proto())
		}
	}
	snapshot, err := uuid.NewV7()
	if err != nil {
		return err
	}
	res, err := p.execute(ctx, r.NodeID, CommandReconcile, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_Reconcile{Reconcile: &agentv1.Reconcile{Desired: desired, SnapshotId: snapshot.String()}},
	})
	if errors.Is(err, ErrMessageTooLarge) {
		return queue.Permanent(err)
	}
	if errors.Is(err, ErrNodeOffline) {
		// Nothing to repair now: the Agent's next stream queues a
		// reconciliation (agent_connected).
		p.log.InfoContext(ctx, "node offline; reconciliation skipped", slog.String("node_id", r.NodeID.String()), slog.String("reason", r.Reason))
		return nil
	}
	if err != nil {
		return err
	}
	if res.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK {
		cause := commandError(res)
		if res.GetStatus() == agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT {
			return queue.Permanent(cause)
		}
		return cause
	}
	rec := res.GetReconcile()
	applied := map[string]uint64{}
	for _, a := range rec.GetApplied() {
		applied[a.GetPeerId()] = a.GetGeneration()
	}
	for _, pp := range probes {
		if gen, ok := applied[pp.ID.String()]; ok && gen >= ProbePeerGeneration && pp.InstalledAt == nil {
			if err := MarkProbePeerInstalled(ctx, p.pool, pp.ID); err != nil {
				return err
			}
		}
	}
	var ready []float64 // seconds to activation of the peers made active
	if err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		ready = ready[:0]
		if len(fleetIDs) > 0 {
			// The session peers and the fleet installations are updated
			// in two passes; lock them all first, in one ID order.
			if err := lockPeerIDs(ctx, tx, snap, fleetIDs); err != nil {
				return err
			}
		}
		// One pass in ID order, so peer rows are locked in the same order
		// as by every other multi-peer transaction (no deadlocks).
		for _, peer := range snap {
			switch peer.Status {
			case PeerProvisioning:
				gen, ok := applied[peer.ID.String()]
				if !ok || int64(gen) < peer.Generation { //nolint:gosec // compare only
					continue
				}
				var secs float64
				err := tx.QueryRow(ctx, activateSQL, peer.ID, peer.Generation).Scan(&secs)
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				ready = append(ready, secs)
				p.transitions.WithLabelValues(string(PeerActive)).Inc()
				from := PeerProvisioning
				if err := recordEvent(ctx, tx, peer.ID, "reconciled", &from, PeerActive, peer.Generation, "snapshot "+snapshot.String()); err != nil {
					return err
				}
			case PeerRevoking:
				// Absent from the desired set, so the Agent removed it (or
				// it was already gone).
				if err := p.markRevoked(ctx, tx, peer.ID, peer.Generation, "reconciled, snapshot "+snapshot.String()); err != nil {
					return err
				}
			case PeerActive, PeerRevoked, PeerFailed:
				// Active peers need no change; the snapshot holds no final ones.
			}
		}
		n, err := confirmFleetRemoved(ctx, tx, fleetIDs, fleetGens, "reconciled, snapshot "+snapshot.String())
		if err != nil {
			return err
		}
		p.transitions.WithLabelValues(string(PeerRevoked)).Add(float64(n))
		if err := p.followUpIfSuperseded(ctx, tx, r.NodeID, desired[:peerCount]); err != nil {
			return err
		}
		p.log.InfoContext(ctx, "node reconciled", slog.String("node_id", r.NodeID.String()), slog.String("reason", r.Reason),
			slog.Int("desired", len(desired)), slog.Uint64("created", uint64(rec.GetCreated())),
			slog.Uint64("updated", uint64(rec.GetUpdated())), slog.Uint64("removed", uint64(rec.GetRemoved())))
		return nil
	}); err != nil {
		return err
	}
	// Observed after the commit, so a rolled-back activation is not counted.
	for _, secs := range ready {
		p.ready.WithLabelValues(readyReconcile).Observe(secs)
	}
	return nil
}

// lockPeerIDs locks the snapshot's peers and the given fleet
// installations together, in ID order.
func lockPeerIDs(ctx context.Context, tx pgx.Tx, snap []*Peer, more []uuid.UUID) error {
	ids := make([]uuid.UUID, 0, len(snap)+len(more))
	for _, p := range snap {
		ids = append(ids, p.ID)
	}
	ids = append(ids, more...)
	rows, err := tx.Query(ctx, `SELECT id FROM vpn_peers WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return fmt.Errorf("provisioning: lock peers: %w", err)
	}
	_, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	return err
}

// nodeFleetRows reads the node's revoking fleet installations (IDs and
// generations, for confirmFleetRemoved) and counts its live ones, which a
// mailbox node should not have.
func nodeFleetRows(ctx context.Context, db *pgxpool.Pool, nodeID uuid.UUID) (ids []uuid.UUID, gens []int64, live int, err error) {
	rows, err := db.Query(ctx, `SELECT id, generation, status FROM vpn_peers
		WHERE node_id = $1 AND scope = 'fleet' AND status IN ('provisioning', 'active', 'revoking') ORDER BY id`, nodeID)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("provisioning: read fleet installations: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var gen int64
		var st PeerStatus
		if err := rows.Scan(&id, &gen, &st); err != nil {
			return nil, nil, 0, fmt.Errorf("provisioning: read fleet installations: %w", err)
		}
		if st != PeerRevoking {
			live++
			continue
		}
		ids, gens = append(ids, id), append(gens, gen)
	}
	return ids, gens, live, rows.Err()
}

// confirmFleetRemoved marks the given revoking fleet installations revoked
// (at the given generations, pairwise), ends their open sessions and
// records their revoked events, set-based, in tx; it is confirmRevoked for
// a whole node (up to 65,000 rows after LeaveSync). Rows whose status or
// generation moved on are left alone. It returns the number confirmed.
func confirmFleetRemoved(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, gens []int64, detail string) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `
		UPDATE vpn_peers p SET status = 'revoked', revoked_at = now(), applied_generation = p.generation, last_error = NULL
		FROM (SELECT v.id FROM vpn_peers v JOIN unnest($1::uuid[], $2::bigint[]) AS t(id, gen) ON t.id = v.id AND t.gen = v.generation
		      WHERE v.scope = 'fleet' AND v.status = 'revoking' ORDER BY v.id FOR UPDATE OF v) old
		WHERE p.id = old.id AND p.status = 'revoking'
		RETURNING p.id, p.generation`, ids, gens)
	if err != nil {
		return 0, fmt.Errorf("provisioning: confirm fleet removals: %w", err)
	}
	var done []uuid.UUID
	var doneGen []int64
	for rows.Next() {
		var id uuid.UUID
		var gen int64
		if err := rows.Scan(&id, &gen); err != nil {
			rows.Close()
			return 0, fmt.Errorf("provisioning: confirm fleet removals: %w", err)
		}
		done, doneGen = append(done, id), append(doneGen, gen)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("provisioning: confirm fleet removals: %w", err)
	}
	if len(done) == 0 {
		return 0, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE vpn_sessions SET ended_at = GREATEST(now(), last_handshake_at), end_reason = 'peer_revoked'
		WHERE id IN (SELECT id FROM vpn_sessions WHERE peer_id = ANY($1) AND ended_at IS NULL ORDER BY peer_id FOR UPDATE)`, done); err != nil {
		return 0, fmt.Errorf("provisioning: end fleet sessions: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO vpn_peer_events (peer_id, event, from_status, to_status, generation, detail)
		SELECT id, 'revoked', 'revoking', 'revoked', g, $3 FROM unnest($1::uuid[], $2::bigint[]) AS t(id, g) ORDER BY id`,
		done, doneGen, truncateUTF8(detail, maxDetail)); err != nil {
		return 0, fmt.Errorf("provisioning: record fleet removals: %w", err)
	}
	return len(done), nil
}

// ReconcileDebounce bounds event-driven reconciliations (stream events,
// stream opens, superseded snapshots) to one per node, reason and window.
const ReconcileDebounce = 10 * time.Second

// followUpIfSuperseded queues another reconciliation when the node's
// desired set changed after the snapshot was taken: a peer revoked
// meanwhile could have been re-added by the snapshot (if the Agent lacked
// its tombstone), and a peer created meanwhile could have been removed.
// desired holds the node's vpn_peers only, never its probe peers: those
// have no vpn_peers row and would always count as changed, so every
// reconciliation would queue another one, without end.
func (p *Provisioner) followUpIfSuperseded(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, desired []*agentv1.Peer) error {
	ids := make([]uuid.UUID, 0, len(desired))
	gens := make([]int64, 0, len(desired))
	for _, d := range desired {
		id, err := uuid.Parse(d.GetPeerId())
		if err != nil {
			return err
		}
		ids = append(ids, id)
		gens = append(gens, int64(d.GetGeneration())) //nolint:gosec // generation >= 1 (CHECK)
	}
	var changed bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
		         SELECT 1 FROM unnest($2::uuid[], $3::bigint[]) AS d(id, gen)
		         LEFT JOIN vpn_peers v ON v.id = d.id
		         WHERE v.id IS NULL OR v.status NOT IN ('provisioning', 'active') OR v.generation <> d.gen)
		    OR EXISTS (
		         SELECT 1 FROM vpn_peers v
		         WHERE v.node_id = $1 AND v.scope = 'session' AND v.status IN ('provisioning', 'active') AND v.id <> ALL($2::uuid[]))`,
		nodeID, ids, gens).Scan(&changed); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	return EnqueueReconcileNodeDebounced(ctx, tx, nodeID, ReconcileNodeSuperseded, ReconcileDebounce)
}

// ReconcileInterval is how often every connected node is reconciled.
const ReconcileInterval = 15 * time.Minute

// ScheduleReconciles queues a periodic reconciliation for every node with
// an open stream and the peer capability (once per interval per node).
// Nodes that sync by revision are left out: the desired-set digest
// replaces the periodic reconciliation for them.
func ScheduleReconciles(ctx context.Context, db *pgxpool.Pool, now time.Time) (int, error) {
	rows, err := db.Query(ctx, `SELECT s.node_id FROM vpn_node_status s
		WHERE s.stream_seen_at > now() - make_interval(secs => $1) AND 'peers.v1' = ANY(s.capabilities)
		  AND NOT EXISTS (SELECT 1 FROM vpn_node_sync y WHERE y.node_id = s.node_id)`, StreamFreshness.Seconds())
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	bucket := now.UTC().Truncate(ReconcileInterval)
	for _, id := range ids {
		if err := EnqueueReconcileNode(ctx, db, ReconcileNode{NodeID: id, Reason: ReconcileNodePeriodic, RequestedAt: bucket}); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// Tasks are the periodic provisioning tasks for the worker, the fleet
// reconciler's included (they run whatever the mode: with the mode off the
// reconciler removes installations).
func (p *Provisioner) Tasks() []periodic.Task {
	return append([]periodic.Task{
		{Name: "vpn_reconcile_schedule", Interval: time.Minute, Run: func(ctx context.Context) error {
			_, err := ScheduleReconciles(ctx, p.pool, time.Now())
			return err
		}},
		{Name: "agent_command_prune", Interval: time.Hour, Run: func(ctx context.Context) error {
			_, err := PruneCommands(ctx, p.pool, 24*time.Hour)
			return err
		}},
		{Name: "node_sync_seal", Interval: SealInterval, Run: p.sealSyncNodes},
		{Name: "vpn_idle_peer_sweep", Interval: 5 * time.Minute, Run: func(ctx context.Context) error {
			n, err := SweepIdlePeers(ctx, p.pool, p.IdleTTL)
			if n > 0 {
				p.log.Info("idle peers revoked", slog.Int("peers", n), slog.Duration("idle_ttl", p.IdleTTL))
			}
			return err
		}},
	}, p.fleetTasks()...)
}

// SealInterval is how often the worker seals the sync nodes' pending
// changes (node_sync_seal).
const SealInterval = 30 * time.Second

// sealSyncNodes seals the pending changes older than SealAfter of every
// sync node, connected or not, and updates the sync gauges.
func (p *Provisioner) sealSyncNodes(ctx context.Context) error {
	n, err := SealDue(ctx, p.pool, SealAfter)
	if n > 0 {
		p.log.DebugContext(ctx, "sealed pending node changes", slog.Int("nodes", n))
	}
	h, herr := ReadSyncHealth(ctx, p.pool)
	if herr == nil {
		p.syncNodes.Set(float64(h.Nodes))
		p.syncPending.Set(h.OldestPendingSeconds)
		p.syncLag.Set(h.LagSeconds)
		p.syncRevoke.Set(h.RevokeUnconfirmedSeconds)
		p.syncRevokeP.Set(h.RevokePendingSeconds)
		p.mailRevokeP.Set(h.MailboxRevokePendingSeconds)
	}
	return errors.Join(err, herr)
}
