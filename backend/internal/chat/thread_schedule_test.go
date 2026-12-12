package chat

import (
	"context"
	"testing"
)

func TestThreadScheduleReplied(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	alice := insertTestUser(t, db, "alice")
	st := NewStore(db)
	insertTestSchedule(t, db, "s1", alice)

	fresh := runThread(t, st, alice, "s1")
	replied := runThread(t, st, alice, "s1")
	if _, err := st.AddMessage(ctx, alice, replied.ID, RoleUser, "a follow-up about tomatoes"); err != nil {
		t.Fatal(err)
	}
	plain, _ := st.CreateThread(ctx, alice, CreateThreadInput{Title: "Plain"})
	for _, content := range []string{"first tomatoes", "second tomatoes"} {
		if _, err := st.AddMessage(ctx, alice, plain.ID, RoleUser, content); err != nil {
			t.Fatal(err)
		}
	}
	// Only a run thread the user wrote in after the run's prompt counts.
	want := map[string]bool{fresh.ID: false, replied.ID: true, plain.ID: false}

	for id, w := range want {
		got, _, err := st.GetThread(ctx, alice, id)
		if err != nil || got.ScheduleReplied != w {
			t.Fatalf("GetThread(%s).ScheduleReplied = %v (err %v), want %v", id, got.ScheduleReplied, err, w)
		}
	}
	listed, err := st.ListThreads(ctx, alice, ListThreadsOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range listed {
		if th.ScheduleReplied != want[th.ID] {
			t.Fatalf("listed %s ScheduleReplied = %v, want %v", th.ID, th.ScheduleReplied, want[th.ID])
		}
	}
	hits, err := st.SearchThreadsByContent(ctx, alice, "tomatoes", nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("search hits = %d, want 2", len(hits))
	}
	for _, hit := range hits {
		if hit.Thread.ScheduleReplied != want[hit.Thread.ID] {
			t.Fatalf("search hit %s ScheduleReplied = %v, want %v", hit.Thread.ID, hit.Thread.ScheduleReplied, want[hit.Thread.ID])
		}
	}
}
