package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
)

func TestNodeHTTPFlow(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")

	body := map[string]any{"name": "sg-1", "country_code": "sg", "city": "Singapore", "region_code": "sg",
		"public_host": "sg-1.example.net", "vpn_port": 51820, "max_peers": 500, "bandwidth_mbps": 1000}
	s.expect(s.do("POST", "/api/v1/admin/nodes", support, body), 403, "forbidden")
	s.expect(s.do("GET", "/api/v1/admin/nodes", cust, nil), 403, "")
	idem := map[string]string{"Idempotency-Key": "node-" + uuid.NewString()}
	r := s.doH("POST", "/api/v1/admin/nodes", boss, body, idem)
	s.expect(r, 201, "")
	nodeID := r.data()["id"].(string)
	if r.header.Get("Location") != "/api/v1/admin/nodes/"+nodeID || r.data()["country_code"] != "SG" ||
		r.data()["admin_state"] != "disabled" || r.data()["health"] != "unknown" || r.data()["latest_heartbeat"] != nil ||
		r.data()["enrolment_status"] != "pending" {
		t.Fatalf("create: %v", r.data())
	}
	if again := s.doH("POST", "/api/v1/admin/nodes", boss, body, idem); again.code != 201 || again.header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay: %d %v", again.code, again.header)
	}
	s.expect(s.do("POST", "/api/v1/admin/nodes", boss, body), 409, "conflict")
	s.expect(s.do("POST", "/api/v1/admin/nodes", boss, map[string]any{"name": "x"}), 422, "validation_failed")
	s.expect(s.do("POST", "/api/v1/admin/nodes", boss, map[string]any{"name": "sg-2", "awg_jc": 4}), 422, "validation_failed")

	// Reads (support may read).
	r = s.do("GET", "/api/v1/admin/nodes?health=unknown&region_code=sg", support, nil)
	if r.code != 200 || len(r.body["data"].([]any)) != 1 {
		t.Fatalf("list: %v", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/nodes?admin_state=asleep", support, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+uuid.NewString(), support, nil), 404, "not_found")
	s.expect(s.do("GET", "/api/v1/admin/nodes/not-a-uuid", support, nil), 400, "invalid_request")
	s.expect(s.do("PATCH", "/api/v1/admin/nodes/"+nodeID, boss, map[string]any{}), 400, "invalid_request")
	s.expect(s.do("PATCH", "/api/v1/admin/nodes/"+nodeID, support, map[string]any{"max_peers": 10}), 403, "forbidden")
	if r := s.do("PATCH", "/api/v1/admin/nodes/"+nodeID, boss, map[string]any{"max_peers": 250, "city": "Jurong"}); r.code != 200 ||
		r.data()["max_peers"].(float64) != 250 || r.data()["city"] != "Jurong" {
		t.Fatalf("patch: %v", r.raw)
	}

	// State changes: enabling needs enrolment; a reason body is optional.
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/enable", boss, nil), 409, "conflict")
	if r := s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/maintenance", boss, map[string]string{"reason": "kernel upgrade"}); r.code != 200 ||
		r.data()["admin_state"] != "maintenance" || r.data()["admin_state_reason"] != "kernel upgrade" {
		t.Fatalf("maintenance: %v", r.raw)
	}
	if r := s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/drain", boss, nil); r.code != 200 || r.data()["admin_state"] != "draining" ||
		r.data()["admin_state_reason"] != nil {
		t.Fatalf("drain: %v", r.raw)
	}
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/disable", boss, map[string]string{"bogus": "x"}), 422, "validation_failed")

	// Enrolment token: shown once, never stored by the idempotency layer.
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", support, nil), 403, "forbidden")
	tk := map[string]string{"Idempotency-Key": "tok-" + uuid.NewString()}
	r1 := s.doH("POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", boss, nil, tk)
	r2 := s.doH("POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", boss, nil, tk)
	s.expect(r1, 201, "")
	s.expect(r2, 201, "")
	tok1, tok2 := r1.data()["token"].(string), r2.data()["token"].(string)
	if tok1 == tok2 || r2.header.Get("Idempotent-Replayed") != "" || r1.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("enrolment token responses: %v %v", r1.header, r2.header)
	}
	var stored int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM idempotency_keys WHERE convert_from(response_body, 'UTF8') LIKE '%rvn_enrol_%'`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("token stored by the idempotency layer: %d %v", stored, err)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%rvn_enrol_%'`).Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("token in the audit log: %d %v", stored, err)
	}

	// Enrol and heartbeat as the gateway would (the API holds no CA).
	gw := gatewayService(t, s)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csr, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "a"}}, key)
	if _, err := gw.Register(ctx, nodes.RegisterInput{Token: tok1, CSR: csr, AgentVersion: "1.0.0"}); err == nil {
		t.Fatal("replaced token accepted")
	}
	e, err := gw.Register(ctx, nodes.RegisterInput{Token: tok2, CSR: csr, AgentVersion: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := gw.Authenticate(ctx, e.Cert.Cert)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := gw.Heartbeat(ctx, id, nodes.HeartbeatInput{AgentVersion: "1.0.0", EngineStatus: nodes.EngineOK,
			CPUPercent: 3, MemoryUsedBytes: 10, MemoryTotalBytes: 20, ActivePeers: 4,
			System: &nodes.HostInfo{Architecture: "x86_64", EngineBackend: "awg", AWGVersion: "3.1.20261116"}}); err != nil {
			t.Fatal(err)
		}
	}
	r = s.do("GET", "/api/v1/admin/nodes/"+nodeID, support, nil)
	lh, _ := r.data()["latest_heartbeat"].(map[string]any)
	if r.code != 200 || r.data()["health"] != "healthy" || r.data()["enrolment_status"] != "enrolled" || lh == nil ||
		lh["active_peers"].(float64) != 4 || r.data()["agent_version"] != "1.0.0" {
		t.Fatalf("node after heartbeats: %v", r.raw)
	}
	// The host facts, unknown ones null (NodeSystem).
	if sys, _ := r.data()["system"].(map[string]any); sys == nil || sys["architecture"] != "x86_64" || sys["engine_backend"] != "awg" ||
		sys["awg_version"] != "3.1.20261116" || sys["panel_version"] != nil || sys["xray_version"] != nil {
		t.Fatalf("node system: %v", r.raw)
	} else if _, ok := sys["panel_version"]; !ok {
		t.Fatalf("node system without the null panel_version: %v", r.raw)
	}
	if r := s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/heartbeats?limit=1", support, nil); r.code != 200 || len(r.body["data"].([]any)) != 1 {
		t.Fatalf("heartbeats: %v", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/heartbeats?limit=abc", support, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/heartbeats?limit=0", support, nil), 422, "validation_failed")
	// The heartbeats over time, for the node page's charts.
	if r := s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/metrics", support, nil); r.code != 200 {
		t.Fatalf("metrics: %v", r.raw)
	} else if d := r.body["data"].(map[string]any); d["range"] != "24h" || d["step_seconds"] != float64(300) || len(d["points"].([]any)) != 1 {
		t.Fatalf("metrics: %v", r.raw)
	}
	if r := s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/metrics?range=1h", support, nil); r.code != 200 || r.body["data"].(map[string]any)["step_seconds"] != float64(60) {
		t.Fatalf("metrics 1h: %v", r.raw)
	}
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/metrics?range=30d", support, nil), 422, "validation_failed")
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/metrics", cust, nil), 403, "")
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/metrics", "", nil), 401, "unauthenticated")
	if r := s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/enable", boss, nil); r.code != 200 || r.data()["admin_state"] != "enabled" {
		t.Fatalf("enable: %v", r.raw)
	}

	// Certificates.
	r = s.do("GET", "/api/v1/admin/nodes/"+nodeID+"/certificates", support, nil)
	certs, _ := r.body["data"].([]any)
	if r.code != 200 || len(certs) != 1 {
		t.Fatalf("certificates: %v", r.raw)
	}
	c := certs[0].(map[string]any)
	fp := pki.CertFingerprint(e.Cert.Cert.Raw)
	if c["status"] != "active" || len(c["fingerprint_sha256"].(string)) != 64 || c["issued_via"] != "enrolment" ||
		c["fingerprint_sha256"] != hex.EncodeToString(fp[:]) {
		t.Fatalf("certificate view: %v", c)
	}
	certPath := "/api/v1/admin/nodes/" + nodeID + "/certificates/" + c["id"].(string) + "/revoke"
	s.expect(s.do("POST", certPath, support, nil), 403, "forbidden")
	s.expect(s.do("POST", "/api/v1/admin/nodes/"+nodeID+"/certificates/"+uuid.NewString()+"/revoke", boss, nil), 404, "not_found")
	if r := s.do("POST", certPath, boss, nil); r.code != 200 || r.data()["status"] != "revoked" || r.data()["revoked_reason"] != "admin" {
		t.Fatalf("revoke: %v", r.raw)
	}
	if _, err := gw.Authenticate(ctx, e.Cert.Cert); err == nil {
		t.Fatal("revoked certificate still authenticates")
	}
	var audits int
	if err := s.pool.QueryRow(ctx, `SELECT count(DISTINCT action) FROM audit_logs WHERE action LIKE 'admin.node_%' OR action LIKE 'nodes.%'`).Scan(&audits); err != nil || audits != 7 {
		t.Fatalf("distinct node audit actions: %d %v", audits, err)
	}
}

// gatewayService is a nodes.Service with an issuing CA, standing in for the
// node gateway process.
func gatewayService(t *testing.T, s *stack) *nodes.Service {
	t.Helper()
	root, err := pki.NewRootCA("test root", time.Now(), 24*time.Hour*30)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := root.NewIntermediateCA("test issuing", time.Now(), 24*time.Hour*20)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := nodes.NewService(s.pool, nodes.Options{CA: ca, MinAgentVersion: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// TestNodePositionHTTP sets, changes and removes a node's position
// (ADR-0040): both coordinates or neither, in range.
func TestNodePositionHTTP(t *testing.T) {
	s := newStack(t)
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	node := func(name string, extra map[string]any) map[string]any {
		b := map[string]any{"name": name, "country_code": "bd", "city": "Dhaka", "region_code": "bd",
			"public_host": name + ".example.net", "vpn_port": 51820, "max_peers": 500, "bandwidth_mbps": 1000}
		maps.Copy(b, extra)
		return b
	}
	position := func(r response) (any, any) { return r.data()["latitude"], r.data()["longitude"] }

	// Without a position.
	r := s.do("POST", "/api/v1/admin/nodes", boss, node("bd-1", nil))
	s.expect(r, 201, "")
	if lat, lon := position(r); lat != nil || lon != nil {
		t.Fatalf("position without one: %v %v", lat, lon)
	}
	// Both null on create is the same as none.
	r = s.do("POST", "/api/v1/admin/nodes", boss, node("bd-2", map[string]any{"latitude": nil, "longitude": nil}))
	s.expect(r, 201, "")
	if lat, lon := position(r); lat != nil || lon != nil {
		t.Fatalf("null position: %v %v", lat, lon)
	}
	// With one.
	r = s.do("POST", "/api/v1/admin/nodes", boss, node("bd-3", map[string]any{"latitude": 23.8103, "longitude": 90.4125}))
	s.expect(r, 201, "")
	if lat, lon := position(r); lat != 23.8103 || lon != 90.4125 {
		t.Fatalf("position: %v %v", lat, lon)
	}
	id := r.data()["id"].(string)

	// Invalid positions are 422 and name the field.
	for _, c := range []struct {
		body map[string]any
		want string
	}{
		{map[string]any{"latitude": 23.8}, "longitude"},
		{map[string]any{"longitude": 90.4}, "latitude"},
		{map[string]any{"latitude": 23.8, "longitude": nil}, "longitude"},
		{map[string]any{"latitude": nil, "longitude": 90.4}, "latitude"},
		{map[string]any{"latitude": nil}, "longitude"},
		{map[string]any{"latitude": 90.5, "longitude": 0}, "latitude"},
		{map[string]any{"latitude": 0, "longitude": -180.01}, "longitude"},
		{map[string]any{"latitude": "23.8", "longitude": 90.4}, "latitude"},
	} {
		r := s.do("PATCH", "/api/v1/admin/nodes/"+id, boss, c.body)
		s.expect(r, 422, "validation_failed")
		if got := detailFields(t, r); len(got) != 1 || got[0] != c.want {
			t.Fatalf("%v: fields %v, want %s", c.body, got, c.want)
		}
	}
	r = s.do("POST", "/api/v1/admin/nodes", boss, node("bd-4", map[string]any{"latitude": -91, "longitude": 0}))
	s.expect(r, 422, "validation_failed")
	if got := detailFields(t, r); len(got) != 1 || got[0] != "latitude" {
		t.Fatalf("create out of range: %v", got)
	}
	s.expect(s.do("PATCH", "/api/v1/admin/nodes/"+id, support, map[string]any{"latitude": 1, "longitude": 2}), 403, "forbidden")

	// The bounds are accepted; a change of other fields keeps the position.
	r = s.do("PATCH", "/api/v1/admin/nodes/"+id, boss, map[string]any{"latitude": -90, "longitude": 180})
	s.expect(r, 200, "")
	if lat, lon := position(r); lat != -90.0 || lon != 180.0 {
		t.Fatalf("bounds: %v %v", lat, lon)
	}
	r = s.do("PATCH", "/api/v1/admin/nodes/"+id, boss, map[string]any{"city": "Chattogram"})
	s.expect(r, 200, "")
	if lat, lon := position(r); lat != -90.0 || lon != 180.0 {
		t.Fatalf("position after another change: %v %v", lat, lon)
	}
	// Both null removes it.
	r = s.do("PATCH", "/api/v1/admin/nodes/"+id, boss, map[string]any{"latitude": nil, "longitude": nil})
	s.expect(r, 200, "")
	if lat, lon := position(r); lat != nil || lon != nil {
		t.Fatalf("removed position: %v %v", lat, lon)
	}
	r = s.do("GET", "/api/v1/admin/nodes/"+id, support, nil)
	if lat, lon := position(r); r.code != 200 || lat != nil || lon != nil {
		t.Fatalf("read after removal: %s", r.raw)
	}
}

// TestNodeSyncHTTP: the node views carry the revision sync (NodeSync),
// null for a node on the mailbox path.
func TestNodeSyncHTTP(t *testing.T) {
	s := newStack(t)
	ctx := context.Background()
	boss, _ := s.staffWithMFA("boss", admin.RoleSuperadmin)
	support, _ := s.staffWithMFA("support", admin.RoleSupport)
	_, cust, _ := s.signUp("cust")
	create := func(name string) string {
		r := s.do("POST", "/api/v1/admin/nodes", boss, map[string]any{"name": name, "country_code": "sg", "city": "Singapore",
			"region_code": "sg", "public_host": name + ".example.net", "vpn_port": 51820, "max_peers": 500, "bandwidth_mbps": 1000})
		s.expect(r, 201, "")
		if v, ok := r.data()["sync"]; !ok || v != nil {
			t.Fatalf("create response sync: %v", r.raw)
		}
		return r.data()["id"].(string)
	}
	mailbox, synced := create("sg-mailbox"), create("sg-sync")

	// The sync node: revision 4 stored up to 2, revision 3 sealed two
	// minutes ago (lagging), a full snapshot sent earlier.
	if _, err := s.pool.Exec(ctx, `INSERT INTO vpn_node_sync (node_id, desired_revision, durable_revision, last_ack_at,
		last_full_at, last_full_reason) VALUES ($1, 4, 2, now() - interval '2 minutes', now() - interval '1 hour', 'admin')`, synced); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO vpn_node_changes (node_id, revision, peer_id, generation, kind, created_at, sealed_at)
		VALUES ($1, 3, $2, 1, 'upsert', now() - interval '2 minutes', now() - interval '2 minutes'),
		       ($1, 4, $3, 1, 'remove', now() - interval '1 minute', now() - interval '1 minute')`,
		synced, uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}

	checkSync := func(where string, v any) {
		t.Helper()
		sy, _ := v.(map[string]any)
		if sy == nil || sy["state"] != "lagging" || sy["desired_revision"] != float64(4) || sy["durable_revision"] != float64(2) ||
			sy["behind"] != float64(2) || sy["last_ack_at"] == nil || sy["last_full_at"] == nil || sy["last_full_reason"] != "admin" ||
			sy["failed_peers"] != float64(0) {
			t.Fatalf("%s: sync %v", where, v)
		}
		if age, _ := sy["oldest_unstored_seconds"].(float64); age < 119 || age > 180 {
			t.Fatalf("%s: oldest_unstored_seconds %v", where, sy["oldest_unstored_seconds"])
		}
		if len(sy) != 9 {
			t.Fatalf("%s: sync has %d members: %v", where, len(sy), sy)
		}
	}
	r := s.do("GET", "/api/v1/admin/nodes/"+synced, support, nil)
	s.expect(r, 200, "")
	checkSync("detail", r.data()["sync"])
	r = s.do("GET", "/api/v1/admin/nodes/"+mailbox, support, nil)
	if v, ok := r.data()["sync"]; r.code != 200 || !ok || v != nil {
		t.Fatalf("mailbox detail: %s", r.raw)
	}
	r = s.do("GET", "/api/v1/admin/nodes", support, nil)
	s.expect(r, 200, "")
	list, _ := r.body["data"].([]any)
	if len(list) != 2 {
		t.Fatalf("list: %s", r.raw)
	}
	for _, item := range list {
		n := item.(map[string]any)
		v, ok := n["sync"]
		switch n["id"] {
		case synced:
			checkSync("list", v)
		case mailbox:
			if !ok || v != nil {
				t.Fatalf("mailbox list item: %v", n)
			}
		}
	}
	// A write answers with the same view.
	r = s.do("POST", "/api/v1/admin/nodes/"+synced+"/maintenance", boss, nil)
	s.expect(r, 200, "")
	checkSync("maintenance", r.data()["sync"])

	// Unchanged permissions: customers and anonymous callers get nothing.
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+synced, cust, nil), 403, "")
	s.expect(s.do("GET", "/api/v1/admin/nodes", cust, nil), 403, "")
	s.expect(s.do("GET", "/api/v1/admin/nodes/"+synced, "", nil), 401, "unauthenticated")
	s.expect(s.do("GET", "/api/v1/admin/nodes", "", nil), 401, "unauthenticated")
}
