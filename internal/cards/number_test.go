package cards

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestNumberFormat(t *testing.T) {
	seen := map[string]bool{}
	for range 5000 {
		c, err := newNumber()
		if err != nil {
			t.Fatal(err)
		}
		if len(c) != NumberLen || strings.Trim(c, "0123456789") != "" {
			t.Fatalf("card %q is not 12 digits", c)
		}
		if got, ok := ParseNumber(c); !ok || got != c {
			t.Fatalf("a fresh card %q does not parse", c)
		}
		if seen[c] {
			t.Fatalf("repeated card %q in 5000 draws", c)
		}
		seen[c] = true
	}
}

func TestDammCatchesTyposAndSwaps(t *testing.T) {
	for range 300 {
		c, err := newNumber()
		if err != nil {
			t.Fatal(err)
		}
		// Every single-digit substitution, in every position.
		for i := range NumberLen {
			for d := byte('0'); d <= '9'; d++ {
				if c[i] == d {
					continue
				}
				b := []byte(c)
				b[i] = d
				if _, ok := ParseNumber(string(b)); ok {
					t.Fatalf("substitution %q -> %q not detected", c, b)
				}
			}
		}
		// Every swap of two different adjacent digits.
		for i := range NumberLen - 1 {
			if c[i] == c[i+1] {
				continue
			}
			b := []byte(c)
			b[i], b[i+1] = b[i+1], b[i]
			if _, ok := ParseNumber(string(b)); ok {
				t.Fatalf("swap %q -> %q not detected", c, b)
			}
		}
	}
}

func TestParseNumberIsStrict(t *testing.T) {
	c, _ := newNumber()
	for _, in := range []string{c, " " + c + "\n"} {
		if got, ok := ParseNumber(in); !ok || got != c {
			t.Errorf("ParseNumber(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", c[:11], c + "0", c[:4] + "-" + c[4:8] + "-" + c[8:], c[:6] + " " + c[6:],
		"12345678901a", strings.Repeat("1", 40), "１２３４５６７８９０１２", "0A1B2-C3D4E-F5G6H-7J8K9-MNPQR-S5"} {
		if _, ok := ParseNumber(in); ok {
			t.Errorf("ParseNumber(%q) accepted", in)
		}
	}
}

func TestNumberHashIsKeyed(t *testing.T) {
	secret := bytes.Repeat([]byte{7}, 32)
	k1, err := DeriveKey(secret)
	if err != nil {
		t.Fatal(err)
	}
	k2, _ := DeriveKey(secret)
	if !bytes.Equal(k1, k2) || len(k1) != KeySize || bytes.Equal(k1, secret) {
		t.Fatal("DeriveKey is not deterministic, has the wrong size, or returns the secret")
	}
	other, _ := DeriveKey(bytes.Repeat([]byte{8}, 32))
	if bytes.Equal(numberHash(k1, "123456789012"), numberHash(other, "123456789012")) {
		t.Fatal("card hashes do not depend on the key")
	}
	if _, err := DeriveKey(make([]byte, 16)); err == nil {
		t.Fatal("a short secret was accepted")
	}
}

func TestSealedNumbers(t *testing.T) {
	key, err := DeriveKey(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := newSealer(key)
	if err != nil {
		t.Fatal(err)
	}
	number, _ := newNumber()
	id, other := uuid.New(), uuid.New()
	sealed, err := sealNumber(aead, id, number)
	if err != nil || len(sealed) != sealedLen || bytes.Contains(sealed, []byte(number)) {
		t.Fatalf("sealed %x, %v", sealed, err)
	}
	again, _ := sealNumber(aead, id, number)
	if bytes.Equal(sealed, again) {
		t.Fatal("two seals of one number are equal (nonce reused)")
	}
	if got, err := openNumber(aead, id, sealed); err != nil || got != number {
		t.Fatalf("open: %q, %v", got, err)
	}
	if _, err := openNumber(aead, other, sealed); !errors.Is(err, ErrSealed) {
		t.Fatal("a sealed number opens for another card")
	}
	otherKey, _ := DeriveKey(bytes.Repeat([]byte{8}, 32))
	otherAEAD, _ := newSealer(otherKey)
	if _, err := openNumber(otherAEAD, id, sealed); !errors.Is(err, ErrSealed) {
		t.Fatal("a sealed number opens under another key")
	}
	tampered := bytes.Clone(sealed)
	tampered[20] ^= 1
	if _, err := openNumber(aead, id, tampered); !errors.Is(err, ErrSealed) {
		t.Fatal("a tampered sealed number opens")
	}
}
