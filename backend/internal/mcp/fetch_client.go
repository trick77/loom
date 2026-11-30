package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime"
	"net/url"
	"path"
	"strings"

	"golang.org/x/text/encoding/htmlindex"

	"github.com/trick77/toolkit/webfetch"
)

// fetchClientToolName is the server-side (original) name of the single tool the
// in-process fetch client exposes; combined with the server name "fetch" it
// yields the exposed tool name "fetch__fetch" that the rest of the app keys on.
const fetchClientToolName = "fetch"

// fetchClientDescription is the fetch tool description shown to the model. The
// first line is upstream mcp-server-fetch's. Upstream's trailing "Although
// originally you did not have internet access…" paragraph is intentionally
// dropped: it is legacy framing that carries no operational intent and only
// costs tokens in every tool-list injection. This is a deliberate divergence
// from byte-for-byte sidecar parity, kept minimal so tool dispatch is unchanged.
const fetchClientDescription = `Fetches a URL from the internet and extracts its contents as markdown. Set 'raw' for the unsimplified HTML, or 'include_metadata' to prepend a title/author/date block. If the default extraction drops content you need, use 'full_page' (whole page) or 'selector' (a specific CSS region); 'exclude_selectors' strips unwanted elements.`

// fetchClientPDFNote is appended to the description when fetched PDFs are
// extracted, so the model does not reach for 'raw' (which bypasses extraction).
const fetchClientPDFNote = ` PDFs are returned as extracted text; do not set 'raw' for them.`

// PDFExtractionError marks a fetch that failed while extracting a PDF (Tika
// down, timeout, a scan without text). Its message is webfetch's, unchanged.
// The obscura fallback skips these: a headless browser on a PDF URL yields a
// viewer snapshot, not the text.
type PDFExtractionError struct{ Err error }

func (e PDFExtractionError) Error() string { return e.Err.Error() }

func (e PDFExtractionError) Unwrap() error { return e.Err }

// IsPDFExtractionError reports whether err is (or wraps) a PDFExtractionError.
func IsPDFExtractionError(err error) bool {
	var target PDFExtractionError
	return errors.As(err, &target)
}

// fetchClient is an in-process Client that replaces the external fetch MCP
// sidecar. It performs the fetch directly in the backend via the shared
// github.com/trick77/toolkit/webfetch package (a faithful Go port of mcp-server-fetch),
// so no separate container, Python runtime, or stdio bridge is required. It
// advertises exactly one tool, "fetch", with the same schema and behaviour the
// sidecar did, so dispatch, citation, obscura fallback, and usage counting are
// unchanged.
type fetchClient struct {
	serverName string
	pdf        PDFExtractor
}

// NewFetchClient builds the in-process fetch client for the given server name
// (always "fetch" in practice). pdf, when non-nil, extracts fetched PDFs;
// otherwise they come back as webfetch's raw "cannot be simplified" content.
func NewFetchClient(serverName string, pdf PDFExtractor) Client {
	return &fetchClient{serverName: serverName, pdf: pdf}
}

func (c *fetchClient) description() string {
	if c.pdf != nil {
		return fetchClientDescription + fetchClientPDFNote
	}
	return fetchClientDescription
}

func (c *fetchClient) ListTools(context.Context) ([]Tool, error) {
	return []Tool{{
		Name:         ExposedToolName(c.serverName, fetchClientToolName),
		OriginalName: fetchClientToolName,
		Description:  c.description(),
		ServerName:   c.serverName,
		// Upstream's pydantic schema plus webfetch options the sidecar never
		// had (include_metadata, full_page, selector, exclude_selectors). It
		// rides in every turn, so it carries no pydantic noise (titles, bounds,
		// format) and explains the options once, in the description; the
		// arguments are parsed leniently (argInt, argBool) whatever the schema
		// says. PDF extraction is not a model choice: when Tika is configured,
		// fetched PDFs always go to it (see NewFetchClient).
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{"type": "string"},
				"max_length": map[string]any{
					"type":        "integer",
					"default":     5000,
					"description": "Maximum characters returned.",
				},
				"start_index": map[string]any{
					"type":        "integer",
					"default":     0,
					"description": "Continue a truncated fetch from this character.",
				},
				"raw":               map[string]any{"type": "boolean"},
				"include_metadata":  map[string]any{"type": "boolean"},
				"full_page":         map[string]any{"type": "boolean", "description": "Ignored if selector is set."},
				"selector":          map[string]any{"type": "string", "description": "CSS selector."},
				"exclude_selectors": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "CSS selectors to remove."},
			},
			"required": []any{"url"},
		},
	}}, nil
}

func (c *fetchClient) CallTool(ctx context.Context, _ string, arguments map[string]any) (CallResult, error) {
	url, _ := arguments["url"].(string)
	// A non-nil error keeps the fetch->browser fallback working: the dispatch
	// layer treats a CallTool error on fetch__fetch as "try the browser" (turn's
	// fetchBrowserFallback), except for a failed PDF extraction, which is
	// marked so the fallback skips it.
	res, err := webfetch.FetchResult(ctx, url, c.options(arguments))
	return fetchResult(url, res, err)
}

// fetchResult is a fetch's outcome as a tool result. The page cites itself,
// as any server's result would (structuredContent.sources), its text the
// source's snippet; a failure cites nothing, a failed PDF extraction is
// marked for the fallback to skip. A raw data file (CSV, TSV, JSON) also
// rides along as a file for run_python to read.
func fetchResult(url string, res webfetch.Result, err error) (CallResult, error) {
	url = strings.TrimSpace(url)
	if err != nil {
		if strings.HasPrefix(err.Error(), "Failed to extract PDF") {
			err = PDFExtractionError{Err: err}
		}
		return CallResult{Text: res.Text}, err
	}
	return CallResult{
		Text:    res.Text,
		Sources: []Source{{URL: url, Snippet: res.Text}},
		Files:   fetchedFiles(url, res),
	}, nil
}

// fetchedFiles returns the raw data file a fetch carried, for run_python to
// read during the turn, or nil. Only a raw body counts: a simplified page is
// Markdown, and a PDF without extractor is handled elsewhere. The kind comes
// from the media type, but the URL's path extension counts too: raw data hosts
// (raw.githubusercontent.com) serve CSV as text/plain, and that body is the
// one case that must still become a file. Per-turn caps live in turn's
// keepToolFiles, not here.
func fetchedFiles(rawURL string, res webfetch.Result) []File {
	if !res.Raw || len(res.Body) == 0 {
		return nil
	}
	rawURL = strings.TrimSpace(rawURL)
	ext, mimeType, ok := dataKind(res.ContentType, rawURL)
	if !ok {
		return nil
	}
	return []File{{Name: dataFileName(rawURL, ext), MimeType: mimeType, Data: decodeBody(res.Body, res.ContentType)}}
}

// dataKind maps a response's media type, or the URL's path extension, to the
// data file's extension and MIME type. The media type decides first; the URL
// extension only counts when the type is generic or absent, so a raw page
// served under a .csv URL (a github blob view sends text/html with raw=true)
// is not mistaken for a data file.
func dataKind(contentType, rawURL string) (ext, mimeType string, ok bool) {
	media, _, _ := mime.ParseMediaType(contentType)
	media = strings.ToLower(strings.TrimSpace(media))
	switch media {
	case "text/csv":
		return ".csv", "text/csv", true
	case "text/tab-separated-values":
		return ".tsv", "text/tab-separated-values", true
	case "application/json":
		return ".json", "application/json", true
	}
	if strings.HasSuffix(media, "+json") {
		return ".json", "application/json", true
	}
	switch media {
	case "", "text/plain", "application/octet-stream", "binary/octet-stream":
	default:
		return "", "", false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", false
	}
	switch strings.ToLower(path.Ext(u.Path)) {
	case ".csv":
		return ".csv", "text/csv", true
	case ".tsv":
		return ".tsv", "text/tab-separated-values", true
	case ".json":
		return ".json", "application/json", true
	}
	return "", "", false
}

// decodeBody converts a raw body to UTF-8 when its Content-Type names a
// non-UTF-8, non-ASCII charset. An unknown charset or a decode error keeps the
// bytes as the server sent them; Text, not this, is what the model reads.
func decodeBody(body []byte, contentType string) []byte {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return body
	}
	charset := strings.ToLower(strings.TrimSpace(params["charset"]))
	if charset == "" || charset == "utf-8" || charset == "us-ascii" {
		return body
	}
	enc, err := htmlindex.Get(charset)
	if err != nil {
		return body
	}
	decoded, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return body
	}
	return decoded
}

// dataFileName builds a sandbox-safe file name from a URL's last path segment:
// the extension is stripped, every character outside [A-Za-z0-9._-] becomes
// "_", a leading non-alphanumeric is trimmed, and a short hash of the URL keeps
// two same-named files apart. The stem alone is cut so the whole name stays
// within toolFileName's 100 characters. ".." never survives (it would escape
// the sandbox's input directory), and an empty stem becomes "fetched".
func dataFileName(rawURL, ext string) string {
	stem := ""
	if u, err := url.Parse(rawURL); err == nil {
		base := path.Base(u.Path)
		stem = strings.TrimSuffix(base, path.Ext(base))
	}
	var b strings.Builder
	for _, r := range stem {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	name := strings.TrimLeft(b.String(), "._-")
	name = strings.ReplaceAll(name, "..", "_")
	name = strings.TrimRight(name, "._-")
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawURL)))
	suffix := "_" + hex.EncodeToString(sum[:3])
	if limit := 100 - len(ext) - len(suffix); len(name) > limit {
		name = name[:limit]
	}
	if name == "" {
		name = "fetched"
	}
	return name + suffix + ext
}

// options maps the tool arguments onto webfetch.Options.
func (c *fetchClient) options(arguments map[string]any) webfetch.Options {
	return webfetch.Options{
		MaxLength:        argInt(arguments, "max_length"),
		StartIndex:       argInt(arguments, "start_index"),
		Raw:              argBool(arguments, "raw"),
		IncludeMetadata:  argBool(arguments, "include_metadata"),
		FullPage:         argBool(arguments, "full_page"),
		Selector:         argString(arguments, "selector"),
		ExcludeSelectors: argStringSlice(arguments, "exclude_selectors"),
		PDFHandler:       c.pdf,
	}
}

func (c *fetchClient) Close() error { return nil }

// argInt coerces a JSON tool argument (which arrives as float64) to an int.
// Missing or non-numeric values yield 0, which webfetch.Fetch treats as the
// upstream default.
func argInt(args map[string]any, key string) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}

// argBool coerces a JSON tool argument to a bool; missing/non-bool yields false.
func argBool(args map[string]any, key string) bool {
	b, _ := args[key].(bool)
	return b
}

// argString coerces a JSON tool argument to a string; missing/non-string yields "".
func argString(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return s
}

// argStringSlice coerces a JSON tool argument (a []any of strings) to []string,
// skipping non-string and empty entries. Missing/non-array yields nil.
func argStringSlice(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}
