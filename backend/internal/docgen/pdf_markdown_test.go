package docgen

import (
	"bytes"
	"strings"
	"testing"
)

func TestRenderMarkdownBodyRendersFormatting(t *testing.T) {
	md := "### Findings\n\n" +
		"Some **bold** and *italic* and `inline` text.\n\n" +
		"1. first\n2. second\n\n" +
		"| Name | Value |\n| --- | --- |\n| A | 1 |\n\n" +
		"```go\npackage main\n```\n"
	html := renderMarkdownBody(md)

	// Structural markdown must render as real HTML elements, not literal tokens.
	for _, want := range []string{
		`<div class="md">`,
		"<h3>Findings</h3>",
		"<strong>bold</strong>",
		"<li>first</li>",
		"<td>A</td>",
		`<pre class="code"><code>`, // fenced code reuses the blocks-path wrapper
	} {
		if !strings.Contains(html, want) {
			t.Errorf("markdown body missing %q\n%s", want, html)
		}
	}

	// The raw markdown tokens must NOT survive as literal text (the reported bug).
	for _, bad := range []string{"### Findings", "**bold**", "```go", "| Name |"} {
		if strings.Contains(html, bad) {
			t.Errorf("raw markdown token leaked into output: %q\n%s", bad, html)
		}
	}
}

func TestRenderMarkdownBodyDropsRawHTML(t *testing.T) {
	// Raw HTML in the source must not survive (WithUnsafe is deliberately off),
	// matching the escape-everything posture of the blocks path.
	html := renderMarkdownBody("hello <script>alert(1)</script> world")
	if strings.Contains(html, "<script>alert(1)") {
		t.Errorf("raw HTML survived markdown render:\n%s", html)
	}
}

func TestPDFFallbackRoutesThroughMarkdown(t *testing.T) {
	// End-to-end via Generate: a content-only payload must reach the renderer as a
	// styled .md body, not the old literal line-parse.
	fake, _ := genWith(t, map[string]any{"content": "## Heading\n\n**bold** body"})
	if !strings.Contains(fake.gotHTML, `<div class="md">`) || !strings.Contains(fake.gotHTML, "<strong>bold</strong>") {
		t.Errorf("content fallback did not use the markdown body:\n%s", fake.gotHTML)
	}
}

func TestPDFUnparseableBlocksGivesSpecificError(t *testing.T) {
	// blocks present but yielding zero usable items, and no content → the error
	// must pinpoint the cause rather than the generic "content or blocks are required".
	_, err := PDFGenerator{}.Generate(GenerateRequest{
		Filename: "f",
		Payload:  map[string]any{"blocks": "not valid json"},
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "none were parseable") {
		t.Errorf("error should identify unparseable blocks, got: %v", err)
	}
}
