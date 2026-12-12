package turn

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/trick77/loom/internal/artifact"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
)

// The pure mapping from a semantic ImageIntent plus the two image-presence
// flags to the routing decision.
func TestImageRoutingFor(t *testing.T) {
	create := llm.ImageIntent{Action: llm.ImageIntentCreate}
	createText := llm.ImageIntent{Action: llm.ImageIntentCreate, NeedsText: true}
	edit := llm.ImageIntent{Action: llm.ImageIntentEdit}
	none := llm.ImageIntent{Action: llm.ImageIntentNone}

	tests := []struct {
		name         string
		intent       llm.ImageIntent
		attached     bool
		threadHasImg bool
		want         imageRouting
	}{
		{"create fresh", create, false, false, imageRouting{generate: true}},
		{"create logo -> typography", createText, false, false, imageRouting{generate: true, typography: true}},
		// An edit routes only when a source image exists; reuseSource fires only for
		// the prior-image case (no fresh attachment to act on instead).
		{"edit, no image -> nothing", edit, false, false, imageRouting{}},
		{"edit, prior image -> reuse", edit, false, true, imageRouting{generate: true, reuseSource: true}},
		{"edit, attachment -> no reuse", edit, true, false, imageRouting{generate: true}},
		{"none with prior image", none, false, true, imageRouting{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := imageRoutingFor(tt.intent, tt.attached, tt.threadHasImg); got != tt.want {
				t.Fatalf("imageRoutingFor(%+v, attached=%v, thread=%v) = %+v, want %+v",
					tt.intent, tt.attached, tt.threadHasImg, got, tt.want)
			}
		})
	}
}

func TestLoadEditSourceImageScopesAndValidates(t *testing.T) {
	usersDir := t.TempDir()
	userID := "user-1"
	rel := "files/photo.png"
	abs := filepath.Join(usersDir, userID, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	png := []byte("\x89PNG\r\n\x1a\nthe-original-bytes")
	if err := os.WriteFile(abs, png, 0o644); err != nil {
		t.Fatalf("write png: %v", err)
	}
	store := fakeArtifactStore{Artifacts: []artifact.Artifact{
		{ID: "img_ok", UserID: userID, ThreadID: "thr_1", VolumeRelPath: rel, MIMEType: "image/png"},
		{ID: "img_other_thread", UserID: userID, ThreadID: "thr_2", VolumeRelPath: rel, MIMEType: "image/png"},
		{ID: "img_foreign", UserID: "someone_else", ThreadID: "thr_1", VolumeRelPath: rel, MIMEType: "image/png"},
		{ID: "img_bad_mime", UserID: userID, ThreadID: "thr_1", VolumeRelPath: rel, MIMEType: "image/bmp"},
	}}
	srv := &Engine{artifacts: store, usersDir: usersDir}

	src, ok, err := srv.loadEditSourceImage(context.Background(), userID, "img_ok")
	if err != nil || !ok || !bytes.Equal(src.Data, png) {
		t.Fatalf("loadEditSourceImage(img_ok) = %q, ok %v, err %v", src.Data, ok, err)
	}
	// An image from another of the user's threads is a valid edit source: "Use
	// in thread" re-references it from a new thread. Ownership (the user-scoped
	// lookup) is the real boundary.
	if _, ok, err := srv.loadEditSourceImage(context.Background(), userID, "img_other_thread"); err != nil || !ok {
		t.Fatalf("loadEditSourceImage(img_other_thread) = ok %v, err %v, want ok=true", ok, err)
	}
	// Another user's image, an unsupported MIME and a missing id degrade to
	// ok=false without an error so the turn proceeds prompt-only.
	for _, id := range []string{"img_foreign", "img_bad_mime", "img_missing"} {
		_, ok, err := srv.loadEditSourceImage(context.Background(), userID, id)
		if err != nil || ok {
			t.Fatalf("loadEditSourceImage(%q) = ok %v, err %v, want ok=false, err=nil", id, ok, err)
		}
	}
}

// A Strava analysis thread holds only run_python charts: none is an edit
// source, so a correction of the answer never reaches the image model with a
// chart. Charts after a generated image hide it too: an edit then means the
// chart in view, never a picture from many turns back.
func TestLatestImageArtifactIDSkipsToolCharts(t *testing.T) {
	charts := []chat.Message{
		{Role: chat.RoleAssistant, Artifacts: json.RawMessage(`[{"id":"chart_1","mimeType":"image/png","displayFilename":"load_profile_1.png"}]`)},
		{Role: chat.RoleUser},
		{Role: chat.RoleAssistant, Artifacts: json.RawMessage(`[{"id":"doc_1","mimeType":"application/pdf"}]`)},
	}
	if got := latestImageArtifactID(charts); got != "" {
		t.Fatalf("latestImageArtifactID over charts = %q, want empty", got)
	}
	generated := chat.Message{Role: chat.RoleAssistant, Artifacts: json.RawMessage(`[{"id":"img_fox","mimeType":"image/png","generated":true}]`)}
	if got := latestImageArtifactID(append([]chat.Message{generated}, charts...)); got != "" {
		t.Fatalf("latestImageArtifactID = %q, want empty (charts on top of the fox)", got)
	}
	if got := latestImageArtifactID(append(slices.Clone(charts), generated)); got != "img_fox" {
		t.Fatalf("latestImageArtifactID = %q, want img_fox (generated after the charts)", got)
	}
}
