package auth

import (
	"bytes"
	"crypto/rand"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// RFC 6238 Appendix B test vectors (SHA-1, seed "12345678901234567890"),
// truncated to 6 digits (the last six of the published 8-digit values).
func TestTOTPRFC6238Vectors(t *testing.T) {
	secret := []byte("12345678901234567890")
	vectors := map[int64]string{
		59:          "287082",
		1111111109:  "081804",
		1111111111:  "050471",
		1234567890:  "005924",
		2000000000:  "279037",
		20000000000: "353130",
	}
	for unix, want := range vectors {
		if got := TOTPCode(secret, time.Unix(unix, 0)); got != want {
			t.Errorf("T=%d: got %s, want %s", unix, got, want)
		}
	}
}

func TestValidateTOTP(t *testing.T) {
	secret, _ := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	code := TOTPCode(secret, now)

	step, ok := ValidateTOTP(secret, code, now, 0)
	if !ok || step != totpStep(now) {
		t.Fatalf("current code rejected: %v %d", ok, step)
	}
	// Replay of the same code is rejected once the step was used.
	if _, ok := ValidateTOTP(secret, code, now, step); ok {
		t.Fatal("replayed code accepted")
	}
	// Clock skew of one step either way is tolerated; two is not.
	if _, ok := ValidateTOTP(secret, TOTPCode(secret, now.Add(-30*time.Second)), now, 0); !ok {
		t.Fatal("previous-step code rejected")
	}
	if _, ok := ValidateTOTP(secret, TOTPCode(secret, now.Add(30*time.Second)), now, 0); !ok {
		t.Fatal("next-step code rejected")
	}
	if _, ok := ValidateTOTP(secret, TOTPCode(secret, now.Add(-61*time.Second)), now, 0); ok {
		t.Fatal("code two steps old accepted")
	}
	// An older code is rejected after a newer one was used.
	newer, _ := ValidateTOTP(secret, TOTPCode(secret, now.Add(30*time.Second)), now, 0)
	if _, ok := ValidateTOTP(secret, code, now, newer); ok {
		t.Fatal("older code accepted after a newer one")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12 456"} {
		if _, ok := ValidateTOTP(secret, bad, now, 0); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestTOTPURI(t *testing.T) {
	secret := []byte("12345678901234567890")
	uri := TOTPURI("RouteVPN", "user@example.com", secret)
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("uri = %s", uri)
	}
	if u.Path != "/RouteVPN:user@example.com" {
		t.Fatalf("label = %q", u.Path)
	}
	q := u.Query()
	if q.Get("secret") != "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" || q.Get("issuer") != "RouteVPN" || q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Fatalf("query = %v", q)
	}
}

func TestSecretBox(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	user, other := uuid.New(), uuid.New()
	secret, _ := NewTOTPSecret()
	sealed, err := box.Seal(user, secret)
	if err != nil || len(sealed) != 48 {
		t.Fatalf("sealed length %d (DB constraint expects >= 48): %v", len(sealed), err)
	}
	if bytes.Contains(sealed, secret) {
		t.Fatal("secret visible in ciphertext")
	}
	got, err := box.Open(user, sealed)
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("open: %v", err)
	}
	if _, err := box.Open(other, sealed); err == nil {
		t.Fatal("ciphertext moved to another user must not decrypt")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := box.Open(user, sealed); err == nil {
		t.Fatal("tampered ciphertext must not decrypt")
	}
	key2 := make([]byte, 32)
	_, _ = rand.Read(key2)
	box2, _ := NewSecretBox(key2)
	sealed, _ = box.Seal(user, secret)
	if _, err := box2.Open(user, sealed); err == nil {
		t.Fatal("wrong key must not decrypt")
	}
	if _, err := NewSecretBox(key[:16]); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes, err := NewRecoveryCodes()
	if err != nil || len(codes) != 10 || len(hashes) != 10 {
		t.Fatalf("codes: %v %v", codes, err)
	}
	seen := map[string]bool{}
	for i, c := range codes {
		if len(c) != 11 || c[5] != '-' || seen[c] {
			t.Fatalf("bad or duplicate code %q", c)
		}
		seen[c] = true
		n := NormalizeRecoveryCode(strings.ToUpper(" " + c + " "))
		if n == "" || !bytes.Equal(HashRecoveryCode(n), hashes[i]) {
			t.Fatalf("code %q does not normalise to its hash", c)
		}
		for _, ch := range strings.ReplaceAll(c, "-", "") {
			if strings.ContainsRune("01ilo", ch) {
				t.Fatalf("code %q contains a look-alike character", c)
			}
		}
	}
	for _, bad := range []string{"", "123456", "abcde-abcd", "abcde-abcd0", "abcde-abcdef"} {
		if NormalizeRecoveryCode(bad) != "" {
			t.Errorf("%q must not normalise", bad)
		}
	}
}
