package main

import (
	"bytes"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rtlbd/routevpn-core/internal/platform/pki"
)

func pkiRun(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(append([]string{"pki"}, args...), strings.NewReader(""), &out, &errb)
	return code, out.String() + errb.String()
}

func TestPKICommands(t *testing.T) {
	base := t.TempDir()
	rootDir, caDir, srvDir := filepath.Join(base, "root"), filepath.Join(base, "ca"), filepath.Join(base, "srv")

	if code, out := pkiRun(t, "init-root", "--out", rootDir); code != 0 {
		t.Fatalf("init-root: %d %s", code, out)
	}
	if code, out := pkiRun(t, "init-root", "--out", rootDir); code != 1 || !strings.Contains(out, "refusing to overwrite") {
		t.Fatalf("overwrite: %d %s", code, out)
	}
	if code, out := pkiRun(t, "issue-intermediate", "--root-dir", rootDir, "--out", caDir); code != 0 {
		t.Fatalf("issue-intermediate: %d %s", code, out)
	}
	if code, out := pkiRun(t, "issue-server", "--ca-dir", caDir, "--out", srvDir, "--dns", "nodegw,localhost", "--ip", "127.0.0.1"); code != 0 {
		t.Fatalf("issue-server: %d %s", code, out)
	}

	for _, f := range []string{filepath.Join(rootDir, rootKeyFile), filepath.Join(caDir, issuingKeyFile), filepath.Join(srvDir, serverKeyFile)} {
		st, err := os.Stat(f)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s: mode %v %v", f, st.Mode(), err)
		}
	}
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// The gateway can load the issuing CA, and the server chain verifies
	// against the root for every requested name.
	if _, err := pki.LoadIssuingCA(read(filepath.Join(caDir, issuingCertFile)), read(filepath.Join(caDir, issuingKeyFile))); err != nil {
		t.Fatal(err)
	}
	roots, _, err := pki.CertPool(read(filepath.Join(rootDir, rootCertFile)))
	if err != nil {
		t.Fatal(err)
	}
	chain, err := pki.ParseCertificatesPEM(read(filepath.Join(srvDir, serverCertFile)))
	if err != nil || len(chain) != 2 {
		t.Fatalf("server chain: %d %v", len(chain), err)
	}
	inter := x509.NewCertPool()
	inter.AddCert(chain[1])
	for _, name := range []string{"nodegw", "localhost", "127.0.0.1"} {
		if _, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter, DNSName: name}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if d := time.Until(chain[0].NotAfter); d < 89*day || d > 91*day {
		t.Errorf("server lifetime %s", d)
	}
	key, err := pki.ParsePrivateKeyPEM(read(filepath.Join(srvDir, serverKeyFile)))
	if err != nil || !pki.KeyMatches(chain[0], key) {
		t.Fatalf("server key: %v", err)
	}
}

func TestPKIUsageErrors(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{},
		{"nope"},
		{"init-root"},
		{"init-root", "--out", dir, "extra"},
		{"init-root", "--out", dir, "--days", "0"},
		{"init-root", "--bogus"},
		{"issue-intermediate", "--out", dir},
		{"issue-server", "--ca-dir", dir, "--out", dir},
	} {
		code, out := pkiRun(t, args...)
		if code == 0 {
			t.Errorf("%v succeeded: %s", args, out)
		}
	}
	// Bad names and a missing CA are reported, not panics.
	for _, args := range [][]string{
		{"issue-server", "--ca-dir", dir, "--out", dir, "--dns", "127.0.0.1"},
		{"issue-server", "--ca-dir", dir, "--out", dir, "--ip", "not-an-ip"},
		{"issue-server", "--ca-dir", dir, "--out", filepath.Join(dir, "o"), "--dns", "nodegw"},
		{"issue-intermediate", "--root-dir", dir, "--out", filepath.Join(dir, "o2")},
	} {
		if code, out := pkiRun(t, args...); code != 1 {
			t.Errorf("%v: %d %s", args, code, out)
		}
	}
	// A key that does not belong to the certificate is refused.
	base := t.TempDir()
	if code, _ := pkiRun(t, "init-root", "--out", base); code != 0 {
		t.Fatal("init-root")
	}
	other := t.TempDir()
	if code, _ := pkiRun(t, "init-root", "--out", other); code != 0 {
		t.Fatal("init-root 2")
	}
	// Swap in the other root's key: the pair no longer matches.
	if err := os.Remove(filepath.Join(base, rootKeyFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(other, rootKeyFile), filepath.Join(base, rootKeyFile)); err != nil {
		t.Fatal(err)
	}
	if code, out := pkiRun(t, "issue-intermediate", "--root-dir", base, "--out", filepath.Join(base, "ca")); code != 1 || !strings.Contains(out, "does not match") {
		t.Fatalf("mismatched key: %d %s", code, out)
	}
}
