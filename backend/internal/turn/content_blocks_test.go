package turn

import (
	"testing"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/llm"
)

// A full round: reasoning → prose → tool call → tool result → artifact →
// prose lands as ordered blocks: a trace (reasoning), text, a trace (tool,
// its result stamped in place), the artifact, text.
func TestBlockBuilderInterleavesChronologically(t *testing.T) {
	b := &blockBuilder{}
	b.addResult(nil, llm.StreamResult{
		ReasoningContent: "let me think",
		Content:          "First, some prose.",
		ToolCalls: []llm.ToolCall{
			{ID: "call_1", Function: llm.ToolCallFunction{Name: "web_fetch", Arguments: `{"url":"x"}`}},
		},
	})
	b.setToolResult("call_1", "fetched ok")
	b.addArtifact(artifact.Response{ID: "art_1", DisplayFilename: "report.pdf"})
	b.addResult(nil, llm.StreamResult{Content: "Here is the final answer."})

	blocks := b.blocks
	if len(blocks) != 5 {
		t.Fatalf("got %d blocks, want 5: %+v", len(blocks), blocks)
	}
	if blocks[0].Type != "trace" || len(blocks[0].Events) != 1 || blocks[0].Events[0].ID != "reasoning-1" {
		t.Fatalf("block0 = %+v, want trace with reasoning-1", blocks[0])
	}
	if blocks[1].Type != "text" || blocks[1].Content != "First, some prose." {
		t.Fatalf("block1 = %+v, want text 'First, some prose.'", blocks[1])
	}
	tool := blocks[2].Events[0]
	if blocks[2].Type != "trace" || tool.ID != "call_1" || tool.Status != "done" || tool.RawOutput != "fetched ok" {
		t.Fatalf("block2 = %+v, want the tool event with its result", blocks[2])
	}
	if blocks[3].Type != "artifact" || blocks[3].Artifact == nil || blocks[3].Artifact.ID != "art_1" {
		t.Fatalf("block3 = %+v, want artifact art_1", blocks[3])
	}
	if blocks[4].Type != "text" || blocks[4].Content != "Here is the final answer." {
		t.Fatalf("block4 = %+v, want final text", blocks[4])
	}
	flat := b.flatTrace()
	if len(flat) != 2 || flat[0].ID != "reasoning-1" || flat[1].ID != "call_1" {
		t.Fatalf("flatTrace = %+v, want [reasoning-1, call_1]", flat)
	}
}

// The suppressed-content path (the image prompt compiler) records reasoning
// and tool events but never the hidden prose.
func TestBlockBuilderTraceOnlyResultOmitsProse(t *testing.T) {
	b := &blockBuilder{}
	b.addTraceOnlyResult(nil, llm.StreamResult{
		ReasoningContent: "internal reasoning",
		Content:          "HIDDEN compiler prose",
		ToolCalls: []llm.ToolCall{
			{ID: "call_img", Function: llm.ToolCallFunction{Name: "generate_image"}},
		},
	})
	if len(b.blocks) != 1 || b.blocks[0].Type != "trace" || len(b.blocks[0].Events) != 2 {
		t.Fatalf("want one trace block with reasoning+tool, got %+v", b.blocks)
	}
}
