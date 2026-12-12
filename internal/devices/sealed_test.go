package devices

import (
	"bytes"
	"crypto/ecdh"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestKeySealer(t *testing.T) {
	if _, err := NewKeySealer(make([]byte, 31)); err == nil {
		t.Fatal("a short secret was accepted")
	}
	a, err := NewKeySealer(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewKeySealer(bytes.Repeat([]byte{2}, 32))
	id, other := uuid.New(), uuid.New()
	private := bytes.Repeat([]byte{42}, 32)

	sealed, err := a.Seal(id, private)
	if err != nil || len(sealed) != SealedKeyLen || bytes.Contains(sealed, private) {
		t.Fatalf("seal: %d bytes, %v", len(sealed), err)
	}
	again, _ := a.Seal(id, private)
	if bytes.Equal(sealed, again) {
		t.Fatal("two seals of one key are equal (nonce reused)")
	}
	if got, err := a.Open(id, sealed); err != nil || !bytes.Equal(got, private) {
		t.Fatalf("open: %v", err)
	}
	for name, open := range map[string]func() ([]byte, error){
		"another row":    func() ([]byte, error) { return a.Open(other, sealed) },
		"another secret": func() ([]byte, error) { return b.Open(id, sealed) },
		"truncated":      func() ([]byte, error) { return a.Open(id, sealed[:SealedKeyLen-1]) },
		"tampered": func() ([]byte, error) {
			bad := bytes.Clone(sealed)
			bad[20] ^= 1
			return a.Open(id, bad)
		},
	} {
		if _, err := open(); !errors.Is(err, ErrSealedKey) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := a.Seal(id, private[:31]); err == nil {
		t.Fatal("a short private key was sealed")
	}

	// Re-sealing for a new server secret, and a repeated run.
	moved, rotated, err := a.Rekey(b, id, sealed)
	if err != nil || !rotated {
		t.Fatalf("rekey: %v %v", rotated, err)
	}
	if got, err := b.Open(id, moved); err != nil || !bytes.Equal(got, private) {
		t.Fatalf("open after rekey: %v", err)
	}
	if same, rotated, err := a.Rekey(b, id, moved); err != nil || rotated || !bytes.Equal(same, moved) {
		t.Fatalf("second rekey: %v %v", rotated, err)
	}
	c, _ := NewKeySealer(bytes.Repeat([]byte{3}, 32))
	if _, _, err := c.Rekey(b, other, moved); !errors.Is(err, ErrSealedKey) {
		t.Fatalf("unreadable rekey: %v", err)
	}
}

func TestGenerateKeyPair(t *testing.T) {
	seen := map[string]bool{}
	for range 20 {
		private, public, err := generateKeyPair()
		if err != nil {
			t.Fatal(err)
		}
		if private[0]&7 != 0 || private[31]&128 != 0 || private[31]&64 == 0 {
			t.Fatalf("private key not clamped: %x", private)
		}
		k, err := ecdh.X25519().NewPrivateKey(private)
		if err != nil || !bytes.Equal(k.PublicKey().Bytes(), public) {
			t.Fatalf("public key does not match: %v", err)
		}
		// The public key passes the same checks as a client's.
		if _, err := ParsePublicKey(EncodePublicKey(public)); err != nil {
			t.Fatalf("generated public key rejected: %v", err)
		}
		if seen[string(private)] {
			t.Fatal("a private key repeated")
		}
		seen[string(private)] = true
	}
}
