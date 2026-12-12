package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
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

func TestToolImagesRejectUnsafeOrBroken(t *testing.T) {
	html := []byte("<!doctype html><script>alert(1)</script>")
	cases := map[string]toolContent{
		"svg is not a raster":      {Type: "image", MimeType: "image/svg+xml", Data: base64.StdEncoding.EncodeToString([]byte("<svg/>"))},
		"bytes disagree with type": {Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(html)},
		"over the size limit":      {Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(pngBytes(2048))},
	}
	for name, item := range cases {
		if kept := toolArtifacts([]toolContent{item}, nil, 1024); len(kept.images) != 0 || kept.droppedImages != 1 {
			t.Errorf("%s: kept %+v, dropped %d", name, kept.images, kept.droppedImages)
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
	kept := toolArtifacts(content, meta, 1024)
	if len(kept.images) != maxToolArtifacts || kept.droppedImages != 2 {
		t.Fatalf("%d images, %d dropped, want %d and 2", len(kept.images), kept.droppedImages, maxToolArtifacts)
	}
	if kept.images[0].Filename != "b.png" {
		t.Errorf("first kept image named %q, want b.png (meta by block position, path stripped)", kept.images[0].Filename)
	}
}
