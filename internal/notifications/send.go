package notifications

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/money"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// PushSender delivers push notifications. No implementation exists yet: a
// provider (for example FCM) is integrated later. Notify never creates push
// notifications today.
type PushSender interface {
	Push(ctx context.Context, userID uuid.UUID, title, body string) error
}

// Sender delivers notifications (worker side).
type Sender struct {
	pool     *pgxpool.Pool
	mail     mail.Sender
	push     PushSender
	linkBase string
	log      *slog.Logger
	outcomes *prometheus.CounterVec
}

// NewSender returns a Sender. push may be nil; linkBase is the public URL of
// the web application (used for links to the account pages); reg may be nil.
func NewSender(pool *pgxpool.Pool, m mail.Sender, push PushSender, linkBase string, log *slog.Logger, reg prometheus.Registerer) (*Sender, error) {
	if pool == nil || m == nil || log == nil {
		return nil, errors.New("notifications: incomplete sender configuration")
	}
	s := &Sender{pool: pool, mail: m, push: push, linkBase: strings.TrimRight(linkBase, "/"), log: log,
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "routevpn", Subsystem: "notifications", Name: "deliveries_total",
			Help: "Notification delivery attempts by template and outcome (sent, retry, failed, skipped)."}, []string{"template", "outcome"})}
	if reg != nil {
		if err := reg.Register(s.outcomes); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// Register adds the delivery handler to reg.
func (s *Sender) Register(reg *queue.Registry) error {
	return reg.Register(KindSend, queue.HandlerFunc(s.handle))
}

func (s *Sender) finish(ctx context.Context, id uuid.UUID, status, errMsg string) error {
	var e *string
	if errMsg != "" {
		m := truncate(errMsg)
		e = &m
	}
	_, err := s.pool.Exec(ctx, `UPDATE notifications SET status = $2, attempts = attempts + 1, last_error = $3,
		sent_at = CASE WHEN $2 = 'sent' THEN now() ELSE sent_at END WHERE id = $1 AND status = 'pending'`, id, status, e)
	return err
}

func (s *Sender) handle(ctx context.Context, job *queue.Job) error {
	var p sendPayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	n, err := scan(s.pool.QueryRow(ctx, `SELECT `+columns+` FROM notifications WHERE id = $1`, p.NotificationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if n.Status != "pending" {
		return nil // already delivered or given up
	}
	u, err := users.GetByID(ctx, s.pool, n.UserID)
	if err != nil && !errors.Is(err, users.ErrNotFound) {
		return err
	}
	if u == nil || (u.Status != users.StatusActive && u.Status != users.StatusPendingVerification) {
		s.outcomes.WithLabelValues(string(n.Template), "skipped").Inc()
		return s.finish(ctx, n.ID, "skipped", "")
	}
	if n.Channel == "email" && !users.Mailable(u.Email) {
		// Card accounts have no address (ADR-0031).
		s.outcomes.WithLabelValues(string(n.Template), "skipped").Inc()
		return s.finish(ctx, n.ID, "skipped", "")
	}
	msg, err := s.Render(n)
	if err != nil {
		s.outcomes.WithLabelValues(string(n.Template), "failed").Inc()
		if ferr := s.finish(ctx, n.ID, "failed", err.Error()); ferr != nil {
			return ferr
		}
		return queue.Permanent(err)
	}
	msg.To = u.Email
	var sendErr error
	switch n.Channel {
	case "email":
		sendErr = s.mail.Send(ctx, msg)
	default:
		if s.push == nil {
			s.outcomes.WithLabelValues(string(n.Template), "skipped").Inc()
			return s.finish(ctx, n.ID, "skipped", "no push provider configured")
		}
		sendErr = s.push.Push(ctx, n.UserID, msg.Subject, msg.Text)
	}
	if sendErr == nil {
		s.outcomes.WithLabelValues(string(n.Template), "sent").Inc()
		return s.finish(ctx, n.ID, "sent", "")
	}
	permanent := mail.IsPermanent(sendErr) || errors.Is(sendErr, mail.ErrInvalidMessage)
	if permanent || job.Attempt >= job.MaxAttempts {
		s.outcomes.WithLabelValues(string(n.Template), "failed").Inc()
		if err := s.finish(ctx, n.ID, "failed", sendErr.Error()); err != nil {
			return err
		}
		return queue.Permanent(sendErr)
	}
	s.outcomes.WithLabelValues(string(n.Template), "retry").Inc()
	if _, err := s.pool.Exec(ctx, `UPDATE notifications SET attempts = attempts + 1, last_error = $2 WHERE id = $1 AND status = 'pending'`,
		n.ID, truncate(sendErr.Error())); err != nil {
		return err
	}
	return sendErr
}

func truncate(s string) string {
	if len(s) <= 500 {
		return s
	}
	cut := 500
	for cut > 0 && !utf8RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// when renders an RFC 3339 timestamp for people (UTC).
func when(v string) string {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return v
	}
	return t.UTC().Format("2 January 2006, 15:04 UTC")
}

func amount(d map[string]string) string { return amountOf(d, "amount_minor") }

func amountOf(d map[string]string, param string) string {
	minor, err := strconv.ParseInt(d[param], 10, 64)
	if err != nil {
		return d[param] + " " + d["currency"]
	}
	return money.Format(minor, d["currency"])
}

const signature = "\n-- \nRouteVPN\n"

// Render builds the message (without the recipient). Parameters were
// sanitised when the notification was recorded.
func (s *Sender) Render(n *Notification) (mail.Message, error) {
	d := n.Data
	security := "\nIf this was not you, reset your password now at " + s.linkBase + "/forgot-password and review the sessions of your account.\n"
	switch n.Template {
	case SubscriptionExpiring:
		return mail.Message{Subject: "Your RouteVPN subscription ends soon",
			Text: fmt.Sprintf("Your %s subscription ends on %s.\n\nRenew it before then to stay connected.\n", d["plan_name"], when(d["ends_at"])) + signature}, nil
	case PaymentReceipt:
		return mail.Message{Subject: "Your RouteVPN receipt",
			Text: fmt.Sprintf("Thank you for your payment.\n\nInvoice: %s\nAmount: %s\nPlan: %s\nYour subscription now ends on %s.\n",
				d["invoice_number"], amount(d), d["plan_name"], when(d["ends_at"])) + signature}, nil
	case PaymentRefunded:
		return mail.Message{Subject: "Your RouteVPN refund",
			Text: fmt.Sprintf("A refund of %s was issued for invoice %s.\n\nIf you paid from your RouteVPN wallet, the money is back in it. "+
				"Otherwise it can take a few days to reach your account.\n", amount(d), d["invoice_number"]) + signature}, nil
	case CardRedeemed:
		return mail.Message{Subject: "Your RouteVPN card was redeemed",
			Text: fmt.Sprintf("A scratch card for %s was redeemed on your account.\nYour subscription now ends on %s.\n", d["plan_name"], when(d["ends_at"])) + signature}, nil
	case BandwidthLimitReached:
		return mail.Message{Subject: "You reached your RouteVPN data limit",
			Text: fmt.Sprintf("You have used all the data included in your %s plan for the current period.\n"+
				"Your devices are disconnected until the next period starts on %s.\n", d["plan_name"], when(d["term_ends_at"])) + signature}, nil
	case PasswordChanged:
		return mail.Message{Subject: "Your RouteVPN password was changed",
			Text: fmt.Sprintf("The password of your RouteVPN account was changed on %s.\n", when(d["occurred_at"])) + security + signature}, nil
	case MFAEnabled:
		return mail.Message{Subject: "Two-factor authentication was turned on",
			Text: fmt.Sprintf("Two-factor authentication was turned on for your RouteVPN account on %s.\n", when(d["occurred_at"])) + security + signature}, nil
	case MFADisabled:
		return mail.Message{Subject: "Two-factor authentication was turned off",
			Text: fmt.Sprintf("Two-factor authentication was turned off for your RouteVPN account on %s.\n", when(d["occurred_at"])) + security + signature}, nil
	case PasskeyAdded:
		return mail.Message{Subject: "A passkey was added to your RouteVPN account",
			Text: fmt.Sprintf("The passkey \"%s\" was added to your RouteVPN account on %s. It can sign in to the account "+
				"without a password.\n", d["name"], when(d["occurred_at"])) + security + signature}, nil
	case PasskeyRemoved:
		return mail.Message{Subject: "A passkey was removed from your RouteVPN account",
			Text: fmt.Sprintf("The passkey \"%s\" was removed from your RouteVPN account on %s.\n", d["name"], when(d["occurred_at"])) +
				security + signature}, nil
	case ResellerAPIKeyCreated:
		return mail.Message{Subject: "An API key was made for your RouteVPN reseller account",
			Text: fmt.Sprintf("The API key \"%s\" was made for your RouteVPN reseller account on %s. Whoever has the key can use "+
				"your reseller account, and your wallet if the key allows it.\n\nIf you did not make it, turn it off at %s/reseller/api.\n",
				d["name"], when(d["occurred_at"]), s.linkBase) + security + signature}, nil
	case WalletToppedUp:
		return mail.Message{Subject: "Money was added to your RouteVPN wallet",
			Text: fmt.Sprintf("%s was added to your RouteVPN wallet. Your balance is now %s.\n\nBuy or extend a plan with it at %s/app/plans.\n",
				amount(d), amountOf(d, "balance_minor"), s.linkBase) + signature}, nil
	case WalletTopupRejected:
		return mail.Message{Subject: "Your RouteVPN top-up was not accepted",
			Text: fmt.Sprintf("We could not add %s to your RouteVPN wallet.\n\nTransaction ID: %s\nReason: %s\n\n"+
				"If the transaction ID was wrong, submit the top-up again with the right one.\n", amount(d), d["reference"], d["reason"]) + signature}, nil
	case SubscriptionRenewed:
		return mail.Message{Subject: "Your RouteVPN plan was renewed",
			Text: fmt.Sprintf("Your %s plan was renewed from your RouteVPN wallet.\n\nInvoice: %s\nAmount: %s\nYour subscription now ends on %s.\n\n"+
				"You can turn off automatic renewal at %s/app/billing.\n", d["plan_name"], d["invoice_number"], amount(d), when(d["ends_at"]), s.linkBase) +
				signature}, nil
	case RenewalNeedsMoney:
		return needsMoneyMessage(d, s.linkBase), nil
	case RenewalNeedsAgreement:
		return mail.Message{Subject: "Your RouteVPN plan does not renew without your OK",
			Text: fmt.Sprintf("Your %s plan ends on %s. The plan, its price or its length is not the one you agreed to, so it does not "+
				"renew by itself.\n\nIt now costs %s. If that is fine, agree to it at %s/app/billing before the plan ends.\n",
				d["plan_name"], when(d["ends_at"]), amount(d), s.linkBase) + signature}, nil
	case NewSignIn:
		return mail.Message{Subject: "New sign-in to your RouteVPN account",
			Text: fmt.Sprintf("Your RouteVPN account was signed in to on %s from a device or network it has not used recently.\n\n"+
				"Address: %s\nDevice: %s\n", when(d["occurred_at"]), d["ip"], d["device"]) + security + signature}, nil
	case RefreshTokenReused:
		return mail.Message{Subject: "We signed out a session of your RouteVPN account",
			Text: fmt.Sprintf("On %s an old sign-in token of your RouteVPN account was used again. That can mean it was copied "+
				"from one of your devices, so we signed that session out. Sign in again on the devices you use.\n", when(d["occurred_at"])) +
				security + signature}, nil
	case VPNConfigurationChanged:
		return mail.Message{Subject: "Download your RouteVPN configuration again",
			Text: fmt.Sprintf("On %s we changed the connection settings of our VPN servers. The configuration in your VPN app "+
				"stops working within a few minutes.\n\nSign in at %s/app/devices, open each of your devices and import its "+
				"configuration again (scan the new QR code or download the file).\n", when(d["occurred_at"]), s.linkBase) + signature}, nil
	case DatabaseRestore:
		return restoreMessage(d, s.linkBase), nil
	}
	return mail.Message{}, fmt.Errorf("%w: unknown template %q", ErrInvalid, n.Template)
}

// Handle delivers one notification job (tests and tools; the worker uses
// Register).
func (s *Sender) Handle(ctx context.Context, job *queue.Job) error {
	if job.Kind != KindSend {
		return fmt.Errorf("notifications: no handler for %q", job.Kind)
	}
	return s.handle(ctx, job)
}

// needsMoneyMessage tells a customer what the wallet lacks for the automatic
// renewal (ADR-0055). It never asks for money that waits for approval.
func needsMoneyMessage(d map[string]string, linkBase string) mail.Message {
	missing, _ := strconv.ParseInt(d["missing_minor"], 10, 64)
	pending, _ := strconv.ParseInt(d["pending_minor"], 10, 64) // absent: 0
	text := fmt.Sprintf("Your %s plan ends on %s. Your RouteVPN wallet needs %s more to renew it.\n\n",
		d["plan_name"], when(d["ends_at"]), amountOf(d, "missing_minor"))
	waits := fmt.Sprintf("Your top-up of %s waits for our approval. Please do not send that money again.", amountOf(d, "pending_minor"))
	const renews = "The plan renews by itself if the money is there before it ends.\n"
	if pending > 0 && pending >= missing {
		return mail.Message{Subject: "Your RouteVPN plan waits for your top-up",
			Text: text + waits + " It is enough, so there is nothing more to pay.\n\nThe plan renews by itself if we approve the top-up before it ends. " +
				fmt.Sprintf("See it at %s/app/billing.\n", linkBase) + signature}
	}
	add := "the money"
	if pending > 0 {
		text += waits + "\n\n"
		add = "the other " + money.Format(missing-pending, d["currency"])
	}
	return mail.Message{Subject: "Add money to renew your RouteVPN plan",
		Text: text + fmt.Sprintf("Add %s at %s/app/billing. We check every top-up, so please do not wait until the last hours. ", add, linkBase) +
			renews + signature}
}

// restoreMessage is the notice of a database restore (ADR-0042).
func restoreMessage(d map[string]string, linkBase string) mail.Message {
	method := "a logical backup"
	if d["method"] == "pitr" {
		method = "the point-in-time archive"
	}
	link := linkBase + "/admin/backups"
	switch d["outcome"] {
	case "succeeded":
		return mail.Message{Subject: "RouteVPN database restored",
			Text: fmt.Sprintf("The RouteVPN database was restored from %s on %s (operation %s, requested by %s).\n\n"+
				"Everything written after the backup's point in time is gone. Reconcile the nodes and check the "+
				"audit log: %s\n", method, when(d["occurred_at"]), d["operation_id"], d["requested_by"], link) + signature}
	case "failed":
		return mail.Message{Subject: "RouteVPN database restore FAILED",
			Text: fmt.Sprintf("A restore of the RouteVPN database from %s failed on %s (operation %s, requested by %s).\n\n"+
				"See the operation's log: %s\n", method, when(d["occurred_at"]), d["operation_id"], d["requested_by"], link) + signature}
	}
	return mail.Message{Subject: "RouteVPN database restore requested",
		Text: fmt.Sprintf("%s asked on %s to restore the RouteVPN database from %s (operation %s).\n\n"+
			"The service stops while the backup is restored. If you did not expect this, sign in and check: %s\n",
			d["requested_by"], when(d["occurred_at"]), method, d["operation_id"], link) + signature}
}
