// Package notifications records messages to users and delivers them.
//
// A notification is created with Notify inside the transaction of the event
// it reports, so it exists if and only if the event happened; a
// notifications.send job delivers it later, and a delivery failure never
// fails the event. (user, template, dedup key) is unique, so a reminder or a
// receipt is never sent twice. Messages are plain text built from fixed
// templates and sanitised parameters; they never carry secrets.
//
// E-mail is the only channel delivered today. Push is an interface
// (PushSender) without an implementation: no provider is integrated.
//
// The Phase 2 authentication e-mails (verification, password reset,
// invitation) keep their own jobs: they carry single-use links generated at
// send time and are not recorded here.
//
// Design: docs/modules/notifications.md.
package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rtlbd/routevpn-core/internal/platform/database"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
)

// Template identifies a message.
type Template string

// Templates and the parameters each one takes.
const (
	SubscriptionExpiring  Template = "subscription_expiring"
	PaymentReceipt        Template = "payment_receipt"
	PaymentRefunded       Template = "payment_refunded"
	CardRedeemed          Template = "card_redeemed"
	BandwidthLimitReached Template = "bandwidth_limit_reached"
	PasswordChanged       Template = "password_changed"
	MFAEnabled            Template = "mfa_enabled"
	MFADisabled           Template = "mfa_disabled"
	NewSignIn             Template = "new_sign_in"
	RefreshTokenReused    Template = "refresh_token_reused"
	// VPNConfigurationChanged: the VPN settings changed (ADR-0035) and the
	// customer's configurations stop working.
	VPNConfigurationChanged Template = "vpn_configuration_changed"
	// DatabaseRestore: a database restore was requested from the dashboard,
	// or ended (ADR-0042). Sent to every superadmin and to the requester.
	// outcome is requested, succeeded or failed; method is logical or pitr.
	DatabaseRestore Template = "database_restore"
	// PasskeyAdded and PasskeyRemoved: a passkey was added to or removed
	// from an e-mail account (ADR-0043). name is the name its owner gave it.
	PasskeyAdded   Template = "passkey_added"
	PasskeyRemoved Template = "passkey_removed"
	// ResellerAPIKeyCreated: a reseller made an API key (ADR-0052). name is
	// the key's name, never the key.
	ResellerAPIKeyCreated Template = "reseller_api_key_created" //nolint:gosec // G101: a template name, not a credential
	// WalletToppedUp: money was added to the customer's wallet, and the
	// balance after it. WalletTopupRejected: staff refused a top-up the
	// customer submitted; reason is what they wrote for them (ADR-0054).
	WalletToppedUp      Template = "wallet_topped_up"
	WalletTopupRejected Template = "wallet_topup_rejected"
	// SubscriptionRenewed: the plan renewed by itself from the wallet; sent
	// in place of PaymentReceipt (ADR-0055). RenewalNeedsMoney and
	// RenewalNeedsAgreement take the place of SubscriptionExpiring when the
	// renewal waits for the customer: missing_minor is what the balance
	// lacks, amount_minor what a term costs now. They give the end of the
	// term, not when the renewal is due: that can be past, and the plan
	// still renews until it ends. RenewalNeedsMoney has pending_minor when
	// top-ups of the customer wait for approval: their sum.
	SubscriptionRenewed   Template = "subscription_renewed"
	RenewalNeedsMoney     Template = "renewal_needs_money"
	RenewalNeedsAgreement Template = "renewal_needs_agreement"
)

// params lists the parameters each template requires.
var params = map[Template][]string{
	SubscriptionExpiring:    {"plan_name", "ends_at"},
	PaymentReceipt:          {"invoice_number", "amount_minor", "currency", "plan_name", "ends_at"},
	PaymentRefunded:         {"invoice_number", "amount_minor", "currency"},
	CardRedeemed:            {"plan_name", "ends_at"},
	BandwidthLimitReached:   {"plan_name", "term_ends_at"},
	PasswordChanged:         {"occurred_at"},
	MFAEnabled:              {"occurred_at"},
	MFADisabled:             {"occurred_at"},
	NewSignIn:               {"occurred_at", "ip", "device"},
	RefreshTokenReused:      {"occurred_at"},
	VPNConfigurationChanged: {"occurred_at"},
	DatabaseRestore:         {"occurred_at", "outcome", "method", "requested_by", "operation_id"},
	PasskeyAdded:            {"occurred_at", "name"},
	PasskeyRemoved:          {"occurred_at", "name"},
	ResellerAPIKeyCreated:   {"occurred_at", "name"},
	WalletToppedUp:          {"amount_minor", "currency", "balance_minor"},
	WalletTopupRejected:     {"amount_minor", "currency", "reference", "reason"},
	SubscriptionRenewed:     {"invoice_number", "amount_minor", "currency", "plan_name", "ends_at"},
	RenewalNeedsMoney:       {"plan_name", "missing_minor", "currency", "ends_at"},
	RenewalNeedsAgreement:   {"plan_name", "amount_minor", "currency", "ends_at"},
}

// optional lists the parameters a template accepts besides params.
var optional = map[Template][]string{RenewalNeedsMoney: {"pending_minor"}}

// KindSend delivers one notification.
const KindSend = "notifications.send"

// maxParam bounds one parameter value (characters, so that a text in
// Bengali is not cut shorter than one in English).
const maxParam = 200

// ErrInvalid reports a malformed notification request (a programming error).
var ErrInvalid = errors.New("notifications: invalid notification")

// sanitise removes control characters (no line breaks or escapes reach a
// message) and bounds the length.
func sanitise(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxParam {
		s = string(r[:maxParam])
	}
	return s
}

func utf8RuneStart(b byte) bool { return b&0xC0 != 0x80 }

// Notify records a notification for the user in tx and queues its delivery.
// It reports false if an identical one (same template and dedup key) exists.
func Notify(ctx context.Context, tx pgx.Tx, userID uuid.UUID, t Template, dedupKey string, data map[string]string) (bool, error) {
	want, ok := params[t]
	if !ok || userID == uuid.Nil || dedupKey == "" || len(dedupKey) > 200 {
		return false, fmt.Errorf("%w: template %q", ErrInvalid, t)
	}
	clean := make(map[string]string, len(want))
	for k, v := range data {
		if !slices.Contains(want, k) && !slices.Contains(optional[t], k) {
			return false, fmt.Errorf("%w: unknown parameter %q for %s", ErrInvalid, k, t)
		}
		clean[k] = sanitise(v)
	}
	for _, k := range want {
		if clean[k] == "" {
			return false, fmt.Errorf("%w: parameter %q is required for %s", ErrInvalid, k, t)
		}
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return false, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO notifications (id, user_id, template, dedup_key, data)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (user_id, template, dedup_key) DO NOTHING`, id, userID, string(t), dedupKey, raw)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	return true, enqueue(ctx, tx, id)
}

type sendPayload struct {
	NotificationID uuid.UUID `json:"notification_id"`
}

func enqueue(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := queue.Enqueue(ctx, tx, queue.EnqueueParams{
		Kind: KindSend, Payload: sendPayload{NotificationID: id}, MaxAttempts: 8, Timeout: time.Minute,
		IdempotencyKey: id.String(),
	})
	return err
}

// Notification is one message as the user sees it.
type Notification struct {
	ID        uuid.UUID
	UserID    uuid.UUID
	Template  Template
	Channel   string
	Data      map[string]string
	Status    string
	CreatedAt time.Time
	SentAt    *time.Time
	ReadAt    *time.Time
}

const columns = `id, user_id, template, channel, data, status, created_at, sent_at, read_at`

func scan(row pgx.Row) (*Notification, error) {
	var n Notification
	var t string
	var raw []byte
	if err := row.Scan(&n.ID, &n.UserID, &t, &n.Channel, &raw, &n.Status, &n.CreatedAt, &n.SentAt, &n.ReadAt); err != nil {
		return nil, err
	}
	n.Template = Template(t)
	if err := json.Unmarshal(raw, &n.Data); err != nil {
		return nil, err
	}
	return &n, nil
}

// MaxListed bounds List.
const MaxListed = 100

// ErrNotFound means no such notification for the user.
var ErrNotFound = errors.New("notifications: not found")

// List returns the user's notifications, newest first, before the given
// notification ID (uuid.Nil for the first page).
func List(ctx context.Context, db database.DBTX, userID, before uuid.UUID, limit int) ([]*Notification, error) {
	if limit <= 0 || limit > MaxListed {
		limit = MaxListed
	}
	rows, err := db.Query(ctx, `SELECT `+columns+` FROM notifications
		WHERE user_id = $1 AND ($2 = '00000000-0000-0000-0000-000000000000'::uuid OR id < $2)
		ORDER BY id DESC LIMIT $3`, userID, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Notification{}
	for rows.Next() {
		n, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// MarkRead marks the user's notification read (idempotent).
func MarkRead(ctx context.Context, db database.DBTX, userID, id uuid.UUID) (*Notification, error) {
	n, err := scan(db.QueryRow(ctx, `UPDATE notifications SET read_at = COALESCE(read_at, now())
		WHERE id = $1 AND user_id = $2 RETURNING `+columns, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return n, err
}

// UnreadCount counts the user's unread notifications.
func UnreadCount(ctx context.Context, db database.DBTX, userID uuid.UUID) (int, error) {
	var n int
	err := db.QueryRow(ctx, `SELECT count(*) FROM notifications WHERE user_id = $1 AND read_at IS NULL`, userID).Scan(&n)
	return n, err
}
