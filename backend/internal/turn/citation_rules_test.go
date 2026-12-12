package turn

import (
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
)

// Both citation rules forbid a source's URL in the answer: the model once wrote
// "[https://…]" in place of the marker.
func TestCitationRulesForbidSourceURLs(t *testing.T) {
	if !strings.Contains(loomSystemPrompt, sourceURLRule) {
		t.Error("system prompt lacks the no-URL citation rule")
	}
	history := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "question"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "Source [1]: A video — https://a.example\n\nnote"},
	}
	synth, ok := buildFinalSynthesisHistory(history, 2, finalSynthesisNotesBudgetTokens, "", []webSource{{Index: 1, URL: "https://a.example", Label: "A"}}, nil)
	if !ok || !strings.Contains(synth[len(synth)-1].Content, sourceURLRule) {
		t.Error("final synthesis instruction lacks the no-URL citation rule")
	}
	if !strings.Contains(synth[len(synth)-1].Content, citationMarkerRule) {
		t.Error("final synthesis instruction lacks the marker rule")
	}
}

// The shared rules reach every prompt that relies on them: a generated image
// embedded as ![]() once duplicated the attachment.
func TestSharedPromptRulesInEveryPrompt(t *testing.T) {
	for _, c := range []struct {
		name, prompt string
		rules        []string
	}{
		{"chat", loomSystemPrompt, []string{proseStyle, diagramStyle, imageShownRule, citationMarkerRule, sourceURLRule}},
		{"incognito", incognitoSystemPrompt, []string{proseStyle, diagramStyle}},
		{"image compiler", imagePromptCompilerSystemPrompt, []string{imageShownRule}},
		{"image edit compiler", imageEditPromptCompilerSystemPrompt, []string{imageShownRule}},
	} {
		for _, rule := range c.rules {
			if !strings.Contains(c.prompt, rule) {
				t.Errorf("%s prompt lacks %q", c.name, rule)
			}
		}
	}
}

// A turn that offers a flagged server puts its entry-link rule into the
// system prompt, after the citation override; a turn that offers none does not.
func TestTurnCarriesEntryLinkRule(t *testing.T) {
	tool := llm.Tool{Type: "function", Function: llm.ToolFunction{Name: "tunewire__search"}}
	for _, c := range []struct {
		name       string
		entryLinks map[string]bool
		want       bool
	}{
		{"flagged", map[string]bool{"tunewire": true}, true},
		{"unflagged", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
			llmClient := &fakeToolChatClient{Results: []llm.StreamResult{{Content: "Done."}}}
			out := runStoredTurn(t, Config{
				LLM: llmClient,
				MCP: fakeMCPService{ToolList: []llm.Tool{tool}, EntryLinksByServer: c.entryLinks, Instructions: map[string]string{"tunewire": "Search the catalog."}},
			}, store, "what should I listen to?")
			if out.err != nil {
				t.Fatalf("turn error: %v", out.err)
			}
			system := llmClient.Histories[0][0].Content
			rule := entryLinkRule([]string{"tunewire"})
			if strings.Contains(system, rule) != c.want {
				t.Fatalf("entry-link rule in system prompt = %v, want %v", !c.want, c.want)
			}
			if !strings.Contains(system, mcpCitationOverride) {
				t.Fatal("the citation override does not close the server's guidance")
			}
			if c.want && strings.Index(system, mcpCitationOverride) > strings.Index(system, rule) {
				t.Fatal("the entry-link rule precedes the citation override")
			}
		})
	}
}
