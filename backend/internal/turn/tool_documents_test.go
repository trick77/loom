package turn

import (
	"context"
	"strings"
	"testing"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/turn/turntest"
)

func lastToolResult(llmClient *fakeToolChatClient) string {
	history := llmClient.Histories[len(llmClient.Histories)-1]
	return history[len(history)-1].Content
}

// A document from the docgen sidecar becomes an artifact of the turn through
// loom's own MCP client, streamed to the browser under loom's type for it;
// the model sees one line naming it, and nothing counts as usage.
func TestTurnKeepsSidecarDocumentAsArtifact(t *testing.T) {
	var created artifact.CreateInput
	counter := &countingUsage{counts: map[string]int{}}
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	llmClient := &fakeToolChatClient{
		ClassifyResult: string(classifier.WritingEditing),
		Results: []llm.StreamResult{
			{ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunction{
				Name: turntest.DocgenTool("create_text_file"), Arguments: `{"filename":"notes","extension":"md","content":"# Notes"}`,
			}}}},
			{Content: "Done."},
		},
	}
	out := runStoredTurn(t, Config{
		LLM:       llmClient,
		Usage:     counter,
		MCP:       turntest.DocgenService(t),
		Artifacts: fakeArtifactStore{Created: &created},
		UsersDir:  t.TempDir(),
	}, store, "make me a markdown file")
	if out.err != nil {
		t.Fatalf("turn: %v", out.err)
	}
	if n := strings.Count(out.body, "event: artifact"); n != 1 {
		t.Fatalf("%d artifact events, want 1; body=%s", n, out.body)
	}
	if created.MIMEType != "text/markdown; charset=utf-8" || created.SizeBytes != 7 || !strings.HasSuffix(created.DisplayFilename, "notes.md") {
		t.Errorf("created %+v", created)
	}
	if got := lastToolResult(llmClient); got != "created artifact notes.md (7 bytes)" {
		t.Errorf("tool result the model saw: %q", got)
	}
	if len(counter.counts) != 0 {
		t.Errorf("counted %v, want nothing", counter.counts)
	}
	// The document tools were offered long-running.
	for _, tool := range llmClient.Tools[0] {
		if strings.HasPrefix(tool.Function.Name, mcp.DocgenServer+"__") && !tool.LongRunning {
			t.Errorf("%s offered without the document budgets", tool.Function.Name)
		}
	}
}

// The gate holds at call time: a document tool the turn was not offered
// never runs, whatever the model names.
func TestTurnRefusesDocumentToolNotOffered(t *testing.T) {
	calls := 0
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title", Category: string(classifier.General)}}
	name := turntest.DocgenTool("create_pdf_file")
	llmClient := &fakeToolChatClient{
		ClassifyResult: string(classifier.General),
		Results: []llm.StreamResult{
			{ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: name, Arguments: `{}`}}}},
			{Content: "Hello."},
		},
	}
	out := runStoredTurn(t, Config{
		LLM: llmClient,
		MCP: fakeMCPService{
			ToolList:  []llm.Tool{turntest.DocgenToolDef("create_pdf_file"), {Type: "function", Function: llm.ToolFunction{Name: "search__web"}}},
			Artifacts: turntest.DocgenArtifacts(),
			CallFunc: func(context.Context, string, map[string]any) (string, error) {
				calls++
				return "", nil
			},
		},
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
	}, store, "just chatting, hi there")
	if out.err != nil {
		t.Fatalf("turn: %v", out.err)
	}
	if toolNames(llmClient.Tools[0])[name] {
		t.Fatal("chit-chat turn offered the document tool")
	}
	if got := lastToolResult(llmClient); calls != 0 || !strings.Contains(got, "unknown tool") {
		t.Fatalf("calls %d, tool result %q", calls, got)
	}
}
