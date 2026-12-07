// Package tlsprobe watches the certificate a TLS endpoint serves, so that an
// alert fires before it expires or as soon as it stops being valid. The API
// uses it for the edge (Nginx), which it reaches on the edge network
// (docs/operations/monitoring.md).
//
// The served certificate is what matters, not the file on disk: a renewed
// file that Nginx was never reloaded with still expires.
package tlsprobe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Options configure a Prober.
type Options struct {
	// Addr is the endpoint, host:port.
	Addr string
	// ServerName is sent as SNI and, when set, must be covered by the
	// certificate for it to count as valid.
	ServerName string
	// Interval between probes. Default 5 minutes.
	Interval time.Duration
	// Timeout of one probe. Default 10 seconds.
	Timeout time.Duration
	// Roots verify the chain; nil means the system roots.
	Roots      *x509.CertPool
	Registerer prometheus.Registerer
	Log        *slog.Logger
	// Now and Dial are for tests.
	Now  func() time.Time
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Result is one probe.
type Result struct {
	NotAfter time.Time
	// Valid: the chain verifies against the roots at the time of the probe
	// and covers ServerName (when set).
	Valid bool
	// Reason says why the certificate is not valid.
	Reason string
}

// Prober probes one endpoint.
type Prober struct {
	o       Options
	expiry  prometheus.Gauge
	valid   prometheus.Gauge
	success prometheus.Gauge
}

// New validates o and registers the metrics.
func New(o Options) (*Prober, error) {
	if _, _, err := net.SplitHostPort(o.Addr); err != nil {
		return nil, fmt.Errorf("tlsprobe: address %q: %w", o.Addr, err)
	}
	if o.Interval <= 0 {
		o.Interval = 5 * time.Minute
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Dial == nil {
		var d net.Dialer
		o.Dial = d.DialContext
	}
	p := &Prober{
		o: o,
		expiry: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "edge", Name: "certificate_expiry_timestamp_seconds",
			Help: "When the certificate the edge serves expires (Unix time), from the last successful probe."}),
		valid: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "edge", Name: "certificate_valid",
			Help: "1 when the certificate the edge serves verified at the last successful probe (trusted chain, not expired, covers the server name), else 0."}),
		success: prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "routevpn", Subsystem: "edge", Name: "certificate_probe_success",
			Help: "1 when the last TLS handshake with the edge succeeded, else 0."}),
	}
	if o.Registerer != nil {
		for _, c := range []prometheus.Collector{p.expiry, p.valid, p.success} {
			if err := o.Registerer.Register(c); err != nil {
				return nil, err
			}
		}
	}
	return p, nil
}

// Run probes at once and then every interval until ctx is cancelled.
func (p *Prober) Run(ctx context.Context) {
	t := time.NewTicker(p.o.Interval)
	defer t.Stop()
	var lastReason string
	for {
		r, err := p.Probe(ctx)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return
			}
			p.o.Log.Warn("edge TLS probe failed", slog.String("addr", p.o.Addr), slog.String("error", err.Error()))
		case !r.Valid && r.Reason != lastReason:
			p.o.Log.Error("the edge serves an invalid TLS certificate", slog.String("addr", p.o.Addr),
				slog.String("reason", r.Reason), slog.Time("not_after", r.NotAfter))
		}
		if err == nil {
			lastReason = r.Reason
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Probe performs one handshake and updates the metrics.
func (p *Prober) Probe(ctx context.Context) (Result, error) {
	r, err := p.probe(ctx)
	if err != nil {
		p.success.Set(0)
		return r, err
	}
	p.success.Set(1)
	p.expiry.Set(float64(r.NotAfter.Unix()))
	if r.Valid {
		p.valid.Set(1)
	} else {
		p.valid.Set(0)
	}
	return r, nil
}

func (p *Prober) probe(ctx context.Context) (Result, error) {
	ctx, cancel := context.WithTimeout(ctx, p.o.Timeout)
	defer cancel()
	raw, err := p.o.Dial(ctx, "tcp", p.o.Addr)
	if err != nil {
		return Result{}, fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = raw.Close() }()
	conn := tls.Client(raw, &tls.Config{
		ServerName: p.o.ServerName,
		MinVersion: tls.VersionTLS12,
		// The handshake must succeed with an invalid certificate too, so
		// its expiry is still reported; it is verified below instead.
		InsecureSkipVerify: true, //nolint:gosec // verified by hand in verify(); the probe only reads the certificate
	})
	if err := conn.HandshakeContext(ctx); err != nil {
		return Result{}, fmt.Errorf("handshake: %w", err)
	}
	_ = conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return Result{}, errors.New("handshake: no certificate")
	}
	r := Result{NotAfter: certs[0].NotAfter, Valid: true}
	if err := p.verify(certs); err != nil {
		r.Valid, r.Reason = false, err.Error()
	}
	return r, nil
}

func (p *Prober) verify(certs []*x509.Certificate) error {
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	_, err := certs[0].Verify(x509.VerifyOptions{
		Roots: p.o.Roots, Intermediates: inter, DNSName: p.o.ServerName,
		CurrentTime: p.o.Now(), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	})
	return err
}
