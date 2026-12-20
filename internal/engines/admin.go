package engines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/notifications"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Errors of the settings service.
var (
	// ErrForbidden: the caller lacks nodes:read or nodes:write.
	ErrForbidden = errors.New("engines: forbidden")
	// ErrStaleSettings: the settings changed since the caller read them.
	ErrStaleSettings = errors.New("engines: the settings were changed meanwhile")
	// ErrStaleImpact: the confirmed number of affected connections is not
	// the current one.
	ErrStaleImpact = errors.New("engines: the number of affected connections changed")
)

// Service reads and saves the settings for administrators (API process).
type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
}

// NewService returns the settings service.
func NewService(pool *pgxpool.Pool, log *slog.Logger) *Service {
	return &Service{pool: pool, log: log}
}

// Overview is the settings and the state of every reported engine.
type Overview struct {
	Settings *Settings
	Engines  []*EngineStatus
}

// Impact is what saving a parameter set would affect.
type Impact struct {
	// Params are the parameters in canonical order and form.
	Params []nodes.EngineParam
	// Unchanged: Params equal the saved settings.
	Unchanged bool
	// Engines, Peers and Users count the managed engines whose values
	// would change, their live connections, and those connections' owners.
	Engines, Peers, Users int
}

// SaveRequest is a new settings set.
type SaveRequest struct {
	Params []nodes.EngineParam
	// BaseGeneration is the generation the caller edited (0: none).
	BaseGeneration int64
	// ConfirmAffectedPeers is Impact.Peers as the caller saw it.
	ConfirmAffectedPeers int
}

// Overview returns the settings and every engine's state.
func (s *Service) Overview(ctx context.Context, actor *authctx.Principal) (*Overview, error) {
	if !actor.Has(nodes.PermRead) {
		return nil, ErrForbidden
	}
	set, err := LoadSettings(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	all, err := ListStatus(ctx, s.pool, set)
	if err != nil {
		return nil, err
	}
	return &Overview{Settings: set, Engines: all}, nil
}

// Preview validates params and counts what saving them would affect.
func (s *Service) Preview(ctx context.Context, actor *authctx.Principal, params []nodes.EngineParam) (*Impact, error) {
	if !actor.Has(nodes.PermRead) {
		return nil, ErrForbidden
	}
	canon, err := validSettings(params)
	if err != nil {
		return nil, err
	}
	var out *Impact
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		set, err := LoadSettings(ctx, tx)
		if err != nil {
			return err
		}
		out, err = impact(ctx, tx, set, canon)
		return err
	})
	return out, err
}

// Save stores a new settings set, queues a sync of every managed engine
// and e-mails the customers whose connections stop working, all in one
// transaction. Saving the current values again changes nothing.
func (s *Service) Save(ctx context.Context, actor *authctx.Principal, req SaveRequest) (*Overview, error) {
	if !actor.Has(nodes.PermWrite) {
		return nil, ErrForbidden
	}
	canon, err := validSettings(req.Params)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(paramMap(canon))
	if err != nil {
		return nil, err
	}
	var imp *Impact
	var generation int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// One saver at a time: the row lock, or for the first set an
		// advisory lock (there is no row to lock yet).
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('vpn_engine_settings'))`); err != nil {
			return err
		}
		set, err := LoadSettings(ctx, tx)
		if err != nil {
			return err
		}
		current := int64(0)
		if set != nil {
			current = set.Generation
		}
		if req.BaseGeneration != current {
			return ErrStaleSettings
		}
		if imp, err = impact(ctx, tx, set, canon); err != nil {
			return err
		}
		if imp.Unchanged {
			return nil
		}
		if req.ConfirmAffectedPeers != imp.Peers {
			return fmt.Errorf("%w: now %d", ErrStaleImpact, imp.Peers)
		}
		generation = current + 1
		if _, err := tx.Exec(ctx, `
			INSERT INTO vpn_engine_settings (name, params, generation, updated_at, updated_by) VALUES ($1, $2, $3, now(), $4)
			ON CONFLICT (name) DO UPDATE SET params = EXCLUDED.params, generation = EXCLUDED.generation,
			                                 updated_at = now(), updated_by = EXCLUDED.updated_by`,
			DefaultSettings, raw, generation, actor.UserID); err != nil {
			return err
		}
		queued, err := enqueueManaged(ctx, tx)
		if err != nil {
			return err
		}
		if err := notifyAffected(ctx, tx, canon, generation); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.User(actor.UserID, "admin.vpn_settings_changed").Target("vpn_engine_settings", DefaultSettings).
			With("generation", generation).With("keys", changedKeys(set, canon)).
			With("affected_engines", imp.Engines).With("affected_peers", imp.Peers).With("affected_users", imp.Users).
			With("syncs_queued", queued))
	})
	if err != nil {
		return nil, err
	}
	if generation > 0 {
		s.log.InfoContext(ctx, "vpn settings saved", slog.Int64("generation", generation),
			slog.Int("affected_peers", imp.Peers), slog.Int("affected_users", imp.Users))
	}
	return s.Overview(ctx, actor)
}

// validSettings checks a parameter list (each key once) and returns it in
// canonical order and form.
func validSettings(params []nodes.EngineParam) ([]nodes.EngineParam, error) {
	in := make(map[string]string, len(params))
	for _, p := range params {
		if _, dup := in[p.Key]; dup {
			return nil, invalidParams(fmt.Sprintf("%s appears twice", p.Key))
		}
		in[p.Key] = p.Value
	}
	canon, err := nodes.ValidateEngineParams(in)
	if err != nil {
		return nil, invalidParams(err.Error())
	}
	return canon, nil
}

func invalidParams(reason string) error {
	return &users.ValidationError{Fields: []users.FieldError{{Field: "params", Reason: reason}}}
}

// affectedQuery lists the live connections on engines the Core manages
// (the Agent advertises the capability) whose reported values differ
// from $2: one row per session peer and one per fleet installation, with
// the device (ADR-0048 Phase 3: a fleet installation is on every fleet
// node, so impact counts a device's installations once). Peers on
// unmanaged engines keep working: those engines are not sent the settings.
const affectedQuery = `
	SELECT e.node_id, e.engine_id, p.user_id, p.device_id, p.scope
	FROM vpn_node_engines e
	JOIN vpn_nodes n ON n.id = e.node_id
	JOIN vpn_node_status s ON s.node_id = n.id
	JOIN vpn_peers p ON p.node_id = e.node_id AND p.engine_id = e.engine_id AND p.status IN ('provisioning', 'active')
	WHERE e.withdrawn_at IS NULL AND n.decommissioned_at IS NULL AND n.enrolment_status = 'enrolled'
	  AND $1 = ANY(s.capabilities) AND e.params <> $2::jsonb`

// impact counts, in the database (a fleet engine holds up to 65,532
// installations), the engines whose values would change, their live
// connections (session peers, plus each device with fleet installations
// once: its profile changes, decision 35) and the owners. Fleet
// installations count: the settings change what their devices must use,
// so their owners are notified too (notifyAffected).
func impact(ctx context.Context, tx pgx.Tx, set *Settings, canon []nodes.EngineParam) (*Impact, error) {
	out := &Impact{Params: canon, Unchanged: set != nil && equalParams(set.Params, canon)}
	if out.Unchanged {
		return out, nil
	}
	raw, err := json.Marshal(paramMap(canon))
	if err != nil {
		return nil, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(DISTINCT (a.node_id, a.engine_id)),
			count(*) FILTER (WHERE a.scope = 'session') + count(DISTINCT a.device_id) FILTER (WHERE a.scope = 'fleet'),
			count(DISTINCT a.user_id)
		FROM (`+affectedQuery+`) a`, CapabilitySettings, raw).Scan(&out.Engines, &out.Peers, &out.Users); err != nil {
		return nil, err
	}
	return out, nil
}

// enqueueManaged queues a sync of every reported engine of a capable,
// enrolled node, and returns how many.
func enqueueManaged(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `
		SELECT e.node_id, e.engine_id FROM vpn_node_engines e
		JOIN vpn_nodes n ON n.id = e.node_id
		JOIN vpn_node_status s ON s.node_id = n.id
		WHERE e.withdrawn_at IS NULL AND n.decommissioned_at IS NULL AND n.enrolment_status = 'enrolled'
		  AND $1 = ANY(s.capabilities)
		ORDER BY e.node_id, e.engine_id`, CapabilitySettings)
	if err != nil {
		return 0, err
	}
	type target struct {
		node   uuid.UUID
		engine string
	}
	targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (target, error) {
		var t target
		return t, r.Scan(&t.node, &t.engine)
	})
	if err != nil {
		return 0, err
	}
	for _, t := range targets {
		if err := EnqueueSync(ctx, tx, t.node, t.engine); err != nil {
			return 0, err
		}
	}
	return len(targets), nil
}

// notifyAffected e-mails every customer with a live connection on a
// managed engine whose values change, once per generation.
func notifyAffected(ctx context.Context, tx pgx.Tx, canon []nodes.EngineParam, generation int64) error {
	raw, err := json.Marshal(paramMap(canon))
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT user_id FROM (`+affectedQuery+`) a ORDER BY user_id`, CapabilitySettings, raw)
	if err != nil {
		return err
	}
	people, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	data := map[string]string{"occurred_at": now.UTC().Format(time.RFC3339)}
	key := fmt.Sprintf("vpn_settings:%d", generation)
	for _, u := range people {
		if _, err := notifications.Notify(ctx, tx, u, notifications.VPNConfigurationChanged, key, data); err != nil {
			return err
		}
	}
	return nil
}

// changedKeys lists the parameter keys that differ from set (all keys for
// the first set), for the audit entry. Values are not recorded.
func changedKeys(set *Settings, canon []nodes.EngineParam) []string {
	old := map[string]string{}
	if set != nil {
		old = paramMap(set.Params)
	}
	next := paramMap(canon)
	var out []string
	for k, v := range next {
		if old[k] != v {
			out = append(out, k)
		}
	}
	for k := range old {
		if _, ok := next[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
