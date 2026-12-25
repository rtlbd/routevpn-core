package dbtest

import (
	"bytes"
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CommitFault says how a connection is lost while a transaction commits.
type CommitFault int32

// Commit faults.
const (
	noFault CommitFault = iota
	// AnswerLost: the server commits, and its answer does not arrive.
	AnswerLost
	// CommitLost: the server never gets the commit and rolls back.
	CommitLost
	// CommitLate: as AnswerLost, but the commit arrives only after the
	// client has given up.
	CommitLate
)

// lateBy is how late a CommitLate commit arrives.
const lateBy = 400 * time.Millisecond

// Commits injects faults into the commits of its pool.
type Commits struct {
	Pool *pgxpool.Pool

	next atomic.Int32
	hits atomic.Int32
}

// NewCommits returns a pool for dsn whose next commit can be made to fail.
func NewCommits(t testing.TB, dsn string) *Commits {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("dbtest: parse URL: %v", err)
	}
	c := &Commits{}
	dial := cfg.ConnConfig.DialFunc
	cfg.ConnConfig.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &commitConn{Conn: conn, c: c}, nil
	}
	if c.Pool, err = pgxpool.NewWithConfig(context.Background(), cfg); err != nil {
		t.Fatalf("dbtest: pool: %v", err)
	}
	t.Cleanup(c.Pool.Close)
	return c
}

// Fail makes the next commit fail with f.
func (c *Commits) Fail(f CommitFault) { c.next.Store(int32(f)) }

// Failed is how many commits have failed.
func (c *Commits) Failed() int { return int(c.hits.Load()) }

var errCut = errors.New("dbtest: connection cut during commit")

type commitConn struct {
	net.Conn
	c    *Commits
	cut  atomic.Bool
	late sync.WaitGroup
}

func (c *commitConn) Write(b []byte) (int, error) {
	if c.cut.Load() {
		return 0, errCut
	}
	// The simple query pgx sends for Tx.Commit.
	if !bytes.Contains(b, []byte("commit\x00")) {
		return c.Conn.Write(b)
	}
	f := CommitFault(c.c.next.Swap(int32(noFault)))
	if f == noFault {
		return c.Conn.Write(b)
	}
	c.c.hits.Add(1)
	c.cut.Store(true)
	switch f {
	case noFault, CommitLost:
	case AnswerLost:
		if _, err := c.Conn.Write(b); err != nil {
			return 0, err
		}
	case CommitLate:
		msg := bytes.Clone(b)
		c.late.Go(func() {
			time.Sleep(lateBy)
			_, _ = c.Conn.Write(msg)
		})
	}
	return len(b), nil
}

func (c *commitConn) Read(b []byte) (int, error) {
	if c.cut.Load() {
		return 0, errCut
	}
	return c.Conn.Read(b)
}

func (c *commitConn) Close() error {
	go func() {
		c.late.Wait()
		_ = c.Conn.Close()
	}()
	return nil
}
