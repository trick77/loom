package turn

import (
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/sandbox"
)

// A tool's CSV reaches run_python within the turn, named to the model in one
// line; the data itself never enters the prompt or the stored answer.
func TestTurnHandsToolFilesToPython(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	const csv = "elapsed_s,watts\n0,200\n5,250\n"
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "strava__activity_analysis", Arguments: `{}`}}}},
		{ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.ToolCallFunction{
			Name: sandboxToolName, Arguments: `{"code":"print(1)","files":["strava_1_streams.csv"]}`,
		}}}},
		{ToolCalls: []llm.ToolCall{{ID: "c3", Type: "function", Function: llm.ToolCallFunction{
			Name: sandboxToolName, Arguments: `{"code":"print(1)","files":["nope.csv"]}`,
		}}}},
		{Content: "Chart drawn."},
	}}
	box := &fakeSandbox{Enabled: true, Result: sandbox.Result{Stdout: "1\n"}}
	out := runStoredTurn(t, Config{
		LLM: llmClient,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "strava__activity_analysis"}}},
			Result:   "Analysis text.",
			Files:    []mcp.File{{Name: "strava_1_streams.csv", MimeType: "text/csv", Data: []byte(csv)}},
		},
		Sandbox:   box,
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
	}, store, "chart my ride")
	if out.err != nil {
		t.Fatalf("turn: %v", out.err)
	}
	if len(box.Got) != 1 || len(box.Got[0].Files) != 1 || box.Got[0].Files[0].Name != "strava_1_streams.csv" || string(box.Got[0].Files[0].Data) != csv {
		t.Fatalf("sandbox got %+v", box.Got)
	}
	// The header names the columns (a model guessing them asked for "time"
	// in a file whose column is elapsed_s); no data row goes along.
	toolMsg := llmClient.Histories[1][len(llmClient.Histories[1])-1].Content
	if !strings.Contains(toolMsg, "strava_1_streams.csv (columns: elapsed_s,watts)]") || strings.Contains(toolMsg, "0,200") {
		t.Errorf("tool result the model saw: %q", toolMsg)
	}
	last := llmClient.Histories[3][len(llmClient.Histories[3])-1].Content
	if !strings.Contains(last, "unknown input file") || !strings.Contains(last, "strava_1_streams.csv") {
		t.Errorf("an unknown name must list the turn's files: %q", last)
	}
	if strings.Contains(out.body, "0,200") || strings.Contains(store.AssistantContent, "0,200") {
		t.Error("the CSV leaked into the stream or the answer")
	}
}

// A tool file the code opens by name reaches the job even when the model
// left it out of files: it once read in/strava_…_streams.csv twice from an
// empty in/ before it found the argument.
func TestTurnMountsToolFilesTheCodeNames(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: "strava__activity_analysis", Arguments: `{}`}}}},
		{ToolCalls: []llm.ToolCall{{ID: "c2", Type: "function", Function: llm.ToolCallFunction{
			Name: sandboxToolName, Arguments: `{"code":"import pandas as pd\npd.read_csv('in/strava_1_streams.csv')"}`,
		}}}},
		{ToolCalls: []llm.ToolCall{{ID: "c3", Type: "function", Function: llm.ToolCallFunction{
			Name: sandboxToolName, Arguments: `{"code":"print(1)"}`,
		}}}},
		{Content: "Done."},
	}}
	box := &fakeSandbox{Enabled: true, Result: sandbox.Result{Stdout: "ok\n"}}
	out := runStoredTurn(t, Config{
		LLM: llmClient,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "strava__activity_analysis"}}},
			Result:   "Analysis text.",
			Files: []mcp.File{
				{Name: "strava_1_streams.csv", MimeType: "text/csv", Data: []byte("elapsed_s\n0\n")},
				{Name: "strava_1_climbs.csv", MimeType: "text/csv", Data: []byte("km\n1\n")},
			},
		},
		Sandbox:   box,
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
	}, store, "chart my ride")
	if out.err != nil {
		t.Fatalf("turn: %v", out.err)
	}
	if len(box.Got) != 2 {
		t.Fatalf("%d sandbox runs", len(box.Got))
	}
	// Named in the code only: mounted; named nowhere: none.
	if got := box.Got[0].Files; len(got) != 1 || got[0].Name != "strava_1_streams.csv" {
		t.Errorf("code-named file: %v", got)
	}
	if got := box.Got[1].Files; len(got) != 0 {
		t.Errorf("unnamed files mounted: %v", got)
	}
}
