// Package idempotency implements the Idempotency-Key contract for POST
// endpoints (docs/api/api-conventions.md#idempotency, ADR-0015):
//
//   - the first request with a key runs, and its response (status, a few
//     headers, body) is stored for 24 hours, scoped to (principal, method,
//     path, key);
//   - repeating it with the same body replays the stored response with
//     "Idempotent-Replayed: true";
//   - the same key with a different body, or while the first request is still
//     running, gets 409 conflict;
//   - 5xx responses are not stored, so the client can retry, unless the
//     operation was carried out all the same (Apply, ADR-0057): then the
//     answer is 409 already_done, now and for every repeat.
//
// The request is compared by a keyed hash (HMAC-SHA-256 under a key derived
// from a server secret, DeriveKey), never stored itself: some bodies hold a
// password (ADR-0045), and a plain hash of a body whose other fields are
// known could be guessed offline from a copy of the database.
//
// The guiding rule is that an operation whose outcome is unknown is never run
// a second time: a record that stays in_progress (for example because the
// process crashed after the handler committed) blocks retries until it
// expires rather than risking a duplicate side effect.
package idempotency

import (
	"bytes"
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/authctx"
	"github.com/rtlbd/routevpn-core/internal/platform/httpx"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
)

// Header names.
const (
	HeaderKey      = "Idempotency-Key"
	HeaderReplayed = "Idempotent-Replayed"
)

// TTL is how long a completed response is kept.
const TTL = 24 * time.Hour

// maxStoredBody and maxPathLength mirror the database CHECK constraints.
const (
	maxStoredBody = 1 << 20
	maxPathLength = 512
)

// storedHeaders are the response headers replayed with a stored response.
var storedHeaders = []string{"Content-Type", "Location"}

// KeySize is the length of the request hash key.
const KeySize = 32

// ErrKey means the request hash key, or the secret it is derived from, is
// unusable.
var ErrKey = errors.New("idempotency: the request hash key must be 32 bytes, derived from a secret of at least 32 bytes")

// DeriveKey derives the request hash key from a server secret (the TOTP
// encryption key) with HKDF-SHA-256 under its own label, so it is
// independent of every other use of the secret.
func DeriveKey(secret []byte) ([]byte, error) {
	if len(secret) < 32 {
		return nil, ErrKey
	}
	return hkdf.Key(sha256.New, secret, nil, "routevpn idempotency request hash v1", KeySize)
}

// Store persists idempotency records in PostgreSQL.
type Store struct {
	pool *pgxpool.Pool
	ttl  time.Duration
	key  []byte
	// bookkeeping bounds what is stored about a request after its handler
	// returned.
	bookkeeping time.Duration
}

// NewStore returns a store using pool that hashes requests under key
// (DeriveKey).
func NewStore(pool *pgxpool.Pool, key []byte) (*Store, error) {
	if len(key) != KeySize {
		return nil, ErrKey
	}
	return &Store{pool: pool, ttl: TTL, key: bytes.Clone(key), bookkeeping: 5 * time.Second}, nil
}

// ValidKey reports whether k is an acceptable key: 8-200 printable ASCII
// characters without spaces.
func ValidKey(k string) bool {
	if len(k) < 8 || len(k) > 200 {
		return false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

type record struct {
	ID          int64
	Status      string
	RequestHash []byte
	RespStatus  *int
	RespHeaders map[string]string
	RespBody    []byte
	Applied     bool
	Expired     bool
}

// requestHash identifies a request's query and body. Records stored before
// the hash was keyed hold a plain SHA-256: a retry across that upgrade does
// not match and is answered 409 until the record expires (24 hours).
func requestHash(key []byte, r *http.Request, body []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(r.URL.RawQuery))
	h.Write([]byte{0})
	h.Write(body)
	return h.Sum(nil)
}

// claim inserts an in_progress record; it returns the new record ID, or the
// existing record when the key is already taken.
func (s *Store) claim(ctx context.Context, principal uuid.UUID, method, path, key string, hash []byte) (int64, *record, error) {
	for attempt := 0; attempt < 2; attempt++ {
		var id int64
		err := s.pool.QueryRow(ctx, `
			INSERT INTO idempotency_keys (principal_id, method, path, key, request_hash, expires_at)
			VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6::float8))
			ON CONFLICT (principal_id, method, path, key) DO NOTHING
			RETURNING id`, principal, method, path, key, hash, s.ttl.Seconds()).Scan(&id)
		if err == nil {
			return id, nil, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, nil, fmt.Errorf("idempotency: claim: %w", err)
		}
		var rec record
		var headers []byte
		err = s.pool.QueryRow(ctx, `
			SELECT id, status, request_hash, response_status, response_headers, response_body, applied_at IS NOT NULL, expires_at <= now()
			FROM idempotency_keys WHERE principal_id = $1 AND method = $2 AND path = $3 AND key = $4`,
			principal, method, path, key).Scan(&rec.ID, &rec.Status, &rec.RequestHash, &rec.RespStatus, &headers, &rec.RespBody, &rec.Applied, &rec.Expired)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // deleted concurrently; try again
		}
		if err != nil {
			return 0, nil, fmt.Errorf("idempotency: load: %w", err)
		}
		if rec.Expired {
			if _, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE id = $1 AND expires_at <= now()`, rec.ID); err != nil {
				return 0, nil, fmt.Errorf("idempotency: delete expired: %w", err)
			}
			continue
		}
		if len(headers) > 0 {
			if err := json.Unmarshal(headers, &rec.RespHeaders); err != nil {
				return 0, nil, fmt.Errorf("idempotency: decode headers: %w", err)
			}
		}
		return 0, &rec, nil
	}
	return 0, nil, errors.New("idempotency: could not claim key")
}

func (s *Store) complete(ctx context.Context, id int64, status int, headers map[string]string, body []byte) error {
	h, err := json.Marshal(headers)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE idempotency_keys
		SET status = 'completed', response_status = $2, response_headers = $3::jsonb, response_body = $4, completed_at = now()
		WHERE id = $1 AND status = 'in_progress'`, id, status, string(h), body)
	if err != nil {
		return fmt.Errorf("idempotency: complete: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("idempotency: record vanished before completion")
	}
	return nil
}

// release frees the key of a request that failed, unless its operation was
// carried out (applied). A transaction of Apply whose commit is still on its
// way holds the row: the DELETE waits for it and then sees how it
// ended. If that takes longer than ctx allows, the key stays blocked.
func (s *Store) release(ctx context.Context, id int64) (applied bool, err error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM idempotency_keys WHERE id = $1 AND status = 'in_progress' AND applied_at IS NULL`, id)
	if err != nil {
		return false, fmt.Errorf("idempotency: release: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return false, nil
	}
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM idempotency_keys WHERE id = $1 AND applied_at IS NOT NULL)`, id).
		Scan(&applied); err != nil {
		return false, fmt.Errorf("idempotency: release: %w", err)
	}
	return applied, nil
}

// claimKey is the context key of the ID of the request's record.
type claimKey struct{}

// Apply runs fn in a transaction, as pgx.BeginFunc does, and records in the
// same transaction that the operation of the request was carried out. An
// operation that moves money or adds time uses it: the effect and the record
// commit together or not at all, so a retry after a lost commit is answered
// instead of carried out again (ADR-0057). Use it for the one transaction of
// an operation, after which nothing can fail. Without an Idempotency-Key, and
// outside a request, it is pgx.BeginFunc.
func Apply(ctx context.Context, pool *pgxpool.Pool, fn func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		// Last, so that the record is locked after the rows of the operation
		// and only for the commit.
		return mark(ctx, tx)
	})
}

func mark(ctx context.Context, tx pgx.Tx) error {
	id, ok := ctx.Value(claimKey{}).(int64)
	if !ok {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE idempotency_keys SET applied_at = now() WHERE id = $1 AND status = 'in_progress' AND applied_at IS NULL`, id)
	if err != nil {
		return fmt.Errorf("idempotency: mark: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return errors.New("idempotency: the record is gone, or already marked")
	}
	return nil
}

// DeleteExpired removes expired records in batches; it returns how many
// were deleted.
func (s *Store) DeleteExpired(ctx context.Context) (int64, error) { return deleteExpired(ctx, s.pool) }

func deleteExpired(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	tag, err := pool.Exec(ctx, `
		DELETE FROM idempotency_keys WHERE id IN (
			SELECT id FROM idempotency_keys WHERE expires_at <= now() LIMIT 10000)`)
	if err != nil {
		return 0, fmt.Errorf("idempotency: delete expired: %w", err)
	}
	return tag.RowsAffected(), nil
}

// recorder buffers a response so it can be stored before it is sent.
type recorder struct {
	w      http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.w.Header() }

func (r *recorder) WriteHeader(code int) {
	// Informational (1xx) responses are not forwarded: the stored status must
	// be the final one. The API's handlers never send them.
	if code < 200 {
		return
	}
	if r.status == 0 {
		r.status = code
	}
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(b)
}

func conflict(msg string) *httpx.Error {
	return httpx.NewError(http.StatusConflict, httpx.CodeConflict, msg)
}

// alreadyDone answers a request whose operation was carried out although its
// response was lost.
func alreadyDone() *httpx.Error {
	return httpx.NewError(http.StatusConflict, httpx.CodeAlreadyDone,
		"this request was already carried out, but its response was lost; read the current state before you send another")
}

// Middleware enforces the contract on the routes it wraps. It must run after
// authentication: records are scoped to the authenticated principal.
// Requests without the header pass through unchanged.
func (s *Store) Middleware(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get(HeaderKey)
			if key == "" {
				next.ServeHTTP(w, r)
				return
			}
			if !ValidKey(key) {
				httpx.WriteError(w, r, log, httpx.ErrInvalidRequest("Idempotency-Key must be 8-200 printable ASCII characters without spaces"))
				return
			}
			if len(r.URL.Path) > maxPathLength {
				// Mirrors the database CHECK, which would otherwise make the
				// completion fail and block the key.
				httpx.WriteError(w, r, log, httpx.ErrInvalidRequest("request path too long for Idempotency-Key"))
				return
			}
			p, ok := authctx.From(r.Context())
			if !ok {
				httpx.WriteError(w, r, log, httpx.NewError(http.StatusUnauthorized, httpx.CodeUnauthenticated, "missing, invalid or expired access token"))
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				var tooLarge *http.MaxBytesError
				if errors.As(err, &tooLarge) {
					httpx.WriteError(w, r, log, httpx.ErrPayloadTooLarge())
					return
				}
				httpx.WriteError(w, r, log, httpx.ErrInvalidRequest("could not read request body"))
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			hash := requestHash(s.key, r, body)

			id, existing, err := s.claim(r.Context(), p.UserID, r.Method, r.URL.Path, key, hash)
			if err != nil {
				httpx.WriteError(w, r, log, err)
				return
			}
			if existing != nil {
				switch {
				case !bytes.Equal(existing.RequestHash, hash):
					httpx.WriteError(w, r, log, conflict("this Idempotency-Key was already used with a different request"))
				case existing.Status != "completed" && existing.Applied:
					httpx.WriteError(w, r, log, alreadyDone())
				case existing.Status != "completed":
					e := conflict("a request with this Idempotency-Key is still being processed, or its outcome is unknown")
					e.RetryAfter = "1"
					w.Header().Set("Retry-After", "1")
					httpx.WriteError(w, r, log, e)
				default:
					for k, v := range existing.RespHeaders {
						w.Header().Set(k, v)
					}
					w.Header().Set(HeaderReplayed, "true")
					w.WriteHeader(*existing.RespStatus)
					_, _ = w.Write(existing.RespBody)
				}
				return
			}

			rec := &recorder{w: w}
			finished := false
			// Post-handler bookkeeping must not depend on the client still
			// being connected, nor on how long the handler took.
			bookkeeping := func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.WithoutCancel(r.Context()), s.bookkeeping)
			}
			defer func() {
				if finished {
					return
				}
				// The handler panicked: nothing was sent, so allow a retry.
				bg, cancel := bookkeeping()
				defer cancel()
				if _, err := s.release(bg, id); err != nil {
					log.ErrorContext(r.Context(), "idempotency: release after panic failed", slog.String("error", err.Error()))
				}
			}()
			next.ServeHTTP(rec, r.WithContext(context.WithValue(r.Context(), claimKey{}, id)))
			finished = true
			bg, cancel := bookkeeping()
			defer cancel()
			if rec.status == 0 {
				rec.status = http.StatusOK
			}

			switch {
			case rec.status >= 500:
				applied, err := s.release(bg, id)
				if err != nil {
					log.ErrorContext(r.Context(), "idempotency: release failed", slog.String("error", err.Error()))
				}
				if applied {
					// The error is not the whole truth: say what happened.
					log.WarnContext(r.Context(), "idempotency: the operation was carried out although it answered with an error",
						slog.Int("status", rec.status))
					w.Header().Del("Retry-After")
					httpx.WriteError(w, r, log, alreadyDone())
					return
				}
			case rec.body.Len() > maxStoredBody:
				// Cannot be replayed: keep the key blocked rather than allowing
				// a second execution.
				log.WarnContext(r.Context(), "idempotency: response too large to store; key stays blocked until expiry")
			default:
				headers := map[string]string{}
				for _, h := range storedHeaders {
					if v := w.Header().Get(h); v != "" {
						headers[h] = v
					}
				}
				body := rec.body.Bytes()
				if body == nil {
					body = []byte{} // pgx encodes a nil slice as NULL; 204 has an empty body
				}
				if err := s.complete(bg, id, rec.status, headers, body); err != nil {
					// The operation ran; leaving the record in_progress blocks
					// retries (409) instead of risking a duplicate.
					log.ErrorContext(r.Context(), "idempotency: storing the response failed", slog.String("error", err.Error()))
				}
			}
			w.WriteHeader(rec.status)
			_, _ = w.Write(rec.body.Bytes())
		})
	}
}

// CleanupTask returns the periodic task that deletes expired records (the
// worker's; it needs no request hash key).
func CleanupTask(pool *pgxpool.Pool, log *slog.Logger) periodic.Task {
	return periodic.Task{
		Name:     "idempotency_cleanup",
		Interval: time.Hour,
		Run: func(ctx context.Context) error {
			n, err := deleteExpired(ctx, pool)
			if n > 0 {
				log.InfoContext(ctx, "deleted expired idempotency records", slog.Int64("count", n))
			}
			return err
		},
	}
}
