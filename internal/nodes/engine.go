package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// EngineKind identifies the VPN engine an Agent manages.
const EngineAmneziaWG = "amneziawg"

// DefaultEngineID names the engine of an Agent that reports a single
// engine (and the engine of every peer created before Phase 8).
const DefaultEngineID = "default"

// CapabilityEngines is the capability an Agent advertises when it reports
// several engines and honours Peer.engine_id.
const CapabilityEngines = "engines.v1"

// MaxEngines bounds the engines of one node.
const MaxEngines = 16

var engineIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidEngineID reports whether id is an engine ID (also enforced by a CHECK).
func ValidEngineID(id string) bool { return engineIDPattern.MatchString(id) }

// IPv6 subnet limits for engines and pools (mirrored by CHECKs in
// migration 00023): a /64 to /120 leaves room for peers.
const (
	MinIPv6PrefixBits = 64
	MaxIPv6PrefixBits = 120
)

// Engine is what an Agent reports about one of its VPN engines.
type Engine struct {
	ID              string
	Kind            string
	ServerPublicKey []byte
	ListenPort      int
	// IPv4Subnet is the engine's tunnel subnet (always present).
	IPv4Subnet netip.Prefix
	// IPv6Subnet is the engine's IPv6 tunnel subnet; the zero Prefix when
	// the engine has no IPv6.
	IPv6Subnet netip.Prefix
	// Params are the engine's client-relevant parameters (AmneziaWG
	// obfuscation), in canonical order.
	Params     []EngineParam
	ReportedAt time.Time
	// WithdrawnAt is set when the Agent stopped reporting the engine; a
	// withdrawn engine gets no new peers.
	WithdrawnAt *time.Time
}

// HasIPv6 reports whether the engine has an IPv6 tunnel subnet.
func (e *Engine) HasIPv6() bool { return e.IPv6Subnet.IsValid() }

// EngineParam is one configuration key and its value as it appears in a
// client configuration file.
type EngineParam struct {
	Key   string
	Value string
}

// DecodeEngineParams parses stored parameters (a JSON object) into
// canonical order.
func DecodeEngineParams(raw []byte) ([]EngineParam, error) {
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	out := make([]EngineParam, 0, len(m))
	for _, k := range engineParamOrder {
		if v, ok := m[k]; ok {
			out = append(out, EngineParam{Key: k, Value: v})
			delete(m, k)
		}
	}
	if len(m) > 0 {
		return nil, fmt.Errorf("unknown engine parameters %v", keys(m))
	}
	return out, nil
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// EngineReport is an engine description as an Agent sends it.
type EngineReport struct {
	// ID is empty for the single engine of an Agent (DefaultEngineID).
	ID              string
	Kind            string
	ServerPublicKey []byte
	ListenPort      uint32
	IPv4Subnet      string
	// IPv6Subnet is empty when the engine has no IPv6.
	IPv6Subnet string
	Params     map[string]string
}

// maxEngineParams bounds the parameter map.
const maxEngineParams = 32

func (r *EngineReport) validate() (*Engine, error) {
	id := r.ID
	if id == "" {
		id = DefaultEngineID
	}
	bad := func(msg string) (*Engine, error) {
		return nil, fmt.Errorf("%w: engine %q: %s", ErrInvalidHeartbeat, truncate(id, 40), msg)
	}
	if !ValidEngineID(id) {
		return bad("engine_id must be 1-32 characters of a-z, 0-9, '_' and '-', starting with a letter or digit")
	}
	if r.Kind != EngineAmneziaWG {
		return bad("kind must be " + EngineAmneziaWG)
	}
	if len(r.ServerPublicKey) != 32 {
		return bad("server_public_key must be 32 bytes")
	}
	if r.ListenPort < 1 || r.ListenPort > 65535 {
		return bad("listen_port must be between 1 and 65535")
	}
	subnet, err := netip.ParsePrefix(r.IPv4Subnet)
	if err != nil || !subnet.Addr().Is4() || subnet != subnet.Masked() {
		return bad("ipv4_subnet must be an IPv4 network in CIDR form")
	}
	var v6 netip.Prefix
	if r.IPv6Subnet != "" {
		v6, err = netip.ParsePrefix(r.IPv6Subnet)
		if err != nil || !v6.Addr().Is6() || v6.Addr().Is4In6() || v6 != v6.Masked() ||
			v6.Bits() < MinIPv6PrefixBits || v6.Bits() > MaxIPv6PrefixBits {
			return bad(fmt.Sprintf("ipv6_subnet must be an IPv6 network in CIDR form, /%d to /%d", MinIPv6PrefixBits, MaxIPv6PrefixBits))
		}
	}
	if len(r.Params) > maxEngineParams {
		return bad("too many params")
	}
	params, err := validateAmneziaWGParams(r.Params)
	if err != nil {
		return bad(err.Error())
	}
	return &Engine{ID: id, Kind: r.Kind, ServerPublicKey: r.ServerPublicKey, ListenPort: int(r.ListenPort),
		IPv4Subnet: subnet, IPv6Subnet: v6, Params: params}, nil
}

// validateEngines checks a node's engine set: each engine on its own,
// unique IDs and listen ports, and no overlapping subnets (3x-ui enforces
// address uniqueness across the whole instance, so pools must be disjoint).
func validateEngines(reports []EngineReport) ([]*Engine, error) {
	if len(reports) > MaxEngines {
		return nil, fmt.Errorf("%w: at most %d engines", ErrInvalidHeartbeat, MaxEngines)
	}
	out := make([]*Engine, 0, len(reports))
	ids := map[string]bool{}
	ports := map[int]bool{}
	for i := range reports {
		e, err := reports[i].validate()
		if err != nil {
			return nil, err
		}
		if ids[e.ID] {
			return nil, fmt.Errorf("%w: engine_id %q is reported twice", ErrInvalidHeartbeat, e.ID)
		}
		if ports[e.ListenPort] {
			return nil, fmt.Errorf("%w: listen_port %d is used by two engines", ErrInvalidHeartbeat, e.ListenPort)
		}
		for _, o := range out {
			if e.IPv4Subnet.Overlaps(o.IPv4Subnet) || (e.HasIPv6() && o.HasIPv6() && e.IPv6Subnet.Overlaps(o.IPv6Subnet)) {
				return nil, fmt.Errorf("%w: the subnets of engines %q and %q overlap", ErrInvalidHeartbeat, o.ID, e.ID)
			}
		}
		ids[e.ID], ports[e.ListenPort] = true, true
		out = append(out, e)
	}
	return out, nil
}

// storeEngines records the node's current engine set: reported engines
// are inserted or updated, engines no longer reported are withdrawn (and
// deleted when nothing refers to them). All
// present engines are withdrawn first, so that engines swapping listen
// ports in one heartbeat do not collide on the unique port index.
func storeEngines(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, engines []*Engine) error {
	if _, err := tx.Exec(ctx, `UPDATE vpn_node_engines SET withdrawn_at = now() WHERE node_id = $1 AND withdrawn_at IS NULL`, nodeID); err != nil {
		return err
	}
	for _, e := range engines {
		m := make(map[string]string, len(e.Params))
		for _, p := range e.Params {
			m[p.Key] = p.Value
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		var v6 *netip.Prefix
		if e.HasIPv6() {
			v6 = &e.IPv6Subnet
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO vpn_node_engines (node_id, engine_id, kind, server_public_key, listen_port, ipv4_subnet, ipv6_subnet, params, reported_at, withdrawn_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now(), NULL)
			ON CONFLICT (node_id, engine_id) DO UPDATE SET kind = EXCLUDED.kind, server_public_key = EXCLUDED.server_public_key,
			    listen_port = EXCLUDED.listen_port, ipv4_subnet = EXCLUDED.ipv4_subnet, ipv6_subnet = EXCLUDED.ipv6_subnet,
			    params = EXCLUDED.params, reported_at = now(), withdrawn_at = NULL`,
			nodeID, e.ID, e.Kind, e.ServerPublicKey, e.ListenPort, e.IPv4Subnet, v6, raw); err != nil {
			return err
		}
	}
	// A withdrawn engine is kept only while something refers to it (a peer,
	// live or finished, or an administrator's pool). Otherwise a node could
	// grow the table without bound by reporting new engine ids.
	_, err := tx.Exec(ctx, `
		DELETE FROM vpn_node_engines e
		WHERE e.node_id = $1 AND e.withdrawn_at IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM vpn_peers v WHERE v.node_id = e.node_id AND v.engine_id = e.engine_id)
		  AND NOT EXISTS (SELECT 1 FROM ip_pools p WHERE p.node_id = e.node_id AND p.engine_id = e.engine_id)`, nodeID)
	return err
}

const engineColumns = `engine_id, kind, server_public_key, listen_port, ipv4_subnet, ipv6_subnet, params, reported_at, withdrawn_at`

func scanEngine(row pgx.Row) (*Engine, error) {
	var e Engine
	var raw []byte
	var v6 *netip.Prefix
	if err := row.Scan(&e.ID, &e.Kind, &e.ServerPublicKey, &e.ListenPort, &e.IPv4Subnet, &v6, &raw, &e.ReportedAt, &e.WithdrawnAt); err != nil {
		return nil, err
	}
	if v6 != nil {
		e.IPv6Subnet = *v6
	}
	var err error
	if e.Params, err = DecodeEngineParams(raw); err != nil {
		return nil, fmt.Errorf("nodes: stored engine parameters: %w", err)
	}
	return &e, nil
}

// ListEngines returns every engine the node has reported, withdrawn ones
// included, by engine ID.
func ListEngines(ctx context.Context, db database.DBTX, nodeID uuid.UUID) ([]*Engine, error) {
	rows, err := db.Query(ctx, `SELECT `+engineColumns+` FROM vpn_node_engines WHERE node_id = $1 ORDER BY engine_id`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Engine{}
	for rows.Next() {
		e, err := scanEngine(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetEngine returns one of the node's engines (withdrawn or not), or nil.
func GetEngine(ctx context.Context, db database.DBTX, nodeID uuid.UUID, engineID string) (*Engine, error) {
	e, err := scanEngine(db.QueryRow(ctx, `SELECT `+engineColumns+` FROM vpn_node_engines WHERE node_id = $1 AND engine_id = $2`,
		nodeID, engineID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return e, err
}
