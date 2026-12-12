package chat

import (
	"context"
	"strings"
	"testing"
)

// seedThread creates a thread for userID (optionally in projectID) and adds the
// given role/content messages to it, returning the thread id.
func seedThread(t *testing.T, store *Store, userID string, projectID *string, title string, msgs ...struct {
	role    Role
	content string
}) string {
	t.Helper()
	ctx := context.Background()
	thread, err := store.CreateThread(ctx, userID, CreateThreadInput{Title: title, ProjectID: projectID})
	if err != nil {
		t.Fatalf("create thread %q: %v", title, err)
	}
	for _, m := range msgs {
		if _, err := store.AddMessage(ctx, userID, thread.ID, m.role, m.content); err != nil {
			t.Fatalf("add message to %q: %v", title, err)
		}
	}
	return thread.ID
}

type msg = struct {
	role    Role
	content string
}

func TestSearchMessages_MatchesAndRanks(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	store := NewStore(db)

	frozen := seedThread(t, store, alice, nil, "Sharing design",
		msg{RoleUser, "Why did we choose frozen snapshots for sharing?"},
		msg{RoleAssistant, "We froze the snapshot so later edits never leak into a shared link."},
	)
	seedThread(t, store, alice, nil, "Unrelated",
		msg{RoleUser, "What is the weather like today?"},
		msg{RoleAssistant, "I have no idea about the weather."},
	)

	hits, err := store.SearchMessages(ctx, alice, "frozen snapshots", nil, "", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatalf("expected hits for 'frozen snapshots', got none")
	}
	for _, h := range hits {
		if h.ThreadID != frozen {
			t.Fatalf("hit from unexpected thread %s (title %q)", h.ThreadID, h.ThreadTitle)
		}
		if h.ThreadTitle != "Sharing design" {
			t.Fatalf("hit carried wrong thread title %q", h.ThreadTitle)
		}
	}
}

func TestSearchMessages_IsUserScoped(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	bob := insertTestUser(t, db, "bob")
	store := NewStore(db)

	seedThread(t, store, alice, nil, "Alice secret",
		msg{RoleUser, "The passphrase is sphinx."},
	)

	hits, err := store.SearchMessages(ctx, bob, "sphinx", nil, "", 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("bob must not see alice's messages, got %d hits", len(hits))
	}
}

func TestSearchMessages_ProjectFilterAndExcludeThread(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	store := NewStore(db)

	project, err := store.CreateProject(ctx, alice, CreateProjectInput{Name: "Regs"})
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	inProject := seedThread(t, store, alice, &project.ID, "In project",
		msg{RoleUser, "FINMA requires capital thresholds."},
	)
	seedThread(t, store, alice, nil, "Outside project",
		msg{RoleUser, "FINMA also appears here outside the project."},
	)

	// Scoped to the project: only the in-project thread matches.
	scoped, err := store.SearchMessages(ctx, alice, "FINMA", &project.ID, "", 10)
	if err != nil {
		t.Fatalf("scoped search: %v", err)
	}
	if len(scoped) != 1 || scoped[0].ThreadID != inProject {
		t.Fatalf("project filter wrong: %+v", scoped)
	}
	if scoped[0].ProjectID == nil || *scoped[0].ProjectID != project.ID {
		t.Fatalf("hit should carry project id %s, got %+v", project.ID, scoped[0].ProjectID)
	}

	// Excluding the in-project thread drops it from the unscoped results.
	excluded, err := store.SearchMessages(ctx, alice, "FINMA", nil, inProject, 10)
	if err != nil {
		t.Fatalf("excluded search: %v", err)
	}
	for _, h := range excluded {
		if h.ThreadID == inProject {
			t.Fatalf("excluded thread %s still present", inProject)
		}
	}
}

func TestSearchMessages_QuerySanitizationNeverErrors(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	store := NewStore(db)

	seedThread(t, store, alice, nil, "Punctuation",
		msg{RoleUser, "the SST threshold is the key number"},
	)

	// Raw FTS5 metacharacters/operators would raise a syntax error if passed
	// through unsanitized; buildFTSMatchQuery must neutralize them.
	for _, q := range []string{`"unterminated`, `AND OR NOT`, `SST*`, `(threshold)`, `a:b`, `   `, `:::`, `***`} {
		if _, err := store.SearchMessages(ctx, alice, q, nil, "", 10); err != nil {
			t.Fatalf("query %q must not error, got %v", q, err)
		}
	}
}

func TestSearchThreadsByContent_PrefixMatchesPartialTokens(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	store := NewStore(db)

	vps := seedThread(t, store, alice, nil, "Always-on coding box",
		msg{RoleAssistant, "It provisions a VPS with a browser IDE."})
	vpn := seedThread(t, store, alice, nil, "Tailscale notes",
		msg{RoleAssistant, "A VPN built on WireGuard between your devices."})
	vpc := seedThread(t, store, alice, nil, "Bedrock networking",
		msg{RoleAssistant, "Reach Bedrock over VPC endpoints via PrivateLink."})
	seedThread(t, store, alice, nil, "Off-topic",
		msg{RoleAssistant, "Nothing relevant about cats here."})

	hits, err := store.SearchThreadsByContent(ctx, alice, "vp", nil, 20)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.Thread.ID] = true
		if !strings.Contains(h.Snippet, "«") {
			t.Fatalf("hit %q missing «» highlight in snippet %q", h.Thread.Title, h.Snippet)
		}
	}
	for _, id := range []string{vps, vpn, vpc} {
		if !got[id] {
			t.Fatalf("prefix 'vp' should surface thread %s; hits=%v", id, got)
		}
	}
	if len(hits) != 3 {
		t.Fatalf("expected exactly 3 content hits (VPS/VPN/VPC), got %d", len(hits))
	}
}

func TestSearchThreadsByContent_IsUserScoped(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	bob := insertTestUser(t, db, "bob")
	store := NewStore(db)

	seedThread(t, store, alice, nil, "Alice secret",
		msg{RoleUser, "The codeword is sphinx."})

	hits, err := store.SearchThreadsByContent(ctx, bob, "sphinx", nil, 20)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("bob must not see alice's threads, got %d hits", len(hits))
	}
}
