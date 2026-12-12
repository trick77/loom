package turn

import (
	"context"
	"strings"
	"testing"
)

func TestUserFactsTool_AddUpdateForget(t *testing.T) {
	fake := &fakeThreadStore{}
	s := &Engine{thread: fake}
	ctx := context.Background()

	out := s.userFactsDigest(ctx, "alice", "thr_1", map[string]any{"action": "add", "category": "Personal", "content": "Lives Bern", "long_term": true})
	if !strings.Contains(out, "Saved") || len(fake.Facts) != 1 || !fake.Facts[0].Durable || fake.Facts[0].Category != "personal" {
		t.Fatalf("add: out %q, facts %+v", out, fake.Facts)
	}
	id := fake.Facts[0].ID
	if !strings.Contains(out, id) {
		t.Fatalf("add output should echo the id %q:\n%s", id, out)
	}

	out = s.userFactsDigest(ctx, "alice", "thr_1", map[string]any{"action": "update", "id": id, "content": "Lives Zurich"})
	if !strings.Contains(out, "Updated") || fake.Facts[0].Content != "Lives Zurich" {
		t.Fatalf("update: out %q, facts %+v", out, fake.Facts)
	}

	s.userFactsDigest(ctx, "alice", "thr_1", map[string]any{"action": "add", "category": "work", "content": "Works at Acme"})
	out = s.userFactsDigest(ctx, "alice", "thr_1", map[string]any{"action": "remove", "ids": []any{id, fake.Facts[1].ID, "ghost", id}})
	if !strings.Contains(out, "Forgot 2 fact(s)") || !strings.Contains(out, "Lives Zurich") || !strings.Contains(out, "Works at Acme") || !strings.Contains(out, "1 id(s) matched no saved fact") {
		t.Fatalf("forget output must list exactly what went:\n%s", out)
	}
	if len(fake.Facts) != 0 {
		t.Fatalf("facts left after forget: %+v", fake.Facts)
	}
	if out := s.userFactsDigest(ctx, "alice", "", map[string]any{"action": "delete"}); !strings.Contains(out, "action must be add, update or remove") {
		t.Fatalf("unknown action: %q", out)
	}
}
