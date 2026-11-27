package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/config"
	"github.com/routetechnologies/routevpn-core/internal/users"
)

var fastArgon = config.Argon2Config{MemoryKiB: 19456, Iterations: 1, Parallelism: 1, Concurrency: 2}

func newHasher(t testing.TB, p config.Argon2Config) *Hasher {
	t.Helper()
	h, err := NewHasher(p)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHashAndVerify(t *testing.T) {
	h := newHasher(t, fastArgon)
	ctx := context.Background()
	hash, err := h.Hash(ctx, "correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=19456,t=1,p=1$") {
		t.Fatalf("unexpected PHC string: %s", hash)
	}
	if strings.Contains(hash, "correct horse") {
		t.Fatal("password leaked into hash")
	}
	ok, rehash, err := h.Verify(ctx, hash, "correct horse battery staple")
	if err != nil || !ok || rehash {
		t.Fatalf("verify: ok=%v rehash=%v err=%v", ok, rehash, err)
	}
	if ok, _, _ := h.Verify(ctx, hash, "correct horse battery stapl"); ok {
		t.Fatal("wrong password accepted")
	}
	other, _ := h.Hash(ctx, "correct horse battery staple")
	if other == hash {
		t.Fatal("salts must be random")
	}
}

func TestRehashOnParameterChange(t *testing.T) {
	ctx := context.Background()
	old := newHasher(t, fastArgon)
	hash, _ := old.Hash(ctx, "a long enough password")
	stronger := newHasher(t, config.Argon2Config{MemoryKiB: 19456, Iterations: 2, Parallelism: 1, Concurrency: 1})
	ok, rehash, err := stronger.Verify(ctx, hash, "a long enough password")
	if err != nil || !ok || !rehash {
		t.Fatalf("old hash must verify and ask for rehash: ok=%v rehash=%v err=%v", ok, rehash, err)
	}
}

func TestVerifyRejectsUnusableAndMalformedHashes(t *testing.T) {
	h := newHasher(t, fastArgon)
	ctx := context.Background()
	if ok, _, err := h.Verify(ctx, users.NoPassword, ""); ok || err != nil {
		t.Fatalf("no-password account: ok=%v err=%v", ok, err)
	}
	for _, bad := range []string{
		"plaintext",
		"$argon2i$v=19$m=19456,t=1,p=1$c2FsdHNhbHQ$a2V5a2V5a2V5a2V5a2V5",
		"$argon2id$v=19$m=999999999,t=1,p=1$c2FsdHNhbHQ$a2V5a2V5a2V5a2V5a2V5", // memory bomb
		"$argon2id$v=19$m=19456,t=1,p=1$!!$a2V5",
	} {
		ok, _, err := h.Verify(ctx, bad, "whatever password")
		if ok || err == nil {
			t.Errorf("%q: ok=%v err=%v", bad, ok, err)
		}
	}
}

func TestDummyVerifyCostsAboutTheSame(t *testing.T) {
	h := newHasher(t, config.Argon2Config{MemoryKiB: 19456, Iterations: 2, Parallelism: 1, Concurrency: 1})
	ctx := context.Background()
	hash, _ := h.Hash(ctx, "real password here")
	measure := func(f func()) time.Duration {
		start := time.Now()
		for i := 0; i < 3; i++ {
			f()
		}
		return time.Since(start)
	}
	real := measure(func() { _, _, _ = h.Verify(ctx, hash, "wrong password here") })
	dummy := measure(func() { h.DummyVerify(ctx, "wrong password here") })
	missing := measure(func() { _, _, _ = h.Verify(ctx, users.NoPassword, "wrong password here") })
	// Loose bounds: same order of magnitude, never near-zero.
	for name, d := range map[string]time.Duration{"dummy": dummy, "no-password": missing} {
		if d < real/3 || d > real*3 {
			t.Errorf("%s verification took %s vs real %s; timing reveals account existence", name, d, real)
		}
	}
}

func TestConcurrencyLimitHonoursContext(t *testing.T) {
	h := newHasher(t, config.Argon2Config{MemoryKiB: 19456, Iterations: 1, Parallelism: 1, Concurrency: 1})
	h.sem <- struct{}{} // occupy the only slot
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(ctx, "some password text"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for a slot must honour the context, got %v", err)
	}
	<-h.sem
}

func TestValidatePassword(t *testing.T) {
	if err := ValidatePassword("correct horse battery staple", "user@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePassword("পাসওয়ার্ড-বাংলায়-১২৩", "user@example.com"); err != nil {
		t.Fatalf("non-ASCII passwords must be allowed: %v", err)
	}
	for _, bad := range []string{
		"short",
		strings.Repeat("a", 12),
		strings.Repeat("ab", 65),
		"            ",
		"has\x00nullbyte!!",
		"user@example.com",
		"USER@EXAMPLE.COM",
		"\xff\xfe invalid utf8!!",
	} {
		var ve *users.ValidationError
		if err := ValidatePassword(bad, "user@example.com"); !errors.As(err, &ve) {
			t.Errorf("%q should be rejected", bad)
		}
	}
	// Local part of the e-mail as the password.
	if err := ValidatePassword("averylonguser", "averylonguser@example.com"); err == nil {
		t.Error("local part as password must be rejected")
	}
}
