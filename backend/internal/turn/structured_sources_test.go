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

// A numbered list inside a single-source result stays exactly as written.
func TestRelabelStructuredSourcesLeavesBodyListsAlone(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	text := "Key points:\n1. Intro\n2. Setup"
	out := relabelStructuredSources(text, []mcp.Source{{URL: "https://peeq.example/video/a", Title: "A video"}}, reg)
	if out != "Source [1]: A video — https://peeq.example/video/a\n\n"+text {
		t.Fatalf("relabeled =\n%s", out)
	}
}

func TestRelabelStructuredSourcesWithoutNumberedItemsAddsHeader(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	out := relabelStructuredSources("Title: A video\nSummary...", []mcp.Source{{URL: "https://peeq.example/?v=a", Title: "A video"}}, reg)
	if !strings.HasPrefix(out, "Source [1]: A video — https://peeq.example/?v=a\n\n") {
		t.Fatalf("missing source header:\n%s", out)
	}
}

// An entry-link server's result reaches the model unnumbered: its entries
// already carry their link on the title, and a "Source [n]" line would ask for
// the marker entryLinkRule forbids. Its sources still feed the drawer.
func TestRelabelWebToolOutputKeepsEntryLinkServerUnnumbered(t *testing.T) {
	sources := []mcp.Source{
		{URL: "https://music.apple.com/ch/song/1", Title: "One"},
		{URL: "https://music.apple.com/ch/song/2", Title: "Two"},
		{URL: "https://music.apple.com/ch/song/3", Title: "Three"},
	}
	text := "- [One](https://music.apple.com/ch/song/1)\n- [Two](https://music.apple.com/ch/song/2)\n- [Three](https://music.apple.com/ch/song/3)"
	e := &Engine{mcp: fakeMCPService{EntryLinksByServer: map[string]bool{"tunewire": true}}}

	reg := newWebSourceRegistryAfter(0)
	if got := e.relabelWebToolOutput("tunewire__search", nil, text, sources, reg); got != text {
		t.Fatalf("entry-link result was numbered:\n%s", got)
	}
	if got := reg.all(); len(got) != 3 || got[0].Title != "One" || got[2].Title != "Three" {
		t.Fatalf("registry = %+v, want the 3 sources", got)
	}

	// An unflagged server keeps today's header.
	reg = newWebSourceRegistryAfter(0)
	got := e.relabelWebToolOutput("other__search", nil, text, sources, reg)
	if !strings.HasPrefix(got, "Source [1]: One — https://music.apple.com/ch/song/1\n") {
		t.Fatalf("unflagged result lacks the header:\n%s", got)
	}
}

// An entry-link server's sources are marked entry on their citation, so the UI
// can tell them from a web source: their link already sits on the entry's title.
func TestRegisterStructuredSourcesMarksEntry(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	registerStructuredSources([]mcp.Source{
		{URL: "https://music.apple.com/ch/song/1", Title: "One"},
		{URL: "https://music.apple.com/ch/song/2", Title: "Two"},
	}, reg)
	got := reg.all()
	if len(got) != 2 || !got[0].Entry || !got[1].Entry {
		t.Fatalf("registry = %+v, want both marked entry", got)
	}
	cits := webSourceCitations(got)
	if len(cits) != 2 || !cits[0].Entry || !cits[1].Entry {
		t.Fatalf("citations = %+v, want both marked entry", cits)
	}
	blob, err := json.Marshal(cits)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(blob), `"entry":true`) {
		t.Fatalf("json lacks entry: %s", blob)
	}
}

// A URL a relabel pass registered earlier is the same entry: the entry-link pass
// raises the flag on it and never adds a second source.
func TestRegisterStructuredSourcesMarksPriorSourceEntry(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	relabelStructuredSources("- a", []mcp.Source{{URL: "https://music.apple.com/ch/song/1", Title: "One"}}, reg)
	before := reg.all()
	if len(before) != 1 || before[0].Entry {
		t.Fatalf("registry = %+v, want one unmarked source", before)
	}
	registerStructuredSources([]mcp.Source{{URL: "https://music.apple.com/ch/song/1", Title: "One"}}, reg)
	got := reg.all()
	if len(got) != 1 || got[0].Index != before[0].Index || !got[0].Entry {
		t.Fatalf("registry = %+v, want the same index marked entry", got)
	}
}

// The UI footnotes an entry by exact equality of the answer's link and the
// citation's URL, so the entry keeps the server's spelling even when a web tool
// registered the same page first in another one (here a trailing slash).
func TestRegisterStructuredSourcesKeepsServerSpelling(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	relabelStructuredSources("- a", []mcp.Source{{URL: "https://music.apple.com/ch/album/x/123/", Title: "X"}}, reg)
	before := reg.all()
	if len(before) != 1 || before[0].Entry || before[0].URL != "https://music.apple.com/ch/album/x/123/" {
		t.Fatalf("registry = %+v, want one unmarked source with the web tool's spelling", before)
	}

	registerStructuredSources([]mcp.Source{{URL: "https://music.apple.com/ch/album/x/123", Title: "X"}}, reg)
	got := reg.all()
	if len(got) != 1 || got[0].Index != before[0].Index {
		t.Fatalf("registry = %+v, want one record at index %d", got, before[0].Index)
	}
	if !got[0].Entry || got[0].URL != "https://music.apple.com/ch/album/x/123" {
		t.Fatalf("record = %+v, want entry with the server's spelling", got[0])
	}
}

// A plain relabel pass leaves the flag false, and the JSON omits the key.
func TestRelabelStructuredSourcesLeavesEntryFalse(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	relabelStructuredSources("- a", []mcp.Source{{URL: "https://peeq.example/?v=a", Title: "A"}}, reg)
	cits := webSourceCitations(reg.all())
	if len(cits) != 1 || cits[0].Entry {
		t.Fatalf("citations = %+v, want one unmarked citation", cits)
	}
	blob, err := json.Marshal(cits)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(blob), `"entry"`) {
		t.Fatalf("json carries entry: %s", blob)
	}
}

// Sources on IP hosts group by host and port: their public-suffix "label" is
// just the last octet, which would merge unrelated self-hosted services.
func TestSiteNameKeepsIPHostsApart(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	reg.add("http://192.168.1.10:8080/a")
	reg.add("http://10.0.1.20:3000/b")
	reg.add("https://docs.github.com/x")
	got := webSourceCitations(reg.all())
	if got[0].Site != "192.168.1.10:8080" || got[1].Site != "10.0.1.20:3000" || got[2].Site != "Github" {
		t.Fatalf("sites = %q, %q, %q", got[0].Site, got[1].Site, got[2].Site)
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

// A shop's product details ride the citation to the product cards; a source
// without them carries none.
func TestStructuredSourceCarriesProduct(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	price := 29.9
	product := &mcp.Product{Price: &price, Currency: "CHF", Rating: 4.7, RatingCount: 853}
	relabelStructuredSources("- a\n- b", []mcp.Source{
		{URL: "https://shop.example/a", Title: "A", Image: "https://shop.example/a.jpg", Product: product},
		{URL: "https://shop.example/b", Title: "B"},
	}, reg)
	got := webSourceCitations(reg.all())
	if got[0].Product == nil || *got[0].Product.Price != 29.9 || got[0].Product.Currency != "CHF" || got[0].Product.RatingCount != 853 {
		t.Fatalf("product = %+v", got[0].Product)
	}
	if got[1].Product != nil {
		t.Fatalf("plain source carries a product: %+v", got[1].Product)
	}
}

func TestRelabelStructuredSourcesSkipsUnusableURLs(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	out := relabelStructuredSources("1. x", []mcp.Source{{URL: "ftp://nope"}}, reg)
	if out != "1. x" || reg.len() != 0 {
		t.Fatalf("out=%q sources=%d, want untouched", out, reg.len())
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
			offered := len(llmClient.Tools) > 0 && hasTool(llmClient.Tools[0], "peeq__search")
			guided := len(llmClient.Histories) > 0 && strings.Contains(llmClient.Histories[0][0].Content, "Search peeq for videos about rust.")
			if offered != c.offered || guided != c.offered {
				t.Fatalf("offered=%v guided=%v, want %v", offered, guided, c.offered)
			}
			if c.offered {
				if called != 1 || !strings.Contains(out.body, "Source [1]: Rust talk") || !strings.Contains(out.body, "peeq · Chan") {
					t.Fatalf("called=%d, body missing relabeled source:\n%s", called, out.body)
				}
				return
			}
			if called != 0 || !strings.Contains(out.body, `unknown tool \"peeq__search\"`) {
				t.Fatalf("denied tool ran (%d calls) or was not refused:\n%s", called, out.body)
			}
		})
	}
}

// A server-titled tool's title reaches the live tool_call event and the
// persisted trace, so the UI can say what the call does.
func TestTurnCarriesToolTitle(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunction{Name: "peeq__get_video", Arguments: `{"id":"abc"}`}}}},
		{Content: "Done."},
	}}
	out := runStoredTurn(t, Config{
		LLM: llmClient,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "peeq__get_video"}}},
			Titles:   map[string]string{"peeq__get_video": "Get a video's summaries"},
			Result:   "summary",
		},
	}, store, "summarize video abc")
	if out.err != nil {
		t.Fatalf("turn error: %v", out.err)
	}
	if !strings.Contains(out.body, `"title":"Get a video's summaries"`) {
		t.Fatalf("tool_call event lacks the title:\n%s", out.body)
	}
	if !strings.Contains(string(store.LastContentBlocks), `"toolTitle":"Get a video's summaries"`) {
		t.Fatalf("persisted blocks lack the tool title: %s", store.LastContentBlocks)
	}
}

// A server limited to other accounts never shows its tool titles, even when
// the model names one of its tools unprompted.
func TestTurnHidesRestrictedServerToolTitle(t *testing.T) {
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "Existing title"}}
	llmClient := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolCallFunction{Name: "peeq__get_video", Arguments: `{"id":"abc"}`}}}},
		{Content: "Done."},
	}}
	out := runStoredTurn(t, Config{
		LLM: llmClient,
		MCP: fakeMCPService{
			ToolList: []llm.Tool{{Type: "function", Function: llm.ToolFunction{Name: "peeq__get_video"}}},
			Titles:   map[string]string{"peeq__get_video": "Get a video's summaries"},
			Users:    map[string][]string{"peeq": {"someone_else"}},
		},
	}, store, "summarize video abc")
	if out.err != nil {
		t.Fatalf("turn error: %v", out.err)
	}
	if strings.Contains(out.body, "Get a video's summaries") || strings.Contains(string(store.LastContentBlocks), "Get a video's summaries") {
		t.Fatalf("a restricted server's title leaked:\n%s\n%s", out.body, store.LastContentBlocks)
	}
}

func hasTool(tools []llm.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Function.Name == name {
			return true
		}
	}
	return false
}
