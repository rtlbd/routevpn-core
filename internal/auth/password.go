// Package auth implements authentication: password hashing, sessions with
// rotating refresh tokens, JWT access tokens, e-mail verification, password
// reset, TOTP two-factor authentication and the HTTP authentication
// middleware. Design: docs/modules/auth.md.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/users"
)

// Password policy (NIST SP 800-63B: length over composition rules).
const (
	MinPasswordLength = 12
	MaxPasswordLength = 128 // runes
	maxPasswordBytes  = 1024
	saltLength        = 16
	keyLength         = 32
)

// Hasher computes and verifies Argon2id password hashes. A semaphore
// bounds concurrent hash computations so memory use stays at roughly
// Concurrency × MemoryKiB even under a login flood.
type Hasher struct {
	p     config.Argon2Config
	sem   chan struct{}
	dummy string
}

// NewHasher returns a Hasher for the given parameters.
func NewHasher(p config.Argon2Config) (*Hasher, error) {
	if p.MemoryKiB == 0 || p.Iterations == 0 || p.Parallelism == 0 || p.Concurrency < 1 {
		return nil, errors.New("auth: invalid Argon2 parameters")
	}
	h := &Hasher{p: p, sem: make(chan struct{}, p.Concurrency)}
	dummy, err := h.Hash(context.Background(), "routevpn-dummy-password-for-timing")
	if err != nil {
		return nil, err
	}
	h.dummy = dummy
	return h, nil
}

func (h *Hasher) acquire(ctx context.Context) error {
	select {
	case h.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *Hasher) release() { <-h.sem }

// Hash returns the PHC string of password.
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	if len(password) > maxPasswordBytes {
		return "", errors.New("auth: password too long")
	}
	salt := make([]byte, saltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	if err := h.acquire(ctx); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, h.p.Iterations, h.p.MemoryKiB, h.p.Parallelism, keyLength)
	h.release()
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, h.p.MemoryKiB, h.p.Iterations, h.p.Parallelism,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

type phc struct {
	memory      uint32
	iterations  uint32
	parallelism uint8
	salt, key   []byte
}

// maxStoredMemoryKiB bounds parameters read from the database, so a
// corrupted or malicious hash cannot make verification allocate unbounded
// memory.
const maxStoredMemoryKiB = 1 << 20

func parsePHC(s string) (*phc, error) {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return nil, errors.New("auth: unsupported password hash format")
	}
	var p phc
	var par uint32
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memory, &p.iterations, &par); err != nil {
		return nil, errors.New("auth: malformed password hash parameters")
	}
	if p.memory == 0 || p.memory > maxStoredMemoryKiB || p.iterations == 0 || p.iterations > 20 || par == 0 || par > 64 {
		return nil, errors.New("auth: password hash parameters out of range")
	}
	p.parallelism = uint8(par)
	var err error
	if p.salt, err = base64.RawStdEncoding.DecodeString(parts[4]); err != nil || len(p.salt) < 8 {
		return nil, errors.New("auth: malformed password hash salt")
	}
	if p.key, err = base64.RawStdEncoding.DecodeString(parts[5]); err != nil || len(p.key) < 16 {
		return nil, errors.New("auth: malformed password hash key")
	}
	return &p, nil
}

// Verify reports whether password matches the stored hash, and whether the
// hash should be upgraded to the current parameters. An account without a
// usable password (users.NoPassword) never matches, but still costs one hash
// computation so its timing matches a wrong password.
func (h *Hasher) Verify(ctx context.Context, stored, password string) (ok, rehash bool, err error) {
	if stored == users.NoPassword || len(password) > maxPasswordBytes {
		h.DummyVerify(ctx, password)
		return false, false, nil
	}
	p, err := parsePHC(stored)
	if err != nil {
		h.DummyVerify(ctx, password)
		return false, false, err
	}
	if err := h.acquire(ctx); err != nil {
		return false, false, err
	}
	key := argon2.IDKey([]byte(password), p.salt, p.iterations, p.memory, p.parallelism, uint32(len(p.key))) //nolint:gosec // len(p.key) is bounded by the hash format
	h.release()
	if subtle.ConstantTimeCompare(key, p.key) != 1 {
		return false, false, nil
	}
	rehash = p.memory != h.p.MemoryKiB || p.iterations != h.p.Iterations || p.parallelism != h.p.Parallelism ||
		len(p.key) != keyLength || len(p.salt) != saltLength
	return true, rehash, nil
}

// DummyVerify spends the same time as a real verification. Call it when the
// account does not exist, so response timing does not reveal registration.
func (h *Hasher) DummyVerify(ctx context.Context, password string) {
	p, err := parsePHC(h.dummy)
	if err != nil {
		return
	}
	if len(password) > maxPasswordBytes {
		password = password[:maxPasswordBytes]
	}
	if h.acquire(ctx) != nil {
		return
	}
	_ = argon2.IDKey([]byte(password), p.salt, p.iterations, p.memory, p.parallelism, keyLength)
	h.release()
}

// ValidatePassword applies the password policy. email is the account's
// address; a password equal to it, or to its local part, is rejected.
func ValidatePassword(password, email string) error {
	n := utf8.RuneCountInString(password)
	reason := ""
	switch {
	case !utf8.ValidString(password):
		reason = "must be valid UTF-8"
	case n < MinPasswordLength:
		reason = fmt.Sprintf("must be at least %d characters", MinPasswordLength)
	case n > MaxPasswordLength || len(password) > maxPasswordBytes:
		reason = fmt.Sprintf("must be at most %d characters", MaxPasswordLength)
	case strings.TrimSpace(password) == "":
		reason = "must not be blank"
	case strings.IndexFunc(password, unicode.IsControl) >= 0:
		reason = "must not contain control characters"
	case allSameRune(password):
		reason = "must not repeat a single character"
	case email != "" && (strings.EqualFold(password, email) || strings.EqualFold(password, localPart(email))):
		reason = "must not be your e-mail address"
	}
	if reason == "" {
		return nil
	}
	return &users.ValidationError{Fields: []users.FieldError{{Field: "password", Reason: reason}}}
}

func allSameRune(s string) bool {
	first, _ := utf8.DecodeRuneInString(s)
	for _, r := range s {
		if r != first {
			return false
		}
	}
	return true
}

func localPart(email string) string {
	if i := strings.LastIndexByte(email, '@'); i > 0 {
		return email[:i]
	}
	return email
}
