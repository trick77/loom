package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// toggleServer is a modern server whose availability and tool name a test
// flips between refreshes.
func toggleServer(t *testing.T, up *atomic.Bool, toolName *atomic.Value) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		var req modernRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"resultType": "complete", "supportedVersions": []string{modernProtocolVersion}, "instructions": "hint for " + toolName.Load().(string)}
		case "tools/list":
			result = map[string]any{"resultType": "complete", "ttlMs": 120000, "tools": []map[string]any{{"name": toolName.Load().(string), "inputSchema": map[string]any{"type": "object"}}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	return server
}

// A server that is down is named with its cause, at the start and at each
// refresh; loom runs on without its tools.
func TestDownServerIsLogged(t *testing.T) {
	var up atomic.Bool
	var name atomic.Value
	name.Store("search")
	server := toggleServer(t, &up, &name)
	cfg := Config{Servers: map[string]ServerConfig{"peeq": {Transport: TransportStreamableHTTP, URL: server.URL}}}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	wantLine := func(msg string) {
		t.Helper()
		got := logs.String()
		logs.Reset()
		if !strings.Contains(got, `level=WARN msg="`+msg+`" server=peeq err=`) || !strings.Contains(got, "502") {
			t.Errorf("log = %q, want %q for peeq with the 502", got, msg)
		}
	}

	service, err := NewServiceFromConfigs(t.Context(), Config{}, cfg, server.Client(), logger)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}
	wantLine("MCP server discovery failed")
	if next := service.Refresh(t.Context(), logger); next != downServerRetryInterval || len(service.Tools()) != 0 {
		t.Fatalf("Refresh() next = %v with tools %v", next, service.Tools())
	}
	wantLine("MCP server refresh failed")
}

func TestRefreshRegistersLateServerAndPicksUpChanges(t *testing.T) {
	var up atomic.Bool
	var name atomic.Value
	name.Store("search")
	server := toggleServer(t, &up, &name)
	bestEffort := Config{Servers: map[string]ServerConfig{"peeq": {Transport: TransportStreamableHTTP, URL: server.URL, TrustInstructions: true}}}

	service, err := NewServiceFromConfigs(context.Background(), Config{}, bestEffort, server.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}
	if len(service.Tools()) != 0 {
		t.Fatalf("tools while down = %d, want 0", len(service.Tools()))
	}
	if got := service.nextRefreshDelay(); got != downServerRetryInterval {
		t.Fatalf("first delay with a missing server = %v, want %v", got, downServerRetryInterval)
	}

	up.Store(true)
	if next := service.Refresh(context.Background(), nil); next != 2*time.Minute {
		t.Fatalf("Refresh() next = %v, want the server's 2m ttl", next)
	}
	if !service.HasTool("peeq__search") || service.ServerInstructions("peeq") != "hint for search" {
		t.Fatalf("after recovery: tools=%v instructions=%q", service.Tools(), service.ServerInstructions("peeq"))
	}

	name.Store("find")
	service.Refresh(context.Background(), nil)
	if service.HasTool("peeq__search") || !service.HasTool("peeq__find") {
		t.Fatalf("after rename: tools=%v", service.Tools())
	}

	up.Store(false)
	if next := service.Refresh(context.Background(), nil); next != downServerRetryInterval {
		t.Fatalf("Refresh() while down next = %v", next)
	}
	if !service.HasTool("peeq__find") {
		t.Fatal("a failed refresh dropped the server's last tools")
	}
}

func TestToolAllowedHonoursUsersAllowlist(t *testing.T) {
	service := &Service{cfg: Config{Servers: map[string]ServerConfig{
		"peeq": {RestrictUsers: true, Users: []string{"usr_jan", "usr_anna"}},
		"none": {RestrictUsers: true},
		"open": {},
	}}}
	jan := Principal{ID: "usr_jan"}
	eve := Principal{ID: "usr_eve"}
	cases := []struct {
		user Principal
		tool string
		want bool
	}{
		{jan, "peeq__search", true},
		{eve, "peeq__search", false},
		{Principal{ID: "USR_JAN"}, "peeq__search", false},
		{Principal{}, "peeq__search", false},
		{jan, "none__x", false},
		{eve, "open__x", true},
	}
	for _, c := range cases {
		if got := service.ToolAllowed(c.user, c.tool); got != c.want {
			t.Errorf("ToolAllowed(%+v, %q) = %v, want %v", c.user, c.tool, got, c.want)
		}
	}
}

// A server's instructions reach the prompt only when its config trusts them.
func TestServerInstructionsNeedTrust(t *testing.T) {
	var up atomic.Bool
	var name atomic.Value
	up.Store(true)
	name.Store("search")
	server := toggleServer(t, &up, &name)
	for _, trusted := range []bool{true, false} {
		cfg := Config{Servers: map[string]ServerConfig{"peeq": {Transport: TransportStreamableHTTP, URL: server.URL, TrustInstructions: trusted}}}
		service, err := NewServiceFromConfigs(context.Background(), Config{}, cfg, server.Client(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := service.ServerInstructions("peeq") != ""; got != trusted {
			t.Fatalf("trusted=%v: instructions present = %v", trusted, got)
		}
	}
}

// A modern server that fails the first probe (a cold start) is probed again,
// not locked into a legacy handshake it rejects.
func TestTransientProbeFailureDoesNotLockLegacy(t *testing.T) {
	var up atomic.Bool
	var name atomic.Value
	name.Store("search")
	server := toggleServer(t, &up, &name)
	client := NewRemoteClient("peeq", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())
	if _, err := client.ListTools(context.Background()); err == nil {
		t.Fatal("ListTools() while down = nil error")
	}
	up.Store(true)
	tools, err := client.ListTools(context.Background())
	if err != nil || len(tools) != 1 {
		t.Fatalf("ListTools() after recovery = %v, %v", tools, err)
	}
}
