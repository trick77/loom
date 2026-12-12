package llm

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The idle watchdog must abort a stream whose upstream goes silent mid-turn,
// reporting ErrStreamStalled (distinct from context.Canceled) and preserving
// whatever partial output arrived before the stall.
func TestClient_StreamIdleTimeoutAbortsStalledStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking hard\"}}]}\n\n"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		// Go silent: never send another chunk, never close [DONE].
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{
		BaseURL:     server.URL,
		Timeout:     30 * time.Second, // total budget far above the idle window
		IdleTimeout: time.Second,      // also bounds the wait for the first chunk
	}, server.Client())

	result, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil)
	if err == nil || !errors.Is(err, ErrStreamStalled) {
		t.Fatalf("StreamChatResult() error = %v, want ErrStreamStalled", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("stall must not surface as context.Canceled (it would take the silent handler path): %v", err)
	}
	if !strings.Contains(result.ReasoningContent, "thinking hard") {
		t.Fatalf("partial reasoning lost on stall: %q", result.ReasoningContent)
	}
}

// A stall before the first byte (the endpoint queueing past the window without
// sending headers) reads as ErrStreamStalled, the same as a mid-stream stall.
func TestClient_StreamStallBeforeHeadersIsAStall(t *testing.T) {
	// The handler holds the request open until the test ends: the server never
	// sees the client leave before the headers, so a context wait would block
	// Close.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
		<-release
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })

	client := mustClient(t, Config{
		BaseURL:     server.URL,
		Timeout:     30 * time.Second,
		IdleTimeout: 30 * time.Millisecond,
	}, server.Client())

	_, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil)
	if !errors.Is(err, ErrStreamStalled) {
		t.Fatalf("StreamChatResult() error = %v, want ErrStreamStalled", err)
	}
}
