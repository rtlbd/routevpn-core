package devices

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/google/uuid"
)

// Core-held keys (ADR-0034). When a device registers without a public key,
// the Core generates the key pair and keeps the private key sealed with
// AES-256-GCM, so the customer can show the configuration again at any
// time. The sealing key is derived from AUTH_TOTP_ENCRYPTION_KEY with
// HKDF-SHA-256 under its own label, so it is independent of every other use
// of that secret (TOTP secrets, card numbers); `admin rotate-totp-key`
// re-seals these keys too. The key row's ID is the additional data, so a
// sealed key copied to another row does not open.

// sealedKeyLabel is the HKDF label of the sealing key. Never change it:
// stored keys would no longer open.
const sealedKeyLabel = "routevpn device private keys v1"

// SealedKeyLen is the length of a sealed private key: nonce, key, tag.
const SealedKeyLen = 12 + 32 + 16

// ErrSealedKey reports a sealed private key that cannot be opened (wrong
// server secret, or moved to another row). It never carries key material.
var ErrSealedKey = errors.New("devices: a stored private key could not be opened")

// ErrKeyGeneration reports that the Core cannot generate keys because no
// sealing key is configured.
var ErrKeyGeneration = errors.New("devices: Core-generated keys are not configured")

// KeySealer seals and opens device private keys.
type KeySealer struct {
	aead cipher.AEAD
}

// NewKeySealer derives the sealing key from the server secret
// (AUTH_TOTP_ENCRYPTION_KEY, at least 32 bytes).
func NewKeySealer(secret []byte) (*KeySealer, error) {
	return NewLabelledKeySealer(secret, sealedKeyLabel)
}

// NewLabelledKeySealer derives a sealing key for another kind of private
// key from the same secret, under its own HKDF label (engine server keys,
// ADR-0035). Keys sealed under one label never open under another.
func NewLabelledKeySealer(secret []byte, label string) (*KeySealer, error) {
	if len(secret) < 32 {
		return nil, errors.New("devices: the key sealing secret must be at least 32 bytes")
	}
	if label == "" {
		return nil, errors.New("devices: a key sealing label is required")
	}
	k, err := hkdf.Key(sha256.New, secret, nil, label, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &KeySealer{aead: aead}, nil
}

// Seal seals a 32-byte private key for the key row keyID.
func (s *KeySealer) Seal(keyID uuid.UUID, private []byte) ([]byte, error) {
	if len(private) != 32 {
		return nil, errors.New("devices: a private key must be 32 bytes")
	}
	nonce := make([]byte, s.aead.NonceSize(), SealedKeyLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	// The nonce is random (read above), not a fixed IV.
	return s.aead.Seal(nonce, nonce, private, keyID[:]), nil //nolint:gosec // G407: false positive, the nonce is random
}

// Open opens the sealed private key of the key row keyID.
func (s *KeySealer) Open(keyID uuid.UUID, sealed []byte) ([]byte, error) {
	n := s.aead.NonceSize()
	if len(sealed) != SealedKeyLen {
		return nil, ErrSealedKey
	}
	out, err := s.aead.Open(nil, sealed[:n], sealed[n:], keyID[:])
	if err != nil {
		return nil, ErrSealedKey
	}
	return out, nil
}

// Rekey opens a sealed key with s and seals it again with to. A key that
// does not open with s but does with to is returned unchanged (rotated
// false): it was re-sealed by an earlier, interrupted run.
func (s *KeySealer) Rekey(to *KeySealer, keyID uuid.UUID, sealed []byte) (out []byte, rotated bool, err error) {
	private, err := s.Open(keyID, sealed)
	if err != nil {
		if _, err2 := to.Open(keyID, sealed); err2 == nil {
			return sealed, false, nil
		}
		return nil, false, ErrSealedKey
	}
	defer clear(private)
	out, err = to.Seal(keyID, private)
	return out, err == nil, err
}

// GenerateKeyPair returns a new X25519 key pair, the private key clamped as
// `wg genkey` does (RFC 7748). The caller clears the private key.
func GenerateKeyPair() (private, public []byte, err error) {
	private = make([]byte, 32)
	if _, err := rand.Read(private); err != nil {
		return nil, nil, err
	}
	private[0] &= 248
	private[31] &= 127
	private[31] |= 64
	k, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		return nil, nil, err
	}
	return private, k.PublicKey().Bytes(), nil
}

// EncodePrivateKey renders a private key in the WireGuard base64 format.
func EncodePrivateKey(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
