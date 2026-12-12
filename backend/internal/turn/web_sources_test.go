package turn

import (
	"strings"
	"testing"
)

// A search that later returns a page first seen as a bare fetch fills in its
// detail in place, without a second source.
func TestAddDetailedBackfillsEmptyFields(t *testing.T) {
	reg := newWebSourceRegistryAfter(0)
	reg.addDetailed("https://modal.com/docs", "", "", "")
	reg.addDetailed("https://modal.com/docs#frag", "Modal Docs", "Run Python serverlessly", "https://modal.com/fav.ico")
	if reg.len() != 1 {
		t.Fatalf("expected dedupe to 1 source, got %d", reg.len())
	}
	cit := webSourceCitations(reg.all())[0]
	if cit.Title != "Modal Docs" || cit.Snippet != "Run Python serverlessly" || cit.Favicon != "https://modal.com/fav.ico" {
		t.Errorf("expected backfill, got %+v", cit)
	}
}

func TestRelabelWebToolOutputObscuraNavigateThenSnapshot(t *testing.T) {
	srv := &Engine{}
	reg := newWebSourceRegistryAfter(0)
	navArgs := map[string]any{"url": "https://truefoundry.com/pricing"}
	// Navigate registers the source and arms the snapshot header.
	_ = srv.relabelWebToolOutput(obscuraNavigateToolName, navArgs, "navigated ok", nil, reg)
	// Snapshot (no URL of its own) inherits the marker.
	snap := srv.relabelWebToolOutput(obscuraSnapshotToolName, map[string]any{}, "<rendered page>", nil, reg)
	if !strings.HasPrefix(snap, "Source [1]: https://truefoundry.com/pricing") {
		t.Errorf("expected snapshot to inherit navigate marker, got:\n%s", snap)
	}
	if reg.len() != 1 {
		t.Errorf("expected 1 source, got %d", reg.len())
	}
}

func TestParseToolArgumentsNullIsWritableMap(t *testing.T) {
	// A literal JSON null must yield a non-nil, writable map (a scheduled
	// run's clamp writes into it), not a nil map that panics on assignment.
	args, err := parseToolArguments("null")
	if err != nil || args == nil {
		t.Fatalf("parseToolArguments(null) = %v, %v", args, err)
	}
	args["depth"] = "basic" // must not panic
}

// A navigate that failed delivered no page: it must not register a source, and
// the snapshot that follows must not inherit a label pointing at it. Before,
// the header armed by an earlier successful navigate was left in place, so the
// next snapshot was labelled with the previous page's URL.
func TestRelabelWebToolOutputFailedNavigateDisarmsSnapshotLabel(t *testing.T) {
	srv := &Engine{}
	reg := newWebSourceRegistryAfter(0)
	_ = srv.relabelWebToolOutput(obscuraNavigateToolName, map[string]any{"url": "https://first.example/"}, "navigated ok", nil, reg)
	_ = srv.relabelWebToolOutput(obscuraSnapshotToolName, map[string]any{}, "<first page>", nil, reg)

	_ = srv.relabelWebToolOutput(obscuraNavigateToolName, map[string]any{"url": "https://second.example/"}, toolFailedPrefix+": timeout", nil, reg)
	snap := srv.relabelWebToolOutput(obscuraSnapshotToolName, map[string]any{}, "<whatever the browser shows now>", nil, reg)

	if strings.Contains(snap, "first.example") || strings.Contains(snap, "second.example") {
		t.Fatalf("snapshot after a failed navigate carries a source label:\n%s", snap)
	}
	if reg.len() != 1 {
		t.Fatalf("sources = %d, want only the successful navigate", reg.len())
	}
}
