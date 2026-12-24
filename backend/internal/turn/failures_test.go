package turn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/rag"
	"github.com/trick77/loom/internal/sandbox"
	"github.com/trick77/loom/internal/turn/turntest"
	"github.com/trick77/ship/kit/sse"
)

// errStorage is what the failing fakes answer; storageErr is how a line
// carries it.
var errStorage = errors.New("disk I/O error")

const storageErr = `err="disk I/O error"`

// logLines is the log of a test whose code logs only on its own goroutine or
// on ones it has waited for.
type logLines struct{ bytes.Buffer }

func recordLogs(t *testing.T) *logLines {
	t.Helper()
	logs := &logLines{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

// want fails unless one line carries msg and every attr (key=value).
func (l *logLines) want(t *testing.T, msg string, attrs ...string) {
	t.Helper()
	for line := range strings.Lines(l.String()) {
		if strings.Contains(line, fmt.Sprintf("msg=%q", msg)) &&
			!slices.ContainsFunc(attrs, func(attr string) bool { return !strings.Contains(line, " "+attr) }) {
			return
		}
	}
	t.Errorf("no line %q with %v in:\n%s", msg, attrs, l.String())
}

// brokenThreads is a thread store that holds siblings of thr_1 and fails the
// methods named in broken.
type brokenThreads struct {
	*fakeThreadStore
	broken []string
}

func (s brokenThreads) err(method string) error {
	if slices.Contains(s.broken, method) {
		return errStorage
	}
	return nil
}

func (s brokenThreads) GetThread(ctx context.Context, userID, id string) (chat.Thread, bool, error) {
	if err := s.err("GetThread"); err != nil {
		return chat.Thread{}, false, err
	}
	return s.fakeThreadStore.GetThread(ctx, userID, id)
}

func (s brokenThreads) ListThreads(context.Context, string, chat.ListThreadsOptions) ([]chat.Thread, error) {
	return []chat.Thread{{ID: "thr_2", Title: "Hotels"}}, s.err("ListThreads")
}

func (s brokenThreads) ListRecentMessages(context.Context, string, string, int) ([]chat.Message, error) {
	if err := s.err("ListRecentMessages"); err != nil {
		return nil, err
	}
	return []chat.Message{{Role: chat.RoleUser, Content: "Which hotel?"}}, nil
}

func (s brokenThreads) ListRecentMessagesForThreads(ctx context.Context, userID string, ids []string, limit int) (map[string][]chat.Message, error) {
	if err := s.err("ListRecentMessagesForThreads"); err != nil {
		return nil, err
	}
	return s.fakeThreadStore.ListRecentMessagesForThreads(ctx, userID, ids, limit)
}

func (s brokenThreads) SearchMessages(context.Context, string, string, *string, string, int) ([]chat.MessageSearchHit, error) {
	return nil, s.err("SearchMessages")
}

func (s brokenThreads) SetThreadImageModelIfEmpty(ctx context.Context, userID, id, model string) (chat.Thread, bool, error) {
	if err := s.err("SetThreadImageModelIfEmpty"); err != nil {
		return chat.Thread{}, false, err
	}
	return s.fakeThreadStore.SetThreadImageModelIfEmpty(ctx, userID, id, model)
}

func (s brokenThreads) AddMessageCost(ctx context.Context, userID, id string, cost int64) (bool, error) {
	if err := s.err("AddMessageCost"); err != nil {
		return false, err
	}
	return s.fakeThreadStore.AddMessageCost(ctx, userID, id, cost)
}

func (s brokenThreads) AddMessageWithCitations(ctx context.Context, userID, threadID string, role chat.Role, content string, usage chat.MessageTokenUsage, artifacts, trace, citations, blocks json.RawMessage, readOutside bool) (chat.Message, error) {
	if err := s.err("AddMessageWithCitations"); err != nil {
		return chat.Message{}, err
	}
	return s.fakeThreadStore.AddMessageWithCitations(ctx, userID, threadID, role, content, usage, artifacts, trace, citations, blocks, readOutside)
}

// What a thread tool could not read the model is told as a failure, never as
// an empty history.
func TestThreadToolsReportWhatTheyCannotRead(t *testing.T) {
	inProject := chat.Thread{ID: "thr_1", ProjectID: strPtr("p1")}
	ctx := t.Context()
	for method, c := range map[string]struct {
		run   func(*Engine) string
		want  string
		log   string
		attrs []string
	}{
		"SearchMessages": {
			func(e *Engine) string {
				return e.conversationSearchDigest(ctx, testUser.ID, inProject, map[string]any{"query": "hotel"}, time.UTC)
			},
			"tool failed: search failed", "search failed", []string{"area=conversation_search"},
		},
		"GetThread": {
			func(e *Engine) string { return e.readThreadDigest(ctx, testUser.ID, "thr_2", time.UTC) },
			"tool failed: could not load that thread", "get thread failed", []string{"area=read_thread", "thread_id=thr_2"},
		},
		"ListThreads": {
			func(e *Engine) string { return e.projectThreadsDigest(ctx, testUser.ID, inProject, time.UTC) },
			"tool failed: could not list the project's threads", "list threads failed",
			[]string{"area=read_project_threads", "project_id=p1"},
		},
		// The batch is an optimisation: thread by thread still answers.
		"ListRecentMessagesForThreads": {
			func(e *Engine) string { return e.projectThreadsDigest(ctx, testUser.ID, inProject, time.UTC) },
			"Which hotel?", "batch list failed; loading per thread", []string{`area="project threads digest"`},
		},
		"ListRecentMessages": {
			func(e *Engine) string {
				return e.renderThreadDigest(ctx, testUser.ID, chat.Thread{ID: "thr_2"}, 4000, time.UTC)
			},
			"(could not load this thread's messages)", "list messages failed", []string{`area="thread digest"`, "thread_id=thr_2"},
		},
	} {
		t.Run(method, func(t *testing.T) {
			e := &Engine{thread: brokenThreads{&fakeThreadStore{}, []string{method}}, projectSummaryTokenBudget: 1000}
			logs := recordLogs(t)
			if out := c.run(e); !strings.Contains(out, c.want) {
				t.Errorf("output = %q, want %q", out, c.want)
			}
			logs.want(t, c.log, append(c.attrs, storageErr)...)
		})
	}
}

// brokenDocuments serves two documents of thread t1, "bad" and "good"; the
// methods named in broken fail, the per-document ones for "bad" only.
type brokenDocuments struct {
	inlineStub
	broken []string
}

func newBrokenDocuments(broken ...string) *brokenDocuments {
	doc := func(id string) rag.Document {
		return rag.Document{ID: id, Filename: id + ".md", ThreadID: strPtr("t1")}
	}
	return &brokenDocuments{broken: broken, inlineStub: inlineStub{
		docs:    map[string]rag.Document{"bad": doc("bad"), "good": doc("good")},
		texts:   map[string]string{"bad": "bad text", "good": "good text"},
		indexed: []rag.IndexedDoc{{ID: "bad", Filename: "bad.md", TokenCount: 10}, {ID: "good", Filename: "good.md", TokenCount: 10}},
	}}
}

func (d *brokenDocuments) Get(ctx context.Context, userID, id string) (rag.Document, bool, error) {
	if id == "bad" && slices.Contains(d.broken, "Get") {
		return rag.Document{}, false, errStorage
	}
	return d.inlineStub.Get(ctx, userID, id)
}

func (d *brokenDocuments) FullText(ctx context.Context, userID, id string) (string, error) {
	if id == "bad" && slices.Contains(d.broken, "FullText") {
		return "", errStorage
	}
	return d.inlineStub.FullText(ctx, userID, id)
}

func (d *brokenDocuments) IndexedDocsInScope(ctx context.Context, userID string, projectID, threadID *string) ([]rag.IndexedDoc, error) {
	if slices.Contains(d.broken, "IndexedDocsInScope") {
		return nil, errStorage
	}
	return d.inlineStub.IndexedDocsInScope(ctx, userID, projectID, threadID)
}

func (d *brokenDocuments) DocumentsInScope(context.Context, string, *string, *string, int) ([]rag.Document, error) {
	return nil, errStorage
}

// One document that cannot be read leaves the others in, numbered without a
// hole; a listing that fails leaves the turn without documents.
func TestDocumentsThatCannotBeReadAreLeftOut(t *testing.T) {
	thread := chat.Thread{ID: "t1"}
	ctx := t.Context()
	wantGoodOnly := func(t *testing.T, block string, citations []Citation) {
		t.Helper()
		if !strings.Contains(block, "[1] good.md\ngood text") || strings.Contains(block, "bad") {
			t.Errorf("block = %q, want the good document as [1] only", block)
		}
		if len(citations) != 1 || citations[0].DocumentID != "good" {
			t.Errorf("citations = %+v", citations)
		}
	}
	for method, msg := range map[string]string{
		"Get": "document attachment lookup failed", "FullText": "document attachment extraction failed",
	} {
		t.Run("attached "+method, func(t *testing.T) {
			logs := recordLogs(t)
			e := &Engine{documents: newBrokenDocuments(method)}
			block, _, citations := e.documentInlineContext(ctx, testUser.ID, thread, []string{"bad", "good"}, newDocIndexer())
			wantGoodOnly(t, block, citations)
			logs.want(t, msg, "document_id=bad", storageErr)
		})
	}
	t.Run("knowledge text", func(t *testing.T) {
		logs := recordLogs(t)
		e := &Engine{documents: newBrokenDocuments("FullText"), knowledgeInlineTokenBudget: 1000}
		block, inlined, citations, all := e.knowledgeInlineContext(ctx, testUser.ID, thread, nil, newDocIndexer())
		wantGoodOnly(t, block, citations)
		if inlined["bad"] || all {
			t.Errorf("inlined %v, all %v: retrieval would skip the unread document", inlined, all)
		}
		logs.want(t, "extraction failed", `area="knowledge inline"`, "document_id=bad", storageErr)
	})
	t.Run("knowledge list", func(t *testing.T) {
		logs := recordLogs(t)
		e := &Engine{documents: newBrokenDocuments("IndexedDocsInScope"), knowledgeInlineTokenBudget: 1000}
		if block, _, _, all := e.knowledgeInlineContext(ctx, testUser.ID, thread, nil, newDocIndexer()); block != "" || all {
			t.Errorf("block = %q, all %v: retrieval would be skipped", block, all)
		}
		logs.want(t, "list indexed docs failed", `area="knowledge inline"`, storageErr)
	})
	t.Run("sandbox list", func(t *testing.T) {
		logs := recordLogs(t)
		e := &Engine{documents: newBrokenDocuments()}
		if in := e.sandboxInputs(ctx, testUser.ID, thread, 10); in != nil {
			t.Errorf("inputs = %+v", in)
		}
		logs.want(t, "sandbox input listing failed", "thread_id=t1", storageErr)
	})
}

// brokenArtifacts fails the lookups named in broken.
type brokenArtifacts struct {
	fakeArtifactStore
	broken []string
}

func (a brokenArtifacts) Get(ctx context.Context, userID, id string) (artifact.Artifact, bool, error) {
	if slices.Contains(a.broken, "Get") {
		return artifact.Artifact{}, false, errStorage
	}
	return a.fakeArtifactStore.Get(ctx, userID, id)
}

func (a brokenArtifacts) GetMany(ctx context.Context, userID string, ids []string) (map[string]artifact.Artifact, error) {
	if slices.Contains(a.broken, "GetMany") {
		return nil, errStorage
	}
	return a.fakeArtifactStore.GetMany(ctx, userID, ids)
}

func (a brokenArtifacts) ListForThread(ctx context.Context, userID, threadID string) ([]artifact.Artifact, error) {
	if slices.Contains(a.broken, "ListForThread") {
		return nil, errStorage
	}
	return a.fakeArtifactStore.ListForThread(ctx, userID, threadID)
}

// What a message was sent with is recorded as far as it can be looked up: a
// lookup that fails must not fail the send.
func TestSentAttachmentsLeaveOutWhatCannotBeLookedUp(t *testing.T) {
	logs := recordLogs(t)
	e := &Engine{artifacts: brokenArtifacts{broken: []string{"GetMany"}}, documents: newBrokenDocuments("Get")}
	raw := e.ResolveSentAttachments(t.Context(), testUser.ID, chat.Thread{ID: "t1"}, []string{"art_1"}, []string{"bad", "good"}, nil)
	var got []chat.MessageAttachment
	if err := json.Unmarshal(raw, &got); err != nil || len(got) != 1 || got[0].DocumentID != "good" {
		t.Fatalf("attachments = %s, %v", raw, err)
	}
	logs.want(t, "sent image attachment lookup failed", storageErr)
	logs.want(t, "sent document attachment lookup failed", "document_id=bad", storageErr)
}

// The model reads that an image failed, but never where it lies on the
// volume: that stays in the log.
func TestViewImageFailures(t *testing.T) {
	look := func(e *Engine) string {
		return e.viewImageDigest(t.Context(), testUser.ID, chat.Thread{ID: "t1"}, map[string]any{"name": "hr.png", "question": "What is it?"})
	}
	hr := func(e *Engine) string { return filepath.Join(e.usersDir, testUser.ID, "outputs", "hr.png") }
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *Engine)
		want    string
		log     string
		attrs   []string
	}{
		"list": {
			func(_ *testing.T, e *Engine) { e.artifacts = brokenArtifacts{broken: []string{"ListForThread"}} },
			"tool failed: could not list this conversation's images", "list artifacts failed", []string{"area=view_image", "thread_id=t1", storageErr},
		},
		"path": {
			func(t *testing.T, e *Engine) {
				if err := os.Remove(hr(e)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(os.TempDir(), hr(e)); err != nil {
					t.Fatal(err)
				}
			},
			"tool failed: image path rejected", "image path rejected", []string{"artifact_id=a1", "err="},
		},
		"file": {
			func(t *testing.T, e *Engine) {
				if err := os.Remove(hr(e)); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(hr(e), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			"tool failed: image is unreadable", "image unreadable", []string{"artifact_id=a1", "err="},
		},
		"model": {
			func(_ *testing.T, e *Engine) { e.llm = &fakeToolChatClient{ImageAskErr: errStorage} },
			"tool failed: the image could not be looked at right now", "vision call failed",
			[]string{"area=view_image", "thread_id=t1", "artifact_id=a1", storageErr},
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := viewImageEngine(t, &fakeToolChatClient{ImageAnswer: "a chart"})
			c.breakIt(t, e)
			logs := recordLogs(t)
			if out := look(e); out != c.want {
				t.Errorf("output = %q, want %q", out, c.want)
			}
			logs.want(t, c.log, c.attrs...)
		})
	}
}

// unroutableClient has no working image gate.
type unroutableClient struct{ *fakeToolChatClient }

func (unroutableClient) ClassifyImageIntent(context.Context, string, bool, bool) (llm.ImageIntent, error) {
	return llm.ImageIntent{}, errStorage
}

func TestFailedImageGateRoutesAsText(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Pics"}}
	client := &fakeToolChatClient{Results: []llm.StreamResult{{Content: "In words."}}}
	logs := recordLogs(t)
	out := runStoredTurn(t, Config{
		MCP: turntest.ImageService(t, fakeImageProvider{}, "pro", ""), Artifacts: fakeArtifactStore{}, UsersDir: t.TempDir(),
		LLM: unroutableClient{client},
	}, store, "draw a fox")
	if out.err != nil || out.result.Content != "In words." || len(out.result.Artifacts) != 0 {
		t.Fatalf("turn = %+v, %v", out.result, out.err)
	}
	logs.want(t, "image-intent classification failed; routing as non-image", "thread_id=thr_1", storageErr)
}

// A follow-up edit whose source image cannot be loaded still draws, from the
// words alone.
func TestEditDrawsWithoutASourceItCannotLoad(t *testing.T) {
	for method, msg := range map[string]string{
		"GetMany": "auto-attach of prior image failed; continuing without source image",
		"Get":     "load edit source image failed; generating without source image",
	} {
		t.Run(method, func(t *testing.T) {
			usersDir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(usersDir, testUser.ID), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(usersDir, testUser.ID, "fox.png"), testPNG(t), 0o600); err != nil {
				t.Fatal(err)
			}
			provider := &countingImageProvider{}
			store := &fakeThreadStore{
				Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Pics"},
				Messages: []chat.Message{{ID: "m1", ThreadID: "thr_1", Role: chat.RoleAssistant, Content: "Done.",
					Artifacts: json.RawMessage(`[{"id":"art_1","mimeType":"image/png","generated":true,"model":"pro"}]`)}},
			}
			logs := recordLogs(t)
			out := runStoredTurn(t, Config{
				MCP: turntest.ImageService(t, provider, "pro", ""), UsersDir: usersDir,
				Artifacts: brokenArtifacts{broken: []string{method}, fakeArtifactStore: fakeArtifactStore{Artifacts: []artifact.Artifact{
					{ID: "art_1", UserID: testUser.ID, ThreadID: "thr_1", MIMEType: "image/png", VolumeRelPath: "fox.png"},
				}}},
				LLM: &fakeToolChatClient{
					ImageIntent: llm.ImageIntent{Action: llm.ImageIntentEdit},
					Results: []llm.StreamResult{
						{ToolCalls: []llm.ToolCall{imageCall("c1", `{"prompt":"the fox at dusk"}`)}},
						{Content: "Done."},
					},
				},
			}, store, "make it dusk")
			if out.err != nil || len(provider.requests) != 1 || len(provider.requests[0].InputImages) != 0 {
				t.Fatalf("requests = %+v, %v, want one without a source", provider.requests, out.err)
			}
			logs.want(t, msg, "thread_id=thr_1", "artifact_id=art_1", "err=")
		})
	}
}

// An image whose model cannot be locked is kept; the thread stays unlocked,
// so the next one may lock it.
func TestImageModelStaysUnlockedWhenItCannotBeStored(t *testing.T) {
	logs := recordLogs(t)
	run := &Run{e: &Engine{thread: brokenThreads{&fakeThreadStore{}, []string{"SetThreadImageModelIfEmpty"}}}, user: testUser, thread: chat.Thread{ID: "thr_1"}}
	run.lockImageModel(t.Context(), []artifact.Response{{Model: "pro"}})
	if run.thread.ImageModel != "" {
		t.Fatalf("locked on %q", run.thread.ImageModel)
	}
	logs.want(t, "image model not locked", "thread_id=thr_1", storageErr)
}

// brokenInbox fails its look or its hand-out.
type brokenInbox struct{ look, consume error }

func (i brokenInbox) HasQueued(context.Context) (bool, error) { return true, i.look }

func (i brokenInbox) Consume(context.Context) ([]chat.Message, error) { return nil, i.consume }

// A queued message that cannot be picked up waits for the follow-up turn. The
// turn is split only once its first part is stored.
func TestPickUpFailuresLeaveTheMessageQueued(t *testing.T) {
	for name, c := range map[string]struct {
		inbox  brokenInbox
		broken []string
		log    string
		split  bool
	}{
		"look":    {brokenInbox{look: errStorage}, nil, "check queued messages failed", false},
		"segment": {brokenInbox{}, []string{"AddMessageWithCitations"}, "persist turn segment failed", false},
		"consume": {brokenInbox{consume: errStorage}, nil, "consume queued messages failed", true},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			stream, err := sse.Open(rec)
			if err != nil {
				t.Fatal(err)
			}
			store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1"}}
			client := &fakeToolChatClient{}
			run := &Run{
				e: &Engine{thread: brokenThreads{store, c.broken}, llm: client}, user: testUser, thread: store.Thread, inbox: c.inbox, stream: stream,
				titles: NewReasoningTitleTracker(t.Context(), client, stream, llm.InferenceMetadata{}, "English"),
			}
			logs := recordLogs(t)
			got := run.pickUpQueued(t.Context(), []llm.Message{{Role: "user", Content: "Hi"}}, nil, &blockBuilder{}, nil, nil)
			if got.split != c.split || got.history != nil {
				t.Errorf("pick-up = %+v, want split %v and the history unchanged", got, c.split)
			}
			if stored := len(store.Messages) == 1; stored != c.split {
				t.Errorf("%d segments stored with split %v", len(store.Messages), c.split)
			}
			logs.want(t, c.log, "thread_id=thr_1", storageErr)
		})
	}
}

// A booking that failed is made up for by the next settle, once.
func TestCostIsBookedAgainAfterAFailure(t *testing.T) {
	store := &fakeThreadStore{Messages: []chat.Message{{ID: "msg_1"}}}
	threads := &brokenThreads{store, []string{"AddMessageCost"}}
	acc := llm.NewUsageAccumulator()
	llm.RecordCost(llm.WithUsageAccumulator(t.Context(), acc), 700, true)
	costs := (&Engine{thread: threads, usage: stubUsageStore{}}).NewCostSettler(testUser, "msg_1", acc)
	logs := recordLogs(t)

	costs.Settle(t.Context())
	logs.want(t, "book turn cost on thread failed", "message_id=msg_1", "cost_nano_usd=700", storageErr)
	if store.Messages[0].CostNanoUSD != nil {
		t.Fatalf("booked %d", *store.Messages[0].CostNanoUSD)
	}

	threads.broken = nil
	costs.Settle(t.Context())
	costs.Settle(t.Context())
	if cost := store.Messages[0].CostNanoUSD; cost == nil || *cost != 700 {
		t.Fatalf("booked %v, want 700", cost)
	}
}

// Without its record a file is no download: the model must not promise one.
func TestFilesThatCannotBeKeptAreReported(t *testing.T) {
	noRecords := fakeArtifactStore{CreateErr: errStorage}
	t.Run("tool image", func(t *testing.T) {
		client := &fakeToolChatClient{Results: []llm.StreamResult{
			{ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "pics__draw", Arguments: `{}`}}}},
			{Content: "Sorry."},
		}}
		logs := recordLogs(t)
		out := runStoredTurn(t, Config{
			LLM: client, Artifacts: noRecords, UsersDir: t.TempDir(),
			MCP: fakeMCPService{
				ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "pics__draw"}}},
				Images:   []mcp.Image{{Filename: "cat", MimeType: "image/png", Extension: "png", Data: testPNG(t)}},
			},
		}, &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Pics"}}, "draw a cat")
		if out.err != nil || strings.Contains(out.body, "event: artifact") {
			t.Fatalf("turn: %v\n%s", out.err, out.body)
		}
		if seen := client.Histories[1][len(client.Histories[1])-1].Content; !strings.HasPrefix(seen, toolFailedPrefix) {
			t.Fatalf("the model saw %q", seen)
		}
		logs.want(t, "tool artifact not stored", "tool=pics__draw", "thread_id=thr_1", "err=")
	})
	t.Run("run_python output", func(t *testing.T) {
		f := newSandboxFixture(t)
		f.srv.artifacts = noRecords
		f.box.Result = sandbox.Result{Files: []sandbox.File{{Name: "sums.csv", Data: []byte("a,b\n")}}}
		logs := recordLogs(t)
		out, created, _ := f.turn(f.thread).executeBuiltInTool(t.Context(), runCall(`{"code":"1"}`), nil)
		if len(created) != 0 || !strings.Contains(out, "could not be saved") {
			t.Fatalf("output %q, created %v", out, created)
		}
		logs.want(t, "sandbox output not persisted", "file=sums.csv", "err=")
	})
	t.Run("code in the answer", func(t *testing.T) {
		f := newSandboxFixture(t)
		f.srv.artifacts = noRecords
		logs := recordLogs(t)
		if created := f.turn(f.thread).extractCodeArtifacts(t.Context(), "```python\n"+bigCode(60)+"\n```", nil); len(created) != 0 {
			t.Fatalf("created %+v", created)
		}
		logs.want(t, "auto code artifact failed", "thread_id=t1", "file=", "err=")
	})
}

// A program never runs without a file it named.
func TestPythonDoesNotRunWithoutItsInput(t *testing.T) {
	f := newSandboxFixture(t)
	if err := os.Remove(filepath.Join(f.srv.usersDir, testUser.ID, "files", "umsatz.csv")); err != nil {
		t.Fatal(err)
	}
	logs := recordLogs(t)
	args, err := json.Marshal(map[string]any{"code": "1", "files": []string{aliasUmsatz}})
	if err != nil {
		t.Fatal(err)
	}
	out, _, _ := f.turn(f.thread).executeBuiltInTool(t.Context(), runCall(string(args)), nil)
	if !strings.HasPrefix(out, toolFailedPrefix) || len(f.box.Got) != 0 {
		t.Fatalf("output %q, %d jobs", out, len(f.box.Got))
	}
	logs.want(t, "sandbox input unreadable", "document_id=doc-aaaa1111", "err=")
}

func TestToolCallWithBrokenArgumentsIsRefused(t *testing.T) {
	e := &Engine{mcp: fakeMCPService{CallFunc: func(context.Context, string, map[string]any) (string, error) {
		t.Error("called with arguments nobody could read")
		return "", nil
	}}}
	logs := recordLogs(t)
	out := e.executeToolCall(t.Context(), testUser, llm.ToolCall{Function: llm.ToolCallFunction{Name: "search__web", Arguments: `{"q":`}}, 2, nil)
	if !strings.HasPrefix(out, "tool failed: invalid arguments: ") {
		t.Fatalf("output = %q", out)
	}
	logs.want(t, "tool call rejected, invalid arguments", "tool=search__web", "round=2", "err=")
}

// When the browser fails too, the model reads why the fetch failed.
func TestFailedFetchFallbackKeepsTheFetchError(t *testing.T) {
	for tool, msg := range map[string]string{
		obscuraNavigateToolName: "obscura fallback navigate failed",
		obscuraSnapshotToolName: "obscura fallback snapshot failed",
	} {
		t.Run(tool, func(t *testing.T) {
			e := &Engine{mcp: fakeMCPService{
				Available: map[string]bool{obscuraNavigateToolName: true, obscuraSnapshotToolName: true},
				CallFunc: func(_ context.Context, name string, _ map[string]any) (string, error) {
					switch name {
					case fetchToolName:
						return "", errFakeTool
					case tool:
						return "", errStorage
					}
					return "ok", nil
				},
			}}
			logs := recordLogs(t)
			out := e.executeToolCall(t.Context(), testUser, llm.ToolCall{Function: llm.ToolCallFunction{Name: fetchToolName, Arguments: `{"url":"https://example.com"}`}}, 0, newWebSourceRegistryAfter(0))
			if !strings.HasPrefix(out, toolFailedPrefix) || !strings.Contains(out, errFakeTool.Error()) {
				t.Fatalf("output = %q", out)
			}
			logs.want(t, msg, "url=https://example.com", storageErr)
		})
	}
}
