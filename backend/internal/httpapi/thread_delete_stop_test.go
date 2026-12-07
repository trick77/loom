package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/ship/kit/waittest"
)

// startBlockedStream kicks off a streaming turn that parks inside the llm client
// until its context is canceled, and returns a channel closed when the stream
// handler has returned.
func startBlockedStream(t *testing.T, srv http.Handler, llmClient *blockingChatClient, threadID string) chan struct{} {
	t.Helper()
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		rec := httptest.NewRecorder()
		req := authenticatedRequest(http.MethodPost, "/api/threads/"+threadID+"/messages:stream", `{"content":"Hi"}`)
		srv.ServeHTTP(rec, req)
	}()
	// A failed test ends with the stream still running, which in a synctest
	// bubble is a panic that takes the whole package's results with it.
	t.Cleanup(func() {
		select {
		case <-streamDone:
			return
		default:
		}
		srv.ServeHTTP(httptest.NewRecorder(), authenticatedRequest(http.MethodPost, "/api/threads/"+threadID+"/messages:stop", ""))
		waittest.Done(t, "stream handler returning at the end of the test", streamDone)
	})
	waittest.Done(t, "stream reaching the llm client", llmClient.started)
	return streamDone
}

// slowUnwindClient keeps a canceled turn unwinding for a moment, so a delete
// that does not wait for it returns while the turn is still registered.
type slowUnwindClient struct{ *blockingChatClient }

func (c slowUnwindClient) StreamChatWithTools(ctx context.Context, history []llm.Message, tools []llm.Tool, onEvent func(llm.StreamEvent) error) (llm.StreamResult, error) {
	result, err := c.blockingChatClient.StreamChatWithTools(ctx, history, tools, onEvent)
	time.Sleep(100 * time.Millisecond)
	return result, err
}

// serveDelete serves a delete of thr_1 or its project and checks that no turn
// is running on the thread once it returns. Call it in a synctest bubble: the
// delete stops waiting after threadDeleteStopTimeout, and on the bubble's clock
// only a turn that really stalls takes that long, never a loaded machine.
func serveDelete(t *testing.T, srv http.Handler, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	get := httptest.NewRecorder()
	srv.ServeHTTP(get, authenticatedRequest(http.MethodGet, "/api/threads/thr_1", ""))
	if get.Code != http.StatusOK {
		t.Fatalf("get thread status = %d: %s", get.Code, get.Body.String())
	}
	if strings.Contains(get.Body.String(), `"streaming":true`) {
		t.Fatal("delete returned before the turn unwound")
	}
	return rec
}

// Deleting a thread must terminate a turn still generating on it — otherwise the
// handler keeps calling the model and its tools against a thread that no longer
// exists — and must wait for that turn to unwind before removing the rows.
func TestDeleteThreadCancelsActiveAssistantTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &fakeThreadStore{
			Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
		}
		llmClient := &blockingChatClient{started: make(chan struct{}), done: make(chan struct{})}
		srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: slowUnwindClient{llmClient}})
		streamDone := startBlockedStream(t, srv, llmClient, "thr_1")

		rec := serveDelete(t, srv, authenticatedRequest(http.MethodDelete, "/api/threads/thr_1", ""))

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
		}
		waittest.Done(t, "delete canceling the llm context", llmClient.done)
		if !errors.Is(llmClient.cancelCause, errStreamThreadDeleted) {
			t.Fatalf("cancel cause = %v, want %v", llmClient.cancelCause, errStreamThreadDeleted)
		}
		waittest.Done(t, "stream handler returning after the delete", streamDone)
	})
}

func TestBulkDeleteThreadsCancelsActiveAssistantTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &fakeThreadStore{
			Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
		}
		llmClient := &blockingChatClient{started: make(chan struct{}), done: make(chan struct{})}
		srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: slowUnwindClient{llmClient}})
		streamDone := startBlockedStream(t, srv, llmClient, "thr_1")

		rec := serveDelete(t, srv, authenticatedRequest(http.MethodPost, "/api/threads:delete", `{"threadIds":["thr_1","thr_2"]}`))

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		waittest.Done(t, "bulk delete canceling the llm context", llmClient.done)
		if !errors.Is(llmClient.cancelCause, errStreamThreadDeleted) {
			t.Fatalf("cancel cause = %v, want %v", llmClient.cancelCause, errStreamThreadDeleted)
		}
		waittest.Done(t, "stream handler returning after the bulk delete", streamDone)
	})
}

// Threads cascade with their project, so deleting one must terminate the turns
// running on them just like deleting a thread does.
func TestDeleteProjectCancelsActiveAssistantTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := &fakeThreadStore{
			Thread:  chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
			Project: chat.Project{ID: "prj_1", UserID: testUser.ID, Name: "Project"},
		}
		llmClient := &blockingChatClient{started: make(chan struct{}), done: make(chan struct{})}
		srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: slowUnwindClient{llmClient}})
		streamDone := startBlockedStream(t, srv, llmClient, "thr_1")

		rec := serveDelete(t, srv, authenticatedRequest(http.MethodDelete, "/api/projects/prj_1", ""))

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204: %s", rec.Code, rec.Body.String())
		}
		waittest.Done(t, "project delete canceling the llm context", llmClient.done)
		if !errors.Is(llmClient.cancelCause, errStreamThreadDeleted) {
			t.Fatalf("cancel cause = %v, want %v", llmClient.cancelCause, errStreamThreadDeleted)
		}
		waittest.Done(t, "stream handler returning after the project delete", streamDone)
	})
}

// Titling an untitled thread runs inline on the cancel path with a detached
// context. On a delete it is both wasted model tokens (the UpdateThread that
// follows no-ops on the missing thread) and a multi-second stall the deleting
// request would have to wait out — so it must be skipped there, and only there.
func TestDeleteThreadSkipsTitleGenerationForCanceledTurn(t *testing.T) {
	newServer := func(llmClient *blockingChatClient) http.Handler {
		store := &fakeThreadStore{
			Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
		}
		return newAuthenticatedServer(t, Deps{Thread: store, LLM: llmClient})
	}

	t.Run("delete skips titling", func(t *testing.T) {
		llmClient := &blockingChatClient{
			started:        make(chan struct{}),
			done:           make(chan struct{}),
			partialContent: "Partial answer",
		}
		srv := newServer(llmClient)
		streamDone := startBlockedStream(t, srv, llmClient, "thr_1")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, authenticatedRequest(http.MethodDelete, "/api/threads/thr_1", ""))
		<-streamDone

		if calls := llmClient.titleCalls.Load(); calls != 0 {
			t.Fatalf("title calls = %d, want 0 after a delete-canceled turn", calls)
		}
	})

	t.Run("stop still titles", func(t *testing.T) {
		llmClient := &blockingChatClient{
			started:        make(chan struct{}),
			done:           make(chan struct{}),
			partialContent: "Partial answer",
		}
		srv := newServer(llmClient)
		streamDone := startBlockedStream(t, srv, llmClient, "thr_1")

		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stop", ""))
		<-streamDone

		if calls := llmClient.titleCalls.Load(); calls != 1 {
			t.Fatalf("title calls = %d, want 1 after a stopped turn", calls)
		}
	})
}

// A stop that finds no registered stream (the turn is still being set up)
// says so, so the client drops its fetch instead of waiting for a stream end
// that never comes.
func TestStopWithoutActiveStreamIsAConflict(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID}}
	srv := newAuthenticatedServer(t, Deps{Thread: store})

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stop", ""))

	if rec.Code != http.StatusConflict {
		t.Fatalf("stop status = %d, want 409", rec.Code)
	}
}

func TestStopAndWaitBlocksUntilTheStreamUnregisters(t *testing.T) {
	var registry activeStreamRegistry
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	unregister := registry.register(testUser.ID, "thr_1", "", cancel, nil)

	// The handler unwinds shortly after the cancel, as a canceled turn does.
	go func() {
		<-ctx.Done()
		unregister()
	}()

	start := time.Now()
	registry.stopAndWait(testUser.ID, "thr_1", errStreamThreadDeleted, waittest.HangGuard)

	if elapsed := time.Since(start); elapsed >= waittest.HangGuard {
		t.Fatalf("stopAndWait took %s, want a return on unregister rather than the timeout", elapsed)
	}
	if !errors.Is(context.Cause(ctx), errStreamThreadDeleted) {
		t.Fatalf("cancel cause = %v, want %v", context.Cause(ctx), errStreamThreadDeleted)
	}
}

// A stop leaves the entry registered until the handler unwinds, so a delete that
// lands right behind it still waits. Dropping the entry on stop would let the
// delete race the turn's uninterruptible persist block, which is exactly what the
// wait exists to prevent.
func TestStopAndWaitStillWaitsForAStreamAlreadyStopped(t *testing.T) {
	var registry activeStreamRegistry
	unregister := registry.register(testUser.ID, "thr_1", "", func(error) {}, nil)

	registry.stop(testUser.ID, "thr_1", "", errStreamStopRequested)

	const (
		unwindDelay = 20 * time.Millisecond
		waitWindow  = waittest.HangGuard
	)

	// start is read before the goroutine is spawned: taken after, the sleep could
	// already be under way and elapsed would measure short of unwindDelay.
	start := time.Now()
	go func() {
		time.Sleep(unwindDelay)
		unregister()
	}()

	registry.stopAndWait(testUser.ID, "thr_1", errStreamThreadDeleted, waitWindow)
	elapsed := time.Since(start)

	if elapsed < unwindDelay {
		t.Fatalf("stopAndWait returned after %s, want a wait of at least %s for the stopped stream to unwind", elapsed, unwindDelay)
	}
	if elapsed >= waitWindow {
		t.Fatalf("stopAndWait took %s, want a return on unregister rather than the timeout", elapsed)
	}
}

// A turn that ignores its cancellation must not hold the delete open forever.
func TestStopAndWaitGivesUpAfterTheTimeout(t *testing.T) {
	var registry activeStreamRegistry
	// A turn parked on something that ignores its context: nothing ever unregisters.
	unregister := registry.register(testUser.ID, "thr_1", "", func(error) {}, nil)
	defer unregister()

	done := make(chan struct{})
	go func() {
		defer close(done)
		registry.stopAndWait(testUser.ID, "thr_1", errStreamThreadDeleted, 20*time.Millisecond)
	}()

	waittest.Done(t, "stopAndWait returning after its timeout", done)
}

// The registry is keyed by (user, thread), so one user's delete can never reach
// another user's stream on a same-id thread.
func TestStopAndWaitIsScopedToTheOwningUser(t *testing.T) {
	var registry activeStreamRegistry
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	unregister := registry.register("user_1", "thr_1", "", cancel, nil)
	defer unregister()

	registry.stopAndWait("user_2", "thr_1", errStreamThreadDeleted, 20*time.Millisecond)

	if ctx.Err() != nil {
		t.Fatalf("stream of user_1 was canceled by user_2's delete: %v", context.Cause(ctx))
	}
}

func TestStreamCancelDetailsClassifiesThreadDeleted(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errStreamThreadDeleted)

	source, reason := streamCancelDetails(ctx)

	if source != "thread_deleted" || reason != errStreamThreadDeleted.Error() {
		t.Fatalf("details = %q %q, want thread deleted", source, reason)
	}
}

// A stop ends the stream with a terminal event, so a client that did not issue
// the stop itself does not read the closed stream as a dropped connection.
func TestStopEndsTheStreamWithDone(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
	}
	llmClient := &blockingChatClient{started: make(chan struct{}), done: make(chan struct{})}
	srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: llmClient})

	body := make(chan string, 1)
	go func() {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`))
		body <- rec.Body.String()
	}()
	waittest.Done(t, "stream reaching the llm client", llmClient.started)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stop", ""))
	if rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("stop status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := waittest.Recv(t, "stream ending after the stop", body); !strings.Contains(got, "event: done") {
		t.Fatalf("stopped stream has no terminal event:\n%s", got)
	}
}
