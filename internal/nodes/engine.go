package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// EngineKind identifies the VPN engine an Agent manages.
const EngineAmneziaWG = "amneziawg"

// Engine is what an Agent reports about its VPN engine.
type Engine struct {
	Kind            string
	ServerPublicKey []byte
	ListenPort      int
	// IPv4Subnet is the engine's tunnel subnet.
	IPv4Subnet netip.Prefix
	// Params are the engine's client-relevant parameters (AmneziaWG
	// obfuscation), in canonical order.
	Params     []EngineParam
	ReportedAt time.Time
}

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
	Kind            string
	ServerPublicKey []byte
	ListenPort      uint32
	IPv4Subnet      string
	Params          map[string]string
}

// maxEngineParams bounds the parameter map.
const maxEngineParams = 32

func (r *EngineReport) validate() (*Engine, error) {
	bad := func(msg string) (*Engine, error) { return nil, fmt.Errorf("%w: engine: %s", ErrInvalidHeartbeat, msg) }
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
	if len(r.Params) > maxEngineParams {
		return bad("too many params")
	}
	params, err := validateAmneziaWGParams(r.Params)
	if err != nil {
		return bad(err.Error())
	}
	return &Engine{Kind: r.Kind, ServerPublicKey: r.ServerPublicKey, ListenPort: int(r.ListenPort), IPv4Subnet: subnet, Params: params}, nil
}

func storeEngine(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, e *Engine) error {
	m := make(map[string]string, len(e.Params))
	for _, p := range e.Params {
		m[p.Key] = p.Value
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO vpn_node_engines (node_id, kind, server_public_key, listen_port, ipv4_subnet, params, reported_at)
		VALUES ($1, $2, $3, $4, $5, $6, now())
		ON CONFLICT (node_id) DO UPDATE SET kind = EXCLUDED.kind, server_public_key = EXCLUDED.server_public_key,
		    listen_port = EXCLUDED.listen_port, ipv4_subnet = EXCLUDED.ipv4_subnet, params = EXCLUDED.params, reported_at = now()`,
		nodeID, e.Kind, e.ServerPublicKey, e.ListenPort, e.IPv4Subnet, raw)
	return err
}

// GetEngine returns the node's reported engine, or nil.
func GetEngine(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (*Engine, error) {
	var e Engine
	var raw []byte
	err := db.QueryRow(ctx, `SELECT kind, server_public_key, listen_port, ipv4_subnet, params, reported_at FROM vpn_node_engines WHERE node_id = $1`,
		nodeID).Scan(&e.Kind, &e.ServerPublicKey, &e.ListenPort, &e.IPv4Subnet, &raw, &e.ReportedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if e.Params, err = DecodeEngineParams(raw); err != nil {
		return nil, err
	}
	return &e, nil
}
