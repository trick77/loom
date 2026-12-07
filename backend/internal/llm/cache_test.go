package llm

import (
	"context"
	"testing"
	"time"

	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// A tool round comes back extended in the next round, so it asks the endpoint
// to keep the conversation. A tool-free call or a one-off helper does not come
// back: it sends no mark.
func TestClient_ToolRoundCachesConversation(t *testing.T) {
	srv := llmwiretest.NewServer(t)
	client := mustClient(t, Config{BaseURL: srv.URL, Timeout: 30 * time.Second,
		Models: Roles{Chat: llmwiretest.MessagesModel}}, nil)
	history := []Message{{Role: "system", Content: "be brief"}, {Role: "user", Content: "hi"}}
	tools := []Tool{{Type: "function", Function: ToolFunction{Name: "lookup", Parameters: map[string]any{"type": "object"}}}}

	if _, err := client.StreamChatWithTools(context.Background(), history, tools, nil); err != nil {
		t.Fatalf("tool round: %v", err)
	}
	if _, ok := srv.Last().Body["cache_control"]; !ok {
		t.Fatalf("tool round carries no top-level cache_control: %v", srv.Last().Body)
	}

	if _, err := client.StreamChatWithTools(context.Background(), history, nil, nil); err != nil {
		t.Fatalf("tool-free call: %v", err)
	}
	if _, ok := srv.Last().Body["cache_control"]; ok {
		t.Fatal("tool-free call asked for caching")
	}

	if _, err := client.GenerateWorkingTitle(context.Background(), "plan a trip", "en"); err != nil {
		t.Fatalf("GenerateWorkingTitle: %v", err)
	}
	if _, ok := srv.Last().Body["cache_control"]; ok {
		t.Fatal("one-off helper call asked for caching")
	}
}
