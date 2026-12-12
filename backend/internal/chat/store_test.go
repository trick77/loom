package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/trick77/loom/internal/store"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func insertTestUser(t *testing.T, db *sql.DB, id string) string {
	t.Helper()
	_, err := db.ExecContext(context.Background(), `
INSERT INTO users (id, oidc_subject, username, role)
VALUES (?, ?, ?, 'user')`,
		id, "subject-"+id, id,
	)
	if err != nil {
		t.Fatalf("insert user %s: %v", id, err)
	}
	return id
}

func ptr(value int) *int {
	return &value
}

func strptr(value string) *string {
	return &value
}

func intValue(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

func TestStore_CreateProjectAndThreadScopesByUser(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	aliceID := insertTestUser(t, db, "alice")
	bobID := insertTestUser(t, db, "bob")
	store := NewStore(db)

	project, err := store.CreateProject(ctx, aliceID, CreateProjectInput{
		Name:        "  Alice Project  ",
		Description: "  Project notes  ",
	})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}
	if project.Name != "Alice Project" {
		t.Fatalf("project.Name = %q, want trimmed name", project.Name)
	}
	if project.Description != "Project notes" {
		t.Fatalf("project.Description = %q, want trimmed description", project.Description)
	}

	thread, err := store.CreateThread(ctx, aliceID, CreateThreadInput{
		ProjectID: &project.ID,
		Title:     "  Planning  ",
	})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	if thread.ProjectID == nil || *thread.ProjectID != project.ID {
		t.Fatalf("thread.ProjectID = %v, want %q", thread.ProjectID, project.ID)
	}
	if thread.Title != "Planning" {
		t.Fatalf("thread.Title = %q, want trimmed title", thread.Title)
	}

	if _, ok, err := store.GetThread(ctx, bobID, thread.ID); err != nil {
		t.Fatalf("Bob GetThread() error: %v", err)
	} else if ok {
		t.Fatal("Bob GetThread() ok = true, want false")
	}

	got, ok, err := store.GetThread(ctx, aliceID, thread.ID)
	if err != nil {
		t.Fatalf("Alice GetThread() error: %v", err)
	}
	if !ok {
		t.Fatal("Alice GetThread() ok = false, want true")
	}
	if got.ProjectID == nil || *got.ProjectID != project.ID {
		t.Fatalf("got.ProjectID = %v, want %q", got.ProjectID, project.ID)
	}
}

func TestStore_CreateProjectWithDescriptionLocksAutoGeneration(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	// A description typed at creation is user-authored and must be protected from the
	// title-summary auto-generator (regression guard: the empty-gate used to protect it).
	project, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "Research", Description: "My own words."})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}
	if !project.DescriptionUserEdited {
		t.Fatal("DescriptionUserEdited = false after creating with a description, want true (locked)")
	}

	after, changed, err := store.SetAutoProjectDescription(ctx, userID, project.ID, "Auto summary.", 3)
	if err != nil {
		t.Fatalf("SetAutoProjectDescription() error: %v", err)
	}
	if changed || after.Description != "My own words." {
		t.Fatalf("create-time description was overwritten by auto-generation: %q (changed=%v)", after.Description, changed)
	}

	// Sanity: a project created without a description stays auto-managed.
	auto, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "Other"})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}
	if auto.DescriptionUserEdited {
		t.Fatal("DescriptionUserEdited = true for a project created without a description, want false")
	}
}

func TestStore_SetAutoProjectDescriptionRespectsUserEditLock(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	project, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "Research"})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}

	// A hand-edited (non-empty) description locks auto-generation.
	hand := "Hand-written description."
	edited, _, err := store.UpdateProject(ctx, userID, project.ID, UpdateProjectInput{Description: &hand})
	if err != nil {
		t.Fatalf("UpdateProject() error: %v", err)
	}
	if !edited.DescriptionUserEdited {
		t.Fatal("DescriptionUserEdited = false after a non-empty manual edit, want true (locked)")
	}

	// Auto-generation must not overwrite the locked description.
	after, changed, err := store.SetAutoProjectDescription(ctx, userID, project.ID, "Auto summary.", 3)
	if err != nil {
		t.Fatalf("SetAutoProjectDescription() error: %v", err)
	}
	if changed {
		t.Fatal("changed = true, want false: a user-edited description must never be overwritten")
	}
	if after.Description != hand {
		t.Fatalf("Description = %q, want the hand-written text preserved", after.Description)
	}
}

func TestStore_UpdateProjectBlankingDescriptionReArmsAutoDescription(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	project, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "Research"})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}

	// Lock it via a manual edit, with an auto baseline already recorded.
	if _, _, err := store.SetAutoProjectDescription(ctx, userID, project.ID, "Auto plan.", 1); err != nil {
		t.Fatalf("SetAutoProjectDescription() error: %v", err)
	}
	hand := "Hand-written plan."
	if _, _, err := store.UpdateProject(ctx, userID, project.ID, UpdateProjectInput{Description: &hand}); err != nil {
		t.Fatalf("UpdateProject() error: %v", err)
	}

	// Clearing the description re-arms auto-generation: the user-edit lock, the debounce
	// marker, and the source-thread count are all reset so the next refresh regenerates
	// immediately with nothing stale blocking it.
	blank := ""
	cleared, _, err := store.UpdateProject(ctx, userID, project.ID, UpdateProjectInput{Description: &blank})
	if err != nil {
		t.Fatalf("UpdateProject() error: %v", err)
	}
	if cleared.Description != "" {
		t.Fatalf("Description = %q, want empty after blanking", cleared.Description)
	}
	if cleared.DescriptionUserEdited {
		t.Fatal("DescriptionUserEdited still true after blanking, want false so auto-describe re-engages")
	}
	if cleared.AutoDescriptionGeneratedAt != nil {
		t.Fatal("AutoDescriptionGeneratedAt still set after blanking, want nil (immediate re-gen)")
	}
	if cleared.DescriptionSourceThreadCount != 0 {
		t.Fatalf("DescriptionSourceThreadCount = %d after blanking, want 0", cleared.DescriptionSourceThreadCount)
	}

	// Auto-describe now works again.
	again, changed, err := store.SetAutoProjectDescription(ctx, userID, project.ID, "Regenerated plan.", 2)
	if err != nil || !changed {
		t.Fatalf("re-describe after blanking: err=%v changed=%v, want changed=true", err, changed)
	}
	if again.Description != "Regenerated plan." {
		t.Fatalf("Description = %q, want regenerated", again.Description)
	}
}

func TestStore_SetThreadImageModelIfEmptyLocksOnce(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Logo work"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	if thread.ImageModel != "" {
		t.Fatalf("ImageModel = %q, want empty on a fresh thread", thread.ImageModel)
	}

	locked, changed, err := store.SetThreadImageModelIfEmpty(ctx, userID, thread.ID, "  flux-2-flex  ")
	if err != nil {
		t.Fatalf("SetThreadImageModelIfEmpty() error: %v", err)
	}
	if !changed {
		t.Fatal("changed = false, want true for initially empty image_model")
	}
	if locked.ImageModel != "flux-2-flex" {
		t.Fatalf("ImageModel = %q, want trimmed flux-2-flex", locked.ImageModel)
	}

	// A later image in the same thread must not flip the model.
	again, changed, err := store.SetThreadImageModelIfEmpty(ctx, userID, thread.ID, "flux-2-klein-4b")
	if err != nil {
		t.Fatalf("second SetThreadImageModelIfEmpty() error: %v", err)
	}
	if changed {
		t.Fatal("changed = true, want false once the model is locked")
	}
	if again.ImageModel != "flux-2-flex" {
		t.Fatalf("ImageModel after second attempt = %q, want original flux-2-flex", again.ImageModel)
	}

	// An empty candidate is a read-only no-op.
	noop, changed, err := store.SetThreadImageModelIfEmpty(ctx, userID, thread.ID, "")
	if err != nil {
		t.Fatalf("empty SetThreadImageModelIfEmpty() error: %v", err)
	}
	if changed || noop.ImageModel != "flux-2-flex" {
		t.Fatalf("empty candidate changed lock: changed=%v model=%q", changed, noop.ImageModel)
	}
}

func TestMessagesPersistAttachments(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Attachments"})
	if err != nil {
		t.Fatal(err)
	}

	rawAttachments := json.RawMessage(`[{"kind":"image","artifactId":"art_1","filename":"photo.png","mimeType":"image/png","sizeBytes":1234,"downloadUrl":"/api/artifacts/art_1/download"}]`)
	rawPastedTexts := json.RawMessage(`[{"text":"a very long pasted block","lineCount":42}]`)
	message, err := store.AddMessageWithAttachments(ctx, userID, thread.ID, RoleUser, "Look at this", rawAttachments, rawPastedTexts, "send_1")
	if err != nil {
		t.Fatalf("AddMessageWithAttachments() error = %v", err)
	}
	if string(message.Attachments) != string(rawAttachments) {
		t.Fatalf("message.Attachments = %s", message.Attachments)
	}
	if message.ClientMessageID != "send_1" {
		t.Fatalf("message.ClientMessageID = %q, want send_1", message.ClientMessageID)
	}
	if string(message.PastedTexts) != string(rawPastedTexts) {
		t.Fatalf("message.PastedTexts = %s", message.PastedTexts)
	}

	messages, found, err := store.ListMessages(ctx, userID, thread.ID)
	if err != nil || !found {
		t.Fatalf("ListMessages() found=%v err=%v", found, err)
	}
	if string(messages[0].Attachments) != string(rawAttachments) {
		t.Fatalf("listed Attachments = %s", messages[0].Attachments)
	}
	if string(messages[0].PastedTexts) != string(rawPastedTexts) {
		t.Fatalf("listed PastedTexts = %s", messages[0].PastedTexts)
	}
	// The send id survives a reload: a client whose connection dropped
	// mid-send looks for it to learn whether the message was stored.
	if messages[0].ClientMessageID != "send_1" {
		t.Fatalf("listed ClientMessageID = %q, want send_1", messages[0].ClientMessageID)
	}
}

func TestStore_AddMessageWithCitationsPersistsContentBlocks(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}

	rawBlocks := json.RawMessage(`[{"type":"trace","events":[{"id":"call_1","type":"tool","name":"web_fetch","status":"done"}]},{"type":"text","content":"Here is the answer."}]`)
	message, err := store.AddMessageWithCitations(ctx, userID, thread.ID, RoleAssistant, "Here is the answer.", MessageTokenUsage{}, nil, nil, nil, rawBlocks, false)
	if err != nil {
		t.Fatalf("AddMessageWithCitations() error = %v", err)
	}
	if string(message.ContentBlocks) != string(rawBlocks) {
		t.Fatalf("message.ContentBlocks = %s, want %s", message.ContentBlocks, rawBlocks)
	}

	messages, found, err := store.ListMessages(ctx, userID, thread.ID)
	if err != nil || !found {
		t.Fatalf("ListMessages() found=%v err=%v", found, err)
	}
	if string(messages[0].ContentBlocks) != string(rawBlocks) {
		t.Fatalf("listed ContentBlocks = %s, want %s", messages[0].ContentBlocks, rawBlocks)
	}
}

func TestStore_AddMessageWithUsagePersistsTokenStats(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Usage"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	message, err := store.AddMessageWithUsage(ctx, userID, thread.ID, RoleAssistant, "answer", MessageTokenUsage{
		PromptTokens:     ptr(7),
		CompletionTokens: ptr(3),
		TotalTokens:      ptr(10),
		CachedTokens:     ptr(5),
		ReasoningTokens:  ptr(2),
		ReasoningEffort:  strptr("high"),
	})
	if err != nil {
		t.Fatalf("AddMessageWithUsage() error: %v", err)
	}
	if got := intValue(message.PromptTokens); got != 7 {
		t.Fatalf("PromptTokens = %d, want 7", got)
	}
	if got := intValue(message.CompletionTokens); got != 3 {
		t.Fatalf("CompletionTokens = %d, want 3", got)
	}
	if got := intValue(message.TotalTokens); got != 10 {
		t.Fatalf("TotalTokens = %d, want 10", got)
	}
	if got := intValue(message.CachedTokens); got != 5 {
		t.Fatalf("CachedTokens = %d, want 5", got)
	}
	if got := intValue(message.ReasoningTokens); got != 2 {
		t.Fatalf("ReasoningTokens = %d, want 2", got)
	}
	if message.ReasoningEffort == nil || *message.ReasoningEffort != "high" {
		t.Fatalf("ReasoningEffort = %v, want \"high\"", message.ReasoningEffort)
	}
}

func TestStore_RejectsOverlongInputs(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	if _, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: strings.Repeat("p", MaxProjectNameLength+1)}); err == nil {
		t.Fatal("CreateProject() error = nil, want overlong name error")
	}
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Length"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	if _, err := store.AddMessage(ctx, userID, thread.ID, RoleUser, strings.Repeat("m", MaxMessageContentLength+1)); err == nil {
		t.Fatal("AddMessage() error = nil, want overlong content error")
	}
}

// An artifact carries the project its thread was in when it was made, and the
// projects FK cascades it: moving the thread on must move the artifact too,
// or deleting the old project takes a live thread's image along. An artifact
// that backs the old project's knowledge stays: it is the project's.
func TestStore_UpdateThreadMoveCarriesItsArtifacts(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	projectA, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "A"})
	if err != nil {
		t.Fatalf("CreateProject(A) error: %v", err)
	}
	projectB, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "B"})
	if err != nil {
		t.Fatalf("CreateProject(B) error: %v", err)
	}
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Notes", ProjectID: &projectA.ID})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO artifacts (id, user_id, thread_id, project_id, display_filename, volume_relpath, mime_type, size_bytes)
VALUES ('art_image', ?, ?, ?, 'cat.png', 'files/cat.png', 'image/png', 1),
       ('art_upload', ?, ?, NULL, 'notes.pdf', 'files/notes.pdf', 'application/pdf', 1),
       ('art_knowledge', ?, ?, ?, 'plan.pdf', 'files/plan.pdf', 'application/pdf', 1)`,
		userID, thread.ID, projectA.ID,
		userID, thread.ID,
		userID, thread.ID, projectA.ID); err != nil {
		t.Fatalf("insert artifacts: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO documents (id, user_id, project_id, artifact_id, volume_relpath, filename, mime, size_bytes)
VALUES ('doc_plan', ?, ?, 'art_knowledge', 'files/plan.pdf', 'plan.pdf', 'application/pdf', 1)`,
		userID, projectA.ID); err != nil {
		t.Fatalf("insert document: %v", err)
	}

	if _, _, err := store.UpdateThread(ctx, userID, thread.ID, UpdateThreadInput{
		ProjectID: ProjectIDUpdate{Set: true, Value: &projectB.ID},
	}); err != nil {
		t.Fatalf("UpdateThread(move) error: %v", err)
	}

	projectOf := func(id string) string {
		var project sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT project_id FROM artifacts WHERE id = ?`, id).Scan(&project); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
		return project.String
	}
	if got := projectOf("art_image"); got != projectB.ID {
		t.Fatalf("moved thread's image project = %q, want %q", got, projectB.ID)
	}
	if got := projectOf("art_upload"); got != "" {
		t.Fatalf("composer upload project = %q, want none (it follows its thread)", got)
	}
	if got := projectOf("art_knowledge"); got != projectA.ID {
		t.Fatalf("project knowledge artifact project = %q, want %q (stays with its project)", got, projectA.ID)
	}

	if _, err := store.DeleteProject(ctx, userID, projectA.ID); err != nil {
		t.Fatalf("DeleteProject(A) error: %v", err)
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifacts WHERE id IN ('art_image', 'art_upload')`).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 2 {
		t.Fatalf("after deleting the old project %d of the moved thread's 2 artifacts are left", left)
	}
}

func TestStore_UpdateThreadRejectsAnotherUsersProject(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	aliceID := insertTestUser(t, db, "alice")
	bobID := insertTestUser(t, db, "bob")
	store := NewStore(db)

	thread, err := store.CreateThread(ctx, aliceID, CreateThreadInput{Title: "Private"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	bobProject, err := store.CreateProject(ctx, bobID, CreateProjectInput{Name: "Bob"})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}

	_, ok, err := store.UpdateThread(ctx, aliceID, thread.ID, UpdateThreadInput{
		ProjectID: ProjectIDUpdate{Set: true, Value: &bobProject.ID},
	})
	if err == nil {
		t.Fatal("UpdateThread() error = nil, want project not found")
	}
	if ok {
		t.Fatal("UpdateThread() ok = true, want false")
	}
	if err.Error() != "project not found" {
		t.Fatalf("UpdateThread() error = %q, want project not found", err.Error())
	}
}

func TestStore_ListThreadsSearchFiltersByTitle(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	for _, title := range []string{"Greeting", "Morning greeting", "Apps and websites", "100% discount"} {
		if _, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: title}); err != nil {
			t.Fatalf("CreateThread(%q) error: %v", title, err)
		}
	}

	// Case-insensitive substring match on the title.
	matches, err := store.ListThreads(ctx, userID, ListThreadsOptions{Search: "greet"})
	if err != nil {
		t.Fatalf("ListThreads(search greet) error: %v", err)
	}
	if len(matches) != 2 {
		t.Fatalf("len(search greet) = %d, want 2", len(matches))
	}

	// No match returns empty.
	none, err := store.ListThreads(ctx, userID, ListThreadsOptions{Search: "nonexistent"})
	if err != nil {
		t.Fatalf("ListThreads(search nonexistent) error: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("len(search nonexistent) = %d, want 0", len(none))
	}

	// '%' is treated literally (escaped), not as a wildcard.
	literal, err := store.ListThreads(ctx, userID, ListThreadsOptions{Search: "100%"})
	if err != nil {
		t.Fatalf("ListThreads(search 100%%) error: %v", err)
	}
	if len(literal) != 1 || literal[0].Title != "100% discount" {
		t.Fatalf("search '100%%' = %#v, want only '100%% discount'", literal)
	}

	// A lone '%' must not match every thread (would happen without escaping).
	wildcard, err := store.ListThreads(ctx, userID, ListThreadsOptions{Search: "%"})
	if err != nil {
		t.Fatalf("ListThreads(search %%) error: %v", err)
	}
	if len(wildcard) != 1 {
		t.Fatalf("len(search %%) = %d, want 1 (only the literal '100%%' title)", len(wildcard))
	}

	// Whitespace-only search is ignored (returns all).
	all, err := store.ListThreads(ctx, userID, ListThreadsOptions{Search: "   "})
	if err != nil {
		t.Fatalf("ListThreads(search blank) error: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("len(search blank) = %d, want 4", len(all))
	}
}

func TestStore_ArchiveAndUnarchiveThread(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Archive me"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}

	if ok, err := store.SetThreadArchived(ctx, userID, thread.ID, true); err != nil {
		t.Fatalf("SetThreadArchived(true) error: %v", err)
	} else if !ok {
		t.Fatal("SetThreadArchived(true) ok = false, want true")
	}

	active, err := store.ListThreads(ctx, userID, ListThreadsOptions{})
	if err != nil {
		t.Fatalf("ListThreads(active) error: %v", err)
	}
	if len(active) != 0 {
		t.Fatalf("len(active) = %d, want 0", len(active))
	}

	archived, err := store.ListThreads(ctx, userID, ListThreadsOptions{Archived: true})
	if err != nil {
		t.Fatalf("ListThreads(archived) error: %v", err)
	}
	if len(archived) != 1 || archived[0].ID != thread.ID || archived[0].ArchivedAt == nil {
		t.Fatalf("archived threads = %#v, want archived thread %q", archived, thread.ID)
	}

	if ok, err := store.SetThreadArchived(ctx, userID, thread.ID, false); err != nil {
		t.Fatalf("SetThreadArchived(false) error: %v", err)
	} else if !ok {
		t.Fatal("SetThreadArchived(false) ok = false, want true")
	}

	active, err = store.ListThreads(ctx, userID, ListThreadsOptions{})
	if err != nil {
		t.Fatalf("ListThreads(active after unarchive) error: %v", err)
	}
	if len(active) != 1 || active[0].ID != thread.ID || active[0].ArchivedAt != nil {
		t.Fatalf("active threads = %#v, want unarchived thread %q", active, thread.ID)
	}
}

func TestStore_DeleteThreadCascadesMessagesActivityTraceAndArtifacts(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Generated assets"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	trace := json.RawMessage(`[{"id":"call_1","type":"tool","name":"create_pdf_file","status":"done","rawOutput":"created report.pdf"}]`)
	if _, err := store.AddMessageWithActivityTrace(ctx, userID, thread.ID, RoleAssistant, "Created report.pdf", MessageTokenUsage{}, json.RawMessage(`[{"id":"art_1"}]`), trace); err != nil {
		t.Fatalf("AddMessageWithActivityTrace() error: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO artifacts (id, user_id, thread_id, display_filename, volume_relpath, mime_type, size_bytes)
VALUES ('art_1', ?, ?, 'report.pdf', 'artifacts/report.pdf', 'application/pdf', 42)`, userID, thread.ID); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}

	if ok, err := store.DeleteThread(ctx, userID, thread.ID); err != nil {
		t.Fatalf("DeleteThread() error: %v", err)
	} else if !ok {
		t.Fatal("DeleteThread() ok = false, want true")
	}

	if messages, ok, err := store.ListMessages(ctx, userID, thread.ID); err != nil {
		t.Fatalf("ListMessages() after DeleteThread error: %v", err)
	} else if ok || len(messages) != 0 {
		t.Fatalf("ListMessages() after DeleteThread = %d messages, ok %v; want 0, false", len(messages), ok)
	}
	var artifactCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM artifacts WHERE user_id = ? AND thread_id = ?`, userID, thread.ID).Scan(&artifactCount); err != nil {
		t.Fatalf("count artifacts: %v", err)
	}
	if artifactCount != 0 {
		t.Fatalf("artifact count after DeleteThread = %d, want 0", artifactCount)
	}
}

func TestStore_CreateProjectlessThreadAndListMessagesScopesByUser(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	aliceID := insertTestUser(t, db, "alice")
	bobID := insertTestUser(t, db, "bob")
	store := NewStore(db)

	thread, err := store.CreateThread(ctx, aliceID, CreateThreadInput{Title: "  "})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	if thread.ProjectID != nil {
		t.Fatalf("thread.ProjectID = %v, want nil", thread.ProjectID)
	}
	if thread.Title != DefaultThreadTitle {
		t.Fatalf("thread.Title = %q, want %q", thread.Title, DefaultThreadTitle)
	}

	if _, err := store.AddMessage(ctx, aliceID, thread.ID, RoleUser, "hello"); err != nil {
		t.Fatalf("AddMessage() error: %v", err)
	}
	if messages, ok, err := store.ListMessages(ctx, bobID, thread.ID); err != nil {
		t.Fatalf("Bob ListMessages() error: %v", err)
	} else if ok || len(messages) != 0 {
		t.Fatalf("Bob ListMessages() = %d messages, ok %v; want 0, false", len(messages), ok)
	}

	messages, ok, err := store.ListMessages(ctx, aliceID, thread.ID)
	if err != nil {
		t.Fatalf("Alice ListMessages() error: %v", err)
	}
	if !ok {
		t.Fatal("Alice ListMessages() ok = false, want true")
	}
	if len(messages) != 1 {
		t.Fatalf("len(messages) = %d, want 1", len(messages))
	}
	if string(messages[0].ToolCalls) != "[]" || string(messages[0].Citations) != "[]" {
		t.Fatalf("message JSON defaults = %q, %q; want [], []", messages[0].ToolCalls, messages[0].Citations)
	}
}

func TestStore_ListThreadsPaginatesWithCursor(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	// Explicit timestamps make ordering deterministic; t_c uses last_message_at
	// to exercise the COALESCE(last_message_at, updated_at) keyset.
	if _, err := db.ExecContext(ctx, `
INSERT INTO threads (id, user_id, title, created_at, updated_at, last_message_at)
VALUES ('t_a', ?, 'A', '2026-06-10 09:00:00', '2026-06-10 09:00:00', NULL),
       ('t_b', ?, 'B', '2026-06-10 09:00:01', '2026-06-10 09:00:01', NULL),
       ('t_c', ?, 'C', '2026-06-10 08:00:00', '2026-06-10 08:00:00', '2026-06-10 09:00:05'),
       ('t_d', ?, 'D', '2026-06-10 09:00:03', '2026-06-10 09:00:03', NULL),
       ('t_e', ?, 'E', '2026-06-10 09:00:02', '2026-06-10 09:00:02', NULL)`,
		userID, userID, userID, userID, userID); err != nil {
		t.Fatalf("insert threads: %v", err)
	}

	// Activity DESC: t_c(09:00:05), t_d(09:00:03), t_e(09:00:02), t_b(09:00:01), t_a(09:00:00).
	want := []string{"t_c", "t_d", "t_e", "t_b", "t_a"}

	var got []string
	opts := ListThreadsOptions{Limit: 2}
	limit := EffectiveThreadLimit(opts.Limit)
	for {
		page, err := store.ListThreads(ctx, userID, opts)
		if err != nil {
			t.Fatalf("ListThreads(cursor=%q) error: %v", opts.Cursor, err)
		}
		if len(page) > limit {
			t.Fatalf("page size = %d, want <= %d", len(page), limit)
		}
		for _, thread := range page {
			got = append(got, thread.ID)
		}
		if len(page) < limit {
			break
		}
		opts.Cursor = EncodeThreadCursor(page[len(page)-1])
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("paged ids = %v, want %v", got, want)
	}

	// ListThreadIDs returns every match in the same order, ignoring limit/cursor.
	ids, err := store.ListThreadIDs(ctx, userID, ListThreadsOptions{})
	if err != nil {
		t.Fatalf("ListThreadIDs() error: %v", err)
	}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("ListThreadIDs = %v, want %v", ids, want)
	}

	// Search filter narrows the id set.
	filtered, err := store.ListThreadIDs(ctx, userID, ListThreadsOptions{Search: "C"})
	if err != nil {
		t.Fatalf("ListThreadIDs(search) error: %v", err)
	}
	if len(filtered) != 1 || filtered[0] != "t_c" {
		t.Fatalf("ListThreadIDs(search) = %v, want [t_c]", filtered)
	}
}

func TestStore_CountOtherThreads(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	project, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "Research"})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}
	var active Thread
	for i := range 3 {
		thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "t", ProjectID: &project.ID})
		if err != nil {
			t.Fatalf("CreateThread() error: %v", err)
		}
		if i == 0 {
			active = thread
		}
	}

	opts := ListThreadsOptions{ProjectID: &project.ID}
	if got, err := store.CountOtherThreads(ctx, userID, active.ID, opts); err != nil || got != 2 {
		t.Fatalf("CountOtherThreads() = %d, %v, want 2 (active excluded)", got, err)
	}
	// Another user sees none of them.
	otherUser := insertTestUser(t, db, "bob")
	if got, err := store.CountOtherThreads(ctx, otherUser, "", opts); err != nil || got != 0 {
		t.Fatalf("CountOtherThreads(other user) = %d, %v, want 0", got, err)
	}
}

// The title a thread is created with is the user's first prompt, shown as the
// thread's label until a generated title lands, so it is capitalized. A rename
// is the user's own text and must come back exactly as typed.
func TestStore_CreateCapitalizesTitleButRenameKeepsIt(t *testing.T) {
	db := openTestDB(t)
	store := NewStore(db)
	ctx := context.Background()
	userID := insertTestUser(t, db, "alice")

	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "why is the sky blue?"})
	if err != nil {
		t.Fatalf("create thread: %v", err)
	}
	if thread.Title != "Why is the sky blue?" {
		t.Errorf("created title = %q, want %q", thread.Title, "Why is the sky blue?")
	}

	renamed := "ffmpeg notes"
	updated, found, err := store.UpdateThread(ctx, userID, thread.ID, UpdateThreadInput{Title: &renamed})
	if err != nil || !found {
		t.Fatalf("update thread: err=%v found=%v", err, found)
	}
	if updated.Title != renamed {
		t.Errorf("renamed title = %q, want %q (a rename must stick)", updated.Title, renamed)
	}
}

func TestStore_SetThreadTitleIfUnchanged(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: DefaultThreadTitle})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}

	// Title still what the caller saw: the generated one lands.
	updated, ok, err := store.SetThreadTitleIfUnchanged(ctx, userID, thread.ID, DefaultThreadTitle, "Generated")
	if err != nil || !ok || updated.Title != "Generated" {
		t.Fatalf("SetThreadTitleIfUnchanged() = %+v, %v, %v; want Generated, true, nil", updated, ok, err)
	}

	// The user renamed in between (a PATCH during a long stream): the generated
	// title must not clobber it.
	mine := "Mine"
	if _, _, err := store.UpdateThread(ctx, userID, thread.ID, UpdateThreadInput{Title: &mine}); err != nil {
		t.Fatalf("UpdateThread() error: %v", err)
	}
	current, ok, err := store.SetThreadTitleIfUnchanged(ctx, userID, thread.ID, "Generated", "Generated again")
	if err != nil || ok {
		t.Fatalf("SetThreadTitleIfUnchanged() after rename = ok %v, err %v; want false, nil", ok, err)
	}
	if current.Title != "Mine" {
		t.Fatalf("title after skipped update = %q, want Mine", current.Title)
	}
}

// created_at has one-second resolution and ids are random, so ordering by
// (created_at, id) shuffled a question and its quick reply within the same
// second, both in the transcript and in the history sent to the model.
// rowid is insertion order and messages was never rebuilt, so it is exact.
func TestStore_ListMessagesPreservesInsertionOrderWithinSameSecond(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Order"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}
	const pairs = 20
	for i := range pairs {
		if _, err := store.AddMessage(ctx, userID, thread.ID, RoleUser, fmt.Sprintf("q%d", i)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.AddMessage(ctx, userID, thread.ID, RoleAssistant, fmt.Sprintf("a%d", i)); err != nil {
			t.Fatal(err)
		}
	}

	messages, _, err := store.ListMessages(ctx, userID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	for i := range pairs {
		if messages[2*i].Content != fmt.Sprintf("q%d", i) || messages[2*i+1].Content != fmt.Sprintf("a%d", i) {
			t.Fatalf("ListMessages() pair %d = %q, %q; want q%d, a%d", i, messages[2*i].Content, messages[2*i+1].Content, i, i)
		}
	}

	tail, err := store.ListRecentMessages(ctx, userID, thread.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 3 || tail[0].Content != "a18" || tail[1].Content != "q19" || tail[2].Content != "a19" {
		t.Fatalf("ListRecentMessages(3) = %v, want the last three in order", []string{tail[0].Content, tail[1].Content, tail[2].Content})
	}
}

// UpdateThread was a read-then-write of the whole row: two concurrent partial
// updates (a rename, a project move) could each write back a stale copy of
// the other's field. Each update now touches only the fields it was given,
// inside one transaction.
func TestStore_UpdateThreadConcurrentPartialUpdatesKeepBoth(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	project, err := store.CreateProject(ctx, userID, CreateProjectInput{Name: "P"})
	if err != nil {
		t.Fatalf("CreateProject() error: %v", err)
	}
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: "Start"})
	if err != nil {
		t.Fatalf("CreateThread() error: %v", err)
	}

	for i := range 25 {
		title := fmt.Sprintf("Title %d", i)
		var wantProject *string
		if i%2 == 0 {
			wantProject = &project.ID
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, _, err := store.UpdateThread(ctx, userID, thread.ID, UpdateThreadInput{Title: &title}); err != nil {
				t.Errorf("UpdateThread(title) error: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, _, err := store.UpdateThread(ctx, userID, thread.ID, UpdateThreadInput{ProjectID: ProjectIDUpdate{Set: true, Value: wantProject}}); err != nil {
				t.Errorf("UpdateThread(project) error: %v", err)
			}
		}()
		wg.Wait()

		got, _, err := store.GetThread(ctx, userID, thread.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Title != title {
			t.Fatalf("iteration %d: title = %q, want %q (rename lost to the project move)", i, got.Title, title)
		}
		if (got.ProjectID == nil) != (wantProject == nil) {
			t.Fatalf("iteration %d: project = %v, want %v (move lost to the rename)", i, got.ProjectID, wantProject)
		}
	}
}

func TestStore_ListRecentMessagesForThreadsKeepsPerThreadTailInOrder(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)
	a, _ := store.CreateThread(ctx, userID, CreateThreadInput{Title: "A"})
	b, _ := store.CreateThread(ctx, userID, CreateThreadInput{Title: "B"})
	for _, content := range []string{"a1", "a2", "a3"} {
		if _, err := store.AddMessage(ctx, userID, a.ID, RoleUser, content); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.AddMessage(ctx, userID, b.ID, RoleUser, "b1"); err != nil {
		t.Fatal(err)
	}

	tails, err := store.ListRecentMessagesForThreads(ctx, userID, []string{a.ID, b.ID, "missing"}, 2)
	if err != nil {
		t.Fatalf("ListRecentMessagesForThreads() error: %v", err)
	}
	if got := contents(tails[a.ID]); got != "a2,a3" {
		t.Fatalf("tail of A = %q, want the last two in order", got)
	}
	if got := contents(tails[b.ID]); got != "b1" {
		t.Fatalf("tail of B = %q, want b1", got)
	}
	if _, ok := tails["missing"]; ok {
		t.Fatal("an unknown thread id produced an entry")
	}
	empty, err := store.ListRecentMessagesForThreads(ctx, userID, nil, 2)
	if err != nil || len(empty) != 0 {
		t.Fatalf("no ids -> %v, %v; want an empty map", empty, err)
	}
}

func contents(messages []Message) string {
	parts := make([]string, 0, len(messages))
	for _, m := range messages {
		parts = append(parts, m.Content)
	}
	return strings.Join(parts, ",")
}
