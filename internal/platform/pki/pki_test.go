package pki

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type hierarchy struct {
	root, issuing *CA
	now           time.Time
}

func newHierarchy(t *testing.T) hierarchy {
	t.Helper()
	now := time.Now()
	root, err := NewRootCA("RouteVPN Test Root", now, 10*365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	issuing, err := root.NewIntermediateCA("RouteVPN Test Issuing", now, 2*365*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return hierarchy{root: root, issuing: issuing, now: now}
}

func csrFor(t *testing.T, key crypto.Signer, mutate func(*x509.CertificateRequest)) []byte {
	t.Helper()
	tmpl := &x509.CertificateRequest{Subject: pkix.Name{CommonName: "evil"}}
	if mutate != nil {
		mutate(tmpl)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, tmpl, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func ecKey(t *testing.T, c elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(c, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (h hierarchy) verify(t *testing.T, leaf *Issued, usage x509.ExtKeyUsage, dns string) error {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(h.root.Cert)
	inter := x509.NewCertPool()
	for _, d := range leaf.Chain {
		c, err := x509.ParseCertificate(d)
		if err != nil {
			t.Fatal(err)
		}
		inter.AddCert(c)
	}
	_, err := leaf.Cert.Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, KeyUsages: []x509.ExtKeyUsage{usage}, DNSName: dns})
	return err
}

func TestNodeCertificateIsDecidedByTheCore(t *testing.T) {
	h := newHierarchy(t)
	nodeID := uuid.New()
	evilURI, _ := url.Parse(NodeURIPrefix + uuid.NewString())
	der := csrFor(t, ecKey(t, elliptic.P256()), func(r *x509.CertificateRequest) {
		r.DNSNames = []string{"core.example.com"}
		r.URIs = []*url.URL{evilURI}
		r.Subject.CommonName = "admin"
	})
	csr, err := ParseCSR(der)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := h.issuing.IssueNodeCertificate(csr, nodeID, h.now, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c := issued.Cert
	if len(c.DNSNames) != 0 || len(c.URIs) != 1 || c.Subject.CommonName != "node-"+nodeID.String() || c.IsCA {
		t.Fatalf("CSR content leaked into the certificate: %v %v %q", c.DNSNames, c.URIs, c.Subject.CommonName)
	}
	if got, err := NodeIDFromCert(c); err != nil || got != nodeID {
		t.Fatalf("node id %v %v", got, err)
	}
	if len(c.ExtKeyUsage) != 1 || c.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth || c.KeyUsage != x509.KeyUsageDigitalSignature {
		t.Fatalf("usage %v %v", c.ExtKeyUsage, c.KeyUsage)
	}
	if d := c.NotAfter.Sub(h.now); d < 30*24*time.Hour-time.Minute || d > 30*24*time.Hour+time.Minute {
		t.Fatalf("lifetime %s", d)
	}
	if err := h.verify(t, issued, x509.ExtKeyUsageClientAuth, ""); err != nil {
		t.Fatalf("chain does not verify: %v", err)
	}
	// A node certificate is not a server certificate.
	if err := h.verify(t, issued, x509.ExtKeyUsageServerAuth, ""); err == nil {
		t.Fatal("node certificate verified for server auth")
	}
	if ra := RenewAfter(c); !ra.After(c.NotBefore) || !ra.Before(c.NotAfter) {
		t.Fatalf("renew after %v", ra)
	}
	if CertFingerprint(c.Raw) == (Fingerprint{}) || SPKIFingerprint(c) == CertFingerprint(c.Raw) {
		t.Fatal("fingerprints")
	}
}

func TestCSRKeyTypes(t *testing.T) {
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	for name, key := range map[string]crypto.Signer{"p256": ecKey(t, elliptic.P256()), "p384": ecKey(t, elliptic.P384()), "ed25519": edKey} {
		if _, err := ParseCSR(csrFor(t, key, nil)); err != nil {
			t.Errorf("%s rejected: %v", name, err)
		}
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCSR(csrFor(t, rsaKey, nil)); !errors.Is(err, ErrUnsupportedKey) {
		t.Errorf("rsa: %v", err)
	}
	if _, err := ParseCSR(csrFor(t, ecKey(t, elliptic.P521()), nil)); !errors.Is(err, ErrUnsupportedKey) {
		t.Errorf("p521: %v", err)
	}
	// Tampered signature, garbage and oversize input.
	der := csrFor(t, ecKey(t, elliptic.P256()), nil)
	der[len(der)-3] ^= 0xff
	if _, err := ParseCSR(der); !errors.Is(err, ErrInvalidCSR) {
		t.Errorf("tampered: %v", err)
	}
	for _, bad := range [][]byte{nil, []byte("not a csr"), make([]byte, MaxCSRBytes+1)} {
		if _, err := ParseCSR(bad); !errors.Is(err, ErrInvalidCSR) {
			t.Errorf("bad input accepted: %v", err)
		}
	}
}

func TestServerCertificate(t *testing.T) {
	h := newHierarchy(t)
	issued, key, err := h.issuing.IssueServerCertificate("nodegw", []string{"nodegw.example.com"}, []net.IP{net.ParseIP("127.0.0.1")}, h.now, 90*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !publicKeysEqual(issued.Cert.PublicKey, key.Public()) {
		t.Fatal("key mismatch")
	}
	if err := h.verify(t, issued, x509.ExtKeyUsageServerAuth, "nodegw.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := h.verify(t, issued, x509.ExtKeyUsageClientAuth, ""); err == nil {
		t.Fatal("server certificate verified for client auth")
	}
	if _, _, err := h.issuing.IssueServerCertificate("x", nil, nil, h.now, time.Hour); err == nil {
		t.Fatal("no names accepted")
	}
}

func TestIssuerLimits(t *testing.T) {
	h := newHierarchy(t)
	csr, _ := ParseCSR(csrFor(t, ecKey(t, elliptic.P256()), nil))
	// Lifetime is capped at the issuer's expiry.
	short, err := h.root.NewIntermediateCA("short", h.now, 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := short.IssueNodeCertificate(csr, uuid.New(), h.now, 30*24*time.Hour)
	if err != nil || !issued.Cert.NotAfter.Equal(short.Cert.NotAfter) {
		t.Fatalf("capped: %v %v", err, issued)
	}
	if _, err := short.IssueNodeCertificate(csr, uuid.New(), short.Cert.NotAfter.Add(-30*time.Minute), time.Hour); !errors.Is(err, ErrIssuerExpiring) {
		t.Fatalf("expiring issuer: %v", err)
	}
	// An intermediate cannot sign another CA (path length 0).
	sub, err := h.issuing.NewIntermediateCA("sub", h.now, time.Hour*24)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := sub.IssueNodeCertificate(csr, uuid.New(), h.now, time.Hour*2)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.verify(t, leaf, x509.ExtKeyUsageClientAuth, ""); err == nil {
		t.Fatal("path length constraint not enforced")
	}
}

func TestLoadIssuingCA(t *testing.T) {
	h := newHierarchy(t)
	keyPEM, err := EncodePrivateKeyPEM(h.issuing.Key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := EncodeCertificatesPEM(h.issuing.Chain...)
	ca, err := LoadIssuingCA(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	csr, _ := ParseCSR(csrFor(t, ecKey(t, elliptic.P256()), nil))
	issued, err := ca.IssueNodeCertificate(csr, uuid.New(), h.now, time.Hour*24)
	if err != nil || h.verify(t, issued, x509.ExtKeyUsageClientAuth, "") != nil {
		t.Fatalf("loaded CA cannot issue: %v", err)
	}

	rootKey, _ := EncodePrivateKeyPEM(h.root.Key)
	otherKey, _ := EncodePrivateKeyPEM(ecKey(t, elliptic.P384()))
	leafPEM := EncodeCertificatesPEM(issued.DER())
	cases := map[string][2][]byte{
		"root online":       {EncodeCertificatesPEM(h.root.Cert.Raw), rootKey},
		"key mismatch":      {certPEM, otherKey},
		"leaf as CA":        {leafPEM, keyPEM},
		"garbage cert":      {[]byte("nope"), keyPEM},
		"garbage key":       {certPEM, []byte("nope")},
		"trailing data":     {append(append([]byte{}, certPEM...), []byte("junk")...), keyPEM},
		"cert block as key": {certPEM, certPEM},
	}
	for name, c := range cases {
		if _, err := LoadIssuingCA(c[0], c[1]); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestNodeIDFromCert(t *testing.T) {
	id := uuid.New()
	mk := func(uris ...string) *x509.Certificate {
		c := &x509.Certificate{}
		for _, s := range uris {
			u, err := url.Parse(s)
			if err != nil {
				t.Fatal(err)
			}
			c.URIs = append(c.URIs, u)
		}
		return c
	}
	if got, err := NodeIDFromCert(mk(NodeURIPrefix + id.String())); err != nil || got != id {
		t.Fatal(got, err)
	}
	for _, c := range []*x509.Certificate{
		mk(),
		mk(NodeURIPrefix+id.String(), NodeURIPrefix+uuid.NewString()),
		mk("spiffe://other/node/" + id.String()),
		mk(NodeURIPrefix + strings.ToUpper(id.String())),
		mk(NodeURIPrefix + uuid.Nil.String()),
		mk(NodeURIPrefix + "not-a-uuid"),
		mk(NodeURIPrefix + id.String() + "/x"),
	} {
		if _, err := NodeIDFromCert(c); !errors.Is(err, ErrNotNodeIdentity) {
			t.Errorf("%v accepted", c.URIs)
		}
	}
}

func TestPEMRoundTripAndTrustBundle(t *testing.T) {
	h := newHierarchy(t)
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	for _, k := range []crypto.Signer{h.root.Key, edKey} {
		p, err := EncodePrivateKeyPEM(k)
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParsePrivateKeyPEM(p)
		if err != nil || !publicKeysEqual(back.Public(), k.Public()) {
			t.Fatalf("round trip: %v", err)
		}
	}
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	rsaDER, _ := x509.MarshalPKCS8PrivateKey(rsaKey)
	if _, err := ParsePrivateKeyPEM(EncodeKeyBlockForTest(rsaDER)); !errors.Is(err, ErrUnsupportedKey) {
		t.Fatalf("rsa key: %v", err)
	}
	pool, certs, err := CertPool(EncodeCertificatesPEM(h.root.Cert.Raw))
	if err != nil || pool == nil || len(certs) != 1 {
		t.Fatal(err)
	}
	csr, _ := ParseCSR(csrFor(t, ecKey(t, elliptic.P256()), nil))
	leaf, _ := h.issuing.IssueNodeCertificate(csr, uuid.New(), h.now, time.Hour*2)
	if _, _, err := CertPool(EncodeCertificatesPEM(leaf.DER())); err == nil {
		t.Fatal("leaf accepted in a trust bundle")
	}
	if _, err := ParseCertificatesPEM(nil); err == nil {
		t.Fatal("empty bundle accepted")
	}
}

// EncodeKeyBlockForTest wraps PKCS#8 DER in a PEM block.
func EncodeKeyBlockForTest(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}
