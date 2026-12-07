package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/ship/kit/waittest"
)

func TestServiceMapsToolsAndRoutesCalls(t *testing.T) {
	service, err := NewRequiredServiceFromClients(context.Background(), map[string]Client{
		"search": &fakeClient{
			tools: []Tool{{
				Name:         "search__web",
				OriginalName: "web",
				Description:  "Search",
				InputSchema:  map[string]any{"type": "object"},
				ServerName:   "search",
			}},
			result: "ok",
		},
	})
	if err != nil {
		t.Fatalf("NewRequiredServiceFromClients() error: %v", err)
	}

	tools := service.Tools()
	if len(tools) != 1 || tools[0].Function.Name != "search__web" {
		t.Fatalf("tools = %#v", tools)
	}
	got, err := service.CallTool(context.Background(), "search__web", map[string]any{"q": "lume"})
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got != "ok" {
		t.Fatalf("CallTool() = %q, want ok", got)
	}
}

func TestToolsForGatesByServerCategories(t *testing.T) {
	svc := &Service{
		tools: []llm.Tool{
			{Function: llm.ToolFunction{Name: "tavily__search"}}, // category-neutral
			{Function: llm.ToolFunction{Name: "context7__docs"}}, // coding-only
			{Function: llm.ToolFunction{Name: "bareword"}},       // no server prefix
		},
		cfg: Config{Servers: map[string]ServerConfig{
			"tavily":   {}, // no Categories -> always exposed
			"context7": {Categories: []string{"coding"}},
		}},
	}

	names := func(tools []llm.Tool) []string {
		out := make([]string, len(tools))
		for i, tool := range tools {
			out[i] = tool.Function.Name
		}
		return out
	}

	// Coding active: both the neutral server, the coding server, and the
	// server-less tool are exposed.
	got := names(svc.ToolsFor(map[string]bool{"coding": true}))
	want := []string{"tavily__search", "context7__docs", "bareword"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ToolsFor(coding) = %v, want %v", got, want)
	}

	// General active: the coding-tagged server is withheld; neutral + server-less remain.
	got = names(svc.ToolsFor(map[string]bool{"general": true}))
	want = []string{"tavily__search", "bareword"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ToolsFor(general) = %v, want %v", got, want)
	}

	// Empty active set: only category-neutral (and server-less) tools.
	got = names(svc.ToolsFor(map[string]bool{}))
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ToolsFor(empty) = %v, want %v", got, want)
	}
}

func TestServiceRejectsDuplicateToolNames(t *testing.T) {
	_, err := NewRequiredServiceFromClients(context.Background(), map[string]Client{
		"a": &fakeClient{tools: []Tool{{Name: "dup__tool", OriginalName: "tool", ServerName: "dup"}}},
		"b": &fakeClient{tools: []Tool{{Name: "dup__tool", OriginalName: "tool", ServerName: "dup"}}},
	})
	if err == nil {
		t.Fatal("NewRequiredServiceFromClients() error = nil, want duplicate error")
	}
}

func TestServiceFromConfigFailsWhenConfiguredServerIsUnavailable(t *testing.T) {
	cfg := Config{Servers: map[string]ServerConfig{
		"fetch": {Transport: TransportStreamableHTTP, URL: "http://127.0.0.1:1/mcp"},
	}}

	_, err := NewRequiredServiceFromConfig(context.Background(), cfg, http.DefaultClient)
	if err == nil {
		t.Fatal("NewRequiredServiceFromConfig() error = nil, want unavailable server error")
	}
	if !strings.Contains(err.Error(), "list MCP tools for fetch") {
		t.Fatalf("NewRequiredServiceFromConfig() error = %q, want fetch discovery context", err)
	}
}

func TestServiceFromConfigClosesUnavailableClient(t *testing.T) {
	client := &fakeClient{err: errors.New("down")}
	_, err := NewRequiredServiceFromClients(context.Background(), map[string]Client{
		"fetch": client,
	})
	if err == nil {
		t.Fatal("NewRequiredServiceFromClients() error = nil, want discovery error")
	}
	if !client.closed {
		t.Fatal("unavailable client was not closed")
	}
}

func TestRequiredServiceDoesNotRetryRejectedCredentials(t *testing.T) {
	for name, tc := range map[string]struct {
		discover, legacy int
		deadline         bool
	}{
		"401":                  {http.StatusUnauthorized, http.StatusUnauthorized, true},
		"403":                  {http.StatusForbidden, http.StatusForbidden, true},
		"404 then legacy 401":  {http.StatusNotFound, http.StatusUnauthorized, true},
		"401 without deadline": {http.StatusUnauthorized, http.StatusUnauthorized, false},
	} {
		client := &fakeClient{
			// Wrapped the way the client reports a failed modern + legacy handshake.
			err:                   fmt.Errorf("%w (legacy handshake: %w)", &mcpStatusError{method: "server/discover", status: tc.discover}, &mcpStatusError{method: "initialize", status: tc.legacy}),
			failuresBeforeSuccess: -1,
		}
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		if tc.deadline {
			ctx, cancel = context.WithTimeout(ctx, waittest.HangGuard)
		}
		_, err := NewRequiredServiceFromClients(ctx, map[string]Client{"obscura": client})
		waitedOut := ctx.Err()
		cancel()
		if waitedOut != nil {
			t.Fatalf("%s: returned only once the deadline had passed", name)
		}
		if err == nil || !strings.Contains(err.Error(), "refused loom's credentials") {
			t.Fatalf("%s: err = %v, want a credentials error", name, err)
		}
		if client.listToolsCalls != 1 {
			t.Fatalf("%s: %d ListTools calls, want one, no retry until the deadline", name, client.listToolsCalls)
		}
	}
}

func TestRequiredServiceRetriesDiscoveryUntilStartupContextDeadline(t *testing.T) {
	client := &fakeClient{
		tools: []Tool{{
			Name:         "obscura__browser_navigate",
			OriginalName: "browser_navigate",
			Description:  "Navigate",
			InputSchema:  map[string]any{"type": "object"},
			ServerName:   "obscura",
		}},
		err:                   errors.New("connection refused"),
		failuresBeforeSuccess: 2,
	}
	// Any deadline turns the retries on; this one is far past the two it takes.
	service, err := NewRequiredServiceFromClients(waittest.Context(t), map[string]Client{
		"obscura": client,
	})
	if err != nil {
		t.Fatalf("NewRequiredServiceFromClients() error: %v", err)
	}
	if client.listToolsCalls != 3 {
		t.Fatalf("ListTools calls = %d, want 3", client.listToolsCalls)
	}
	if client.closed {
		t.Fatal("client was closed after transient discovery failures")
	}
	if !service.HasTool("obscura__browser_navigate") {
		t.Fatal("service missing discovered Obscura tool after retry")
	}
}

// newStatusTestService returns a service with one reachable server ("alpha")
// and one that refuses connections ("zeta").
func newStatusTestService(t *testing.T) *Service {
	t.Helper()
	service, _ := newCountingStatusTestService(t)
	return service
}

// newCountingStatusTestService is newStatusTestService plus a count of the
// requests alpha received.
func newCountingStatusTestService(t *testing.T) (*Service, *atomic.Int32) {
	t.Helper()
	requests := new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)

	cfg := Config{Servers: map[string]ServerConfig{
		"alpha": {Transport: TransportStreamableHTTP, URL: server.URL},
		"zeta":  {Transport: TransportStreamableHTTP, URL: "http://127.0.0.1:1"},
	}}
	service, err := NewServiceFromConfigs(context.Background(), Config{}, cfg, server.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}
	return service, requests
}

func TestServiceServerStatusReportsReachableAndUnreachable(t *testing.T) {
	service := newStatusTestService(t)

	statuses := service.ServerStatus(context.Background())
	if len(statuses) != 2 {
		t.Fatalf("ServerStatus() len = %d, want 2: %#v", len(statuses), statuses)
	}
	if statuses[0].Name != "alpha" || statuses[1].Name != "zeta" {
		t.Fatalf("ServerStatus() not sorted by name: %#v", statuses)
	}
	active := map[string]bool{}
	for _, st := range statuses {
		active[st.Name] = st.Active
	}
	if !active["alpha"] {
		t.Errorf("alpha Active = false, want true")
	}
	if active["zeta"] {
		t.Errorf("zeta Active = true, want false")
	}
}

// multiToolMockServer answers the MCP JSON-RPC handshake and advertises
// several tools, of which an allowlist (ServerConfig.Tools) may keep one.
func multiToolMockServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{
				{"name": "tavily_search", "description": "Web search", "inputSchema": map[string]any{"type": "object"}},
				{"name": "tavily_extract", "description": "Extract", "inputSchema": map[string]any{"type": "object"}},
				{"name": "tavily_crawl", "description": "Crawl", "inputSchema": map[string]any{"type": "object"}},
			}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
}

func TestBestEffortServiceIncludesAllowlistedAndExternalTools(t *testing.T) {
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{{
				"name":        "fetch",
				"description": "Fetch URL",
				"inputSchema": map[string]any{"type": "object"},
			}}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(external.Close)

	tavily := multiToolMockServer(t)
	t.Cleanup(tavily.Close)

	cfg := Config{Servers: map[string]ServerConfig{
		"fetch":  {Transport: TransportStreamableHTTP, URL: external.URL},
		"tavily": {Transport: TransportStreamableHTTP, URL: tavily.URL, Tools: []string{"tavily_search"}},
	}}
	service, err := NewServiceFromConfigs(context.Background(), Config{}, cfg, external.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}

	names := []string{}
	for _, tool := range service.Tools() {
		names = append(names, tool.Function.Name)
	}
	// The Tools allowlist keeps only tavily_search despite the mock advertising
	// extract/crawl too.
	if !reflect.DeepEqual(names, []string{"fetch__fetch", "tavily__tavily_search"}) {
		t.Fatalf("tool names = %#v", names)
	}
}

// toolServer is a mock MCP server advertising a single named tool.
func toolServer(t *testing.T, toolName string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{{
				"name": toolName, "description": "x", "inputSchema": map[string]any{"type": "object"},
			}}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
}

func TestNewServiceFromConfigsDropsFailedBestEffortServer(t *testing.T) {
	builtin := toolServer(t, "search")
	t.Cleanup(builtin.Close)
	// A best-effort server pointing at a closed listener fails discovery.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	required := Config{Servers: map[string]ServerConfig{"tavily": {Transport: TransportStreamableHTTP, URL: builtin.URL}}}
	best := Config{Servers: map[string]ServerConfig{"ipverse": {Transport: TransportStreamableHTTP, URL: deadURL}}}

	service, err := NewServiceFromConfigs(context.Background(), required, best, builtin.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error = %v, want best-effort failure swallowed", err)
	}
	names := []string{}
	for _, tool := range service.Tools() {
		names = append(names, tool.Function.Name)
	}
	if !reflect.DeepEqual(names, []string{"tavily__search"}) {
		t.Fatalf("tool names = %#v, want only the required server's tool", names)
	}
	// ServerStatus still tracks the dropped best-effort server (so it recovers on
	// a later probe) even though its tools are absent.
	statuses := service.ServerStatus(context.Background())
	if len(statuses) != 2 {
		t.Fatalf("ServerStatus() = %#v, want both servers tracked", statuses)
	}
	// Sorted by name: ipverse (file, down) then tavily (built-in, up).
	byName := map[string]ServerStatus{statuses[0].Name: statuses[0], statuses[1].Name: statuses[1]}
	ipverse := byName["ipverse"]
	if ipverse.Origin != OriginFile || ipverse.Active || ipverse.ToolCount != 0 || ipverse.Error == "" {
		t.Fatalf("ipverse status = %+v, want file/down/0 tools/with error", ipverse)
	}
	tavily := byName["tavily"]
	if tavily.Origin != OriginBuiltIn || !tavily.Active || tavily.ToolCount != 1 || tavily.Error != "" {
		t.Fatalf("tavily status = %+v, want built-in/up/1 tool/no error", tavily)
	}
	if tavily.Transport != TransportStreamableHTTP || tavily.Endpoint == "" || strings.Contains(tavily.Endpoint, "/") {
		t.Fatalf("tavily endpoint = %q, want a bare credential-free host", tavily.Endpoint)
	}
}

// CoversGated: a category covers the gated servers only when every one the
// account may use lists it; a server the account may not use does not count.
func TestCoversGated(t *testing.T) {
	s := &Service{cfg: Config{Servers: map[string]ServerConfig{
		"context7": {Categories: []string{"coding", "how_to"}},
		"tunewire": {Categories: []string{"music"}, RestrictUsers: true, Users: []string{"owner"}},
		"tavily":   {},
	}}}
	if s.CoversGated(Principal{ID: "owner"}, "coding") {
		t.Error("coding covers the owner's music server")
	}
	if !s.CoversGated(Principal{ID: "someone"}, "coding") {
		t.Error("a server someone may not use counted against coding")
	}
	var nilService *Service
	if !nilService.CoversGated(Principal{}, "x") {
		t.Error("nil service")
	}
}

// A best-effort built-in (a sidecar loom boots without) is labelled built-in,
// not file-defined.
func TestNewServiceFromConfigsLabelsBestEffortBuiltIns(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	best := Config{Servers: map[string]ServerConfig{
		"tunewire": {Transport: TransportStreamableHTTP, URL: deadURL, BuiltIn: true},
		"ipverse":  {Transport: TransportStreamableHTTP, URL: deadURL},
	}}
	service, err := NewServiceFromConfigs(context.Background(), Config{}, best, http.DefaultClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range service.ServerStatus(context.Background()) {
		want := map[string]string{"tunewire": OriginBuiltIn, "ipverse": OriginFile}[st.Name]
		if st.Origin != want {
			t.Errorf("%s origin = %q, want %q", st.Name, st.Origin, want)
		}
	}
}

func TestNewServiceFromConfigsRequiredFailureIsFatal(t *testing.T) {
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	required := Config{Servers: map[string]ServerConfig{"fetch": {Transport: TransportStreamableHTTP, URL: deadURL}}}
	if _, err := NewServiceFromConfigs(context.Background(), required, Config{}, http.DefaultClient, nil); err == nil {
		t.Fatal("NewServiceFromConfigs() error = nil, want fatal required-server failure")
	}
}

// A best-effort server that answered is told apart from one that did not,
// whatever tools it lists.
func TestServiceAnswered(t *testing.T) {
	up := multiToolMockServer(t)
	t.Cleanup(up.Close)
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	service, err := NewServiceFromConfigs(context.Background(), Config{}, Config{Servers: map[string]ServerConfig{
		"up":   {Transport: TransportStreamableHTTP, URL: up.URL, Tools: []string{"none"}},
		"dead": {Transport: TransportStreamableHTTP, URL: dead.URL},
	}}, up.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !service.Answered("up") || service.Answered("dead") || service.Answered("unknown") {
		t.Fatal("Answered mixes up servers")
	}
	var none *Service
	if none.Answered("up") {
		t.Fatal("nil service answered")
	}
}

func TestServiceServerStatusProbesSearchSidecar(t *testing.T) {
	mock := multiToolMockServer(t)
	t.Cleanup(mock.Close)

	cfg := Config{Servers: map[string]ServerConfig{
		SearchServer: SearchServerConfig(mock.URL, "test-token"),
	}}
	service, err := NewServiceFromConfigs(context.Background(), Config{}, cfg, mock.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}

	statuses := service.ServerStatus(context.Background())
	if len(statuses) != 1 || statuses[0].Name != SearchServer || !statuses[0].Active || statuses[0].Origin != OriginBuiltIn {
		t.Fatalf("ServerStatus() = %#v, want active built-in search", statuses)
	}
}

func TestServiceServerStatusNilAndEmpty(t *testing.T) {
	var nilService *Service
	if got := nilService.ServerStatus(context.Background()); got != nil {
		t.Errorf("nil service ServerStatus() = %#v, want nil", got)
	}
	empty, err := NewServiceFromConfigs(context.Background(), Config{}, Config{Servers: map[string]ServerConfig{}}, nil, nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}
	if got := empty.ServerStatus(context.Background()); got != nil {
		t.Errorf("empty service ServerStatus() = %#v, want nil", got)
	}
}

type fakeClient struct {
	tools                 []Tool
	result                string
	err                   error
	failuresBeforeSuccess int
	listToolsCalls        int
	closed                bool
}

func (f *fakeClient) ListTools(context.Context) ([]Tool, error) {
	f.listToolsCalls++
	if f.err != nil && f.failuresBeforeSuccess != 0 {
		f.failuresBeforeSuccess--
		return nil, f.err
	}
	if f.err != nil && f.failuresBeforeSuccess == 0 && len(f.tools) == 0 {
		return nil, f.err
	}
	return f.tools, nil
}

func (f *fakeClient) CallTool(context.Context, string, map[string]any) (CallResult, error) {
	return CallResult{Text: f.result}, nil
}

func (f *fakeClient) Close() error {
	f.closed = true
	return nil
}

var _ = llm.Tool{}

func TestEndpointForServerNeverLeaksCredentials(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"scheme with userinfo", "http://admin:hunter2@127.0.0.1:8080/mcp", "127.0.0.1:8080"},
		{"scheme-less with userinfo", "admin:hunter2@127.0.0.1:8080/mcp", "127.0.0.1:8080"},
		{"protocol-relative with userinfo", "//admin:hunter2@127.0.0.1:8080/mcp", "127.0.0.1:8080"},
		{"scheme-less host only", "127.0.0.1:8080/mcp", "127.0.0.1:8080"},
		{"query string dropped", "https://host:9/mcp?tavilyApiKey=secret", "host:9"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := endpointForServer(ServerConfig{Transport: TransportStreamableHTTP, URL: tc.url})
			if strings.Contains(got, "hunter2") || strings.Contains(got, "secret") || strings.Contains(got, "@") {
				t.Fatalf("endpoint %q leaks credentials", got)
			}
			if got != tc.want {
				t.Fatalf("endpointForServer(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

// Every status call built a fresh client per server and, for stdio servers,
// spawned a process; the /mcp and /tools slash commands are available to every
// signed-in user, so the result is cached briefly.
func TestServiceServerStatusIsCachedWithinTTL(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("Decode request: %v", err)
		}
		switch req.Method {
		case "initialize":
			writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
		case "tools/list":
			writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{}})
		case "server/discover":
			// A legacy server: no handshake yet, so no valid session.
			http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
		default:
			t.Fatalf("unexpected method %q", req.Method)
		}
	}))
	t.Cleanup(server.Close)
	cfg := Config{Servers: map[string]ServerConfig{"alpha": {Transport: TransportStreamableHTTP, URL: server.URL}}}
	service, err := NewServiceFromConfigs(context.Background(), Config{}, cfg, server.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error: %v", err)
	}
	baseline := requests.Load()

	first := service.ServerStatus(context.Background())
	afterFirst := requests.Load()
	if afterFirst == baseline {
		t.Fatal("first ServerStatus() did not probe the server")
	}
	second := service.ServerStatus(context.Background())
	if got := requests.Load(); got != afterFirst {
		t.Fatalf("second ServerStatus() within the TTL probed again (%d -> %d)", afterFirst, got)
	}
	if len(first) != 1 || len(second) != 1 || !first[0].Active || !second[0].Active {
		t.Fatalf("statuses = %#v / %#v, want alpha active from both calls", first, second)
	}
}

// A file-declared server that reuses a built-in server's name exposes tools
// under the same prefixed names; the built-in keeps them and the duplicates
// are skipped with a warning, not fatal: a typo in the operator's JSON file
// must not take the built-ins down with it.
func TestServiceFromConfigsSkipsDuplicateToolNamesFromBestEffortServers(t *testing.T) {
	newServer := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			var req rpcRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("Decode request: %v", err)
			}
			switch req.Method {
			case "initialize":
				writeRPCResult(t, w, req.ID, map[string]any{"protocolVersion": "2025-06-18"})
			case "tools/list":
				writeRPCResult(t, w, req.ID, map[string]any{"tools": []map[string]any{{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}})
			case "server/discover":
				http.Error(w, "Bad Request: No valid session ID provided", http.StatusBadRequest)
			}
		}))
	}
	builtIn, fromFile := newServer(), newServer()
	t.Cleanup(builtIn.Close)
	t.Cleanup(fromFile.Close)
	required := Config{Servers: map[string]ServerConfig{"alpha": {Transport: TransportStreamableHTTP, URL: builtIn.URL}}}
	bestEffort := Config{Servers: map[string]ServerConfig{"alpha": {Transport: TransportStreamableHTTP, URL: fromFile.URL}}}

	service, err := NewServiceFromConfigs(context.Background(), required, bestEffort, builtIn.Client(), nil)
	if err != nil {
		t.Fatalf("NewServiceFromConfigs() error = %v, want the duplicate skipped", err)
	}
	if got := len(service.Tools()); got != 1 {
		t.Fatalf("tools = %d, want the built-in's alpha__echo only", got)
	}
}

// A caller whose request is cancelled mid-probe gets nothing, and the probe
// still lands for everyone else: the cache must never hold a result that
// merely reflects the first caller's cancellation.
func TestServiceServerStatusSurvivesCancelledCaller(t *testing.T) {
	service := newStatusTestService(t)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := service.ServerStatus(cancelled); got != nil {
		t.Fatalf("ServerStatus(cancelled) = %#v, want nil", got)
	}

	statuses := service.ServerStatus(context.Background())
	if len(statuses) != 2 {
		t.Fatalf("ServerStatus() len = %d, want 2: %#v", len(statuses), statuses)
	}
	for _, st := range statuses {
		if st.Name == "alpha" && !st.Active {
			t.Fatalf("alpha reported inactive after a cancelled caller: %#v", statuses)
		}
	}
}

// A caller already gone gets nothing and starts no probe, cache fresh or not.
// It once started one: a probe landing before its wait made select pick data
// or nil at random (CI flake).
func TestServiceServerStatusCancelledCallerProbesNothing(t *testing.T) {
	service, requests := newCountingStatusTestService(t)
	baseline := requests.Load()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	if got := service.ServerStatus(cancelled); got != nil {
		t.Fatalf("ServerStatus(cancelled) = %#v, want nil", got)
	}
	if got := requests.Load(); got != baseline {
		t.Fatalf("a cancelled caller probed (%d -> %d requests)", baseline, got)
	}
	if service.ServerStatus(context.Background()) == nil {
		t.Fatal("ServerStatus() = nil, want statuses")
	}
	if got := service.ServerStatus(cancelled); got != nil {
		t.Fatalf("ServerStatus(cancelled) on a fresh cache = %#v, want nil", got)
	}
}
