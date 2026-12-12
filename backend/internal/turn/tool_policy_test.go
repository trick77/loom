package turn

import (
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/turn/turntest"
)

func TestToolGateDocgenEnabled(t *testing.T) {
	tests := []struct {
		name         string
		category     string
		turnCategory string
		message      string
		want         bool
	}{
		{"writing category enables docgen", string(classifier.WritingEditing), "", "tighten this", true},
		// Long technical threads rarely want a file; their code is offered for
		// download anyway. An explicit format still escalates.
		{"coding category alone does not", string(classifier.Coding), "", "refactor this", false},
		{"coding with a format escalates", string(classifier.Coding), "", "export the results as CSV", true},
		// Keywords match whole words (plus inflections), not substrings.
		{"documentation is not document", string(classifier.General), "", "where is the documentation for this API", false},
		{"german plural escalates", string(classifier.General), "", "Erstelle mir Präsentationen dazu", true},
		{"german compound escalates", string(classifier.General), "", "Mach mir eine Exceldatei daraus", true},
		{"in a file escalates", string(classifier.Coding), "", "put the JSON in a file", true},
		{"bare file talk stays off", string(classifier.Coding), "", "which file holds the router?", false},
		{"fresh turn category enables docgen", string(classifier.General), string(classifier.WritingEditing), "polish this", true},
		{"empty category widens to all", "", "", "anything at all", true},
		{"plain chit-chat stays off", string(classifier.General), string(classifier.General), "wie geht es dir heute", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gate := newToolGate(tt.category, tt.turnCategory, tt.message)
			if got := gate.docgenEnabled(); got != tt.want {
				t.Fatalf("docgenEnabled() = %v, want %v", got, tt.want)
			}
		})
	}
}

// The document tools (any tool of the docgen server) are withheld for a plain
// category and present, long-running, once the gate enables them, and only
// where files can be stored and the server may make them.
func TestAvailableToolsGatesDocgen(t *testing.T) {
	docTools := fakeMCPService{
		ToolList:  []llm.Tool{turntest.DocgenToolDef("create_text_file"), turntest.DocgenToolDef("create_new_format")},
		Artifacts: turntest.DocgenArtifacts(),
	}
	srv := &Engine{artifacts: fakeArtifactStore{}, usersDir: t.TempDir(), mcp: docTools}

	offered := func(e *Engine, gate toolGate) []llm.Tool {
		var out []llm.Tool
		for _, tool := range e.availableTools(chat.Thread{}, gate) {
			if strings.HasPrefix(tool.Function.Name, "docgen__") {
				out = append(out, tool)
			}
		}
		return out
	}

	if got := offered(srv, newToolGate(string(classifier.General), string(classifier.General), "just chatting")); len(got) != 0 {
		t.Fatalf("docgen tools should be gated off for a general chit-chat turn: %v", got)
	}
	if got := offered(srv, newToolGate(string(classifier.General), "", "save this as a pdf")); len(got) != 2 || !got[0].LongRunning || !got[1].LongRunning {
		t.Fatalf("file asked for: offered %+v, want both docgen tools, long-running", got)
	}
	if got := offered(&Engine{mcp: docTools}, newToolGate("", "", "anything")); len(got) != 0 {
		t.Fatalf("docgen tools offered without artifact storage: %v", got)
	}
	// An mcp.json docgen without "artifacts": every file would be dropped.
	docTools.Artifacts = nil
	noArtifacts := &Engine{artifacts: fakeArtifactStore{}, usersDir: t.TempDir(), mcp: docTools}
	if got := offered(noArtifacts, newToolGate("", "", "anything")); len(got) != 0 {
		t.Fatalf("docgen tools offered from a server without artifacts: %v", got)
	}
}

// The file-tool guidance is in the system prompt only when a document tool is
// actually offered: naming one the gate left out would invite the model to
// call a tool whose schema it never received.
func TestFileToolGuardrailTracksOfferedDocumentTools(t *testing.T) {
	systemPrompt := func(t *testing.T, category, content string) string {
		t.Helper()
		llmClient := &fakeToolChatClient{ClassifyResult: category, TitleResult: "T", Results: []llm.StreamResult{{Content: "ok"}}}
		out := runStoredTurn(t, Config{
			Artifacts: fakeArtifactStore{},
			UsersDir:  t.TempDir(),
			LLM:       llmClient,
			MCP: fakeMCPService{
				ToolList:  []llm.Tool{turntest.DocgenToolDef("create_pdf_file")},
				Artifacts: turntest.DocgenArtifacts(),
			},
		}, &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: chat.DefaultThreadTitle}}, content)
		if out.err != nil || len(llmClient.Histories) == 0 {
			t.Fatalf("turn: %v, %d rounds; body=%s", out.err, len(llmClient.Histories), out.body)
		}
		return llmClient.Histories[0][0].Content
	}

	if !strings.Contains(systemPrompt(t, string(classifier.WritingEditing), "help me"), fileToolGuardrailPrompt) {
		t.Fatal("file-tool guardrail should be present when a document tool is offered")
	}
	if strings.Contains(systemPrompt(t, string(classifier.General), "just chatting"), fileToolGuardrailPrompt) {
		t.Fatal("file-tool guardrail should be absent when docgen is gated off")
	}
}
