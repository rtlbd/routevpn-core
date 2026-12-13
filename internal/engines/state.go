package engines

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
)

// DefaultSettings names the one settings set every engine uses.
const DefaultSettings = "default"

// CapabilitySettings is the Agent capability for EnsureEngine and
// ExportEngineKey.
const CapabilitySettings = nodes.CapabilityEngineSettings

// Settings is the parameter set the Core pushes to managed engines.
type Settings struct {
	Name       string
	Params     []nodes.EngineParam
	Generation int64
	UpdatedAt  time.Time
	UpdatedBy  *uuid.UUID
}

// paramMap returns params as a map.
func paramMap(ps []nodes.EngineParam) map[string]string {
	m := make(map[string]string, len(ps))
	for _, p := range ps {
		m[p.Key] = p.Value
	}
	return m
}

// LoadSettings returns the default settings, or nil when none are saved.
func LoadSettings(ctx context.Context, db database.DBTX) (*Settings, error) {
	var st Settings
	var raw []byte
	err := db.QueryRow(ctx, `SELECT name, params, generation, updated_at, updated_by FROM vpn_engine_settings WHERE name = $1`,
		DefaultSettings).Scan(&st.Name, &raw, &st.Generation, &st.UpdatedAt, &st.UpdatedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.Params, err = nodes.DecodeEngineParams(raw); err != nil {
		return nil, fmt.Errorf("engines: stored settings: %w", err)
	}
	return &st, nil
}

// State is an engine's management state.
type State string

// States.
const (
	// StateUnmanaged: the Agent lacks engine_settings.v1; the engine runs
	// what the node chose, as before ADR-0035.
	StateUnmanaged State = "unmanaged"
	// StateAdopting: the Core does not hold the engine's server key yet.
	StateAdopting State = "adopting"
	// StateKeyMismatch: the engine reports another server key than the
	// Core holds, and no settings exist to restore it with.
	StateKeyMismatch State = "key_mismatch"
	// StatePending: the engine does not run the Core's key and settings yet.
	StatePending State = "pending"
	// StateFailed: pending, and the last attempts failed.
	StateFailed State = "failed"
	// StateInSync: the engine runs exactly what the Core holds.
	StateInSync State = "in_sync"
)

// AllStates lists every state (metrics).
var AllStates = []State{StateUnmanaged, StateAdopting, StateKeyMismatch, StatePending, StateFailed, StateInSync}

// failAfter is the number of failed attempts after which a pending engine
// counts as failed.
const failAfter = 3

// EngineStatus is what the Core knows about one reported engine.
type EngineStatus struct {
	NodeID    uuid.UUID
	NodeName  string
	EngineID  string
	State     State
	Capable   bool
	Connected bool
	// KeySource is "adopted" or "generated"; empty without a key.
	KeySource         string
	AppliedGeneration int64
	AppliedAt         *time.Time
	SyncAttempts      int
	LastAttemptAt     *time.Time
	LastError         *string
	LivePeers         int
	// ReportedParams are the parameters the engine reports.
	ReportedParams []nodes.EngineParam

	rowID       *uuid.UUID
	reportedPub []byte
	storedPub   []byte
	sealingKey  []byte
}

// Managed reports whether the Core holds the engine's key.
func (e *EngineStatus) Managed() bool { return e.Capable && e.storedPub != nil }

// inSync: the engine runs the Core's key and, when settings exist, exactly
// the settings of the current generation. Mirrored in SQL by
// scheduler.candidateQuery.
func (e *EngineStatus) inSync(set *Settings) bool {
	if !bytes.Equal(e.reportedPub, e.storedPub) {
		return false
	}
	if set == nil {
		return true
	}
	return e.AppliedGeneration == set.Generation && equalParams(e.ReportedParams, set.Params)
}

func equalParams(a, b []nodes.EngineParam) bool {
	if len(a) != len(b) {
		return false
	}
	m := paramMap(b)
	for _, p := range a {
		if v, ok := m[p.Key]; !ok || v != p.Value {
			return false
		}
	}
	return true
}

func (e *EngineStatus) compute(set *Settings) {
	switch {
	case !e.Capable:
		e.State = StateUnmanaged
	case e.storedPub == nil:
		e.State = StateAdopting
	case e.inSync(set):
		e.State = StateInSync
	case set == nil:
		e.State = StateKeyMismatch
	case e.SyncAttempts >= failAfter && e.LastError != nil:
		e.State = StateFailed
	default:
		e.State = StatePending
	}
}

const statusQuery = `
	SELECT n.id, n.name, e.engine_id, e.server_public_key, e.params,
	       COALESCE($1 = ANY(s.capabilities), false),
	       COALESCE(s.stream_seen_at > now() - make_interval(secs => $2), false),
	       s.sealing_public_key,
	       m.id, m.public_key, m.key_source, COALESCE(m.applied_generation, 0), m.applied_at,
	       COALESCE(m.sync_attempts, 0), m.last_attempt_at, m.last_error,
	       (SELECT count(*) FROM vpn_peers v WHERE v.node_id = n.id AND v.engine_id = e.engine_id
	                                          AND v.status IN ('provisioning', 'active', 'revoking'))
	FROM vpn_node_engines e
	JOIN vpn_nodes n ON n.id = e.node_id
	JOIN vpn_node_status s ON s.node_id = n.id
	LEFT JOIN vpn_managed_engines m ON m.node_id = e.node_id AND m.engine_id = e.engine_id
	WHERE e.withdrawn_at IS NULL AND n.decommissioned_at IS NULL AND n.enrolment_status = 'enrolled'`

func scanStatus(rows pgx.Rows, set *Settings) ([]*EngineStatus, error) {
	defer rows.Close()
	var out []*EngineStatus
	for rows.Next() {
		var e EngineStatus
		var raw []byte
		var keySource *string
		if err := rows.Scan(&e.NodeID, &e.NodeName, &e.EngineID, &e.reportedPub, &raw, &e.Capable, &e.Connected, &e.sealingKey,
			&e.rowID, &e.storedPub, &keySource, &e.AppliedGeneration, &e.AppliedAt,
			&e.SyncAttempts, &e.LastAttemptAt, &e.LastError, &e.LivePeers); err != nil {
			return nil, err
		}
		if keySource != nil {
			e.KeySource = *keySource
		}
		var err error
		if e.ReportedParams, err = nodes.DecodeEngineParams(raw); err != nil {
			return nil, fmt.Errorf("engines: reported parameters: %w", err)
		}
		e.compute(set)
		out = append(out, &e)
	}
	return out, rows.Err()
}

// ListStatus returns every reported engine of every enrolled node, by node
// name and engine ID.
func ListStatus(ctx context.Context, db database.DBTX, set *Settings) ([]*EngineStatus, error) {
	rows, err := db.Query(ctx, statusQuery+` ORDER BY n.name, n.id, e.engine_id`, CapabilitySettings, provisioning.StreamFreshness.Seconds())
	if err != nil {
		return nil, err
	}
	return scanStatus(rows, set)
}

// getStatus returns one engine, or nil when it is not reported.
func getStatus(ctx context.Context, db database.DBTX, nodeID uuid.UUID, engineID string, set *Settings) (*EngineStatus, error) {
	rows, err := db.Query(ctx, statusQuery+` AND n.id = $3 AND e.engine_id = $4`,
		CapabilitySettings, provisioning.StreamFreshness.Seconds(), nodeID, engineID)
	if err != nil {
		return nil, err
	}
	out, err := scanStatus(rows, set)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return out[0], nil
}
