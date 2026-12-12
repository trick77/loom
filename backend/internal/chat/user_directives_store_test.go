package chat

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestStore_UserDirectivesLifecycle(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	// Empty to start.
	if directives, err := store.ListUserDirectives(ctx, userID); err != nil || len(directives) != 0 {
		t.Fatalf("ListUserDirectives() initial = %v, err %v; want empty", directives, err)
	}

	first, err := store.AddUserDirective(ctx, userID, "  Always answer in metric units  ")
	if err != nil {
		t.Fatalf("AddUserDirective() error: %v", err)
	}
	if first.ID == "" || first.Content != "Always answer in metric units" {
		t.Fatalf("AddUserDirective() = %+v; want trimmed content and an id", first)
	}

	second, err := store.AddUserDirective(ctx, userID, "Call me Jan")
	if err != nil {
		t.Fatalf("AddUserDirective() error: %v", err)
	}

	// Insertion order is stable.
	directives, err := store.ListUserDirectives(ctx, userID)
	if err != nil || len(directives) != 2 {
		t.Fatalf("ListUserDirectives() = %v (len %d), err %v; want 2", directives, len(directives), err)
	}
	if directives[0].ID != first.ID || directives[1].ID != second.ID {
		t.Fatalf("directives out of insertion order: %+v", directives)
	}

	// Replace.
	replaced, found, err := store.ReplaceUserDirective(ctx, userID, first.ID, "Always use metric")
	if err != nil || !found || replaced.Content != "Always use metric" {
		t.Fatalf("ReplaceUserDirective() = %+v, found %v, err %v", replaced, found, err)
	}

	// Remove.
	removed, err := store.RemoveUserDirective(ctx, userID, first.ID)
	if err != nil || !removed {
		t.Fatalf("RemoveUserDirective() = %v, err %v; want true", removed, err)
	}
	if directives, _ := store.ListUserDirectives(ctx, userID); len(directives) != 1 || directives[0].ID != second.ID {
		t.Fatalf("after remove = %+v; want only the second", directives)
	}
}

func TestStore_AddUserDirectiveEnforcesTotalBudget(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	userID := insertTestUser(t, db, "alice")
	store := NewStore(db)

	// Fill most of the budget.
	filled := fillDirectives(t, store, userID, MaxUserDirectivesTotalLength-10)

	// The next one pushes past the total budget and must be refused with the
	// sentinel — and must NOT be written.
	_, err := store.AddUserDirective(ctx, userID, "this will not fit")
	if !errors.Is(err, ErrDirectivesBudgetExceeded) {
		t.Fatalf("AddUserDirective(over budget) err = %v; want ErrDirectivesBudgetExceeded", err)
	}
	if directives, _ := store.ListUserDirectives(ctx, userID); len(directives) != filled {
		t.Fatalf("over-budget add was written: %d directives, want %d", len(directives), filled)
	}
}

// fillDirectives adds directives (each within MaxUserDirectiveLength) totalling
// runes and returns how many it added.
func fillDirectives(t *testing.T, store *Store, userID string, runes int) int {
	t.Helper()
	n := 0
	for runes > 0 {
		size := min(runes, MaxUserDirectiveLength)
		if _, err := store.AddUserDirective(context.Background(), userID, strings.Repeat("x", size)); err != nil {
			t.Fatalf("AddUserDirective(%d runes) error: %v", size, err)
		}
		runes -= size
		n++
	}
	return n
}

func TestStore_UserDirectivesScopedByUser(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	bob := insertTestUser(t, db, "bob")
	store := NewStore(db)

	added, err := store.AddUserDirective(ctx, alice, "Alice only")
	if err != nil {
		t.Fatalf("AddUserDirective() error: %v", err)
	}

	if directives, _ := store.ListUserDirectives(ctx, bob); len(directives) != 0 {
		t.Fatalf("bob sees alice's directives: %+v", directives)
	}
	// Bob cannot remove alice's directive.
	if found, _ := store.RemoveUserDirective(ctx, bob, added.ID); found {
		t.Fatalf("bob removed alice's directive")
	}
}
