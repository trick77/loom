package llm

import (
	"context"
	"testing"
	"time"

	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// A retry of a turn that spent its whole budget reasoning asks for the least
// reasoning the model allows; the same request again would run out the same way.
func TestClient_LeastReasoningAsksForMinimal(t *testing.T) {
	srv := llmwiretest.NewServer(t)
	client := mustClient(t, Config{BaseURL: srv.URL, Timeout: 30 * time.Second}, nil)
	ctx := WithInferenceMetadata(context.Background(), InferenceMetadata{LeastReasoning: true})
	result, err := client.StreamChatWithTools(ctx, []Message{{Role: "user", Content: "hi"}}, nil, func(StreamEvent) error { return nil })
	if err != nil {
		t.Fatalf("StreamChatWithTools() error: %v", err)
	}
	if result.ReasoningEffort != llmwiretest.MinimalSent || srv.Last().Reasoning() != llmwiretest.MinimalSent {
		t.Fatalf("reasoning sent = %q (wire %q), want the minimal setting %q", result.ReasoningEffort, srv.Last().Reasoning(), llmwiretest.MinimalSent)
	}
}
