package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // HMAC-SHA1 is mandated by RFC 6238 and every authenticator app
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TOTP parameters (RFC 6238 defaults understood by all authenticator apps).
const (
	totpSecretBytes = 20
	totpDigits      = 6
	totpPeriod      = 30 * time.Second
	// totpSkew accepts the previous and next step to tolerate clock drift.
	totpSkew = 1
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random TOTP secret.
func NewTOTPSecret() ([]byte, error) {
	s := make([]byte, totpSecretBytes)
	_, err := rand.Read(s)
	return s, err
}

// EncodeTOTPSecret renders a secret for manual entry in an authenticator.
func EncodeTOTPSecret(secret []byte) string { return b32.EncodeToString(secret) }

func totpStep(t time.Time) int64 { return t.Unix() / int64(totpPeriod/time.Second) }

// hotp implements RFC 4226 with dynamic truncation.
func hotp(secret []byte, counter int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter)) //nolint:gosec // time steps are non-negative
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff) % 1000000
	return fmt.Sprintf("%0*d", totpDigits, code)
}

// TOTPCode returns the code for time t (used by tests and tooling).
func TOTPCode(secret []byte, t time.Time) string { return hotp(secret, totpStep(t)) }

// ValidateTOTP checks a 6-digit code against steps now-1..now+1, accepting
// only steps strictly after lastUsedStep (replay protection). It returns
// the matched step.
func ValidateTOTP(secret []byte, code string, now time.Time, lastUsedStep int64) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits {
		return 0, false
	}
	for _, c := range code {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	current := totpStep(now)
	matched := int64(-1)
	// Check every candidate (constant work) and keep the latest match.
	for step := current - totpSkew; step <= current+totpSkew; step++ {
		if subtle.ConstantTimeCompare([]byte(hotp(secret, step)), []byte(code)) == 1 && step > lastUsedStep {
			matched = step
		}
	}
	if matched < 0 {
		return 0, false
	}
	return matched, true
}

// TOTPURI returns the otpauth:// provisioning URI for QR codes.
func TOTPURI(issuer, account string, secret []byte) string {
	label := url.PathEscape(issuer + ":" + account)
	q := url.Values{}
	q.Set("secret", EncodeTOTPSecret(secret))
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(totpDigits))
	q.Set("period", fmt.Sprint(int(totpPeriod/time.Second)))
	return "otpauth://totp/" + label + "?" + q.Encode()
}

// SecretBox encrypts TOTP secrets at rest with AES-256-GCM. The user ID is
// bound as additional data, so a ciphertext copied to another user's row
// does not decrypt.
type SecretBox struct {
	aead cipher.AEAD
}

// NewSecretBox returns a box for a 32-byte key.
func NewSecretBox(key []byte) (*SecretBox, error) {
	if len(key) != 32 {
		return nil, errors.New("auth: TOTP encryption key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

func totpAAD(userID uuid.UUID) []byte { return []byte("routevpn.totp.v1:" + userID.String()) }

// Seal encrypts a secret for userID; the result is nonce || ciphertext.
func (b *SecretBox) Seal(userID uuid.UUID, secret []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return b.aead.Seal(nonce, nonce, secret, totpAAD(userID)), nil
}

// Open decrypts a sealed secret for userID.
func (b *SecretBox) Open(userID uuid.UUID, sealed []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead() {
		return nil, errors.New("auth: sealed TOTP secret too short")
	}
	out, err := b.aead.Open(nil, sealed[:n], sealed[n:], totpAAD(userID))
	if err != nil {
		return nil, errors.New("auth: TOTP secret cannot be decrypted (wrong key or tampered)")
	}
	return out, nil
}

// Recovery codes: 10 single-use codes of 10 characters (50 bits each) from
// an alphabet without look-alike characters, shown as "xxxxx-xxxxx".
const (
	recoveryCodeCount  = 10
	recoveryCodeLength = 10
	recoveryAlphabet   = "abcdefghjkmnpqrstuvwxyz23456789"
)

// NewRecoveryCodes returns display codes and their storage hashes.
func NewRecoveryCodes() ([]string, [][]byte, error) {
	codes := make([]string, recoveryCodeCount)
	hashes := make([][]byte, recoveryCodeCount)
	seen := map[string]bool{}
	for i := 0; i < recoveryCodeCount; {
		raw := make([]byte, recoveryCodeLength)
		buf := make([]byte, recoveryCodeLength)
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, err
		}
		for j, v := range buf {
			// 248 = largest multiple of len(alphabet) (31) <= 256: rejection
			// sampling keeps the distribution uniform.
			if v >= 248 {
				raw = nil
				break
			}
			raw[j] = recoveryAlphabet[int(v)%len(recoveryAlphabet)]
		}
		if raw == nil || seen[string(raw)] {
			continue
		}
		seen[string(raw)] = true
		codes[i] = string(raw[:5]) + "-" + string(raw[5:])
		hashes[i] = HashRecoveryCode(string(raw))
		i++
	}
	return codes, hashes, nil
}

// NormalizeRecoveryCode strips separators and case; it returns "" if the
// input cannot be a recovery code.
func NormalizeRecoveryCode(s string) string {
	s = strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(s)))
	if len(s) != recoveryCodeLength {
		return ""
	}
	for _, c := range s {
		if !strings.ContainsRune(recoveryAlphabet, c) {
			return ""
		}
	}
	return s
}

// HashRecoveryCode hashes a normalised recovery code for storage.
func HashRecoveryCode(normalized string) []byte {
	h := sha256.Sum256([]byte("routevpn.recovery.v1:" + normalized))
	return h[:]
}
