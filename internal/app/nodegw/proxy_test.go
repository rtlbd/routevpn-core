package nodegw

import (
	"bufio"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

// dialAndRead connects to ln, writes payload, and returns what the
// accepted side sees: its remote address and the first line it reads (or
// the read error).
func dialAndRead(t *testing.T, ln net.Listener, payload string) (net.Addr, string, error) {
	t.Helper()
	type accepted struct {
		addr net.Addr
		line string
		err  error
	}
	ch := make(chan accepted, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			ch <- accepted{err: err}
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		line, err := bufio.NewReader(c).ReadString('\n')
		ch <- accepted{addr: c.RemoteAddr(), line: line, err: err}
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := io.WriteString(c, payload); err != nil {
		t.Fatal(err)
	}
	select {
	case a := <-ch:
		return a.addr, a.line, a.err
	case <-time.After(10 * time.Second):
		t.Fatal("no connection accepted")
		return nil, "", nil
	}
}

func TestProxyListener(t *testing.T) {
	raw := func() net.Listener {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		return ln
	}
	header := "PROXY TCP4 203.0.113.7 10.0.0.1 40000 9443\r\n"

	// Disabled: the listener is unchanged.
	plain := raw()
	if ln, err := proxyListener(plain, nil); err != nil || ln != plain {
		t.Fatalf("disabled: %v %v", ln, err)
	}

	// From a trusted balancer the header is required and its source becomes
	// the peer address.
	trusted, err := proxyListener(raw(), []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")})
	if err != nil {
		t.Fatal(err)
	}
	addr, line, err := dialAndRead(t, trusted, header+"hello\n")
	if err != nil || line != "hello\n" || addr.String() != "203.0.113.7:40000" {
		t.Fatalf("trusted with header: %v %q %v", addr, line, err)
	}
	if _, _, err := dialAndRead(t, trusted, "hello\n"); err == nil {
		t.Fatal("trusted source without a header accepted")
	}

	// From an untrusted source a header is refused (it could be spoofed),
	// and a direct connection keeps its real address.
	untrusted, err := proxyListener(raw(), []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")})
	if err != nil {
		t.Fatal(err)
	}
	if addr, _, err := dialAndRead(t, untrusted, header+"hello\n"); err == nil {
		t.Fatalf("spoofed header from an untrusted source accepted (peer %v)", addr)
	}
	addr, line, err = dialAndRead(t, untrusted, "hello\n")
	if err != nil || line != "hello\n" || !netip.MustParseAddrPort(addr.String()).Addr().IsLoopback() {
		t.Fatalf("direct connection: %v %q %v", addr, line, err)
	}
}
