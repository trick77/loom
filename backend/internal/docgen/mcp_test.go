package docgen

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFileName(t *testing.T) {
	for _, tc := range []struct{ display, ext, want string }{
		{"notes", "md", "notes.md"},
		{"notes.txt", "md", "notes.md"},
		{"Q3 v1.2 summary", "pdf", "Q3 v1.2 summary.pdf"},
		{"/tmp/out/q3 report", "pdf", "q3 report.pdf"},
		{"..", "pdf", "artifact.pdf"},
	} {
		if got := fileName(tc.display, tc.ext); got != tc.want {
			t.Errorf("fileName(%q, %q) = %q, want %q", tc.display, tc.ext, got, tc.want)
		}
	}
}

func TestGenerateResults(t *testing.T) {
	ctx := context.Background()
	got := generate(ctx, TextGenerator{}, json.RawMessage(`{"filename":"a/b/notes","extension":"md","content":"# Hi"}`))
	if got.IsError || len(got.Files) != 1 || got.Text != "" {
		t.Fatalf("result %+v", got)
	}
	f := got.Files[0]
	if f.Name != "notes.md" || f.MimeType != "text/markdown; charset=utf-8" || string(f.Data) != "# Hi" {
		t.Fatalf("file %+v", f)
	}
	if got := generate(ctx, TextGenerator{}, json.RawMessage(`null`)); !got.IsError || !strings.Contains(got.Text, "content is required") {
		t.Errorf("no content: %+v", got)
	}
}

func TestMCPServerServesEveryGenerator(t *testing.T) {
	srv := MCPServer([]Generator{TextGenerator{}, XLSXGenerator{}}, "test")
	if srv.Name != ServerName || srv.MaxBlobBytes != MaxFileBytes || len(srv.Tools) != 2 {
		t.Fatalf("server %+v", srv)
	}
	tool := srv.Tools[1]
	if tool.Name != "create_xlsx_file" || tool.MaxArgBytes < 6*MaxGeneratedInputBytes || tool.Schema["type"] != "object" {
		t.Fatalf("tool %+v", tool)
	}
	if res := tool.Run(context.Background(), json.RawMessage(`{"filename":"t","rows":[["a"]]}`)); res.IsError || len(res.Files) != 1 || res.Files[0].Name != "t.xlsx" {
		t.Fatalf("run %+v", res)
	}
}
