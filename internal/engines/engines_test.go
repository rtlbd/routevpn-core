package engines

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
)

func testSecret(t *testing.T) []byte {
	t.Helper()
	s := make([]byte, 32)
	if _, err := rand.Read(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newPair(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// openAsAgent opens an EnsureEngine key the way the Agent does.
func openAsAgent(t *testing.T, agent *ecdh.PrivateKey, nodeID uuid.UUID, engineID string, sealed []byte) ([]byte, error) {
	t.Helper()
	sk, err := hpke.NewDHKEMPrivateKey(agent)
	if err != nil {
		t.Fatal(err)
	}
	return hpke.Open(sk, hpke.HKDFSHA256(), hpke.AES256GCM(), info(directionToNode, nodeID, engineID), sealed)
}

// sealAsAgent seals an exported key the way the Agent does.
func sealAsAgent(t *testing.T, recipient []byte, nodeID uuid.UUID, engineID string, private []byte) []byte {
	t.Helper()
	pub, err := ecdh.X25519().NewPublicKey(recipient)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	out, err := hpke.Seal(pk, hpke.HKDFSHA256(), hpke.AES256GCM(), info(directionToCore, nodeID, engineID), private)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestInfoStringIsTheDocumentedOne(t *testing.T) {
	// The Agent builds the same bytes from the protocol comment.
	id := uuid.MustParse("0193c5b0-1111-7aaa-8bbb-ccccdddd0001")
	want := "routevpn engine key v1 core-to-agent\x000193c5b0-1111-7aaa-8bbb-ccccdddd0001\x00default"
	if got := string(info(directionToNode, id, "default")); got != want {
		t.Fatalf("info %q, want %q", got, want)
	}
}

func TestKeyCustody(t *testing.T) {
	keys, err := NewKeys(testSecret(t))
	if err != nil {
		t.Fatal(err)
	}
	agent := newPair(t)
	node := uuid.New()
	server := newPair(t)

	// Core -> Agent: only that Agent, for that engine, opens it.
	sealed, err := SealToAgent(agent.PublicKey().Bytes(), node, "default", server.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	// Documented layout (agent-protocol.md): encapsulated key (32) then
	// the sealed key (32 + 16).
	if len(sealed) != 80 || bytes.Contains(sealed, server.Bytes()) {
		t.Fatalf("sealed key: %d bytes", len(sealed))
	}
	if got, err := openAsAgent(t, agent, node, "default", sealed); err != nil || !bytes.Equal(got, server.Bytes()) {
		t.Fatalf("agent open: %v", err)
	}
	if _, err := openAsAgent(t, agent, node, "other", sealed); err == nil {
		t.Fatal("opened for another engine")
	}
	if _, err := openAsAgent(t, newPair(t), node, "default", sealed); err == nil {
		t.Fatal("opened by another Agent")
	}
	if _, err := SealToAgent(nil, node, "default", server.Bytes()); !errors.Is(err, ErrNoSealingKey) {
		t.Fatalf("no sealing key: %v", err)
	}

	// Agent -> Core: checked against the reported public key.
	exported := sealAsAgent(t, keys.ExportPublicKey(), node, "default", server.Bytes())
	got, err := keys.OpenFromAgent(exported, node, "default", server.PublicKey().Bytes())
	if err != nil || !bytes.Equal(got, server.Bytes()) {
		t.Fatalf("core open: %v", err)
	}
	if _, err := keys.OpenFromAgent(exported, node, "default", newPair(t).PublicKey().Bytes()); !errors.Is(err, ErrKeyMismatch) {
		t.Fatalf("mismatch: %v", err)
	}
	if _, err := keys.OpenFromAgent(exported, uuid.New(), "default", server.PublicKey().Bytes()); !errors.Is(err, ErrExportedKey) {
		t.Fatalf("other node: %v", err)
	}
	// A message sealed in the other direction does not open as an export.
	if _, err := keys.OpenFromAgent(sealed, node, "default", server.PublicKey().Bytes()); !errors.Is(err, ErrExportedKey) {
		t.Fatalf("reflected: %v", err)
	}
}

func TestExportKeyIsDerived(t *testing.T) {
	secret := testSecret(t)
	a, _ := NewKeys(secret)
	b, _ := NewKeys(secret)
	c, _ := NewKeys(testSecret(t))
	if !bytes.Equal(a.ExportPublicKey(), b.ExportPublicKey()) || bytes.Equal(a.ExportPublicKey(), c.ExportPublicKey()) {
		t.Fatal("the export key is not derived from the secret")
	}
}

func TestDueBacksOff(t *testing.T) {
	now := time.Now()
	at := func(ago time.Duration, attempts int) *EngineStatus {
		t := now.Add(-ago)
		return &EngineStatus{LastAttemptAt: &t, SyncAttempts: attempts}
	}
	cases := []struct {
		e    *EngineStatus
		want bool
	}{
		{&EngineStatus{}, true},
		{at(10*time.Second, 1), false},
		{at(31*time.Second, 1), true},
		{at(50*time.Second, 2), false},
		{at(61*time.Second, 2), true},
		{at(10*time.Minute, 20), false},
		{at(16*time.Minute, 20), true},
	}
	for i, c := range cases {
		if got := due(c.e, now); got != c.want {
			t.Errorf("case %d: due = %v", i, got)
		}
	}
}

// --- integration --------------------------------------------------------------

var settingsParams = map[string]string{"Jc": "4", "Jmin": "50", "Jmax": "180", "S1": "40", "S2": "77", "S3": "30", "S4": "16",
	"H1": "123456789", "H2": "623456789", "H3": "1123456789", "H4": "1623456789", "I1": "<r 64>",
	"RandomTrailers": "on", "DisableCookies": "on"}

// fakeAgent is a node's Agent: it holds the engine's real key, its own
// sealing key, and applies commands by changing what the engine reports
// (as its next heartbeat would).
type fakeAgent struct {
	t       *testing.T
	pool    *pgxpool.Pool
	sealing *ecdh.PrivateKey
	mu      sync.Mutex
	server  map[string]*ecdh.PrivateKey
	refuse  bool
	ensured int
	lastKey []byte
}

func (a *fakeAgent) Execute(ctx context.Context, nodeID uuid.UUID, _ string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refuse {
		return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION, Message: "inbound busy"}, nil
	}
	switch c := msg.GetCommand().(type) {
	case *agentv1.ConnectResponse_ExportEngineKey:
		k := a.server[c.ExportEngineKey.GetEngineId()]
		return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_OK,
			Result: &agentv1.CommandResult_ExportEngineKey{ExportEngineKey: &agentv1.ExportEngineKeyResult{
				SealedPrivateKey: sealAsAgent(a.t, c.ExportEngineKey.GetRecipientPublicKey(), nodeID, c.ExportEngineKey.GetEngineId(), k.Bytes()),
			}}}, nil
	case *agentv1.ConnectResponse_EnsureEngine:
		e := c.EnsureEngine
		raw, err := openAsAgent(a.t, a.sealing, nodeID, e.GetEngineId(), e.GetSealedPrivateKey())
		if err != nil {
			return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT, Message: "cannot open the key"}, nil
		}
		k, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil {
			a.t.Fatal(err)
		}
		a.server[e.GetEngineId()] = k
		a.ensured++
		a.lastKey = raw
		params, _ := json.Marshal(e.GetParams())
		if _, err := a.pool.Exec(ctx, `UPDATE vpn_node_engines SET server_public_key = $3, params = $4 WHERE node_id = $1 AND engine_id = $2`,
			nodeID, e.GetEngineId(), k.PublicKey().Bytes(), params); err != nil {
			a.t.Fatal(err)
		}
		return &agentv1.CommandResult{Status: agentv1.CommandStatus_COMMAND_STATUS_OK,
			Result: &agentv1.CommandResult_EnsureEngine{EnsureEngine: &agentv1.EnsureEngineResult{SettingsGeneration: e.GetSettingsGeneration()}}}, nil
	}
	a.t.Fatalf("unexpected command %T", msg.GetCommand())
	return nil, nil
}

type fixture struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	syncer *Syncer
	agent  *fakeAgent
	node   uuid.UUID
}

func newFixture(t *testing.T, capable bool) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	keys, err := NewKeys(testSecret(t))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: ctx, pool: pool}
	f.agent = &fakeAgent{t: t, pool: pool, sealing: newPair(t), server: map[string]*ecdh.PrivateKey{}}
	f.syncer, err = NewSyncer(pool, f.agent, keys, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers,
		bandwidth_mbps, enrolment_status, enrolled_at, admin_state)
		VALUES ('sg-1', 'SG', 'Singapore', 'sg', 'sg-1.example.net', 51820, 100, 1000, 'enrolled', now(), 'enabled') RETURNING id`).
		Scan(&f.node); err != nil {
		t.Fatal(err)
	}
	caps := "{peers.v1}"
	var sealing []byte
	if capable {
		caps, sealing = "{peers.v1,engine_settings.v1}", f.agent.sealing.PublicKey().Bytes()
	}
	f.exec(`INSERT INTO vpn_node_status (node_id, health, stream_gateway, stream_seen_at, capabilities, last_heartbeat_at, sealing_public_key)
		VALUES ($1, 'healthy', 'gw', now(), $2, now(), $3)`, f.node, caps, sealing)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, q, args...); err != nil {
		f.t.Fatal(err)
	}
}

// engine reports an engine whose key 3x-ui generated.
func (f *fixture) engine(id, cidr string) *ecdh.PrivateKey {
	f.t.Helper()
	k := newPair(f.t)
	f.agent.server[id] = k
	f.exec(`INSERT INTO vpn_node_engines (node_id, engine_id, kind, server_public_key, listen_port, ipv4_subnet, params)
		VALUES ($1, $2, 'amneziawg', $3, $4, $5, '{"Jc":"3","Jmin":"40","Jmax":"70","S1":"15","S2":"35"}')`,
		f.node, id, k.PublicKey().Bytes(), 51820+len(id), cidr)
	f.exec(`INSERT INTO ip_pools (node_id, engine_id, family, cidr) VALUES ($1, $2, 4, $3)`, f.node, id, cidr)
	return k
}

func (f *fixture) peerOn(engineID string) {
	f.t.Helper()
	var user, dev, key, pool uuid.UUID
	q := func(dst *uuid.UUID, sql string, args ...any) {
		if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(dst); err != nil {
			f.t.Fatal(err)
		}
	}
	q(&user, `INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, uuid.NewString()+"@example.com")
	q(&dev, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'd', 'linux') RETURNING id`, user)
	q(&key, `INSERT INTO device_keys (device_id, public_key) VALUES ($1, decode(md5(random()::text) || md5(random()::text), 'hex')) RETURNING id`, dev)
	q(&pool, `SELECT id FROM ip_pools WHERE node_id = $1 AND engine_id = $2 AND family = 4`, f.node, engineID)
	f.exec(`INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, engine_id, pool_id, address, status, activated_at)
		VALUES ($1, $2, $3, $4, $5, $6, '10.70.0.2/32', 'active', now())`, user, dev, key, f.node, engineID, pool)
}

func (f *fixture) saveSettings(gen int64) {
	f.t.Helper()
	raw, _ := json.Marshal(settingsParams)
	f.exec(`INSERT INTO vpn_engine_settings (name, params, generation) VALUES ('default', $1, $2)
		ON CONFLICT (name) DO UPDATE SET params = EXCLUDED.params, generation = EXCLUDED.generation`, raw, gen)
}

func (f *fixture) status(engineID string) *EngineStatus {
	f.t.Helper()
	set, err := LoadSettings(f.ctx, f.pool)
	if err != nil {
		f.t.Fatal(err)
	}
	e, err := getStatus(f.ctx, f.pool, f.node, engineID, set)
	if err != nil || e == nil {
		f.t.Fatalf("status: %v", err)
	}
	return e
}

func (f *fixture) sync(engineID string) {
	f.t.Helper()
	if err := f.syncer.Sync(f.ctx, f.node, engineID); err != nil {
		f.t.Fatal(err)
	}
}

// outOfSync is what the scheduler sees.
func (f *fixture) outOfSync(engineID string) bool {
	f.t.Helper()
	cands, err := scheduler.Candidates(f.ctx, f.pool)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, c := range cands {
		if c.NodeID == f.node && c.EngineID == engineID {
			return c.OutOfSync
		}
	}
	f.t.Fatalf("engine %s is not a candidate", engineID)
	return false
}

func TestSyncAdoptsPushesAndRestores(t *testing.T) {
	f := newFixture(t, true)
	original := f.engine("default", "10.70.0.0/24")
	f.peerOn("default")

	// Without settings the key is adopted (the engine has customers) and
	// nothing else changes.
	if e := f.status("default"); e.State != StateAdopting {
		t.Fatalf("state %s", e.State)
	}
	f.sync("default")
	e := f.status("default")
	if e.State != StateInSync || e.KeySource != "adopted" || !bytes.Equal(e.storedPub, original.PublicKey().Bytes()) || f.agent.ensured != 0 {
		t.Fatalf("after adoption: %+v (ensured %d)", e, f.agent.ensured)
	}
	if f.outOfSync("default") {
		t.Fatal("an adopted engine without settings is blocked")
	}
	var sealed []byte
	if err := f.pool.QueryRow(f.ctx, `SELECT private_key_sealed FROM vpn_managed_engines WHERE node_id = $1`, f.node).Scan(&sealed); err != nil ||
		len(sealed) != 60 || bytes.Contains(sealed, original.Bytes()) {
		t.Fatalf("stored key: %d bytes %v", len(sealed), err)
	}

	// Settings: the engine is pending, and gets no new peers, until applied.
	f.saveSettings(1)
	if e := f.status("default"); e.State != StatePending || !f.outOfSync("default") {
		t.Fatalf("after saving settings: %s", e.State)
	}
	f.sync("default")
	e = f.status("default")
	if e.State != StateInSync || e.AppliedGeneration != 1 || f.agent.ensured != 1 || f.outOfSync("default") {
		t.Fatalf("after ensure: %+v", e)
	}
	// The pushed key is the adopted one: existing configurations keep working.
	if !bytes.Equal(f.agent.lastKey, original.Bytes()) {
		t.Fatal("the pushed key is not the engine's own")
	}
	if got := paramMap(e.ReportedParams); len(got) != len(settingsParams) || got["H1"] != "123456789" {
		t.Fatalf("reported params: %v", got)
	}
	// In sync: a second run sends nothing.
	f.sync("default")
	if f.agent.ensured != 1 {
		t.Fatal("an engine in sync was sent the settings again")
	}

	// The node is reinstalled: 3x-ui made a new key and new values.
	fresh := newPair(t)
	f.agent.server["default"] = fresh
	f.exec(`UPDATE vpn_node_engines SET server_public_key = $2, params = '{"Jc":"5","Jmin":"40","Jmax":"70","S1":"15","S2":"35"}'
		WHERE node_id = $1`, f.node, fresh.PublicKey().Bytes())
	if e := f.status("default"); e.State != StatePending || !f.outOfSync("default") {
		t.Fatalf("after reinstall: %s", e.State)
	}
	f.sync("default")
	e = f.status("default")
	if e.State != StateInSync || !bytes.Equal(f.agent.server["default"].PublicKey().Bytes(), original.PublicKey().Bytes()) {
		t.Fatalf("after restore: %+v", e)
	}

	// New settings: generation 2 is pushed.
	f.saveSettings(2)
	f.sync("default")
	if e := f.status("default"); e.State != StateInSync || e.AppliedGeneration != 2 {
		t.Fatalf("generation 2: %+v", e)
	}
}

func TestSyncRecordsFailures(t *testing.T) {
	f := newFixture(t, true)
	f.engine("default", "10.70.0.0/24")
	f.peerOn("default")
	f.sync("default")
	f.saveSettings(1)
	f.agent.refuse = true
	for range failAfter {
		f.sync("default")
	}
	e := f.status("default")
	if e.State != StateFailed || e.SyncAttempts != failAfter || e.LastError == nil || !strings.Contains(*e.LastError, "inbound busy") {
		t.Fatalf("after failures: %+v", e)
	}
	// The scan respects the backoff, then queues again.
	n, err := f.syncer.Scan(f.ctx, time.Now())
	if err != nil || n != 0 {
		t.Fatalf("scan during backoff: %d %v", n, err)
	}
	n, err = f.syncer.Scan(f.ctx, time.Now().Add(10*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("scan after backoff: %d %v", n, err)
	}
	var jobs int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM jobs WHERE kind = $1 AND payload->>'engine_id' = 'default'`, KindSyncEngine).
		Scan(&jobs); err != nil || jobs != 1 {
		t.Fatalf("queued jobs: %d %v", jobs, err)
	}
	f.agent.refuse = false
	f.sync("default")
	if e := f.status("default"); e.State != StateInSync || e.SyncAttempts != 0 || e.LastError != nil {
		t.Fatalf("after recovery: %+v", e)
	}
}

func TestSyncGeneratesTheKeyOfANewEngine(t *testing.T) {
	f := newFixture(t, true)
	made := f.engine("default", "10.70.0.0/24")
	f.saveSettings(1)
	f.sync("default")
	e := f.status("default")
	if e.State != StateInSync || e.KeySource != "generated" || bytes.Equal(e.storedPub, made.PublicKey().Bytes()) {
		t.Fatalf("new engine: %+v", e)
	}
	if !bytes.Equal(f.agent.server["default"].PublicKey().Bytes(), e.storedPub) {
		t.Fatal("the engine does not run the Core's key")
	}
}

func TestSyncRefusesAForeignKey(t *testing.T) {
	f := newFixture(t, true)
	f.engine("default", "10.70.0.0/24")
	f.peerOn("default")
	// The Agent exports another key than the engine reports.
	f.agent.server["default"] = newPair(t)
	f.sync("default")
	e := f.status("default")
	if e.State != StateAdopting || e.LastError == nil || !strings.Contains(*e.LastError, "does not match") {
		t.Fatalf("foreign key: %+v", e)
	}
}

func TestUnmanagedEnginesAreLeftAlone(t *testing.T) {
	f := newFixture(t, false)
	f.engine("default", "10.70.0.0/24")
	f.saveSettings(1)
	f.sync("default")
	e := f.status("default")
	if e.State != StateUnmanaged || f.agent.ensured != 0 || f.outOfSync("default") {
		t.Fatalf("unmanaged: %+v", e)
	}
	var rows int
	if err := f.pool.QueryRow(f.ctx, `SELECT count(*) FROM vpn_managed_engines`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows %d %v", rows, err)
	}
	list, err := ListStatus(f.ctx, f.pool, nil)
	if err != nil || len(list) != 1 || list[0].NodeName != "sg-1" {
		t.Fatalf("list: %v %v", list, err)
	}
}

// TestSavedSettingsReachTheEngine saves settings through the service and
// lets the worker push them: the full path an administrator's change
// takes, and the service's own permission checks.
func TestSavedSettingsReachTheEngine(t *testing.T) {
	f := newFixture(t, true)
	f.engine("default", "10.70.0.0/24")
	f.peerOn("default")
	f.sync("default") // adopt the key
	svc := NewService(f.pool, logger.Discard())
	var admin uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `INSERT INTO users (email, password_hash) VALUES ('ops@example.com', '!') RETURNING id`).
		Scan(&admin); err != nil {
		t.Fatal(err)
	}
	reader := &authctx.Principal{UserID: admin, Permissions: []authctx.Permission{nodes.PermRead}}
	writer := &authctx.Principal{UserID: admin, Permissions: []authctx.Permission{nodes.PermRead, nodes.PermWrite}}
	var params []nodes.EngineParam
	for k, v := range settingsParams {
		params = append(params, nodes.EngineParam{Key: k, Value: v})
	}

	if _, err := svc.Overview(f.ctx, &authctx.Principal{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("overview without nodes:read: %v", err)
	}
	if _, err := svc.Preview(f.ctx, &authctx.Principal{}, params); !errors.Is(err, ErrForbidden) {
		t.Fatalf("preview without nodes:read: %v", err)
	}
	if _, err := svc.Save(f.ctx, reader, SaveRequest{Params: params, ConfirmAffectedPeers: 1}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("save without nodes:write: %v", err)
	}
	imp, err := svc.Preview(f.ctx, reader, params)
	if err != nil || imp.Peers != 1 || imp.Users != 1 || imp.Engines != 1 || imp.Unchanged {
		t.Fatalf("preview: %+v %v", imp, err)
	}
	if _, err := svc.Save(f.ctx, writer, SaveRequest{Params: params, ConfirmAffectedPeers: 2}); !errors.Is(err, ErrStaleImpact) {
		t.Fatalf("stale count: %v", err)
	}
	o, err := svc.Save(f.ctx, writer, SaveRequest{Params: params, ConfirmAffectedPeers: 1})
	if err != nil || o.Settings == nil || o.Settings.Generation != 1 {
		t.Fatalf("save: %+v %v", o, err)
	}
	if e := f.status("default"); e.State != StatePending {
		t.Fatalf("after save: %s", e.State)
	}
	// The job the save queued, run by the worker.
	f.sync("default")
	if e := f.status("default"); e.State != StateInSync || e.AppliedGeneration != 1 || f.agent.ensured != 1 {
		t.Fatalf("after the sync: %+v", e)
	}
	// Now the engine runs these values: nothing is affected any more.
	if imp, err := svc.Preview(f.ctx, reader, params); err != nil || !imp.Unchanged || imp.Peers != 0 {
		t.Fatalf("preview after the sync: %+v %v", imp, err)
	}
}
