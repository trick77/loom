package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestApplyMemoryEdit_appliesInstructionInPlace checks that the edit call sends
// the current memory, the instruction, and the style system prompt, and returns
// the model's updated memory.
func TestApplyMemoryEdit_appliesInstructionInPlace(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"- Lives in Zurich\n- Loves climbing"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())
	out, err := c.ApplyMemoryEdit(context.Background(), "", "- Works at Thoughtworks", "Remember I live in Zurich and love climbing", ProjectMemorySystemPrompt, "")
	if err != nil {
		t.Fatalf("ApplyMemoryEdit error = %v", err)
	}
	if !strings.Contains(out, "Zurich") {
		t.Errorf("output = %q, want it to contain the model's edited memory", out)
	}
	for _, want := range []string{"Works at Thoughtworks", "Remember I live in Zurich", "## Current state", "authoritative"} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("request body missing %q:\n%s", want, gotBody)
		}
	}
}

// A memory reply cut off by the token cap must never be stored: the tail of a
// sectioned memory is its oldest context, and a truncated rewrite silently
// replaced a whole user memory with a 90-token fragment in prod.
func TestMemoryCompletion_TruncatedReplyIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"## Work context\n- Backend dev at"},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())

	if out, err := c.GenerateMemory(context.Background(), "", "- prior", "User: hi", ProjectMemorySystemPrompt, ""); !errors.Is(err, ErrMemoryTruncated) {
		t.Fatalf("GenerateMemory = %q, %v; want ErrMemoryTruncated", out, err)
	}
	if out, err := c.ApplyMemoryEdit(context.Background(), "", "- prior", "forget X", ProjectMemorySystemPrompt, ""); !errors.Is(err, ErrMemoryTruncated) {
		t.Fatalf("ApplyMemoryEdit = %q, %v; want ErrMemoryTruncated", out, err)
	}
}
