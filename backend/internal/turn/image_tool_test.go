package turn

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/imagegen"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/turn/turntest"
)

// countingImageProvider records every request the image service sent.
type countingImageProvider struct {
	mu       sync.Mutex
	requests []imagegen.GenerateRequest
}

func (p *countingImageProvider) Generate(ctx context.Context, req imagegen.GenerateRequest) (imagegen.GenerateResult, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	return turntest.ImageProvider{}.Generate(ctx, req)
}

func imageCall(id, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Type: "function", Function: llm.ToolCallFunction{Name: imageToolName, Arguments: args}}
}

// The image tool as offered never shows the arguments loom fills, and its
// shared definition is left as the server sent it.
func TestOfferedImageToolHidesLoomArgs(t *testing.T) {
	svc := turntest.ImageService(t, &countingImageProvider{}, "", "")
	e := &Engine{mcp: svc, artifacts: fakeArtifactStore{}, usersDir: t.TempDir()}
	var offered *llm.Tool
	for _, tool := range e.offeredMCPTools(testUser, toolGate{}) {
		if tool.Function.Name == imageToolName {
			offered = &tool
		}
	}
	if offered == nil {
		t.Fatal("image tool not offered")
	}
	props := offered.Function.Parameters["properties"].(map[string]any)
	for _, name := range imageLoomArgs {
		if _, ok := props[name]; ok {
			t.Errorf("offered schema shows %s", name)
		}
	}
	if _, ok := props["prompt"]; !ok {
		t.Error("offered schema lost prompt")
	}
	for _, tool := range svc.Tools() {
		if tool.Function.Name == imageToolName {
			if _, ok := tool.Function.Parameters["properties"].(map[string]any)[argModel]; !ok {
				t.Error("the shared definition lost the loom args")
			}
		}
	}
}

// The model cannot set what only loom sets: its own model or input image
// never reaches the server, even with no loom value to replace it.
func TestModelCannotSetLoomArgs(t *testing.T) {
	var sent map[string]any
	e := &Engine{mcp: fakeMCPService{CallFunc: func(_ context.Context, _ string, args map[string]any) (string, error) {
		sent = args
		return "", nil
	}}}
	e.runToolCallWith(context.Background(), imageCall("c1", `{"prompt":"x","model":"fal-ai/expensive","Model":"also","input_images":[{"data":"aGk="}]}`), map[string]any{argTextHeavy: false})
	if _, ok := sent[argModel]; ok {
		t.Errorf("model's own model reached the server: %v", sent)
	}
	if _, ok := sent["Model"]; ok {
		t.Errorf("a case variant slipped through (JSON decoders match it): %v", sent)
	}
	if _, ok := sent[argInputImages]; ok {
		t.Errorf("model's own input image reached the server: %v", sent)
	}
}

// An image turn routes only to an image tool this user may use and whose
// images can be kept.
func TestImageToolAvailable(t *testing.T) {
	image := []llm.Tool{{Function: llm.ToolFunction{Name: imageToolName}}}
	svc := fakeMCPService{ToolList: image, Available: map[string]bool{imageToolName: true}, Artifacts: map[string]bool{"imagegen": true}}
	if !(&Engine{mcp: svc, artifacts: fakeArtifactStore{}, usersDir: t.TempDir()}).imageToolAvailable(testUser.ID) {
		t.Error("artifact server not available")
	}
	svc.Users = map[string][]string{"imagegen": {"someone_else"}}
	if (&Engine{mcp: svc, artifacts: fakeArtifactStore{}, usersDir: t.TempDir()}).imageToolAvailable(testUser.ID) {
		t.Error("available to a user the server is closed to")
	}
}

// The first image locks the thread's model as the server reported it; the
// next image is sent with it. Typography work still goes to the typography
// model: the server lets text_heavy win over the lock.
func TestImageModelLockedAndEchoed(t *testing.T) {
	provider := &countingImageProvider{}
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Pics"}}
	cfg := Config{
		MCP:       turntest.ImageService(t, provider, "pro", "max"),
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
	}
	cfg.LLM = &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{imageCall("c1", `{"prompt":"a fox"}`)}},
		{Content: "Done."},
	}}
	if out := runStoredTurn(t, cfg, store, "draw a fox"); out.err != nil {
		t.Fatal(out.err)
	}
	if store.Thread.ImageModel != "pro" {
		t.Fatalf("locked model = %q, want pro", store.Thread.ImageModel)
	}
	// The kept image is marked as the image tool's: the next edit's source.
	if got := latestImageArtifactID(store.Messages); got == "" || !strings.Contains(string(store.Messages[len(store.Messages)-1].Artifacts), `"generated":true`) {
		t.Fatalf("kept image not marked generated: %s", store.Messages[len(store.Messages)-1].Artifacts)
	}
	cfg.LLM = &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{imageCall("c2", `{"prompt":"the fox at dusk"}`)}},
		{Content: "Done."},
	}}
	if out := runStoredTurn(t, cfg, store, "now at dusk"); out.err != nil {
		t.Fatal(out.err)
	}
	if len(provider.requests) != 2 || provider.requests[1].Model != "pro" {
		t.Fatalf("requests = %+v, want the second on the locked model", provider.requests)
	}
	cfg.LLM = &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{imageCall("c3", `{"prompt":"a logo that says 'FOX'"}`)}},
		{Content: "Done."},
	}}
	if out := runStoredTurn(t, cfg, store, "now a logo"); out.err != nil {
		t.Fatal(out.err)
	}
	if len(provider.requests) != 3 || provider.requests[2].Model != "max" {
		t.Fatalf("requests = %+v, want the logo on the typography model", provider.requests)
	}
	if store.Thread.ImageModel != "pro" {
		t.Fatalf("locked model = %q, want pro kept", store.Thread.ImageModel)
	}
}

// An edit goes with the model that made its source, not the thread's: a GPT
// mind map in a FLUX thread redrawn by FLUX loses its text.
func TestLoomArgsEditUsesSourceModel(t *testing.T) {
	e := &Engine{mcp: turntest.ImageService(t, &countingImageProvider{}, "pro", "max")}
	call := imageCall("c1", `{"prompt":"darker background"}`)
	run := &Run{e: e, thread: chat.Thread{ImageModel: "pro"}, plan: turnPlan{editSource: &editImageSource{Data: []byte("\x89PNG\r\n\x1a\nx"), Model: "max"}}}
	args := run.loomArgs(call)
	if args[argModel] != "max" {
		t.Fatalf("edit model = %v, want the source's max", args[argModel])
	}
	if images, _ := args[argInputImages].([]map[string]any); len(images) != 1 {
		t.Fatalf("input_images = %v, want the source", args[argInputImages])
	}
	run.plan.editSource.Model = "" // an upload: no model made it
	if got := run.loomArgs(call)[argModel]; got != "pro" {
		t.Fatalf("upload edit model = %v, want the thread's pro", got)
	}
}

// A turn makes one image: a second image call is skipped, not run.
func TestImageToolOnePerTurn(t *testing.T) {
	provider := &countingImageProvider{}
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Pics"}}
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{imageCall("c1", `{"prompt":"a fox"}`), imageCall("c2", `{"prompt":"a cat"}`)}},
		{ToolCalls: []llm.ToolCall{imageCall("c3", `{"prompt":"a dog"}`)}},
		{Content: "Done."},
	}}
	out := runStoredTurn(t, Config{
		MCP:       turntest.ImageService(t, provider, "", ""),
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
		LLM:       llmClient,
	}, store, "draw animals")
	if out.err != nil {
		t.Fatal(out.err)
	}
	if len(provider.requests) != 1 {
		t.Fatalf("%d images generated, want 1", len(provider.requests))
	}
	if n := strings.Count(out.body, "event: artifact"); n != 1 {
		t.Fatalf("%d artifact events, want 1", n)
	}
}
