package llm

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// completedLogCapture records the attrs of the "llm inference completed" log line.
type completedLogCapture struct {
	mu    sync.Mutex
	attrs map[string]slog.Value
}

func (h *completedLogCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h *completedLogCapture) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "llm inference completed" {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	r.Attrs(func(a slog.Attr) bool { h.attrs[a.Key] = a.Value; return true })
	return nil
}
func (h *completedLogCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *completedLogCapture) WithGroup(string) slog.Handler      { return h }

// max_idle_ms is the worst silence between data frames with the wait for the
// first one included — the gap the idle bound races against — and
// first_token_ms is that first wait on its own, so a slow first byte shows in
// both and a healthy stream's margin is readable off the line.
func TestClient_StreamProgressReportsFirstByteAndWorstGap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		time.Sleep(80 * time.Millisecond) // simulate a slow first byte
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(5 * time.Millisecond)
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}))
	t.Cleanup(server.Close)

	capture := &completedLogCapture{attrs: map[string]slog.Value{}}
	prev := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prev) })

	client := mustClient(t, Config{BaseURL: server.URL, Timeout: 30 * time.Second, IdleTimeout: 30 * time.Second}, server.Client())
	if _, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil); err != nil {
		t.Fatalf("StreamChatResult() error: %v", err)
	}

	capture.mu.Lock()
	defer capture.mu.Unlock()
	idle := capture.attrs["max_idle_ms"].Int64()
	first := capture.attrs["first_token_ms"].Int64()
	if idle < 60 {
		t.Fatalf("max_idle_ms = %d, want >= 60 (should include the ~80ms first-byte gap)", idle)
	}
	if first < 60 {
		t.Fatalf("first_token_ms = %d, want >= 60", first)
	}
	if capture.attrs["stream_bytes"].Int64() <= 0 {
		t.Fatal("stream_bytes missing from the completed line")
	}
}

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

// As long as chunks keep arriving within the idle window the watchdog must not
// fire, even when the total stream spans more than one idle window.
func TestClient_StreamIdleTimeoutResetsOnEachChunk(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		// Every 300ms gap stays under the 1s idle window, and the gaps after the
		// headers (which go out with the first chunk) total 1.2s: the run only
		// completes if the chunks reset the watchdog.
		for range 5 {
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"tok \"}}]}\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{
		BaseURL:     server.URL,
		Timeout:     30 * time.Second,
		IdleTimeout: time.Second,
	}, server.Client())

	result, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil)
	if err != nil {
		t.Fatalf("StreamChatResult() error = %v, want success", err)
	}
	if got := strings.TrimSpace(result.Content); got != "tok tok tok tok tok" {
		t.Fatalf("content = %q, want all five chunks", got)
	}
}

// SSE keep-alive comments (": ...") prove the connection is alive but not that the
// model is progressing; they must NOT reset the idle watchdog, otherwise a
// heartbeat-emitting upstream would mask a stalled model.
func TestClient_StreamIdleTimeoutIgnoresKeepAliveComments(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking\"}}]}\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		// Emit only keep-alive comments — no further data — until the request is
		// canceled. A working watchdog must still fire despite the heartbeats.
		for {
			select {
			case <-r.Context().Done():
				return
			default:
			}
			time.Sleep(15 * time.Millisecond)
			_, _ = w.Write([]byte(": keep-alive\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{
		BaseURL:     server.URL,
		Timeout:     30 * time.Second,
		IdleTimeout: 60 * time.Millisecond,
	}, server.Client())

	_, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil)
	if err == nil || !errors.Is(err, ErrStreamStalled) {
		t.Fatalf("StreamChatResult() error = %v, want ErrStreamStalled despite keep-alive comments", err)
	}
}

// A zero IdleTimeout disables the watchdog; the coarse total Timeout still bounds
// a silent stream (context deadline, not a stall).
func TestClient_StreamIdleTimeoutDisabled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)

	client := mustClient(t, Config{
		BaseURL:     server.URL,
		Timeout:     30 * time.Millisecond,
		IdleTimeout: 0,
	}, server.Client())

	_, err := client.StreamChatResult(context.Background(), []Message{{Role: "user", Content: "Hi"}}, nil)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("StreamChatResult() error = %v, want context deadline exceeded", err)
	}
	if errors.Is(err, ErrStreamStalled) {
		t.Fatalf("watchdog must be disabled when IdleTimeout=0, got stall: %v", err)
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
