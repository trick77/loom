package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// pngBytes is a PNG signature plus padding: enough for content sniffing.
func pngBytes(size int) []byte {
	data := make([]byte, size)
	copy(data, "\x89PNG\r\n\x1a\n")
	return data
}

func imageBlock(mimeType string, data []byte) map[string]any {
	return map[string]any{"type": "image", "mimeType": mimeType, "data": base64.StdEncoding.EncodeToString(data)}
}

func imageServer(t *testing.T, data []byte) string {
	t.Helper()
	server, _ := newModernServer(t, func(modernRequest) any {
		return map[string]any{
			"resultType": "complete",
			"content":    []any{map[string]any{"type": "text", "text": "done"}, imageBlock("image/png", data)},
			"structuredContent": map[string]any{"images": []map[string]any{{
				"filename": "cat", "model": "m1", "provider": "p1", "width": 640, "height": 480, "duration_ms": 1234,
			}}},
		}
	})
	return server.URL
}

func TestToolImagesOnlyFromArtifactServers(t *testing.T) {
	url := imageServer(t, pngBytes(64))
	plain := NewRemoteClient("img", ServerConfig{Transport: TransportStreamableHTTP, URL: url}, nil)
	got, err := plain.CallTool(context.Background(), "search", nil)
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got.Text != "done" || len(got.Images) != 0 {
		t.Fatalf("server without artifacts: %#v, want text only", got)
	}

	trusted := NewRemoteClient("img", ServerConfig{Transport: TransportStreamableHTTP, URL: url, Artifacts: true}, nil)
	got, err = trusted.CallTool(context.Background(), "search", nil)
	if err != nil {
		t.Fatalf("CallTool() error: %v", err)
	}
	if got.Text != "done" || len(got.Images) != 1 {
		t.Fatalf("server with artifacts: %#v, want one image", got)
	}
	img := got.Images[0]
	if img.MimeType != "image/png" || img.Extension != "png" || !bytes.Equal(img.Data, pngBytes(64)) ||
		img.Filename != "cat" || img.Model != "m1" || img.Provider != "p1" || img.Width != 640 || img.Height != 480 || img.DurationMs != 1234 {
		t.Fatalf("image = %+v", img)
	}
}

// cost_usd of every images entry is summed, a dropped image's too (the server
// paid for it); a negative, non-finite or mistyped one counts nothing.
func TestToolImagesSumCost(t *testing.T) {
	server, _ := newModernServer(t, func(modernRequest) any {
		return map[string]any{
			"resultType": "complete",
			"content":    []any{imageBlock("image/png", pngBytes(64)), imageBlock("text/html", []byte("<html>"))},
			"structuredContent": map[string]any{"images": []any{
				map[string]any{"filename": "a", "cost_usd": 0.04},
				map[string]any{"filename": "b", "cost_usd": 0.015},
				map[string]any{"cost_usd": -1},
				map[string]any{"cost_usd": "0.5"},
			}},
		}
	})
	client := NewRemoteClient("img", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL, Artifacts: true}, nil)
	got, err := client.CallTool(context.Background(), "generate", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.CostNanoUSD != 55_000_000 {
		t.Fatalf("CostNanoUSD = %d, want 55000000", got.CostNanoUSD)
	}
	if len(got.Images) != 1 || got.Images[0].Filename != "a" {
		t.Fatalf("images = %+v, want the one png", got.Images)
	}
	// A server not trusted with artifacts puts no money on the account.
	plain := NewRemoteClient("img", ServerConfig{Transport: TransportStreamableHTTP, URL: server.URL}, nil)
	if got, err = plain.CallTool(context.Background(), "generate", nil); err != nil || got.CostNanoUSD != 0 {
		t.Fatalf("plain server CostNanoUSD = %d, %v; want 0", got.CostNanoUSD, err)
	}
}

// A picture outgrows the 4 MiB every other server is held to; only a server
// trusted with artifacts may answer that large.
func TestToolImagesLargeResponseOnlyForArtifactServers(t *testing.T) {
	url := imageServer(t, pngBytes(6<<20))
	plain := NewRemoteClient("img", ServerConfig{Transport: TransportStreamableHTTP, URL: url}, nil)
	if _, err := plain.CallTool(context.Background(), "search", nil); err == nil || !strings.Contains(err.Error(), "larger than 4 MiB") {
		t.Fatalf("server without artifacts: err %v, want the 4 MiB cap named", err)
	}
	trusted := NewRemoteClient("img", ServerConfig{Transport: TransportStreamableHTTP, URL: url, Artifacts: true}, nil)
	got, err := trusted.CallTool(context.Background(), "search", nil)
	if err != nil {
		t.Fatalf("server with artifacts: %v", err)
	}
	if len(got.Images) != 1 || len(got.Images[0].Data) != 6<<20 {
		t.Fatalf("images = %d", len(got.Images))
	}
}

// An SSE reply cut off by the cap names the cap, like a JSON one.
func TestSSEReplyOverCapNamesIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"x\":\""))
		_, _ = w.Write(bytes.Repeat([]byte("a"), 5<<20))
		_, _ = w.Write([]byte("\"}}\n\n"))
	}))
	t.Cleanup(server.Close)
	resp, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := decodeRPCResponse(resp, 1, maxRPCResponseBytes); err == nil || !strings.Contains(err.Error(), "larger than 4 MiB") {
		t.Fatalf("err = %v, want the 4 MiB cap named", err)
	}
}

// A JSON reply followed by stray bytes still decodes, as before the cap.
func TestJSONReplyToleratesTrailingBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}} trailing`))
	}))
	t.Cleanup(server.Close)
	resp, err := server.Client().Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got, err := decodeRPCResponse(resp, 1, maxRPCResponseBytes); err != nil || got.ID != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// A server that makes artifacts gets a client timeout long enough to render
// and send an image; others keep the shared client's.
func TestArtifactServerGetsLongerTimeout(t *testing.T) {
	shared := &http.Client{Timeout: 15 * time.Second}
	art := NewRemoteClient("img", ServerConfig{URL: "http://x", Artifacts: true}, shared).(*remoteClient)
	plain := NewRemoteClient("web", ServerConfig{URL: "http://x"}, shared).(*remoteClient)
	if art.httpClient.Timeout != ArtifactCallTimeout || plain.httpClient != shared || shared.Timeout != 15*time.Second {
		t.Fatalf("artifact timeout %v, plain shares client %v, shared %v", art.httpClient.Timeout, plain.httpClient == shared, shared.Timeout)
	}
}

// toolImages is toolArtifacts for a reply of images: what it keeps and how
// many it refused.
func toolImages(content []toolContent, meta []imageMeta, limit int) ([]Image, int) {
	kept := toolArtifacts(content, meta, limit)
	return kept.images, kept.droppedImages
}

func TestToolImagesRejectUnsafeOrBroken(t *testing.T) {
	html := []byte("<!doctype html><script>alert(1)</script>")
	cases := map[string]toolContent{
		"svg is not a raster":        {Type: "image", MimeType: "image/svg+xml", Data: base64.StdEncoding.EncodeToString([]byte("<svg/>"))},
		"bytes disagree with type":   {Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(html)},
		"not base64":                 {Type: "image", MimeType: "image/png", Data: "%%%"},
		"empty":                      {Type: "image", MimeType: "image/png"},
		"over the size limit":        {Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngBytes(2048))},
		"jpeg bytes labelled as png": {Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"))},
	}
	for name, item := range cases {
		if got, dropped := toolImages([]toolContent{item}, nil, 1024); len(got) != 0 || dropped != 1 {
			t.Errorf("%s: kept %+v, dropped %d", name, got, dropped)
		}
	}
}

func TestToolImagesForgiveTypeSpelling(t *testing.T) {
	jpeg := base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"))
	for _, declared := range []string{"image/jpg", "IMAGE/JPEG", "image/jpeg; q=1"} {
		got, _ := toolImages([]toolContent{{Type: "image", MimeType: declared, Data: jpeg}}, nil, 1024)
		if len(got) != 1 || got[0].MimeType != "image/jpeg" || got[0].Extension != "jpg" {
			t.Errorf("%q: %+v", declared, got)
		}
	}
}

func TestToolImagesCappedAndMetaByPosition(t *testing.T) {
	var content []toolContent
	var meta []imageMeta
	for i := range maxToolArtifacts + 2 {
		content = append(content, toolContent{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngBytes(32))})
		meta = append(meta, imageMeta{Filename: string(rune('a' + i))})
	}
	// A dropped block keeps its slot: meta[i] belongs to the i-th image block.
	content[0].MimeType = "image/svg+xml"
	meta[1].Filename = "/tmp/out/b.png"
	got, dropped := toolImages(content, meta, 1024)
	if len(got) != maxToolArtifacts || dropped != 2 {
		t.Fatalf("%d images, %d dropped, want %d and 2", len(got), dropped, maxToolArtifacts)
	}
	if got[0].Filename != "b.png" {
		t.Errorf("first kept image named %q, want b.png (meta by block position, path stripped)", got[0].Filename)
	}
}

// The size limit holds for a reply's images together, not each alone.
func TestToolImagesShareOneSizeLimit(t *testing.T) {
	block := toolContent{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngBytes(600))}
	got, dropped := toolImages([]toolContent{block, block}, nil, 1024)
	if len(got) != 1 || dropped != 1 {
		t.Fatalf("kept %d, dropped %d, want 1 and 1", len(got), dropped)
	}
}

// A mistyped meta field spoils its own entry only.
func TestStructuredImageMetaPerEntry(t *testing.T) {
	meta := structuredImageMeta(json.RawMessage(`{"images":[{"filename":"a","width":"wide"},{"filename":"b","width":640}]}`))
	if len(meta) != 2 || meta[1].Filename != "b" || meta[1].Width != 640 {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestBaseName(t *testing.T) {
	for in, want := range map[string]string{"cat": "cat", " /a/b/cat.png ": "cat.png", `C:\out\cat.png`: "cat.png", "..": "", "/": "", "": ""} {
		if got := baseName(in); got != want {
			t.Errorf("baseName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestToolImagesNeverJoinText(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "a"},
		imageBlock("image/png", pngBytes(32)),
	}})
	var r callToolResult
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	if got := r.toCallResult(true, maxStructuredSources); got.Text != "a" || len(got.Images) != 1 {
		t.Fatalf("got %#v", got)
	}
}

func TestLoadServersFromFileArtifactsOptIn(t *testing.T) {
	path := writeTempFile(t, `{"mcpServers":{
		"img":{"type":"http","url":"http://img:8080/mcp","artifacts":true},
		"web":{"type":"http","url":"http://web:8080/mcp"}
	}}`)
	servers, err := LoadServersFromFile(path, fakeEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if !servers["img"].Artifacts || servers["web"].Artifacts {
		t.Fatalf("artifacts img=%v web=%v, want only the opted-in server", servers["img"].Artifacts, servers["web"].Artifacts)
	}
}
