package nodes_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/scheduler"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// peerOn inserts a device and a peer in the given status on the node's
// default IPv4 pool (host is the last octet of its address).
func (f *fixture) peerOn(nodeID uuid.UUID, status string, host int) uuid.UUID {
	f.t.Helper()
	var poolID uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `
		INSERT INTO ip_pools (node_id, family, cidr) VALUES ($1, 4, '10.8.0.0/24')
		ON CONFLICT (node_id, engine_id, family) DO UPDATE SET cidr = EXCLUDED.cidr RETURNING id`, nodeID).Scan(&poolID); err != nil {
		f.t.Fatal(err)
	}
	cols := map[string]string{
		"provisioning": `'provisioning', 1, 0, NULL, NULL, NULL, NULL`,
		"active":       `'active', 1, 1, now(), NULL, NULL, NULL`,
		"revoking":     `'revoking', 2, 1, now(), 'admin', now(), NULL`,
		"revoked":      `'revoked', 2, 2, now(), 'admin', now(), now()`,
	}[status]
	var id uuid.UUID
	if err := f.pool.QueryRow(f.ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($2, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(md5($2) || md5($2), 'hex') FROM d RETURNING id, device_id)
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, pool_id, address,
		                       status, generation, applied_generation, activated_at, revoke_reason, revoke_requested_at, revoked_at)
		SELECT d.user_id, d.id, k.id, $1, $3, ('10.8.0.' || $4::int || '/32')::inet, `+cols+`
		FROM d JOIN k ON k.device_id = d.id RETURNING id`,
		nodeID, uuid.NewString()+"@example.com", poolID, host).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

// pgxTx runs fn in a transaction of the fixture's pool.
func pgxTx(f *fixture, fn func(context.Context, pgx.Tx) error) error {
	return pgx.BeginFunc(f.ctx, f.pool, func(tx pgx.Tx) error { return fn(f.ctx, tx) })
}

// noAgent fails the test if a provisioning job tries to reach the Agent.
type noAgent struct{ t *testing.T }

func (a noAgent) Execute(context.Context, uuid.UUID, string, *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	a.t.Error("a job for a peer of a decommissioned node sent a command")
	return nil, errors.New("unexpected command")
}

func TestDecommission(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	other := f.node("sg-2")
	otherPeer := f.peerOn(other.ID, "active", 2)

	prov := f.peerOn(n.ID, "provisioning", 2)
	act := f.peerOn(n.ID, "active", 3)
	revoking := f.peerOn(n.ID, "revoking", 4)
	done := f.peerOn(n.ID, "revoked", 5)
	// An open session on the active peer, an undelivered command, a pending
	// enrolment token, the stream marker and pending provisioning jobs.
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		SELECT id, user_id, device_id, node_id, now(), now() FROM vpn_peers WHERE id = $1`, act); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO agent_commands (id, node_id, kind, message, expires_at) VALUES ($1, $2, 'reconcile', '\x01', now() + interval '1 minute')`,
		uuid.New(), n.ID); err != nil {
		t.Fatal(err)
	}
	_ = f.token(n.ID)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET stream_gateway = 'gw', stream_seen_at = now(), probe_requested_at = now() WHERE node_id = $1`, n.ID); err != nil {
		t.Fatal(err)
	}
	// The node syncs by revision (ADR-0048).
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision) VALUES ($1, 1)`, n.ID); err != nil {
		t.Fatal(err)
	}
	if err := pgxTx(f, func(ctx context.Context, tx pgx.Tx) error {
		if err := provisioning.EnqueueProvisionPeer(ctx, tx, prov, 1); err != nil {
			return err
		}
		return provisioning.EnqueueRevokePeer(ctx, tx, revoking, 2)
	}); err != nil {
		t.Fatal(err)
	}
	enable := func() {
		t.Helper()
		if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateEnabled, nil); err != nil {
			t.Fatal(err)
		}
	}
	enable()

	// Authorisation: nodes:write and nodes:enrol; support has neither.
	if _, err := f.svc.Decommission(f.ctx, f.support, n.ID, "gone"); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support: %v", err)
	}
	writeOnly := &authctx.Principal{UserID: f.boss.UserID, Permissions: []authctx.Permission{nodes.PermWrite, nodes.PermRead}}
	if _, err := f.svc.Decommission(f.ctx, writeOnly, n.ID, "gone"); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("nodes:write without nodes:enrol: %v", err)
	}
	var ve *users.ValidationError
	if _, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "   "); !errors.As(err, &ve) || ve.Fields[0].Field != "reason" {
		t.Fatalf("blank reason: %v", err)
	}
	if _, err := f.svc.Decommission(f.ctx, f.boss, uuid.New(), "gone"); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	// An enabled node must be taken out of service first.
	if _, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "gone"); !errors.Is(err, nodes.ErrStillEnabled) {
		t.Fatalf("enabled: %v", err)
	}
	if f.count(`SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND status IN ('provisioning', 'active', 'revoking')`, n.ID) != 3 {
		t.Fatal("a refused decommission changed peers")
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateDraining, ptr("moving out")); err != nil {
		t.Fatal(err)
	}

	got, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "  datacentre closed  ")
	if err != nil {
		t.Fatal(err)
	}
	if got.DecommissionedAt == nil || got.DecommissionedBy == nil || *got.DecommissionedBy != f.boss.UserID ||
		got.DecommissionReason == nil || *got.DecommissionReason != "datacentre closed" || got.AdminState != nodes.StateDisabled ||
		got.AutoEnable || got.Status.Probe.RequestedAt != nil {
		t.Fatalf("decommissioned node: %+v", got)
	}

	// Peers: every live one revoked by the Core, the finished one untouched,
	// other nodes untouched.
	type peerRow struct {
		status, reason  string
		gen, applied    int64
		revokedAt, last bool
	}
	peer := func(id uuid.UUID) peerRow {
		t.Helper()
		var r peerRow
		if err := f.pool.QueryRow(f.ctx, `SELECT status, COALESCE(revoke_reason, ''), generation, applied_generation, revoked_at IS NOT NULL, last_error IS NOT NULL
			FROM vpn_peers WHERE id = $1`, id).Scan(&r.status, &r.reason, &r.gen, &r.applied, &r.revokedAt, &r.last); err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []struct {
		id     uuid.UUID
		want   peerRow
		events []string
	}{
		{prov, peerRow{"revoked", provisioning.RevokeNodeDecommissioned, 2, 0, true, false}, []string{"revoke_requested", "revoked"}},
		{act, peerRow{"revoked", provisioning.RevokeNodeDecommissioned, 2, 1, true, false}, []string{"revoke_requested", "revoked"}},
		// A revoking peer keeps its reason and generation.
		{revoking, peerRow{"revoked", "admin", 2, 1, true, false}, []string{"revoked"}},
	} {
		if got := peer(c.id); got != c.want {
			t.Errorf("peer %s: %+v, want %+v", c.id, got, c.want)
		}
		evs, err := provisioning.PeerEvents(f.ctx, f.pool, c.id)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range evs {
			names = append(names, e.Event)
		}
		if !slices.Equal(names, c.events) {
			t.Errorf("peer %s events: %v, want %v", c.id, names, c.events)
		}
	}
	if got := peer(done); got.status != "revoked" || got.reason != "admin" {
		t.Errorf("finished peer changed: %+v", got)
	}
	if got := peer(otherPeer); got.status != "active" {
		t.Errorf("another node's peer changed: %+v", got)
	}
	if f.count(`SELECT count(*) FROM vpn_sessions WHERE peer_id = $1 AND ended_at IS NOT NULL AND end_reason = 'peer_revoked'`, act) != 1 {
		t.Error("open session not closed")
	}
	if f.count(`SELECT count(*) FROM agent_commands WHERE node_id = $1 AND status <> 'expired'`, n.ID) != 0 {
		t.Error("undelivered command not expired")
	}
	if f.count(`SELECT count(*) FROM vpn_node_status WHERE node_id = $1 AND stream_gateway IS NULL AND stream_seen_at IS NULL`, n.ID) != 1 {
		t.Error("stream marker kept")
	}
	// Its sync row goes in the same transaction; the removals it logged
	// stay unsealed (never sent) until retention prunes them.
	if f.count(`SELECT count(*) FROM vpn_node_sync WHERE node_id = $1`, n.ID) != 0 {
		t.Error("sync row kept")
	}
	if got := f.count(`SELECT count(*) FROM vpn_node_changes WHERE node_id = $1 AND kind = 'remove' AND revision IS NULL`, n.ID); got != 2 {
		t.Errorf("logged removals: %d, want 2", got)
	}

	// Credentials: certificates revoked, tokens invalid, the gateway refuses
	// the Agent (authentication and an in-flight heartbeat alike).
	if f.count(`SELECT count(*) FROM vpn_node_certificates WHERE node_id = $1 AND (revoked_reason IS DISTINCT FROM 'decommissioned' OR revoked_by IS NULL)`, n.ID) != 0 {
		t.Error("a certificate is not revoked as decommissioned")
	}
	if f.count(`SELECT count(*) FROM vpn_node_enrolment_tokens WHERE node_id = $1 AND used_at IS NULL AND revoked_at IS NULL`, n.ID) != 0 {
		t.Error("an enrolment token is still usable")
	}
	var ae *nodes.AuthError
	if _, err := f.svc.Authenticate(f.ctx, e.Cert.Cert); !errors.As(err, &ae) || ae.Reason != nodes.AuthDecommissioned {
		t.Errorf("authenticate: %v", err)
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); !errors.As(err, &ae) {
		t.Errorf("heartbeat with a decommissioned node's identity: %v", err)
	}

	// Pending jobs of its peers do nothing and never reach an Agent.
	p, err := provisioning.NewProvisioner(f.pool, noAgent{t}, logger.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.pool.Query(f.ctx, `SELECT kind, payload FROM jobs WHERE kind IN ('vpn.provision_peer', 'vpn.revoke_peer')`)
	if err != nil {
		t.Fatal(err)
	}
	var jobs []*queue.Job
	for rows.Next() {
		j := &queue.Job{Attempt: 1, MaxAttempts: 30}
		if err := rows.Scan(&j.Kind, &j.Payload); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, j)
	}
	rows.Close()
	if len(jobs) != 2 {
		t.Fatalf("jobs: %d", len(jobs))
	}
	for _, j := range jobs {
		if err := p.Handle(f.ctx, j); err != nil {
			t.Errorf("%s: %v", j.Kind, err)
		}
	}

	// Out of the scheduler, the default list, the fleet gauge and the sweep.
	cands, err := scheduler.Candidates(f.ctx, f.pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.NodeID == n.ID {
			t.Error("decommissioned node is a scheduling candidate")
		}
	}
	list, err := f.svc.AdminList(f.ctx, f.support, nodes.Filter{})
	if err != nil || len(list) != 1 || list[0].ID != other.ID {
		t.Fatalf("default list: %v %v", list, err)
	}
	all, err := f.svc.AdminList(f.ctx, f.support, nodes.Filter{IncludeDecommissioned: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("list with decommissioned: %d %v", len(all), err)
	}
	if _, err := f.svc.Sweep(f.ctx); err != nil {
		t.Fatal(err)
	}
	if v := metric(t, f.reg, "routevpn_nodes", map[string]string{"health": "unknown", "admin_state": "disabled"}); v != 0 {
		t.Errorf("fleet gauge counts the decommissioned node: %v", v)
	}
	if v := metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "decommissioned"}); v != 1 {
		t.Errorf("decommissioned events: %v", v)
	}

	// Idempotent: the same node again, no second audit entry.
	again, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "another reason")
	if err != nil || *again.DecommissionReason != "datacentre closed" || !again.DecommissionedAt.Equal(*got.DecommissionedAt) {
		t.Fatalf("again: %+v %v", again, err)
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_decommissioned' AND target_id = $1
		AND metadata->>'peers_revoked' = '3' AND metadata->>'from' = 'draining' AND metadata->>'reason' = 'datacentre closed'`, n.ID.String()) != 1 {
		t.Error("audit entry")
	}

	// Nothing brings it back.
	for name, call := range map[string]func() error{
		"enable":  func() error { _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateEnabled, nil); return err },
		"disable": func() error { _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateDisabled, nil); return err },
		"update":  func() error { _, err := f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{MaxPeers: ptr(10)}); return err },
		"token":   func() error { _, err := f.svc.IssueEnrolmentToken(f.ctx, f.boss, n.ID); return err },
		"setup":   func() error { _, err := f.svc.SetupToken(f.ctx, f.boss, n.ID, nil); return err },
		"probe":   func() error { _, err := f.svc.RequestProbe(f.ctx, f.boss, n.ID); return err },
		"database": func() error {
			_, err := f.pool.Exec(f.ctx, `UPDATE vpn_nodes SET admin_state = 'enabled' WHERE id = $1`, n.ID)
			return err
		},
	} {
		err := call()
		if name == "database" {
			if err == nil {
				t.Error("the database let a decommissioned node be enabled")
			}
			continue
		}
		if !errors.Is(err, nodes.ErrDecommissioned) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestDecommissionConcurrentWithPeerWrites decommissions a node while other
// transactions lock its peers the way Connect does (peer row, then node
// row): no deadlock, and every peer ends revoked.
func TestDecommissionConcurrentWithPeerWrites(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	var peers []uuid.UUID
	for i := range 8 {
		peers = append(peers, f.peerOn(n.ID, "active", 10+i))
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateMaintenance, nil); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(peers)+1)
	for _, id := range peers {
		wg.Go(func() {
			errs <- pgxTx(f, func(ctx context.Context, tx pgx.Tx) error {
				if _, err := tx.Exec(ctx, `SELECT 1 FROM vpn_peers WHERE id = $1 FOR UPDATE`, id); err != nil {
					return err
				}
				_, err := tx.Exec(ctx, `SELECT 1 FROM vpn_nodes WHERE id = $1 FOR NO KEY UPDATE`, n.ID)
				return err
			})
		})
	}
	wg.Go(func() {
		_, err := f.svc.Decommission(f.ctx, f.boss, n.ID, "gone")
		errs <- err
	})
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent: %v", err)
		}
	}
	if left := f.count(`SELECT count(*) FROM vpn_peers WHERE node_id = $1 AND status <> 'revoked'`, n.ID); left != 0 {
		t.Fatalf("%d peers not revoked", left)
	}
}
