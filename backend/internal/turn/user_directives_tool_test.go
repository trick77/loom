package turn

import (
	"context"
	"strings"
	"testing"
)

func TestUserDirectivesTool_AddUpdateRemoveRoundTrip(t *testing.T) {
	fake := &fakeThreadStore{}
	s := &Engine{thread: fake}
	ctx := context.Background()

	// Add: the tool echoes the post-mutation list with ids.
	out := s.userDirectivesDigest(ctx, "alice", map[string]any{"action": "add", "content": "Always answer in metric units"})
	if !strings.Contains(out, "Saved") || !strings.Contains(out, "Always answer in metric units") {
		t.Fatalf("add output unexpected:\n%s", out)
	}
	if len(fake.UserDirectives) != 1 {
		t.Fatalf("directive not stored: %+v", fake.UserDirectives)
	}
	id := fake.UserDirectives[0].ID
	if !strings.Contains(out, id) {
		t.Fatalf("add output should echo the id %q so the model can later edit it:\n%s", id, out)
	}

	out = s.userDirectivesDigest(ctx, "alice", map[string]any{"action": "update", "id": id, "content": "Always use metric"})
	if !strings.Contains(out, "Updated") || !strings.Contains(out, "Always use metric") {
		t.Fatalf("update output unexpected:\n%s", out)
	}

	out = s.userDirectivesDigest(ctx, "alice", map[string]any{"action": " Remove ", "id": id})
	if !strings.Contains(out, "Removed") || !strings.Contains(out, "(none)") {
		t.Fatalf("remove output unexpected:\n%s", out)
	}
	if len(fake.UserDirectives) != 0 {
		t.Fatalf("directive not removed: %+v", fake.UserDirectives)
	}
}
