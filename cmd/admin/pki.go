package main

import (
	"crypto"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/pki"
)

const pkiUsage = `usage: admin pki <command> [flags]

Creates the private PKI for Core <-> Agent mutual TLS
(docs/operations/pki.md). These commands need no database and never
overwrite existing files. Private keys are written with mode 0600.

commands:
  init-root           --out DIR [--name NAME] [--days 3650]
                      create the root CA (root.crt, root.key); keep root.key offline
  issue-intermediate  --root-dir DIR --out DIR [--name NAME] [--days 730]
                      create the issuing CA (issuing.crt, issuing.key) used by the node gateway
  issue-server        --ca-dir DIR --out DIR --dns NAMES [--ip ADDRS] [--name NAME] [--days 90]
                      create the node gateway TLS certificate (server.crt with chain, server.key)
`

// File names inside the PKI directories.
const (
	rootCertFile    = "root.crt"
	rootKeyFile     = "root.key"
	issuingCertFile = "issuing.crt"
	issuingKeyFile  = "issuing.key"
	serverCertFile  = "server.crt"
	serverKeyFile   = "server.key"
)

const day = 24 * time.Hour

// runPKI executes a pki subcommand and returns the exit code.
func runPKI(args []string, stdout, stderr io.Writer, now time.Time) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, pkiUsage)
		return 2
	}
	var err error
	switch args[0] {
	case "init-root":
		err = pkiInitRoot(args[1:], stdout, now)
	case "issue-intermediate":
		err = pkiIssueIntermediate(args[1:], stdout, now)
	case "issue-server":
		err = pkiIssueServer(args[1:], stdout, now)
	default:
		err = errUsage
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage), errors.Is(err, flag.ErrHelp):
		_, _ = fmt.Fprint(stderr, pkiUsage)
		return 2
	default:
		_, _ = fmt.Fprintf(stderr, "admin pki %s: %v\n", args[0], err)
		return 1
	}
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string, required ...string) error {
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("%w: unexpected argument %q", errUsage, fs.Arg(0))
	}
	for _, r := range required {
		if fs.Lookup(r).Value.String() == "" {
			return fmt.Errorf("%w: --%s is required", errUsage, r)
		}
	}
	return nil
}

func validDays(days, maxDays int) error {
	if days < 1 || days > maxDays {
		return fmt.Errorf("--days must be between 1 and %d", maxDays)
	}
	return nil
}

func pkiInitRoot(args []string, out io.Writer, now time.Time) error {
	fs := newFlags("init-root")
	dir := fs.String("out", "", "")
	name := fs.String("name", "RouteVPN Root CA", "")
	days := fs.Int("days", 3650, "")
	if err := parseFlags(fs, args, "out"); err != nil {
		return err
	}
	if err := validDays(*days, 7300); err != nil {
		return err
	}
	if err := ensureAbsent(*dir, rootCertFile, rootKeyFile); err != nil {
		return err
	}
	root, err := pki.NewRootCA(*name, now, time.Duration(*days)*day)
	if err != nil {
		return err
	}
	if err := writeKeyAndCert(*dir, rootKeyFile, rootCertFile, root.Key, pki.EncodeCertificatesPEM(root.Cert.Raw)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "root CA %q valid until %s\nwrote %s and %s; move %s to offline storage\n",
		*name, root.Cert.NotAfter.UTC().Format(time.RFC3339), filepath.Join(*dir, rootCertFile),
		filepath.Join(*dir, rootKeyFile), rootKeyFile)
	return nil
}

func loadCA(dir, certFile, keyFile string) (*pki.CA, error) {
	// os.Root confines reads to dir (no traversal through the file names).
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	certPEM, err := r.ReadFile(certFile)
	if err != nil {
		return nil, err
	}
	keyPEM, err := r.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	certs, err := pki.ParseCertificatesPEM(certPEM)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", certFile, err)
	}
	key, err := pki.ParsePrivateKeyPEM(keyPEM)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", keyFile, err)
	}
	c := certs[0]
	if !c.IsCA {
		return nil, fmt.Errorf("%s is not a CA certificate", certFile)
	}
	if !pki.KeyMatches(c, key) {
		return nil, fmt.Errorf("%s does not match %s", keyFile, certFile)
	}
	ca := &pki.CA{Cert: c, Key: key}
	// A non-root CA sends itself (and its own intermediates) with leaves.
	if certFile != rootCertFile {
		for _, x := range certs {
			ca.Chain = append(ca.Chain, x.Raw)
		}
	}
	return ca, nil
}

func pkiIssueIntermediate(args []string, out io.Writer, now time.Time) error {
	fs := newFlags("issue-intermediate")
	rootDir := fs.String("root-dir", "", "")
	dir := fs.String("out", "", "")
	name := fs.String("name", "RouteVPN Node Issuing CA", "")
	days := fs.Int("days", 730, "")
	if err := parseFlags(fs, args, "root-dir", "out"); err != nil {
		return err
	}
	if err := validDays(*days, 1825); err != nil {
		return err
	}
	if err := ensureAbsent(*dir, issuingCertFile, issuingKeyFile); err != nil {
		return err
	}
	root, err := loadCA(*rootDir, rootCertFile, rootKeyFile)
	if err != nil {
		return err
	}
	issuing, err := root.NewIntermediateCA(*name, now, time.Duration(*days)*day)
	if err != nil {
		return err
	}
	if err := writeKeyAndCert(*dir, issuingKeyFile, issuingCertFile, issuing.Key, pki.EncodeCertificatesPEM(issuing.Chain...)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "issuing CA %q valid until %s\nwrote %s and %s\n", *name,
		issuing.Cert.NotAfter.UTC().Format(time.RFC3339), filepath.Join(*dir, issuingCertFile), filepath.Join(*dir, issuingKeyFile))
	return nil
}

func pkiIssueServer(args []string, out io.Writer, now time.Time) error {
	fs := newFlags("issue-server")
	caDir := fs.String("ca-dir", "", "")
	dir := fs.String("out", "", "")
	dns := fs.String("dns", "", "")
	ipList := fs.String("ip", "", "")
	name := fs.String("name", "routevpn-nodegw", "")
	days := fs.Int("days", 90, "")
	if err := parseFlags(fs, args, "ca-dir", "out"); err != nil {
		return err
	}
	if err := validDays(*days, 397); err != nil {
		return err
	}
	var names []string
	for _, n := range splitList(*dns) {
		if net.ParseIP(n) != nil || strings.ContainsAny(n, " /:") {
			return fmt.Errorf("--dns %q is not a DNS name (use --ip for addresses)", n)
		}
		names = append(names, n)
	}
	var ips []net.IP
	for _, s := range splitList(*ipList) {
		ip := net.ParseIP(s)
		if ip == nil {
			return fmt.Errorf("--ip %q is not an IP address", s)
		}
		ips = append(ips, ip)
	}
	if len(names) == 0 && len(ips) == 0 {
		return fmt.Errorf("%w: --dns or --ip is required", errUsage)
	}
	if err := ensureAbsent(*dir, serverCertFile, serverKeyFile); err != nil {
		return err
	}
	ca, err := loadCA(*caDir, issuingCertFile, issuingKeyFile)
	if err != nil {
		return err
	}
	issued, key, err := ca.IssueServerCertificate(*name, names, ips, now, time.Duration(*days)*day)
	if err != nil {
		return err
	}
	chain := append([][]byte{issued.DER()}, issued.Chain...)
	if err := writeKeyAndCert(*dir, serverKeyFile, serverCertFile, key, pki.EncodeCertificatesPEM(chain...)); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "server certificate valid until %s for %s\nwrote %s and %s\n",
		issued.Cert.NotAfter.UTC().Format(time.RFC3339), strings.Join(append(names, ipStrings(ips)...), ", "),
		filepath.Join(*dir, serverCertFile), filepath.Join(*dir, serverKeyFile))
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func ipStrings(ips []net.IP) []string {
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	return out
}

func ensureAbsent(dir string, files ...string) error {
	for _, f := range files {
		p := filepath.Join(dir, f)
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s already exists; refusing to overwrite", p)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// writeKeyAndCert writes the key (0600) and certificate (0644) with
// O_EXCL, removing both if either write fails.
func writeKeyAndCert(dir, keyFile, certFile string, key crypto.Signer, certPEM []byte) error {
	keyPEM, err := pki.EncodePrivateKeyPEM(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := writeExclusive(r, keyFile, keyPEM, 0o600); err != nil {
		return err
	}
	if err := writeExclusive(r, certFile, certPEM, 0o644); err != nil {
		_ = r.Remove(keyFile)
		return err
	}
	return nil
}

func writeExclusive(r *os.Root, name string, data []byte, mode os.FileMode) error {
	f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = r.Remove(name)
		return err
	}
	if err := f.Close(); err != nil {
		_ = r.Remove(name)
		return err
	}
	return nil
}
