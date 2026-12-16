package nodes_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/nodes"
	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/pki"
	"github.com/rtlbd/routevpn-core/internal/provisioning"
	"github.com/rtlbd/routevpn-core/internal/users"
)

func ptr[T any](v T) *T { return &v }

type fixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	svc     *nodes.Service
	reg     *prometheus.Registry
	ca      *pki.CA
	boss    *authctx.Principal
	support *authctx.Principal
}

func staff(t *testing.T, pool *pgxpool.Pool, role string) *authctx.Principal {
	t.Helper()
	ctx := context.Background()
	u, err := users.Create(ctx, pool, uuid.NewString()+"@example.com", "!")
	if err != nil {
		t.Fatal(err)
	}
	if err := (admin.Repository{}).GrantRole(ctx, pool, u.ID, role, nil); err != nil {
		t.Fatal(err)
	}
	perms, err := admin.Repository{}.UserPermissions(ctx, pool, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return &authctx.Principal{UserID: u.ID, Permissions: perms}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	now := time.Now()
	root, err := pki.NewRootCA("test root", now, 365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := root.NewIntermediateCA("test issuing", now, 180*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	reg := prometheus.NewRegistry()
	svc, err := nodes.NewService(pool, nodes.Options{CA: ca, MinAgentVersion: "1.0.0", Registerer: reg})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{t: t, ctx: context.Background(), pool: pool, svc: svc, reg: reg, ca: ca,
		boss: staff(t, pool, admin.RoleSuperadmin), support: staff(t, pool, admin.RoleSupport)}
}

func fields(name string) nodes.Fields {
	return nodes.Fields{
		Name: ptr(name), CountryCode: ptr("sg"), City: ptr(" Singapore "), RegionCode: ptr("SG"),
		PublicHost: ptr("SG-1.Example.NET."), VPNPort: ptr(51820), MaxPeers: ptr(500), BandwidthMbps: ptr(1000),
	}
}

func (f *fixture) node(name string) *nodes.Node {
	f.t.Helper()
	n, err := f.svc.Create(f.ctx, f.boss, fields(name))
	if err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) token(id uuid.UUID) string {
	f.t.Helper()
	tok, err := f.svc.IssueEnrolmentToken(f.ctx, f.boss, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return tok.Token
}

func newKey(t *testing.T) crypto.Signer {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func csr(t *testing.T, key crypto.Signer) []byte {
	t.Helper()
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "agent"}}, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func (f *fixture) enrol(id uuid.UUID) (*nodes.Enrolment, crypto.Signer) {
	f.t.Helper()
	key := newKey(f.t)
	e, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: f.token(id), CSR: csr(f.t, key), AgentVersion: "1.2.0"})
	if err != nil {
		f.t.Fatal(err)
	}
	return e, key
}

func (f *fixture) identity(c *x509.Certificate) *nodes.Identity {
	f.t.Helper()
	id, err := f.svc.Authenticate(f.ctx, c)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func okBeat() nodes.HeartbeatInput {
	return nodes.HeartbeatInput{AgentVersion: "1.2.0", EngineStatus: nodes.EngineOK, CPUPercent: 12.5,
		MemoryUsedBytes: 1 << 30, MemoryTotalBytes: 4 << 30, RxBytesPerSec: 1000, TxBytesPerSec: 2000, ActivePeers: 7, UptimeSeconds: 3600,
		Capabilities: []string{"engine.3xui", "engine.3xui"}}
}

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"VPN.Example.com.": "vpn.example.com", "a-b.example.io": "a-b.example.io", "203.0.113.7": "203.0.113.7",
		"2001:db8::1": "2001:db8::1", "::ffff:192.0.2.1": "192.0.2.1", " sg1.example.net ": "sg1.example.net",
	} {
		if got, ok := nodes.NormalizeHost(in); !ok || got != want {
			t.Errorf("%q: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "localhost", "-a.example.com", "a-.example.com", "a..b", "a_b.example.com",
		"0.0.0.0", "::", "224.0.0.1", "fe80::1%eth0", "[2001:db8::1]", "1.2.3", "example.123", "host:51820",
		strings.Repeat("a", 64) + ".example.com", strings.Repeat("a.", 127) + "com"} {
		if got, ok := nodes.NormalizeHost(in); ok {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestCreateUpdateStateAndAuthorization(t *testing.T) {
	f := newFixture(t)
	var ve *users.ValidationError
	if _, err := f.svc.Create(f.ctx, f.boss, nodes.Fields{}); !errors.As(err, &ve) || len(ve.Fields) != 8 || ve.Fields[0].Field != "name" {
		t.Fatalf("missing fields: %v", err)
	}
	bad := fields("x") // name too short
	bad.VPNPort, bad.MaxPeers, bad.BandwidthMbps, bad.City = ptr(0), ptr(nodes.MaxPeers+1), ptr(0), ptr("a\x00b")
	bad.CountryCode, bad.RegionCode, bad.PublicHost = ptr("SGP"), ptr("asia south"), ptr("localhost")
	if _, err := f.svc.Create(f.ctx, f.boss, bad); !errors.As(err, &ve) || len(ve.Fields) != 8 {
		t.Fatalf("invalid fields: %v", err)
	}
	if _, err := f.svc.Create(f.ctx, f.support, fields("sg-1")); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support create: %v", err)
	}

	n := f.node(" SG-1 ")
	if n.Name != "sg-1" || n.CountryCode != "SG" || n.City != "Singapore" || n.RegionCode != "sg" ||
		n.PublicHost != "sg-1.example.net" || n.AdminState != nodes.StateDisabled || n.EnrolmentStatus != nodes.EnrolmentPending ||
		n.Status.Health != nodes.HealthUnknown || n.Latest != nil || n.CreatedBy == nil || *n.CreatedBy != f.boss.UserID {
		t.Fatalf("created: %+v", n)
	}
	if _, err := f.svc.Create(f.ctx, f.boss, fields("sg-1")); !errors.Is(err, nodes.ErrNameTaken) {
		t.Fatalf("duplicate: %v", err)
	}
	other := f.node("de-1")
	if _, err := f.svc.Update(f.ctx, f.boss, other.ID, nodes.Fields{Name: ptr("sg-1")}); !errors.Is(err, nodes.ErrNameTaken) {
		t.Fatalf("rename onto existing: %v", err)
	}
	up, err := f.svc.Update(f.ctx, f.boss, other.ID, nodes.Fields{RegionCode: ptr("de-fra"), CountryCode: ptr("de"), MaxPeers: ptr(10)})
	if err != nil || up.RegionCode != "de-fra" || up.CountryCode != "DE" || up.MaxPeers != 10 || up.Name != "de-1" {
		t.Fatalf("update: %+v %v", up, err)
	}
	if _, err := f.svc.Update(f.ctx, f.boss, uuid.New(), nodes.Fields{MaxPeers: ptr(1)}); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("update unknown: %v", err)
	}

	// Listing and filters (support may read).
	all, err := f.svc.AdminList(f.ctx, f.support, nodes.Filter{})
	if err != nil || len(all) != 2 || all[0].Name != "de-1" {
		t.Fatalf("list: %d %v", len(all), err)
	}
	if got, _ := f.svc.AdminList(f.ctx, f.support, nodes.Filter{RegionCode: " SG "}); len(got) != 1 || got[0].ID != n.ID {
		t.Fatalf("region filter: %v", got)
	}
	if _, err := f.svc.AdminList(f.ctx, f.support, nodes.Filter{Health: "sick"}); !errors.As(err, &ve) {
		t.Fatalf("bad filter: %v", err)
	}
	if _, err := f.svc.AdminList(f.ctx, &authctx.Principal{UserID: uuid.New()}, nodes.Filter{}); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("customer list: %v", err)
	}

	// Administrative state.
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateEnabled, nil); !errors.Is(err, nodes.ErrNotEnrolled) {
		t.Fatalf("enable before enrolment: %v", err)
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, "broken", nil); !errors.As(err, &ve) {
		t.Fatalf("unknown state: %v", err)
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateMaintenance, ptr(strings.Repeat("x", 501))); !errors.As(err, &ve) {
		t.Fatalf("long reason: %v", err)
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.support, n.ID, nodes.StateMaintenance, nil); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support state: %v", err)
	}
	m, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateMaintenance, ptr(" kernel upgrade "))
	if err != nil || m.AdminState != nodes.StateMaintenance || m.AdminStateReason == nil || *m.AdminStateReason != "kernel upgrade" {
		t.Fatalf("maintenance: %+v %v", m, err)
	}
	if _, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateMaintenance, nil); err != nil {
		t.Fatalf("same state: %v", err)
	}
	f.enrol(n.ID)
	if e, err := f.svc.SetAdminState(f.ctx, f.boss, n.ID, nodes.StateEnabled, nil); err != nil || e.AdminState != nodes.StateEnabled || e.AdminStateReason != nil {
		t.Fatalf("enable after enrolment: %+v %v", e, err)
	}
	if got := f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_state_changed'`); got != 2 {
		t.Fatalf("state audits: %d", got)
	}
	if got := f.count(`SELECT count(*) FROM audit_logs WHERE action IN ('admin.node_created', 'admin.node_updated')`); got != 3 {
		t.Fatalf("create/update audits: %d", got)
	}
}

func TestEnrolmentTokens(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	if _, err := f.svc.IssueEnrolmentToken(f.ctx, f.support, n.ID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support token: %v", err)
	}
	if _, err := f.svc.IssueEnrolmentToken(f.ctx, f.boss, uuid.New()); !errors.Is(err, nodes.ErrNotFound) {
		t.Fatalf("unknown node: %v", err)
	}
	tok, err := f.svc.IssueEnrolmentToken(f.ctx, f.boss, n.ID)
	if err != nil || !strings.HasPrefix(tok.Token, "rvn_enrol_") || len(tok.Token) != 53 ||
		time.Until(tok.ExpiresAt) < 59*time.Minute || time.Until(tok.ExpiresAt) > 61*time.Minute {
		t.Fatalf("token: %+v %v", tok, err)
	}
	if f.count(`SELECT count(*) FROM vpn_node_enrolment_tokens WHERE token_hash = sha256(convert_to($1, 'UTF8'))`, tok.Token) != 1 {
		t.Fatal("token not stored as its SHA-256")
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE metadata::text LIKE '%' || $1 || '%'`, tok.Token[10:30]) != 0 {
		t.Fatal("token leaked into the audit log")
	}
	in := func(token string) nodes.RegisterInput {
		return nodes.RegisterInput{Token: token, CSR: csr(t, newKey(t)), AgentVersion: "1.0.0"}
	}

	// Failures that do not consume the token.
	if _, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: tok.Token, CSR: []byte("junk"), AgentVersion: "1.0.0"}); !errors.Is(err, nodes.ErrInvalidCSR) {
		t.Fatalf("bad csr: %v", err)
	}
	old := in(tok.Token)
	old.AgentVersion = "0.9.9"
	if _, err := f.svc.Register(f.ctx, old); !errors.Is(err, nodes.ErrAgentTooOld) {
		t.Fatalf("old agent: %v", err)
	}
	pre := in(tok.Token)
	pre.AgentVersion = "1.0.0-rc.1"
	if _, err := f.svc.Register(f.ctx, pre); !errors.Is(err, nodes.ErrAgentTooOld) {
		t.Fatalf("pre-release of the minimum: %v", err)
	}
	badCaps := in(tok.Token)
	badCaps.Capabilities = []string{"Engine 3xui"}
	if _, err := f.svc.Register(f.ctx, badCaps); !errors.Is(err, nodes.ErrInvalidAgent) {
		t.Fatalf("bad capability: %v", err)
	}
	for _, bogus := range []string{"", "rvn_enrol_short", tok.Token + "x", "rvn_enrol_" + strings.Repeat("A", 43)} {
		if _, err := f.svc.Register(f.ctx, in(bogus)); !errors.Is(err, nodes.ErrInvalidToken) {
			t.Fatalf("bogus token %q: %v", bogus, err)
		}
	}

	// A new token revokes the previous one.
	tok2, err := f.svc.IssueEnrolmentToken(f.ctx, f.boss, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Register(f.ctx, in(tok.Token)); !errors.Is(err, nodes.ErrInvalidToken) {
		t.Fatalf("revoked token: %v", err)
	}
	e, err := f.svc.Register(f.ctx, in(tok2.Token))
	if err != nil || e.NodeID != n.ID {
		t.Fatalf("register: %+v %v", e, err)
	}
	if got, _ := pki.NodeIDFromCert(e.Cert.Cert); got != n.ID || len(e.Cert.Chain) != 1 {
		t.Fatalf("certificate: %v %d", got, len(e.Cert.Chain))
	}
	// Single use.
	if _, err := f.svc.Register(f.ctx, in(tok2.Token)); !errors.Is(err, nodes.ErrInvalidToken) {
		t.Fatalf("reuse: %v", err)
	}
	// Expired.
	n2 := f.node("sg-2")
	tok3 := f.token(n2.ID)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_enrolment_tokens SET created_at = now() - interval '2 hours',
		expires_at = now() - interval '1 second' WHERE node_id = $1`, n2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Register(f.ctx, in(tok3)); !errors.Is(err, nodes.ErrInvalidToken) {
		t.Fatalf("expired: %v", err)
	}
	rows, err := f.pool.Query(f.ctx, `SELECT metadata->>'reason' FROM audit_logs WHERE action = 'nodes.enrolment_rejected' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for rows.Next() {
		var r string
		_ = rows.Scan(&r)
		reasons = append(reasons, r)
	}
	rows.Close()
	if strings.Join(reasons, ",") != "revoked,used,expired" {
		t.Fatalf("rejection audits: %v", reasons)
	}
	if got := metric(t, f.reg, "routevpn_node_events_total", map[string]string{"event": "enrolment_rejected"}); got != 7 {
		t.Fatalf("rejection metric: %v", got)
	}
	got, _ := f.svc.AdminGet(f.ctx, f.support, n.ID)
	if got.EnrolmentStatus != nodes.EnrolmentEnrolled || got.EnrolledAt == nil || got.Status.AgentVersion == nil || *got.Status.AgentVersion != "1.0.0" {
		t.Fatalf("enrolled node: %+v", got)
	}

	// A key is never accepted twice, not even for another node; the
	// failed attempt leaves its token usable.
	key := newKey(t)
	n3, n4 := f.node("sg-3"), f.node("sg-4")
	if _, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: f.token(n3.ID), CSR: csr(t, key), AgentVersion: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	tok4 := f.token(n4.ID)
	if _, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: tok4, CSR: csr(t, key), AgentVersion: "1.0.0"}); !errors.Is(err, nodes.ErrKeyReused) {
		t.Fatalf("key reuse: %v", err)
	}
	if _, err := f.svc.Register(f.ctx, in(tok4)); err != nil {
		t.Fatalf("token after failed attempt: %v", err)
	}
}

// metric returns the value of the counter or gauge name with exactly the
// given labels (0 when absent).
func metric(t *testing.T, reg *prometheus.Registry, name string, want map[string]string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
		for _, m := range mf.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			match := len(labels) == len(want)
			for k, v := range want {
				match = match && labels[k] == v
			}
			if match {
				return m.GetCounter().GetValue() + m.GetGauge().GetValue()
			}
		}
	}
	return 0
}

func TestConcurrentRegistrationUsesTokenOnce(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	tok := f.token(n.ID)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, invalid := 0, 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: tok, CSR: csr(t, newKey(t)), AgentVersion: "1.0.0"})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, nodes.ErrInvalidToken):
				invalid++
			default:
				t.Errorf("unexpected: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 1 || invalid != 7 {
		t.Fatalf("ok=%d invalid=%d", ok, invalid)
	}
	if f.count(`SELECT count(*) FROM vpn_node_certificates WHERE node_id = $1`, n.ID) != 1 {
		t.Fatal("more than one certificate issued")
	}
}

func TestAuthenticateRenewAndRevoke(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	if id.NodeID != n.ID || !id.RenewAfter().After(time.Now()) {
		t.Fatalf("identity: %+v", id)
	}

	authErr := func(c *x509.Certificate, reason string) {
		t.Helper()
		_, err := f.svc.Authenticate(f.ctx, c)
		var ae *nodes.AuthError
		if !errors.As(err, &ae) || ae.Reason != reason {
			t.Fatalf("want %s, got %v", reason, err)
		}
	}
	// A certificate from the right CA that this service never recorded.
	csrParsed, _ := pki.ParseCSR(csr(t, newKey(t)))
	stray, err := f.ca.IssueNodeCertificate(csrParsed, n.ID, time.Now(), 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	authErr(stray.Cert, nodes.AuthUnknownCertificate)
	authErr(&x509.Certificate{Raw: []byte("x")}, nodes.AuthNoIdentity)

	// A recorded certificate whose SAN names another node is refused and audited.
	other := f.node("sg-2")
	forged, _ := f.ca.IssueNodeCertificate(csrParsed, other.ID, time.Now(), 24*time.Hour)
	fp, spki := pki.CertFingerprint(forged.Cert.Raw), pki.SPKIFingerprint(forged.Cert)
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO vpn_node_certificates (node_id, serial, fingerprint, spki_fingerprint, issuer, not_before, not_after, issued_via)
		VALUES ($1, 'abc', $2, $3, 'x', now() - interval '1 hour', now() + interval '1 day', 'enrolment')`, n.ID, fp[:], spki[:]); err != nil {
		t.Fatal(err)
	}
	authErr(forged.Cert, nodes.AuthIdentityMismatch)
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'nodes.identity_mismatch'`) != 1 {
		t.Fatal("mismatch not audited")
	}

	// Renewal: too early, then after half the lifetime.
	if _, err := f.svc.Renew(f.ctx, id, csr(t, newKey(t))); !errors.Is(err, nodes.ErrRenewalTooEarly) {
		t.Fatalf("early renewal: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_certificates SET not_before = now() - interval '20 days',
		not_after = now() + interval '10 days' WHERE id = $1`, id.CertificateID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Renew(f.ctx, id, csr(t, newKey(t))); err != nil {
		t.Fatalf("renewal: %v", err)
	}
	certs, err := f.svc.AdminCertificates(f.ctx, f.support, n.ID)
	if err != nil || len(certs) != 3 { // enrolment, renewal, the forged row
		t.Fatalf("certificates: %d %v", len(certs), err)
	}
	// Renewing again revokes the previous renewal (superseded) but keeps the
	// presented certificate valid.
	second, err := f.svc.Renew(f.ctx, id, csr(t, newKey(t)))
	if err != nil {
		t.Fatal(err)
	}
	if f.count(`SELECT count(*) FROM vpn_node_certificates WHERE node_id = $1 AND revoked_reason = 'superseded'`, n.ID) != 2 {
		t.Fatal("superseded certificates not revoked")
	}
	f.identity(e.Cert.Cert)
	newID := f.identity(second.Cert)
	if newID.NodeID != n.ID || newID.CertificateID == id.CertificateID {
		t.Fatalf("renewed identity: %+v", newID)
	}
	// A renewal must use a new key.
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_certificates SET not_before = now() - interval '20 days',
		not_after = now() + interval '10 days' WHERE id = $1`, newID.CertificateID); err != nil {
		t.Fatal(err)
	}
	k := newKey(t)
	third, err := f.svc.Renew(f.ctx, newID, csr(t, k))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_certificates SET not_before = now() - interval '20 days',
		not_after = now() + interval '10 days' WHERE id = $1`, newID.CertificateID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Renew(f.ctx, newID, csr(t, k)); !errors.Is(err, nodes.ErrKeyReused) {
		t.Fatalf("renewal key reuse: %v", err)
	}

	// Admin revocation takes effect on the next call.
	if _, err := f.svc.RevokeCertificate(f.ctx, f.support, n.ID, newID.CertificateID); !errors.Is(err, nodes.ErrForbidden) {
		t.Fatalf("support revoke: %v", err)
	}
	if _, err := f.svc.RevokeCertificate(f.ctx, f.boss, other.ID, newID.CertificateID); !errors.Is(err, nodes.ErrCertificateNotFound) {
		t.Fatalf("revoke via the wrong node: %v", err)
	}
	c, err := f.svc.RevokeCertificate(f.ctx, f.boss, n.ID, newID.CertificateID)
	if err != nil || c.RevokedAt == nil || *c.RevokedReason != "admin" || *c.RevokedBy != f.boss.UserID {
		t.Fatalf("revoke: %+v %v", c, err)
	}
	if _, err := f.svc.RevokeCertificate(f.ctx, f.boss, n.ID, newID.CertificateID); err != nil {
		t.Fatalf("revoke twice: %v", err)
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'admin.node_certificate_revoked'`) != 1 {
		t.Fatal("revocation audit count")
	}
	authErr(second.Cert, nodes.AuthRevoked)
	if _, err := f.svc.Renew(f.ctx, newID, csr(t, newKey(t))); err == nil {
		t.Fatal("revoked certificate renewed")
	}
	// Expired (as recorded) is refused even if TLS let it through.
	thirdID := f.identity(third.Cert)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_certificates SET not_after = now() - interval '1 second',
		not_before = now() - interval '2 days' WHERE id = $1`, thirdID.CertificateID); err != nil {
		t.Fatal(err)
	}
	authErr(third.Cert, nodes.AuthExpired)
}

func TestReEnrolment(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	first, _ := f.enrol(n.ID)
	id := f.identity(first.Cert.Cert)
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	second, _ := f.enrol(n.ID)
	var ae *nodes.AuthError
	if _, err := f.svc.Authenticate(f.ctx, first.Cert.Cert); !errors.As(err, &ae) || ae.Reason != nodes.AuthRevoked {
		t.Fatalf("old certificate after re-enrolment: %v", err)
	}
	f.identity(second.Cert.Cert)
	got, _ := f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Status.Health != nodes.HealthUnknown || got.Status.LastHeartbeatAt != nil || got.Status.ConsecutiveOK != 0 {
		t.Fatalf("status after re-enrolment: %+v", got.Status)
	}
	if f.count(`SELECT count(*) FROM jobs WHERE kind = $1 AND queue = $2 AND payload->>'reason' = $3 AND payload->>'node_id' = $4`,
		provisioning.KindReconcileNode, provisioning.Queue, provisioning.ReconcileNodeReEnrolled, n.ID.String()) != 1 {
		t.Fatal("reconcile job not queued on re-enrolment")
	}
	if f.count(`SELECT count(*) FROM audit_logs WHERE action = 'nodes.enrolled' AND (metadata->>'re_enrolment')::boolean`) != 1 {
		t.Fatal("re-enrolment audit")
	}
}

func TestHeartbeatHealthMachine(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	beat := func(status nodes.EngineStatus) *nodes.HeartbeatResult {
		t.Helper()
		in := okBeat()
		in.EngineStatus = status
		if status != nodes.EngineOK {
			in.EngineMessage = " panel unreachable "
		}
		r, err := f.svc.Heartbeat(f.ctx, id, in)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := beat(nodes.EngineOK)
	if r.Health != nodes.HealthHealthy || r.AdminState != nodes.StateDisabled || !r.RenewAfter.Equal(id.RenewAfter()) {
		t.Fatalf("first heartbeat: %+v", r)
	}
	if r := beat(nodes.EngineDegraded); r.Health != nodes.HealthUnhealthy {
		t.Fatalf("degraded: %+v", r)
	}
	got, _ := f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Status.HealthReason == nil || *got.Status.HealthReason != nodes.ReasonEngineDegraded || got.Latest == nil ||
		got.Latest.EngineStatus != nodes.EngineDegraded || *got.Latest.EngineMessage != "panel unreachable" ||
		got.Latest.ActivePeers != 7 || got.Latest.CPUPercent != 12.5 ||
		len(got.Status.Capabilities) != 1 || got.Status.Capabilities[0] != "engine.3xui" {
		t.Fatalf("status: %+v latest %+v", got.Status, got.Latest)
	}
	for i := 1; i < nodes.RecoveryHeartbeats; i++ {
		if r := beat(nodes.EngineOK); r.Health != nodes.HealthUnhealthy {
			t.Fatalf("recovered after %d good heartbeats", i)
		}
	}
	reconciles := `SELECT count(*) FROM jobs WHERE kind = 'vpn.reconcile_node' AND payload->>'reason' = 'node_recovered'`
	if f.count(reconciles) != 0 {
		t.Fatal("reconcile queued before recovery")
	}
	if r := beat(nodes.EngineOK); r.Health != nodes.HealthHealthy {
		t.Fatalf("not recovered: %+v", r)
	}
	if f.count(reconciles) != 1 {
		t.Fatal("recovery did not queue a reconcile job")
	}
	if r := beat(nodes.EngineDown); r.Health != nodes.HealthUnhealthy {
		t.Fatal("down")
	}

	// Invalid heartbeats.
	for name, mutate := range map[string]func(*nodes.HeartbeatInput){
		"no status":    func(h *nodes.HeartbeatInput) { h.EngineStatus = "" },
		"cpu":          func(h *nodes.HeartbeatInput) { h.CPUPercent = 101 },
		"cpu nan":      func(h *nodes.HeartbeatInput) { h.CPUPercent = math.NaN() },
		"memory":       func(h *nodes.HeartbeatInput) { h.MemoryUsedBytes = h.MemoryTotalBytes + 1 },
		"overflow":     func(h *nodes.HeartbeatInput) { h.RxBytesPerSec = math.MaxUint64 },
		"message":      func(h *nodes.HeartbeatInput) { h.EngineMessage = strings.Repeat("x", 201) },
		"control":      func(h *nodes.HeartbeatInput) { h.EngineMessage = "a\nb" },
		"version":      func(h *nodes.HeartbeatInput) { h.AgentVersion = "v1" },
		"old version":  func(h *nodes.HeartbeatInput) { h.AgentVersion = "0.1.0" },
		"capabilities": func(h *nodes.HeartbeatInput) { h.Capabilities = []string{"UPPER"} },
	} {
		in := okBeat()
		mutate(&in)
		if _, err := f.svc.Heartbeat(f.ctx, id, in); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	// Missed heartbeats: the sweep marks the node unhealthy once.
	if r := beat(nodes.EngineOK); r.Health != nodes.HealthUnhealthy {
		t.Fatal("one good heartbeat must not recover")
	}
	f.backdate(n.ID, nodes.HeartbeatTimeout+time.Second)
	if c, err := f.svc.Sweep(f.ctx); err != nil || c != 0 {
		// Already unhealthy (engine_down): only the recovery count resets.
		t.Fatalf("sweep of an unhealthy node: %d %v", c, err)
	}
	got, _ = f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Status.ConsecutiveOK != 0 || *got.Status.HealthReason != nodes.ReasonEngineDown {
		t.Fatalf("after sweep: %+v", got.Status)
	}
	for range nodes.RecoveryHeartbeats {
		beat(nodes.EngineOK)
	}
	f.backdate(n.ID, nodes.HeartbeatTimeout+time.Second)
	if c, err := f.svc.Sweep(f.ctx); err != nil || c != 1 {
		t.Fatalf("sweep: %d %v", c, err)
	}
	if c, _ := f.svc.Sweep(f.ctx); c != 0 {
		t.Fatal("sweep is not idempotent")
	}
	got, _ = f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Status.Health != nodes.HealthUnhealthy || *got.Status.HealthReason != nodes.ReasonHeartbeatMissed {
		t.Fatalf("missed heartbeats: %+v", got.Status)
	}
	if v := metric(t, f.reg, "routevpn_nodes", map[string]string{"health": "unhealthy", "admin_state": "disabled"}); v != 1 {
		t.Fatalf("fleet gauge: %v", v)
	}
	// A node that never sent a heartbeat stays unknown.
	f.enrol(f.node("sg-2").ID)
	if _, err := f.svc.Sweep(f.ctx); err != nil {
		t.Fatal(err)
	}
	if v := metric(t, f.reg, "routevpn_nodes", map[string]string{"health": "unknown", "admin_state": "disabled"}); v != 1 {
		t.Fatalf("unknown gauge: %v", v)
	}

	// History, listing and pruning.
	hist, err := f.svc.AdminHeartbeats(f.ctx, f.support, n.ID, 5)
	if err != nil || len(hist) != 5 || hist[0].ReceivedAt.Before(hist[4].ReceivedAt) {
		t.Fatalf("history: %d %v", len(hist), err)
	}
	if _, err := f.svc.AdminHeartbeats(f.ctx, f.support, n.ID, nodes.MaxHeartbeatsListed+1); err == nil {
		t.Fatal("limit not enforced")
	}
	total := f.count(`SELECT count(*) FROM vpn_node_heartbeats`)
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_heartbeats SET received_at = now() - interval '8 days'
		WHERE id IN (SELECT id FROM vpn_node_heartbeats ORDER BY id LIMIT 3)`); err != nil {
		t.Fatal(err)
	}
	if pruned, err := f.svc.Prune(f.ctx); err != nil || pruned != 3 {
		t.Fatalf("prune: %d %v", pruned, err)
	}
	if f.count(`SELECT count(*) FROM vpn_node_heartbeats`) != total-3 {
		t.Fatal("prune removed the wrong rows")
	}
}

func (f *fixture) backdate(id uuid.UUID, d time.Duration) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, `UPDATE vpn_node_status SET last_heartbeat_at = now() - make_interval(secs => $2)
		WHERE node_id = $1`, id, d.Seconds()); err != nil {
		f.t.Fatal(err)
	}
}

// TestConcurrentHeartbeatsAndAdminWrites runs heartbeats against
// re-enrolments and admin writes on the same node. Both lock the node and
// status rows (heartbeats through their foreign-key check), so a wrong lock
// mode deadlocks (40P01).
func TestConcurrentHeartbeatsAndAdminWrites(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)

	stop := make(chan struct{})
	errs := make(chan error, 64)
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				_, err := f.svc.Heartbeat(f.ctx, id, okBeat())
				var ae *nodes.AuthError
				if err != nil && !errors.As(err, &ae) {
					errs <- err
					return
				}
			}
		}()
	}
	for i := range 6 {
		key := newKey(t)
		if _, err := f.svc.Register(f.ctx, nodes.RegisterInput{Token: f.token(n.ID), CSR: csr(t, key), AgentVersion: "1.2.0"}); err != nil {
			t.Errorf("re-enrolment %d: %v", i, err)
		}
		if _, err := f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{MaxPeers: ptr(100 + i)}); err != nil {
			t.Errorf("update %d: %v", i, err)
		}
	}
	close(stop)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("heartbeat: %v", err)
	}
	// The old certificate was revoked by the first re-enrolment: heartbeats
	// that waited on the lock must not have marked the reset node healthy.
	got, _ := f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Status.Health != nodes.HealthUnknown || got.Status.LastHeartbeatAt != nil {
		t.Fatalf("a heartbeat from a revoked certificate changed the status: %+v", got.Status)
	}
}

func TestNewServiceValidatesOptions(t *testing.T) {
	root, err := pki.NewRootCA("root", time.Now(), 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	long, err := root.NewIntermediateCA(strings.Repeat("x", 600), time.Now(), 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]nodes.Options{
		"issuer subject too long": {CA: long},
		"ttl too short":           {CertificateTTL: time.Hour},
		"ttl too long":            {CertificateTTL: 91 * 24 * time.Hour},
		"bad min version":         {MinAgentVersion: "v1"},
	} {
		if _, err := nodes.NewService(nil, o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestHeartbeatStoresEngine(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	key := make([]byte, 32)
	key[0] = 7
	report := func() *nodes.EngineReport {
		return &nodes.EngineReport{Kind: nodes.EngineAmneziaWG, ServerPublicKey: key, ListenPort: 51820, IPv4Subnet: "10.8.1.0/24",
			Params: map[string]string{"Jc": "04", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35", "I1": "<r 32>"}}
	}
	in := okBeat()
	in.Engine = report()
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	eng := got.Engine
	if eng == nil || eng.Kind != nodes.EngineAmneziaWG || eng.ListenPort != 51820 || eng.IPv4Subnet.String() != "10.8.1.0/24" ||
		eng.ServerPublicKey[0] != 7 || len(eng.Params) != 6 || eng.Params[0] != (nodes.EngineParam{Key: "Jc", Value: "4"}) ||
		eng.Params[5] != (nodes.EngineParam{Key: "I1", Value: "<r 32>"}) {
		t.Fatalf("engine: %+v", eng)
	}
	if direct, err := nodes.GetEngine(f.ctx, f.pool, n.ID, nodes.DefaultEngineID); err != nil || direct == nil || direct.IPv4Subnet != eng.IPv4Subnet {
		t.Fatalf("GetEngine: %+v %v", direct, err)
	}

	// An invalid engine rejects the whole heartbeat and keeps the stored one.
	beats := f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, n.ID)
	bad := okBeat()
	bad.Engine = report()
	bad.Engine.Params["S2"] = "71" // S1+56
	bad.Engine.ListenPort = 51999
	if _, err := f.svc.Heartbeat(f.ctx, id, bad); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
		t.Fatalf("invalid engine: %v", err)
	}
	if f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, n.ID) != beats ||
		f.count(`SELECT listen_port FROM vpn_node_engines WHERE node_id = $1`, n.ID) != 51820 {
		t.Fatal("rejected heartbeat was recorded")
	}

	// A new report replaces the old one; a heartbeat without one keeps it.
	in.Engine = report()
	in.Engine.ListenPort = 443
	in.Engine.IPv4Subnet = "10.9.0.0/16"
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.AdminGet(f.ctx, f.boss, n.ID); got.Engine == nil || got.Engine.ListenPort != 443 || got.Engine.IPv4Subnet.String() != "10.9.0.0/16" {
		t.Fatalf("engine after update: %+v", got.Engine)
	}

	// The AmneziaWG 3.1 fields are stored and read back in configuration
	// order (the key is random so that none is checked in).
	hpk := make([]byte, 32)
	if _, err := rand.Read(hpk); err != nil {
		t.Fatal(err)
	}
	in.Engine = report()
	maps.Copy(in.Engine.Params, map[string]string{"S1": "40", "S2": "77", "S3": "30", "S4": "16",
		"HeaderProtectionKey": base64.StdEncoding.EncodeToString(hpk), "ContentPaddingAddition": "12-40",
		"RekeyAfterTime": "110-130", "RekeyTimeout": "4-6", "RejectAfterTime": "170-220",
		"KeepaliveTimeout": "9-14", "MaxHandshakeAttempts": "18-30", "RandomTrailers": "on", "DisableCookies": "off"})
	if _, err := f.svc.Heartbeat(f.ctx, id, in); err != nil {
		t.Fatal(err)
	}
	stored, err := nodes.GetEngine(f.ctx, f.pool, n.ID, nodes.DefaultEngineID)
	if err != nil || stored == nil {
		t.Fatalf("GetEngine: %v", err)
	}
	var keys []string
	for _, p := range stored.Params {
		keys = append(keys, p.Key)
	}
	if got := strings.Join(keys, " "); got != "Jc Jmin Jmax S1 S2 S3 S4 I1 HeaderProtectionKey ContentPaddingAddition "+
		"RekeyAfterTime RekeyTimeout RejectAfterTime KeepaliveTimeout MaxHandshakeAttempts RandomTrailers" {
		t.Fatalf("stored 3.1 params: %v", stored.Params)
	}

	// The Agent's sealing key (ADR-0035): required with engine_settings.v1,
	// 32 bytes, stored with the status.
	sealing := okBeat()
	sealing.Capabilities = append(sealing.Capabilities, nodes.CapabilityEngineSettings)
	if _, err := f.svc.Heartbeat(f.ctx, id, sealing); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
		t.Fatalf("capability without a sealing key: %v", err)
	}
	sealing.SealingPublicKey = make([]byte, 31)
	if _, err := f.svc.Heartbeat(f.ctx, id, sealing); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
		t.Fatalf("short sealing key: %v", err)
	}
	sealing.SealingPublicKey = make([]byte, 32)
	sealing.SealingPublicKey[0] = 9
	if _, err := f.svc.Heartbeat(f.ctx, id, sealing); err != nil {
		t.Fatal(err)
	}
	if f.count(`SELECT get_byte(sealing_public_key, 0) FROM vpn_node_status WHERE node_id = $1`, n.ID) != 9 {
		t.Fatal("sealing key not stored")
	}
	// A heartbeat without it (an older Agent again) clears it.
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	if f.count(`SELECT count(*) FROM vpn_node_status WHERE node_id = $1 AND sealing_public_key IS NULL`, n.ID) != 1 {
		t.Fatal("sealing key kept without the capability")
	}
}

// The node's latency: the Agent reports how long its previous heartbeat
// took; the Core stores it in milliseconds and shows it with the latest
// heartbeat and the history. Older Agents report none.
func TestHeartbeatStoresRoundTrip(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-1")
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	latest := func() *int {
		t.Helper()
		got, err := f.svc.AdminGet(f.ctx, f.boss, n.ID)
		if err != nil || got.Latest == nil {
			t.Fatalf("AdminGet: %+v %v", got, err)
		}
		return got.Latest.RoundTripMs
	}

	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	if rt := latest(); rt != nil {
		t.Fatalf("round trip without a report: %d", *rt)
	}

	beat := func(d time.Duration) nodes.HeartbeatInput {
		in := okBeat()
		in.RoundTrip = &d
		return in
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, beat(185*time.Millisecond+600*time.Microsecond)); err != nil {
		t.Fatal(err)
	}
	if rt := latest(); rt == nil || *rt != 186 {
		t.Fatalf("round trip: %v", rt)
	}
	// The bounds are accepted.
	for _, d := range []time.Duration{0, nodes.MaxRoundTrip} {
		if _, err := f.svc.Heartbeat(f.ctx, id, beat(d)); err != nil {
			t.Fatalf("%v: %v", d, err)
		}
	}
	if rt := latest(); rt == nil || *rt != 60000 {
		t.Fatalf("round trip at the bound: %v", rt)
	}

	// Out of range rejects the whole heartbeat.
	beats := f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, n.ID)
	for _, d := range []time.Duration{-time.Millisecond, nodes.MaxRoundTrip + time.Millisecond} {
		if _, err := f.svc.Heartbeat(f.ctx, id, beat(d)); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
			t.Fatalf("%v: %v", d, err)
		}
	}
	if f.count(`SELECT count(*) FROM vpn_node_heartbeats WHERE node_id = $1`, n.ID) != beats {
		t.Fatal("rejected heartbeat was recorded")
	}

	// The history, newest first.
	hist, err := f.svc.AdminHeartbeats(f.ctx, f.boss, n.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hist {
		if h.RoundTripMs == nil {
			got = append(got, "-")
		} else {
			got = append(got, strconv.Itoa(*h.RoundTripMs))
		}
	}
	if strings.Join(got, " ") != "60000 0 186 -" {
		t.Fatalf("history: %v", got)
	}
}

// The provisioning package cannot import nodes (nodes imports it), so it
// keeps its own copies of these constants.
func TestEngineConstantsMatchProvisioning(t *testing.T) {
	if provisioning.CapabilityEngines != nodes.CapabilityEngines || provisioning.DefaultEngineID != nodes.DefaultEngineID {
		t.Fatal("provisioning's engine constants differ from nodes'")
	}
}

func TestHeartbeatEngineSetsAndTiers(t *testing.T) {
	f := newFixture(t)
	n := f.node("sg-multi")
	if len(n.Tiers) != 1 || n.Tiers[0] != nodes.DefaultTier {
		t.Fatalf("default tiers: %v", n.Tiers)
	}
	e, _ := f.enrol(n.ID)
	id := f.identity(e.Cert.Cert)
	eng := func(engineID string, port uint32, v4, v6 string) nodes.EngineReport {
		key := make([]byte, 32)
		key[1] = byte(port)
		return nodes.EngineReport{ID: engineID, Kind: nodes.EngineAmneziaWG, ServerPublicKey: key, ListenPort: port,
			IPv4Subnet: v4, IPv6Subnet: v6, Params: map[string]string{"Jc": "4", "Jmin": "40", "Jmax": "70", "S1": "15", "S2": "35"}}
	}
	multi := func(es ...nodes.EngineReport) nodes.HeartbeatInput {
		in := okBeat()
		in.Capabilities = append(in.Capabilities, nodes.CapabilityEngines)
		in.Engines = es
		return in
	}

	// Without engines.v1, neither a list nor a named engine is accepted.
	noCap := okBeat()
	noCap.Engines = []nodes.EngineReport{eng("default", 51820, "10.8.1.0/24", "")}
	if _, err := f.svc.Heartbeat(f.ctx, id, noCap); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
		t.Fatalf("engines without capability: %v", err)
	}
	named := okBeat()
	one := eng("alt", 51820, "10.8.1.0/24", "")
	named.Engine = &one
	if _, err := f.svc.Heartbeat(f.ctx, id, named); !errors.Is(err, nodes.ErrInvalidHeartbeat) {
		t.Fatalf("named engine without capability: %v", err)
	}

	// Invalid sets are refused as a whole, each for its own reason.
	many := make([]nodes.EngineReport, nodes.MaxEngines+1)
	for i := range many {
		many[i] = eng(fmt.Sprintf("e%d", i), uint32(51000+i), fmt.Sprintf("10.%d.0.0/24", 100+i), "")
	}
	for name, c := range map[string]struct {
		in   nodes.HeartbeatInput
		want string
	}{
		"duplicate id":      {multi(eng("a", 51820, "10.8.1.0/24", ""), eng("a", 51821, "10.8.2.0/24", "")), "reported twice"},
		"duplicate port":    {multi(eng("a", 51820, "10.8.1.0/24", ""), eng("b", 51820, "10.8.2.0/24", "")), "used by two engines"},
		"overlapping v4":    {multi(eng("a", 51820, "10.8.0.0/16", ""), eng("b", 51821, "10.8.2.0/24", "")), "overlap"},
		"overlapping v6":    {multi(eng("a", 51820, "10.8.1.0/24", "fd00::/64"), eng("b", 51821, "10.8.2.0/24", "fd00::/120")), "overlap"},
		"v6 host bits":      {multi(eng("a", 51820, "10.8.1.0/24", "fd00::5/64")), "ipv6_subnet"},
		"v6 too large":      {multi(eng("a", 51820, "10.8.1.0/24", "fd00::/48")), "ipv6_subnet"},
		"v6 /128":           {multi(eng("a", 51820, "10.8.1.0/24", "fd00::/128")), "ipv6_subnet"},
		"v4 as v6":          {multi(eng("a", 51820, "10.8.1.0/24", "10.9.0.0/24")), "ipv6_subnet"},
		"mapped v6 address": {multi(eng("a", 51820, "10.8.1.0/24", "::ffff:10.0.0.0/120")), "ipv6_subnet"},
		"bad engine id":     {multi(eng("Alt!", 51820, "10.8.1.0/24", "")), "engine_id must be"},
		"v6 without v4":     {multi(eng("a", 51820, "", "fd00::/64")), "ipv4_subnet"},
		"too many engines":  {multi(many...), "at most"},
	} {
		_, err := f.svc.Heartbeat(f.ctx, id, c.in)
		if !errors.Is(err, nodes.ErrInvalidHeartbeat) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v (want %q)", name, err, c.want)
		}
	}
	if f.count(`SELECT count(*) FROM vpn_node_engines WHERE node_id = $1`, n.ID) != 0 {
		t.Fatal("a refused engine set was stored")
	}

	// A valid set is stored; an engine missing from a later set is
	// withdrawn, and coming back un-withdraws it. Two engines may swap
	// ports in one heartbeat.
	if _, err := f.svc.Heartbeat(f.ctx, id, multi(eng("default", 51820, "10.8.1.0/24", "fd86:ea04:1115::/64"),
		eng("alt", 51821, "10.9.0.0/24", "fd00:9::/64"))); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if err != nil || len(got.Engines) != 2 || got.Engine == nil || got.Engine.ID != "default" ||
		got.Engine.IPv6Subnet.String() != "fd86:ea04:1115::/64" || got.Engines[0].ID != "alt" || got.Engines[0].WithdrawnAt != nil {
		t.Fatalf("engines: %+v %v", got, err)
	}
	// alt has an administrator's pool, so it is kept when withdrawn.
	if _, err := f.pool.Exec(f.ctx, `INSERT INTO ip_pools (node_id, engine_id, family, cidr) VALUES ($1, 'alt', 4, '10.9.0.0/24')`, n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, multi(eng("default", 51821, "10.8.1.0/24", ""))); err != nil {
		t.Fatal(err)
	}
	got, _ = f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Engines[0].ID != "alt" || got.Engines[0].WithdrawnAt == nil || got.Engine.WithdrawnAt != nil ||
		got.Engine.ListenPort != 51821 || got.Engine.HasIPv6() {
		t.Fatalf("withdrawal: alt %+v default %+v", got.Engines[0], got.Engine)
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, multi(eng("default", 51820, "10.8.1.0/24", ""), eng("alt", 51821, "10.9.0.0/24", ""))); err != nil {
		t.Fatalf("swap ports: %v", err)
	}
	got, _ = f.svc.AdminGet(f.ctx, f.boss, n.ID)
	if got.Engines[0].WithdrawnAt != nil || got.Engines[0].ListenPort != 51821 || got.Engine.ListenPort != 51820 {
		t.Fatalf("back again: %+v %+v", got.Engines[0], got.Engine)
	}
	// "hist" is referenced only by a finished peer (its configuration and
	// history need the engine): it must survive its withdrawal too.
	if _, err := f.svc.Heartbeat(f.ctx, id, multi(eng("default", 51820, "10.8.1.0/24", ""), eng("hist", 51822, "10.7.0.0/24", ""))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(f.ctx, `
		WITH u AS (INSERT INTO users (email, password_hash) VALUES ($2, '!') RETURNING id),
		     d AS (INSERT INTO devices (user_id, name, platform) SELECT id, 'd', 'linux' FROM u RETURNING id, user_id),
		     k AS (INSERT INTO device_keys (device_id, public_key) SELECT id, decode(repeat('ab', 32), 'hex') FROM d RETURNING id, device_id)
		INSERT INTO vpn_peers (user_id, device_id, device_key_id, node_id, engine_id, pool_id, address, status, revoke_reason, revoke_requested_at, revoked_at)
		SELECT d.user_id, d.id, k.id, $1, 'hist', (SELECT id FROM ip_pools WHERE node_id = $1 AND engine_id = 'alt'), '10.9.0.9/32',
		       'revoked', 'disconnected', now(), now()
		FROM d JOIN k ON k.device_id = d.id`, n.ID, uuid.NewString()+"@example.com"); err != nil {
		t.Fatal(err)
	}
	// Withdrawn engines nothing refers to are deleted, so a node reporting
	// ever new engine ids cannot grow the table: after 20 heartbeats with 16
	// fresh ids each, only the latest set and the referenced alt and hist
	// remain.
	for round := range 20 {
		set := make([]nodes.EngineReport, nodes.MaxEngines)
		for i := range set {
			set[i] = eng(fmt.Sprintf("r%d-%d", round, i), uint32(52000+i), fmt.Sprintf("10.%d.0.0/24", 120+i), "")
		}
		if _, err := f.svc.Heartbeat(f.ctx, id, multi(set...)); err != nil {
			t.Fatal(err)
		}
	}
	if total := f.count(`SELECT count(*) FROM vpn_node_engines WHERE node_id = $1`, n.ID); total != nodes.MaxEngines+2 {
		t.Fatalf("engine rows after a flood of new ids: %d, want %d", total, nodes.MaxEngines+2)
	}
	if f.count(`SELECT count(*) FROM vpn_node_engines WHERE node_id = $1 AND engine_id = 'hist' AND withdrawn_at IS NOT NULL`, n.ID) != 1 {
		t.Fatal("a withdrawn engine with a (finished) peer was deleted")
	}
	if f.count(`SELECT count(*) FROM vpn_node_engines WHERE node_id = $1 AND engine_id = 'alt' AND withdrawn_at IS NOT NULL`, n.ID) != 1 {
		t.Fatal("a withdrawn engine with a pool was deleted")
	}
	if _, err := f.svc.Heartbeat(f.ctx, id, multi(eng("default", 51820, "10.8.1.0/24", ""), eng("alt", 51821, "10.9.0.0/24", ""))); err != nil {
		t.Fatal(err)
	}
	// A heartbeat without engines keeps them as they are.
	if _, err := f.svc.Heartbeat(f.ctx, id, okBeat()); err != nil {
		t.Fatal(err)
	}
	if f.count(`SELECT count(*) FROM vpn_node_engines WHERE node_id = $1 AND withdrawn_at IS NULL`, n.ID) != 2 {
		t.Fatal("a heartbeat without engines withdrew them")
	}
	// The list view carries the engines too, withdrawn ones included (hist).
	list, err := f.svc.AdminList(f.ctx, f.boss, nodes.Filter{})
	if err != nil || len(list) != 1 || len(list[0].Engines) != 3 {
		t.Fatalf("list engines: %v %v", list, err)
	}

	// Tiers: normalised (lower case, unique, sorted), validated, audited.
	upd, err := f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{Tiers: &[]string{" Premium", "standard", "premium"}})
	if err != nil || len(upd.Tiers) != 2 || upd.Tiers[0] != "premium" || upd.Tiers[1] != "standard" {
		t.Fatalf("tiers: %v %v", upd, err)
	}
	for name, tiers := range map[string][]string{
		"empty": {}, "bad name": {"1st"}, "too long": {strings.Repeat("a", 33)},
		"too many": strings.Split("a,b,c,d,e,f,g,h,i,j,k,l,m,n,o,p,q", ","),
	} {
		if _, err := f.svc.Update(f.ctx, f.boss, n.ID, nodes.Fields{Tiers: &tiers}); err == nil {
			t.Errorf("tiers %s accepted", name)
		}
	}
}
