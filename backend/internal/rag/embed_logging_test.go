package rag

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/trick77/loom/internal/inference"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// inferenceLogCapture records the inference log lines emitted during a test.
type inferenceLogCapture struct {
	mu    sync.Mutex
	lines []capturedLine
}

type capturedLine struct {
	message string
	attrs   map[string]slog.Value
}

func (h *inferenceLogCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *inferenceLogCapture) Handle(_ context.Context, r slog.Record) error {
	if !strings.HasPrefix(r.Message, "llm inference ") {
		return nil
	}
	line := capturedLine{message: r.Message, attrs: map[string]slog.Value{}}
	r.Attrs(func(a slog.Attr) bool { line.attrs[a.Key] = a.Value; return true })
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lines = append(h.lines, line)
	return nil
}
func (h *inferenceLogCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *inferenceLogCapture) WithGroup(string) slog.Handler      { return h }

func (h *inferenceLogCapture) only(t *testing.T) capturedLine {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.lines) != 1 {
		t.Fatalf("captured %d inference log lines, want exactly 1: %+v", len(h.lines), h.lines)
	}
	return h.lines[0]
}

func captureInferenceLogs(t *testing.T) *inferenceLogCapture {
	t.Helper()
	capture := &inferenceLogCapture{}
	prev := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return capture
}

// The embedding model is a model call like any other, so it must show up in the
// same log stream as the chat and image calls — with the request's attribution
// and token counts, but never the text that was embedded.
func TestEmbedClient_Embed_logsCompletedInferenceWithoutInputs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data":  []map[string]any{{"index": 0, "embedding": []float64{0.1}}},
			"usage": map[string]any{"prompt_tokens": 8, "total_tokens": 8},
		})
	}))
	defer srv.Close()
	capture := captureInferenceLogs(t)

	ctx := inference.WithMetadata(context.Background(), inference.Metadata{
		UserID: "user-1", Username: "jan", ThreadID: "thread-1", Purpose: "embed_query",
	})
	client := mustEmbedClient(t, EmbedConfig{BaseURL: srv.URL}, srv.Client())
	if _, err := client.Embed(ctx, []string{"a secret document chunk"}); err != nil {
		t.Fatalf("Embed() error: %v", err)
	}

	line := capture.only(t)
	if line.message != "llm inference completed" {
		t.Errorf("message = %q, want %q", line.message, "llm inference completed")
	}
	for key, want := range map[string]string{
		"model": llmwiretest.EmbedModel, "user_id": "user-1", "username": "jan",
		"thread_id": "thread-1", "purpose": "embed_query",
	} {
		if got := line.attrs[key].String(); got != want {
			t.Errorf("attr %s = %q, want %q", key, got, want)
		}
	}
	if got := line.attrs["input_count"].Int64(); got != 1 {
		t.Errorf("input_count = %d, want 1", got)
	}
	if got := line.attrs["total_tokens"].Int64(); got != 8 {
		t.Errorf("total_tokens = %d, want 8", got)
	}
	for key, value := range line.attrs {
		if strings.Contains(value.String(), "secret document chunk") {
			t.Fatalf("attr %s leaked the embedded text: %q", key, value.String())
		}
	}
}
