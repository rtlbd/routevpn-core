package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/platform/mail"
	"github.com/rtlbd/routevpn-core/internal/platform/periodic"
	"github.com/rtlbd/routevpn-core/internal/platform/queue"
	"github.com/rtlbd/routevpn-core/internal/users"
)

// Job kinds. Payloads carry only a user ID: single-use tokens are generated
// by the worker when the e-mail is sent, so a plaintext token never sits in
// the jobs table.
const (
	KindSendVerificationEmail   = "auth.send_verification_email"
	KindSendResetEmail          = "auth.send_password_reset"
	KindSendAccountExistsNotice = "auth.send_account_exists_notice"
)

type userPayload struct {
	UserID uuid.UUID `json:"user_id"`
}

type resetPayload struct {
	UserID  uuid.UUID `json:"user_id"`
	Purpose string    `json:"purpose"`
}

// Mailer sends the authentication e-mails (worker side).
type Mailer struct {
	pool     *pgxpool.Pool
	sender   mail.Sender
	linkBase string
	log      *slog.Logger
	repo     Repository
}

// NewMailer returns a Mailer. linkBase is the public URL of the web
// application that hosts the /verify-email and /reset-password pages.
func NewMailer(pool *pgxpool.Pool, sender mail.Sender, linkBase string, log *slog.Logger) (*Mailer, error) {
	u, err := url.Parse(linkBase)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("auth: invalid e-mail link base URL")
	}
	if pool == nil || sender == nil || log == nil {
		return nil, errors.New("auth: incomplete mailer configuration")
	}
	return &Mailer{pool: pool, sender: sender, linkBase: strings.TrimRight(linkBase, "/"), log: log}, nil
}

// Register adds the e-mail job handlers to reg.
func (m *Mailer) Register(reg *queue.Registry) error {
	for kind, h := range map[string]queue.HandlerFunc{
		KindSendVerificationEmail:     m.sendVerification,
		KindSendResetEmail:            m.sendReset,
		KindSendAccountExistsNotice:   m.sendAccountExists,
		KindSendLoginCode:             m.sendLoginCode,
		KindSendPasswordRemovedNotice: m.sendPasswordRemoved,
	} {
		if err := reg.Register(kind, h); err != nil {
			return err
		}
	}
	return nil
}

func (m *Mailer) link(path, token string) string {
	if token == "" {
		return m.linkBase + path
	}
	return m.linkBase + path + "?token=" + url.QueryEscape(token)
}

// loadRecipient returns the account if it may still receive auth e-mail;
// nil means the job has nothing to do (e.g. the account was deleted).
func (m *Mailer) loadRecipient(ctx context.Context, id uuid.UUID) (*users.User, error) {
	u, err := users.GetByID(ctx, m.pool, id)
	if errors.Is(err, users.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if u.Status != users.StatusActive && u.Status != users.StatusPendingVerification {
		return nil, nil
	}
	if !users.Mailable(u.Email) {
		return nil, nil // a card account (ADR-0031)
	}
	return u, nil
}

func (m *Mailer) send(ctx context.Context, msg mail.Message) error {
	err := m.sender.Send(ctx, msg)
	if err != nil && (mail.IsPermanent(err) || errors.Is(err, mail.ErrInvalidMessage)) {
		return queue.Permanent(err)
	}
	return err
}

// sendVerification makes a verification link and code and e-mails them. Both
// are made under the users row lock, like every credential change
// (claim.go): an account that was confirmed, suspended or deleted since the
// job was queued gets neither, so a confirmation cannot be followed by a
// new link or code for the same address.
//
// The two do different things, and the e-mail says so (verificationText): the
// code makes its user the account's owner, the link confirms the address and
// keeps the password of whoever registered it.
func (m *Mailer) sendVerification(ctx context.Context, job *queue.Job) error {
	var p userPayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	plain, hash, err := NewOpaqueToken()
	if err != nil {
		return err
	}
	var to, code string
	if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		u, err := users.GetByIDForUpdate(ctx, tx, p.UserID)
		if errors.Is(err, users.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !claimable(u) || !users.Mailable(u.Email) {
			return nil
		}
		if err := m.repo.replaceVerificationToken(ctx, tx, u.ID, hash, verificationTTL); err != nil {
			return err
		}
		if code, err = newAccountCode(ctx, tx, u.ID, CodePurposeVerifyEmail); err != nil {
			return err
		}
		to = u.Email
		return nil
	}); err != nil {
		return err
	}
	if to == "" {
		return nil // nothing to confirm any more
	}
	return m.send(ctx, mail.Message{
		To:      to,
		Subject: "Confirm your RouteVPN e-mail address",
		Text:    m.verificationText(code, plain),
	})
}

// verificationText is the body of the verification e-mail. The same e-mail
// goes to whoever registered the address and to whoever reads its mailbox,
// who need not be the same person (claim.go), and it is also what
// resend-code sends when the app asks for a new code. So the code comes
// first, and the link says whom it is for: it keeps the password of the
// person who registered, which is right for that person and wrong for
// everybody else.
//
// Each sentence describes what this package does. Check the text when one of
// these changes: VerifyEmailCode and claim (the code), VerifyEmail (the
// link), ResetPassword (where "Forgot password" leads), the two lifetimes.
// The link stays on a line of its own: tests and the dashboard's end-to-end
// tests read the token from it.
func (m *Mailer) verificationText(code, token string) string {
	return "Enter this code in the RouteVPN app to confirm your e-mail address:\n\n    " + code + "\n\n" +
		fmt.Sprintf("The code expires in %s and works once.\n\n", humanDuration(accountCodeTTL)) +
		"If you registered this account yourself, for example on the website, you can open this link instead:\n\n" +
		m.link("/verify-email", token) + "\n\n" +
		fmt.Sprintf("The link expires in %s and can be used once. ", humanDuration(verificationTTL)) +
		"It keeps the password chosen by the person who registered the account.\n\n" +
		"If you did not register this account yourself, do not open the link. " +
		"Use the code above, or \"Forgot password\":\n\n" +
		m.link("/forgot-password", "") + "\n\n" +
		"With either, a password that someone else chose stops working, and you can set your own.\n\n" +
		"If you do not want a RouteVPN account, ignore this message.\n"
}

func (m *Mailer) sendReset(ctx context.Context, job *queue.Job) error {
	var p resetPayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	var ttl time.Duration
	switch p.Purpose {
	case PurposeReset:
		ttl = resetTTL
	case PurposeInvite:
		ttl = inviteTTL
	default:
		return queue.Permanent(fmt.Errorf("unknown reset purpose %q", p.Purpose))
	}
	u, err := m.loadRecipient(ctx, p.UserID)
	if err != nil || u == nil {
		return err
	}
	if p.Purpose == PurposeInvite && u.PasswordHash != users.NoPassword {
		// The invitation was already accepted (or a password set otherwise).
		return nil
	}
	plain, hash, err := NewOpaqueToken()
	if err != nil {
		return err
	}
	var code string
	if err := pgx.BeginFunc(ctx, m.pool, func(tx pgx.Tx) error {
		// The users row first: the lock order of every transaction that
		// writes an account's credentials (claim.go).
		if _, err := users.GetByIDForUpdate(ctx, tx, u.ID); err != nil {
			return err
		}
		if err := m.repo.replaceResetToken(ctx, tx, u.ID, p.Purpose, hash, ttl); err != nil {
			return err
		}
		// A reset of an e-mail account also gets a code for the app; an
		// invitation does not (staff set their first password in the
		// dashboard).
		if p.Purpose == PurposeReset && u.Kind == users.KindEmail {
			code, err = newAccountCode(ctx, tx, u.ID, CodePurposeResetPassword)
		}
		return err
	}); err != nil {
		return err
	}
	msg := mail.Message{To: u.Email}
	link := m.link("/reset-password", plain)
	if p.Purpose == PurposeInvite {
		msg.Subject = "You have been invited to RouteVPN"
		msg.Text = "An account has been created for you. Choose a password to activate it:\n\n" + link + "\n\n" +
			fmt.Sprintf("The link expires in %s and can be used once.\n", humanDuration(ttl))
	} else {
		msg.Subject = "Reset your RouteVPN password"
		msg.Text = "A password reset was requested for your account. Choose a new password here:\n\n" + link + "\n\n" +
			fmt.Sprintf("The link expires in %s and can be used once. ", humanDuration(ttl)) +
			"Resetting your password signs you out on every device.\n\n"
		if code != "" {
			msg.Text += "In the RouteVPN app, enter this code instead:\n\n    " + code + "\n\n" +
				fmt.Sprintf("The code expires in %s and works once.\n\n", humanDuration(accountCodeTTL))
		}
		msg.Text += "If you did not ask for this, ignore this message: your password has not changed.\n"
	}
	return m.send(ctx, msg)
}

func (m *Mailer) sendAccountExists(ctx context.Context, job *queue.Job) error {
	var p userPayload
	if err := job.DecodePayload(&p); err != nil {
		return err
	}
	u, err := m.loadRecipient(ctx, p.UserID)
	if err != nil || u == nil {
		return err
	}
	return m.send(ctx, mail.Message{
		To:      u.Email,
		Subject: "Someone tried to register with your e-mail address",
		Text: "Someone tried to create a RouteVPN account with this e-mail address, which already has an account.\n\n" +
			"If it was you, sign in instead. If you forgot your password, reset it here:\n\n" +
			m.link("/forgot-password", "") + "\n\n" +
			"If it was not you, no action is needed: your account has not changed.\n",
	})
}

func humanDuration(d time.Duration) string {
	switch {
	case d%time.Hour == 0 && d >= 2*time.Hour:
		return fmt.Sprintf("%d hours", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%d minutes", d/time.Minute)
	}
	return d.String()
}

// CleanupTask returns the periodic task that deletes expired tokens and old
// sessions.
func CleanupTask(pool *pgxpool.Pool, log *slog.Logger) periodic.Task {
	return periodic.Task{
		Name:     "auth_cleanup",
		Interval: time.Hour,
		Run: func(ctx context.Context) error {
			n, err := Repository{}.Cleanup(ctx, pool)
			if err != nil {
				return err
			}
			// Keys are table descriptions without "token", which the logger
			// would redact as a sensitive key name.
			attrs := make([]any, 0, len(n))
			for k, v := range n {
				attrs = append(attrs, slog.Int64(k, v))
			}
			log.InfoContext(ctx, "auth cleanup finished", slog.Group("deleted", attrs...))
			return nil
		},
	}
}
