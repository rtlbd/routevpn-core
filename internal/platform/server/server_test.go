package server

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/routetechnologies/routevpn-core/internal/platform/logger"
)

func TestServeAndGracefulShutdownWaitsForInFlight(t *testing.T) {
	started := make(chan struct{})
	var completed atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		completed.Store(true)
		_, _ = io.WriteString(w, "done")
	})
	s, err := Listen(Options{Name: "test", Addr: "127.0.0.1:0", Handler: h, ShutdownTimeout: 5 * time.Second}, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.Serve(ctx) }()

	respCh := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + s.Addr().String() + "/")
		if err != nil {
			respCh <- "error: " + err.Error()
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		respCh <- string(b)
	}()

	<-started
	cancel() // begin shutdown while the request is in flight

	if got := <-respCh; got != "done" {
		t.Fatalf("in-flight request was not completed: %q", got)
	}
	if err := <-serveErr; err != nil {
		t.Fatalf("Serve returned %v", err)
	}
	if !completed.Load() {
		t.Fatal("handler did not complete")
	}
	if _, err := http.Get("http://" + s.Addr().String() + "/"); err == nil {
		t.Fatal("server must refuse connections after shutdown")
	}
}

func TestShutdownTimeoutReportsError(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	started := make(chan struct{})
	h := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-block
	})
	s, err := Listen(Options{Name: "test", Addr: "127.0.0.1:0", Handler: h, ShutdownTimeout: 200 * time.Millisecond}, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serveErr := make(chan error, 1)
	go func() { serveErr <- s.Serve(ctx) }()
	go func() { _, _ = http.Get("http://" + s.Addr().String() + "/") }()
	<-started
	cancel()
	select {
	case err := <-serveErr:
		if err == nil {
			t.Fatal("expected incomplete shutdown error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after shutdown timeout")
	}
}

func TestListenErrorOnBusyPort(t *testing.T) {
	s, err := Listen(Options{Name: "a", Addr: "127.0.0.1:0", Handler: http.NotFoundHandler()}, logger.Discard())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.ln.Close() }()
	if _, err := Listen(Options{Name: "b", Addr: s.Addr().String(), Handler: http.NotFoundHandler()}, logger.Discard()); err == nil {
		t.Fatal("expected bind error")
	}
}
