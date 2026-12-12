package docgen

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGotenbergConvert_PostsMultipart(t *testing.T) {
	var gotPath, gotHTML, gotPrintBg string
	var sawFont bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
		}
		gotPrintBg = r.FormValue("printBackground")
		for _, fh := range r.MultipartForm.File["files"] {
			if fh.Filename == "index.html" {
				f, _ := fh.Open()
				b, _ := io.ReadAll(f)
				gotHTML = string(b)
			}
			if strings.HasSuffix(fh.Filename, ".ttf") {
				sawFont = true
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("%PDF-1.7 mock"))
	}))
	defer srv.Close()

	c := NewGotenbergClient(GotenbergConfig{BaseURL: srv.URL})
	pdf, err := c.Convert(context.Background(), "<html>hi</html>",
		[]gotenbergAsset{{Filename: "Go-Mono.ttf", Data: []byte("font")}}, defaultConvertOptions())
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if string(pdf) != "%PDF-1.7 mock" {
		t.Errorf("pdf = %q", pdf)
	}
	if gotPath != "/forms/chromium/convert/html" {
		t.Errorf("path = %q", gotPath)
	}
	if gotHTML != "<html>hi</html>" {
		t.Errorf("index.html body = %q", gotHTML)
	}
	if gotPrintBg != "true" {
		t.Errorf("printBackground = %q, want true", gotPrintBg)
	}
	if !sawFont {
		t.Error("font asset was not uploaded")
	}
}

func TestGotenbergConvert_SurfacesBadRequestBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("malformed markup"))
	}))
	defer srv.Close()
	_, err := NewGotenbergClient(GotenbergConfig{BaseURL: srv.URL}).Convert(context.Background(), "x", nil, defaultConvertOptions())
	if err == nil || !strings.Contains(err.Error(), "malformed markup") {
		t.Errorf("400 body not surfaced: %v", err)
	}
}

func TestGotenbergPing(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if err := NewGotenbergClient(GotenbergConfig{BaseURL: srv.URL}).Ping(context.Background()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if gotPath != "/health" {
		t.Errorf("path = %q, want /health", gotPath)
	}
}
