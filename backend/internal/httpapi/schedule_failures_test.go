package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/ideas"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/ship/kit/waittest"
)

// A database that is gone must not end the worker: each of its jobs fails on
// its own, and it stops only with its context.
func TestScheduleWorkerOutlivesADeadDatabase(t *testing.T) {
	f := newScheduleFixture(t)
	f.deps.Ideas = ideas.NewStore(f.db)
	s := newRunnerServer(t, f, researchClient(""))
	logs := recordLogs(t)
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		(&ScheduleWorker{s: s}).Run(ctx)
	}()

	// The last job of a round.
	waittest.For(t, "worker reaching its last job", func() bool { return logs.has("list stale run threads failed") })
	select {
	case <-ended:
		t.Fatal("the worker ended on a database error")
	default:
	}
	cancel()
	waittest.Done(t, "worker ending with its context", ended)
	for _, msg := range []string{
		"reset interrupted schedule runs failed", "list due schedules failed", "list idea follow-ups failed",
		"prune schedule data failed", "list stale run threads failed",
	} {
		logs.want(t, msg, `err=`)
	}
}

// A schedule that cannot be claimed or released gives its slot back: the user
// could never run anything again otherwise.
func TestScheduleSlotIsFreedWhenTheClaimFails(t *testing.T) {
	f := newScheduleFixture(t)
	s := newRunnerServer(t, f, researchClient("Nothing new."))
	sch := newRunnerSchedule(t, f)
	past := time.Now().Add(-time.Minute)
	sch.NextRunAt = &past
	if _, err := f.store.SaveSchedule(t.Context(), sch); err != nil {
		t.Fatal(err)
	}
	refuseWrites(t, f.db, "UPDATE OF running_at ON schedules")
	logs := recordLogs(t)

	(&ScheduleWorker{s: s}).startDue(t.Context())
	logs.want(t, "claim schedule failed", "schedule_id="+sch.ID, "err=")
	if n := countRows(t, f.db, "schedule_runs"); n != 0 {
		t.Fatalf("%d runs of a schedule that was not claimed", n)
	}
	if !s.runs.admit(testUser.ID) {
		t.Fatal("the failed claim kept the user's slot")
	}

	// The slot just taken is the one this run gives back.
	s.startScheduleRun(t.Context(), sch, timedRun)
	drainBackground(t, s)
	logs.want(t, "release schedule failed", "schedule_id="+sch.ID, "err=")
	if !s.runs.admit(testUser.ID) {
		t.Fatal("the failed release kept the user's slot")
	}
}

// What a run could not store ends it as failed with the reason, and leaves no
// thread that is empty or lacks a reply.
func TestScheduledRunRecordsWhatItCouldNotStore(t *testing.T) {
	for name, c := range map[string]struct {
		refuse  string
		runErr  string
		log     string
		threads int
	}{
		"thread": {"INSERT ON threads", "could not open a thread for the run", "create run thread failed", 0},
		"record of the thread": {
			"UPDATE OF thread_id ON schedule_runs", "could not record the run's thread", "set up run thread failed", 0,
		},
		"prompt": {"INSERT ON messages", "could not store the prompt", "set up run thread failed", 0},
		"answer": {
			"INSERT ON messages WHEN NEW.role = 'assistant' AND NEW.content LIKE 'Dune%'",
			"could not store the answer", "persist scheduled answer failed", 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			s := newRunnerServer(t, f, researchClient("Dune: Part Three opens 17 Dec [1]."))
			sch := newRunnerSchedule(t, f)
			refuseWrites(t, f.db, c.refuse)
			logs := recordLogs(t)

			s.runSchedule(t.Context(), sch, timedRun)

			logs.want(t, c.log, "schedule_id="+sch.ID, "err=")
			runs, err := f.store.ListRuns(t.Context(), testUser.ID, sch.ID, 5)
			if err != nil || len(runs) != 1 || runs[0].Status != schedule.StatusFailed || runs[0].Error != c.runErr {
				t.Fatalf("runs = %+v, %v, want one failed with %q", runs, err, c.runErr)
			}
			if n := countRows(t, f.db, "threads"); n != c.threads {
				t.Fatalf("%d threads left, want %d", n, c.threads)
			}
			if c.threads == 0 {
				return
			}
			last, err := f.chat.ListRecentMessages(t.Context(), testUser.ID, *runs[0].ThreadID, 1)
			if err != nil || len(last) != 1 || !strings.Contains(last[0].Content, "its answer could not be stored") {
				t.Fatalf("last message = %+v, %v, want the note why there is no answer", last, err)
			}
		})
	}
}

func TestScheduledRunLogsAThreadItCouldNotDropAgain(t *testing.T) {
	f := newScheduleFixture(t)
	s := newRunnerServer(t, f, researchClient(""))
	sch := newRunnerSchedule(t, f)
	refuseWrites(t, f.db, "INSERT ON messages")
	if _, err := f.db.Exec(`CREATE TRIGGER keep_threads BEFORE DELETE ON threads BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
	logs := recordLogs(t)

	s.runSchedule(t.Context(), sch, timedRun)

	logs.want(t, "delete run thread failed", "thread_id="+lastRunThread(t, f, sch), "err=")
}

// Without a record of the run nothing says it is running: it does not start.
func TestScheduledRunNeedsItsRecord(t *testing.T) {
	f := newScheduleFixture(t)
	client := researchClient("Nothing new.")
	s := newRunnerServer(t, f, client)
	sch := newRunnerSchedule(t, f)
	refuseWrites(t, f.db, "INSERT ON schedule_runs")
	logs := recordLogs(t)

	s.runSchedule(t.Context(), sch, timedRun)

	logs.want(t, "start schedule run failed", "schedule_id="+sch.ID, "err=")
	if n := countRows(t, f.db, "threads"); n != 0 || len(client.Histories) != 0 {
		t.Fatalf("%d threads and %d model calls without a run", n, len(client.Histories))
	}
}

// The books around a run may fail; its news still reaches the user.
func TestScheduledNewsLandsWhenTheBooksFail(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *sql.DB)
		logs    []string
	}{
		"memory": {
			func(t *testing.T, db *sql.DB) { breakTable(t, db, "schedule_sources") },
			[]string{"load schedule memory failed", "record schedule memory failed"},
		},
		"run record": {
			func(t *testing.T, db *sql.DB) { refuseWrites(t, db, "UPDATE OF status ON schedule_runs") },
			[]string{"finish schedule run failed"},
		},
		"spending": {
			func(t *testing.T, db *sql.DB) {
				refuseWrites(t, db, "UPDATE OF tokens ON schedule_runs WHEN OLD.status != 'running'")
			},
			[]string{"record run usage failed"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			sch := newRunnerSchedule(t, f)
			c.breakIt(t, f.db)
			logs := recordLogs(t)

			thread := newsRun(t, f, researchClient(""), sch, timedRun)

			for _, msg := range c.logs {
				logs.want(t, msg, "schedule_id="+sch.ID, "err=")
			}
			notes, err := f.store.ListNotifications(t.Context(), testUser.ID, 10)
			if err != nil || len(notes) != 1 || notes[0].ThreadID == nil || *notes[0].ThreadID != thread {
				t.Fatalf("notifications = %+v, %v, want the news of thread %s", notes, err, thread)
			}
		})
	}
}

// losingScheduleLLM loses something once a run has its answer: before that
// the run could not even open its thread.
type losingScheduleLLM struct {
	*fakeScheduleLLM
	lose func()
}

func (l losingScheduleLLM) ExtractFindings(ctx context.Context, prompt, answer string) ([]llm.Finding, error) {
	l.lose()
	return l.fakeScheduleLLM.ExtractFindings(ctx, prompt, answer)
}

// loseSharesAfterTheAnswer breaks the shares, which every listing of
// untouched run threads reads.
func loseSharesAfterTheAnswer(t *testing.T, f *scheduleFixture) {
	f.deps.ScheduleLLM = losingScheduleLLM{f.sllm, func() { breakTable(t, f.db, "shared_threads") }}
}

// refuse is refuseWrites as a table test's setup.
func refuse(event string) func(*testing.T, *scheduleFixture) {
	return func(t *testing.T, f *scheduleFixture) {
		t.Helper()
		refuseWrites(t, f.db, event)
	}
}

// The thread before a run goes only once everything about it is settled: any
// failure on the way leaves it readable.
func TestEarlierRunThreadStaysWhenReplacingItFails(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *scheduleFixture)
		log     string
		// attr is schedule_id, or thread_id for the earlier thread's.
		attr string
	}{
		"news not stored":      {refuse("INSERT ON notifications"), "create run news failed", "schedule_id"},
		"threads not listed":   {loseSharesAfterTheAnswer, "list replaceable run threads failed", "schedule_id"},
		"old news not dropped": {refuse("DELETE ON notifications"), "drop replaced run news failed", "thread_id"},
		"thread not deleted":   {refuse("DELETE ON threads"), "replace run thread failed", "thread_id"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			client := researchClient("")
			sch := newRunnerSchedule(t, f)
			first := newsRun(t, f, client, sch, timedRun)
			c.breakIt(t, f)
			logs := recordLogs(t)

			second := newsRun(t, f, client, sch, timedRun)

			attr := "schedule_id=" + sch.ID
			if c.attr == "thread_id" {
				attr = "thread_id=" + first
			}
			logs.want(t, c.log, attr, "err=")
			if n := countRows(t, f.db, "threads WHERE id IN (?, ?)", first, second); n != 2 {
				t.Fatalf("%d of the two run threads left, want both", n)
			}
		})
	}
}

// A run with nothing to report whose thread cannot be dropped keeps it, and
// its record keeps pointing at the answer.
func TestEmptyRunKeepsAThreadItCannotDrop(t *testing.T) {
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *scheduleFixture)
		log     string
	}{
		"check":  {loseSharesAfterTheAnswer, "check run thread failed"},
		"delete": {refuse("DELETE ON threads"), "drop empty run thread failed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			f.sllm.findings = []llm.Finding{}
			c.breakIt(t, f)
			s := newRunnerServer(t, f, researchClient("Nothing new."))
			sch := newRunnerSchedule(t, f)
			logs := recordLogs(t)

			s.runSchedule(t.Context(), sch, timedRun)

			thread := lastRunThread(t, f, sch)
			logs.want(t, c.log, "thread_id="+thread, "err=")
			runs, _ := f.store.ListRuns(t.Context(), testUser.ID, sch.ID, 1)
			if runs[0].Status != schedule.StatusNothingNew || runs[0].MessageID == nil {
				t.Fatalf("run = %+v, want nothing new with its answer", runs[0])
			}
			if n := countRows(t, f.db, "threads WHERE id = ?", thread); n != 1 {
				t.Fatal("the run's thread is gone")
			}
		})
	}
}

// An extraction that failed cannot tell there was nothing to report: the
// thread stays, the answer may hold a report.
func TestFailedExtractionKeepsTheRunThread(t *testing.T) {
	f := newScheduleFixture(t)
	s := newRunnerServer(t, f, researchClient("Dune: Part Three opens 17 Dec [1]."))
	sch := newRunnerSchedule(t, f)
	logs := recordLogs(t)

	s.runSchedule(t.Context(), sch, timedRun)

	logs.want(t, "extract findings failed", "schedule_id="+sch.ID, `err="no findings scripted"`)
	if n := countRows(t, f.db, "threads WHERE id = ?", lastRunThread(t, f, sch)); n != 1 {
		t.Fatal("the run's thread is gone")
	}
}

// A schedule that could not be turned off is not reported as off.
func TestUnreadLimitSaysNothingWhenTheScheduleStaysOn(t *testing.T) {
	f := newScheduleFixture(t)
	client := researchClient("")
	sch := newRunnerSchedule(t, f)
	refuseWrites(t, f.db, "UPDATE OF disabled_reason ON schedules")
	logs := recordLogs(t)
	for range unreadRunLimit {
		newsRun(t, f, client, sch, timedRun)
	}

	logs.want(t, "disable schedule failed", "schedule_id="+sch.ID, "err=")
	if got, err := f.store.GetSchedule(t.Context(), testUser.ID, sch.ID); err != nil || !got.Enabled {
		t.Fatalf("schedule = %+v, %v, want it on", got, err)
	}
	if n := countRows(t, f.db, "notifications WHERE kind = ?", schedule.KindScheduleDisabled); n != 0 {
		t.Fatal("told the user the schedule is off")
	}
}

func TestSecondTimeoutLogsAScheduleItCannotDisable(t *testing.T) {
	f := newScheduleFixture(t)
	sch := newRunnerSchedule(t, f)
	seedTimedOutRun(t, f, sch, time.Now())
	refuseWrites(t, f.db, "UPDATE OF disabled_reason ON schedules")
	logs := recordLogs(t)

	runPastTheTimeLimit(t, f, sch)

	logs.want(t, "disable schedule failed", "schedule_id="+sch.ID, "err=")
	if got, err := f.store.GetSchedule(t.Context(), testUser.ID, sch.ID); err != nil || !got.Enabled {
		t.Fatalf("schedule = %+v, %v, want it on", got, err)
	}
}

// losingThreads loses something once the run's prompt is stored, the last
// step before its time limit starts.
type losingThreads struct {
	*chat.Store
	lose func()
}

func (s losingThreads) AddMessageWithAttachments(ctx context.Context, userID, threadID string, role chat.Role, content string, attachments, pastedTexts json.RawMessage, clientMessageID string) (chat.Message, error) {
	m, err := s.Store.AddMessageWithAttachments(ctx, userID, threadID, role, content, attachments, pastedTexts, clientMessageID)
	s.lose()
	return m, err
}

// Whether the run before also timed out cannot be read: the schedule gets the
// benefit of the doubt and stays on.
func TestTimeoutKeepsTheScheduleWhenEarlierRunsAreUnreadable(t *testing.T) {
	f := newScheduleFixture(t)
	sch := newRunnerSchedule(t, f)
	seedTimedOutRun(t, f, sch, time.Now())
	f.deps.Thread = losingThreads{f.chat, func() { breakTable(t, f.db, "schedule_runs") }}
	logs := recordLogs(t)

	runPastTheTimeLimit(t, f, sch)

	logs.want(t, "list schedule runs failed", "schedule_id="+sch.ID, "err=")
	if got, err := f.store.GetSchedule(t.Context(), testUser.ID, sch.ID); err != nil || !got.Enabled {
		t.Fatalf("schedule = %+v, %v, want it on", got, err)
	}
	if n := countRows(t, f.db, "messages WHERE role = 'assistant' AND content LIKE '%A second run in a row%'"); n != 1 {
		t.Fatalf("%d notes of the timeout, want one", n)
	}
}

// A run without an answer whose note cannot be stored either is still
// recorded as failed.
func TestScheduledRunIsRecordedWithoutItsNote(t *testing.T) {
	f := newScheduleFixture(t)
	s := newRunnerServer(t, f, researchClient(""))
	sch := newRunnerSchedule(t, f)
	refuseWrites(t, f.db, "INSERT ON messages WHEN NEW.role = 'assistant'")
	logs := recordLogs(t)

	s.runSchedule(t.Context(), sch, timedRun)

	thread := lastRunThread(t, f, sch)
	logs.want(t, "persist scheduled run note failed", "thread_id="+thread, "err=")
	if runs, _ := f.store.ListRuns(t.Context(), testUser.ID, sch.ID, 1); runs[0].Status != schedule.StatusFailed || runs[0].Error == "" {
		t.Fatalf("run = %+v, want failed with a reason", runs[0])
	}
}

// One thread that cannot be deleted does not keep the prune from the others.
func TestPruneRunThreadsGoesOnPastAFailure(t *testing.T) {
	f := newScheduleFixture(t)
	s := newRunnerServer(t, f, researchClient(""))
	sch := newRunnerSchedule(t, f)
	now := time.Now()
	var ids []string
	for _, title := range []string{"Stuck", "Free"} {
		thread, err := f.chat.CreateThread(t.Context(), testUser.ID, chat.CreateThreadInput{Title: title, ScheduleID: &sch.ID})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, thread.ID)
	}
	// The stuck one is the oldest: the prune comes to it first.
	for i, id := range ids {
		at := now.Add(-runThreadRetention - time.Duration(3-i)*time.Hour).UTC().Format(time.DateTime)
		if _, err := f.db.Exec(`UPDATE threads SET created_at = ? WHERE id = ?`, at, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`UPDATE schedules SET enabled = 0`); err != nil {
		t.Fatal(err)
	}
	refuseWrites(t, f.db, "DELETE ON threads WHEN OLD.title = 'Stuck'")
	logs := recordLogs(t)

	s.pruneRunThreads(t.Context(), now)

	logs.want(t, "prune run thread failed", "thread_id="+ids[0], "err=")
	if n := countRows(t, f.db, "threads WHERE id = ?", ids[0]); n != 1 {
		t.Fatal("the stuck thread is gone")
	}
	if n := countRows(t, f.db, "threads WHERE id = ?", ids[1]); n != 0 {
		t.Fatal("the prune stopped at the first failure")
	}
}

// An idea's follow-up is claimed once, whatever becomes of its notice.
func TestIdeaFollowUpFailures(t *testing.T) {
	for name, c := range map[string]struct {
		refuse  string
		log     string
		claimed int
	}{
		"claim":  {"UPDATE ON ideas", "claim idea follow-up failed", 0},
		"notice": {"INSERT ON notifications", "create notification failed", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newScheduleFixture(t)
			store := ideas.NewStore(f.db)
			created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			if _, err := store.Create(t.Context(), testUser.ID, ideas.StateOpen, ideas.Input{Title: "Rye", Reason: "too mild", RemindOn: ideas.DateOf("2026-01-05")}, created); err != nil {
				t.Fatal(err)
			}
			f.deps.Ideas = store
			s := newServer(f.deps)
			s.now = func() time.Time { return time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC) }
			refuseWrites(t, f.db, c.refuse)
			logs := recordLogs(t)

			s.sendIdeaFollowUps(t.Context())

			logs.want(t, c.log, "err=")
			if n := countRows(t, f.db, "notifications"); n != 0 {
				t.Fatalf("%d notifications", n)
			}
			if n := countRows(t, f.db, "ideas WHERE reminded_at IS NOT NULL"); n != c.claimed {
				t.Fatalf("%d follow-ups claimed, want %d", n, c.claimed)
			}
		})
	}
}
