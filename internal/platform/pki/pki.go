// Package pki implements the private RouteVPN PKI for Core ↔ Agent mutual
// TLS: an offline root CA, an online issuing CA held by the node gateway,
// node client certificates and Core server certificates.
//
// Node private keys are generated on the node and never seen by the Core:
// the gateway signs certificate signing requests. The Core decides every
// field of an issued certificate; nothing in a CSR except its public key is
// copied. Design: docs/security/certificate-management.md.
package pki

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// NodeURIPrefix prefixes the URI SAN that binds a certificate to a node.
const NodeURIPrefix = "spiffe://routevpn/node/"

// Organization is the subject organisation of every certificate issued here.
const Organization = "RouteVPN"

// backdate tolerates small clock differences between Core and nodes.
const backdate = 5 * time.Minute

// Errors.
var (
	ErrInvalidCSR      = errors.New("pki: invalid certificate signing request")
	ErrUnsupportedKey  = errors.New("pki: unsupported key type (want ECDSA P-256, ECDSA P-384 or Ed25519)")
	ErrIssuerExpiring  = errors.New("pki: the issuing CA expires too soon to issue this certificate")
	ErrInvalidIssuer   = errors.New("pki: invalid issuing CA")
	ErrNotNodeIdentity = errors.New("pki: certificate does not carry exactly one node identity")
)

// MaxCSRBytes bounds a DER CSR (a CSR for an EC or Ed25519 key is a few
// hundred bytes).
const MaxCSRBytes = 8 << 10

// Fingerprint is the SHA-256 of a DER encoding.
type Fingerprint [32]byte

// CertFingerprint returns the SHA-256 of a certificate's DER encoding.
func CertFingerprint(der []byte) Fingerprint { return sha256.Sum256(der) }

// SPKIFingerprint returns the SHA-256 of a certificate's SubjectPublicKeyInfo.
func SPKIFingerprint(c *x509.Certificate) Fingerprint {
	return sha256.Sum256(c.RawSubjectPublicKeyInfo)
}

// NodeURI returns the URI SAN for a node.
func NodeURI(nodeID uuid.UUID) *url.URL {
	u, _ := url.Parse(NodeURIPrefix + nodeID.String())
	return u
}

// NodeIDFromCert returns the node ID from a certificate's single URI SAN.
func NodeIDFromCert(c *x509.Certificate) (uuid.UUID, error) {
	if len(c.URIs) != 1 {
		return uuid.Nil, ErrNotNodeIdentity
	}
	s := c.URIs[0].String()
	rest, ok := strings.CutPrefix(s, NodeURIPrefix)
	if !ok {
		return uuid.Nil, ErrNotNodeIdentity
	}
	id, err := uuid.Parse(rest)
	if err != nil || id == uuid.Nil || id.String() != rest {
		return uuid.Nil, ErrNotNodeIdentity
	}
	return id, nil
}

// SerialNumber returns a random positive 127-bit serial number.
func SerialNumber() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 127)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return nil, err
	}
	if n.Sign() == 0 {
		n = big.NewInt(1)
	}
	return n, nil
}

// CA is a certificate authority: its certificate, its signing key, and the
// chain of intermediates above it (excluding the root) to send with
// certificates it issues.
type CA struct {
	Cert *x509.Certificate
	Key  crypto.Signer
	// Chain holds the DER of the certificates to present after a leaf issued
	// by this CA: this CA itself (if it is not a root) and any further
	// intermediates, excluding the root.
	Chain [][]byte
}

// NewRootCA creates a self-signed root CA with an ECDSA P-384 key. It may
// only sign intermediates (path length 1).
func NewRootCA(commonName string, now time.Time, validity time.Duration) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := SerialNumber()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{Organization}, CommonName: commonName},
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.Add(validity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            1,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &CA{Cert: cert, Key: key}, nil
}

// NewIntermediateCA creates an issuing CA under parent with an ECDSA P-384
// key. It may sign only end-entity certificates (path length 0). Its
// validity is capped at the parent's.
func (parent *CA) NewIntermediateCA(commonName string, now time.Time, validity time.Duration) (*CA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := SerialNumber()
	if err != nil {
		return nil, err
	}
	notAfter := now.Add(validity)
	if notAfter.After(parent.Cert.NotAfter) {
		notAfter = parent.Cert.NotAfter
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{Organization}, CommonName: commonName},
		NotBefore:             now.Add(-backdate),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent.Cert, key.Public(), parent.Key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	chain := append([][]byte{der}, parent.Chain...)
	return &CA{Cert: cert, Key: key, Chain: chain}, nil
}

// LoadIssuingCA parses an issuing CA from PEM: certPEM holds the CA
// certificate followed by any further intermediates (not the root); keyPEM
// holds its PKCS#8 private key. The key must match the certificate, and the
// certificate must be a CA allowed to sign certificates.
func LoadIssuingCA(certPEM, keyPEM []byte) (*CA, error) {
	certs, err := ParseCertificatesPEM(certPEM)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidIssuer, err)
	}
	ca := certs[0]
	if !ca.IsCA || !ca.BasicConstraintsValid || ca.KeyUsage&x509.KeyUsageCertSign == 0 {
		return nil, fmt.Errorf("%w: the first certificate is not a signing CA", ErrInvalidIssuer)
	}
	if bytes.Equal(ca.RawIssuer, ca.RawSubject) && ca.CheckSignatureFrom(ca) == nil {
		return nil, fmt.Errorf("%w: a root CA must not be online; use an intermediate", ErrInvalidIssuer)
	}
	key, err := ParsePrivateKeyPEM(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidIssuer, err)
	}
	if !KeyMatches(ca, key) {
		return nil, fmt.Errorf("%w: the private key does not match the certificate", ErrInvalidIssuer)
	}
	chain := make([][]byte, 0, len(certs))
	for _, c := range certs {
		chain = append(chain, c.Raw)
	}
	return &CA{Cert: ca, Key: key, Chain: chain}, nil
}

// KeyMatches reports whether key is the private key of c.
func KeyMatches(c *x509.Certificate, key crypto.Signer) bool {
	return publicKeysEqual(c.PublicKey, key.Public())
}

func publicKeysEqual(a, b crypto.PublicKey) bool {
	type equaler interface{ Equal(crypto.PublicKey) bool }
	e, ok := a.(equaler)
	return ok && e.Equal(b)
}

// ParseCSR parses and verifies a DER certificate signing request and checks
// that its key is of an allowed type.
func ParseCSR(der []byte) (*x509.CertificateRequest, error) {
	if len(der) == 0 || len(der) > MaxCSRBytes {
		return nil, fmt.Errorf("%w: size", ErrInvalidCSR)
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidCSR, err)
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, fmt.Errorf("%w: signature: %w", ErrInvalidCSR, err)
	}
	if err := checkKey(csr.PublicKey); err != nil {
		return nil, err
	}
	return csr, nil
}

func checkKey(pub crypto.PublicKey) error {
	switch k := pub.(type) {
	case *ecdsa.PublicKey:
		if k.Curve == elliptic.P256() || k.Curve == elliptic.P384() {
			return nil
		}
	case ed25519.PublicKey:
		if len(k) == ed25519.PublicKeySize {
			return nil
		}
	}
	return ErrUnsupportedKey
}

// Issued is a certificate issued by a CA.
type Issued struct {
	Cert *x509.Certificate
	// Chain to present after the leaf (see CA.Chain).
	Chain [][]byte
}

// DER returns the leaf's DER encoding.
func (i *Issued) DER() []byte { return i.Cert.Raw }

// minRemaining is the shortest lifetime a certificate may be issued with
// when the issuing CA itself is about to expire.
const minRemaining = time.Hour

func (ca *CA) notAfter(now time.Time, ttl time.Duration) (time.Time, error) {
	na := now.Add(ttl)
	if na.After(ca.Cert.NotAfter) {
		na = ca.Cert.NotAfter
	}
	if na.Sub(now) < minRemaining || now.Before(ca.Cert.NotBefore) {
		return time.Time{}, ErrIssuerExpiring
	}
	return na, nil
}

// IssueNodeCertificate signs csr as the client certificate of nodeID, valid
// for ttl (capped at the CA's own expiry). The subject, SAN and extensions
// are set by the Core; only the CSR's public key is used.
func (ca *CA) IssueNodeCertificate(csr *x509.CertificateRequest, nodeID uuid.UUID, now time.Time, ttl time.Duration) (*Issued, error) {
	if err := checkKey(csr.PublicKey); err != nil {
		return nil, err
	}
	notAfter, err := ca.notAfter(now, ttl)
	if err != nil {
		return nil, err
	}
	serial, err := SerialNumber()
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{Organization}, OrganizationalUnit: []string{"node"}, CommonName: "node-" + nodeID.String()},
		NotBefore:             now.Add(-backdate),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		URIs:                  []*url.URL{NodeURI(nodeID)},
	}
	return ca.sign(tmpl, csr.PublicKey)
}

// IssueServerCertificate creates a key pair and a TLS server certificate for
// the given DNS names and IP addresses (at least one).
func (ca *CA) IssueServerCertificate(commonName string, dnsNames []string, ips []net.IP, now time.Time, ttl time.Duration) (*Issued, crypto.Signer, error) {
	if len(dnsNames) == 0 && len(ips) == 0 {
		return nil, nil, errors.New("pki: a server certificate needs at least one DNS name or IP address")
	}
	notAfter, err := ca.notAfter(now, ttl)
	if err != nil {
		return nil, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := SerialNumber()
	if err != nil {
		return nil, nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{Organization: []string{Organization}, OrganizationalUnit: []string{"core"}, CommonName: commonName},
		NotBefore:             now.Add(-backdate),
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ips,
	}
	issued, err := ca.sign(tmpl, key.Public())
	if err != nil {
		return nil, nil, err
	}
	return issued, key, nil
}

func (ca *CA) sign(tmpl *x509.Certificate, pub crypto.PublicKey) (*Issued, error) {
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.Cert, pub, ca.Key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &Issued{Cert: cert, Chain: ca.Chain}, nil
}

// RenewAfter returns the time at which two thirds of a certificate's
// lifetime have elapsed.
func RenewAfter(c *x509.Certificate) time.Time {
	life := c.NotAfter.Sub(c.NotBefore)
	return c.NotBefore.Add(life * 2 / 3)
}

// --- PEM encoding -----------------------------------------------------------

// EncodeCertificatesPEM encodes DER certificates as concatenated PEM blocks.
func EncodeCertificatesPEM(ders ...[]byte) []byte {
	var b bytes.Buffer
	for _, d := range ders {
		_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: d})
	}
	return b.Bytes()
}

// EncodePrivateKeyPEM encodes a key as a PKCS#8 "PRIVATE KEY" PEM block.
func EncodePrivateKeyPEM(key crypto.Signer) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// ParseCertificatesPEM parses one or more PEM certificates. Any other block
// type or trailing garbage is an error.
func ParseCertificatesPEM(data []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	rest := data
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return nil, fmt.Errorf("unexpected PEM block %q", block.Type)
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("trailing data after the last PEM block")
	}
	if len(out) == 0 {
		return nil, errors.New("no PEM certificate found")
	}
	return out, nil
}

// ParsePrivateKeyPEM parses a single PKCS#8 "PRIVATE KEY" PEM block holding
// an ECDSA or Ed25519 key.
func ParsePrivateKeyPEM(data []byte) (crypto.Signer, error) {
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("want a single PKCS#8 \"PRIVATE KEY\" PEM block")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("trailing data after the private key")
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	switch key := k.(type) {
	case *ecdsa.PrivateKey:
		return key, nil
	case ed25519.PrivateKey:
		return key, nil
	default:
		return nil, ErrUnsupportedKey
	}
}

// CertPool builds a pool from PEM certificates; every certificate must be a CA.
func CertPool(pemData []byte) (*x509.CertPool, []*x509.Certificate, error) {
	certs, err := ParseCertificatesPEM(pemData)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	for _, c := range certs {
		if !c.IsCA {
			return nil, nil, fmt.Errorf("trust bundle certificate %q is not a CA", c.Subject.CommonName)
		}
		pool.AddCert(c)
	}
	return pool, certs, nil
}
