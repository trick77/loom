package turn

import (
	"strconv"
	"strings"
	"testing"

	"github.com/trick77/loom/internal/llm"
)

// Every gathered source must survive the budget. The old tail-only cut dropped
// whole early notes, so the model was asked to cite [1]..[n] while it could only
// see the last few — the main cause of answers that cite nothing.
func TestCollectToolNotes_overBudgetKeepsEverySourceHeader(t *testing.T) {
	var rounds []llm.Message
	for i := 1; i <= 6; i++ {
		rounds = append(rounds, llm.Message{
			Role:       "tool",
			ToolCallID: "c",
			Content: "Source [" + strconv.Itoa(i) + "]: https://example.com/" + strconv.Itoa(i) +
				"\n\n" + strings.Repeat("filler ", 400),
		})
	}
	// Well under the total, forcing per-note truncation.
	got := collectToolNotes(rounds, 1200)

	for i := 1; i <= 6; i++ {
		marker := "Source [" + strconv.Itoa(i) + "]"
		if !strings.Contains(got, marker) {
			t.Errorf("note %d was dropped entirely; %q missing from the folded notes", i, marker)
		}
	}
	// Budget plus only the "\n\n" separators between the six notes.
	if len(got) > 1200+2*5 {
		t.Errorf("len(got) = %d, over the 1200-byte budget", len(got))
	}
}

func TestBuildFinalSynthesisHistory_carriesCitationRuleAndSourceIndex(t *testing.T) {
	history := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "question"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "Source [1]: https://a.example\n\nnote body"},
	}
	sources := []webSource{{Index: 1, URL: "https://a.example", Label: "A"}}

	synth, ok := buildFinalSynthesisHistory(history, 2, finalSynthesisNotesBudgetTokens, "", sources, nil)
	if !ok {
		t.Fatal("buildFinalSynthesisHistory returned ok=false with notes present")
	}
	folded := synth[len(synth)-1].Content

	// The citation rule lives only in the system prompt, far up the history; the
	// forced final turn must restate it next to the notes it governs, with the
	// full source index so a later truncation never strands a marker.
	if !strings.Contains(folded, "[1]") || !strings.Contains(strings.ToLower(folded), "cite") {
		t.Errorf("folded turn carries no citation instruction:\n%s", folded)
	}
	if !strings.Contains(folded, "https://a.example") || !strings.Contains(folded, "note body") {
		t.Errorf("folded turn lost the source index or the notes:\n%s", folded)
	}
}

// A turn whose sources are all entries gets neither the numbering sentence nor
// an index block: the entry-link rule is the whole citation guidance it needs.
func TestBuildFinalSynthesisHistory_entryOnlySourcesStayUnnumbered(t *testing.T) {
	history := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "question"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "- [One](https://music.apple.com/ch/song/1)"},
	}
	sources := []webSource{{Index: 1, URL: "https://music.apple.com/ch/song/1", Title: "One", Entry: true}}
	servers := []string{"tunewire"}

	synth, ok := buildFinalSynthesisHistory(history, 2, finalSynthesisNotesBudgetTokens, "", sources, servers)
	if !ok {
		t.Fatal("buildFinalSynthesisHistory returned ok=false with notes present")
	}
	folded := synth[len(synth)-1].Content

	if strings.Contains(folded, "labeled with bracketed numbers") || strings.Contains(folded, "Web sources gathered") {
		t.Errorf("numbered-citation instruction or index block present for entry-only sources:\n%s", folded)
	}
	if !strings.Contains(folded, "music.apple.com/ch/song/1") {
		t.Fatalf("the entry's own link is gone from the folded turn:\n%s", folded)
	}
	if rule := entryLinkRule(servers); !strings.Contains(folded, rule) {
		t.Errorf("entry-link rule is missing:\n%s", folded)
	}
}
