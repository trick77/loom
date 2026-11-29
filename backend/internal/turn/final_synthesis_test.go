package turn

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/trick77/loom/internal/llm"
)

func TestCollectToolNotes_joinsToolMessagesOnly(t *testing.T) {
	rounds := []llm.Message{
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "first note"},
		{Role: "assistant", Content: "  "},
		{Role: "tool", ToolCallID: "c2", Content: "second note"},
		{Role: "tool", ToolCallID: "c3", Content: "   "}, // blank, skipped
	}

	got := collectToolNotes(rounds, 0)

	if got != "first note\n\nsecond note" {
		t.Fatalf("collectToolNotes = %q, want the two tool notes joined", got)
	}
}

func TestCollectToolNotes_capKeepsHeadAndValidUTF8(t *testing.T) {
	// A note full of multi-byte runes (ü = 2 bytes), longer than the cap, so the
	// cut is forced to land inside a rune.
	big := strings.Repeat("üüüü", 500) // 4000 bytes
	rounds := []llm.Message{{Role: "tool", ToolCallID: "c1", Content: big}}
	const cap = 101 // odd byte cap → cut cannot align to the 2-byte rune boundary

	got := collectToolNotes(rounds, cap)

	if !utf8.ValidString(got) {
		t.Fatalf("collectToolNotes produced invalid UTF-8 at a mid-rune cut: %q", got)
	}
	// The head is kept now, not the tail: a web note leads with its
	// "Source [n]: url" header, and losing that strands the citation marker.
	if !strings.HasPrefix(big, strings.TrimSuffix(got, truncationMarker)) {
		t.Fatalf("result is not a head slice of the source: %q", got)
	}
}

// Every gathered source must survive the budget. The old tail-only cut dropped
// whole early notes, so the model was asked to cite [1]..[n] while it could only
// see the last few — the main cause of answers that cite nothing.
func TestCollectToolNotes_overBudgetKeepsEverySourceHeader(t *testing.T) {
	var rounds []llm.Message
	for i := 1; i <= 6; i++ {
		rounds = append(rounds, llm.Message{
			Role:       "tool",
			ToolCallID: "c",
			Content: "Source [" + itoa(i) + "]: https://example.com/" + itoa(i) +
				"\n\n" + strings.Repeat("filler ", 400),
		})
	}
	// Well under the total, forcing per-note truncation.
	got := collectToolNotes(rounds, 1200)

	for i := 1; i <= 6; i++ {
		marker := "Source [" + itoa(i) + "]"
		if !strings.Contains(got, marker) {
			t.Errorf("note %d was dropped entirely; %q missing from the folded notes", i, marker)
		}
	}
	// Budget plus only the "\n\n" separators between the six notes.
	if len(got) > 1200+2*5 {
		t.Errorf("len(got) = %d, over the 1200-byte budget", len(got))
	}
}

// A note under its fair share must not be padded or cut, and its surplus should
// let a larger sibling keep more than a flat 1/n slice.
func TestCollectToolNotes_smallNotesSurviveIntactAndDonateSurplus(t *testing.T) {
	small := "Source [1]: https://a.example\n\nshort"
	big := "Source [2]: https://b.example\n\n" + strings.Repeat("x", 2000)
	rounds := []llm.Message{
		{Role: "tool", ToolCallID: "c1", Content: small},
		{Role: "tool", ToolCallID: "c2", Content: big},
	}

	got := collectToolNotes(rounds, 1000)

	if !strings.Contains(got, small) {
		t.Errorf("the small note was truncated despite fitting its share: %q", got)
	}
	// Flat share would be 500; the small note donates its unused ~460 bytes.
	bigPart := got[strings.Index(got, "Source [2]"):]
	if len(bigPart) <= 520 {
		t.Errorf("big note kept %d bytes, want > 520 (surplus from the small note was not donated)", len(bigPart))
	}
}

func TestWebSourceIndexBlock_listsEverySourceWithMarkerAndURL(t *testing.T) {
	sources := []webSource{
		{Index: 1, URL: "https://truefoundry.com/blog", Label: "Truefoundry"},
		{Index: 2, URL: "https://kubernetes.io/docs", Label: "Kubernetes"},
	}

	got := webSourceIndexBlock(sources)

	for _, want := range []string{"[1]", "Truefoundry", "https://truefoundry.com/blog", "[2]", "Kubernetes"} {
		if !strings.Contains(got, want) {
			t.Errorf("index block missing %q:\n%s", want, got)
		}
	}
	if webSourceIndexBlock(nil) != "" {
		t.Error("no sources should yield an empty block, not a stray header")
	}
}

// Entry sources are not numbered: entryLinkRule tells the model to give a
// linked entry no bracketed marker, so listing them under "cite with [n]"
// contradicts it — and a result may carry a hundred entries. The numbered web
// sources keep their own [n] and are not renumbered.
func TestWebSourceIndexBlock_skipsEntrySources(t *testing.T) {
	sources := []webSource{
		{Index: 1, URL: "https://truefoundry.com/blog", Label: "Truefoundry"},
		{Index: 2, URL: "https://music.apple.com/ch/song/1", Title: "One", Entry: true},
		{Index: 3, URL: "https://kubernetes.io/docs", Label: "Kubernetes"},
		{Index: 4, URL: "https://music.apple.com/ch/song/2", Title: "Two", Entry: true},
		{Index: 5, URL: "https://music.apple.com/ch/song/3", Title: "Three", Entry: true},
	}

	got := webSourceIndexBlock(sources)

	for _, want := range []string{"[1] Truefoundry", "[3] Kubernetes"} {
		if !strings.Contains(got, want) {
			t.Errorf("index block missing %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"[2]", "[4]", "[5]", "music.apple.com"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("index block lists an entry source (%q):\n%s", unwanted, got)
		}
	}

	// Entry sources alone leave no header behind.
	entryOnly := []webSource{{Index: 1, URL: "https://music.apple.com/ch/song/1", Title: "One", Entry: true}}
	if got := webSourceIndexBlock(entryOnly); got != "" {
		t.Errorf("entry-only sources produced a block:\n%s", got)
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

	if strings.Contains(folded, "labeled with bracketed numbers") {
		t.Errorf("numbered-citation instruction present for entry-only sources:\n%s", folded)
	}
	if strings.Contains(folded, "Web sources gathered") {
		t.Errorf("index block present for entry-only sources:\n%s", folded)
	}
	if !strings.Contains(folded, "music.apple.com/ch/song/1") {
		t.Fatalf("the entry's own link is gone from the folded turn:\n%s", folded)
	}
	if rule := entryLinkRule(servers); !strings.Contains(folded, rule) {
		t.Errorf("entry-link rule is missing:\n%s", folded)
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
	// forced final turn must restate it next to the notes it governs.
	if !strings.Contains(folded, "[1]") {
		t.Errorf("folded turn does not mention the [n] marker form:\n%s", folded)
	}
	if !strings.Contains(strings.ToLower(folded), "cite") {
		t.Errorf("folded turn carries no citation instruction:\n%s", folded)
	}
	// The full source index must be present even though the notes fit here, so a
	// later truncation can never strand the marker->identity mapping.
	if !strings.Contains(folded, "https://a.example") {
		t.Errorf("folded turn is missing the source index:\n%s", folded)
	}
	if !strings.Contains(folded, "note body") {
		t.Errorf("folded turn lost the research notes:\n%s", folded)
	}
}

// The entry-link rule rides the forced final answer only when a server whose
// results carry entry links was offered this turn, with or without sources.
func TestBuildFinalSynthesisHistory_entryLinks(t *testing.T) {
	history := []llm.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "question"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1"}}},
		{Role: "tool", ToolCallID: "c1", Content: "- [Title](https://a.example/x)"},
	}
	servers := []string{"tunewire", "applemusic"}
	for _, c := range []struct {
		name    string
		sources []webSource
		servers []string
	}{
		{"no sources, entry links", nil, servers},
		{"no sources, none", nil, nil},
		{"sources, entry links", []webSource{{Index: 1, URL: "https://a.example", Label: "A"}}, servers},
		{"sources, none", []webSource{{Index: 1, URL: "https://a.example", Label: "A"}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			synth, ok := buildFinalSynthesisHistory(history, 2, finalSynthesisNotesBudgetTokens, "", c.sources, c.servers)
			if !ok {
				t.Fatal("buildFinalSynthesisHistory returned ok=false with notes present")
			}
			folded := synth[len(synth)-1].Content
			if len(c.servers) == 0 {
				if strings.Contains(folded, "markdown link") {
					t.Errorf("entry-link rule present without a flagged server:\n%s", folded)
				}
				return
			}
			if rule := entryLinkRule(c.servers); !strings.Contains(folded, rule) {
				t.Errorf("final synthesis lacks the entry-link rule for %v:\n%s", c.servers, folded)
			}
			for _, server := range c.servers {
				if !strings.Contains(folded, server+"__*") {
					t.Errorf("entry-link rule does not name %s:\n%s", server, folded)
				}
			}
		})
	}
}

func itoa(i int) string { return string(rune('0' + i)) }
