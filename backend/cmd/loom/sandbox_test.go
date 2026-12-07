package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/trick77/loom/internal/config"
	"github.com/trick77/ship/kit/waittest"
)

func TestSandboxForConfigUnsetIsNil(t *testing.T) {
	runner, watch := sandboxForConfig(config.Config{})
	if runner != nil {
		t.Fatalf("runner = %#v, want a nil interface", runner)
	}
	done := make(chan struct{})
	go func() { watch(context.Background()); close(done) }()
	waittest.Done(t, "watch returning without a sandbox", done)
}

func TestSandboxForConfigWatchesTheSidecar(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	runner, watch := sandboxForConfig(config.Config{SandboxURL: srv.URL, SandboxToken: "0123456789abcdef", SandboxTimeout: time.Minute})
	if runner == nil || runner.Available() || runner.Timeout() != time.Minute {
		t.Fatal("want an unprobed client")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { watch(ctx); close(done) }()
	waittest.For(t, "the healthy sidecar becoming available", runner.Available)
	cancel()
	waittest.Done(t, "watch returning after cancel", done)
	if !runner.Available() {
		t.Fatal("stopping the watch withdrew the sidecar")
	}
}
