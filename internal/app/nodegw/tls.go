package nodegw

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/pki"
)

// certReloader serves the gateway's server certificate and re-reads it
// when either file changes (checked at most every reloadCheck), so that the
// certificate can be rotated without a restart. A broken new pair is
// ignored and the previous certificate stays in use.
type certReloader struct {
	certFile, keyFile string
	now               func() time.Time

	mu        sync.Mutex
	cert      *tls.Certificate
	leaf      *x509.Certificate
	modCert   time.Time
	modKey    time.Time
	checkedAt time.Time
	onError   func(error)
	onLoad    func(*x509.Certificate)
}

const reloadCheck = 30 * time.Second

func newCertReloader(certFile, keyFile string, onLoad func(*x509.Certificate), onError func(error)) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile, now: time.Now, onLoad: onLoad, onError: onError}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func modTime(path string) (time.Time, error) {
	st, err := os.Stat(path)
	if err != nil {
		return time.Time{}, err
	}
	return st.ModTime(), nil
}

func (r *certReloader) load() error {
	mc, err := modTime(r.certFile)
	if err != nil {
		return err
	}
	mk, err := modTime(r.keyFile)
	if err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("gateway TLS certificate: %w", err)
	}
	leaf := pair.Leaf
	if leaf == nil {
		if leaf, err = x509.ParseCertificate(pair.Certificate[0]); err != nil {
			return err
		}
	}
	if !hasUsage(leaf, x509.ExtKeyUsageServerAuth) {
		return errors.New("gateway TLS certificate: not valid for server authentication")
	}
	if r.now().After(leaf.NotAfter) {
		return errors.New("gateway TLS certificate: expired")
	}
	r.cert, r.leaf, r.modCert, r.modKey = &pair, leaf, mc, mk
	if r.onLoad != nil {
		r.onLoad(leaf)
	}
	return nil
}

func hasUsage(c *x509.Certificate, u x509.ExtKeyUsage) bool {
	for _, x := range c.ExtKeyUsage {
		if x == u || x == x509.ExtKeyUsageAny {
			return true
		}
	}
	return false
}

// get returns the current certificate, reloading it if the files changed.
func (r *certReloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now := r.now(); now.Sub(r.checkedAt) >= reloadCheck {
		r.checkedAt = now
		mc, errC := modTime(r.certFile)
		mk, errK := modTime(r.keyFile)
		if errC == nil && errK == nil && (!mc.Equal(r.modCert) || !mk.Equal(r.modKey)) {
			if err := r.load(); err != nil && r.onError != nil {
				r.onError(err)
			}
		}
	}
	return r.cert, nil
}

// serverTLS builds the gateway's TLS configuration: TLS 1.3 only, a client
// certificate verified against the trust bundle when one is presented
// (RegisterNode is the only call allowed without one, enforced per method).
func serverTLS(r *certReloader, clientCAs *x509.CertPool) *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		GetCertificate: r.get,
		ClientAuth:     tls.VerifyClientCertIfGiven,
		ClientCAs:      clientCAs,
		NextProtos:     []string{"h2"},
	}
}

// loadTrust parses the trust bundle for node client certificates.
func loadTrust(bundle []byte) (*x509.CertPool, []*x509.Certificate, error) {
	pool, certs, err := pki.CertPool(bundle)
	if err != nil {
		return nil, nil, fmt.Errorf("node client CA bundle: %w", err)
	}
	return pool, certs, nil
}

// checkIssuerChains verifies that the issuing CA chains to the trust bundle
// (otherwise every certificate it issues would be refused at the handshake).
func checkIssuerChains(ca *pki.CA, roots *x509.CertPool, now time.Time) error {
	inter := x509.NewCertPool()
	if len(ca.Chain) == 0 {
		return errors.New("issuing CA has no certificate chain")
	}
	for _, der := range ca.Chain[1:] {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return err
		}
		inter.AddCert(c)
	}
	_, err := ca.Cert.Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: inter, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	})
	if err != nil {
		return fmt.Errorf("issuing CA does not chain to the node client CA bundle: %w", err)
	}
	return nil
}
