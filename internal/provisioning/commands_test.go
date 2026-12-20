package provisioning

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

func mailboxNode(t *testing.T, pool *pgxpool.Pool, connected bool) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ($1, 'SG', 'Singapore', 'sg', 'h.example.net', 51820, 10, 10) RETURNING id`, "n-"+uuid.NewString()[:8]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	q := `INSERT INTO vpn_node_status (node_id) VALUES ($1)`
	if connected {
		q = `INSERT INTO vpn_node_status (node_id, stream_gateway, stream_seen_at) VALUES ($1, 'gw-1', now())`
	}
	if _, err := pool.Exec(ctx, q, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func ensure() *agentv1.ConnectResponse {
	return &agentv1.ConnectResponse{Command: &agentv1.ConnectResponse_EnsurePeer{EnsurePeer: &agentv1.EnsurePeer{
		Peer: &agentv1.Peer{PeerId: uuid.NewString(), PublicKey: make([]byte, 32), AllowedIps: []string{"10.0.0.2/32"}, Generation: 1}}}}
}

// gateway simulates the node gateway: it claims commands and answers them.
func gateway(ctx context.Context, t *testing.T, pool *pgxpool.Pool, nodes []uuid.UUID, answerAs uuid.UUID) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
		claimed, err := ClaimCommands(ctx, pool, "gw-1", nodes, 10)
		if err != nil {
			return
		}
		for _, c := range claimed {
			var msg agentv1.ConnectResponse
			if err := proto.Unmarshal(c.Message, &msg); err != nil {
				t.Errorf("unmarshal: %v", err)
				return
			}
			if msg.GetCommandId() != c.ID.String() || msg.GetDeadline() == nil {
				t.Errorf("command id/deadline not set: %v", &msg)
			}
			res := &agentv1.CommandResult{CommandId: msg.GetCommandId(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK,
				Result: &agentv1.CommandResult_EnsurePeer{EnsurePeer: &agentv1.EnsurePeerResult{AppliedGeneration: 1}}}
			node := c.NodeID
			if answerAs != uuid.Nil {
				node = answerAs
			}
			_ = CompleteCommand(ctx, pool, node, res)
		}
	}
}

func TestMailboxRoundTrip(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	node := mailboxNode(t, pool, true)
	go gateway(ctx, t, pool, []uuid.UUID{node}, uuid.Nil)
	m := NewMailbox(pool)
	res, err := m.Execute(ctx, node, CommandEnsurePeer, ensure())
	if err != nil || res.GetStatus() != agentv1.CommandStatus_COMMAND_STATUS_OK || res.GetEnsurePeer().GetAppliedGeneration() != 1 {
		t.Fatalf("round trip: %v %v", res, err)
	}
	var status, rs string
	_ = pool.QueryRow(ctx, `SELECT status, result_status FROM agent_commands`).Scan(&status, &rs)
	if status != "completed" || rs != "ok" {
		t.Fatalf("row: %s %s", status, rs)
	}
}

func TestMailboxOfflineTimeoutAndForeignResults(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	m := NewMailbox(pool)
	m.timeout = 600 * time.Millisecond

	offline := mailboxNode(t, pool, false)
	if _, err := m.Execute(ctx, offline, CommandEnsurePeer, ensure()); !errors.Is(err, ErrNodeOffline) {
		t.Fatalf("offline: %v", err)
	}
	if _, err := m.Execute(ctx, uuid.New(), CommandEnsurePeer, ensure()); !errors.Is(err, ErrNodeOffline) {
		t.Fatalf("unknown node: %v", err)
	}

	// Connected but nobody answers: the command expires.
	silent := mailboxNode(t, pool, true)
	if _, err := m.Execute(ctx, silent, CommandEnsurePeer, ensure()); !errors.Is(err, ErrCommandTimeout) {
		t.Fatalf("timeout: %v", err)
	}
	var status string
	_ = pool.QueryRow(ctx, `SELECT status FROM agent_commands WHERE node_id = $1`, silent).Scan(&status)
	if status != "expired" {
		t.Fatalf("expired command status: %s", status)
	}
	// An expired command is never claimed.
	if c, err := ClaimCommands(ctx, pool, "gw-1", []uuid.UUID{silent}, 10); err != nil || len(c) != 0 {
		t.Fatalf("claimed an expired command: %v %v", c, err)
	}

	// Another node cannot complete this node's command.
	node := mailboxNode(t, pool, true)
	intruder := mailboxNode(t, pool, true)
	gctx, cancel := context.WithCancel(ctx)
	go gateway(gctx, t, pool, []uuid.UUID{node}, intruder)
	_, err := m.Execute(ctx, node, CommandEnsurePeer, ensure())
	cancel()
	if !errors.Is(err, ErrCommandTimeout) {
		t.Fatalf("foreign completion accepted: %v", err)
	}
	if err := CompleteCommand(ctx, pool, intruder, &agentv1.CommandResult{CommandId: uuid.NewString(), Status: agentv1.CommandStatus_COMMAND_STATUS_OK}); !errors.Is(err, ErrUnknownCommand) {
		t.Fatalf("unknown command: %v", err)
	}
	if err := CompleteCommand(ctx, pool, intruder, &agentv1.CommandResult{CommandId: "nope", Status: agentv1.CommandStatus_COMMAND_STATUS_OK}); !errors.Is(err, ErrUnknownCommand) {
		t.Fatalf("malformed id: %v", err)
	}
	var id uuid.UUID
	_ = pool.QueryRow(ctx, `SELECT id FROM agent_commands WHERE node_id = $1`, node).Scan(&id)
	if err := CompleteCommand(ctx, pool, node, &agentv1.CommandResult{CommandId: id.String()}); !errors.Is(err, ErrUnknownCommand) {
		t.Fatalf("unspecified status: %v", err)
	}

	// Pruning removes old commands.
	if _, err := pool.Exec(ctx, `UPDATE agent_commands SET created_at = now() - interval '2 days', expires_at = now() - interval '2 days' + interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	if n, err := PruneCommands(ctx, pool, 24*time.Hour); err != nil || n != 2 {
		t.Fatalf("prune: %d %v", n, err)
	}
}

func TestCommandSizeLimit(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	big := &agentv1.Reconcile{}
	for range 50_000 {
		big.Desired = append(big.Desired, &agentv1.Peer{PeerId: uuid.NewString(), PublicKey: make([]byte, 32),
			AllowedIps: []string{"10.200.200.200/32"}, Generation: 123})
	}
	_, err := NewMailbox(pool).Execute(ctx, node, CommandReconcile, &agentv1.ConnectResponse{Command: &agentv1.ConnectResponse_Reconcile{Reconcile: big}})
	if !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("oversized: %v", err)
	}
	// 20 000 peers (the node maximum) fit.
	big.Desired = big.Desired[:20_000]
	raw, _ := proto.Marshal(&agentv1.ConnectResponse{CommandId: uuid.NewString(), Command: &agentv1.ConnectResponse_Reconcile{Reconcile: big}})
	if len(raw) > MaxMessageBytes {
		t.Fatalf("a full node does not fit one message: %d bytes", len(raw))
	}
}

func TestTruncateUTF8(t *testing.T) {
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 5, "abc"}, {"abcdef", 3, "abc"}, {"aé", 2, "a"}, {"aé", 3, "aé"}, {"日本", 4, "日"}, {"日本", 2, ""},
	} {
		if got := truncateUTF8(c.in, c.n); got != c.want {
			t.Errorf("truncateUTF8(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

func TestCompleteCommandWithLongMultibyteMessage(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := mailboxNode(t, pool, true)
	m := NewMailbox(pool)
	done := make(chan *agentv1.CommandResult, 1)
	go func() {
		res, _ := m.Execute(ctx, node, CommandEnsurePeer, ensure())
		done <- res
	}()
	var claimed []Claimed
	for len(claimed) == 0 {
		var err error
		if claimed, err = ClaimCommands(ctx, pool, "gw-1", []uuid.UUID{node}, 10); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 499 ASCII bytes and then a 3-byte character crossing the 500-byte cut.
	msg := strings.Repeat("x", 499) + strings.Repeat("€", 10)
	if err := CompleteCommand(ctx, pool, node, &agentv1.CommandResult{CommandId: claimed[0].ID.String(),
		Status: agentv1.CommandStatus_COMMAND_STATUS_UNAVAILABLE, Message: msg}); err != nil {
		t.Fatal(err)
	}
	res := <-done
	if res == nil || res.GetMessage() != strings.Repeat("x", 499) {
		t.Fatalf("result: %v", res)
	}
}

func TestClaimRequiresTheStreamMarker(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	node := mailboxNode(t, pool, true) // marker: gw-1
	m := &Mailbox{pool: pool, timeout: 2 * time.Second}
	go func() { _, _ = m.Execute(ctx, node, CommandEnsurePeer, ensure()) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM agent_commands WHERE node_id = $1`, node).Scan(&n)
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("command not queued")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A gateway that does not hold the node's stream marker gets nothing.
	if got, err := ClaimCommands(ctx, pool, "gw-stale", []uuid.UUID{node}, 10); err != nil || len(got) != 0 {
		t.Fatalf("stale gateway claimed %v %v", got, err)
	}
	if got, err := ClaimCommands(ctx, pool, "gw-1", []uuid.UUID{node}, 10); err != nil || len(got) != 1 {
		t.Fatalf("owning gateway: %v %v", got, err)
	}
}

// TestMailboxExpiredReturnsAtOnce: a command the gateway expires unsent (a
// node that joined revision sync) ends the wait at once with
// ErrCommandExpired, not after the 20 s deadline; the job retries at once.
func TestMailboxExpiredReturnsAtOnce(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	node := mailboxNode(t, pool, true)
	go func() {
		for ctx.Err() == nil {
			claimed, err := ClaimCommands(ctx, pool, "gw-1", []uuid.UUID{node}, 10)
			if err == nil && len(claimed) > 0 {
				ids := []uuid.UUID{claimed[0].ID}
				_, _ = ExpireCommands(ctx, pool, node, ids)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	start := time.Now()
	_, err := NewMailbox(pool).Execute(ctx, node, CommandRevokePeer, ensure())
	if !errors.Is(err, ErrCommandExpired) {
		t.Fatalf("got %v, want ErrCommandExpired", err)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("waited %v", el)
	}
}
