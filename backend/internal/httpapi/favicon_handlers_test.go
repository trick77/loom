package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trick77/toolkit/webfetch"
)

// faviconServer builds a server whose fetch client has no SSRF guard, so tests can
// use loopback httptest upstreams. The guard itself is unit-tested in
// TestGuardPublicAddr. faviconService is stubbed to "" so the last-resort branch
// never reaches the real Google service.
func faviconServer(t *testing.T) *server {
	t.Helper()
	return &server{
		faviconCacheDir: t.TempDir(),
		faviconClient:   &http.Client{},
		faviconService:  func(string) string { return "" },
	}
}

func getFavicon(t *testing.T, s *server, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/favicon?u="+url.QueryEscape(target), nil)
	rec := httptest.NewRecorder()
	s.handleFavicon(rec, req)
	return rec
}

// writePNG writes a tiny fake PNG.
func writePNG(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write([]byte("\x89PNG\r\n\x1a\nfake"))
}

// writePNGBytes serves an already-encoded PNG.
func writePNGBytes(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(body)
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// placeholderIconPNG mimics the favicon service's "no icon for this site" answer: a
// pure-black glyph on a fully transparent background, invisible on the dark UI.
func placeholderIconPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := 8; y < 24; y++ {
		for x := 8; x < 24; x++ {
			img.Set(x, y, color.RGBA{A: 255})
		}
	}
	return encodePNG(t, img)
}

// serviceFaviconServer builds a server whose last-resort favicon service points at
// serviceURL instead of Google's.
func serviceFaviconServer(t *testing.T, serviceURL string) *server {
	t.Helper()
	s := faviconServer(t)
	s.faviconService = func(string) string { return serviceURL }
	return s
}

// bareSite serves a page with no icon links and 404s every icon path, so resolution
// always falls through to the last-resort service.
func bareSite() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><head></head></html>"))
			return
		}
		http.NotFound(w, r)
	}
}

func TestHandleFavicon_rejectsServicePlaceholderIcon(t *testing.T) {
	// Given a site whose every icon candidate 404s (bot protection, in practice) and a
	// favicon service that answers 200 with its placeholder globe.
	placeholder := placeholderIconPNG(t)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writePNGBytes(w, placeholder)
	}))
	defer service.Close()
	upstream := httptest.NewServer(bareSite())
	defer upstream.Close()
	s := serviceFaviconServer(t, service.URL+"/s2")

	// When the icon is requested.
	rec := getFavicon(t, s, upstream.URL+"/wiki/Page")

	// Then it is treated as "no icon", so the frontend draws its letter avatar
	// instead of an invisible black glyph.
	if rec.Code == http.StatusOK {
		t.Fatal("the service placeholder must not be served as an icon")
	}
	host := mustHost(t, upstream.URL)
	if _, _, ok := s.faviconCached(faviconCacheKey(host)); ok {
		t.Fatal("the placeholder must not be cached")
	}
}

func TestHandleFavicon_remembersUnresolvableSite(t *testing.T) {
	// Given a site where every candidate 404s.
	var probes int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes++
		bareSite()(w, r)
	}))
	defer upstream.Close()
	s := faviconServer(t)

	// When it is requested twice.
	first := getFavicon(t, s, upstream.URL+"/")
	after := probes
	second := getFavicon(t, s, upstream.URL+"/other")

	// Then the second request is answered from the miss marker without re-probing,
	// and both tell the browser to stop re-asking for a while.
	if first.Code == http.StatusOK || second.Code == http.StatusOK {
		t.Fatalf("want non-2xx twice, got %d/%d", first.Code, second.Code)
	}
	if probes != after {
		t.Fatalf("second request re-probed the site (%d extra requests)", probes-after)
	}
	if got := second.Header().Get("Cache-Control"); got != faviconMissCacheControl {
		t.Fatalf("cache-control = %q, want %q", got, faviconMissCacheControl)
	}
}

func TestHandleFavicon_doesNotRememberACancelledResolve(t *testing.T) {
	// Given a site that would resolve fine, but a client that goes away mid-resolve
	// (its <img> removed on a thread switch) — every candidate fetch then fails with
	// the dead context, exactly as an iconless site's probes do.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			writePNG(w)
			return
		}
		bareSite()(w, r)
	}))
	defer upstream.Close()
	s := faviconServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/favicon?u="+url.QueryEscape(upstream.URL+"/"), nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	s.handleFavicon(rec, req)

	// Then the failure is not remembered: a dead context says nothing about the
	// site's icons, and a 6h marker would blank a good favicon for every other client.
	if rec.Code == http.StatusOK {
		t.Fatalf("want non-2xx for a cancelled resolve, got %d", rec.Code)
	}
	marker := filepath.Join(s.faviconCacheDir, faviconCacheKey(mustHost(t, upstream.URL))+".miss")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("a cancelled resolve must not be recorded as a miss")
	}
	// And the next request resolves the site normally.
	if rec := getFavicon(t, s, upstream.URL+"/"); rec.Code != http.StatusOK {
		t.Fatalf("want 200 on the retry, got %d", rec.Code)
	}
}

func mustHost(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return strings.ToLower(u.Host)
}

func TestHandleFavicon_resolvesFaviconIcoAndServesFromDisk(t *testing.T) {
	// Given a bare site with no icon links and no apple-touch icon, only /favicon.ico.
	var icoHits int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html><head></head><body>hi</body></html>"))
		case "/favicon.ico":
			icoHits++
			writePNG(w)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s := faviconServer(t)

	// When the site's page is requested twice (via different paths on the same host).
	first := getFavicon(t, s, upstream.URL+"/some/article")
	second := getFavicon(t, s, upstream.URL+"/another/page")

	// Then both succeed, but the icon is fetched only once (second served from disk,
	// keyed by host regardless of the differing paths).
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("want 200/200, got %d/%d", first.Code, second.Code)
	}
	if got := first.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("content-type = %q, want image/png", got)
	}
	if got := first.Header().Get("Cache-Control"); got != faviconCacheControl {
		t.Fatalf("cache-control = %q, want %q", got, faviconCacheControl)
	}
	if first.Header().Get("ETag") == "" {
		t.Fatal("missing ETag")
	}
	if icoHits != 1 {
		t.Fatalf("favicon.ico hits = %d, want 1 (second must be cached)", icoHits)
	}
}

func TestHandleFavicon_skipsSVGCandidates(t *testing.T) {
	// The only declared icon is an SVG (rejected); resolution must fall through to
	// /favicon.ico rather than serve the SVG.
	var svgFetched bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, `<html><head><link rel="icon" href="/icon.svg"></head></html>`)
		case "/icon.svg":
			svgFetched = true
			w.Header().Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
		case "/favicon.ico":
			writePNG(w)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s := faviconServer(t)

	rec := getFavicon(t, s, upstream.URL+"/")
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("want 200 image/png (fell through to favicon.ico), got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if svgFetched {
		t.Fatal("SVG candidate must never be fetched")
	}
}

// The production client dials through the SSRF guard; every other favicon test
// swaps it out to reach its loopback upstream.
func TestFaviconDefaultClientRefusesLoopback(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("loopback upstream was reached")
	}))
	defer upstream.Close()

	resp, err := faviconDefaultClient.Get(upstream.URL)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("faviconDefaultClient reached a loopback server")
	}
}

// The addresses the favicon fetch relies on, so a webfetch bump that changes
// any of them fails here.
func TestFaviconGuardAddresses(t *testing.T) {
	for _, tc := range []struct {
		addr    string
		blocked bool
	}{
		{"127.0.0.1:80", true},
		{"10.0.0.5:443", true},
		{"169.254.169.254:80", true}, // cloud metadata endpoint
		{"[::ffff:10.0.0.1]:80", true},
		{"example.com:443", true}, // must be a literal IP at dial time
		{"93.184.216.34:443", false},
	} {
		err := webfetch.GuardedControl("tcp", tc.addr, nil)
		if blocked := err != nil; blocked != tc.blocked {
			t.Errorf("GuardedControl(%q) blocked = %v, want %v (err %v)", tc.addr, blocked, tc.blocked, err)
		}
	}
}

func TestHandleFavicon_setsHardeningHeaders(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" {
			writePNG(w)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	}))
	defer upstream.Close()
	s := faviconServer(t)

	rec := getFavicon(t, s, upstream.URL+"/")
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing Content-Security-Policy")
	}
}

func TestHandleFavicon_badRequests(t *testing.T) {
	s := faviconServer(t)
	for _, tc := range []struct {
		name, target string
	}{
		{"unsupported-scheme", "ftp://example.com/x.ico"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/favicon?u="+url.QueryEscape(tc.target), nil)
			rec := httptest.NewRecorder()
			s.handleFavicon(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("want 400, got %d", rec.Code)
			}
		})
	}
}

// Icon links are taken from a page the *user* named, and the resolved icon is
// cached under the page's host for every user. A page declaring an icon on a
// foreign host could therefore plant that host's image (or an arbitrary URL
// fetch) under any site's cache entry; declared candidates must stay on the
// page's own host.
func TestHandleFavicon_ignoresIconDeclaredOnForeignHost(t *testing.T) {
	var foreignHits int
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignHits++
		writePNG(w)
	}))
	defer foreign.Close()
	var served string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, `<html><head>
				<link rel="apple-touch-icon" sizes="180x180" href="%s/touch.png">
				<link rel="icon" href="/favicon.ico">
			</head></html>`, foreign.URL)
		case "/favicon.ico":
			served = "favicon"
			writePNG(w)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()
	s := faviconServer(t)

	rec := getFavicon(t, s, upstream.URL+"/")
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if foreignHits != 0 {
		t.Fatalf("foreign icon host was fetched %d times, want 0", foreignHits)
	}
	if served != "favicon" {
		t.Fatalf("resolved icon = %q, want the site's own favicon", served)
	}
}
