// Package mail sends plain-text e-mail over SMTP.
//
// Security properties:
//   - Header injection is impossible: recipients and subjects containing CR
//     or LF are rejected, and the recipient must be a bare address.
//   - With TLSMode "starttls" the connection is upgraded before any
//     authentication or message data; a server that does not offer STARTTLS
//     is an error, never a silent downgrade to plaintext.
//   - Credentials are only sent over TLS (net/smtp's PlainAuth enforces this
//     for every host except localhost).
package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// TLS modes.
const (
	TLSModeSTARTTLS = "starttls"
	TLSModeImplicit = "tls"
	TLSModeNone     = "none"
)

// Message is a plain-text e-mail to a single recipient.
type Message struct {
	To      string
	Subject string
	Text    string
}

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// SMTPConfig configures SMTPSender.
type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	// From is an RFC 5322 address, e.g. "RouteVPN <no-reply@example.com>".
	From    string
	TLSMode string
	Timeout time.Duration
	// HeloName is sent in EHLO; defaults to "localhost".
	HeloName string
}

// SMTPSender is a Sender that talks SMTP to a relay.
type SMTPSender struct {
	cfg  SMTPConfig
	from *mail.Address
}

// NewSMTP validates cfg and returns a sender.
func NewSMTP(cfg SMTPConfig) (*SMTPSender, error) {
	if cfg.Host == "" || cfg.Port < 1 || cfg.Port > 65535 {
		return nil, errors.New("mail: SMTP host and port are required")
	}
	switch cfg.TLSMode {
	case TLSModeSTARTTLS, TLSModeImplicit, TLSModeNone:
	default:
		return nil, fmt.Errorf("mail: unsupported TLS mode %q", cfg.TLSMode)
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, fmt.Errorf("mail: invalid From address: %w", err)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.HeloName == "" {
		cfg.HeloName = "localhost"
	}
	return &SMTPSender{cfg: cfg, from: from}, nil
}

// Send delivers m. Errors wrapping an SMTP 5xx reply are permanent
// (IsPermanent); everything else is worth retrying.
func (s *SMTPSender) Send(ctx context.Context, m Message) error {
	body, rcpt, err := Build(s.from, m, time.Now())
	if err != nil {
		return err
	}

	deadline := time.Now().Add(s.cfg.Timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	dialer := &net.Dialer{Timeout: time.Until(deadline)}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("mail: connect %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("mail: set deadline: %w", err)
	}
	tlsCfg := &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}
	if s.cfg.TLSMode == TLSModeImplicit {
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("mail: TLS handshake: %w", err)
		}
		conn = tc
	}

	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		return fmt.Errorf("mail: greeting: %w", err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Hello(s.cfg.HeloName); err != nil {
		return fmt.Errorf("mail: EHLO: %w", err)
	}
	if s.cfg.TLSMode == TLSModeSTARTTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("mail: server does not offer STARTTLS; refusing to send in plaintext")
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("mail: STARTTLS: %w", err)
		}
	}
	if s.cfg.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)); err != nil {
			return fmt.Errorf("mail: AUTH: %w", err)
		}
	}
	if err := c.Mail(s.from.Address); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	if err := c.Rcpt(rcpt); err != nil {
		return fmt.Errorf("mail: RCPT TO: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("mail: write body: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: end of data: %w", err)
	}
	if err := c.Quit(); err != nil {
		// The message was accepted at end-of-data; a failed QUIT is not a
		// delivery failure and must not trigger a duplicate send.
		return nil
	}
	return nil
}

// IsPermanent reports whether err is an SMTP 5xx reply (e.g. unknown
// recipient), which retrying cannot fix.
func IsPermanent(err error) bool {
	var te *textproto.Error
	return errors.As(err, &te) && te.Code >= 500 && te.Code < 600
}

// ErrInvalidMessage reports a message that can never be sent.
var ErrInvalidMessage = errors.New("mail: invalid message")

// Build renders m as an RFC 5322 message and returns it with the bare
// recipient address.
func Build(from *mail.Address, m Message, now time.Time) ([]byte, string, error) {
	if strings.ContainsAny(m.To, "\r\n") || strings.ContainsAny(m.Subject, "\r\n") {
		return nil, "", fmt.Errorf("%w: CR/LF in recipient or subject", ErrInvalidMessage)
	}
	to, err := mail.ParseAddress(m.To)
	if err != nil || to.Name != "" || to.Address != m.To {
		return nil, "", fmt.Errorf("%w: recipient must be a bare address", ErrInvalidMessage)
	}
	if m.Subject == "" || m.Text == "" {
		return nil, "", fmt.Errorf("%w: subject and body are required", ErrInvalidMessage)
	}
	domain := "localhost"
	if i := strings.LastIndexByte(from.Address, '@'); i >= 0 {
		domain = from.Address[i+1:]
	}

	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", from.String())
	header("To", to.String())
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", now.UTC().Format(time.RFC1123Z))
	header("Message-ID", "<"+uuid.NewString()+"@"+domain+">")
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=utf-8")
	header("Content-Transfer-Encoding", "quoted-printable")
	header("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")

	qp := quotedprintable.NewWriter(&b)
	text := strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\r\n")
	if _, err := qp.Write([]byte(text)); err != nil {
		return nil, "", err
	}
	if err := qp.Close(); err != nil {
		return nil, "", err
	}
	return b.Bytes(), to.Address, nil
}
