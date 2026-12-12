package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

func TestClient_StreamChatSendsOpenAICompatibleRequest(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotBody struct {
		Model           string    `json:"model"`
		Messages        []Message `json:"messages"`
		Stream          bool      `json:"stream"`
		ReasoningEffort string    `json:"reasoning_effort"`
		MaxTokens       int       `json:"max_tokens"`
		StreamOptions   struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("Decode request body: %v", err)
		}

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hel\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{
		BaseURL: server.URL + "/v1/",
		APIKey:  "secret",
	}, server.Client())

	var chunks []string
	final, err := client.StreamChat(context.Background(), []Message{
		{Role: "user", Content: "Hi"},
	}, func(delta string) error {
		chunks = append(chunks, delta)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChat() error: %v", err)
	}

	if gotPath != "/v1/chat/completions" {
		t.Fatalf("path = %q, want /v1/chat/completions", gotPath)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("Authorization = %q, want Bearer secret", gotAuth)
	}
	if gotBody.Model != testModel {
		t.Fatalf("model = %q, want %q", gotBody.Model, testModel)
	}
	if !gotBody.Stream {
		t.Fatal("stream = false, want true")
	}
	// A turn asks for the balanced level: a fast answer, not the deepest one.
	if gotBody.ReasoningEffort != llmwiretest.BalancedSent {
		t.Fatalf("reasoning_effort = %q, want %q", gotBody.ReasoningEffort, llmwiretest.BalancedSent)
	}
	if gotBody.MaxTokens != 2048 {
		t.Fatalf("max_tokens = %d, want 2048", gotBody.MaxTokens)
	}
	if len(gotBody.Messages) != 1 || gotBody.Messages[0].Role != "user" || gotBody.Messages[0].Content != "Hi" {
		t.Fatalf("messages = %#v, want user message", gotBody.Messages)
	}
	if strings.Join(chunks, "") != "Hello" {
		t.Fatalf("chunks = %#v, want Hello", chunks)
	}
	if final != "Hello" {
		t.Fatalf("final = %q, want Hello", final)
	}
}

func TestClient_StreamChatTimeoutCancelsPrimaryStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"still thinking\"}}]}\n\n"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{BaseURL: server.URL, Timeout: 10 * time.Millisecond}, server.Client())
	_, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("StreamChatResult() error = %v, want context deadline exceeded", err)
	}
}

func TestClient_StreamChatResultCapturesReasoningContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"reasoning_content":"I should check "}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"reasoning_content":"the facts."}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"content":"Answer."}}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{BaseURL: server.URL}, server.Client())

	var events []StreamEvent
	result, err := client.StreamChatWithTools(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil, func(event StreamEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChatWithTools() error: %v", err)
	}
	if result.Content != "Answer." {
		t.Fatalf("content = %q, want Answer.", result.Content)
	}
	if result.ReasoningContent != "I should check the facts." {
		t.Fatalf("reasoning content = %q", result.ReasoningContent)
	}
	if len(events) != 3 {
		t.Fatalf("events = %#v, want 3", events)
	}
	if events[0].ReasoningDelta != "I should check " || events[1].ReasoningDelta != "the facts." || events[2].Delta != "Answer." {
		t.Fatalf("events = %#v, want reasoning deltas then content delta", events)
	}
}

func TestClient_StreamChatWithDocumentToolUsesExpandedCompletionBudget(t *testing.T) {
	var gotBody struct {
		MaxCompletionTokens int `json:"max_tokens"`
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("Decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Done\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{BaseURL: server.URL}, server.Client())

	_, err := client.StreamChatWithTools(context.Background(), []Message{{Role: "user", Content: "Make a PDF"}}, []Tool{{
		Type: "function",
		Function: ToolFunction{
			Name:        "create_pdf_file",
			Description: "Create a PDF",
			Parameters:  map[string]any{"type": "object"},
		},
		LongRunning: true,
	}}, nil)
	if err != nil {
		t.Fatalf("StreamChatWithTools() error: %v", err)
	}
	if gotBody.MaxCompletionTokens != documentToolMaxCompletionTokens {
		t.Fatalf("max_tokens = %d, want %d", gotBody.MaxCompletionTokens, documentToolMaxCompletionTokens)
	}
}

func TestToolCallIdleTimeout_WidensOnlyForDocumentTools(t *testing.T) {
	doc := []Tool{{Type: "function", Function: ToolFunction{Name: "create_pdf_file", Parameters: map[string]any{"type": "object"}}, LongRunning: true}}
	if got := toolCallIdleTimeout(doc); got != documentToolTimeout {
		t.Fatalf("toolCallIdleTimeout(doc) = %s, want %s", got, documentToolTimeout)
	}
	search := []Tool{{Type: "function", Function: ToolFunction{Name: "search__web", Parameters: map[string]any{"type": "object"}}}}
	if got := toolCallIdleTimeout(search); got != 0 {
		t.Fatalf("toolCallIdleTimeout(search) = %s, want 0 (llmwire keeps the configured bound)", got)
	}
}

// LongRunning is loom-side only: neither the request on the wire nor a
// marshalled Tool carries it.
func TestToolLongRunningNeverReachesTheWire(t *testing.T) {
	var raw []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Done\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)
	client := mustClient(t, Config{BaseURL: server.URL}, server.Client())
	tool := Tool{Type: "function", Function: ToolFunction{Name: "create_pdf_file", Parameters: map[string]any{"type": "object"}}, LongRunning: true}
	if _, err := client.StreamChatWithTools(context.Background(), []Message{{Role: "user", Content: "Make a PDF"}}, []Tool{tool}, nil); err != nil {
		t.Fatalf("StreamChatWithTools() error: %v", err)
	}
	var body struct {
		Tools []struct {
			Type     string         `json:"type"`
			Function map[string]any `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	if len(body.Tools) != 1 || body.Tools[0].Function["name"] != "create_pdf_file" {
		t.Fatalf("request tools = %+v, want the one tool", body.Tools)
	}
	if strings.Contains(strings.ToLower(string(raw)), "long") {
		t.Fatalf("request carries the LongRunning flag: %s", raw)
	}
	marshalled, err := json.Marshal(tool)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(marshalled)), "long") {
		t.Fatalf("marshalled Tool carries the LongRunning flag: %s", marshalled)
	}
}

func TestClient_StreamChatWithToolsReconstructsToolCallDeltas(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"search__web","arguments":"{\"q\""}}]}}]}` + "\n\n"))
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":\"lume\"}"}}]}}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{BaseURL: server.URL}, server.Client())

	var events []StreamEvent
	final, err := client.StreamChatWithTools(context.Background(), []Message{{Role: "user", Content: "Search"}}, nil, func(event StreamEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil {
		t.Fatalf("StreamChatWithTools() error: %v", err)
	}
	if final.Content != "" {
		t.Fatalf("final content = %q, want empty", final.Content)
	}
	if len(final.ToolCalls) != 1 {
		t.Fatalf("tool calls = %#v, want 1", final.ToolCalls)
	}
	call := final.ToolCalls[0]
	if call.ID != "call_1" || call.Function.Name != "search__web" || call.Function.Arguments != `{"q":"lume"}` {
		t.Fatalf("tool call = %#v", call)
	}
	// Three events, in order: (1) a pending signal the moment the first tool-call
	// chunk arrives; (2) the tool name surfaced early (under the real id, no argument
	// yet) so the client can show the running tool during the argument gap; (3) the
	// fully-reconstructed call at end-of-stream, same id, updating that same entry.
	if len(events) != 3 || !events[0].ToolPending {
		t.Fatalf("events = %#v, want a tool-pending event first", events)
	}
	if events[1].ToolPending || events[1].ToolCall.ID != "call_1" ||
		events[1].ToolCall.Function.Name != "search__web" || events[1].ToolCall.Function.Arguments != "" {
		t.Fatalf("events = %#v, want early name-only tool call", events)
	}
	if events[2].ToolPending || events[2].ToolCall.ID != "call_1" ||
		events[2].ToolCall.Function.Name != "search__web" || events[2].ToolCall.Function.Arguments != `{"q":"lume"}` {
		t.Fatalf("events = %#v, want final full tool call event", events)
	}
}

func TestClient_GenerateTitleUsesNonStreamingRequest(t *testing.T) {
	var gotBody struct {
		Model    string    `json:"model"`
		Messages []Message `json:"messages"`
		Stream   bool      `json:"stream"`
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Fatalf("path = %q, want /chat/completions", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Fatalf("Decode request body: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": ` "Algebra help" `}},
			},
		})
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{BaseURL: server.URL}, server.Client())

	title, err := client.GenerateThreadTitle(context.Background(), "Can you explain x?", "Sure.", "")
	if err != nil {
		t.Fatalf("GenerateThreadTitle() error: %v", err)
	}

	if gotBody.Stream {
		t.Fatal("stream = true, want false")
	}
	if gotBody.Model != testModel {
		t.Fatalf("model = %q, want %q", gotBody.Model, testModel)
	}
	// The user request and assistant reply are framed into a single user turn as
	// material to be titled, not a turn to answer.
	if len(gotBody.Messages) != 2 {
		t.Fatalf("len(messages) = %d, want 2", len(gotBody.Messages))
	}
	// The base prompt, plus the language directive appended for the unset case.
	if gotBody.Messages[0].Role != "system" || !strings.HasPrefix(gotBody.Messages[0].Content, threadTitleSystemPrompt) {
		t.Fatalf("system message = %#v", gotBody.Messages[0])
	}
	if gotBody.Messages[1].Role != "user" || !strings.Contains(gotBody.Messages[1].Content, "Can you explain x?") || !strings.Contains(gotBody.Messages[1].Content, "Sure.") {
		t.Fatalf("user message = %#v", gotBody.Messages[1])
	}
	if title != "Algebra help" {
		t.Fatalf("title = %q, want Algebra help", title)
	}
}

// A helper's cap is an answer budget: llmwire adds the room the model needs
// for the reasoning the call asks for. A gate asks for the least reasoning,
// prose for the balanced level, and each gets its own allowance on top.
func TestClient_HelperCapsAreAnswerBudgets(t *testing.T) {
	srv := llmwiretest.NewServer(t)
	srv.SetReply("A title")
	client := mustClient(t, Config{BaseURL: srv.URL}, nil)

	if _, err := client.GenerateThreadTitle(context.Background(), "Hi", "", ""); err != nil {
		t.Fatalf("GenerateThreadTitle: %v", err)
	}
	gate := srv.Last()
	if got, _ := gate.MaxTokens(); gate.Reasoning() != llmwiretest.MinimalSent || got != utilityMaxCompletionTokens+llmwiretest.MinimalOverhead {
		t.Fatalf("title: reasoning %q cap %d, want %q and %d", gate.Reasoning(), got, llmwiretest.MinimalSent, utilityMaxCompletionTokens+llmwiretest.MinimalOverhead)
	}

	if _, err := client.GenerateProjectDescription(context.Background(), "Project", []string{"a title"}, ""); err != nil {
		t.Fatalf("GenerateProjectDescription: %v", err)
	}
	prose := srv.Last()
	if got, _ := prose.MaxTokens(); prose.Reasoning() != llmwiretest.BalancedSent || got != projectDescriptionMaxCompletionTokens+llmwiretest.BalancedOverhead {
		t.Fatalf("description: reasoning %q cap %d, want %q and %d", prose.Reasoning(), got, llmwiretest.BalancedSent, projectDescriptionMaxCompletionTokens+llmwiretest.BalancedOverhead)
	}
}

func TestClient_TitlesSkippedWhenTruncatedAtTokenCap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Mid-phrase truncation: non-empty content but finish_reason "length".
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]string{"content": "Debugging syntax errors in framew"},
				"finish_reason": "length",
			}},
		})
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{BaseURL: server.URL}, server.Client())

	if got, err := client.GenerateReasoningTitle(context.Background(), "some reasoning", ""); err != nil || got != "" {
		t.Fatalf("reasoning title = %q, err = %v; want skipped (empty)", got, err)
	}
	if got, err := client.GenerateThreadTitle(context.Background(), "Hi", "", ""); err != nil || got != "" {
		t.Fatalf("thread title = %q, err = %v; want skipped (empty)", got, err)
	}
}

func TestClient_ClassifyThreadParsesReply(t *testing.T) {
	for content, want := range map[string]string{"The category is coding.": "coding", "nonsense": "general"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]string{"content": content}}},
			})
		}))
		t.Cleanup(server.Close)

		client := mustClient(t, Config{BaseURL: server.URL}, server.Client())
		got, err := client.ClassifyThread(context.Background(), "Write a Go function")
		if err != nil || got != want {
			t.Fatalf("reply %q: category = %q, %v; want %q", content, got, err, want)
		}
	}
}

func TestCleanChatTitleQuoteHandling(t *testing.T) {
	cases := map[string]string{
		// Real bug: straight opening quote, typographic closing quote. The
		// opening quote must survive and the closing one is normalized to ASCII.
		"\"Healing” by Evanescence": `"Healing" by Evanescence`,
		// Fully wrapped title still loses its wrapping quotes.
		"“Blue Sky Explanation.”": "Blue Sky Explanation",
	}
	for in, want := range cases {
		if got := cleanThreadTitle(in); got != want {
			t.Errorf("cleanThreadTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCleanTitleFallsBackForRefusalLikeCompletion(t *testing.T) {
	if title := cleanThreadTitle("Unfortunately, I can't create images directly."); title != "" {
		t.Fatalf("title = %q, want skipped (empty)", title)
	}
	if title := cleanThreadTitle(`"I'll create a photorealistic image of a male Maine Coon cat for you."`); title != "Creation of a photorealistic image of a male Maine Coon cat" {
		t.Fatalf("title = %q, want passive creation title", title)
	}
}

func TestCleanReasoningTitleUnwrapsPrintedContentBlock(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		// The reply as it arrived: a printed content block instead of the title.
		{`[{'type': 'text', 'text': 'Searching how Opus 5.5 affects subscription limits'}]`, "Searching how Opus 5.5 affects subscription limits"},
		{`{"type": "text", "text": "Erklären, warum der Himmel blau ist"}`, "Erklären, warum der Himmel blau ist"},
		// A wrapper whose value cannot be read whole yields no title at all.
		{`[{'type': 'text', 'text': 'Searching how Opus 5.5 aff`, ""},
		{"Contrasting TCP and UDP protocols.", "Contrasting TCP and UDP protocols"},
	} {
		if got := cleanReasoningTitle(tc.in); got != tc.want {
			t.Errorf("cleanReasoningTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
