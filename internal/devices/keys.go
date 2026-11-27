package devices

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
)

// ErrInvalidPublicKey reports a public key that is not a usable WireGuard /
// AmneziaWG key.
var ErrInvalidPublicKey = errors.New("devices: invalid public key")

// publicKeyLength is the length of a WireGuard public key in standard base64
// (32 bytes with padding).
const publicKeyLength = 44

var (
	probeOnce sync.Once
	probeKey  *ecdh.PrivateKey
	probeErr  error
)

func probe() (*ecdh.PrivateKey, error) {
	probeOnce.Do(func() { probeKey, probeErr = ecdh.X25519().GenerateKey(rand.Reader) })
	return probeKey, probeErr
}

// ParsePublicKey validates a client-generated X25519 public key in standard
// base64 (the WireGuard format) and returns its 32 bytes. It rejects:
//
//   - anything that is not exactly 32 bytes of strict, padded base64;
//   - non-canonical encodings (top bit set, or u >= 2^255-19), so that one
//     point cannot be registered twice under different encodings;
//   - low-order points (including all-zero), with which a tunnel's shared
//     secret would be predictable; detected by crypto/ecdh, which refuses an
//     X25519 exchange that yields the all-zero output.
func ParsePublicKey(s string) ([]byte, error) {
	if len(s) != publicKeyLength {
		return nil, ErrInvalidPublicKey
	}
	b, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, ErrInvalidPublicKey
	}
	if !canonical(b) {
		return nil, ErrInvalidPublicKey
	}
	pub, err := ecdh.X25519().NewPublicKey(b)
	if err != nil {
		return nil, ErrInvalidPublicKey
	}
	k, err := probe()
	if err != nil {
		return nil, err
	}
	if _, err := k.ECDH(pub); err != nil {
		return nil, ErrInvalidPublicKey
	}
	return b, nil
}

// canonical reports whether b (little-endian) encodes a field element below
// p = 2^255 - 19 with the unused top bit clear.
func canonical(b []byte) bool {
	if b[31]&0x80 != 0 {
		return false
	}
	if b[31] != 0x7f {
		return true
	}
	for i := 30; i >= 1; i-- {
		if b[i] != 0xff {
			return true
		}
	}
	return b[0] < 0xed
}

// EncodePublicKey renders a stored key in the WireGuard base64 format.
func EncodePublicKey(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
