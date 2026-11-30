package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/trick77/toolkit/webfetch"
)

func TestFetchClientAdvertisesFetchTool(t *testing.T) {
	client := NewFetchClient("fetch", nil)
	tools, err := client.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools error: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("ListTools returned %d tools, want 1", len(tools))
	}
	tool := tools[0]
	if tool.Name != "fetch__fetch" {
		t.Fatalf("exposed name = %q, want fetch__fetch", tool.Name)
	}
	if tool.OriginalName != "fetch" {
		t.Fatalf("original name = %q, want fetch", tool.OriginalName)
	}
	props, ok := tool.InputSchema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("InputSchema properties missing: %#v", tool.InputSchema)
	}
	for _, key := range []string{"url", "max_length", "start_index", "raw", "include_metadata", "full_page", "selector", "exclude_selectors"} {
		if _, ok := props[key]; !ok {
			t.Errorf("InputSchema missing property %q", key)
		}
	}
	if _, ok := props["extract_pdf"]; ok {
		t.Error("InputSchema must not expose extract_pdf")
	}
	// The schema rides in every turn: no upstream pydantic noise (titles,
	// bounds), and the options are explained once, in the description.
	raw, err := json.Marshal(map[string]any{"description": tool.Description, "schema": tool.InputSchema})
	if err != nil {
		t.Fatal(err)
	}
	for _, noise := range []string{`"title"`, `"exclusiveMaximum"`, `"format"`} {
		if strings.Contains(string(raw), noise) {
			t.Errorf("fetch schema carries %s", noise)
		}
	}
	t.Logf("fetch description+schema: %d bytes", len(raw))
	if len(raw) > 1300 {
		t.Errorf("fetch description+schema = %d bytes, want at most 1300", len(raw))
	}
}

func TestFetchClientCallToolRequiresURL(t *testing.T) {
	client := NewFetchClient("fetch", nil)
	// An empty URL fails before any network access, and the error must be
	// non-nil so the deterministic fetch->obscura fallback fires.
	_, err := client.CallTool(context.Background(), "fetch", map[string]any{})
	if err == nil {
		t.Fatal("CallTool with no url should error")
	}
	if !strings.Contains(err.Error(), "URL is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// A fetched page cites itself through structured sources, like any server's
// result; a failed fetch cites nothing.
// (webfetch refuses loopback, so the outcome is tested past the network.)
func TestFetchClientCitesThePage(t *testing.T) {
	got, err := fetchResult(" https://a.example/page ", webfetch.Result{Text: "page text"}, nil)
	if err != nil || len(got.Sources) != 1 || got.Sources[0].URL != "https://a.example/page" || got.Sources[0].Snippet != "page text" {
		t.Fatalf("result %+v, %v", got, err)
	}
	failed, err := fetchResult("https://a.example", webfetch.Result{}, errors.New("Failed to extract PDF: tika down"))
	if !IsPDFExtractionError(err) || len(failed.Sources) != 0 {
		t.Fatalf("failed fetch: %+v, %v", failed, err)
	}
}

// A raw CSV, TSV or JSON body becomes one file for run_python, named from the
// URL or the media type; a body that is not a data file stays text only.
func TestFetchClientHandsDataFilesOn(t *testing.T) {
	longStem := strings.Repeat("a", 300)
	cases := []struct {
		name        string
		url         string
		res         webfetch.Result
		wantName    string
		wantMime    string
		wantNoFiles bool
	}{
		{
			// raw.githubusercontent.com serves CSV as text/plain: only the
			// URL extension reveals the type.
			name:     "text/plain csv by url extension",
			url:      "https://raw.githubusercontent.com/o/r/main/data/sales 2024.csv",
			res:      webfetch.Result{Raw: true, ContentType: "text/plain", Body: []byte("a,b\n1,2\n"), Text: "a,b"},
			wantName: "sales_2024.csv",
			wantMime: "text/csv",
		},
		{
			name:     "json media type with charset, path without extension",
			url:      "https://a.example/api/v1/items",
			res:      webfetch.Result{Raw: true, ContentType: "application/json; charset=utf-8", Body: []byte(`[1,2]`)},
			wantName: "items.json",
			wantMime: "application/json",
		},
		{
			name:     "json suffix media type",
			url:      "https://a.example/x",
			res:      webfetch.Result{Raw: true, ContentType: "application/vnd.api+json", Body: []byte(`{}`)},
			wantName: "x.json",
			wantMime: "application/json",
		},
		{
			name:     "tsv media type, root path",
			url:      "https://a.example/",
			res:      webfetch.Result{Raw: true, ContentType: "text/tab-separated-values", Body: []byte("a\tb\n")},
			wantName: "fetched.tsv",
			wantMime: "text/tab-separated-values",
		},
		{
			name:        "simplified html is not a file",
			url:         "https://a.example/data.csv",
			res:         webfetch.Result{Raw: false, ContentType: "text/csv", Body: []byte("a,b\n"), Text: "a,b"},
			wantNoFiles: true,
		},
		{
			name:        "raw with empty body is not a file",
			url:         "https://a.example/data.csv",
			res:         webfetch.Result{Raw: true, ContentType: "text/csv", Body: nil},
			wantNoFiles: true,
		},
		{
			name:        "text/plain with a non-data extension is not a file",
			url:         "https://a.example/notes.txt",
			res:         webfetch.Result{Raw: true, ContentType: "text/plain", Body: []byte("hi")},
			wantNoFiles: true,
		},
		{
			name:     "dotdot path stays safe",
			url:      "https://a.example/..csv",
			wantMime: "text/csv",
			res:      webfetch.Result{Raw: true, ContentType: "text/csv", Body: []byte("a,b\n")},
		},
		{
			// A trailing dot would meet the extension's dot and leave "..".
			name:     "trailing dot does not create dotdot",
			url:      "https://a.example/a..csv",
			res:      webfetch.Result{Raw: true, ContentType: "text/csv", Body: []byte("a,b\n")},
			wantName: "a.csv",
			wantMime: "text/csv",
		},
		{
			name:     "overlong stem is cut to a valid name",
			url:      "https://a.example/" + longStem + ".csv",
			res:      webfetch.Result{Raw: true, ContentType: "text/csv", Body: []byte("a,b\n")},
			wantMime: "text/csv",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := fetchedFiles(tc.url, tc.res)
			if tc.wantNoFiles {
				if len(got) != 0 {
					t.Fatalf("fetchedFiles = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("fetchedFiles returned %d files, want 1: %+v", len(got), got)
			}
			f := got[0]
			if tc.wantName != "" && f.Name != tc.wantName {
				t.Errorf("name = %q, want %q", f.Name, tc.wantName)
			}
			if f.MimeType != tc.wantMime {
				t.Errorf("mime = %q, want %q", f.MimeType, tc.wantMime)
			}
			if !toolFileName.MatchString(f.Name) || strings.Contains(f.Name, "..") {
				t.Errorf("name %q is not a safe file name", f.Name)
			}
			if string(f.Data) != string(tc.res.Body) {
				t.Errorf("data = %q, want the raw body", f.Data)
			}
		})
	}

	// The text stays the model-facing slice; the file carries the whole body.
	res := webfetch.Result{Raw: true, ContentType: "text/csv", Body: []byte("a,b\n1,2\n3,4\n"), Text: "a,b"}
	got, err := fetchResult("https://a.example/data.csv", res, nil)
	if err != nil {
		t.Fatalf("fetchResult error: %v", err)
	}
	if len(got.Files) != 1 || string(got.Files[0].Data) != string(res.Body) {
		t.Fatalf("fetchResult files = %+v, want the whole body", got.Files)
	}
	if got.Text != res.Text {
		t.Fatalf("fetchResult text = %q, want the model-facing slice %q", got.Text, res.Text)
	}

	// A failed fetch hands on no files.
	failed, _ := fetchResult("https://a.example/data.csv", webfetch.Result{}, errors.New("boom"))
	if len(failed.Files) != 0 {
		t.Fatalf("failed fetch files = %+v, want none", failed.Files)
	}
}

func TestFetchClientOptionsWirePDFExtractor(t *testing.T) {
	if (NewFetchClient("fetch", nil).(*fetchClient)).options(nil).PDFHandler != nil {
		t.Fatal("no extractor must leave PDFHandler nil")
	}
	extract := func(_ context.Context, body []byte) (string, error) { return "text:" + string(body), nil }
	opts := (NewFetchClient("fetch", extract).(*fetchClient)).options(map[string]any{"raw": true})
	if !opts.Raw {
		t.Fatal("tool arguments must still map onto options")
	}
	got, err := opts.PDFHandler(context.Background(), []byte("%PDF-"))
	if err != nil || got != "text:%PDF-" {
		t.Fatalf("PDFHandler = %q, %v; want the extractor's output", got, err)
	}
}

func TestFetchClientDescriptionMentionsPDFsOnlyWithExtractor(t *testing.T) {
	extract := func(context.Context, []byte) (string, error) { return "", nil }
	if strings.Contains((NewFetchClient("fetch", nil).(*fetchClient)).description(), "PDF") {
		t.Fatal("without an extractor the description must not promise PDF text")
	}
	if !strings.Contains((NewFetchClient("fetch", extract).(*fetchClient)).description(), "PDFs are returned as extracted text") {
		t.Fatal("with an extractor the description must say PDFs are extracted")
	}
}

func TestIsPDFExtractionError(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", PDFExtractionError{Err: errors.New("Failed to extract PDF x")})
	if !IsPDFExtractionError(err) || err.Error() != "wrapped: Failed to extract PDF x" {
		t.Fatalf("IsPDFExtractionError(%v) = false, or the message changed", err)
	}
	if IsPDFExtractionError(errors.New("Failed to fetch x")) {
		t.Fatal("a plain fetch error is not a PDF extraction error")
	}
}

func TestFetchClientCloseIsNil(t *testing.T) {
	if err := NewFetchClient("fetch", nil).Close(); err != nil {
		t.Fatalf("Close() = %v, want nil", err)
	}
}
