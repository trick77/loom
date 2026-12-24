package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/trick77/ship/kit/httpx"
)

// restoreLogging undoes what dispatch's "serve" installs process-wide.
func restoreLogging(t *testing.T) {
	t.Helper()
	logger, writer, flags := slog.Default(), log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(logger)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
}

// A served sidecar logs ECS lines under its own name, the failed start too.
func TestDispatchServeLogsECS(t *testing.T) {
	restoreLogging(t)
	for name, c := range map[string]struct {
		err      error
		messages []string
		errText  string
	}{
		"clean":  {nil, []string{"started", "stopped"}, ""},
		"failed": {errors.New("boom"), []string{"started", "fatal"}, "boom"},
	} {
		var stderr strings.Builder
		dispatch("loom-thing", "THING_ADDR", ":1", []string{"serve"}, func(string) string { return "" }, &stderr, func() error {
			slog.Info("started")
			return c.err
		})
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
		if len(lines) != len(c.messages) {
			t.Fatalf("%s: lines = %q, want %v", name, lines, c.messages)
		}
		var last map[string]any
		for i, line := range lines {
			last = nil
			if err := json.Unmarshal([]byte(line), &last); err != nil {
				t.Fatalf("%s: %q is no JSON: %v", name, line, err)
			}
			if last["message"] != c.messages[i] || last["service.name"] != "loom-thing" {
				t.Errorf("%s: line %q, want %s of loom-thing", name, line, c.messages[i])
			}
		}
		if got, _ := last["error.message"].(string); got != c.errText {
			t.Errorf("%s: error.message = %q, want %q", name, got, c.errText)
		}
	}
}

// A bound port logs started, a taken one returns its error and logs none.
func TestServeLogsStartedOnceBound(t *testing.T) {
	restoreLogging(t)
	var logs strings.Builder
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	taken := httptest.NewServer(nil)
	defer taken.Close()
	// Ended already: a server that binds shuts down at once.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := Serve(ctx, httpx.NewServer(taken.Listener.Addr().String(), nil), time.Minute, "accounts", 2)
	if !errors.Is(err, syscall.EADDRINUSE) || logs.Len() != 0 {
		t.Errorf("taken port: err %v, log %q", err, logs.String())
	}
	err = Serve(ctx, httpx.NewServer("127.0.0.1:0", nil), time.Minute, "accounts", 2)
	if err != nil || !strings.Contains(logs.String(), "msg=started addr=127.0.0.1:0 accounts=2") {
		t.Errorf("free port: err %v, log %q", err, logs.String())
	}
}

func TestDispatch(t *testing.T) {
	restoreLogging(t)
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer health.Close()
	addr := strings.TrimPrefix(health.URL, "http://")
	getenv := func(k string) string {
		if k == "THING_ADDR" {
			return " " + addr + " "
		}
		return ""
	}
	served := 0
	serve := func() error { served++; return nil }
	failing := func() error { return errors.New("boom") }

	for name, c := range map[string]struct {
		args   []string
		serve  func() error
		code   int
		stderr string // for a person; serve logs instead
	}{
		"no command":   {nil, serve, 2, "usage: loom-thing serve|healthcheck\n"},
		"unknown":      {[]string{"run"}, serve, 1, "loom-thing: unknown command \"run\"\n"},
		"serve":        {[]string{"serve"}, serve, 0, ""},
		"serve failed": {[]string{"serve"}, failing, 1, ""},
		"healthcheck":  {[]string{"healthcheck"}, serve, 0, ""},
	} {
		var stderr strings.Builder
		if code := dispatch("loom-thing", "THING_ADDR", ":1", c.args, getenv, &stderr, c.serve); code != c.code || (stderr.String() != c.stderr && !strings.HasPrefix(name, "serve")) {
			t.Errorf("%s: %d %q, want %d %q", name, code, stderr.String(), c.code, c.stderr)
		}
	}
	if served != 1 {
		t.Errorf("served %d times", served)
	}
	// Unset falls back to the default address: nothing listens there.
	var stderr strings.Builder
	if code := dispatch("loom-thing", "OTHER_ADDR", "127.0.0.1:1", []string{"healthcheck"}, getenv, &stderr, serve); code != 1 {
		t.Errorf("healthcheck on the default: %d", code)
	}
}

// A root-owned host dir (Docker creates a missing bind mount so) fails the
// start with the fix in the message; a writable one leaves nothing behind.
func TestWritable(t *testing.T) {
	dir := t.TempDir()
	if err := Writable(dir); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("the check left %v", left)
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	if err := Writable(ro); err == nil || !strings.Contains(err.Error(), "chown 65532:65532") {
		t.Errorf("read-only dir: %v", err)
	}
}
