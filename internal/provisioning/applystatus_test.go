package provisioning

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
)

// Integration tests of engine apply results (applystatus.go); they skip
// without ROUTEVPN_TEST_DATABASE_URL.

func result(id uuid.UUID, gen uint64, remove, ok bool, reason string) *agentv1.PeerApplyResult {
	op := agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT
	if remove {
		op = agentv1.PeerApplyOp_PEER_APPLY_OP_REMOVE
	}
	return &agentv1.PeerApplyResult{PeerId: id.String(), Generation: gen, Op: op, Ok: ok, Retryable: true, Reason: reason}
}

func apply(t *testing.T, pool *pgxpool.Pool, gw string, node uuid.UUID, rs ...*agentv1.PeerApplyResult) ApplyOutcome {
	t.Helper()
	out, err := ApplyResults(context.Background(), pool, gw, node, &agentv1.PeerApplyStatus{NodeId: node.String(), Results: rs})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type peerApplyState struct {
	Status         PeerStatus
	Applied        int64
	ApplyError     *string
	FailedAtIsNull bool
}

func applyState(t *testing.T, pool *pgxpool.Pool, id uuid.UUID) peerApplyState {
	t.Helper()
	var s peerApplyState
	if err := pool.QueryRow(context.Background(), `SELECT status, applied_generation, last_apply_error, apply_failed_at IS NULL
		FROM vpn_peers WHERE id = $1`, id).Scan(&s.Status, &s.Applied, &s.ApplyError, &s.FailedAtIsNull); err != nil {
		t.Fatal(err)
	}
	return s
}

func events(t *testing.T, pool *pgxpool.Pool, id uuid.UUID, event string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM vpn_peer_events WHERE peer_id = $1 AND event = $2`, id, event).
		Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestApplyResultsActivateAndRevoke: an ok upsert activates, an ok remove
// revokes and ends the sessions; repeats and older generations are no-ops
// and applied_generation never falls.
func TestApplyResultsActivateAndRevoke(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)

	out := apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	if out.Activated != 1 || len(out.ReadySeconds) != 1 || applyState(t, pool, p.ID).Status != PeerActive {
		t.Fatalf("activate: %+v", out)
	}
	if events(t, pool, p.ID, "activated") != 1 {
		t.Fatal("activation event")
	}
	// The same result again, in one message twice: nothing.
	out = apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""), result(p.ID, 1, false, true, ""))
	if out.Activated != 0 || out.Dropped[DropStale] != 2 || events(t, pool, p.ID, "activated") != 1 {
		t.Fatalf("repeat: %+v", out)
	}

	// A session to end.
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_sessions (peer_id, user_id, device_id, node_id, started_at, last_handshake_at)
		SELECT id, user_id, device_id, node_id, now(), now() FROM vpn_peers WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	revoke(t, pool, p.ID, ReasonAccountSuspended)
	// The old generation's upsert result arrives late: nothing.
	out = apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	if out.Dropped[DropStale] != 1 || applyState(t, pool, p.ID).Status != PeerRevoking {
		t.Fatalf("late upsert: %+v", out)
	}
	out = apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""))
	st := applyState(t, pool, p.ID)
	if out.Revoked != 1 || len(out.RevokeSeconds) != 1 || out.RevokeSeconds[0] < 0 || st.Status != PeerRevoked || st.Applied != 2 {
		t.Fatalf("revoke: %+v %+v", out, st)
	}
	var open int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_sessions WHERE peer_id = $1 AND ended_at IS NULL`, p.ID).Scan(&open); err != nil || open != 0 {
		t.Fatalf("open sessions: %d %v", open, err)
	}
	// Repeated and older results after the end: nothing; applied stays 2.
	out = apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""), result(p.ID, 1, false, true, ""), result(p.ID, 2, false, false, "x"))
	if out.Revoked+out.Activated+out.Failed+out.Applied != 0 || applyState(t, pool, p.ID).Applied != 2 {
		t.Fatalf("after the end: %+v", out)
	}
	// A generation the Core never issued is dropped.
	out = apply(t, pool, testGW, node, result(p.ID, 9, true, true, ""))
	if out.Dropped[DropFutureGeneration] != 1 {
		t.Fatalf("future: %+v", out)
	}
}

// TestApplyResultsFailures: a failure is recorded (cleaned, bounded), keeps
// the status and writes one event, on the transition into failure; a later
// success clears it.
func TestApplyResultsFailures(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	long := "engine_unavailable\n" + strings.Repeat("é", 100)
	out := apply(t, pool, testGW, node, result(p.ID, 1, false, false, long))
	st := applyState(t, pool, p.ID)
	if out.Failed != 1 || st.Status != PeerProvisioning || st.ApplyError == nil || st.FailedAtIsNull ||
		len(*st.ApplyError) > maxApplyReason || strings.ContainsAny(*st.ApplyError, "\n\r") || !strings.HasPrefix(*st.ApplyError, "engine_unavailable") {
		t.Fatalf("failure: %+v %+v", out, st)
	}
	apply(t, pool, testGW, node, result(p.ID, 1, false, false, long))
	if n := events(t, pool, p.ID, "command_failed"); n != 1 {
		t.Fatalf("events for one reason: %d", n)
	}
	apply(t, pool, testGW, node, result(p.ID, 1, false, false, ""))
	if st := applyState(t, pool, p.ID); *st.ApplyError != "unspecified" || events(t, pool, p.ID, "command_failed") != 1 {
		t.Fatalf("new reason: %+v", st)
	}
	apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	if st := applyState(t, pool, p.ID); st.Status != PeerActive || st.ApplyError != nil || !st.FailedAtIsNull {
		t.Fatalf("cleared: %+v", st)
	}
	// A failed remove keeps the peer revoking.
	revoke(t, pool, p.ID, RevokeAdmin)
	apply(t, pool, testGW, node, result(p.ID, 2, true, false, "busy"))
	if st := applyState(t, pool, p.ID); st.Status != PeerRevoking || st.ApplyError == nil || events(t, pool, p.ID, "command_failed") != 2 {
		t.Fatalf("failed remove (a new generation, one more event): %+v", st)
	}
	apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""))
	if st := applyState(t, pool, p.ID); st.Status != PeerRevoked || st.ApplyError != nil {
		t.Fatalf("revoked: %+v", st)
	}
}

// TestApplyResultsIsolation: a node acts only on its own peers, only
// through the gateway that holds its stream; a message for another node or
// a too large one is refused whole; malformed results are dropped; an ok
// upsert of a probe peer marks it installed.
func TestApplyResultsIsolation(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	other := syncOn(t, pool, mailboxNode(t, pool, true))
	theirs := createOn(t, pool, other, 2)
	mine := createOn(t, pool, node, 2)

	out := apply(t, pool, testGW, node, result(theirs.ID, 1, false, true, ""), result(uuid.New(), 1, false, true, ""))
	if out.Dropped[DropForeignPeer] != 2 || applyState(t, pool, theirs.ID).Status != PeerProvisioning {
		t.Fatalf("foreign: %+v", out)
	}
	bad := []*agentv1.PeerApplyResult{
		{PeerId: "nope", Generation: 1, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true},
		{PeerId: mine.ID.String(), Generation: 0, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true},
		{PeerId: mine.ID.String(), Generation: 1 << 63, Op: agentv1.PeerApplyOp_PEER_APPLY_OP_UPSERT, Ok: true},
		{PeerId: mine.ID.String(), Generation: 1, Ok: true},
	}
	out = apply(t, pool, testGW, node, bad...)
	if out.Dropped[DropInvalid] != 4 || applyState(t, pool, mine.ID).Status != PeerProvisioning {
		t.Fatalf("invalid: %+v", out)
	}
	// Another node's message, and too many results.
	if _, err := ApplyResults(ctx, pool, testGW, node, &agentv1.PeerApplyStatus{NodeId: other.String(),
		Results: []*agentv1.PeerApplyResult{result(mine.ID, 1, false, true, "")}}); !errors.Is(err, ErrApplyForeignNode) {
		t.Fatalf("foreign node: %v", err)
	}
	many := make([]*agentv1.PeerApplyResult, MaxApplyResults+1)
	for i := range many {
		many[i] = result(mine.ID, 1, false, true, "")
	}
	if _, err := ApplyResults(ctx, pool, testGW, node, &agentv1.PeerApplyStatus{NodeId: node.String(), Results: many}); !errors.Is(err, ErrApplyBatchTooLarge) {
		t.Fatalf("too many: %v", err)
	}
	// A gateway that lost the stream writes nothing.
	out = apply(t, pool, "gw-other", node, result(mine.ID, 1, false, true, ""))
	if out.Dropped[DropNotStreamOwner] != 1 || applyState(t, pool, mine.ID).Status != PeerProvisioning {
		t.Fatalf("not owner: %+v", out)
	}
	if applyState(t, pool, mine.ID).Status != PeerProvisioning {
		t.Fatal("refused messages changed a peer")
	}
	// Probe peer.
	newPeerInput(t, pool, node, 3)
	probe := &ProbePeer{ID: uuid.New(), NodeID: node, EngineID: DefaultEngineID, PublicKey: make([]byte, 32),
		PrivateKeySealed: make([]byte, 60), Address: netip.MustParsePrefix("10.8.0.254/32")}
	if _, err := ReplaceProbePeer(ctx, pool, probe); err != nil {
		t.Fatal(err)
	}
	out = apply(t, pool, testGW, node, result(probe.ID, 1, false, true, ""))
	if ok, err := ProbePeerInstalled(ctx, pool, probe.ID); err != nil || !ok || out.Probes != 1 {
		t.Fatalf("probe: %+v %v %v", out, ok, err)
	}
}

// TestApplyResultsFailureEventsBounded: a node that alternates failures
// (and successes) for one peer writes at most one command_failed event per
// peer and generation.
func TestApplyResultsFailureEventsBounded(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	apply(t, pool, testGW, node, result(p.ID, 1, false, true, "")) // active
	for i := range 100 {
		switch i % 4 {
		case 0:
			apply(t, pool, testGW, node, result(p.ID, 1, false, false, "engine_busy"))
		case 1:
			apply(t, pool, testGW, node, result(p.ID, 1, false, false, "uapi_timeout"))
		case 2:
			apply(t, pool, testGW, node, result(p.ID, 1, false, true, "")) // clears the failure
		default:
			apply(t, pool, testGW, node, result(p.ID, 1, false, false, strings.Repeat("x", i)))
		}
	}
	if n := events(t, pool, p.ID, "command_failed"); n != 1 {
		t.Fatalf("command_failed events: %d, want 1", n)
	}
	if st := applyState(t, pool, p.ID); st.Status != PeerActive || st.ApplyError == nil {
		t.Fatalf("state: %+v", st)
	}
}

// TestApplyResultsNeedSyncRow: a node without a vpn_node_sync row (on the
// mailbox path) changes nothing with engine apply results, even through
// the gateway that holds its stream.
func TestApplyResultsNeedSyncRow(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	node := mailboxNode(t, pool, true)
	p := createOn(t, pool, node, 2)
	out := apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""), result(p.ID, 1, false, false, "x"))
	st := applyState(t, pool, p.ID)
	if out.Dropped[DropNotSyncNode] != 2 || out.Activated+out.Failed+out.Applied != 0 || st.Status != PeerProvisioning ||
		st.ApplyError != nil || events(t, pool, p.ID, "activated")+events(t, pool, p.ID, "command_failed") != 0 {
		t.Fatalf("legacy node: %+v %+v", out, st)
	}
	// Once it syncs, the same result counts.
	syncOn(t, pool, node)
	if out := apply(t, pool, testGW, node, result(p.ID, 1, false, true, "")); out.Activated != 1 {
		t.Fatalf("sync node: %+v", out)
	}
}

// TestRevokeUnconfirmedHealth: a revoking peer whose remove a connected
// sync node has durably stored, without an engine result yet, shows in
// RevokeUnconfirmedSeconds; the result clears it.
func TestRevokeUnconfirmedHealth(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	seal(t, pool, node)
	apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	revoke(t, pool, p.ID, ReasonAccountSuspended)
	seal(t, pool, node)
	health := func() float64 {
		t.Helper()
		h, err := ReadSyncHealth(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		return h.RevokeUnconfirmedSeconds
	}
	// Not yet stored by the node: not counted (the lag covers it).
	if v := health(); v != 0 {
		t.Fatalf("before the receipt: %v", v)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_sync SET durable_revision = desired_revision, sent_revision = desired_revision
		WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // a measurable age on the database clock
	if v := health(); v <= 0 {
		t.Fatalf("stored, unconfirmed: %v", v)
	}
	// An offline node is not counted.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = NULL, stream_seen_at = NULL WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if v := health(); v != 0 {
		t.Fatalf("offline: %v", v)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = $2, stream_seen_at = now() WHERE node_id = $1`, node, testGW); err != nil {
		t.Fatal(err)
	}
	apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""))
	if v := health(); v != 0 {
		t.Fatalf("confirmed: %v", v)
	}
}

// TestApplyResultsRepeatedFailureNoWrite: the same failure result again
// (the Agent resends unconfirmed results on every stream and every
// minute) does not rewrite the peer row: its xmin stays and it is counted
// as repeated. Another reason, or the same one after
// FailureRefreshInterval, is recorded.
func TestApplyResultsRepeatedFailureNoWrite(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	apply(t, pool, testGW, node, result(p.ID, 1, false, true, "")) // active
	xmin := func() string {
		t.Helper()
		var x string
		if err := pool.QueryRow(ctx, `SELECT xmin::text FROM vpn_peers WHERE id = $1`, p.ID).Scan(&x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	first := apply(t, pool, testGW, node, result(p.ID, 1, false, false, "engine_busy"))
	if first.Failed != 1 {
		t.Fatalf("first failure: %+v", first)
	}
	before := xmin()
	for range 50 {
		out := apply(t, pool, testGW, node, result(p.ID, 1, false, false, "engine_busy"))
		if out.Failed != 0 || out.Dropped[DropRepeated] != 1 {
			t.Fatalf("repeated failure: %+v", out)
		}
	}
	if after := xmin(); after != before {
		t.Fatalf("repeated failures rewrote the row: xmin %s -> %s", before, after)
	}
	// Another reason is recorded.
	if out := apply(t, pool, testGW, node, result(p.ID, 1, false, false, "uapi_timeout")); out.Failed != 1 {
		t.Fatalf("new reason: %+v", out)
	}
	// The same reason after the refresh interval refreshes the time.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET apply_failed_at = now() - interval '61 seconds' WHERE id = $1`, p.ID); err != nil {
		t.Fatal(err)
	}
	if out := apply(t, pool, testGW, node, result(p.ID, 1, false, false, "uapi_timeout")); out.Failed != 1 {
		t.Fatalf("refresh: %+v", out)
	}
	var fresh bool
	if err := pool.QueryRow(ctx, `SELECT apply_failed_at > now() - interval '5 seconds' FROM vpn_peers WHERE id = $1`, p.ID).Scan(&fresh); err != nil || !fresh {
		t.Fatalf("apply_failed_at not refreshed: %v %v", fresh, err)
	}
	if n := events(t, pool, p.ID, "command_failed"); n != 1 {
		t.Fatalf("command_failed events: %d, want 1", n)
	}
}

// TestRevokePendingHealth: the pending revocation age of sync nodes reads
// vpn_peers only: it counts before the node stored the remove, while the
// node is offline and after retention pruned the change row, and clears
// only on the node's confirmed removal. Mailbox nodes are not counted.
func TestRevokePendingHealth(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	seal(t, pool, node)
	apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	legacy := mailboxNode(t, pool, true)
	lp := createOn(t, pool, legacy, 2)
	revoke(t, pool, lp.ID, ReasonAccountSuspended)
	health := func() float64 {
		t.Helper()
		h, err := ReadSyncHealth(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		return h.RevokePendingSeconds
	}
	if v := health(); v != 0 {
		t.Fatalf("a mailbox node's revocation counted: %v", v)
	}
	revoke(t, pool, p.ID, ReasonAccountSuspended)
	time.Sleep(20 * time.Millisecond) // a measurable age on the database clock
	if v := health(); v <= 0 {
		t.Fatalf("unsealed, not stored: %v", v)
	}
	// Offline, and the remove row pruned: still counted.
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = NULL, stream_seen_at = NULL WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	seal(t, pool, node)
	if _, err := pool.Exec(ctx, `DELETE FROM vpn_node_changes WHERE node_id = $1`, node); err != nil {
		t.Fatal(err)
	}
	if v := health(); v <= 0 {
		t.Fatalf("offline, change row pruned: %v", v)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_node_status SET stream_gateway = $2, stream_seen_at = now() WHERE node_id = $1`, node, testGW); err != nil {
		t.Fatal(err)
	}
	apply(t, pool, testGW, node, result(p.ID, 2, true, true, ""))
	if v := health(); v != 0 {
		t.Fatalf("confirmed: %v", v)
	}
}

// TestMailboxRevokePendingHealth: a revoking peer of a node without a sync
// row (the mailbox path, or a node that just left revision sync) is
// counted by the mailbox gauge, read from vpn_peers only, and not by the
// sync gauge; it clears when the peer is revoked.
func TestMailboxRevokePendingHealth(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	health := func() SyncHealth {
		t.Helper()
		h, err := ReadSyncHealth(ctx, pool)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	legacy := mailboxNode(t, pool, false) // offline: still counted
	lp := createOn(t, pool, legacy, 2)
	if h := health(); h.MailboxRevokePendingSeconds != 0 {
		t.Fatalf("no revocation yet: %+v", h)
	}
	revoke(t, pool, lp.ID, ReasonAccountSuspended)
	time.Sleep(20 * time.Millisecond) // a measurable age on the database clock
	if h := health(); h.MailboxRevokePendingSeconds <= 0 || h.RevokePendingSeconds != 0 {
		t.Fatalf("mailbox revocation: %+v", h)
	}
	// A sync node's revocation is the sync gauge's, not the mailbox's.
	if _, err := pool.Exec(ctx, `UPDATE vpn_peers SET status = 'revoked', revoked_at = now() WHERE id = $1`, lp.ID); err != nil {
		t.Fatal(err)
	}
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	revoke(t, pool, p.ID, ReasonAccountSuspended)
	time.Sleep(20 * time.Millisecond)
	if h := health(); h.MailboxRevokePendingSeconds != 0 || h.RevokePendingSeconds <= 0 {
		t.Fatalf("sync revocation: %+v", h)
	}
	// The node leaves revision sync: its pending revocation moves to the
	// mailbox gauge (the window after a leave).
	if left, err := LeaveSync(ctx, pool, testGW, node); err != nil || !left {
		t.Fatalf("leave: %v %v", left, err)
	}
	if h := health(); h.MailboxRevokePendingSeconds <= 0 || h.RevokePendingSeconds != 0 {
		t.Fatalf("after the leave: %+v", h)
	}
}

// TestApplyResultsRemoveFailedOnRevokedPeer: a failed REMOVE at the
// generation of a peer that is already revoked (the key may still be on
// the node) is counted as remove_failed, not stale, and changes nothing;
// an OK REMOVE again stays stale.
func TestApplyResultsRemoveFailedOnRevokedPeer(t *testing.T) {
	pool, _ := dbtest.NewMigratedPool(t)
	node := syncOn(t, pool, mailboxNode(t, pool, true))
	p := createOn(t, pool, node, 2)
	apply(t, pool, testGW, node, result(p.ID, 1, false, true, ""))
	revoke(t, pool, p.ID, ReasonAccountSuspended)
	if out := apply(t, pool, testGW, node, result(p.ID, 2, true, true, "")); out.Revoked != 1 {
		t.Fatalf("revoke: %+v", out)
	}
	out := apply(t, pool, testGW, node, result(p.ID, 2, true, false, "uapi_timeout"))
	if out.Dropped[DropRemoveFailed] != 1 || out.Failed != 0 {
		t.Fatalf("failed remove of a revoked peer: %+v", out)
	}
	if st := applyState(t, pool, p.ID); st.Status != PeerRevoked || st.ApplyError != nil {
		t.Fatalf("state: %+v", st)
	}
	if out := apply(t, pool, testGW, node, result(p.ID, 2, true, true, "")); out.Dropped[DropStale] != 1 {
		t.Fatalf("repeated ok remove: %+v", out)
	}
	// A failed remove of an older generation is stale.
	if out := apply(t, pool, testGW, node, result(p.ID, 1, true, false, "uapi_timeout")); out.Dropped[DropStale] != 1 {
		t.Fatalf("older generation: %+v", out)
	}
}
