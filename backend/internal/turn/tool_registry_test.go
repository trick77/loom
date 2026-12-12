package turn

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/turn/turntest"
	"github.com/trick77/toolkit/llmwire/llmwiretest"
)

// docToolNames are the document tools loom-docgen serves, by exposed name.
var docToolNames = []string{
	turntest.DocgenTool("create_text_file"), turntest.DocgenTool("create_pdf_file"), turntest.DocgenTool("create_xlsx_file"),
	turntest.DocgenTool("create_docx_file"), turntest.DocgenTool("create_pptx_presentation"),
}

// docToolDefs are docToolNames as an MCP tool list carries them.
func docToolDefs() []llm.Tool {
	var out []llm.Tool
	for _, name := range docToolNames {
		out = append(out, llm.Tool{Type: "function", Function: llm.ToolFunction{Name: name, Parameters: map[string]any{"type": "object"}}})
	}
	return out
}

func orderedToolNames(tools []llm.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

// The offered tool set, in order, for representative turns: built-ins first,
// then the MCP tools in their order, the document tools among them only while
// the gate wants files and files can be stored.
func TestAvailableToolsOfferedSetAndOrder(t *testing.T) {
	mcpTools := append([]llm.Tool{
		{Type: "function", Function: llm.ToolFunction{Name: "fetch__fetch"}},
		{Type: "function", Function: llm.ToolFunction{Name: searchToolName}},
	}, docToolDefs()...)
	mcpNames := []string{"fetch__fetch", searchToolName}
	core := []string{"conversation_search", "read_thread", "user_directives", "user_facts"}
	project := "p1"
	docgenOn := newToolGate(string(classifier.WritingEditing), "", "")
	docgenOff := newToolGate(string(classifier.General), string(classifier.General), "just chatting")
	withSandbox := func(g toolGate) toolGate { g.sandbox = true; return g }
	concat := func(parts ...[]string) []string {
		var out []string
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}

	tests := []struct {
		name      string
		artifacts bool
		images    bool
		thread    chat.Thread
		gate      toolGate
		want      []string
	}{
		{
			name: "no project, docgen off, sandbox off, image", artifacts: true, images: true,
			gate: docgenOff,
			want: concat(core, []string{"view_image"}, mcpNames, []string{imageToolName}),
		},
		{
			name: "project, docgen on, sandbox on, image", artifacts: true, images: true,
			thread: chat.Thread{ProjectID: &project}, gate: withSandbox(docgenOn),
			want: concat([]string{"read_project_threads"}, core, []string{"run_python", "view_image"}, mcpNames, docToolNames, []string{imageToolName}),
		},
		{
			name: "no artifact store", images: true,
			gate: withSandbox(docgenOn),
			want: concat(core, mcpNames),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			offered := mcpTools
			if tc.images {
				offered = append(slices.Clone(mcpTools), llm.Tool{Type: "function", Function: llm.ToolFunction{Name: imageToolName}})
			}
			artifacts := turntest.DocgenArtifacts()
			artifacts[mcp.ImagegenServer] = true
			e := &Engine{usersDir: t.TempDir(), mcp: fakeMCPService{ToolList: offered, Artifacts: artifacts}}
			if tc.artifacts {
				e.artifacts = fakeArtifactStore{}
			}
			got := orderedToolNames(e.availableTools(tc.thread, tc.gate))
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("offered tools =\n  %v\nwant\n  %v", got, tc.want)
			}
		})
	}
}

// countingUsage records which per-tool counters a call bumped.
type countingUsage struct {
	stubUsageStore
	counts map[string]int
}

func (u *countingUsage) IncWebSearch(context.Context, string) error {
	u.counts["web_search"]++
	return nil
}

func (u *countingUsage) IncWebFetch(context.Context, string) error {
	u.counts["web_fetch"]++
	return nil
}

func (u *countingUsage) IncObscuraFetch(context.Context, string) error {
	u.counts["obscura_fetch"]++
	return nil
}

func (u *countingUsage) IncImageGen(context.Context, string) error {
	u.counts["image_gen"]++
	return nil
}

func (u *countingUsage) IncCodeRun(context.Context, string) error {
	u.counts["code_run"]++
	return nil
}

// A document tool as offered widens the LLM client's tool-call idle window:
// a buffering endpoint goes silent mid-argument for longer than the normal
// window. A non-document tool keeps the normal window and stalls.
func TestDocgenToolsWidenToolCallIdleTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"x","arguments":"{\"a\""}}]}}]}` + "\n\n"))
		flusher.Flush()
		time.Sleep(2 * time.Second)
		_, _ = w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":1}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(server.Close)
	client, err := llm.NewClient(llm.Config{
		BaseURL:     server.URL,
		Registry:    llmwiretest.Registry(),
		Models:      llm.Roles{Chat: llmwiretest.ChatModel},
		Timeout:     30 * time.Second,
		IdleTimeout: time.Second, // also bounds the wait for the first fragment
	}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	stream := func(tool llm.Tool) error {
		_, err := client.StreamChatWithTools(context.Background(), []llm.Message{{Role: "user", Content: "go"}}, []llm.Tool{tool}, nil)
		return err
	}

	e := &Engine{artifacts: fakeArtifactStore{}, usersDir: t.TempDir(), mcp: fakeMCPService{ToolList: docToolDefs(), Artifacts: turntest.DocgenArtifacts()}}
	offered := map[string]llm.Tool{}
	for _, tool := range e.availableTools(chat.Thread{}, newToolGate(string(classifier.WritingEditing), "", "")) {
		offered[tool.Function.Name] = tool
	}
	// Each case waits out the server's pause, so they run in parallel: the
	// handler keeps no state, and the client and offered are only read. The
	// parent's server cleanup runs after every subtest.
	t.Run("document tool", func(t *testing.T) {
		t.Parallel()
		tool, ok := offered[turntest.DocgenTool("create_pdf_file")]
		if !ok {
			t.Fatal("document tool not offered")
		}
		if err := stream(tool); err != nil {
			t.Errorf("stream error = %v, want the widened idle window", err)
		}
	})
	t.Run("non-document tool", func(t *testing.T) {
		t.Parallel()
		if err := stream(offered[conversationSearchToolName]); !errors.Is(err, llm.ErrStreamStalled) {
			t.Fatalf("non-document tool: error = %v, want ErrStreamStalled", err)
		}
	})
}
