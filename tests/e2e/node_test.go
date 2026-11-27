//go:build e2e

package e2e

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
)

// agentClient dials the node gateway the way a RouteVPN Agent does: TLS 1.3,
// trusting only the RouteVPN root CA, optionally presenting a client
// certificate.
func agentClient(t *testing.T, cert *tls.Certificate) agentv1.AgentServiceClient {
	t.Helper()
	addr, caFile := os.Getenv("ROUTEVPN_E2E_NODEGW_ADDR"), os.Getenv("ROUTEVPN_E2E_NODE_CA_FILE")
	if addr == "" || caFile == "" {
		t.Skip("ROUTEVPN_E2E_NODEGW_ADDR / ROUTEVPN_E2E_NODE_CA_FILE are not set")
	}
	pemData, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pemData) {
		t.Fatalf("no CA certificate in %s", caFile)
	}
	cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return agentv1.NewAgentServiceClient(conn)
}

func agentCSR(t *testing.T) (crypto.Signer, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agent"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return key, der
}

func enrol(t *testing.T, ctx context.Context, token string) (*agentv1.RegisterNodeResponse, *tls.Certificate) {
	t.Helper()
	key, csr := agentCSR(t)
	resp, err := agentClient(t, nil).RegisterNode(ctx, &agentv1.RegisterNodeRequest{
		EnrolmentToken: token, CsrDer: csr, AgentVersion: "0.1.0", Capabilities: []string{"e2e"},
	})
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	c := resp.GetCertificate()
	return resp, &tls.Certificate{Certificate: append([][]byte{c.GetCertificateDer()}, c.GetChainDer()...), PrivateKey: key}
}

func heartbeat() *agentv1.HeartbeatRequest {
	return &agentv1.HeartbeatRequest{AgentVersion: "0.1.0", EngineStatus: agentv1.EngineStatus_ENGINE_STATUS_OK,
		Metrics: &agentv1.NodeMetrics{CpuPercent: 7.5, MemoryUsedBytes: 1 << 29, MemoryTotalBytes: 1 << 31, ActivePeers: 0, UptimeSeconds: 60}}
}

func TestNodeEnrolmentAndHeartbeat(t *testing.T) {
	access, _ := adminSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	agentClient(t, nil) // skip early when the gateway is not configured

	name := "e2e-" + randomSuffix()
	node := must(t, call(t, "POST", "/api/v1/admin/nodes", access, map[string]any{
		"name": name, "country_code": "SG", "city": "Singapore", "region_code": "sg",
		"public_host": name + ".example.net", "vpn_port": 51820, "max_peers": 100, "bandwidth_mbps": 1000,
	}), 201, "").data()
	nodeID := node["id"].(string)
	must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enable", access, nil), 409, "conflict")

	token := must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", access, nil), 201, "").data()["token"].(string)
	reg, cert := enrol(t, ctx, token)
	if reg.GetNodeId() != nodeID || reg.GetHeartbeatInterval().AsDuration() != 15*time.Second {
		t.Fatalf("RegisterNode response: %v", reg)
	}
	_, csr := agentCSR(t)
	_, err := agentClient(t, nil).RegisterNode(ctx, &agentv1.RegisterNodeRequest{EnrolmentToken: token, CsrDer: csr, AgentVersion: "0.1.0"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("token reuse: %v", err)
	}
	if _, err := agentClient(t, nil).Heartbeat(ctx, heartbeat()); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("heartbeat without a client certificate: %v", err)
	}

	agent := agentClient(t, cert)
	hb, err := agent.Heartbeat(ctx, heartbeat())
	if err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	if hb.GetHealth() != agentv1.HealthState_HEALTH_STATE_HEALTHY || hb.GetAdminState() != agentv1.AdminState_ADMIN_STATE_DISABLED {
		t.Fatalf("heartbeat response: %v", hb)
	}
	got := must(t, call(t, "GET", "/api/v1/admin/nodes/"+nodeID, access, nil), 200, "").data()
	if got["health"] != "healthy" || got["enrolment_status"] != "enrolled" || got["latest_heartbeat"] == nil || got["agent_version"] != "0.1.0" {
		t.Fatalf("node after heartbeat: %v", got)
	}
	must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enable", access, nil), 200, "")
	if hb, err := agent.Heartbeat(ctx, heartbeat()); err != nil || hb.GetAdminState() != agentv1.AdminState_ADMIN_STATE_ENABLED {
		t.Fatalf("heartbeat after enable: %v %v", hb, err)
	}

	// Revocation takes effect on the open connection.
	certs := must(t, call(t, "GET", "/api/v1/admin/nodes/"+nodeID+"/certificates", access, nil), 200, "").body["data"].([]any)
	if len(certs) != 1 {
		t.Fatalf("certificates: %v", certs)
	}
	certID := certs[0].(map[string]any)["id"].(string)
	must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/certificates/"+certID+"/revoke", access, nil), 200, "")
	if _, err := agent.Heartbeat(ctx, heartbeat()); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("heartbeat with a revoked certificate: %v", err)
	}

	// Re-enrolment with a new token restores access.
	token2 := must(t, call(t, "POST", "/api/v1/admin/nodes/"+nodeID+"/enrolment-token", access, nil), 201, "").data()["token"].(string)
	_, cert2 := enrol(t, ctx, token2)
	if _, err := agentClient(t, cert2).Heartbeat(ctx, heartbeat()); err != nil {
		t.Fatalf("heartbeat after re-enrolment: %v", err)
	}
	if hist := must(t, call(t, "GET", "/api/v1/admin/nodes/"+nodeID+"/heartbeats?limit=10", access, nil), 200, "").body["data"].([]any); len(hist) != 3 {
		t.Fatalf("heartbeat history: %d", len(hist))
	}
}
