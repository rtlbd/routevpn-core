package dbtest

import (
	"context"
	"sync"
	"testing"
	"time"
)

// go test ./... runs test packages as parallel processes that all set up
// the same cluster-wide role; each setupAppRole call here stands for one of
// them (its own connection, no retries). Unserialised, ALTER ROLE fails with
// "tuple concurrently updated".
func TestSetupAppRoleConcurrent(t *testing.T) {
	NewMigratedPool(t) // the migrations create the group role; the role is set up once
	admin := AdminURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	const n = 32
	var wg sync.WaitGroup
	errs := make(chan error, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- setupAppRole(ctx, admin)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("setupAppRole: %v", err)
		}
	}
}
