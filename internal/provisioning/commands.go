package provisioning

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/rtlbd/routevpn-core/api/gen/go/routevpn/agent/v1"
	"github.com/rtlbd/routevpn-core/internal/platform/database"
)

// The Agent command mailbox. A worker inserts a command into
// agent_commands; the node gateway that holds the node's Connect stream
// claims it, sends it, and stores the Agent's result; the worker polls for
// the result until the command's deadline. Commands are idempotent on the
// Agent (generation fencing, command_id replay cache), so a timed-out
// command is simply retried by the job with a new command ID.

// Command timing.
const (
	CommandTimeout = 20 * time.Second
	pollInterval   = 150 * time.Millisecond
	// StreamFreshness mirrors scheduler.StreamFreshness: how recently the
	// gateway must have confirmed the node's stream.
	StreamFreshness = 90 * time.Second
	// MaxMessageBytes is the gRPC message limit (and the column CHECK).
	MaxMessageBytes = 4 << 20
)

// Command kinds (agent_commands.kind).
const (
	CommandEnsurePeer = "ensure_peer"
	CommandRevokePeer = "revoke_peer"
	CommandReconcile  = "reconcile"
	// Engine settings and server keys (ADR-0035, internal/engines).
	CommandEnsureEngine    = "ensure_engine"
	CommandExportEngineKey = "export_engine_key"
)

// Errors.
var (
	ErrNodeOffline    = errors.New("provisioning: the node's Agent is not connected")
	ErrCommandTimeout = errors.New("provisioning: the Agent did not answer in time")
	// ErrCommandExpired: the command was expired before the Agent answered
	// it (by the gateway, which does not send mailbox peer commands to a
	// node that syncs by revision); the job retries at once.
	ErrCommandExpired  = errors.New("provisioning: the command expired before the Agent answered")
	ErrMessageTooLarge = errors.New("provisioning: command exceeds the message size limit")
)

// Mailbox executes commands on Agents.
type Mailbox struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

// NewMailbox returns a Mailbox.
func NewMailbox(pool *pgxpool.Pool) *Mailbox { return &Mailbox{pool: pool, timeout: CommandTimeout} }

// NodeConnected reports whether a gateway currently holds the node's stream.
func NodeConnected(ctx context.Context, db database.DBTX, nodeID uuid.UUID) (bool, error) {
	var ok bool
	err := db.QueryRow(ctx, `SELECT COALESCE(stream_seen_at > now() - make_interval(secs => $2), false)
		FROM vpn_node_status WHERE node_id = $1`, nodeID, StreamFreshness.Seconds()).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return ok, err
}

// Execute sends one command to the node and waits for its result. msg must
// have its command set; Execute assigns the command ID and deadline.
func (m *Mailbox) Execute(ctx context.Context, nodeID uuid.UUID, kind string, msg *agentv1.ConnectResponse) (*agentv1.CommandResult, error) {
	connected, err := NodeConnected(ctx, m.pool, nodeID)
	if err != nil {
		return nil, err
	}
	if !connected {
		return nil, ErrNodeOffline
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, err
	}
	var now time.Time
	if err := m.pool.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return nil, err
	}
	deadline := now.Add(m.timeout)
	msg.CommandId = id.String()
	msg.Deadline = timestamppb.New(deadline)
	raw, err := proto.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxMessageBytes {
		return nil, ErrMessageTooLarge
	}
	if _, err := m.pool.Exec(ctx, `INSERT INTO agent_commands (id, node_id, kind, message, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)`, id, nodeID, kind, raw, deadline, now); err != nil {
		return nil, err
	}
	// Wait on the local monotonic clock: the deadline above is database
	// time, which may differ from this host's clock.
	giveUp := time.Now().Add(m.timeout + time.Second)
	t := time.NewTicker(pollInterval)
	defer t.Stop()
	for {
		res, done, err := m.result(ctx, id)
		if err != nil || done {
			return res, err
		}
		if time.Now().After(giveUp) {
			break
		}
		select {
		case <-ctx.Done():
			m.expire(context.WithoutCancel(ctx), id)
			return nil, ctx.Err()
		case <-t.C:
		}
	}
	if !m.expire(ctx, id) {
		// Completed (or expired by the gateway) between the last poll and
		// the expiry.
		res, done, err := m.result(ctx, id)
		if err != nil || done {
			return res, err
		}
	}
	return nil, ErrCommandTimeout
}

func (m *Mailbox) result(ctx context.Context, id uuid.UUID) (*agentv1.CommandResult, bool, error) {
	var status string
	var raw []byte
	if err := m.pool.QueryRow(ctx, `SELECT status, result FROM agent_commands WHERE id = $1`, id).Scan(&status, &raw); err != nil {
		return nil, false, err
	}
	switch status {
	case "completed":
	case "expired":
		return nil, true, ErrCommandExpired
	default:
		return nil, false, nil
	}
	var res agentv1.CommandResult
	if err := proto.Unmarshal(raw, &res); err != nil {
		return nil, true, fmt.Errorf("provisioning: stored command result: %w", err)
	}
	return &res, true, nil
}

// expire marks an unanswered command expired; false if it completed.
func (m *Mailbox) expire(ctx context.Context, id uuid.UUID) bool {
	tag, err := m.pool.Exec(ctx, `UPDATE agent_commands SET status = 'expired' WHERE id = $1 AND status IN ('pending', 'sent')`, id)
	return err == nil && tag.RowsAffected() == 1
}

// --- gateway side ---------------------------------------------------------------

// Claimed is a command the gateway must send.
type Claimed struct {
	ID      uuid.UUID
	NodeID  uuid.UUID
	Message []byte
}

// ClaimCommands marks up to limit pending, unexpired commands for the given
// nodes as sent by gateway and returns them, oldest first. Only nodes whose
// stream marker names this gateway are served: a gateway left with a stale
// stream after the Agent moved to another one takes nothing.
func ClaimCommands(ctx context.Context, db database.DBTX, gateway string, nodes []uuid.UUID, limit int) ([]Claimed, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	rows, err := db.Query(ctx, `
		UPDATE agent_commands c SET status = 'sent', sent_at = now(), sent_by = $2
		FROM (SELECT id FROM agent_commands
		      WHERE node_id = ANY($1) AND status = 'pending' AND expires_at > now()
		        AND node_id IN (SELECT node_id FROM vpn_node_status WHERE node_id = ANY($1) AND stream_gateway = $2)
		      ORDER BY created_at LIMIT $3 FOR UPDATE SKIP LOCKED) due
		WHERE c.id = due.id
		RETURNING c.id, c.node_id, c.message, c.created_at`, nodes, gateway, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type row struct {
		c  Claimed
		at time.Time
	}
	var out []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.c.ID, &r.c.NodeID, &r.c.Message, &r.at); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// RETURNING has no order; restore creation order.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].at.Before(out[j-1].at); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	claimed := make([]Claimed, len(out))
	for i, r := range out {
		claimed[i] = r.c
	}
	return claimed, nil
}

// ErrUnknownCommand reports a result for a command that is not this node's.
var ErrUnknownCommand = errors.New("provisioning: result for an unknown command")

var resultStatus = map[agentv1.CommandStatus]string{
	agentv1.CommandStatus_COMMAND_STATUS_OK:                  "ok",
	agentv1.CommandStatus_COMMAND_STATUS_INVALID_ARGUMENT:    "invalid_argument",
	agentv1.CommandStatus_COMMAND_STATUS_UNAVAILABLE:         "unavailable",
	agentv1.CommandStatus_COMMAND_STATUS_FAILED_PRECONDITION: "failed_precondition",
	agentv1.CommandStatus_COMMAND_STATUS_INTERNAL:            "internal",
}

// CompleteCommand stores an Agent's result. Only the node the command was
// for can complete it, and the first result wins.
func CompleteCommand(ctx context.Context, db database.DBTX, nodeID uuid.UUID, res *agentv1.CommandResult) error {
	id, err := uuid.Parse(res.GetCommandId())
	if err != nil {
		return fmt.Errorf("%w: malformed command_id", ErrUnknownCommand)
	}
	st, ok := resultStatus[res.GetStatus()]
	if !ok {
		return fmt.Errorf("%w: unspecified status", ErrUnknownCommand)
	}
	res.Message = truncateUTF8(res.GetMessage(), maxDetail)
	raw, err := proto.Marshal(res)
	if err != nil {
		return err
	}
	if len(raw) > MaxMessageBytes {
		return ErrMessageTooLarge
	}
	tag, err := db.Exec(ctx, `UPDATE agent_commands SET status = 'completed', completed_at = now(), result_status = $3, result = $4
		WHERE id = $1 AND node_id = $2 AND status <> 'completed'`, id, nodeID, st, raw)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var exists bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM agent_commands WHERE id = $1 AND node_id = $2)`, id, nodeID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrUnknownCommand
		}
	}
	return nil
}

// PruneCommands deletes commands older than retention (batched).
func PruneCommands(ctx context.Context, db database.DBTX, retention time.Duration) (int64, error) {
	var total int64
	for {
		tag, err := db.Exec(ctx, `DELETE FROM agent_commands WHERE id IN (
			SELECT id FROM agent_commands WHERE created_at < now() - make_interval(secs => $1) LIMIT 10000)`, retention.Seconds())
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < 10000 || ctx.Err() != nil {
			return total, nil
		}
	}
}

// ExpireCommands marks the given undelivered commands of the node expired
// (the gateway drops legacy peer commands for a node that syncs by
// revision; their jobs then retry and take the job fallback). It returns
// the number expired.
func ExpireCommands(ctx context.Context, db database.DBTX, nodeID uuid.UUID, ids []uuid.UUID) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := db.Exec(ctx, `UPDATE agent_commands SET status = 'expired' WHERE node_id = $1 AND id = ANY($2) AND status IN ('pending', 'sent')`,
		nodeID, ids)
	if err != nil {
		return 0, fmt.Errorf("provisioning: expire commands: %w", err)
	}
	return tag.RowsAffected(), nil
}
