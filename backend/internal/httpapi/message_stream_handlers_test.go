package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/imagegen"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/turn/turntest"
	"github.com/trick77/ship/kit/waittest"
)

// Waits on an event that must not depend on a held call. The held call gives
// up on its own after turn's 30s gate timeout, and a longer wait would take
// the event it then lets through for a pass.
const heldGateWait = 20 * time.Second

func TestStreamMessageEmitsDeltasAndPersistsAssistant(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    fakeChatClient{Title: "# Albert Einstein 🧠⚛️ The legendary physicist"},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"event: user_message",
		"event: assistant_delta",
		`data: {"content":"Hel"}`,
		"event: assistant_message",
		"event: thread",
		`"title":"Albert Einstein The legendary physicist"`,
		"event: done",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE body missing %q:\n%s", want, body)
		}
	}
	// The title is generated from the answer, so its thread event necessarily
	// lands after the answer has streamed. Until then the sidebar shows the title
	// the thread was created with.
	threadEvent := strings.Index(body, "event: thread")
	assistantDelta := strings.Index(body, "event: assistant_delta")
	if threadEvent < 0 || assistantDelta < 0 || threadEvent < assistantDelta {
		t.Fatalf("thread title event index = %d, assistant delta index = %d, want title after assistant response:\n%s", threadEvent, assistantDelta, body)
	}
	if store.AssistantContent != "Hello" {
		t.Fatalf("assistantContent = %q, want Hello", store.AssistantContent)
	}
	if len(store.Messages) != 2 {
		t.Fatalf("persisted messages = %d, want 2", len(store.Messages))
	}
	if store.Messages[0].Role != chat.RoleUser || store.Messages[0].Content != "Hi" {
		t.Fatalf("first persisted message = %#v, want user Hi", store.Messages[0])
	}
	if store.Messages[1].Role != chat.RoleAssistant || store.Messages[1].Content != "Hello" {
		t.Fatalf("second persisted message = %#v, want assistant Hello", store.Messages[1])
	}
}

func TestStreamMessageTitlesFromTheAnswer(t *testing.T) {
	var seen string
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    fakeChatClient{Title: "Greeting", TitleAssistantSeen: &seen},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	// The whole point of titling after the answer: the model sees the reply, not
	// just the question. Production passed "" here for as long as titling ran up
	// front, which is how an English thread ended up with a Chinese title.
	if seen != "Hello" {
		t.Fatalf("title gate saw assistant message %q, want %q", seen, "Hello")
	}
}

// runThreadDeps wires a schedule store holding one schedule and a thread store
// holding thr_1, a not yet replied thread of that schedule's run.
func runThreadDeps(t *testing.T) (Deps, *fakeThreadStore) {
	t.Helper()
	f := newScheduleFixture(t)
	sch := newRunnerSchedule(t, f)
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Cinema scout", ScheduleID: &sch.ID},
	}
	deps := f.deps
	deps.Thread = store
	deps.LLM = fakeChatClient{Title: "Rain forecast"}
	return deps, store
}

// The first reply in a run's thread names it from the user's ask, like a new
// thread's first message.
func TestStreamMessageNamesARunThreadOnTheFirstReply(t *testing.T) {
	deps, store := runThreadDeps(t)
	srv := newAuthenticatedServer(t, deps)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"will it rain?"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: thread") || !strings.Contains(body, `"title":"Rain forecast"`) {
		t.Fatalf("SSE body missing the generated title:\n%s", body)
	}
	if store.Thread.Title != "Rain forecast" {
		t.Fatalf("stored title = %q, want Rain forecast", store.Thread.Title)
	}
}

// The first sweep line comes from the question, not the reasoning, so it can
// go out while the pre-answer gates are still running: the classifier is held
// until the working title has been read off the stream.
func TestStreamMessageSendsWorkingTitleWhileGatesRun(t *testing.T) {
	classifyGate := make(chan struct{})
	var release sync.Once
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Is 1001 prime?"}}
	srv := httptest.NewServer(newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    fakeChatClient{WorkingTitle: "Checking whether 1001 is prime", ClassifyGate: classifyGate},
	}))
	t.Cleanup(srv.Close)
	// After srv.Close in registration order, so it runs first: Close waits on
	// the handler, which waits on the held classifier.
	t.Cleanup(func() { release.Do(func() { close(classifyGate) }) })
	req := authenticatedRequest(http.MethodPost, srv.URL+"/api/threads/thr_1/messages:stream", `{"content":"Is 1001 prime?"}`)
	req.RequestURI = ""
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	got := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			if scanner.Text() == "event: assistant_working_title" && scanner.Scan() {
				got <- scanner.Text()
				for scanner.Scan() {
				}
				return
			}
		}
		got <- ""
	}()
	select {
	case data := <-got:
		if data != `data: {"title":"Checking whether 1001 is prime"}` {
			t.Fatalf("working title event data = %q", data)
		}
	case <-time.After(heldGateWait):
		t.Fatal("working title held back behind the pre-answer gates")
	}
}

func TestStreamMessageEmitsAndPersistsReasoningTitle(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing"},
	}
	streamText := "Answer."
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM: fakeChatClient{
			StreamText:     &streamText,
			ReasoningText:  "The user wants the latest sources, so I will search.",
			ReasoningTitle: "Searching current sources",
		},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: assistant_reasoning_title") {
		t.Fatalf("body missing assistant_reasoning_title:\n%s", body)
	}
	if !strings.Contains(body, `"id":"reasoning-1"`) || !strings.Contains(body, `"title":"Searching current sources"`) {
		t.Fatalf("title event payload wrong:\n%s", body)
	}
	// The title event must precede assistant_message so the live label settles in order.
	if strings.Index(body, "event: assistant_reasoning_title") > strings.Index(body, "event: assistant_message") {
		t.Fatalf("title event came after assistant_message:\n%s", body)
	}
	if len(store.Messages) == 0 {
		t.Fatal("no messages persisted")
	}
	last := store.Messages[len(store.Messages)-1]
	if !strings.Contains(string(last.ActivityTrace), `"title":"Searching current sources"`) {
		t.Fatalf("persisted activity trace missing title: %s", last.ActivityTrace)
	}
}

// A document tool's file, from the docgen sidecar, becomes an artifact the
// stream announces.
func TestStreamMessageKeepsDocumentToolArtifact(t *testing.T) {
	db := newUserDB(t)
	threadStore := chat.NewStore(db)
	artifactStore := artifact.NewStore(db)
	user := testUser
	thread, err := threadStore.CreateThread(context.Background(), user.ID, chat.CreateThreadInput{Title: "Artifacts"})
	if err != nil {
		t.Fatal(err)
	}

	llmClient := &fakeToolChatClient{
		Results: []llm.StreamResult{
			{
				Content: "",
				ToolCalls: []llm.ToolCall{{
					ID:   "call_1",
					Type: "function",
					Function: llm.ToolCallFunction{
						Name:      turntest.DocgenTool("create_text_file"),
						Arguments: `{"filename":"notes.md","extension":"md","content":"# Notes"}`,
					},
				}},
			},
			{Content: "Created notes.md."},
		},
		// A writing turn is offered the file tools the model calls.
		ClassifyResult: string(classifier.WritingEditing),
	}
	server := newAuthenticatedServer(t, Deps{
		Thread:    threadStore,
		Artifacts: artifactStore,
		MCP:       turntest.DocgenService(t),
		UsersDir:  t.TempDir(),
		LLM:       llmClient,
	})

	req := authenticatedRequest(http.MethodPost, "/api/threads/"+thread.ID+"/messages:stream", `{"content":"make a markdown file"}`)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "event: artifact") {
		t.Fatalf("stream missing artifact event:\n%s", rec.Body.String())
	}

	messages, found, err := threadStore.ListMessages(context.Background(), user.ID, thread.ID)
	if err != nil || !found {
		t.Fatalf("ListMessages() found=%v err=%v", found, err)
	}
	var assistant chat.Message
	for _, message := range messages {
		if message.Role == chat.RoleAssistant {
			assistant = message
			break
		}
	}
	if !strings.Contains(string(assistant.Artifacts), "notes.md") {
		t.Fatalf("assistant artifacts = %s", assistant.Artifacts)
	}
}

// A stop after the image exists but before the final prose starts must still
// persist the turn with its artifact, not drop the paid-for image from the
// transcript.
func TestStreamMessagePersistsImageWhenFinalResponseIsCanceled(t *testing.T) {
	db := newUserDB(t)
	threadStore := chat.NewStore(db)
	user := testUser
	thread, err := threadStore.CreateThread(context.Background(), user.ID, chat.CreateThreadInput{Title: "Images"})
	if err != nil {
		t.Fatal(err)
	}
	llmClient := &fakeToolChatClient{
		ImageIntent: llm.ImageIntent{Action: llm.ImageIntentCreate},
		Results: []llm.StreamResult{{
			ToolCalls: []llm.ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: llm.ToolCallFunction{
					Name:      imageToolName,
					Arguments: `{"prompt":"a small robot","filename":"robot","width":512,"height":512,"output_format":"png"}`,
				},
			}},
		}},
		PlainErr: context.Canceled,
	}
	server := newAuthenticatedServer(t, Deps{
		Thread:    threadStore,
		Artifacts: artifact.NewStore(db),
		MCP:       imageTools(t, fakeImageProvider{}),
		UsersDir:  t.TempDir(),
		LLM:       llmClient,
	})

	req := authenticatedRequest(http.MethodPost, "/api/threads/"+thread.ID+"/messages:stream", `{"content":"make an image"}`)
	server.ServeHTTP(httptest.NewRecorder(), req)

	messages, _, err := threadStore.ListMessages(context.Background(), user.ID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	var assistant chat.Message
	for _, message := range messages {
		if message.Role == chat.RoleAssistant {
			assistant = message
		}
	}
	if !bytes.Contains(assistant.Artifacts, []byte("image/png")) {
		t.Fatalf("assistant not persisted with its image after cancel: messages=%d artifacts=%s", len(messages), assistant.Artifacts)
	}
}

func TestStreamMessageGeneratesAtMostOneImagePerTurn(t *testing.T) {
	db := newUserDB(t)
	threadStore := chat.NewStore(db)
	artifactStore := artifact.NewStore(db)
	user := testUser
	thread, err := threadStore.CreateThread(context.Background(), user.ID, chat.CreateThreadInput{Title: "Work"})
	if err != nil {
		t.Fatal(err)
	}

	// One round emits two generate_image calls; a second round ends the loop with
	// plain text. The cap must run only the first call regardless of format.
	llmClient := &fakeToolChatClient{
		Results: []llm.StreamResult{
			{ToolCalls: []llm.ToolCall{
				{ID: "call_1", Type: "function", Function: llm.ToolCallFunction{
					Name:      imageToolName,
					Arguments: `{"prompt":"a robot","filename":"robot","width":512,"height":512,"output_format":"png"}`,
				}},
				{ID: "call_2", Type: "function", Function: llm.ToolCallFunction{
					Name:      imageToolName,
					Arguments: `{"prompt":"a cat","filename":"cat","width":512,"height":512,"output_format":"jpeg"}`,
				}},
			}},
			{Content: "Here is your image."},
		},
	}
	server := newAuthenticatedServer(t, Deps{
		Thread:    threadStore,
		Artifacts: artifactStore,
		MCP:       imageTools(t, fakeImageProvider{}),
		UsersDir:  t.TempDir(),
		LLM:       llmClient,
	})

	// The prompt avoids image-creation keywords so the request takes the default
	// tool loop (where the per-turn cap lives), not the required-image path that
	// already forces exactly one call.
	req := authenticatedRequest(http.MethodPost, "/api/threads/"+thread.ID+"/messages:stream", `{"content":"please help me finish this"}`)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if got := strings.Count(body, "event: artifact"); got != 1 {
		t.Fatalf("artifact events = %d, want exactly 1:\n%s", got, body)
	}
	if !strings.Contains(body, "Only one image can be generated per turn") {
		t.Fatalf("stream missing per-turn skip notice:\n%s", body)
	}

	messages, found, err := threadStore.ListMessages(context.Background(), user.ID, thread.ID)
	if err != nil || !found {
		t.Fatalf("ListMessages() found=%v err=%v", found, err)
	}
	var assistant chat.Message
	for _, message := range messages {
		if message.Role == chat.RoleAssistant {
			assistant = message
		}
	}
	var persisted []map[string]any
	if err := json.Unmarshal(assistant.Artifacts, &persisted); err != nil {
		t.Fatalf("unmarshal artifacts: %v", err)
	}
	if len(persisted) != 1 {
		t.Fatalf("persisted artifacts = %d, want 1: %s", len(persisted), assistant.Artifacts)
	}
}

func TestStreamMessageGeneratesFromUserTextWhenCompilerRefuses(t *testing.T) {
	llmClient := &fakeToolChatClient{
		ImageIntent: llm.ImageIntent{Action: llm.ImageIntentCreate},
		Results:     []llm.StreamResult{{Content: "I am a text-based AI assistant and cannot generate images."}},
		Plain:       "Created the image.",
		TitleResult: "Glass City At Sunrise",
	}
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
	}
	provider := &recordingImageProvider{}
	server := newAuthenticatedServer(t, Deps{
		Thread:    store,
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
		LLM:       llmClient,
		// fetch rides along, so the compiler round shows it narrows to the image tool.
		MCP: imageToolsWithFetch(t, provider),
	})

	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"generate an image of a glass city at sunrise"}`)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)

	body := rec.Body.String()
	// The compiler refused, so the image is generated from the user's own words
	// rather than the turn ending with nothing to show.
	if !strings.Contains(body, "event: artifact") {
		t.Fatalf("SSE body missing fallback image artifact:\n%s", body)
	}
	if got := provider.request.Prompt; got != "generate an image of a glass city at sunrise" {
		t.Fatalf("fallback prompt = %q, want the user's own message", got)
	}
	// No filename is sent, leaving the provider to derive one from the prompt with
	// a character set the artifact store can keep.
	if got := provider.request.Filename; got != "" {
		t.Fatalf("fallback filename = %q, want none", got)
	}
	// The fallback leaves through the normal answered-turn path, so the thread is
	// still named — a refusal must not cost the turn its title.
	if store.Thread.Title != "Glass City At Sunrise" {
		t.Fatalf("thread title = %q, want the generated title", store.Thread.Title)
	}
	if len(llmClient.Tools) == 0 {
		t.Fatal("no tool round was run")
	}
	offeredTools := llmClient.Tools[0]
	if len(offeredTools) != 1 || offeredTools[0].Function.Name != imageToolName {
		t.Fatalf("offered tools = %#v, want only %s", offeredTools, imageToolName)
	}
	if len(llmClient.Histories) == 0 {
		t.Fatal("LLM history was not captured")
	}
	foundDirective := false
	for _, message := range llmClient.Histories[0] {
		if message.Role == "system" &&
			strings.Contains(message.Content, "Your only job is to call the image generation tool you are given exactly once") &&
			strings.Contains(message.Content, "Do not refuse for being text-based") {
			foundDirective = true
		}
	}
	if !foundDirective {
		t.Fatalf("history missing forced image compiler directive: %#v", llmClient.Histories[0])
	}
}

func TestStreamMessageAddsImageAttachmentsToLLMHistory(t *testing.T) {
	usersDir := t.TempDir()
	imageRel := filepath.ToSlash(filepath.Join("files", "screenshot.png"))
	imageAbs := filepath.Join(usersDir, testUser.ID, filepath.FromSlash(imageRel))
	if err := os.MkdirAll(filepath.Dir(imageAbs), 0o700); err != nil {
		t.Fatalf("mkdir image dir: %v", err)
	}
	imageBytes := []byte("fake-png")
	if err := os.WriteFile(imageAbs, imageBytes, 0o600); err != nil {
		t.Fatalf("write image: %v", err)
	}
	var history []llm.Message
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Images"},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		Artifacts: fakeArtifactStore{Artifacts: []artifact.Artifact{{
			ID:              "art_image",
			UserID:          testUser.ID,
			ThreadID:        "thr_1",
			DisplayFilename: "screenshot.png",
			VolumeRelPath:   imageRel,
			MIMEType:        "image/png",
			SizeBytes:       int64(len(imageBytes)),
		}}},
		UsersDir: usersDir,
		LLM:      fakeChatClient{History: &history},
	})
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"What is this?","imageAttachmentIds":["art_image"]}`)
	rec := httptest.NewRecorder()

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body:\n%s", rec.Code, rec.Body.String())
	}
	if len(history) == 0 {
		t.Fatal("LLM history was not captured")
	}
	last := history[len(history)-1]
	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imageBytes)
	if last.Role != "user" || last.Content != "" || len(last.ContentParts) != 2 || last.ContentParts[0].ImageURL == nil || last.ContentParts[0].ImageURL.URL != wantURL || last.ContentParts[1].Text != "What is this?" {
		t.Fatalf("last history message = %#v, want image data URL and text content parts", last)
	}
}

// recordingImageProvider is fakeImageProvider that keeps the request it was
// given, so a test can assert what the fallback actually asked the provider for.
type recordingImageProvider struct {
	request imagegen.GenerateRequest
}

func (p *recordingImageProvider) Generate(ctx context.Context, req imagegen.GenerateRequest) (imagegen.GenerateResult, error) {
	p.request = req
	return fakeImageProvider{}.Generate(ctx, req)
}

func derefInt(value *int) int {
	if value == nil {
		return 0
	}
	return *value
}

// The persisted stats must include the background helper calls — the reasoning
// abstract and the thread title — not just the answer turn.
func TestStreamMessageAggregatesHelperTokenUsage(t *testing.T) {
	store := &fakeThreadStore{
		// Default title so the thread-title helper call fires this turn.
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
	}
	recorder := &recordingUsageStore{}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		Usage:  recorder,
		LLM: fakeChatClient{
			Title:          "Fresh title",
			ReasoningTitle: "Explaining things",
			ReasoningText:  "Let me think about this.",
			Usage: llm.TokenUsage{
				PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10,
				PromptTokensDetails:    llm.PromptTokenDetails{CachedTokens: 5},
				CompletionTokenDetails: llm.CompletionTokenDetails{ReasoningTokens: 2},
			},
			// Reasoning-title call runs with thinking disabled: cost is almost all
			// prompt (it re-sends the whole reasoning), no reasoning tokens.
			ReasoningTitleUsage: llm.TokenUsage{PromptTokens: 100, CompletionTokens: 1, TotalTokens: 101},
			TitleUsage:          llm.TokenUsage{PromptTokens: 20, CompletionTokens: 4, TotalTokens: 24},
			Cost:                1000,
			ReasoningTitleCost:  100,
			TitleCost:           10,
		},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	if len(store.Messages) != 2 {
		t.Fatalf("persisted messages = %d, want 2", len(store.Messages))
	}
	assistant := store.Messages[1]
	// Every call of the turn is on the message's cost, the thread title too:
	// it runs after the message is written and is added onto it afterwards, so
	// the thread's Σ counts it.
	if assistant.CostNanoUSD == nil || *assistant.CostNanoUSD != 1110 {
		t.Fatalf("message CostNanoUSD = %v, want 1110 (answer, reasoning title and thread title)", assistant.CostNanoUSD)
	}
	// 7+100 prompt, 3+1 completion, 10+101 total: the answer turn plus the
	// reasoning-title helper, which runs during the stream. The thread-title
	// helper is NOT here — it runs after the assistant message is persisted, so
	// that a slow title endpoint can never hold a streamed answer unpersisted.
	// Its tokens are asserted against the lifetime rollup below instead.
	//
	// The accumulator sums cached/reasoning detail fields too; here only the
	// answer turn sets them in the fakes (the helpers leave them 0), so the totals
	// stay 5 and 2 — this is the test data, not a code limitation.
	for _, c := range []struct {
		name string
		got  int
		want int
	}{
		{"PromptTokens", derefInt(assistant.PromptTokens), 107},
		{"CompletionTokens", derefInt(assistant.CompletionTokens), 4},
		{"TotalTokens", derefInt(assistant.TotalTokens), 111},
		{"CachedTokens", derefInt(assistant.CachedTokens), 5},
		{"ReasoningTokens", derefInt(assistant.ReasoningTokens), 2},
	} {
		if c.got != c.want {
			t.Fatalf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}

	// The lifetime rollup is read after titling, so it carries every helper:
	// 7+100+20 prompt, 3+1+4 completion, 10+101+24 total.
	if len(recorder.Deltas) != 1 {
		t.Fatalf("AddTokens calls = %d, want 1", len(recorder.Deltas))
	}
	delta := recorder.Deltas[0]
	for _, c := range []struct {
		name string
		got  int
		want int
	}{
		{"PromptTokens", delta.PromptTokens, 127},
		{"CompletionTokens", delta.CompletionTokens, 8},
		{"TotalTokens", delta.TotalTokens, 135},
	} {
		if c.got != c.want {
			t.Fatalf("lifetime %s = %d, want %d", c.name, c.got, c.want)
		}
	}
	if delta.CostNanoUSD != 1110 {
		t.Fatalf("lifetime CostNanoUSD = %d, want 1110 (answer, reasoning title and thread title)", delta.CostNanoUSD)
	}
	// The browser learns the settled figure live, before the stream ends: the
	// title ran after assistant_message went out.
	body := rec.Body.String()
	costEvent := "event: message_cost\ndata: {\"id\":\"msg_2\",\"costNanoUsd\":1110}"
	costAt, doneAt := strings.Index(body, costEvent), strings.Index(body, "event: done")
	if costAt == -1 || doneAt == -1 || costAt > doneAt {
		t.Fatalf("want %q before done, body:\n%s", costEvent, body)
	}
}

// A turn that fails before it has an answer still spent money: the rounds
// before the failure and the thread title. With no assistant message to carry
// it, the cost lands on the user message (the thread's Σ sums every message)
// and in the lifetime rollup.
func TestStreamMessageFailedTurnCostLandsOnTheUserMessage(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
	}
	recorder := &recordingUsageStore{}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		Usage:  recorder,
		LLM: fakeChatClient{
			Title:         "Fresh title",
			TitleCost:     10,
			StreamErr:     errors.New("upstream exploded"),
			StreamErrCost: 5,
		},
	})
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`))

	if len(store.Messages) != 1 {
		t.Fatalf("persisted messages = %d, want only the user message", len(store.Messages))
	}
	user := store.Messages[0]
	if user.CostNanoUSD == nil || *user.CostNanoUSD != 15 {
		t.Fatalf("user message CostNanoUSD = %v, want 15 (failed round and thread title)", user.CostNanoUSD)
	}
	var lifetime int64
	for _, d := range recorder.Deltas {
		lifetime += d.CostNanoUSD
	}
	if lifetime != 15 {
		t.Fatalf("lifetime cost = %d over %+v, want 15", lifetime, recorder.Deltas)
	}
	// The error goes out at once, not after the title call: when the upstream
	// is down the title fails too and would use up its whole timeout first.
	// The spend so far is reported just ahead of it (the client stops reading
	// at "error"); the title's cost reaches the message afterwards.
	body := rec.Body.String()
	costEvent := "event: message_cost\ndata: {\"id\":\"msg_1\",\"costNanoUsd\":5}"
	costAt, errorAt := strings.Index(body, costEvent), strings.Index(body, "event: error")
	titleAt := strings.Index(body, "Fresh title")
	if costAt == -1 || errorAt == -1 || costAt > errorAt {
		t.Fatalf("want %q before error, body:\n%s", costEvent, body)
	}
	if titleAt != -1 && titleAt < errorAt {
		t.Fatalf("thread title was sent before the error event, body:\n%s", body)
	}
}

func TestStreamMessagePersistsAssistantAfterClientContextCancel(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
	}
	var cancel context.CancelFunc
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM: fakeChatClient{AfterStream: func() {
			cancel()
		}},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)
	ctx, cancelRequest := context.WithCancel(req.Context())
	cancel = cancelRequest
	req = req.WithContext(ctx)

	srv.ServeHTTP(rec, req)

	if store.AssistantContent != "Hello" {
		t.Fatalf("assistantContent = %q, want Hello", store.AssistantContent)
	}
	if store.AssistantContextErr != nil {
		t.Fatalf("assistant AddMessage context error = %v, want nil", store.AssistantContextErr)
	}
}

func TestStopStreamMessageCancelsActiveAssistantTurn(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
	}
	llmClient := &blockingChatClient{
		started:        make(chan struct{}),
		done:           make(chan struct{}),
		partialContent: "Partial answer",
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    llmClient,
	})

	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()
	streamDone := make(chan struct{})
	go func() {
		defer close(streamDone)
		rec := httptest.NewRecorder()
		req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`).WithContext(streamCtx)
		srv.ServeHTTP(rec, req)
	}()

	waittest.Done(t, "stream reaching the llm client", llmClient.started)

	stopRec := httptest.NewRecorder()
	stopReq := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stop", "")
	srv.ServeHTTP(stopRec, stopReq)
	if stopRec.Code != http.StatusNoContent {
		cancelStream()
		t.Fatalf("status = %d, want 204: %s", stopRec.Code, stopRec.Body.String())
	}

	waittest.Done(t, "stop canceling the llm context", llmClient.done)
	if !errors.Is(llmClient.cancelCause, errStreamStopRequested) {
		t.Fatalf("cancel cause = %v, want %v", llmClient.cancelCause, errStreamStopRequested)
	}
	waittest.Done(t, "stream handler returning after stop", streamDone)
	if store.AssistantContent != "Partial answer" {
		t.Fatalf("assistantContent = %q, want partial answer", store.AssistantContent)
	}
}

func TestActiveStreamRegistryCancelsPreviousStreamWithSupersededCause(t *testing.T) {
	var registry activeStreamRegistry
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	unregisterFirst := registry.register("user_1", "thr_1", "", cancel, nil)
	defer unregisterFirst()
	unregisterSecond := registry.register("user_1", "thr_1", "", func(error) {}, nil)
	defer unregisterSecond()

	if !errors.Is(context.Cause(ctx), errStreamSuperseded) {
		t.Fatalf("cancel cause = %v, want %v", context.Cause(ctx), errStreamSuperseded)
	}
}

func TestStreamMessageRejectsEmptyAssistantResponse(t *testing.T) {
	empty := ""
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    fakeChatClient{StreamText: &empty},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	body := rec.Body.String()
	if !strings.Contains(body, `"error":"empty assistant response"`) {
		t.Fatalf("SSE body missing empty response error:\n%s", body)
	}
	if len(store.Messages) != 1 || store.Messages[0].Role != chat.RoleUser {
		t.Fatalf("persisted messages = %#v, want only user message", store.Messages)
	}
}

func TestStreamMessageBuildsResponseLanguageHistory(t *testing.T) {
	var history []llm.Message
	store := &fakeThreadStore{
		Thread:   chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
		Messages: []chat.Message{{ID: "old_1", ThreadID: "thr_1", Role: chat.RoleAssistant, Content: "Earlier answer"}},
	}
	user := testUser
	user.ResponseLanguage = "de"
	srv := newAuthenticatedServerForUser(t, user, Deps{
		Thread: store,
		LLM:    fakeChatClient{History: &history},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Neue Frage"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(history) != 3 {
		t.Fatalf("history len = %d, want 3: %#v", len(history), history)
	}
	if !strings.Contains(history[0].Content, "Answer in German. If the user asks for a different language") {
		t.Fatalf("system prompt = %q, want response-language directive", history[0].Content)
	}
	if history[1].Role != "assistant" || history[1].Content != "Earlier answer" {
		t.Fatalf("prior message = %#v", history[1])
	}
	if history[2].Role != "user" || history[2].Content != "Neue Frage" {
		t.Fatalf("new user message = %#v", history[2])
	}
}

func TestStreamMessageReturns503WhenLLMDependencyMissing(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle},
	}
	srv := newAuthenticatedServer(t, Deps{Thread: store})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"error":"llm is not configured"`) {
		t.Fatalf("body = %q, want llm configuration error", rec.Body.String())
	}
}

func TestStreamMessageExecutesToolCallAndResumesAssistantStream(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
	}
	llmClient := &fakeToolChatClient{
		Results: []llm.StreamResult{
			{
				ReasoningContent: "I should search first.",
				ToolCalls: []llm.ToolCall{{
					ID:   "call_1",
					Type: "function",
					Function: llm.ToolCallFunction{
						Name:      "search__web",
						Arguments: `{"q":"lume"}`,
					},
				}},
			},
			{Content: "I found Lume."},
		},
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    llmClient,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{
				Type: "function",
				Function: llm.ToolFunction{
					Name:        "search__web",
					Description: "Search the web",
					Parameters:  map[string]any{"type": "object"},
				},
			}},
			Result: "search result",
		},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Search Lume"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"event: tool_pending",
		"event: tool_call",
		`"name":"search__web"`,
		"event: tool_result",
		`"content":"search result"`,
		"event: assistant_delta",
		`data: {"content":"I found Lume."}`,
		"event: assistant_message",
		"event: done",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("SSE body missing %q:\n%s", want, body)
		}
	}
	if pending, call := strings.Index(body, "event: tool_pending"), strings.Index(body, "event: tool_call"); pending == -1 || pending > call {
		t.Fatalf("tool_pending should precede tool_call: pending=%d call=%d\n%s", pending, call, body)
	}
	if store.AssistantContent != "I found Lume." {
		t.Fatalf("assistantContent = %q, want final answer", store.AssistantContent)
	}
	if len(llmClient.Histories) != 2 {
		t.Fatalf("stream calls = %d, want 2", len(llmClient.Histories))
	}
	lastHistory := llmClient.Histories[1]
	if len(lastHistory) < 3 {
		t.Fatalf("last history too short: %#v", lastHistory)
	}
	if got := lastHistory[len(lastHistory)-1]; got.Role != "tool" || got.ToolCallID != "call_1" || got.Content != "search result" {
		t.Fatalf("last history message = %#v, want tool result", got)
	}
	if got := lastHistory[len(lastHistory)-2]; got.Role != "assistant" || got.ReasoningContent != "" {
		t.Fatalf("assistant tool-call history = %#v, want reasoning omitted from provider history", got)
	}
	if len(store.Messages) < 2 {
		t.Fatalf("persisted messages = %#v, want assistant message", store.Messages)
	}
	trace := string(store.Messages[len(store.Messages)-1].ActivityTrace)
	for _, want := range []string{
		`"type":"reasoning"`,
		`"content":"I should search first."`,
		`"type":"tool"`,
		`"id":"call_1"`,
		`"name":"search__web"`,
		`"rawArguments":"{\"q\":\"lume\"}"`,
		`"rawOutput":"search result"`,
	} {
		if !strings.Contains(trace, want) {
			t.Fatalf("activity trace missing %q:\n%s", want, trace)
		}
	}
	if strings.Contains(trace, `"summary"`) {
		t.Fatalf("activity trace persisted backend summary, want raw trace only:\n%s", trace)
	}
}

func TestStreamMessageForcesFinalAnswerWhenModelStopsEmptyAfterTools(t *testing.T) {
	store := &fakeThreadStore{
		Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"},
	}
	// Round 1 runs a tool; round 2 returns nothing (no tool call, no content) —
	// the model gave up without answering. The loop must force a final answer.
	llmClient := &fakeToolChatClient{
		Results: []llm.StreamResult{
			{ToolCalls: []llm.ToolCall{{ID: "call_1", Function: llm.ToolCallFunction{Name: "search__web", Arguments: `{}`}}}},
			{},
		},
		Plain: "Final answer after the tool ran.",
	}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM:    llmClient,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "search__web"}}},
			Result:   "search result",
		},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Search Lume"}`)

	srv.ServeHTTP(rec, req)

	body := rec.Body.String()
	if strings.Contains(body, "empty assistant response") {
		t.Fatalf("SSE body returned empty response after the model stopped empty:\n%s", body)
	}
	if store.AssistantContent != "Final answer after the tool ran." {
		t.Fatalf("assistantContent = %q, want forced final answer", store.AssistantContent)
	}
	// The forced final turn is a clean, tool-free synthesis: it nudges the model to
	// write its answer from the gathered notes, and offers no tools.
	lastHistory := llmClient.Histories[len(llmClient.Histories)-1]
	nudged := false
	for _, msg := range lastHistory {
		if strings.Contains(msg.Content, "write your complete final answer") {
			nudged = true
		}
	}
	if !nudged {
		t.Fatalf("final turn history missing the synthesis directive: %#v", lastHistory)
	}
	lastTools := llmClient.Tools[len(llmClient.Tools)-1]
	if len(lastTools) != 0 {
		t.Fatalf("final turn tools = %#v, want none (tool-free synthesis)", lastTools)
	}
}

// On the first message of an image-generation thread, the category is stamped
// deterministically as image_generation, overriding (and skipping) the text
// classifier — even when the classifier would have returned something else.
func TestStreamMessageStampsImageGenerationCategory(t *testing.T) {
	db := newUserDB(t)
	threadStore := chat.NewStore(db)
	artifactStore := artifact.NewStore(db)
	user := testUser
	// DefaultThreadTitle so the first-message title+classify path runs.
	thread, err := threadStore.CreateThread(context.Background(), user.ID, chat.CreateThreadInput{Title: chat.DefaultThreadTitle})
	if err != nil {
		t.Fatal(err)
	}

	llmClient := &fakeToolChatClient{
		TitleResult: "Cat astronaut",
		// The image-intent gate routes this as a creation, which stamps the category.
		ImageIntent: llm.ImageIntent{Action: llm.ImageIntentCreate},
		// The classifier would say creative_writing; the override must win.
		ClassifyResult: string(classifier.CreativeWriting),
		Results: []llm.StreamResult{{
			ToolCalls: []llm.ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: llm.ToolCallFunction{
					Name:      imageToolName,
					Arguments: `{"prompt":"a cat astronaut","filename":"cat","width":512,"height":512,"output_format":"png"}`,
				},
			}},
		}},
		Plain: "Created cat.png.",
	}
	server := newAuthenticatedServer(t, Deps{
		Thread:    threadStore,
		Artifacts: artifactStore,
		MCP:       imageTools(t, fakeImageProvider{}),
		UsersDir:  t.TempDir(),
		LLM:       llmClient,
	})

	req := authenticatedRequest(http.MethodPost, "/api/threads/"+thread.ID+"/messages:stream", `{"content":"create an image of a cat astronaut"}`)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	if !strings.Contains(body, "event: artifact") || !strings.Contains(body, "image/png") {
		t.Fatalf("stream missing the image artifact event:\n%s", body)
	}
	messages, _, err := threadStore.ListMessages(context.Background(), user.ID, thread.ID)
	if err != nil {
		t.Fatal(err)
	}
	if last := messages[len(messages)-1]; last.Role != chat.RoleAssistant || !bytes.Contains(last.Artifacts, []byte("image/png")) {
		t.Fatalf("assistant artifacts = %s", last.Artifacts)
	}

	got, found, err := threadStore.GetThread(context.Background(), user.ID, thread.ID)
	if err != nil || !found {
		t.Fatalf("GetThread() found=%v err=%v", found, err)
	}
	if got.Category != string(classifier.ImageGeneration) {
		t.Fatalf("thread category = %q, want %q", got.Category, classifier.ImageGeneration)
	}
}

// Attachment validation must run before the user message is persisted and
// before the SSE stream opens: a rejected send is a plain 400 JSON response,
// never a JSON blob inside a committed event stream with an orphaned user turn.
func TestStreamMessageRejectsBadImageAttachmentsBeforePersisting(t *testing.T) {
	deleted := artifact.Artifact{ID: "art_gone", UserID: testUser.ID, MIMEType: "image/png", VolumeRelPath: "files/uploads/gone.png", Deleted: true}
	tests := []struct {
		name      string
		body      string
		artifacts []artifact.Artifact
	}{
		{"unknown id", `{"content":"Hi","imageAttachmentIds":["art_missing"]}`, nil},
		// The batch lookup returns soft-deleted rows for the transcript overlay;
		// they are not attachable and the 400 must not name the volume path.
		{"deleted", `{"content":"Hi","imageAttachmentIds":["art_gone"]}`, []artifact.Artifact{deleted}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Images"}}
			usersDir := t.TempDir()
			srv := newAuthenticatedServer(t, Deps{
				Thread:    store,
				Artifacts: fakeArtifactStore{Artifacts: tt.artifacts},
				UsersDir:  usersDir,
				LLM:       fakeChatClient{},
			})
			req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", tt.body)
			rec := httptest.NewRecorder()

			srv.ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body:\n%s", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			if strings.Contains(rec.Body.String(), "event:") {
				t.Fatalf("body carries SSE events:\n%s", rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), usersDir) {
				t.Fatalf("body leaks the volume path:\n%s", rec.Body.String())
			}
			if len(store.Messages) != 0 {
				t.Fatalf("persisted messages = %d, want 0", len(store.Messages))
			}
		})
	}
}

// A panic after the stream has opened cannot become a 500 (the 200 and the
// first events are already on the wire); the client must still get a
// terminal error event instead of a silently truncated stream.
func TestStreamMessageEmitsErrorEventOnPanic(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "T"}}
	srv := newAuthenticatedServer(t, Deps{Thread: store, LLM: fakeChatClient{StreamPanic: true}})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "event: user_message") {
		t.Fatalf("stream did not open: status %d body:\n%s", rec.Code, body)
	}
	if !strings.HasSuffix(strings.TrimSpace(body), "event: error\ndata: {\"error\":\"internal server error\"}") {
		t.Fatalf("stream did not end with an error event:\n%s", body)
	}
}

// Titling runs after the answer; a rename the user made while the answer was
// streaming is newer than the snapshot the turn started from and must win.
func TestStreamMessageKeepsRenameMadeDuringStream(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle}}
	srv := newAuthenticatedServer(t, Deps{
		Thread: store,
		LLM: fakeChatClient{
			Title:       "Generated",
			AfterStream: func() { store.Thread.Title = "Mine" },
		},
	})
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/thr_1/messages:stream", `{"content":"Hi"}`)

	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if store.Thread.Title != "Mine" {
		t.Fatalf("thread title = %q, want the rename kept", store.Thread.Title)
	}
	if strings.Contains(rec.Body.String(), `"title":"Generated"`) {
		t.Fatalf("stream announced the generated title over the rename:\n%s", rec.Body.String())
	}
}
