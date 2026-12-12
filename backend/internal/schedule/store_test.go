package schedule_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/loom/internal/store"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "schedule_test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	for _, id := range []string{"u1", "u2"} {
		if _, err := db.Exec(`INSERT INTO users (id, oidc_subject, username, role) VALUES (?, ?, ?, 'user')`, id, "sub-"+id, id); err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}
	return db
}

func seedThread(t *testing.T, db *sql.DB, userID, id string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO threads (id, user_id, title) VALUES (?, ?, 't')`, id, userID); err != nil {
		t.Fatalf("seed thread: %v", err)
	}
}

func newSchedule(userID, name string, next *time.Time) schedule.Schedule {
	return schedule.Schedule{
		UserID: userID, Name: name, Prompt: "find films", IntervalText: "once a week",
		CronTemplate: "~ 7~22 * * ~", Cron: "37 14 * * 4", Timezone: "Europe/Zurich", Enabled: true, NextRunAt: next,
	}
}

func TestScheduleCRUDIsScopedByUser(t *testing.T) {
	ctx := context.Background()
	st := schedule.NewStore(openDB(t))
	next := time.Date(2026, 10, 29, 13, 37, 0, 0, time.UTC)
	created, err := st.CreateSchedule(ctx, newSchedule("u1", "Cinema scout", &next))
	if err != nil {
		t.Fatalf("CreateSchedule: %v", err)
	}
	if created.ID == "" || !created.NextRunAt.Equal(next) || !created.Enabled || created.Running {
		t.Fatalf("created = %+v", created)
	}
	if _, err := st.GetSchedule(ctx, "u2", created.ID); !errors.Is(err, schedule.ErrNotFound) {
		t.Fatalf("another user's GetSchedule err = %v, want ErrNotFound", err)
	}
	if list, _ := st.ListSchedules(ctx, "u2"); len(list) != 0 {
		t.Fatalf("u2 sees %d schedules", len(list))
	}
	created.Name = "Renamed"
	created.Enabled = false
	created.DisabledReason = "timeout"
	saved, err := st.SaveSchedule(ctx, created)
	if err != nil || saved.Name != "Renamed" || saved.Enabled || saved.DisabledReason != "timeout" {
		t.Fatalf("SaveSchedule = %+v, %v", saved, err)
	}
	other := created
	other.UserID = "u2"
	if _, err := st.SaveSchedule(ctx, other); !errors.Is(err, schedule.ErrNotFound) {
		t.Fatalf("SaveSchedule as u2 err = %v", err)
	}
	if _, err := st.SaveScheduleEdit(ctx, other); !errors.Is(err, schedule.ErrNotFound) {
		t.Fatalf("SaveScheduleEdit as u2 err = %v", err)
	}
	if err := st.DeleteSchedule(ctx, "u2", created.ID); !errors.Is(err, schedule.ErrNotFound) {
		t.Fatalf("DeleteSchedule as u2 err = %v", err)
	}
	if err := st.DeleteSchedule(ctx, "u1", created.ID); err != nil {
		t.Fatalf("DeleteSchedule: %v", err)
	}
	if _, err := st.GetSchedule(ctx, "u1", created.ID); !errors.Is(err, schedule.ErrNotFound) {
		t.Fatalf("deleted schedule still found: %v", err)
	}
}

func TestCreateScheduleRefusesPastTheLimit(t *testing.T) {
	ctx := context.Background()
	st := schedule.NewStore(openDB(t))
	for i := 0; i < schedule.MaxSchedulesPerUser; i++ {
		if _, err := st.CreateSchedule(ctx, newSchedule("u1", fmt.Sprint(i), nil)); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
	}
	if _, err := st.CreateSchedule(ctx, newSchedule("u1", "one too many", nil)); !errors.Is(err, schedule.ErrLimitReached) {
		t.Fatalf("err = %v, want ErrLimitReached", err)
	}
	if _, err := st.CreateSchedule(ctx, newSchedule("u2", "other user", nil)); err != nil {
		t.Fatalf("the limit is per user: %v", err)
	}
}

func TestClaimIsExclusiveAndDueListsOnlyIdleEnabled(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	st := schedule.NewStore(db)
	now := time.Date(2026, 10, 29, 14, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Minute), now.Add(time.Hour)
	due, _ := st.CreateSchedule(ctx, newSchedule("u1", "due", &past))
	_, _ = st.CreateSchedule(ctx, newSchedule("u1", "later", &future))
	off := newSchedule("u2", "off", &past)
	off.Enabled = false
	_, _ = st.CreateSchedule(ctx, off)

	list, err := st.DueSchedules(ctx, now, 10)
	if err != nil || len(list) != 1 || list[0].ID != due.ID {
		t.Fatalf("DueSchedules = %+v, %v", list, err)
	}
	next := now.Add(7 * 24 * time.Hour)
	ok, err := st.ClaimDue(ctx, "u1", due.ID, now, &next)
	if err != nil || !ok {
		t.Fatalf("first claim = %v, %v", ok, err)
	}
	if ok, _ := st.Claim(ctx, "u1", due.ID, now); ok {
		t.Fatal("second claim succeeded while the first holds it")
	}
	if list, _ := st.DueSchedules(ctx, now.Add(30*24*time.Hour), 10); len(list) != 1 || list[0].Name != "later" {
		t.Fatalf("a running schedule is still due: %+v", list)
	}
	got, _ := st.GetSchedule(ctx, "u1", due.ID)
	if !got.Running || !got.NextRunAt.Equal(next) {
		t.Fatalf("claimed schedule = %+v", got)
	}
	if err := st.Release(ctx, "u1", due.ID, now, nil); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.Claim(ctx, "u1", due.ID, now); !ok {
		t.Fatal("claim after release failed")
	}
	got, _ = st.GetSchedule(ctx, "u1", due.ID)
	if !got.NextRunAt.Equal(next) {
		t.Fatalf("Claim moved the next run: %v", got.NextRunAt)
	}
	runID, _ := st.StartRun(ctx, "u1", due.ID, now)
	if _, err := st.ResetInterrupted(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetSchedule(ctx, "u1", due.ID)
	if got.Running {
		t.Fatal("ResetInterrupted left the claim")
	}
	runs, _ := st.ListRuns(ctx, "u1", due.ID, 5)
	if len(runs) != 1 || runs[0].ID != runID || runs[0].Status != schedule.StatusFailed || runs[0].FinishedAt == nil {
		t.Fatalf("interrupted run = %+v", runs)
	}
}

func TestResetInterruptedNamesTheThreads(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	st := schedule.NewStore(db)
	sch, _ := st.CreateSchedule(ctx, newSchedule("u1", "s", nil))
	seedThread(t, db, "u1", "th1")
	runID, _ := st.StartRun(ctx, "u1", sch.ID, time.Now())
	_ = st.AttachRunThread(ctx, "u1", runID, "th1")
	// A run that stopped before it opened its thread names none.
	_, _ = st.StartRun(ctx, "u1", sch.ID, time.Now())
	got, err := st.ResetInterrupted(ctx)
	if err != nil || len(got) != 1 || got[0] != (schedule.InterruptedRun{UserID: "u1", ThreadID: "th1"}) {
		t.Fatalf("ResetInterrupted = %+v, %v", got, err)
	}
	if again, _ := st.ResetInterrupted(ctx); len(again) != 0 {
		t.Fatalf("a second reset found %+v", again)
	}
}

func TestReleaseMovesASlotThatPassedDuringTheRun(t *testing.T) {
	ctx := context.Background()
	st := schedule.NewStore(openDB(t))
	slot := time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC)
	sch, _ := st.CreateSchedule(ctx, newSchedule("u1", "s", &slot))
	// Run now at 09:58; the run ends at 10:02, past the 10:00 slot.
	if ok, _ := st.Claim(ctx, "u1", sch.ID, slot.Add(-2*time.Minute)); !ok {
		t.Fatal("claim failed")
	}
	next := slot.AddDate(0, 0, 7)
	if err := st.Release(ctx, "u1", sch.ID, slot.Add(2*time.Minute), &next); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetSchedule(ctx, "u1", sch.ID)
	if !got.NextRunAt.Equal(next) {
		t.Fatalf("next run = %v, want %v: the passed slot must not run right after", got.NextRunAt, next)
	}
	// A slot still ahead stays.
	_, _ = st.Claim(ctx, "u1", sch.ID, slot)
	_ = st.Release(ctx, "u1", sch.ID, slot, &slot)
	got, _ = st.GetSchedule(ctx, "u1", sch.ID)
	if !got.NextRunAt.Equal(next) {
		t.Fatalf("a future slot moved: %v", got.NextRunAt)
	}
}

func TestUnreadRuns(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	st := schedule.NewStore(db)
	sch, _ := st.CreateSchedule(ctx, newSchedule("u1", "s", nil))
	other, _ := st.CreateSchedule(ctx, newSchedule("u1", "o", nil))
	seedThread(t, db, "u1", "th1")
	seedThread(t, db, "u1", "th2")
	// news stores a run's news on the thread and checks the unread count.
	news := func(userID, scheduleID, threadID string, count bool, want int) {
		t.Helper()
		n, err := st.CreateRunNews(ctx, userID, schedule.Notification{ScheduleID: &scheduleID, ThreadID: &threadID, Title: "n"}, count)
		if err != nil || n != want {
			t.Fatalf("CreateRunNews = %d, %v; want %d", n, err, want)
		}
	}
	news("u1", sch.ID, "th1", true, 1)
	news("u1", sch.ID, "th1", true, 2)
	// A run by hand is news, but no unread run.
	news("u1", sch.ID, "th1", false, 0)
	if list, _ := st.ListUnread(ctx, "u1", schedule.KindScheduleRun, 10); len(list) != 3 {
		t.Fatalf("unread run news = %+v, want 3", list)
	}
	// Another user's count is not theirs to move.
	news("u2", sch.ID, "th1", true, 0)

	// Reading one of the schedule's run news starts the count anew; another
	// schedule's news leaves it be.
	news("u1", other.ID, "th2", true, 1)
	if err := st.MarkThreadRead(ctx, "u1", "th1"); err != nil {
		t.Fatal(err)
	}
	news("u1", sch.ID, "th1", true, 1)
	news("u1", other.ID, "th2", true, 2)
	list, _ := st.ListNotifications(ctx, "u1", 10)
	if err := st.MarkRead(ctx, "u1", list[0].ID); err != nil { // other's news
		t.Fatal(err)
	}
	news("u1", other.ID, "th2", true, 1)
	if err := st.MarkRead(ctx, "u1", ""); err != nil {
		t.Fatal(err)
	}
	news("u1", sch.ID, "th1", true, 1)
	// A read notice that the schedule was disabled is no read run.
	_ = st.CreateNotification(ctx, "u1", schedule.Notification{Kind: schedule.KindScheduleDisabled, ScheduleID: &sch.ID, Title: "off"})
	if err := st.MarkRead(ctx, "u1", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkThreadRead(ctx, "u1", "th1"); err != nil {
		t.Fatal(err)
	}
	news("u1", sch.ID, "th1", true, 1)
	news("u1", sch.ID, "th1", true, 2)

	// An edit or re-enable starts it anew too.
	if _, err := st.SaveSchedule(ctx, sch); err != nil {
		t.Fatal(err)
	}
	news("u1", sch.ID, "th2", true, 1)

	// News superseded by a newer run goes; read news and other threads stay.
	if err := st.DeleteThreadNews(ctx, "u1", "th1"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListUnread(ctx, "u1", schedule.KindScheduleRun, 10); len(list) != 1 || *list[0].ThreadID != "th2" {
		t.Fatalf("unread after dropping th1's news = %+v, want th2's only", list)
	}
}

func TestRunThreadLink(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	st := schedule.NewStore(db)
	sch, _ := st.CreateSchedule(ctx, newSchedule("u1", "s", nil))
	seedThread(t, db, "u1", "th1")
	runID, _ := st.StartRun(ctx, "u1", sch.ID, time.Now())
	// Another user cannot attach a thread to the run.
	if err := st.AttachRunThread(ctx, "u2", runID, "th1"); err != nil {
		t.Fatal(err)
	}
	if runs, _ := st.ListRuns(ctx, "u1", sch.ID, 5); len(runs) != 1 || runs[0].ThreadID != nil {
		t.Fatalf("run after a foreign attach = %+v", runs)
	}
	if err := st.AttachRunThread(ctx, "u1", runID, "th1"); err != nil {
		t.Fatal(err)
	}
	if runs, _ := st.ListRuns(ctx, "u1", sch.ID, 5); runs[0].ThreadID == nil || *runs[0].ThreadID != "th1" {
		t.Fatalf("run thread = %v, want th1", runs[0].ThreadID)
	}
	if last, _ := st.LastRuns(ctx, "u1"); last[sch.ID].ThreadID == nil {
		t.Fatalf("last run lost its thread: %+v", last[sch.ID])
	}
	// Deleting the thread keeps the run.
	if _, err := db.Exec(`DELETE FROM threads WHERE id = 'th1'`); err != nil {
		t.Fatal(err)
	}
	if runs, _ := st.ListRuns(ctx, "u1", sch.ID, 5); len(runs) != 1 || runs[0].ThreadID != nil {
		t.Fatalf("run after thread delete = %+v", runs)
	}
}

// Spending after FinishRun (the notification's summary) lands on the run.
func TestSetRunUsage(t *testing.T) {
	ctx := context.Background()
	st := schedule.NewStore(openDB(t))
	sch, _ := st.CreateSchedule(ctx, newSchedule("u1", "s", nil))
	id, err := st.StartRun(ctx, "u1", sch.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishRun(ctx, "u1", schedule.Run{ID: id, Status: schedule.StatusNew, Tokens: 100, CostNanoUSD: 5}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunUsage(ctx, "u2", id, 999, 999); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRunUsage(ctx, "u1", id, 140, 7); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.ListRuns(ctx, "u1", sch.ID, 1)
	if len(runs) != 1 || runs[0].Tokens != 140 || runs[0].CostNanoUSD != 7 || runs[0].Status != schedule.StatusNew {
		t.Fatalf("runs = %+v, want the later usage, another user's ignored", runs)
	}
	if other, _ := st.ListRuns(ctx, "u2", sch.ID, 10); len(other) != 0 {
		t.Fatal("another user listed the runs")
	}
}

func TestNotifications(t *testing.T) {
	ctx := context.Background()
	st := schedule.NewStore(openDB(t))
	for _, title := range []string{"one", "two"} {
		if err := st.CreateNotification(ctx, "u1", schedule.Notification{Kind: schedule.KindScheduleRun, Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.CreateNotification(ctx, "u2", schedule.Notification{Kind: schedule.KindScheduleDisabled, Title: "other"})
	list, err := st.ListNotifications(ctx, "u1", 10)
	if err != nil || len(list) != 2 || list[0].Title != "two" {
		t.Fatalf("ListNotifications = %+v, %v", list, err)
	}
	if n, _ := st.UnreadCount(ctx, "u1"); n != 2 {
		t.Fatalf("unread = %d", n)
	}
	if err := st.MarkRead(ctx, "u1", list[0].ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.UnreadCount(ctx, "u1"); n != 1 {
		t.Fatalf("unread after one read = %d", n)
	}
	// Unread runs only, of this user only.
	_ = st.CreateNotification(ctx, "u1", schedule.Notification{Kind: schedule.KindScheduleDisabled, Title: "off"})
	if unread, err := st.ListUnread(ctx, "u1", schedule.KindScheduleRun, 5); err != nil || len(unread) != 1 || unread[0].Title != "one" {
		t.Fatalf("ListUnread = %+v, %v", unread, err)
	}
	if unread, _ := st.ListUnread(ctx, "u2", schedule.KindScheduleRun, 5); len(unread) != 0 {
		t.Fatalf("another user's: %+v", unread)
	}
	// Marking another user's notification does nothing.
	other, _ := st.ListNotifications(ctx, "u2", 10)
	_ = st.MarkRead(ctx, "u1", other[0].ID)
	if n, _ := st.UnreadCount(ctx, "u2"); n != 1 {
		t.Fatal("u1 marked u2's notification read")
	}
	_ = st.MarkRead(ctx, "u1", "")
	if n, _ := st.UnreadCount(ctx, "u1"); n != 0 {
		t.Fatalf("unread after all read = %d", n)
	}
	if err := st.Prune(ctx, time.Now().Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, _ = st.ListNotifications(ctx, "u1", 10); len(list) != 0 {
		t.Fatalf("old notifications survived Prune: %+v", list)
	}
}
