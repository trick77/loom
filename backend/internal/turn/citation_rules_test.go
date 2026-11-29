package turn

import (
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/turn/turntest"
)

// A server's guidance may word citations its own way ("cite the links given");
// loom's [n] rule closes the block so it is the last word on citing.
func TestMCPServerGuidanceEndsWithLoomCitationRule(t *testing.T) {
	tool := llm.Tool{Type: "function", Function: llm.ToolFunction{Name: "peeq__search"}}
	for _, c := range []struct {
		name         string
		instructions map[string]string
		want         bool
	}{
		{"server guidance", map[string]string{"peeq": "Cite results with the links given."}, true},
		{"no guidance", nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := &Engine{mcp: fakeMCPService{ToolList: []llm.Tool{tool}, Instructions: c.instructions}}
			run := &Run{e: e, user: testUser}
			got := e.mcpServerGuidance(run.offer(toolGate{}), run.offered)
			if strings.Contains(got, mcpCitationOverride) != c.want || (c.want && !strings.HasSuffix(got, mcpCitationOverride)) {
				t.Fatalf("want the override closing the guidance = %v:\n%s", c.want, got)
			}
		})
	}
}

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

// The source-URL rule says what it means, and the entry-link rule is a
// statement of its own: it names its servers and is no exception clause.
func TestSourceAndEntryLinkRuleText(t *testing.T) {
	want := "Unless the user asks for links, never write a source's URL as text in your answer, bare or in brackets, and never use a link as a citation: cite a source only by its bracketed number, and name it by its title when you mention it."
	if sourceURLRule != want {
		t.Errorf("sourceURLRule = %q\nwant %q", sourceURLRule, want)
	}
	if !strings.Contains(loomSystemPrompt, sourceURLRule) {
		t.Error("loomSystemPrompt lacks sourceURLRule")
	}
	rule := entryLinkRule([]string{"a"})
	if !strings.Contains(rule, "a__*") {
		t.Errorf("entryLinkRule does not name a__*: %q", rule)
	}
	if strings.Contains(rule, "stands beside") {
		t.Errorf("entryLinkRule still speaks as an exception: %q", rule)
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

// A flagged server names itself in the entry-link rule; the citation override
// still closes the instructions ahead of it.
func TestMCPServerGuidanceEntryLinks(t *testing.T) {
	tunewire := llm.Tool{Type: "function", Function: llm.ToolFunction{Name: "tunewire__search"}}
	applemusic := llm.Tool{Type: "function", Function: llm.ToolFunction{Name: "applemusic__search"}}
	peeq := llm.Tool{Type: "function", Function: llm.ToolFunction{Name: "peeq__search"}}
	for _, c := range []struct {
		name         string
		svc          turntest.ToolService
		tools        []llm.Tool
		wantRule     string
		wantOverride bool
	}{
		{
			name:         "flagged with instructions",
			svc:          turntest.ToolService{Instructions: map[string]string{"tunewire": "Search the catalog."}, EntryLinksByServer: map[string]bool{"tunewire": true}},
			tools:        []llm.Tool{tunewire},
			wantRule:     entryLinkRule([]string{"tunewire"}),
			wantOverride: true,
		},
		{
			name:     "flagged without instructions",
			svc:      turntest.ToolService{EntryLinksByServer: map[string]bool{"tunewire": true}},
			tools:    []llm.Tool{tunewire},
			wantRule: entryLinkRule([]string{"tunewire"}),
		},
		{
			name:         "unflagged",
			svc:          turntest.ToolService{Instructions: map[string]string{"peeq": "Search peeq."}},
			tools:        []llm.Tool{peeq},
			wantOverride: true,
		},
		{
			name:     "two flagged, offer order",
			svc:      turntest.ToolService{EntryLinksByServer: map[string]bool{"tunewire": true, "applemusic": true}},
			tools:    []llm.Tool{tunewire, applemusic},
			wantRule: entryLinkRule([]string{"tunewire", "applemusic"}),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			svc := c.svc
			svc.ToolList = c.tools
			e := &Engine{mcp: svc}
			run := &Run{e: e, user: testUser}
			got := e.mcpServerGuidance(run.offer(toolGate{}), run.offered)
			if c.wantRule == "" {
				if strings.Contains(got, "markdown link") {
					t.Fatalf("entry-link rule present without a flagged server:\n%s", got)
				}
			} else if !strings.HasSuffix(got, c.wantRule) {
				t.Fatalf("guidance does not end with the entry-link rule:\n%s", got)
			}
			if strings.Contains(got, mcpCitationOverride) != c.wantOverride {
				t.Fatalf("citation override present = %v, want %v:\n%s", strings.Contains(got, mcpCitationOverride), c.wantOverride, got)
			}
			if c.wantOverride && c.wantRule != "" && strings.Index(got, mcpCitationOverride) > strings.Index(got, c.wantRule) {
				t.Fatalf("the entry-link rule precedes the citation override:\n%s", got)
			}
			if !c.wantOverride && c.wantRule != "" && got != c.wantRule {
				t.Fatalf("flagged server without instructions: got %q, want the rule alone", got)
			}
		})
	}
}

// A turn that offers a flagged server puts its entry-link rule into the
// system prompt; a turn that offers none does not.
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
				MCP: fakeMCPService{ToolList: []llm.Tool{tool}, EntryLinksByServer: c.entryLinks},
			}, store, "what should I listen to?")
			if out.err != nil {
				t.Fatalf("turn error: %v", out.err)
			}
			if len(llmClient.Histories) == 0 {
				t.Fatal("no model call history recorded")
			}
			guided := strings.Contains(llmClient.Histories[0][0].Content, entryLinkRule([]string{"tunewire"}))
			if guided != c.want {
				t.Fatalf("entry-link rule in system prompt = %v, want %v", guided, c.want)
			}
		})
	}
}
