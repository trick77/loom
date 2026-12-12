package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trick77/loom/internal/background"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/waittest"
)

// Shutdown order matters because the database closes right after serve()
// returns: in-flight requests are told to stop (their context is canceled with
// a shutdown cause, so a stream unwinds and persists its partial answer), the
// listener drains, and then the background group is waited for.
func TestServeShutdownCancelsRequestsThenDrainsBackground(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	requestStarted := make(chan struct{})
	requestCause := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hang", func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-r.Context().Done()
		requestCause <- context.Cause(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	srv := httpx.NewServer(ln.Addr().String(), mux)

	ctx, cancel := context.WithCancel(context.Background())
	bg := background.New(context.Background())
	// The task represents an in-flight refresh: it finishes on its own shortly
	// after the shutdown begins and must be allowed to, not cancelled.
	var backgroundFinished, backgroundCancelled atomic.Bool
	backgroundRelease := make(chan struct{})
	bg.Spawn(context.Background(), "drain", func(ctx context.Context) {
		<-backgroundRelease
		time.Sleep(50 * time.Millisecond)
		backgroundCancelled.Store(ctx.Err() != nil)
		backgroundFinished.Store(true)
	})

	served := make(chan error, 1)
	cancelBase := testBase(t, srv)
	go func() { served <- serve(ctx, srv, ln, bg, cancelBase, func(context.Context) {}) }()
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/hang")
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	waittest.Done(t, "the request reaching the handler", requestStarted)

	cancel()
	close(backgroundRelease)

	if err := waittest.Recv(t, "serve() returning after the signal", served); err != nil {
		t.Fatalf("serve() error = %v", err)
	}
	if !errors.Is(<-requestCause, errServerShuttingDown) {
		t.Fatal("request context was not canceled with the shutdown cause")
	}
	if !backgroundFinished.Load() {
		t.Fatal("serve() returned before the background group drained")
	}
	if backgroundCancelled.Load() {
		t.Fatal("serve() cancelled a background task that would have finished on its own")
	}
}

// The database closes right after serve() returns, so a worker still writing
// must have stopped by then, whether a signal or a listener failure ends it.
func TestServeWaitsForWorkersToStop(t *testing.T) {
	for _, listenerFails := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		srv := httpx.NewServer(ln.Addr().String(), http.NewServeMux())
		ctx, cancel := context.WithCancel(context.Background())
		started := make(chan struct{})
		var stopped atomic.Bool
		worker := func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond) // finishing its last write
			stopped.Store(true)
		}

		served := make(chan error, 1)
		cancelBase := testBase(t, srv)
		go func() { served <- serve(ctx, srv, ln, background.New(context.Background()), cancelBase, worker) }()
		<-started
		if listenerFails {
			_ = ln.Close()
		} else {
			cancel()
		}

		waittest.Done(t, fmt.Sprintf("serve() returning (listener fails: %v)", listenerFails), served)
		if !stopped.Load() {
			t.Fatalf("serve() returned while a worker was still running (listener fails: %v)", listenerFails)
		}
		cancel()
	}
}

// testBase gives srv a fresh base context, as runServer() does, and returns its
// cancel for serve.
func testBase(t *testing.T, srv *http.Server) context.CancelCauseFunc {
	t.Helper()
	base, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(nil) })
	srv.BaseContext = func(net.Listener) context.Context { return base }
	return cancel
}
