package engines

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// KindSyncEngine converges one engine with the Core: it adopts or
// generates the server key, then pushes the settings (ADR-0035).
const KindSyncEngine = "vpn.sync_engine"

// Timing.
const (
	// SyncDebounce groups sync requests for one engine.
	SyncDebounce = 10 * time.Second
	// ScanInterval is how often out-of-sync engines are looked for.
	ScanInterval = 30 * time.Second
	// retryBase and retryMax bound the per-engine backoff of the scan.
	retryBase = 30 * time.Second
	retryMax  = 15 * time.Minute
	// maxErrorLength mirrors the vpn_managed_engines CHECK.
	maxErrorLength = 500
)

// SyncRequest is the payload of a vpn.sync_engine job. It never carries
// key material.
type SyncRequest struct {
	NodeID      uuid.UUID `json:"node_id"`
	EngineID    string    `json:"engine_id"`
	RequestedAt time.Time `json:"requested_at"`
}

// EnqueueSync queues a sync of one engine at the end of the current
// debounce window, in db's transaction. Requests in one window share a job.
func EnqueueSync(ctx context.Context, db database.DBTX, nodeID uuid.UUID, engineID string) error {
	var now time.Time
	if err := db.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	at := now.UTC().Truncate(SyncDebounce).Add(SyncDebounce)
	_, err := queue.Enqueue(ctx, db, queue.EnqueueParams{
		Kind:           KindSyncEngine,
		Queue:          provisioning.Queue,
		Payload:        SyncRequest{NodeID: nodeID, EngineID: engineID, RequestedAt: at},
		Priority:       15,
		MaxAttempts:    3,
		Timeout:        2 * time.Minute,
		RunAt:          at,
		IdempotencyKey: fmt.Sprintf("%s:%s:%d", nodeID, engineID, at.UnixMicro()),
	})
	return err
}

// Syncer runs the sync jobs and the periodic scan in the worker.
type Syncer struct {
	pool     *pgxpool.Pool
	exec     provisioning.Executor
	keys     *Keys
	log      *slog.Logger
	engines  *prometheus.GaugeVec
	outcomes *prometheus.CounterVec
}

// NewSyncer returns a Syncer; reg may be nil.
func NewSyncer(pool *pgxpool.Pool, exec provisioning.Executor, keys *Keys, log *slog.Logger, reg prometheus.Registerer) (*Syncer, error) {
	s := &Syncer{pool: pool, exec: exec, keys: keys, log: log,
		engines: prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "engines",
			Help: "Reported VPN engines by management state (ADR-0035), as of the last scan."}, []string{"state"}),
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "vpn", Name: "engine_syncs_total",
			Help: "Engine sync steps by action (adopt, generate, ensure) and outcome (ok, failed)."}, []string{"action", "outcome"}),
	}
	if reg != nil {
		for _, c := range []prometheus.Collector{s.engines, s.outcomes} {
			if err := reg.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return s, nil
}

// Register adds the job handler.
func (s *Syncer) Register(reg *queue.Registry) error {
	return reg.Register(KindSyncEngine, queue.HandlerFunc(s.handle))
}

// Tasks are the periodic tasks.
func (s *Syncer) Tasks() []periodic.Task {
	return []periodic.Task{{Name: "vpn_engine_sync_scan", Interval: ScanInterval, Run: func(ctx context.Context) error {
		_, err := s.Scan(ctx, time.Now())
		return err
	}}}
}

// due reports whether an engine's backoff has passed.
func due(e *EngineStatus, now time.Time) bool {
	if e.LastAttemptAt == nil || e.SyncAttempts == 0 {
		return true
	}
	wait := retryBase
	for i := 1; i < e.SyncAttempts && wait < retryMax; i++ {
		wait *= 2
	}
	return now.Sub(*e.LastAttemptAt) >= min(wait, retryMax)
}

// Scan updates the state gauge and queues a sync for every connected,
// managed engine that is not in sync and whose backoff has passed. It
// returns the number queued.
func (s *Syncer) Scan(ctx context.Context, now time.Time) (int, error) {
	set, err := LoadSettings(ctx, s.pool)
	if err != nil {
		return 0, err
	}
	all, err := ListStatus(ctx, s.pool, set)
	if err != nil {
		return 0, err
	}
	counts := map[State]int{}
	queued := 0
	for _, e := range all {
		counts[e.State]++
		switch e.State {
		case StateAdopting, StatePending, StateFailed:
		default:
			continue
		}
		if !e.Connected || !due(e, now) {
			continue
		}
		if err := EnqueueSync(ctx, s.pool, e.NodeID, e.EngineID); err != nil {
			return queued, err
		}
		queued++
	}
	for _, st := range AllStates {
		s.engines.WithLabelValues(string(st)).Set(float64(counts[st]))
	}
	return queued, nil
}

// handle converges one engine. Failures are recorded on the engine and the
// scan retries with backoff, so the job itself only retries on database
// errors.
func (s *Syncer) handle(ctx context.Context, job *queue.Job) error {
	var r SyncRequest
	if err := job.DecodePayload(&r); err != nil {
		return err
	}
	if r.NodeID == uuid.Nil || !nodes.ValidEngineID(r.EngineID) {
		return queue.Permanent(errors.New("engines: invalid sync request"))
	}
	return s.Sync(ctx, r.NodeID, r.EngineID)
}

// Sync converges one engine now (the job handler; tests call it directly).
func (s *Syncer) Sync(ctx context.Context, nodeID uuid.UUID, engineID string) error {
	set, err := LoadSettings(ctx, s.pool)
	if err != nil {
		return err
	}
	e, err := getStatus(ctx, s.pool, nodeID, engineID, set)
	if err != nil {
		return err
	}
	if e == nil || !e.Capable || !e.Connected {
		// Not reported, not capable, or offline: the scan comes back.
		return nil
	}
	rowID, err := s.ensureRow(ctx, nodeID, engineID)
	if err != nil {
		return err
	}
	if e.storedPub == nil {
		if err := s.markAttempt(ctx, rowID); err != nil {
			return err
		}
		hadPeers, err := s.hadPeers(ctx, nodeID, engineID)
		if err != nil {
			return err
		}
		if set == nil || hadPeers {
			return s.adopt(ctx, rowID, e)
		}
		if err := s.generate(ctx, rowID, e); err != nil {
			return err
		}
		// Reload: the key is now the Core's, and it must be pushed.
		if e, err = getStatus(ctx, s.pool, nodeID, engineID, set); err != nil || e == nil {
			return err
		}
	}
	if set == nil || e.inSync(set) {
		_, err := s.pool.Exec(ctx, `UPDATE vpn_managed_engines SET sync_attempts = 0, last_error = NULL, updated_at = now()
			WHERE id = $1 AND (sync_attempts <> 0 OR last_error IS NOT NULL)`, rowID)
		return err
	}
	if err := s.markAttempt(ctx, rowID); err != nil {
		return err
	}
	return s.ensure(ctx, rowID, e, set)
}

func (s *Syncer) ensureRow(ctx context.Context, nodeID uuid.UUID, engineID string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx, `
		INSERT INTO vpn_managed_engines (node_id, engine_id) VALUES ($1, $2)
		ON CONFLICT (node_id, engine_id) DO UPDATE SET updated_at = vpn_managed_engines.updated_at
		RETURNING id`, nodeID, engineID).Scan(&id)
	return id, err
}

func (s *Syncer) hadPeers(ctx context.Context, nodeID uuid.UUID, engineID string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM vpn_peers WHERE node_id = $1 AND engine_id = $2)`,
		nodeID, engineID).Scan(&ok)
	return ok, err
}

func (s *Syncer) markAttempt(ctx context.Context, rowID uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE vpn_managed_engines SET sync_attempts = sync_attempts + 1,
		last_attempt_at = now(), updated_at = now() WHERE id = $1`, rowID)
	return err
}

// fail records a failed step; it returns nil so that the scan, not the
// job, retries.
func (s *Syncer) fail(ctx context.Context, rowID uuid.UUID, e *EngineStatus, action string, cause error) error {
	s.outcomes.WithLabelValues(action, "failed").Inc()
	msg := truncate(action+": "+cause.Error(), maxErrorLength)
	s.log.WarnContext(ctx, "engine sync failed", slog.String("node_id", e.NodeID.String()),
		slog.String("engine_id", e.EngineID), slog.String("action", action), slog.String("error", msg))
	_, err := s.pool.Exec(ctx, `UPDATE vpn_managed_engines SET last_error = $2, updated_at = now() WHERE id = $1`, rowID, msg)
	return err
}

func truncate(v string, n int) string {
	r := []rune(v)
	if len(r) <= n {
		return v
	}
	return string(r[:n])
}

// commandError turns a non-OK result into an error with the Agent's
// message (which the protocol forbids to carry secrets).
func commandError(res *agentv1.CommandResult) error {
	if res.GetStatus() == agentv1.CommandStatus_COMMAND_STATUS_OK {
		return nil
	}
	return fmt.Errorf("the Agent answered %s: %s", res.GetStatus(), res.GetMessage())
}

// adopt asks the Agent for the engine's current private key and keeps it.
func (s *Syncer) adopt(ctx context.Context, rowID uuid.UUID, e *EngineStatus) error {
	res, err := s.exec.Execute(ctx, e.NodeID, provisioning.CommandExportEngineKey, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_ExportEngineKey{ExportEngineKey: &agentv1.ExportEngineKey{
			EngineId: e.EngineID, RecipientPublicKey: s.keys.ExportPublicKey(),
		}},
	})
	if err == nil {
		err = commandError(res)
	}
	if err != nil {
		return s.fail(ctx, rowID, e, "adopt", err)
	}
	private, err := s.keys.OpenFromAgent(res.GetExportEngineKey().GetSealedPrivateKey(), e.NodeID, e.EngineID, e.reportedPub)
	if err != nil {
		return s.fail(ctx, rowID, e, "adopt", err)
	}
	defer clear(private)
	if err := s.storeKey(ctx, rowID, private, e.reportedPub, "adopted"); err != nil {
		return err
	}
	s.outcomes.WithLabelValues("adopt", "ok").Inc()
	s.log.InfoContext(ctx, "engine server key adopted", slog.String("node_id", e.NodeID.String()), slog.String("engine_id", e.EngineID))
	return nil
}

// generate creates the engine's key pair in the Core (an engine that never
// had peers). The key is stored before it is pushed, so it is never lost.
func (s *Syncer) generate(ctx context.Context, rowID uuid.UUID, e *EngineStatus) error {
	private, public, err := devices.GenerateKeyPair()
	if err != nil {
		return err
	}
	defer clear(private)
	if err := s.storeKey(ctx, rowID, private, public, "generated"); err != nil {
		return err
	}
	s.outcomes.WithLabelValues("generate", "ok").Inc()
	s.log.InfoContext(ctx, "engine server key generated", slog.String("node_id", e.NodeID.String()), slog.String("engine_id", e.EngineID))
	return nil
}

func (s *Syncer) storeKey(ctx context.Context, rowID uuid.UUID, private, public []byte, source string) error {
	sealed, err := s.keys.sealer.Seal(rowID, private)
	if err != nil {
		return err
	}
	// Only a row without a key takes one: a concurrent run that stored
	// one first wins.
	_, err = s.pool.Exec(ctx, `UPDATE vpn_managed_engines SET private_key_sealed = $2, public_key = $3, key_source = $4,
		sync_attempts = 0, last_error = NULL, updated_at = now()
		WHERE id = $1 AND private_key_sealed IS NULL`, rowID, sealed, public, source)
	return err
}

// ensure pushes the key and the settings.
func (s *Syncer) ensure(ctx context.Context, rowID uuid.UUID, e *EngineStatus, set *Settings) error {
	var sealedAtRest []byte
	if err := s.pool.QueryRow(ctx, `SELECT private_key_sealed FROM vpn_managed_engines WHERE id = $1`, rowID).
		Scan(&sealedAtRest); err != nil {
		return err
	}
	private, err := s.keys.sealer.Open(rowID, sealedAtRest)
	if err != nil {
		return s.fail(ctx, rowID, e, "ensure", err)
	}
	sealed, err := SealToAgent(e.sealingKey, e.NodeID, e.EngineID, private)
	clear(private)
	if err != nil {
		return s.fail(ctx, rowID, e, "ensure", err)
	}
	res, err := s.exec.Execute(ctx, e.NodeID, provisioning.CommandEnsureEngine, &agentv1.ConnectResponse{
		Command: &agentv1.ConnectResponse_EnsureEngine{EnsureEngine: &agentv1.EnsureEngine{
			EngineId: e.EngineID, SealedPrivateKey: sealed, Params: paramMap(set.Params),
			SettingsGeneration: uint64(set.Generation), //nolint:gosec // generation >= 1 (CHECK)
		}},
	})
	if err == nil {
		err = commandError(res)
	}
	if err != nil {
		return s.fail(ctx, rowID, e, "ensure", err)
	}
	applied := res.GetEnsureEngine().GetSettingsGeneration()
	if applied > uint64(1)<<62 {
		return s.fail(ctx, rowID, e, "ensure", errors.New("the Agent reported an invalid generation"))
	}
	if _, err := s.pool.Exec(ctx, `UPDATE vpn_managed_engines SET applied_generation = GREATEST(applied_generation, $2),
		applied_at = now(), sync_attempts = 0, last_error = NULL, updated_at = now() WHERE id = $1`,
		rowID, int64(applied)); err != nil {
		return err
	}
	s.outcomes.WithLabelValues("ensure", "ok").Inc()
	s.log.InfoContext(ctx, "engine settings applied", slog.String("node_id", e.NodeID.String()),
		slog.String("engine_id", e.EngineID), slog.Uint64("generation", applied))
	return nil
}
