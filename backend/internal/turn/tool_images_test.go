package turn

import (
	"strings"
	"testing"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
)

// An image an MCP tool returns becomes an artifact of the turn, streamed to
// the browser and counted as an image; the model sees one line naming it,
// never the bytes.
func TestTurnKeepsMCPToolImagesAsArtifacts(t *testing.T) {
	var created artifact.CreateInput
	counter := &countingUsage{counts: map[string]int{}}
	data := make([]byte, 64)
	copy(data, "\x89PNG\r\n\x1a\n")
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "pics__draw", Arguments: `{"prompt":"a cat"}`}}}},
		{Content: "Here it is."},
	}}
	out := runStoredTurn(t, Config{
		LLM:   llmClient,
		Usage: counter,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "pics__draw"}}},
			Result:   "Drawn.",
			Images: []mcp.Image{{
				Filename: "cat", MimeType: "image/png", Extension: "png", Data: data,
				Model: "m1", Provider: "p1", Width: 640, Height: 480, DurationMs: 1200,
			}},
		},
		Artifacts: fakeArtifactStore{Created: &created},
		UsersDir:  t.TempDir(),
	}, store, "draw a cat")
	if out.err != nil {
		t.Fatalf("turn: %v", out.err)
	}
	if n := strings.Count(out.body, "event: artifact"); n != 1 {
		t.Fatalf("%d artifact events, want 1", n)
	}
	// Not the image tool: its image is no edit source, whatever model it names.
	for _, want := range []string{`"model":"m1"`, `"width":640`, `"generated":false`} {
		if !strings.Contains(out.body, want) {
			t.Errorf("artifact event lacks %s", want)
		}
	}
	if created.MIMEType != "image/png" || created.SizeBytes != 64 || !strings.HasSuffix(created.DisplayFilename, "cat.png") {
		t.Errorf("created %+v", created)
	}
	toolMsg := llmClient.Histories[1][len(llmClient.Histories[1])-1].Content
	if !strings.HasPrefix(toolMsg, "Drawn.") || !strings.Contains(toolMsg, "created image artifact cat.png (64 bytes)") || strings.Contains(toolMsg, "PNG") {
		t.Errorf("tool result the model saw: %q", toolMsg)
	}
	if counter.counts["image_gen"] != 1 {
		t.Errorf("image_gen counted %d times, want 1", counter.counts["image_gen"])
	}
}
