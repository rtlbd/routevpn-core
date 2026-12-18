package auth

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/valkey-io/valkey-go"
)

func TestValkeyCeremonies(t *testing.T) {
	addr := os.Getenv("ROUTEVPN_TEST_VALKEY_ADDR")
	if addr == "" {
		t.Skip("integration test skipped: ROUTEVPN_TEST_VALKEY_ADDR is not set (run `make test-integration`)")
	}
	c, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{addr}, Password: os.Getenv("ROUTEVPN_TEST_VALKEY_PASSWORD"), DisableCache: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	ctx := context.Background()
	s := NewValkeyCeremonies(c)
	id := uuid.NewString()

	if v, err := s.Take(ctx, id); err != nil || v != nil {
		t.Fatalf("unknown: %q %v", v, err)
	}
	if err := s.Put(ctx, id, []byte("value\x00bytes"), time.Minute); err != nil {
		t.Fatal(err)
	}
	// The key is a hash of the ID, with an expiry.
	key := s.storageKey(id)
	if strings.Contains(key, id) {
		t.Fatalf("key %q holds the ID", key)
	}
	if ttl, err := c.Do(ctx, c.B().Ttl().Key(key).Build()).AsInt64(); err != nil || ttl <= 0 || ttl > 60 {
		t.Fatalf("ttl %d %v", ttl, err)
	}
	// Taken once, even by concurrent requests.
	var (
		wg   sync.WaitGroup
		wins atomic.Int32
	)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := s.Take(ctx, id)
			if err != nil {
				t.Error(err)
				return
			}
			if v != nil {
				if string(v) != "value\x00bytes" {
					t.Errorf("value %q", v)
				}
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("taken %d times", wins.Load())
	}
	// Expired.
	if err := s.Put(ctx, id, []byte("x"), time.Second); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1500 * time.Millisecond)
	if v, err := s.Take(ctx, id); err != nil || v != nil {
		t.Fatalf("expired: %q %v", v, err)
	}
}
