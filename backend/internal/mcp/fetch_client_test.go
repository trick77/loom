package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/trick77/toolkit/webfetch"
)

// dataHash is the URL-derived suffix dataFileName appends, computed here so a
// name's shape is asserted without hard-coding a hash.
func dataHash(rawURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawURL)))
	return hex.EncodeToString(sum[:3])
}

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
	if tool.Name != "fetch__fetch" || tool.OriginalName != "fetch" {
		t.Fatalf("names = %q / %q, want fetch__fetch / fetch", tool.Name, tool.OriginalName)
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
	if !IsPDFExtractionError(err) || len(failed.Sources) != 0 || len(failed.Files) != 0 {
		t.Fatalf("failed fetch: %+v, %v", failed, err)
	}
}

// A raw CSV, TSV or JSON body becomes one file for run_python, named from the
// URL or the media type; a body that is not a data file stays text only.
func TestFetchClientHandsDataFilesOn(t *testing.T) {
	const csvURL = "https://raw.githubusercontent.com/o/r/main/data/sales 2024.csv"
	cases := []struct {
		name        string
		url         string
		res         webfetch.Result
		wantName    string
		wantMime    string
		wantData    []byte // nil means the raw body
		wantNoFiles bool
	}{
		{
			// raw.githubusercontent.com serves CSV as text/plain: only the
			// URL extension reveals the type.
			name:     "text/plain csv by url extension",
			url:      csvURL,
			res:      webfetch.Result{Raw: true, ContentType: "text/plain", Body: []byte("a,b\n1,2\n"), Text: "a,b"},
			wantName: "sales_2024_" + dataHash(csvURL) + ".csv",
			wantMime: "text/csv",
		},
		{
			name:     "json media type with charset, path without extension",
			url:      "https://a.example/api/v1/items",
			res:      webfetch.Result{Raw: true, ContentType: "application/json; charset=utf-8", Body: []byte(`[1,2]`)},
			wantName: "items_" + dataHash("https://a.example/api/v1/items") + ".json",
			wantMime: "application/json",
		},
		{
			// raw=true on a github blob view returns HTML for a .csv URL: the
			// media type, not the extension, decides.
			name:        "html served at a .csv url is not a file",
			url:         "https://a.example/blob/x.csv",
			res:         webfetch.Result{Raw: true, ContentType: "text/html; charset=utf-8", Body: []byte("<html>")},
			wantNoFiles: true,
		},
		{
			// Windows-1252 bytes are decoded to UTF-8 for the file.
			name:     "windows-1252 body is decoded to utf-8",
			url:      "https://a.example/stadt.csv",
			res:      webfetch.Result{Raw: true, ContentType: "text/csv; charset=windows-1252", Body: []byte("M\xfcnchen")},
			wantName: "stadt_" + dataHash("https://a.example/stadt.csv") + ".csv",
			wantMime: "text/csv",
			wantData: []byte("München"),
		},
		{
			name:     "dotdot path stays safe",
			url:      "https://a.example/..csv",
			wantMime: "text/csv",
			res:      webfetch.Result{Raw: true, ContentType: "text/csv", Body: []byte("a,b\n")},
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
			want := tc.wantData
			if want == nil {
				want = tc.res.Body
			}
			if string(f.Data) != string(want) {
				t.Errorf("data = %q, want %q", f.Data, want)
			}
		})
	}

	// The text stays the model-facing slice; the file carries the whole body.
	res := webfetch.Result{Raw: true, ContentType: "text/csv", Body: []byte("a,b\n1,2\n3,4\n"), Text: "a,b"}
	got, err := fetchResult("https://a.example/data.csv", res, nil)
	if err != nil {
		t.Fatalf("fetchResult error: %v", err)
	}
	if len(got.Files) != 1 || string(got.Files[0].Data) != string(res.Body) || got.Text != res.Text {
		t.Fatalf("fetchResult = %+v, want the whole body as file and the slice as text", got)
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
