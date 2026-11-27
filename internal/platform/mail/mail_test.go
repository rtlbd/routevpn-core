package mail

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuild(t *testing.T) {
	from, _ := mail.ParseAddress("RouteVPN <no-reply@routevpn.example>")
	body, rcpt, err := Build(from, Message{
		To:      "user@example.com",
		Subject: "Bestätigen Sie Ihre E-Mail",
		Text:    "Hello,\n.\nLink: https://app.example/verify?token=abc=def\n",
	}, time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if rcpt != "user@example.com" {
		t.Fatalf("rcpt = %q", rcpt)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("not a valid RFC 5322 message: %v", err)
	}
	subj, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subj != "Bestätigen Sie Ihre E-Mail" {
		t.Fatalf("subject = %q %v", subj, err)
	}
	for k, want := range map[string]string{
		"From": `"RouteVPN" <no-reply@routevpn.example>`, "To": "<user@example.com>",
		"Content-Type": "text/plain; charset=utf-8", "Content-Transfer-Encoding": "quoted-printable",
		"Date": "Fri, 27 Nov 2026 10:00:00 +0000",
	} {
		if got := msg.Header.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if !strings.HasSuffix(msg.Header.Get("Message-Id"), "@routevpn.example>") {
		t.Errorf("Message-ID = %q", msg.Header.Get("Message-Id"))
	}
	decoded, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(decoded), "token=abc=def") || !strings.Contains(string(decoded), "\r\n.\r\n") {
		t.Fatalf("body = %q", decoded)
	}
	if strings.Contains(string(body), "\n") && strings.Count(string(body), "\n") != strings.Count(string(body), "\r\n") {
		t.Fatal("all line endings must be CRLF")
	}
}

func TestBuildRejectsInjection(t *testing.T) {
	from, _ := mail.ParseAddress("no-reply@routevpn.example")
	for _, m := range []Message{
		{To: "a@example.com\r\nBcc: victim@example.com", Subject: "s", Text: "t"},
		{To: "a@example.com", Subject: "hi\r\nBcc: victim@example.com", Text: "t"},
		{To: "Evil <a@example.com>", Subject: "s", Text: "t"},
		{To: "a@example.com, b@example.com", Subject: "s", Text: "t"},
		{To: "not-an-address", Subject: "s", Text: "t"},
		{To: "a@example.com", Subject: "", Text: "t"},
	} {
		if _, _, err := Build(from, m, time.Now()); !errors.Is(err, ErrInvalidMessage) {
			t.Errorf("%+v: want ErrInvalidMessage, got %v", m, err)
		}
	}
}

func TestNewSMTPValidation(t *testing.T) {
	ok := SMTPConfig{Host: "smtp.example.com", Port: 587, From: "no-reply@example.com", TLSMode: TLSModeSTARTTLS}
	if _, err := NewSMTP(ok); err != nil {
		t.Fatal(err)
	}
	for _, mut := range []func(*SMTPConfig){
		func(c *SMTPConfig) { c.Host = "" },
		func(c *SMTPConfig) { c.Port = 0 },
		func(c *SMTPConfig) { c.TLSMode = "ssl" },
		func(c *SMTPConfig) { c.From = "nope" },
	} {
		c := ok
		mut(&c)
		if _, err := NewSMTP(c); err == nil {
			t.Errorf("%+v should be rejected", c)
		}
	}
}

// fakeSMTP is a minimal SMTP server for tests: it accepts one session and
// records the envelope and data. offerSTARTTLS only advertises the extension.
type fakeSMTP struct {
	ln            net.Listener
	offerSTARTTLS bool
	rcptCode      int
	mu            sync.Mutex
	from, rcpt    string
	data          string
	quitCalled    bool
}

func startFakeSMTP(t *testing.T, offerSTARTTLS bool, rcptCode int) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, offerSTARTTLS: offerSTARTTLS, rcptCode: rcptCode}
	t.Cleanup(func() { _ = ln.Close() })
	go f.serve()
	return f
}

func (f *fakeSMTP) serve() {
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	tp := textproto.NewConn(conn)
	_ = tp.PrintfLine("220 fake ESMTP")
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		switch cmd {
		case "EHLO", "HELO":
			if f.offerSTARTTLS {
				_ = tp.PrintfLine("250-fake\r\n250 STARTTLS")
			} else {
				_ = tp.PrintfLine("250-fake\r\n250 8BITMIME")
			}
		case "MAIL":
			f.mu.Lock()
			f.from = line
			f.mu.Unlock()
			_ = tp.PrintfLine("250 OK")
		case "RCPT":
			f.mu.Lock()
			f.rcpt = line
			f.mu.Unlock()
			if f.rcptCode != 0 {
				_ = tp.PrintfLine("%d no such user", f.rcptCode)
				continue
			}
			_ = tp.PrintfLine("250 OK")
		case "DATA":
			_ = tp.PrintfLine("354 go ahead")
			b, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.data = string(b)
			f.mu.Unlock()
			_ = tp.PrintfLine("250 queued")
		case "QUIT":
			f.mu.Lock()
			f.quitCalled = true
			f.mu.Unlock()
			_ = tp.PrintfLine("221 bye")
			return
		default:
			_ = tp.PrintfLine("502 not implemented")
		}
	}
}

func (f *fakeSMTP) port() int {
	_, p, _ := net.SplitHostPort(f.ln.Addr().String())
	n, _ := strconv.Atoi(p)
	return n
}

func TestSendOverPlainSMTP(t *testing.T) {
	f := startFakeSMTP(t, false, 0)
	s, err := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: f.port(), From: "RouteVPN <no-reply@routevpn.example>",
		TLSMode: TLSModeNone, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), Message{To: "user@example.com", Subject: "Hi", Text: "line1\n.\nline3"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.from != "MAIL FROM:<no-reply@routevpn.example> BODY=8BITMIME" && f.from != "MAIL FROM:<no-reply@routevpn.example>" {
		t.Errorf("MAIL = %q", f.from)
	}
	if f.rcpt != "RCPT TO:<user@example.com>" {
		t.Errorf("RCPT = %q", f.rcpt)
	}
	msg, err := mail.ReadMessage(bufio.NewReader(strings.NewReader(f.data)))
	if err != nil {
		t.Fatalf("server received an invalid message: %v", err)
	}
	b, _ := io.ReadAll(quotedprintable.NewReader(msg.Body))
	// textproto's dot reader normalises CRLF to LF; what matters is that the
	// line consisting of a single "." survived SMTP dot-stuffing intact.
	if !strings.Contains(string(b), "line1\n.\nline3") {
		t.Fatalf("dot-stuffing round trip failed: %q", b)
	}
	if !f.quitCalled {
		t.Error("QUIT not sent")
	}
}

func TestSTARTTLSRequiredButMissingIsRefused(t *testing.T) {
	f := startFakeSMTP(t, false, 0)
	s, _ := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: f.port(), From: "no-reply@routevpn.example",
		TLSMode: TLSModeSTARTTLS, Timeout: 5 * time.Second})
	err := s.Send(context.Background(), Message{To: "user@example.com", Subject: "Hi", Text: "secret link"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("want STARTTLS refusal, got %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.data != "" || f.rcpt != "" {
		t.Fatal("message data must not be sent without TLS")
	}
}

func TestPermanentRecipientRejection(t *testing.T) {
	f := startFakeSMTP(t, false, 550)
	s, _ := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: f.port(), From: "no-reply@routevpn.example",
		TLSMode: TLSModeNone, Timeout: 5 * time.Second})
	err := s.Send(context.Background(), Message{To: "ghost@example.com", Subject: "Hi", Text: "x"})
	if err == nil || !IsPermanent(err) {
		t.Fatalf("550 must be permanent, got %v", err)
	}
	if IsPermanent(errors.New("connection reset")) {
		t.Fatal("network errors are not permanent")
	}
}

func TestUnreachableServerIsTransient(t *testing.T) {
	s, _ := NewSMTP(SMTPConfig{Host: "127.0.0.1", Port: 1, From: "no-reply@routevpn.example",
		TLSMode: TLSModeNone, Timeout: time.Second})
	err := s.Send(context.Background(), Message{To: "user@example.com", Subject: "Hi", Text: "x"})
	if err == nil || IsPermanent(err) {
		t.Fatalf("connection failure must be a transient error, got %v", err)
	}
}
