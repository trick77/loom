package docgen

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// fakeRenderer is a pdfRenderer stub that records what it was asked to convert.
type fakeRenderer struct {
	gotHTML   string
	gotAssets []gotenbergAsset
	ret       []byte
}

func (f *fakeRenderer) Convert(_ context.Context, html string, assets []gotenbergAsset, _ convertOptions) ([]byte, error) {
	f.gotHTML = html
	f.gotAssets = assets
	return f.ret, nil
}

func genWith(t *testing.T, payload map[string]any) (*fakeRenderer, []byte) {
	t.Helper()
	fake := &fakeRenderer{ret: []byte("%PDF-1.7 fake")}
	var out bytes.Buffer
	meta, err := PDFGenerator{client: fake}.Generate(GenerateRequest{Filename: "f", Payload: payload}, &out)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if meta.Extension != "pdf" || meta.MIMEType != "application/pdf" {
		t.Fatalf("meta = %#v", meta)
	}
	return fake, out.Bytes()
}

func TestPDFGeneratorWritesConvertedBytes(t *testing.T) {
	fake, out := genWith(t, map[string]any{"title": "Quarterly Report", "content": "# Summary\n\nRevenue increased."})
	if !bytes.Equal(out, []byte("%PDF-1.7 fake")) {
		t.Fatalf("output = %q, want the renderer's bytes", out)
	}
	if !strings.Contains(fake.gotHTML, "Quarterly Report") {
		t.Errorf("HTML missing title: %s", fake.gotHTML)
	}
	if len(fake.gotAssets) == 0 {
		t.Error("expected font assets to be uploaded")
	}
}

func TestRenderHTMLTypedBlocks(t *testing.T) {
	html := renderHTML("Report", "sub", []pdfBlock{
		{Type: "heading", Level: 1, Text: "Summary"},
		{Type: "paragraph", Text: "All good."},
		{Type: "bullets", Items: []string{"one", "two"}},
		{Type: "table", Rows: [][]string{{"Name", "Value"}, {"A", "1"}}},
		{Type: "columns", Left: []string{"L1"}, Right: []string{"R1"}},
		{Type: "callout", Text: "note"},
		{Type: "code", Text: "┌─┐"},
	})
	for _, want := range []string{
		`<div class="band"><h1>Report</h1>`, `<p class="subtitle">sub</p>`, "<h2>Summary</h2>", `<p class="body">All good.</p>`,
		"<ul><li>one</li><li>two</li></ul>", "<table><thead><tr><th>Name</th><th>Value</th></tr></thead>",
		"<tbody><tr><td>A</td><td>1</td></tr></tbody>", `<div class="cols">`, `<div class="callout">note</div>`, "┌─┐",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML missing %q\n%s", want, html)
		}
	}
}

func TestRenderHTMLEscapes(t *testing.T) {
	// Cover every block type that carries model text, so no branch reaches HTML raw.
	inj := `<script>alert(1)</script>`
	html := renderHTML("<t>"+inj, "sub "+inj, []pdfBlock{
		{Type: "heading", Level: 1, Text: "h " + inj},
		{Type: "paragraph", Text: inj + ` & "x"`},
		{Type: "bullets", Items: []string{"b " + inj}},
		{Type: "table", Rows: [][]string{{"<b>h</b>"}, {"cell " + inj}}},
		{Type: "columns", Left: []string{"L " + inj}, Right: []string{"R " + inj}},
		{Type: "callout", Text: "c " + inj},
		// The language-tagged code path emits chroma's raw HTML.
		{Type: "code", Language: "go", Text: `x := "` + inj + `"`},
	})
	if strings.Contains(html, "<script>alert(1)") {
		t.Fatalf("unescaped script survived:\n%s", html)
	}
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt;", "&amp;", "&lt;b&gt;h&lt;/b&gt;"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing escaped %q", want)
		}
	}
}

func TestRenderHTMLMarkers(t *testing.T) {
	html := renderHTML("T", "", []pdfBlock{
		{Type: "paragraph", Text: "the ✓ mark and ✗ and emoji ✅ ❌"},
	})
	if got := strings.Count(html, `<span class="mark-ok">✓</span>`); got != 2 { // ✓ and ✅→✓
		t.Errorf("mark-ok count = %d, want 2\n%s", got, html)
	}
	if got := strings.Count(html, `<span class="mark-no">✗</span>`); got != 2 { // ✗ and ❌→✗
		t.Errorf("mark-no count = %d, want 2", got)
	}
}
