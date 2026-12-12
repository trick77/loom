package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

type modernRequest struct {
	ID     int64          `json:"id"`
	Method string         `json:"method"`
	Params map[string]any `json:"params"`
}

// newModernServer is a 2026-07-28 server: it validates the mirrored headers
// and _meta the way the spec requires and refuses initialize like a
// modern-only server does.
func newModernServer(t *testing.T, onCall func(req modernRequest) any) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	methods := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req modernRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		mu.Lock()
		methods = append(methods, req.Method)
		mu.Unlock()
		if r.Header.Get("Mcp-Session-Id") != "" {
			t.Errorf("modern request carried a session id")
		}
		meta, _ := req.Params["_meta"].(map[string]any)
		if r.Header.Get("MCP-Protocol-Version") != modernProtocolVersion || meta[metaProtocolVersion] != modernProtocolVersion || r.Header.Get("Mcp-Method") != req.Method {
			w.WriteHeader(http.StatusBadRequest)
			writeRPCError(w, req.ID, codeHeaderMismatch, "header mismatch")
			return
		}
		if req.Method == "tools/call" && r.Header.Get("Mcp-Name") != req.Params["name"] {
			w.WriteHeader(http.StatusBadRequest)
			writeRPCError(w, req.ID, codeHeaderMismatch, "Mcp-Name mismatch")
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"resultType": "complete", "supportedVersions": []string{modernProtocolVersion}, "capabilities": map[string]any{"tools": map[string]any{}}, "instructions": "search me for videos"}
		case "tools/list":
			result = map[string]any{"resultType": "complete", "ttlMs": 300000, "cacheScope": "private", "tools": []map[string]any{{"name": "search", "description": "Search", "inputSchema": map[string]any{"type": "object"}}}}
		default:
			if onCall == nil {
				w.WriteHeader(http.StatusNotFound)
				writeRPCError(w, req.ID, codeMethodNotFound, "method not found")
				return
			}
			result = onCall(req)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(server.Close)
	return server, &methods
}

func writeRPCError(w http.ResponseWriter, id int64, code int, message string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func TestRemoteClientSpeaksModernProtocol(t *testing.T) {
	server, methods := newModernServer(t, func(modernRequest) any {
		return map[string]any{
			"resultType": "complete",
			"content":    []map[string]any{{"type": "text", "text": "1. A video"}},
			"structuredContent": map[string]any{"sources": []map[string]any{
				{"url": "https://peeq.example/?v=abc&t=42", "title": "A video", "label": "peeq · Chan", "snippet": "about things"},
				{"url": "  ", "title": "dropped: no url"},
			}},
		}
	})
	client := NewRemoteClient("peeq", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())

	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools() error: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "peeq__search" {
		t.Fatalf("tools = %#v", tools)
	}
	meta := client.(serverMetadata)
	if got := meta.Instructions(); got != "search me for videos" {
		t.Fatalf("Instructions() = %q", got)
	}
	if got := meta.ToolListTTL(); got != 5*time.Minute {
		t.Fatalf("ToolListTTL() = %v, want 5m from ttlMs", got)
	}
	got, err := client.CallTool(context.Background(), "search", map[string]any{"query": "x"})
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	// The URL-less entry keeps its slot: sources[i] is the text's item i+1.
	want := []Source{{URL: "https://peeq.example/?v=abc&t=42", Title: "A video", Label: "peeq · Chan", Snippet: "about things"}, {Title: "dropped: no url"}}
	if got.Text != "1. A video" || !reflect.DeepEqual(got.Sources, want) {
		t.Fatalf("CallTool() = %#v", got)
	}
	if !reflect.DeepEqual(*methods, []string{"server/discover", "tools/list", "tools/call"}) {
		t.Fatalf("methods = %#v, want no initialize", *methods)
	}
}

// A modern server's rejection must surface, never send the client into a
// legacy handshake the server does not speak.
func TestRemoteClientDoesNotFallBackOnModernError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req modernRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Method == "initialize" {
			t.Errorf("client fell back to initialize after a modern error")
		}
		w.WriteHeader(http.StatusBadRequest)
		writeRPCError(w, req.ID, codeHeaderMismatch, "header mismatch")
	}))
	t.Cleanup(server.Close)
	client := NewRemoteClient("m", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, server.Client())
	if _, err := client.ListTools(context.Background()); err == nil {
		t.Fatal("ListTools() error = nil, want the header mismatch")
	}
}

func TestHeaderSafeValue(t *testing.T) {
	cases := map[string]string{
		"search":       "search",
		"Hello, 世界":    "=?base64?SGVsbG8sIOS4lueVjA==?=",
		"line1\nline2": "=?base64?bGluZTEKbGluZTI=?=",
	}
	for in, want := range cases {
		if got := headerSafeValue(in); got != want {
			t.Errorf("headerSafeValue(%q) = %q, want %q", in, got, want)
		}
	}
}

// A source's product details are kept where they make sense and dropped
// where a server sent nonsense: a card shows nothing rather than a wrong price.
func TestStructuredSourcesCleansProduct(t *testing.T) {
	raw := `{"sources":[
		{"url":"https://s.example/a","product":{"price":29.9,"currency":"chf","rating":4.7,"ratingCount":853}},
		{"url":"https://s.example/b","product":{"price":-1,"currency":"CHF","rating":9,"ratingCount":-3}},
		{"url":"https://s.example/c","product":{"price":12,"currency":"Franken"}}]}`
	got := structuredSources(json.RawMessage(raw), maxStructuredSources)
	if len(got) != 3 {
		t.Fatalf("sources = %d", len(got))
	}
	if p := got[0].Product; p == nil || p.Price == nil || *p.Price != 29.9 || p.Currency != "CHF" || p.Rating != 4.7 || p.RatingCount != 853 {
		t.Fatalf("a: %+v", got[0].Product)
	}
	// Every field out of range: nothing left, no product. A price needs its
	// currency: without a valid one neither is shown.
	if got[1].Product != nil || got[2].Product != nil {
		t.Fatalf("b, c: %+v %+v", got[1].Product, got[2].Product)
	}
}

// A sale needs a price below the earlier one; availability and condition
// only take the values the contract names.
func TestStructuredSourcesCleansOffer(t *testing.T) {
	raw := `{"sources":[
		{"url":"https://s.example/a","product":{"price":30,"currency":"CHF","wasPrice":40,"availability":"on_order","condition":"used"}},
		{"url":"https://s.example/b","product":{"price":30,"currency":"CHF","wasPrice":30,"availability":"soon","condition":"mint"}}]}`
	got := structuredSources(json.RawMessage(raw), maxStructuredSources)
	if p := got[0].Product; p == nil || p.WasPrice == nil || *p.WasPrice != 40 || p.Availability != "on_order" || p.Condition != "used" {
		t.Fatalf("a: %+v", got[0].Product)
	}
	if p := got[1].Product; p == nil || p.WasPrice != nil || p.Availability != "" || p.Condition != "" {
		t.Fatalf("b: %+v", got[1].Product)
	}
}

// The limit is the result's cap: an entry-link server keeps 100 of a long
// list's sources, every other server 20, and the positions survive the cut so
// sources[i] still belongs to the text's item i+1.
func TestStructuredSourcesKeepsPositionsUpToLimit(t *testing.T) {
	sources := make([]map[string]any, 150)
	for i := range sources {
		sources[i] = map[string]any{"url": fmt.Sprintf("https://s.example/%d", i)}
	}
	raw, err := json.Marshal(map[string]any{"sources": sources})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		limit int
		want  int
	}{
		{"structured", maxStructuredSources, 20},
		{"entry links", maxEntrySources, 100},
	} {
		got := structuredSources(raw, c.limit)
		if len(got) != c.want {
			t.Fatalf("%s: %d sources, want %d", c.name, len(got), c.want)
		}
		for i, s := range got {
			if want := fmt.Sprintf("https://s.example/%d", i); s.URL != want {
				t.Fatalf("%s: source %d = %q, want %q", c.name, i, s.URL, want)
			}
		}
	}
}
