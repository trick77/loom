package turn

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/mcp"
)

func TestRelabelStructuredSourcesMapsResultsToRegistryMarkers(t *testing.T) {
	reg := newWebSourceRegistryAfter(2)
	sources := []mcp.Source{
		{URL: "", Title: "no link"},
		{URL: "https://peeq.example/?v=a&t=10", Title: "First", Label: "peeq · Chan", Snippet: "one"},
		{URL: "https://peeq.example/?v=b&t=20", Title: "Second"},
	}
	text := "- No link\n- First — Chan\n   1. a chapter list\n- Second — Other"
	out := relabelStructuredSources(text, sources, reg)
	wantHeader := "Source [3]: First — https://peeq.example/?v=a&t=10\nSource [4]: Second — https://peeq.example/?v=b&t=20\n\n"
	if out != wantHeader+text {
		t.Fatalf("relabeled =\n%s\nwant the header then the untouched text", out)
	}
	got := reg.all()
	// The server's label replaces the display label but never the site, which
	// the favicon row groups by.
	if len(got) != 2 || got[0].Label != "peeq · Chan" || got[0].Site != "Peeq" || got[0].Snippet != "one" || got[1].Label != "Peeq" {
		t.Fatalf("registered sources = %+v", got)
	}
}

// An entry-link server's result reaches the model unnumbered: its entries
// already carry their link on the title, and a "Source [n]" line would ask for
// the marker entryLinkRule forbids. Its sources still feed the drawer, marked
// entry on their citation.
func TestRelabelWebToolOutputKeepsEntryLinkServerUnnumbered(t *testing.T) {
	sources := []mcp.Source{
		{URL: "https://music.apple.com/ch/song/1", Title: "One"},
		{URL: "https://music.apple.com/ch/song/2", Title: "Two"},
	}
	text := "- [One](https://music.apple.com/ch/song/1)\n- [Two](https://music.apple.com/ch/song/2)"
	e := &Engine{mcp: fakeMCPService{EntryLinksByServer: map[string]bool{"tunewire": true}}}

	reg := newWebSourceRegistryAfter(0)
	if got := e.relabelWebToolOutput("tunewire__search", nil, text, sources, reg); got != text {
		t.Fatalf("entry-link result was numbered:\n%s", got)
	}
	cits := webSourceCitations(reg.all())
	if len(cits) != 2 || !cits[0].Entry || !cits[1].Entry {
		t.Fatalf("citations = %+v, want both marked entry", cits)
	}
	if blob, _ := json.Marshal(cits); !strings.Contains(string(blob), `"entry":true`) {
		t.Fatalf("json lacks entry: %s", blob)
	}

	// An unflagged server keeps the header.
	reg = newWebSourceRegistryAfter(0)
	got := e.relabelWebToolOutput("other__search", nil, text, sources, reg)
	if !strings.HasPrefix(got, "Source [1]: One — https://music.apple.com/ch/song/1\n") {
		t.Fatalf("unflagged result lacks the header:\n%s", got)
	}
}

func TestStructuredSourceImageMustBeHTTPS(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	relabelStructuredSources("- a\n- b", []mcp.Source{
		{URL: "https://peeq.example/?v=a", Image: "https://i.ytimg.com/vi/a/mqdefault.jpg"},
		{URL: "https://peeq.example/?v=b", Image: "javascript:alert(1)"},
	}, reg)
	got := webSourceCitations(reg.all())
	if got[0].Image != "https://i.ytimg.com/vi/a/mqdefault.jpg" || got[1].Image != "" {
		t.Fatalf("images = %q, %q", got[0].Image, got[1].Image)
	}
}

// A server limited to other accounts is neither offered nor callable, and an
// offered server's instructions reach the system prompt.
func TestTurnGatesRestrictedServerAndCarriesItsGuidance(t *testing.T) {
	peeqTool := llm.Tool{Type: "function", Function: llm.ToolFunction{Name: "peeq__search"}}
	for _, c := range []struct {
		name    string
		users   []string
		offered bool
	}{
		{"allowed", []string{testUser.ID}, true},
		{"denied", []string{"someone_else"}, false},
		// The username is the IdP's mutable claim: it never grants access.
		{"username is no key", []string{testUser.Username}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
			llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
				{ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunction{Name: "peeq__search", Arguments: `{"query":"rust"}`}}}},
				{Content: "Done."},
			}}
			called := 0
			out := runStoredTurn(t, Config{
				LLM: llmClient,
				MCP: fakeMCPService{
					ToolList:     []llm.Tool{peeqTool},
					Users:        map[string][]string{"peeq": c.users},
					Instructions: map[string]string{"peeq": "Search peeq for videos about rust."},
					Titles:       map[string]string{"peeq__search": "Search your channels"},
					Sources:      []mcp.Source{{URL: "https://peeq.example/?v=a&t=5", Title: "Rust talk", Label: "peeq · Chan"}},
					CallFunc: func(context.Context, string, map[string]any) (string, error) {
						called++
						return "- Rust talk — Chan", nil
					},
				},
			}, store, "what do my channels say about rust?")
			if out.err != nil {
				t.Fatalf("turn error: %v", out.err)
			}
			offered := len(llmClient.Tools) > 0 && toolNames(llmClient.Tools[0])["peeq__search"]
			guided := len(llmClient.Histories) > 0 && strings.Contains(llmClient.Histories[0][0].Content, "Search peeq for videos about rust.")
			if offered != c.offered || guided != c.offered {
				t.Fatalf("offered=%v guided=%v, want %v", offered, guided, c.offered)
			}
			if c.offered {
				if called != 1 || !strings.Contains(out.body, "Source [1]: Rust talk") || !strings.Contains(out.body, `"title":"Search your channels"`) {
					t.Fatalf("called=%d, body missing relabeled source or tool title:\n%s", called, out.body)
				}
				return
			}
			// Named unprompted, the tool is refused and its title never shows.
			if called != 0 || !strings.Contains(out.body, `unknown tool \"peeq__search\"`) || strings.Contains(out.body, "Search your channels") {
				t.Fatalf("denied tool ran (%d calls), was not refused or leaked its title:\n%s", called, out.body)
			}
		})
	}
}
