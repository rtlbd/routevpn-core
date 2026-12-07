package tlsprobe_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/rtlbd/routevpn-core/internal/platform/tlsprobe"
)

type pki struct {
	roots *x509.CertPool
	ca    *x509.Certificate
	key   *ecdsa.PrivateKey
}

func newPKI(t *testing.T) pki {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test root"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(10 * 365 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return pki{roots: roots, ca: ca, key: key}
}

// serve starts a TLS listener with a leaf for dnsName valid until notAfter.
func (p pki) serve(t *testing.T, dnsName string, notAfter time.Time) (string, time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: dnsName}, DNSNames: []string{dnsName},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter.Truncate(time.Second),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_ = c.(*tls.Conn).Handshake()
				_ = c.Close()
			}()
		}
	}()
	return ln.Addr().String(), tmpl.NotAfter
}

func gauge(t *testing.T, reg *prometheus.Registry, name string) float64 {
	t.Helper()
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == name {
			return mf.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatalf("metric %s not found", name)
	return 0
}

func TestProbe(t *testing.T) {
	ctx := context.Background()
	p := newPKI(t)
	in30d := time.Now().Add(30 * 24 * time.Hour)
	addr, notAfter := p.serve(t, "edge.example", in30d)

	cases := []struct {
		name       string
		serverName string
		now        time.Time
		valid      bool
		reason     string
	}{
		{"valid", "edge.example", time.Now(), true, ""},
		{"no server name: chain only", "", time.Now(), true, ""},
		{"wrong name", "other.example", time.Now(), false, "other.example"},
		{"expired", "edge.example", in30d.Add(time.Hour), false, "expired"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			pr, err := tlsprobe.New(tlsprobe.Options{
				Addr: addr, ServerName: tc.serverName, Roots: p.roots, Registerer: reg,
				Now: func() time.Time { return tc.now },
			})
			if err != nil {
				t.Fatal(err)
			}
			r, err := pr.Probe(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if r.Valid != tc.valid || !strings.Contains(r.Reason, tc.reason) || !r.NotAfter.Equal(notAfter) {
				t.Fatalf("result %+v", r)
			}
			// The expiry is reported for an invalid certificate too.
			if got := gauge(t, reg, "routevpn_edge_certificate_expiry_timestamp_seconds"); got != float64(notAfter.Unix()) {
				t.Errorf("expiry %v, want %v", got, notAfter.Unix())
			}
			wantValid := 0.0
			if tc.valid {
				wantValid = 1
			}
			if got := gauge(t, reg, "routevpn_edge_certificate_valid"); got != wantValid {
				t.Errorf("valid %v", got)
			}
			if got := gauge(t, reg, "routevpn_edge_certificate_probe_success"); got != 1 {
				t.Errorf("success %v", got)
			}
		})
	}
}

func TestProbeUntrustedRoot(t *testing.T) {
	served, other := newPKI(t), newPKI(t)
	addr, _ := served.serve(t, "edge.example", time.Now().Add(time.Hour))
	pr, err := tlsprobe.New(tlsprobe.Options{Addr: addr, ServerName: "edge.example", Roots: other.roots})
	if err != nil {
		t.Fatal(err)
	}
	r, err := pr.Probe(context.Background())
	if err != nil || r.Valid || !strings.Contains(r.Reason, "unknown authority") {
		t.Fatalf("result %+v, err %v", r, err)
	}
}

func TestProbeFailureKeepsLastExpiry(t *testing.T) {
	p := newPKI(t)
	addr, notAfter := p.serve(t, "edge.example", time.Now().Add(time.Hour))
	reg := prometheus.NewRegistry()
	fail := false
	pr, err := tlsprobe.New(tlsprobe.Options{
		Addr: addr, Roots: p.roots, Registerer: reg, Timeout: 2 * time.Second,
		Dial: func(ctx context.Context, network, a string) (net.Conn, error) {
			if fail {
				return nil, &net.OpError{Op: "dial", Net: network, Err: net.UnknownNetworkError("refused")}
			}
			var d net.Dialer
			return d.DialContext(ctx, network, a)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pr.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	fail = true
	if _, err := pr.Probe(context.Background()); err == nil {
		t.Fatal("probe succeeded without a connection")
	}
	if got := gauge(t, reg, "routevpn_edge_certificate_probe_success"); got != 0 {
		t.Errorf("success %v", got)
	}
	if got := gauge(t, reg, "routevpn_edge_certificate_expiry_timestamp_seconds"); got != float64(notAfter.Unix()) {
		t.Errorf("expiry %v after a failed probe", got)
	}
	if n, err := testutil.GatherAndCount(reg); err != nil || n != 3 {
		t.Fatalf("series %d %v", n, err)
	}
}

func TestNewRejectsBadAddress(t *testing.T) {
	if _, err := tlsprobe.New(tlsprobe.Options{Addr: "nginx"}); err == nil {
		t.Fatal("an address without a port was accepted")
	}
}

func TestRunStopsWithContext(t *testing.T) {
	p := newPKI(t)
	addr, _ := p.serve(t, "edge.example", time.Now().Add(time.Hour))
	pr, err := tlsprobe.New(tlsprobe.Options{Addr: addr, Roots: p.roots, Interval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { pr.Run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
