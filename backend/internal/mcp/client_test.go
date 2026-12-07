package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"
)

func TestRemoteClientListsAndCallsTools(t *testing.T) {
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if r.Header.Get("X-Test") != "yes" {
			t.Fatalf("X-Test header = %q, want yes", r.Header.Get("X-Test"))
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		methods = append(methods, req.Method)
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{
				"tools": []map[string]any{{
					"name":        "search",
					"description": "Search the web",
					"inputSchema": map[string]any{"type": "object"},
				}},
			})
		case "tools/call":
			writeRPCResult(t, w, req.ID, map[string]any{
				"content": []map[string]any{{"type": "text", "text": "result text"}},
			})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("search", ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       server.URL,
		Headers:   map[string]string{"X-Test": "yes"},
	}, server.Client())

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "search__search" || tools[0].OriginalName != "search" {
		t.Fatalf("tools = %#v", tools)
	}
	got, err := client.CallTool(context.Background(), "search", map[string]any{"q": "lume"})
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got.Text != "result text" {
		t.Fatalf("CallTool() = %q, want result text", got.Text)
	}
	if !reflect.DeepEqual(methods, []string{"server/discover", "initialize", "tools/list", "tools/call"}) {
		t.Fatalf("methods = %#v", methods)
	}
}

// TestRemoteClientHandlesStreamableHTTPSessionAndSSE mirrors a spec-compliant
// Streamable HTTP server: it rejects requests that do not accept
// text/event-stream (406), hands out a session id on initialize that every later
// request must echo back (400 otherwise), and replies with SSE framing rather
// than a bare JSON body.
func TestRemoteClientHandlesStreamableHTTPSessionAndSSE(t *testing.T) {
	const sessionID = "sess-123"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept := r.Header.Get("Accept")
		if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
			http.Error(w, `{"error":"must accept both application/json and text/event-stream"}`, http.StatusNotAcceptable)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		if req.Method != "initialize" && r.Header.Get("Mcp-Session-Id") != sessionID {
			http.Error(w, `{"error":"No valid session ID provided"}`, http.StatusBadRequest)
			return
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", sessionID)
			writeSSEResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeSSEResult(t, w, req.ID, map[string]any{
				"tools": []map[string]any{{
					"name":        "web_search",
					"description": "Search the web",
					"inputSchema": map[string]any{"type": "object"},
				}},
			})
		case "tools/call":
			writeSSEResult(t, w, req.ID, map[string]any{
				"content": []map[string]any{{"type": "text", "text": "result text"}},
			})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("search", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "search__web_search" {
		t.Fatalf("tools = %#v", tools)
	}
	got, err := client.CallTool(context.Background(), "web_search", map[string]any{"query": "lume"})
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got.Text != "result text" {
		t.Fatalf("CallTool() = %q, want result text", got.Text)
	}
}

func TestRemoteClientRejectsOversizedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":`))
			_, _ = w.Write([]byte("2"))
			_, _ = w.Write([]byte(`,"result":{"tools":[{"name":"huge","description":"`))
			_, _ = w.Write([]byte(strings.Repeat("x", maxRPCResponseBytes)))
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("search", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())

	if _, err := client.ListTools(context.Background()); err == nil {
		t.Fatal("ListTools() error = nil, want oversized response error")
	}
}

func TestRemoteClientProbeUsesLightweightHTTPRequest(t *testing.T) {
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.Header.Get("X-Test") != "yes" {
			t.Fatalf("X-Test header = %q, want yes", r.Header.Get("X-Test"))
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("search", ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       server.URL,
		Headers:   map[string]string{"X-Test": "yes"},
	}, server.Client())

	if err := client.(*remoteClient).Probe(context.Background()); err != nil {
		t.Fatalf("Probe() error: %v", err)
	}
	if !reflect.DeepEqual(methods, []string{http.MethodHead}) {
		t.Fatalf("methods = %#v, want HEAD only", methods)
	}
}

// TestRemoteClientSendsUserAgent: every request names loom (Go's default
// names only the HTTP library), and a server's own headers may replace it.
func TestRemoteClientSendsUserAgent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    func(string) bool
	}{
		{"loom", nil, func(ua string) bool {
			return strings.HasPrefix(ua, "loom/") && strings.HasSuffix(ua, " (+https://github.com/trick77/loom)")
		}},
		{"configured header wins", map[string]string{"User-Agent": "custom/1"}, func(ua string) bool { return ua == "custom/1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var agents []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				agents = append(agents, r.Header.Get("User-Agent"))
				mu.Unlock()
				if r.Method == http.MethodHead {
					return
				}
				var req rpcRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Errorf("Decode request: %v", err)
					return
				}
				switch req.Method {
				case "server/discover":
					http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
				case "initialize":
					writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
				case "tools/list":
					writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{}})
				}
			}))
			t.Cleanup(server.Close)
			client := NewRemoteClient("s", ServerConfig{
				Transport: TransportStreamableHTTP, URL: server.URL, Headers: tc.headers,
			}, server.Client())
			if _, err := client.ListTools(context.Background()); err != nil {
				t.Fatalf("ListTools() error: %v", err)
			}
			if err := client.(*remoteClient).Probe(context.Background()); err != nil {
				t.Fatalf("Probe() error: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(agents) < 4 {
				t.Fatalf("requests = %d, want discover, initialize, list and probe", len(agents))
			}
			for i, ua := range agents {
				if !tc.want(ua) {
					t.Errorf("request %d User-Agent = %q", i, ua)
				}
			}
		})
	}
}

func TestStdioClientListsTools(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}

	client := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientListsTools"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1"},
	})
	defer client.Close()

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "local__echo" {
		t.Fatalf("tools = %#v", tools)
	}
	got, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "hello"})
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got.Text != "echo result" {
		t.Fatalf("CallTool() = %q, want echo result", got.Text)
	}
}

func writeSSEResult(t *testing.T, w http.ResponseWriter, id int64, result any) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	if err != nil {
		t.Fatalf("Marshal SSE payload: %v", err)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if _, err := w.Write([]byte("event: message\ndata: " + string(payload) + "\n\n")); err != nil {
		t.Fatalf("write SSE: %v", err)
	}
}

func writeRPCResult(t *testing.T, w http.ResponseWriter, id int64, result any) {
	t.Helper()
	if err := json.NewEncoder(w).Encode(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	}); err != nil {
		t.Fatalf("Encode response: %v", err)
	}
}

func TestRemoteClientAllowlistFiltersTools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{
				{"name": "tavily_search", "inputSchema": map[string]any{"type": "object"}},
				{"name": "tavily_extract", "inputSchema": map[string]any{"type": "object"}},
				{"name": "tavily_crawl", "inputSchema": map[string]any{"type": "object"}},
			}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("tavily", ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       server.URL,
		Tools:     []string{"tavily_search"},
	}, server.Client())

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "tavily__tavily_search" {
		t.Fatalf("tools = %#v, want only tavily__tavily_search", tools)
	}
}

func TestRemoteClientReinitializesOnExpiredSession(t *testing.T) {
	var mu sync.Mutex
	initCount := 0
	liveSession := ""
	var methods []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		methods = append(methods, req.Method)
		switch req.Method {
		case "initialize":
			initCount++
			sid := fmt.Sprintf("S%d", initCount)
			// Simulate an idle timeout: the first session is dead on arrival for
			// tools/call, later sessions are valid.
			if initCount >= 2 {
				liveSession = sid
			} else {
				liveSession = ""
			}
			w.Header().Set("Mcp-Session-Id", sid)
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/call":
			if liveSession == "" || r.Header.Get("Mcp-Session-Id") != liveSession {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","error":{"code":-32000,"message":"Bad Request: No valid session ID provided"},"id":null}`))
				return
			}
			writeRPCResult(t, w, req.ID, map[string]any{"content": []map[string]any{{"type": "text", "text": "ok"}}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("tavily", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())

	got, err := client.CallTool(context.Background(), "tavily_search", map[string]any{"query": "x"})
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got.Text != "ok" {
		t.Fatalf("CallTool() = %q, want ok", got.Text)
	}
	mu.Lock()
	defer mu.Unlock()
	if initCount != 2 {
		t.Fatalf("initialize count = %d, want 2 (re-init after expired session)", initCount)
	}
}

func TestRemoteClientDoesNotRetryNonSessionErrors(t *testing.T) {
	var mu sync.Mutex
	callCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/call":
			mu.Lock()
			callCount++
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	client := NewRemoteClient("tavily", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())
	if _, err := client.CallTool(context.Background(), "tavily_search", map[string]any{"query": "x"}); err == nil {
		t.Fatal("CallTool() error = nil, want server error")
	}
	mu.Lock()
	defer mu.Unlock()
	if callCount != 1 {
		t.Fatalf("tools/call count = %d, want 1 (non-session errors must not retry)", callCount)
	}
}

func TestRemoteClientScrubsSecretFromTransportError(t *testing.T) {
	// An unreachable host yields a *url.Error whose message embeds the full URL,
	// including the tavilyApiKey query parameter. The client must redact it.
	client := NewRemoteClient("tavily", ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       "http://127.0.0.1:1/?tavilyApiKey=supersecret",
	}, &http.Client{Timeout: 2 * time.Second})

	_, err := client.ListTools(context.Background())
	if err == nil {
		t.Fatal("ListTools() error = nil, want connection error")
	}
	if strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "tavilyApiKey") {
		t.Fatalf("error leaks secret: %v", err)
	}
}

func TestRemoteClientScrubsUserinfoFromTransportError(t *testing.T) {
	// A server URL with user:pass@host userinfo must not leak the password into
	// the error — which now surfaces in the /mcp status panel, not just logs.
	client := NewRemoteClient("secret", ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       "http://admin:hunter2@127.0.0.1:1/mcp",
	}, &http.Client{Timeout: 2 * time.Second})

	_, err := client.ListTools(context.Background())
	if err == nil {
		t.Fatal("ListTools() error = nil, want connection error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks userinfo password: %v", err)
	}
}

func TestRemoteClientProbeScrubsUserinfoFromTransportError(t *testing.T) {
	// Probe is the error source the /mcp status panel actually surfaces (the panel
	// prefers the Probe interface over ListTools), so its transport errors must
	// scrub userinfo too. The URL is deliberately scheme-less: url.Parse treats
	// "admin" as the scheme and folds "hunter2@host" into the opaque part, the exact
	// shape that defeated the naive scrubber and leaked the password into the panel.
	client := NewRemoteClient("secret", ServerConfig{
		Transport: TransportStreamableHTTP,
		URL:       "admin:hunter2@127.0.0.1:1/mcp",
	}, &http.Client{Timeout: 2 * time.Second})

	probe, ok := client.(interface {
		Probe(context.Context) error
	})
	if !ok {
		t.Fatal("remote client does not implement Probe")
	}
	err := probe.Probe(context.Background())
	if err == nil {
		t.Fatal("Probe() error = nil, want connection error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("Probe error leaks userinfo password: %v", err)
	}
}

func TestScrubURLErrorRemovesCredentials(t *testing.T) {
	cases := []struct {
		name   string
		rawURL string
	}{
		{"scheme with userinfo and query", "http://admin:hunter2@host:9/mcp?tavilyApiKey=secret"},
		{"scheme-less with userinfo", "admin:hunter2@127.0.0.1:1/mcp"},
		{"protocol-relative with userinfo", "//admin:hunter2@host/mcp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scrubbed := scrubURLError(&url.Error{Op: "Head", URL: tc.rawURL, Err: errors.New("boom")})
			msg := scrubbed.Error()
			if strings.Contains(msg, "hunter2") || strings.Contains(msg, "secret") {
				t.Fatalf("scrubbed error still leaks credentials: %s", msg)
			}
		})
	}
}

// runMCPTestHelper is the stdio MCP server the tests spawn as a child process
// (the test binary re-invoked with BACKEND_MCP_TEST_HELPER=1). Like a real
// server it refuses every method until it has seen initialize on THIS process,
// so a client that restarts the process without re-initializing is caught.
// BACKEND_MCP_HELPER_EXTRA_TOOL=1 advertises a second tool for allowlist
// tests, and a tools/call with text "hang" never answers, so a caller can
// cancel mid-call.
func runMCPTestHelper(t *testing.T) {
	t.Helper()
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	initialized := false
	toolCalls := 0
	for scanner.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			t.Fatalf("helper decode: %v", err)
		}
		if req.Method == "tools/call" {
			toolCalls++
		}
		if req.Method != "initialize" && !initialized {
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32002, "message": "server not initialized"}})
			continue
		}
		switch req.Method {
		case "initialize":
			// Servers built on the reference SDKs refuse a second handshake.
			if initialized {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32600, "message": "server already initialized"}})
				continue
			}
			initialized = true
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"protocolVersion": "2025-06-18"}})
		case "tools/list":
			tools := []map[string]any{{"name": "echo", "description": "Echo", "inputSchema": map[string]any{"type": "object"}}}
			if os.Getenv("BACKEND_MCP_HELPER_EXTRA_TOOL") == "1" {
				tools = append(tools, map[string]any{"name": "secret", "description": "Not allowed", "inputSchema": map[string]any{"type": "object"}})
			}
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": tools}})
		case "tools/call":
			if args, ok := req.Params.(map[string]any); ok {
				if inner, ok := args["arguments"].(map[string]any); ok && inner["text"] == "hang" {
					time.Sleep(10 * time.Second)
					continue
				}
				if inner, ok := args["arguments"].(map[string]any); ok && inner["text"] == "slow" {
					// Far past the deadline of the call queued behind this one.
					time.Sleep(2 * time.Second)
				}
				if inner, ok := args["arguments"].(map[string]any); ok && inner["text"] == "count" {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("calls=%d", toolCalls)}},
					}})
					continue
				}
				if inner, ok := args["arguments"].(map[string]any); ok && inner["text"] == "huge" {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
						"content": []map[string]any{{"type": "text", "text": strings.Repeat("x", 2<<20)}},
					}})
					continue
				}
			}
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{
				"content": []map[string]any{{"type": "text", "text": "echo result"}},
			}})
		}
	}
}

// A cancelled call kills the shared process; the next call starts a new one,
// which must be initialized again or every request to it fails.
func TestStdioClientReinitializesAfterCancel(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}
	client := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientReinitializesAfterCancel"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1"},
	})
	defer client.Close()

	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("first ListTools() error: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := client.CallTool(ctx, "echo", map[string]any{"text": "hang"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CallTool(hang) error = %v, want deadline exceeded", err)
	}

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() after cancel error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "local__echo" {
		t.Fatalf("tools after cancel = %#v", tools)
	}
}

// The process is shared by every user's calls. A call cancelled while it
// still waits behind another one has sent nothing: it must neither kill the
// process under the running call nor send its request once its turn is gone.
func TestStdioClientCancelWhileQueuedSparesRunningCall(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}
	client := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientCancelWhileQueuedSparesRunningCall"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1"},
	})
	defer client.Close()
	if _, err := client.ListTools(context.Background()); err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}

	running := make(chan error, 1)
	go func() {
		_, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "slow"})
		running <- err
	}()
	// A call holds callMu from before its request goes out until its reply is in.
	callMu := &client.(*stdioClient).callMu
	waittest.For(t, "the slow call holding the process", func() bool {
		if callMu.TryLock() {
			callMu.Unlock()
			return false
		}
		return true
	})

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := client.CallTool(ctx, "echo", map[string]any{"text": "queued"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued CallTool() error = %v, want deadline exceeded", err)
	}
	if err := <-running; err != nil {
		t.Fatalf("running CallTool() error = %v, want it to finish: a cancelled queued call killed the process", err)
	}

	got, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "count"})
	if err != nil {
		t.Fatalf("count CallTool() error: %v", err)
	}
	if got.Text != "calls=2" {
		t.Fatalf("server saw %q, want calls=2 (slow, count): the cancelled call reached the server", got.Text)
	}
}

// A reply line past the cap stops the scanner for good: the client must drop
// the process so the next call starts a fresh one, not fail until restart.
func TestStdioClientRecoversFromOversizedReply(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}
	client := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientRecoversFromOversizedReply"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1"},
	})
	defer client.Close()
	if _, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "huge"}); err == nil || !strings.Contains(err.Error(), "larger than 1 MiB") {
		t.Fatalf("CallTool(huge) error = %v, want the 1 MiB cap named", err)
	}
	got, err := client.CallTool(context.Background(), "echo", map[string]any{"text": "hi"})
	if err != nil || got.Text != "echo result" {
		t.Fatalf("CallTool() after oversized reply = %q, %v", got.Text, err)
	}
}

// A server that makes artifacts may answer with a large line; afterwards the
// grown buffer is let go and the same process keeps answering.
func TestStdioArtifactServerTakesLargeReply(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}
	c := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioArtifactServerTakesLargeReply"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1"},
		Artifacts: true,
	})
	defer c.Close()
	got, err := c.CallTool(context.Background(), "echo", map[string]any{"text": "huge"})
	if err != nil || len(got.Text) == 0 {
		t.Fatalf("CallTool(huge) = %d bytes, %v", len(got.Text), err)
	}
	client := c.(*stdioClient)
	client.mu.Lock()
	cmd, buffered := client.cmd, client.scanner.Bytes()
	client.mu.Unlock()
	if len(buffered) != 0 {
		t.Errorf("scanner still holds %d bytes after the large reply", len(buffered))
	}
	if got, err := c.CallTool(context.Background(), "echo", map[string]any{"text": "hi"}); err != nil || got.Text != "echo result" {
		t.Fatalf("CallTool() after large reply = %q, %v", got.Text, err)
	}
	client.mu.Lock()
	same := client.cmd == cmd
	client.mu.Unlock()
	if !same {
		t.Error("the process was restarted after a reply within the cap")
	}
}

// The per-server allowlist applied to HTTP servers only; a stdio server
// exposed every tool it advertised.
func TestStdioClientAllowlistFiltersTools(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}
	client := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientAllowlistFiltersTools"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1", "BACKEND_MCP_HELPER_EXTRA_TOOL": "1"},
		Tools:     []string{"echo"},
	})
	defer client.Close()

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "local__echo" {
		t.Fatalf("tools = %#v, want only local__echo", tools)
	}
}

func TestStdioClientCommandFailure(t *testing.T) {
	client := NewStdioClient("bad", ServerConfig{Transport: TransportStdio, Command: "definitely-missing-lume-mcp-helper"})
	defer client.Close()

	if _, err := client.ListTools(context.Background()); err == nil {
		t.Fatal("ListTools() error = nil, want command failure")
	}
}

func TestStdioClientCallHonorsContextAndCloseDoesNotDeadlock(t *testing.T) {
	if os.Getenv("BACKEND_MCP_HANG_HELPER") == "1" {
		// Past the wait for Close below, which must not just outlast the process.
		time.Sleep(2 * waittest.HangGuard)
		return
	}
	client := NewStdioClient("hang", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientCallHonorsContextAndCloseDoesNotDeadlock"},
		Env:       map[string]string{"BACKEND_MCP_HANG_HELPER": "1"},
	})
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := client.ListTools(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ListTools() error = %v, want context deadline exceeded", err)
	}

	done := make(chan struct{})
	go func() {
		_ = client.Close()
		close(done)
	}()
	waittest.Done(t, "Close() returning", done)
}

var _ = exec.Command

// The failure reason is shown to the user in the /mcp panel; a remote body can
// echo request headers or tokens, so it never travels in the error text.
func TestMCPStatusErrorDoesNotEchoRemoteBody(t *testing.T) {
	err := &mcpStatusError{method: "tools/list", status: 502, body: "<html>secret token abc123</html>"}
	msg := err.Error()
	if strings.Contains(msg, "secret") || strings.Contains(msg, "abc123") {
		t.Fatalf("Error() = %q echoes the remote body", msg)
	}
	if !strings.Contains(msg, "502") || !strings.Contains(msg, "tools/list") {
		t.Fatalf("Error() = %q, want the method and status", msg)
	}
}

// Two turns reaching a stdio server at once right after boot must share one
// handshake: the initialized flag was checked outside the lock, so both sent
// "initialize" and the second one failed on a healthy process.
func TestStdioClientInitializesOnceUnderConcurrentFirstCalls(t *testing.T) {
	if os.Getenv("BACKEND_MCP_TEST_HELPER") == "1" {
		runMCPTestHelper(t)
		return
	}
	client := NewStdioClient("local", ServerConfig{
		Transport: TransportStdio,
		Command:   os.Args[0],
		Args:      []string{"-test.run=TestStdioClientInitializesOnceUnderConcurrentFirstCalls"},
		Env:       map[string]string{"BACKEND_MCP_TEST_HELPER": "1"},
	})
	defer client.Close()

	const callers = 4
	errs := make(chan error, callers)
	for range callers {
		go func() {
			_, err := client.ListTools(context.Background())
			errs <- err
		}()
	}
	for range callers {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent first ListTools() error: %v", err)
		}
	}
}
