package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/valkey-io/valkey-go"
)

// CeremonyStore keeps the server side of a WebAuthn ceremony between its
// two requests (ADR-0043). Values are safe to lose: a lost ceremony is
// started again. Take must remove the value it returns atomically, so that
// a ceremony completes at most once.
type CeremonyStore interface {
	// Put stores value under key for ttl.
	Put(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// Take returns and removes the value under key; nil when there is none
	// (unknown, used or expired).
	Take(ctx context.Context, key string) ([]byte, error)
}

// ValkeyCeremonies is the CeremonyStore of the API: one Valkey key per
// ceremony, with an expiry, taken with GETDEL.
type ValkeyCeremonies struct {
	client valkey.Client
}

// NewValkeyCeremonies returns a CeremonyStore on client.
func NewValkeyCeremonies(client valkey.Client) *ValkeyCeremonies {
	return &ValkeyCeremonies{client: client}
}

// storageKey hashes the ceremony ID, so that the keys in Valkey cannot be
// sent back as ceremony IDs.
func (ValkeyCeremonies) storageKey(key string) string {
	sum := sha256.Sum256([]byte("routevpn passkey ceremony\x00" + key))
	return "pk:ceremony:" + hex.EncodeToString(sum[:])
}

// Put implements CeremonyStore.
func (v *ValkeyCeremonies) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	c := v.client
	if err := c.Do(ctx, c.B().Set().Key(v.storageKey(key)).Value(valkey.BinaryString(value)).Ex(ttl).Build()).Error(); err != nil {
		return fmt.Errorf("auth: store passkey ceremony: %w", err)
	}
	return nil
}

// Take implements CeremonyStore.
func (v *ValkeyCeremonies) Take(ctx context.Context, key string) ([]byte, error) {
	c := v.client
	b, err := c.Do(ctx, c.B().Getdel().Key(v.storageKey(key)).Build()).AsBytes()
	if valkey.IsValkeyNil(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("auth: take passkey ceremony: %w", err)
	}
	return b, nil
}
