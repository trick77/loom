package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
)

// TestStreamMessageInjectsProjectMemory proves the end-to-end injection path: a
// chat that belongs to a project gets the project's name, description, and shared
// memory placed into the system message sent to the model.
func TestStreamMessageInjectsProjectMemory(t *testing.T) {
	projectID := "proj_1"
	var capturedHistory []llm.Message
	store := &fakeThreadStore{
		Thread:        chat.Thread{ID: "thr_1", UserID: testUser.ID, ProjectID: &projectID, Title: "Flights"},
		Project:       chat.Project{ID: projectID, UserID: testUser.ID, Name: "Amsterdam Trip", Description: "Family trip planning"},
		ProjectMemory: chat.ProjectMemory{ProjectID: projectID, Content: "Travel month: May"},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    fakeChatClient{History: &capturedHistory},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"What should I pack?"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(capturedHistory) == 0 || capturedHistory[0].Role != "system" {
		t.Fatalf("history = %#v, want a leading system message", capturedHistory)
	}
	systemContent := capturedHistory[0].Content
	for _, want := range []string{"Amsterdam Trip", "Family trip planning", "Travel month: May"} {
		if !strings.Contains(systemContent, want) {
			t.Fatalf("system message missing %q:\n%s", want, systemContent)
		}
	}
}

// A refresh whose result is under half the prior is a broken generation, not a
// prune: it is refused, the prior stays, and the source count is not advanced
// so the next sweep retries.
func TestRefreshMemory_CollapsedResultIsRefused(t *testing.T) {
	projectID := "proj_1"
	prior := strings.Repeat("- durable fact\n", 20)
	store := &fakeThreadStore{
		Project:       chat.Project{ID: projectID, UserID: testUser.ID, Name: "Amsterdam Trip"},
		ProjectMemory: chat.ProjectMemory{ProjectID: projectID, Content: prior, SourceMessageCount: 3},
	}
	s := &server{thread: store, llm: fakeChatClient{ProjectMemory: "- fragment"}}

	err := s.refreshMemory(context.Background(), testUser, s.projectMemoryScope(testUser, store.Project),
		prior, []chat.Message{{Role: chat.RoleUser, Content: "hi"}}, 7, false)
	if !errors.Is(err, errMemoryCollapsed) {
		t.Fatalf("refreshMemory() error = %v, want errMemoryCollapsed", err)
	}
	if store.ProjectMemory.Content != prior || store.ProjectMemory.SourceMessageCount != 3 {
		t.Fatalf("stored = %+v, want prior and source count untouched", store.ProjectMemory)
	}
}

// TestRefreshProjectMemoryIfDue_AnyNewMessageRefreshes proves a single new message
// fires the gate and the incremental refresh folds in the recent (cross-thread)
// project messages.
func TestRefreshProjectMemoryIfDue_AnyNewMessageRefreshes(t *testing.T) {
	projectID := "proj_1"
	store := &fakeThreadStore{
		Project:             chat.Project{ID: projectID, UserID: testUser.ID, Name: "Amsterdam Trip"},
		ProjectMessageCount: 1,
		Messages:            []chat.Message{{Role: chat.RoleUser, Content: "Traveling in May"}},
	}
	s := &server{thread: store, llm: fakeChatClient{ProjectMemory: "Travel month: May"}}

	if err := s.refreshProjectMemoryIfDue(context.Background(), testUser, projectID); err != nil {
		t.Fatalf("refreshProjectMemoryIfDue() error: %v", err)
	}
	if store.ProjectMemory.Content != "Travel month: May" {
		t.Fatalf("memory = %q, want refreshed content", store.ProjectMemory.Content)
	}
	if store.ProjectMemory.SourceMessageCount != 1 {
		t.Fatalf("source count = %d, want 1", store.ProjectMemory.SourceMessageCount)
	}
}

// TestEditProjectMemory_AppliesAndReturns proves the project edit path stores
// and returns the LLM-applied memory, preserving the gate.
func TestEditProjectMemory_AppliesAndReturns(t *testing.T) {
	projectID := "proj_1"
	store := &fakeThreadStore{
		Project:       chat.Project{ID: projectID, UserID: testUser.ID, Name: "Amsterdam Trip"},
		ProjectMemory: chat.ProjectMemory{ProjectID: projectID, Content: "- Travel month: May", SourceMessageCount: 5},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    fakeChatClient{EditedMemory: "- Travel month: June"},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/projects/proj_1/memory:edit", `{"instruction":"We moved the trip to June"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "June") {
		t.Fatalf("response missing edited memory:\n%s", rec.Body.String())
	}
	if store.ProjectMemory.Content != "- Travel month: June" {
		t.Fatalf("stored content = %q, want edited memory", store.ProjectMemory.Content)
	}
	if store.ProjectMemory.SourceMessageCount != 5 {
		t.Fatalf("source count = %d, want 5 (gate undisturbed)", store.ProjectMemory.SourceMessageCount)
	}
}

// TestEditProjectMemory_UnownedProjectIs404 guards the ownership path. The real
// store filters GetProject by user_id, so another user's project resolves to
// not-found; modelled here as a project whose id does not match the request. The
// edit must 404 and never upsert.
func TestEditProjectMemory_UnownedProjectIs404(t *testing.T) {
	store := &fakeThreadStore{
		Project: chat.Project{ID: "someone_elses", UserID: "other_user", Name: "Theirs"},
	}
	srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: fakeChatClient{EditedMemory: "must not be stored"}})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/projects/proj_1/memory:edit", `{"instruction":"Remember X"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if store.ProjectMemory.Content != "" {
		t.Fatalf("memory upserted for an unowned project: %q", store.ProjectMemory.Content)
	}
}
