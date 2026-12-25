package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
)

func TestValidKey(t *testing.T) {
	for _, k := range []string{"12345678", uuid.NewString(), strings.Repeat("x", 200), "a!b#c$d%e^"} {
		if !ValidKey(k) {
			t.Errorf("%q rejected", k)
		}
	}
	for _, k := range []string{"", "1234567", strings.Repeat("x", 201), "has space1", "tab\there1", "ünïcödé-key"} {
		if ValidKey(k) {
			t.Errorf("%q accepted", k)
		}
	}
}

// testKey derives a request hash key from a secret of 32 bytes of seed.
func testKey(t *testing.T, seed byte) []byte {
	t.Helper()
	k, err := DeriveKey(bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRequestHashIsKeyed(t *testing.T) {
	req := func(query string) *http.Request { return httptest.NewRequest(http.MethodPost, "/x"+query, nil) }
	k1, k2 := testKey(t, 1), testKey(t, 2)
	body := []byte(`{"email":"a@example.com","password":"a handed over passphrase"}`)
	base := requestHash(k1, req(""), body)
	if len(base) != sha256.Size || !bytes.Equal(base, requestHash(k1, req(""), body)) {
		t.Fatal("the hash is not stable")
	}
	plain := sha256.Sum256(append([]byte{0}, body...))
	for name, other := range map[string][]byte{
		"another key":   requestHash(k2, req(""), body),
		"another body":  requestHash(k1, req(""), []byte(`{"email":"a@example.com","password":"another passphrase"}`)),
		"another query": requestHash(k1, req("?a=1"), body),
		"plain SHA-256": plain[:],
	} {
		if bytes.Equal(base, other) {
			t.Errorf("%s: same hash", name)
		}
	}
}

func TestKeys(t *testing.T) {
	if _, err := DeriveKey(make([]byte, 31)); !errors.Is(err, ErrKey) {
		t.Fatalf("short secret: %v", err)
	}
	if k1, k2 := testKey(t, 1), testKey(t, 1); len(k1) != KeySize || !bytes.Equal(k1, k2) || bytes.Equal(k1, bytes.Repeat([]byte{1}, 32)) {
		t.Fatal("derivation is not deterministic, or returns the secret")
	}
	if _, err := NewStore(nil, make([]byte, 16)); !errors.Is(err, ErrKey) {
		t.Fatalf("short key: %v", err)
	}
}

type fixture struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *Store
	calls atomic.Int64
	h     http.Handler
}

func newFixture(t *testing.T, inner http.HandlerFunc) *fixture {
	t.Helper()
	pool, _ := dbtest.NewMigratedPool(t)
	store, err := NewStore(pool, testKey(t, 1))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pool: pool, store: store}
	counting := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		inner(w, r)
	})
	f.h = f.store.Middleware(logger.Discard())(counting)
	return f
}

func (f *fixture) user() uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(),
		`INSERT INTO users (email, password_hash) VALUES ($1, '!') RETURNING id`, uuid.NewString()+"@example.com").Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) do(user uuid.UUID, path, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set(HeaderKey, key)
	}
	if user != uuid.Nil {
		req = req.WithContext(authctx.With(req.Context(), &authctx.Principal{UserID: user}))
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func created(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", "/things/42")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write([]byte(`{"data":{"id":"` + uuid.NewString() + `"}}`))
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return env.Error.Code
}

func TestReplayAndMismatch(t *testing.T) {
	f := newFixture(t, created)
	u := f.user()

	first := f.do(u, "/things", "key-00000001", `{"a":1}`)
	if first.Code != 201 || first.Header().Get(HeaderReplayed) != "" {
		t.Fatalf("first: %d %v", first.Code, first.Header())
	}
	again := f.do(u, "/things", "key-00000001", `{"a":1}`)
	if again.Code != 201 || again.Body.String() != first.Body.String() ||
		again.Header().Get(HeaderReplayed) != "true" || again.Header().Get("Location") != "/things/42" ||
		again.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("replay: %d %q %v", again.Code, again.Body.String(), again.Header())
	}
	if f.calls.Load() != 1 {
		t.Fatalf("handler ran %d times", f.calls.Load())
	}
	// Same key, different body.
	if rec := f.do(u, "/things", "key-00000001", `{"a":2}`); rec.Code != 409 || errCode(t, rec) != "conflict" {
		t.Fatalf("mismatch: %d %s", rec.Code, rec.Body.String())
	}
	// The key is scoped: another path, another user and no key all run.
	f.do(u, "/other", "key-00000001", `{"a":1}`)
	f.do(f.user(), "/things", "key-00000001", `{"a":1}`)
	f.do(u, "/things", "", `{"a":1}`)
	f.do(u, "/things", "", `{"a":1}`)
	if f.calls.Load() != 5 {
		t.Fatalf("handler ran %d times, want 5", f.calls.Load())
	}
	if rec := f.do(u, "/things", "bad key", `{}`); rec.Code != 400 {
		t.Fatalf("invalid key: %d", rec.Code)
	}
	if rec := f.do(uuid.Nil, "/things", "key-00000002", `{}`); rec.Code != 401 {
		t.Fatalf("no principal: %d", rec.Code)
	}
}

func TestServerErrorsAreNotStored(t *testing.T) {
	var fail atomic.Bool
	fail.Store(true)
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	u := f.user()
	if rec := f.do(u, "/x", "key-00000003", `{}`); rec.Code != 503 {
		t.Fatal(rec.Code)
	}
	fail.Store(false)
	if rec := f.do(u, "/x", "key-00000003", `{}`); rec.Code != 204 {
		t.Fatalf("retry after 5xx must run again: %d", rec.Code)
	}
	// 204 with an empty body is stored and replayed.
	if rec := f.do(u, "/x", "key-00000003", `{}`); rec.Code != 204 || rec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("204 replay: %d %v", rec.Code, rec.Header())
	}
	if f.calls.Load() != 2 {
		t.Fatalf("calls %d", f.calls.Load())
	}
	// Client errors are stored like successes.
	f2 := newFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusConflict) })
	u2 := f2.user()
	f2.do(u2, "/x", "key-00000004", `{}`)
	if rec := f2.do(u2, "/x", "key-00000004", `{}`); rec.Code != 409 || rec.Header().Get(HeaderReplayed) != "true" || f2.calls.Load() != 1 {
		t.Fatalf("4xx replay: %d %d", rec.Code, f2.calls.Load())
	}
}

func TestLongPathAndInformationalStatus(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		// An interim 1xx must not become the stored status.
		w.WriteHeader(http.StatusEarlyHints)
		w.WriteHeader(http.StatusCreated)
	})
	u := f.user()
	long := "/" + strings.Repeat("a", maxPathLength)
	if rec := f.do(u, long, "key-00000005", `{}`); rec.Code != 400 || f.calls.Load() != 0 {
		t.Fatalf("long path: %d, calls %d", rec.Code, f.calls.Load())
	}
	if rec := f.do(u, "/x", "key-00000006", `{}`); rec.Code != 201 {
		t.Fatalf("first: %d", rec.Code)
	}
	if rec := f.do(u, "/x", "key-00000006", `{}`); rec.Code != 201 || rec.Header().Get(HeaderReplayed) != "true" || f.calls.Load() != 1 {
		t.Fatalf("replay: %d %v calls %d", rec.Code, rec.Header(), f.calls.Load())
	}
}

func TestPanicReleasesKey(t *testing.T) {
	var panicNow atomic.Bool
	panicNow.Store(true)
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if panicNow.Load() {
			panic("boom")
		}
		w.WriteHeader(http.StatusOK)
	})
	u := f.user()
	func() {
		defer func() { _ = recover() }()
		f.do(u, "/x", "key-00000005", `{}`)
	}()
	panicNow.Store(false)
	if rec := f.do(u, "/x", "key-00000005", `{}`); rec.Code != 200 || rec.Header().Get(HeaderReplayed) != "" {
		t.Fatalf("after panic: %d", rec.Code)
	}
}

func TestConcurrentRequestsRunOnce(t *testing.T) {
	release := make(chan struct{})
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		created(w, r)
	})
	u := f.user()
	const n = 8
	var wg sync.WaitGroup
	codes := make(chan *httptest.ResponseRecorder, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- f.do(u, "/things", "key-00000006", `{"a":1}`)
		}()
	}
	// Let the losers observe the in-progress record, then finish the winner.
	deadline := time.Now().Add(5 * time.Second)
	for len(codes) < n-1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	close(codes)
	var ok, inProgress int
	for rec := range codes {
		switch {
		case rec.Code == 201:
			ok++
		case rec.Code == 409 && rec.Header().Get("Retry-After") == "1":
			inProgress++
		default:
			t.Errorf("unexpected %d %s", rec.Code, rec.Body.String())
		}
	}
	if ok != 1 || inProgress != n-1 || f.calls.Load() != 1 {
		t.Fatalf("ok=%d inProgress=%d calls=%d", ok, inProgress, f.calls.Load())
	}
}

func TestExpiryAndCleanup(t *testing.T) {
	f := newFixture(t, created)
	u := f.user()
	f.do(u, "/things", "key-00000007", `{}`)
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE idempotency_keys SET created_at = now() - interval '2 days', expires_at = now() - interval '1 day'`); err != nil {
		t.Fatal(err)
	}
	// An expired record does not replay: the request runs again.
	if rec := f.do(u, "/things", "key-00000007", `{}`); rec.Code != 201 || rec.Header().Get(HeaderReplayed) != "" {
		t.Fatalf("after expiry: %d %v", rec.Code, rec.Header())
	}
	f.do(u, "/things", "key-00000008", `{}`)
	if _, err := f.pool.Exec(context.Background(),
		`UPDATE idempotency_keys SET created_at = now() - interval '2 days', expires_at = now() - interval '1 day' WHERE key = 'key-00000008'`); err != nil {
		t.Fatal(err)
	}
	n, err := f.store.DeleteExpired(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
	var left int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM idempotency_keys`).Scan(&left)
	if left != 1 {
		t.Fatalf("left %d", left)
	}
}

// charging is a fixture whose handler adds a row to a table in Apply and
// answers 500 when that fails, over a pool whose commits can be cut.
func charging(t *testing.T, inner func(ctx context.Context, tx pgx.Tx) error) (*fixture, *dbtest.Commits, func() int) {
	t.Helper()
	var faults *dbtest.Commits
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		err := Apply(r.Context(), faults.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(r.Context(), `INSERT INTO users (email, password_hash) VALUES (gen_random_uuid() || '@charged.test', '!')`); err != nil {
				return err
			}
			if inner != nil {
				return inner(r.Context(), tx)
			}
			return nil
		})
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		created(w, r)
	})
	faults = dbtest.NewCommits(t, f.pool.Config().ConnString())
	return f, faults, func() int {
		t.Helper()
		var n int
		if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE email LIKE '%@charged.test'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
}

func TestLostCommitIsNotCarriedOutAgain(t *testing.T) {
	for name, fault := range map[string]dbtest.CommitFault{"answer lost": dbtest.AnswerLost, "commit late": dbtest.CommitLate} {
		t.Run(name, func(t *testing.T) {
			f, faults, charged := charging(t, nil)
			u := f.user()
			faults.Fail(fault)
			// The first answer already says what happened, and so does every
			// repeat.
			for range 3 {
				if rec := f.do(u, "/x", "key-lost-0001", `{}`); rec.Code != 409 || errCode(t, rec) != "already_done" || rec.Header().Get("Retry-After") != "" {
					t.Fatalf("got %d %s", rec.Code, rec.Body.String())
				}
			}
			if faults.Failed() != 1 || charged() != 1 || f.calls.Load() != 1 {
				t.Fatalf("faults %d, charged %d, calls %d", faults.Failed(), charged(), f.calls.Load())
			}
			if rec := f.do(u, "/x", "key-lost-0001", `{"a":1}`); errCode(t, rec) != "conflict" {
				t.Fatalf("another request with the key: %d %s", rec.Code, rec.Body.String())
			}
			// Another key is another operation.
			if rec := f.do(u, "/x", "key-lost-0002", `{}`); rec.Code != 201 || charged() != 2 {
				t.Fatalf("new key: %d, charged %d", rec.Code, charged())
			}
		})
	}
}

func TestNothingCommittedRunsAgain(t *testing.T) {
	t.Run("commit lost", func(t *testing.T) {
		f, faults, charged := charging(t, nil)
		u := f.user()
		faults.Fail(dbtest.CommitLost)
		if rec := f.do(u, "/x", "key-lost-0003", `{}`); rec.Code != 500 || charged() != 0 {
			t.Fatalf("first: %d, charged %d", rec.Code, charged())
		}
		if rec := f.do(u, "/x", "key-lost-0003", `{}`); rec.Code != 201 || charged() != 1 {
			t.Fatalf("retry: %d, charged %d", rec.Code, charged())
		}
		if rec := f.do(u, "/x", "key-lost-0003", `{}`); rec.Header().Get(HeaderReplayed) != "true" || charged() != 1 {
			t.Fatalf("replay: %d, charged %d", rec.Code, charged())
		}
	})
	t.Run("operation failed", func(t *testing.T) {
		var fail atomic.Bool
		fail.Store(true)
		f, _, charged := charging(t, func(context.Context, pgx.Tx) error {
			if fail.Load() {
				return errors.New("no")
			}
			return nil
		})
		u := f.user()
		if rec := f.do(u, "/x", "key-lost-0004", `{}`); rec.Code != 500 || charged() != 0 {
			t.Fatalf("first: %d, charged %d", rec.Code, charged())
		}
		fail.Store(false)
		if rec := f.do(u, "/x", "key-lost-0004", `{}`); rec.Code != 201 || charged() != 1 {
			t.Fatalf("retry: %d, charged %d", rec.Code, charged())
		}
	})
	t.Run("without a key", func(t *testing.T) {
		f, _, charged := charging(t, nil)
		u := f.user()
		for range 2 {
			if rec := f.do(u, "/x", "", `{}`); rec.Code != 201 {
				t.Fatal(rec.Code)
			}
		}
		if charged() != 2 {
			t.Fatalf("charged %d", charged())
		}
	})
}

// A failure after the commit, or a panic, does not free the key either.
func TestFailureAfterTheCommit(t *testing.T) {
	var pool *pgxpool.Pool
	var crash atomic.Bool
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if err := Apply(r.Context(), pool, func(pgx.Tx) error { return nil }); err != nil {
			t.Error(err)
		}
		if crash.Load() {
			panic("boom")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	pool = f.pool
	u := f.user()
	if rec := f.do(u, "/x", "key-lost-0005", `{}`); errCode(t, rec) != "already_done" {
		t.Fatalf("503 after the commit: %d %s", rec.Code, rec.Body.String())
	}
	crash.Store(true)
	func() {
		defer func() { _ = recover() }()
		f.do(u, "/x", "key-lost-0006", `{}`)
	}()
	if rec := f.do(u, "/x", "key-lost-0006", `{}`); errCode(t, rec) != "already_done" || f.calls.Load() != 2 {
		t.Fatalf("after a panic: %d %s, calls %d", rec.Code, rec.Body.String(), f.calls.Load())
	}
}

// The response of a slow request is stored as well.
func TestSlowRequestIsStored(t *testing.T) {
	f := newFixture(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(1500 * time.Millisecond)
		created(w, r)
	})
	f.store.bookkeeping = time.Second
	u := f.user()
	first := f.do(u, "/x", "key-slow-0001", `{}`)
	if rec := f.do(u, "/x", "key-slow-0001", `{}`); rec.Header().Get(HeaderReplayed) != "true" || rec.Body.String() != first.Body.String() {
		t.Fatalf("replay: %d %s", rec.Code, rec.Body.String())
	}
}
