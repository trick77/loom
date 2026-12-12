package httpapi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/auth"
)

func TestListArtifactsReturnsCurrentUsersArtifacts(t *testing.T) {
	server := newAuthenticatedServer(t, Deps{
		Artifacts: fakeArtifactStore{Artifacts: []artifact.Artifact{
			{
				ID:              "art_1",
				UserID:          "user_1",
				ThreadID:        "thread_1",
				DisplayFilename: "robot.png",
				MIMEType:        "image/png",
				SizeBytes:       842000,
				Source:          "assistant_generated",
				CreatedAt:       time.Date(2026, 6, 10, 9, 0, 0, 0, time.UTC),
				DownloadURL:     "/api/artifacts/art_1/download",
			},
			{
				ID:              "art_2",
				UserID:          "user_2",
				ThreadID:        "thread_2",
				DisplayFilename: "other.png",
				MIMEType:        "image/png",
				SizeBytes:       10,
				Source:          "uploaded",
				CreatedAt:       time.Date(2026, 6, 10, 10, 0, 0, 0, time.UTC),
				DownloadURL:     "/api/artifacts/art_2/download",
			},
		}},
	})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodGet, "/api/artifacts?type=images&sort=modified&order=desc&search=robot", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var got artifactListResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Items) != 1 {
		t.Fatalf("len(response items) = %d, want 1: %#v", len(got.Items), got)
	}
	if got.Items[0].ID != "art_1" || got.Items[0].DisplayFilename != "robot.png" || got.Items[0].ModifiedAt.IsZero() {
		t.Fatalf("response item = %#v", got.Items[0])
	}
	if got.NextCursor != nil {
		t.Fatalf("nextCursor = %q, want nil for a partial page", *got.NextCursor)
	}
}

func TestListArtifactsParsesPeriodAndReportsThreadTitle(t *testing.T) {
	var listed artifact.ListOptions
	server := newAuthenticatedServer(t, Deps{
		Artifacts: fakeArtifactStore{
			Artifacts: []artifact.Artifact{
				{ID: "art_1", UserID: "user_1", ThreadID: "thread_1", DisplayFilename: "a.png", MIMEType: "image/png"},
				{ID: "art_2", UserID: "user_1", DisplayFilename: "b.txt", MIMEType: "text/plain"},
			},
			ThreadTitles: map[string]string{"thread_1": "Quarterly planning"},
			Listed:       &listed,
		},
	})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodGet,
		"/api/artifacts?search=plan&since=2026-10-01T02%3A00%3A00%2B02%3A00&until=2026-11-01T00%3A00%3A00.000Z", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	wantSince := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	wantUntil := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if !listed.Since.Equal(wantSince) || !listed.Until.Equal(wantUntil) || listed.Search != "plan" {
		t.Fatalf("listed options = %+v, want since %v until %v search plan", listed, wantSince, wantUntil)
	}

	var raw struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&raw); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(raw.Items) != 2 {
		t.Fatalf("items = %#v, want 2", raw.Items)
	}
	if raw.Items[0]["threadTitle"] != "Quarterly planning" {
		t.Fatalf("threadTitle = %#v, want the thread's title", raw.Items[0]["threadTitle"])
	}
	if _, present := raw.Items[1]["threadTitle"]; present {
		t.Fatalf("thread-less item carries threadTitle: %#v", raw.Items[1])
	}

	// Absent bounds stay zero.
	rec = httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodGet, "/api/artifacts", ""))
	if rec.Code != http.StatusOK || !listed.Since.IsZero() || !listed.Until.IsZero() {
		t.Fatalf("status = %d listed = %+v, want 200 and open bounds", rec.Code, listed)
	}
}

func TestArtifactSummaryReturnsMonthsAndOlderCount(t *testing.T) {
	var summarized artifact.SummaryOptions
	server := newAuthenticatedServer(t, Deps{
		Artifacts: fakeArtifactStore{
			SummaryResult: artifact.Summary{OlderCount: 7, Months: []artifact.MonthCount{
				{Month: "2026-11", Count: 3}, {Month: "2026-09", Count: 12},
			}},
			Summarized: &summarized,
		},
	})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodGet, "/api/artifacts/summary?since=2026-10-26T00%3A00%3A00Z&type=images", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if summarized.Type != artifact.ListTypeImages || !summarized.Since.Equal(time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("summary options = %+v", summarized)
	}
	// No tz cuts the months in UTC.
	if summarized.Location != time.UTC {
		t.Fatalf("summary location = %v, want UTC", summarized.Location)
	}
	if got, want := rec.Body.String(), `{"olderCount":7,"months":[{"month":"2026-11","count":3},{"month":"2026-09","count":12}]}`+"\n"; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestUploadImageAttachmentEnforcesThreadImageLimit(t *testing.T) {
	items := make([]artifact.Artifact, 0, 10)
	for i := 0; i < 10; i++ {
		items = append(items, artifact.Artifact{
			ID:              "art_limit",
			UserID:          "user_1",
			ThreadID:        "thread_1",
			DisplayFilename: "image.png",
			MIMEType:        "image/png",
			Source:          "user_uploaded",
		})
	}
	server := newAuthenticatedServer(t, Deps{
		Artifacts: fakeArtifactStore{Artifacts: items},
	})

	body, contentType := multipartUploadBody(t, "file", "next.png", "image/png", []byte("png"))
	req := authenticatedRequest(http.MethodPost, "/api/artifacts/images/upload", body.String())
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()

	server.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// An image declaring more pixels than imagescale will decode is refused at
// upload, so it never reaches a model at full size.
func TestUploadImageAttachmentRejectsTooManyPixels(t *testing.T) {
	server := newAuthenticatedServer(t, Deps{
		Artifacts: fakeArtifactStore{},
		UsersDir:  t.TempDir(),
	})

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 20000)
	binary.BigEndian.PutUint32(ihdr[4:8], 20000)
	ihdr[8], ihdr[9] = 8, 2 // 8-bit truecolor
	huge := []byte("\x89PNG\r\n\x1a\n")
	huge = binary.BigEndian.AppendUint32(huge, uint32(len(ihdr)))
	huge = append(huge, "IHDR"...)
	huge = append(huge, ihdr...)
	huge = binary.BigEndian.AppendUint32(huge, crc32.ChecksumIEEE(append([]byte("IHDR"), ihdr...)))

	body, contentType := multipartUploadBody(t, "file", "huge.png", "image/png", huge)
	req := httptest.NewRequest(http.MethodPost, "/api/artifacts/images/upload", body)
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: "tok"})
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()

	server.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
}

// An upload that backs a knowledge document must go through the document
// delete: removing only the artifact left the document embedded, so its chunks
// kept feeding answers after the user deleted the file.
func TestDeleteArtifactDeletesTheDocumentItBacks(t *testing.T) {
	deleted := []string{}
	store := fakeArtifactStore{
		Deleted: &deleted,
		Artifacts: []artifact.Artifact{
			{ID: "art_1", UserID: "user_1", VolumeRelPath: "files/uploads/a.pdf", DisplayFilename: "a.pdf", MIMEType: "application/pdf"},
		},
	}
	docs := &fakeDocumentService{BackingArtifactID: "art_1"}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, Documents: docs, UsersDir: t.TempDir()})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodDelete, "/api/artifacts/art_1", ""))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if len(docs.DeletedForArtifact) != 1 || docs.DeletedForArtifact[0] != "art_1" {
		t.Fatalf("document deletes = %v, want the one backed by art_1", docs.DeletedForArtifact)
	}
}

func TestDeleteArtifactRejectsAnotherUsersArtifact(t *testing.T) {
	deleted := []string{}
	store := fakeArtifactStore{
		Deleted: &deleted,
		Artifacts: []artifact.Artifact{
			{ID: "art_2", UserID: "user_2", VolumeRelPath: "art_2.png", DisplayFilename: "b.png"},
		},
	}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: t.TempDir()})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodDelete, "/api/artifacts/art_2", ""))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d body = %s, want 404 for another user's artifact", rec.Code, rec.Body.String())
	}
	if len(deleted) != 0 {
		t.Fatalf("deleted = %v, want none for a foreign artifact", deleted)
	}
}

func TestRenameArtifactUpdatesNameForOwner(t *testing.T) {
	store := fakeArtifactStore{Artifacts: []artifact.Artifact{
		{ID: "art_1", UserID: "user_1", DisplayFilename: "old.md", MIMEType: "text/markdown"},
	}}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: t.TempDir()})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodPatch, "/api/artifacts/art_1", `{"displayFilename":"new.md"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var got artifactResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.DisplayFilename != "new.md" {
		t.Fatalf("DisplayFilename = %q, want new.md", got.DisplayFilename)
	}
}

func TestRenameArtifactLocksOriginalExtension(t *testing.T) {
	store := fakeArtifactStore{Artifacts: []artifact.Artifact{
		{ID: "art_1", UserID: "user_1", DisplayFilename: "report.md", MIMEType: "text/markdown"},
	}}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: t.TempDir()})

	// A direct PATCH trying to change the extension is forced back to the original.
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodPatch, "/api/artifacts/art_1", `{"displayFilename":"evil.exe"}`))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var got artifactResponse
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.DisplayFilename != "evil.md" {
		t.Fatalf("DisplayFilename = %q, want evil.md (extension locked)", got.DisplayFilename)
	}
}

func TestRenameArtifactRejectsBadInput(t *testing.T) {
	store := fakeArtifactStore{Artifacts: []artifact.Artifact{
		{ID: "art_1", UserID: "user_1", DisplayFilename: "a.md"},
		{ID: "art_2", UserID: "user_2", DisplayFilename: "b.md"},
	}}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: t.TempDir()})

	cases := []struct {
		name   string
		id     string
		body   string
		status int
	}{
		{"traversal", "art_1", `{"displayFilename":"../../etc/passwd"}`, http.StatusBadRequest},
		{"another user", "art_2", `{"displayFilename":"hijack.md"}`, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, authenticatedRequest(http.MethodPatch, "/api/artifacts/"+tc.id, tc.body))
			if rec.Code != tc.status {
				t.Fatalf("status = %d body = %s, want %d", rec.Code, rec.Body.String(), tc.status)
			}
		})
	}
}

func multipartUploadBody(t *testing.T, field, filename, contentType string, content []byte) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="` + field + `"; filename="` + filename + `"`},
		"Content-Type":        {contentType},
	})
	if err != nil {
		t.Fatalf("create multipart part: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write multipart part: %v", err)
	}
	if err := writer.WriteField("threadId", "thread_1"); err != nil {
		t.Fatalf("write thread field: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}
	return &body, writer.FormDataContentType()
}

func pngFileBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestThumbnailArtifactGeneratesServesAndBackfills(t *testing.T) {
	usersDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	relPath := "files/outputs/art_1.png"
	absFile := filepath.Join(usersDir, "user_1", filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(absFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absFile, pngFileBytes(t, 800, 600), 0o644); err != nil {
		t.Fatal(err)
	}
	store := fakeArtifactStore{Artifacts: []artifact.Artifact{
		{ID: "art_1", UserID: "user_1", VolumeRelPath: relPath, DisplayFilename: "a.png", MIMEType: "image/png", SizeBytes: 1234},
	}}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: usersDir})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodGet, "/api/artifacts/art_1/thumbnail?v=2", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != artifactCacheControl {
		t.Fatalf("Cache-Control = %q, want %q", cc, artifactCacheControl)
	}
	// Not the older, smaller thumbnail's validator: a revalidation of that one
	// must not come back 304.
	if etag := rec.Header().Get("ETag"); etag != `"thumb-v2-art_1-1234"` {
		t.Fatalf("ETag = %s, want the tile-sized thumbnail's", etag)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode thumbnail body: %v", err)
	}
	if format != "jpeg" {
		t.Fatalf("thumbnail format = %q, want jpeg", format)
	}
	// The shorter side fills a square tile.
	if cfg.Width != 427 || cfg.Height != artifact.ThumbnailShortSide {
		t.Fatalf("thumbnail = %dx%d, want 427x%d", cfg.Width, cfg.Height, artifact.ThumbnailShortSide)
	}
	// The sidecar file was written into the reserved thumbnail subtree...
	wantThumbRel := artifact.ThumbnailRelPath(relPath)
	thumbAbs := filepath.Join(usersDir, "user_1", filepath.FromSlash(wantThumbRel))
	if _, err := os.Stat(thumbAbs); err != nil {
		t.Fatalf("thumbnail sidecar not written: %v", err)
	}
	// ...and the relpath was backfilled onto the row for future requests.
	if got := store.Artifacts[0].ThumbnailRelPath; got != wantThumbRel {
		t.Fatalf("ThumbnailRelPath = %q, want %q (lazy backfill persisted)", got, wantThumbRel)
	}
}

// writeUserBytes writes data at a volume-relative path under the user's root.
func writeUserBytes(t *testing.T, usersDir, relPath string, data []byte) string {
	t.Helper()
	abs := filepath.Join(usersDir, "user_1", filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return abs
}

// thumbnailTestServer is a server over one image artifact whose original is on
// disk, its thumbnail generator replaced by gen.
func thumbnailTestServer(t *testing.T, gen func(string, artifact.Artifact) (string, error)) (*server, artifact.Artifact) {
	t.Helper()
	usersDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	relPath := "files/outputs/art_1.png"
	writeUserBytes(t, usersDir, relPath, pngFileBytes(t, 40, 30))
	found := artifact.Artifact{ID: "art_1", UserID: "user_1", VolumeRelPath: relPath, DisplayFilename: "a.png", MIMEType: "image/png", SizeBytes: 1234}
	s := newServer(Deps{Artifacts: fakeArtifactStore{Artifacts: []artifact.Artifact{found}}, UsersDir: usersDir})
	s.thumbnailGenerator = gen
	return s, found
}

// Requests on screen at once never decode more than the slots allow.
func TestThumbnailRegenerationIsBounded(t *testing.T) {
	var inFlight, peak atomic.Int32
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	s, found := thumbnailTestServer(t, func(string, artifact.Artifact) (string, error) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		entered <- struct{}{}
		<-release
		inFlight.Add(-1)
		return "", errors.New("not decoded")
	})
	const requests = 6
	var wg sync.WaitGroup
	for range requests {
		wg.Go(func() {
			_, _, _ = s.resolveOrCreateThumbnail(context.Background(), "user_1", found)
		})
	}
	for range cap(s.thumbnailSlots) {
		<-entered
	}
	close(release)
	wg.Wait()
	if p := peak.Load(); p > int32(cap(s.thumbnailSlots)) {
		t.Fatalf("%d decodes at once, want at most %d", p, cap(s.thumbnailSlots))
	}
	if n := len(entered) + cap(s.thumbnailSlots); n != requests {
		t.Fatalf("generator ran %d times, want %d", n, requests)
	}
}

func TestDownloadArtifactSetsImmutableCacheHeaders(t *testing.T) {
	usersDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	relPath := "files/outputs/art_1.png"
	absFile := filepath.Join(usersDir, "user_1", filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(absFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absFile, []byte("png-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := fakeArtifactStore{Artifacts: []artifact.Artifact{
		{ID: "art_1", UserID: "user_1", VolumeRelPath: relPath, DisplayFilename: "a.png", MIMEType: "image/png", SizeBytes: 9},
	}}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: usersDir})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodGet, "/api/artifacts/art_1/download", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != artifactCacheControl {
		t.Fatalf("Cache-Control = %q, want %q", cc, artifactCacheControl)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("ETag header missing")
	}
	// A conditional revisit with the same validator is a 304, not a re-download.
	condReq := authenticatedRequest(http.MethodGet, "/api/artifacts/art_1/download", "")
	condReq.Header.Set("If-None-Match", etag)
	condRec := httptest.NewRecorder()
	server.ServeHTTP(condRec, condReq)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("conditional GET status = %d, want 304", condRec.Code)
	}
}

func TestDeleteArtifactRemovesThumbnailSidecar(t *testing.T) {
	usersDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	relPath := "files/outputs/art_1.png"
	absFile := filepath.Join(usersDir, "user_1", filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(absFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(absFile, []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	thumbRel := artifact.ThumbnailRelPath(relPath)
	thumbFile := filepath.Join(usersDir, "user_1", filepath.FromSlash(thumbRel))
	if err := os.MkdirAll(filepath.Dir(thumbFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(thumbFile, []byte("jpg"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An older, smaller thumbnail never regenerated goes too.
	legacyFile := writeUserBytes(t, usersDir, ".loom/thumbnails/"+relPath+".jpg", []byte("jpg"))
	deleted := []string{}
	store := fakeArtifactStore{
		Deleted: &deleted,
		Artifacts: []artifact.Artifact{
			{ID: "art_1", UserID: "user_1", VolumeRelPath: relPath, DisplayFilename: "a.png", MIMEType: "image/png", ThumbnailRelPath: thumbRel},
		},
	}
	server := newAuthenticatedServer(t, Deps{Artifacts: store, UsersDir: usersDir})

	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, authenticatedRequest(http.MethodDelete, "/api/artifacts/art_1", ""))

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(absFile); !os.IsNotExist(err) {
		t.Fatalf("artifact file still exists, err = %v", err)
	}
	if _, err := os.Stat(thumbFile); !os.IsNotExist(err) {
		t.Fatalf("thumbnail sidecar still exists, err = %v", err)
	}
	if _, err := os.Stat(legacyFile); !os.IsNotExist(err) {
		t.Fatalf("older thumbnail sidecar still exists, err = %v", err)
	}
}
