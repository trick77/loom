package turn

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/rag"
	"github.com/trick77/loom/internal/sandbox"
	"github.com/trick77/ship/kit/sse"
)

func strp(s string) *string { return &s }

type sandboxFixture struct {
	srv    *Engine
	box    *fakeSandbox
	thread chat.Thread
	body   *httptest.ResponseRecorder
	stream Emitter
}

func newSandboxFixture(t *testing.T) sandboxFixture {
	t.Helper()
	usersDir := t.TempDir()
	write := func(rel, data string) {
		abs := filepath.Join(usersDir, testUser.ID, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("files/umsatz.csv", "kunde,umsatz\nA,10\n")
	write("files/other.csv", "secret")
	write("projects/p1/notes.md", "# notes")
	thread := chat.Thread{ID: "t1", ProjectID: strp("p1")}
	docs := &listDocuments{Docs: []rag.Document{
		{ID: "doc-aaaa1111", ThreadID: strp("t1"), Filename: "Umsatz Übersicht (2025).csv", VolumeRelpath: "files/umsatz.csv"},
		{ID: "doc-bbbb2222", ProjectID: strp("p1"), Filename: "notes.md", VolumeRelpath: "projects/p1/notes.md"},
		// Same user, another thread: never offered, never readable.
		{ID: "doc-cccc3333", ThreadID: strp("t2"), Filename: "other.csv", VolumeRelpath: "files/other.csv"},
		// Not a type the sandbox reads.
		{ID: "doc-dddd4444", ThreadID: strp("t1"), Filename: "report.pdf", VolumeRelpath: "files/report.pdf"},
		// Gone from the volume.
		{ID: "doc-eeee5555", ThreadID: strp("t1"), Filename: "stale.csv", VolumeRelpath: "files/stale.csv", Status: rag.StatusStale},
	}}
	box := &fakeSandbox{Enabled: true}
	rec := httptest.NewRecorder()
	stream, err := sse.Open(rec)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Engine{
		sandbox:   box,
		documents: docs,
		usersDir:  usersDir,
		usage:     stubUsageStore{},
		artifacts: fakeArtifactStore{},
	}
	return sandboxFixture{srv: srv, box: box, thread: thread, body: rec, stream: stream}
}

// turn is testUser's turn in thread, emitting to the fixture's stream, with
// run_python offered as the gate offers it while the sidecar is healthy.
func (f sandboxFixture) turn(thread chat.Thread) *Run {
	run := offeredRun(f.srv, thread, toolGate{category: "general", sandbox: true})
	run.stream = f.stream
	return run
}

func runCall(args string) llm.ToolCall {
	return llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: sandboxToolName, Arguments: args}}
}

func toolNames(tools []llm.Tool) map[string]bool {
	out := map[string]bool{}
	for _, tool := range tools {
		out[tool.Function.Name] = true
	}
	return out
}

func TestSandboxGuidanceListsOnlyInScopeInputs(t *testing.T) {
	f := newSandboxFixture(t)
	g := f.srv.sandboxGuidance(context.Background(), testUser.ID, f.thread, nil)
	if !strings.HasPrefix(g, sandboxGuidancePrompt) {
		t.Fatal("guidance must start with the rule")
	}
	notes := strings.Index(g, aliasNotes)
	umsatz := strings.Index(g, aliasUmsatz)
	if notes < 0 || umsatz < 0 || umsatz > notes {
		t.Fatalf("want the store's order (thread file, then project file):\n%s", g)
	}
	for _, never := range []string{"other.csv", "report.pdf", "stale.csv"} {
		if strings.Contains(g, never) {
			t.Fatalf("%s must not be offered:\n%s", never, g)
		}
	}
}

var (
	aliasUmsatz = sandboxAlias(rag.Document{ID: "doc-aaaa1111", Filename: "Umsatz Übersicht (2025).csv"})
	aliasNotes  = sandboxAlias(rag.Document{ID: "doc-bbbb2222", Filename: "notes.md"})
)

// An alias is a flat file name: a path in the upload's name never reaches it.
func TestSandboxAliasIsFlat(t *testing.T) {
	got := sandboxAlias(rag.Document{ID: "AbC-123_def", Filename: "a/../../etc.txt"})
	if strings.ContainsAny(got, "/\\") || strings.Contains(got, "..") || !strings.HasPrefix(got, "a_etc_") {
		t.Fatalf("sandboxAlias = %q", got)
	}
}

func TestRunSandboxToolPassesInputsAndPersistsOutputs(t *testing.T) {
	f := newSandboxFixture(t)
	pngOf := func(w, h int) []byte {
		var b bytes.Buffer
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		img.Set(0, 0, color.Black)
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	f.box.Result = sandbox.Result{
		Stdout: "Top: A 10\n",
		Files: []sandbox.File{
			{Name: "chart.png", Data: pngOf(4, 4)},
			{Name: "wide.png", Data: pngOf(maxSandboxImageSide+1, 1)},
			{Name: "top.csv", Data: []byte("kunde,umsatz\nA,10\n")},
			{Name: "fake.png", Data: []byte("<svg onload=alert(1)>")},
			{Name: "x.svg", Data: []byte("<svg/>")},
		},
	}
	out, created, handled := f.turn(f.thread).executeBuiltInTool(context.Background(), runCall(`{"code":"print(1)","files":["`+aliasUmsatz+`","/work/in/`+aliasNotes+`"]}`), nil)

	if !handled {
		t.Fatal("run_python not handled")
	}
	req := f.box.Got[0]
	if req.Code != "print(1)" || len(req.Files) != 2 || string(req.Files[0].Data) != "kunde,umsatz\nA,10\n" || req.Files[1].Name != aliasNotes {
		t.Fatalf("request %+v", req)
	}
	if len(created) != 2 || created[0].DisplayFilename != "chart.png" || created[1].DisplayFilename != "top.csv" {
		t.Fatalf("created %+v", created)
	}
	// The size reaches the card: a chart placed in the prose reserves its
	// box before it loads, the text below does not jump.
	if created[0].Width != 4 || created[0].Height != 4 {
		t.Fatalf("dimensions %+v", created)
	}
	for _, want := range []string{"exit_code: 0", "Top: A 10", "created artifact chart.png", "created artifact top.csv",
		"fake.png: not a valid PNG", "x.svg: file type not allowed", "wide.png: image 4001×1 px"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Count(f.body.Body.String(), "event: artifact") != 2 {
		t.Fatalf("want two artifact events:\n%s", f.body.Body.String())
	}
}

func TestRunSandboxToolRejectsOutOfScopeFiles(t *testing.T) {
	f := newSandboxFixture(t)
	out, _, _ := f.turn(f.thread).executeBuiltInTool(context.Background(), runCall(`{"code":"print(1)","files":["`+sandboxAlias(rag.Document{ID: "doc-cccc3333", Filename: "other.csv"})+`"]}`), nil)

	if !strings.HasPrefix(out, "tool failed: unknown input file") || strings.Contains(out[strings.Index(out, "Available"):], "other_") {
		t.Fatalf("output %q", out)
	}
	if !strings.Contains(out, aliasUmsatz) {
		t.Fatalf("the valid names must be listed: %q", out)
	}
	if len(f.box.Got) != 0 {
		t.Fatal("job ran with an unknown file")
	}
}

func TestRunSandboxToolReportsFailures(t *testing.T) {
	f := newSandboxFixture(t)
	f.box.Err = sandbox.ErrBusy
	out, created, _ := f.turn(f.thread).executeBuiltInTool(context.Background(), runCall(`{"code":"1"}`), nil)
	if !strings.HasPrefix(out, toolFailedPrefix) || !strings.Contains(out, "busy") || created != nil {
		t.Fatalf("output %q created %v", out, created)
	}
	// A failing program is a result, not a tool failure.
	f.box.Err = nil
	f.box.Result = sandbox.Result{ExitCode: 1, Stderr: "Traceback\nKeyError: 'Umsatz'\n"}
	out, _, _ = f.turn(f.thread).executeBuiltInTool(context.Background(), runCall(`{"code":"x"}`), nil)
	if strings.HasPrefix(out, toolFailedPrefix) || !strings.Contains(out, "exit_code: 1") || !strings.Contains(out, "KeyError: 'Umsatz'") {
		t.Fatalf("non-zero exit: %q", out)
	}
}

func TestTurnRunsPythonAndAnswers(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{{ID: "call_py", Type: "function", Function: llm.ToolCallFunction{
			Name: sandboxToolName, Arguments: `{"code":"print('strawberry'.count('r'))"}`,
		}}}},
		{Content: "There are 3."},
	}}
	box := &fakeSandbox{Enabled: true, Result: sandbox.Result{Stdout: "3\n"}}
	out := runStoredTurn(t, Config{
		LLM:       llmClient,
		Sandbox:   box,
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
	}, store, "How many r in strawberry?")

	if out.err != nil {
		t.Fatalf("turn failed: %v: %s", out.err, out.body)
	}
	if !strings.Contains(out.body, `"name":"run_python"`) || !strings.Contains(out.body, `exit_code: 0\nstdout:\n3`) {
		t.Fatalf("SSE body lacks the run:\n%s", out.body)
	}
	if store.AssistantContent != "There are 3." {
		t.Fatalf("answer %q", store.AssistantContent)
	}
	if !toolNames(llmClient.Tools[0])[sandboxToolName] {
		t.Fatal("run_python not offered to the model")
	}
	if !strings.Contains(llmClient.Histories[0][0].Content, sandboxGuidancePrompt) {
		t.Fatal("guidance missing from the system prompt")
	}
	if len(box.Got) != 1 || box.Got[0].Code != "print('strawberry'.count('r'))" {
		t.Fatalf("sandbox requests %+v", box.Got)
	}
}
