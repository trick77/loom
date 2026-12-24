package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/loom/internal/turn"
	"github.com/trick77/ship/kit/logging"
)

const (
	// scheduleTick is how often the worker looks for due runs.
	scheduleTick = time.Minute
	// maxConcurrentScheduleRuns bounds the runs in flight across all users.
	maxConcurrentScheduleRuns = 2
	// schedulePruneEvery is how often old notifications and stale memory go.
	schedulePruneEvery = time.Hour
	// findingsTimeout bounds the gate call that lists a run's findings.
	findingsTimeout = time.Minute
	// summaryTimeout bounds the call that summarizes a run for its
	// notification; past it the answer's first line stands in.
	summaryTimeout = time.Minute
	// runThreadRetention is how long a run thread the user never took up
	// outlives its run, e.g. the last one of a paused schedule.
	runThreadRetention = 30 * 24 * time.Hour
	// runThreadPruneBatch bounds the run threads one prune deletes; the rest
	// go on the next.
	runThreadPruneBatch = 50
)

// scheduleRuns admits scheduled runs: at most maxConcurrentScheduleRuns in
// flight, and one per user.
type scheduleRuns struct {
	mu     sync.Mutex
	active map[string]bool
	slots  int
}

func newScheduleRuns() *scheduleRuns {
	return &scheduleRuns{active: map[string]bool{}, slots: maxConcurrentScheduleRuns}
}

// admit takes a slot for the user; false when the user already runs one or
// every slot is taken.
func (r *scheduleRuns) admit(userID string) bool {
	return r.take(userID) == nil
}

// take takes a slot for the user, or says why not: errOwnRunActive when the
// user already runs one, errRunBusy when every slot is taken.
func (r *scheduleRuns) take(userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[userID] {
		return errOwnRunActive
	}
	if len(r.active) >= r.slots {
		return errRunBusy
	}
	r.active[userID] = true
	return nil
}

func (r *scheduleRuns) done(userID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, userID)
}

func (s *server) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// scheduleRunTimeout is schedule.RunTimeout unless a test shortened it.
func (s *server) scheduleRunTimeout() time.Duration {
	if s.runTimeout > 0 {
		return s.runTimeout
	}
	return schedule.RunTimeout
}

// scheduleSoftDeadline is schedule.RunSoftDeadline unless a test shortened it.
func (s *server) scheduleSoftDeadline() time.Duration {
	if s.runSoftDeadline > 0 {
		return s.runSoftDeadline
	}
	return schedule.RunSoftDeadline
}

// ScheduleWorker starts the scheduled runs that are due.
type ScheduleWorker struct {
	s *server
}

// Run starts due runs every minute until ctx ends. A claim a previous process
// left behind is cleared first; a schedule whose run time passed while loom
// was down runs once, never once per missed slot.
func (w *ScheduleWorker) Run(ctx context.Context) {
	s := w.s
	if s.schedules == nil {
		return
	}
	interrupted, err := s.schedules.ResetInterrupted(ctx)
	if err != nil {
		slog.WarnContext(ctx, "reset interrupted schedule runs failed", logging.Err(err))
	}
	for _, run := range interrupted {
		s.closeInterruptedRun(ctx, run)
	}
	ticker := time.NewTicker(scheduleTick)
	defer ticker.Stop()
	var pruned, followedUp time.Time
	for {
		w.startDue(ctx)
		if now := s.clock(); now.Sub(followedUp) >= ideaFollowUpEvery {
			followedUp = now
			s.sendIdeaFollowUps(ctx)
		}
		if now := s.clock(); now.Sub(pruned) >= schedulePruneEvery {
			pruned = now
			if err := s.schedules.Prune(ctx, now); err != nil {
				slog.WarnContext(ctx, "prune schedule data failed", logging.Err(err))
			}
			s.pruneRunThreads(ctx, now)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// startDue claims and starts every due schedule a slot admits; the rest wait
// for the next tick.
func (w *ScheduleWorker) startDue(ctx context.Context) {
	s := w.s
	now := s.clock()
	due, err := s.schedules.DueSchedules(ctx, now, 20)
	if err != nil {
		slog.WarnContext(ctx, "list due schedules failed", logging.Err(err))
		return
	}
	for _, sch := range due {
		if !s.runs.admit(sch.UserID) {
			continue
		}
		claimed, err := s.schedules.ClaimDue(ctx, sch.UserID, sch.ID, now, schedule.NextRun(sch, now))
		if err != nil || !claimed {
			s.runs.done(sch.UserID)
			if err != nil {
				slog.WarnContext(ctx, "claim schedule failed", "schedule_id", sch.ID, logging.Err(err))
			}
			continue
		}
		s.startScheduleRun(ctx, sch, timedRun)
	}
}

// runTrigger tells a run the user asked for (Run now, the schedule_run tool)
// from one its schedule started.
type runTrigger int

const (
	timedRun runTrigger = iota
	manualRun
)

// startScheduleRun runs a claimed and admitted schedule in the background.
func (s *server) startScheduleRun(ctx context.Context, sch schedule.Schedule, trigger runTrigger) {
	release := func() {
		detached := context.WithoutCancel(ctx)
		current, err := s.schedules.GetSchedule(detached, sch.UserID, sch.ID)
		if err != nil {
			current = sch
		}
		now := s.clock()
		if err := s.schedules.Release(detached, sch.UserID, sch.ID, now, schedule.NextRun(current, now)); err != nil {
			slog.WarnContext(ctx, "release schedule failed", "schedule_id", sch.ID, logging.Err(err))
		}
		s.runs.done(sch.UserID)
	}
	if !s.background.Spawn(s.lifetime, "schedule:"+sch.ID, func(groupCtx context.Context) {
		defer release()
		s.runSchedule(groupCtx, sch, trigger)
	}) {
		release()
	}
}

// discardEmitter drops a headless run's stream events: nobody follows them.
type discardEmitter struct{}

func (discardEmitter) SendJSON(string, any) error { return nil }

// observations collects a run's tool outcomes from the loop's goroutines.
type observations struct {
	mu  sync.Mutex
	all []schedule.ToolOutcome
}

func (o *observations) add(t turn.ToolObservation) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.all = append(o.all, schedule.ToolOutcome{Kind: t.Tool, URL: t.URL, Query: t.Query, OK: t.OK, FellBack: t.FellBack, ResultURLs: t.ResultURLs})
}

func (o *observations) list() []schedule.ToolOutcome {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.all
}

// runSchedule carries out one run of a claimed schedule: its prompt as a
// headless turn in a thread of its own, then the findings, the memory, the
// run record and, when it has something to report, a notification. A timed
// run that surely had nothing to report leaves no thread: an answer saying so
// is not worth a visit. A manual one keeps its thread: the user asked for the
// answer.
func (s *server) runSchedule(ctx context.Context, sch schedule.Schedule, trigger runTrigger) {
	detached := context.WithoutCancel(ctx)
	start := s.clock()
	// The memory is read before this run is recorded, so its last run is the
	// previous one, not this run in progress.
	memory, err := s.schedules.LoadMemory(detached, sch.UserID, sch.ID)
	if err != nil {
		slog.WarnContext(ctx, "load schedule memory failed", "schedule_id", sch.ID, logging.Err(err))
	}
	runID, err := s.schedules.StartRun(detached, sch.UserID, sch.ID, start)
	if err != nil {
		slog.WarnContext(ctx, "start schedule run failed", "schedule_id", sch.ID, logging.Err(err))
		return
	}
	ctx = logging.With(ctx, "run_id", runID)
	detached = context.WithoutCancel(ctx)
	run := schedule.Run{ID: runID, Status: schedule.StatusFailed}
	// noteThread is set while the thread holds this run's prompt without a
	// reply; whatever ends the run then leaves a line saying why.
	var noteThread string
	// replacing is the run's thread once it holds the prompt: however the run
	// ends, it then replaces the earlier ones the user never took up, after the
	// run is recorded. The old answer stays readable until then. Only a run
	// whose extraction found nothing to report (nothingNew) leaves the earlier ones
	// be; a timed one drops its own thread too.
	var replacing string
	var nothingNew bool
	// announce, once set, tells the user about the run after it is recorded;
	// it reports whether the news landed.
	var announce func() bool
	finish := func() {
		run.DurationMS = s.clock().Sub(start).Milliseconds()
		if err := s.schedules.FinishRun(detached, sch.UserID, run, s.clock()); err != nil {
			slog.WarnContext(ctx, "finish schedule run failed", "schedule_id", sch.ID, logging.Err(err))
		}
	}
	defer func() {
		if p := recover(); p != nil {
			slog.ErrorContext(ctx, "panic recovered in scheduled run", "panic", p, "schedule_id", sch.ID, "stack", string(debug.Stack()))
			run.Status, run.Error = schedule.StatusFailed, "internal error"
			if noteThread != "" {
				s.persistRunNote(detached, sch.UserID, noteThread, "This scheduled run failed: internal error")
			}
		}
		switch {
		case nothingNew && trigger == manualRun:
			// The user asked for this answer: it stays, and so does the last news.
			replacing = ""
		case nothingNew:
			// Dropped while the run still counts as running, so a message the
			// user sends meanwhile is refused (rejectWhileRunning), never
			// deleted with it.
			dropped, takenUp := s.dropEmptyRunThread(detached, sch.UserID, replacing)
			if dropped {
				run.MessageID = nil
			}
			if !takenUp {
				replacing = ""
			}
		}
		finish()
		// The news lands before the earlier threads go: only news that
		// reached the user replaces unread news.
		announced := announce != nil && announce()
		if replacing != "" {
			s.replaceRunThreads(detached, sch.UserID, sch.ID, replacing, announced)
		}
	}()

	user, found, err := s.users.FindByID(detached, sch.UserID)
	if err != nil || !found {
		run.Error = "the account is gone"
		return
	}
	thread, err := s.thread.CreateThread(detached, user.ID, chat.CreateThreadInput{
		Title: sch.Name, ScheduleID: &sch.ID,
	})
	if err != nil {
		slog.WarnContext(ctx, "create run thread failed", "schedule_id", sch.ID, logging.Err(err))
		run.Error = "could not open a thread for the run"
		return
	}
	// A thread the run cannot record or give its prompt would sit in the
	// recents empty, unreachable from the run: it goes again.
	dropThread := func(message string, err error) {
		slog.WarnContext(ctx, "set up run thread failed", "schedule_id", sch.ID, logging.Err(err))
		run.Error = message
		if _, err := s.thread.DeleteThread(detached, user.ID, thread.ID); err != nil {
			slog.WarnContext(ctx, "delete run thread failed", "thread_id", thread.ID, logging.Err(err))
		}
	}
	if err := s.schedules.AttachRunThread(detached, user.ID, runID, thread.ID); err != nil {
		dropThread("could not record the run's thread", err)
		return
	}
	userMessage, err := s.thread.AddMessageWithAttachments(detached, user.ID, thread.ID, chat.RoleUser, sch.Prompt, nil, nil, "")
	if err != nil {
		dropThread("could not store the prompt", err)
		return
	}
	noteThread, replacing = thread.ID, thread.ID

	timedCtx, cancel := context.WithTimeout(ctx, s.scheduleRunTimeout())
	defer cancel()
	runCtx, stop := context.WithCancelCause(timedCtx)
	defer stop(nil)
	// Only the loop below writes artifacts, so only it is stoppable by a
	// thread delete; registered after the deferred cleanup above, so it is
	// gone before that drops this run's own thread (no wait on itself).
	endResearch := s.runStreams.register(user.ID, thread.ID, "", stop, nil)
	defer endResearch()
	usageTotal := llm.NewUsageAccumulator()
	inference := llm.InferenceMetadata{UserID: user.ID, Username: user.Username, ThreadID: thread.ID}
	streamCtx := llm.WithInferenceMetadata(llm.WithUsageAccumulator(runCtx, usageTotal), inference)
	turnCtx := llm.WithUsageAccumulator(llm.WithInferenceMetadata(detached, inference), usageTotal)
	costs := s.engine.NewCostSettler(user, userMessage.ID, usageTotal)
	defer func() {
		costs.Settle(detached)
		total := usageTotal.Total()
		run.Tokens = int64(total.TotalTokens)
		run.CostNanoUSD, _ = usageTotal.Cost()
	}()
	var seen observations
	turnRun := s.engine.Prepare(turn.RunConfig{
		Stream:      discardEmitter{},
		User:        user,
		Thread:      thread,
		UserMessage: userMessage,
		Usage:       usageTotal,
		Start:       start,
		// The run's date, fire time and last-run anchor read in the schedule's
		// own zone, as the pages it checks do.
		Timezone: sch.Timezone,
		Scheduled: &turn.ScheduledRun{
			TokenBudget:  schedule.RunTokenBudget,
			SoftDeadline: start.Add(s.scheduleSoftDeadline()),
			Memory:       memory.Block(),
			Since:        memory.Since,
			Observe:      seen.add,
			Now:          s.clock,
		},
	}, turn.PrepareInput{StreamCtx: streamCtx, TurnCtx: turnCtx, ReqCtx: detached})
	result, loopErr := turnRun.RunAssistantLoop(streamCtx)
	endResearch()
	run.Rounds = result.Rounds

	if errors.Is(context.Cause(runCtx), errStreamThreadDeleted) {
		// The user deleted the thread: nothing to note it in, and the
		// earlier run threads stay (none replaces them).
		run.Error = "the run's thread was deleted"
		noteThread, replacing = "", ""
		return
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		run.Status, run.Error = schedule.StatusTimeout, "the run took longer than the time limit"
		noteThread = ""
		minutes := int(schedule.RunTimeout / time.Minute)
		// A schedule off by now (run by hand while off, or paused during the
		// run) is not turned off again; the user's own pause stays theirs.
		if current, err := s.schedules.GetSchedule(detached, user.ID, sch.ID); err != nil || !current.Enabled {
			s.persistRunNote(detached, user.ID, thread.ID, fmt.Sprintf("This scheduled run took longer than %d minutes and was stopped.", minutes))
			return
		}
		// One slow model call is no reason to turn a schedule off; a second
		// run in a row past the limit is.
		if s.previousRunTimedOut(detached, sch, runID) {
			s.disableAfterTimeout(detached, user, sch, thread)
			return
		}
		s.persistRunNote(detached, user.ID, thread.ID, fmt.Sprintf(
			"This scheduled run took longer than %d minutes and was stopped. A second run in a row past the limit turns the schedule off.", minutes))
		return
	}
	// failWith ends a run without an answer: a line in the thread says why.
	failWith := func(message, note string) {
		run.Error = message
		noteThread = ""
		s.persistRunNote(detached, user.ID, thread.ID, note)
	}
	if ctx.Err() != nil {
		// Shutdown: the run is not the schedule's fault.
		failWith("interrupted by a shutdown", "This scheduled run was interrupted by a restart.")
		return
	}
	if loopErr != nil || strings.TrimSpace(result.Content) == "" {
		message := "the run produced no answer"
		if loopErr != nil {
			message = turn.StreamFailureMessage(loopErr, result, "schedule", thread.ID)
		}
		failWith(message, "This scheduled run failed: "+message)
		return
	}
	assistant, err := turnRun.PersistAssistantTurn(detached, &result)
	if err != nil {
		slog.WarnContext(ctx, "persist scheduled answer failed", "schedule_id", sch.ID, logging.Err(err))
		failWith("could not store the answer", "This scheduled run failed: its answer could not be stored.")
		return
	}
	noteThread = ""
	costs.SetAssistant(assistant)
	run.MessageID = &assistant.ID
	if result.Interrupted {
		// A stalled answer is kept for the reader, but its cut-off list is no
		// record of what was found: the next run reports the rest.
		run.Error = "the answer was cut off"
		return
	}

	// The extraction gets its own deadline, and ends with the server: the
	// run's own limit is spent by now.
	extractCtx, cancelExtract := context.WithTimeout(
		llm.WithUsageAccumulator(llm.WithInferenceMetadata(ctx, inference), usageTotal), findingsTimeout)
	defer cancelExtract()
	reported, extracted := s.recordFindings(extractCtx, user.ID, sch, result, seen.list())
	switch {
	case result.LimitHit == turn.LimitTokens:
		run.Status = schedule.StatusTokenLimit
	case len(reported) > 0:
		run.Status = schedule.StatusNew
	default:
		run.Status = schedule.StatusNothingNew
		// A failed extraction cannot tell: the answer may hold a report.
		nothingNew = extracted
	}
	if len(reported) == 0 {
		return
	}
	// The summary is written after the run is recorded: its call counts
	// neither toward the run's duration (which the next run's prompt reads)
	// nor keeps the thread refusing replies as still running.
	announce = func() bool {
		summaryCtx, cancelSummary := context.WithTimeout(
			llm.WithUsageAccumulator(llm.WithInferenceMetadata(ctx, inference), usageTotal), summaryTimeout)
		defer cancelSummary()
		body := s.runSummary(summaryCtx, user, sch, result.Content)
		costs.Settle(detached)
		// The run was recorded before the summary: its row gets the summary's
		// spending too, so it matches the thread's cost.
		cost, _ := usageTotal.Cost()
		if err := s.schedules.SetRunUsage(detached, user.ID, runID, int64(usageTotal.Total().TotalTokens), cost); err != nil {
			slog.WarnContext(ctx, "record run usage failed", "schedule_id", sch.ID, logging.Err(err))
		}
		return s.announceRun(detached, user, sch, thread, trigger, schedule.Notification{
			Kind:       schedule.KindScheduleRun,
			ScheduleID: &sch.ID,
			ThreadID:   &thread.ID,
			MessageID:  &assistant.ID,
			Title:      sch.Name,
			Body:       body,
		})
	}
}

// unreadRunLimit is how many runs with news in a row may go unread before the
// schedule turns itself off: nobody reads it any more, it only costs.
const unreadRunLimit = 5

// announceRun stores and pushes a run's news, and reports whether it landed.
// A timed run's news counts as unread; the schedule turns off once
// unreadRunLimit runs in a row went unread. A run by hand never counts: the
// user asked for it.
func (s *server) announceRun(ctx context.Context, user auth.User, sch schedule.Schedule, thread chat.Thread, trigger runTrigger, news schedule.Notification) bool {
	unread, err := s.schedules.CreateRunNews(ctx, user.ID, news, trigger == timedRun)
	if err != nil {
		slog.WarnContext(ctx, "create run news failed", "schedule_id", sch.ID, logging.Err(err))
		return false
	}
	s.pushNotification(ctx, user.ID, news)
	if unread >= unreadRunLimit {
		s.disableAfterUnread(ctx, user, sch, thread)
	}
	return true
}

// disableAfterUnread turns a schedule off whose news went unread
// unreadRunLimit runs in a row, says so in its thread and tells the user.
func (s *server) disableAfterUnread(ctx context.Context, user auth.User, sch schedule.Schedule, thread chat.Thread) {
	// A schedule off by now (paused during the run) is not turned off again;
	// the user's own pause stays theirs.
	if current, err := s.schedules.GetSchedule(ctx, user.ID, sch.ID); err != nil || !current.Enabled {
		return
	}
	if err := s.schedules.Disable(ctx, user.ID, sch.ID, schedule.DisabledUnread, s.clock()); err != nil {
		slog.WarnContext(ctx, "disable schedule failed", "schedule_id", sch.ID, logging.Err(err))
		return
	}
	s.persistRunNote(ctx, user.ID, thread.ID, fmt.Sprintf("The news of %d runs in a row went unread, so the schedule was disabled.", unreadRunLimit))
	s.notify(ctx, user.ID, schedule.Notification{
		Kind:       schedule.KindScheduleDisabled,
		ScheduleID: &sch.ID,
		ThreadID:   &thread.ID,
		Title:      sch.Name + " was disabled",
		Body:       fmt.Sprintf("The news of %d runs in a row went unread. Open the schedule to enable it again.", unreadRunLimit),
	})
}

// runSummary is a run's notification body: the model's short summary of the
// answer as plain text, or the answer's first line when that fails.
func (s *server) runSummary(ctx context.Context, user auth.User, sch schedule.Schedule, answer string) string {
	summary, err := s.scheduleLLM.SummarizeRun(ctx, sch.Prompt, answer, user.ResponseLanguageName())
	if summary = schedule.PlainLine(summary, llm.RunSummaryMaxChars); err != nil || summary == "" {
		slog.WarnContext(ctx, "summarize scheduled run failed", "schedule_id", sch.ID, logging.Err(err))
		return schedule.Teaser(answer)
	}
	return summary
}

// recordFindings lists the items the answer reported: whether there are any
// decides if the run notifies and keeps its thread, and their sources teach
// the schedule's memory which pages and searches led to them. extracted is
// false when the extraction failed: no item then does not mean there was
// nothing to report.
func (s *server) recordFindings(ctx context.Context, userID string, sch schedule.Schedule, result turn.LoopResult, seen []schedule.ToolOutcome) (found []schedule.Finding, extracted bool) {
	items, err := s.scheduleLLM.ExtractFindings(ctx, sch.Prompt, result.Content)
	if err != nil {
		slog.WarnContext(ctx, "extract findings failed", "schedule_id", sch.ID, logging.Err(err))
	}
	urls := result.SourceURLs()
	found = make([]schedule.Finding, 0, len(items))
	for _, item := range items {
		found = append(found, schedule.Finding{Label: item.Label, SourceURL: urls[item.Source]})
	}
	if err := s.schedules.RecordRun(context.WithoutCancel(ctx), userID, sch.ID, seen, found, s.clock()); err != nil {
		slog.WarnContext(ctx, "record schedule memory failed", "schedule_id", sch.ID, logging.Err(err))
	}
	return found, err == nil
}

// previousRunTimedOut reports whether the run before runID also went past the
// time limit, with no edit or re-enable of the schedule since: either starts
// the count anew.
func (s *server) previousRunTimedOut(ctx context.Context, sch schedule.Schedule, runID string) bool {
	runs, err := s.schedules.ListRuns(ctx, sch.UserID, sch.ID, 2)
	if err != nil {
		slog.WarnContext(ctx, "list schedule runs failed", "schedule_id", sch.ID, logging.Err(err))
		return false
	}
	for _, r := range runs {
		if r.ID != runID {
			return r.Status == schedule.StatusTimeout && !r.StartedAt.Before(sch.UpdatedAt)
		}
	}
	return false
}

// disableAfterTimeout turns a schedule off whose second run in a row went past
// the time limit, says so in its thread and tells the user.
func (s *server) disableAfterTimeout(ctx context.Context, user auth.User, sch schedule.Schedule, thread chat.Thread) {
	minutes := int(schedule.RunTimeout / time.Minute)
	if err := s.schedules.Disable(ctx, user.ID, sch.ID, schedule.DisabledTimeout, s.clock()); err != nil {
		slog.WarnContext(ctx, "disable schedule failed", "schedule_id", sch.ID, logging.Err(err))
	}
	s.persistRunNote(ctx, user.ID, thread.ID, fmt.Sprintf("Two scheduled runs in a row took longer than %d minutes, so the schedule was disabled.", minutes))
	s.notify(ctx, user.ID, schedule.Notification{
		Kind:       schedule.KindScheduleDisabled,
		ScheduleID: &sch.ID,
		ThreadID:   &thread.ID,
		Title:      sch.Name + " was disabled",
		Body:       fmt.Sprintf("Two runs in a row took longer than %d minutes. Open the schedule to change it or enable it again.", minutes),
	})
}

// dropEmptyRunThread deletes a nothing-new run's thread unless the user took
// it up during the run (takenUp): only such a thread then replaces the earlier
// ones like any run's. Otherwise, dropped or not, the earlier run threads
// stay: the last news remains readable.
func (s *server) dropEmptyRunThread(ctx context.Context, userID, threadID string) (dropped, takenUp bool) {
	untouched, err := s.thread.IsUntouchedRunThread(ctx, userID, threadID)
	if err != nil {
		slog.WarnContext(ctx, "check run thread failed", "thread_id", threadID, logging.Err(err))
		return false, false
	}
	if !untouched {
		return false, true
	}
	if _, err := s.deleteThreadWithData(ctx, userID, threadID); err != nil {
		slog.WarnContext(ctx, "drop empty run thread failed", "thread_id", threadID, logging.Err(err))
		return false, false
	}
	return true, false
}

// replaceRunThreads deletes the schedule's run threads before keepThreadID
// that the user never took up. One they asked something in, starred, filed
// or shared stays. Unread news goes only for news (withNews): a failed run
// must not make the last news vanish unseen. Replaced news leaves the bell.
func (s *server) replaceRunThreads(ctx context.Context, userID, scheduleID, keepThreadID string, withNews bool) {
	ids, err := s.thread.ReplaceableScheduleThreads(ctx, userID, scheduleID, keepThreadID, withNews)
	if err != nil {
		slog.WarnContext(ctx, "list replaceable run threads failed", "schedule_id", scheduleID, logging.Err(err))
		return
	}
	for _, id := range ids {
		if withNews {
			if err := s.schedules.DeleteThreadNews(ctx, userID, id); err != nil {
				slog.WarnContext(ctx, "drop replaced run news failed", "thread_id", id, logging.Err(err))
				continue
			}
		}
		if _, err := s.deleteThreadWithData(ctx, userID, id); err != nil {
			slog.WarnContext(ctx, "replace run thread failed", "thread_id", id, logging.Err(err))
		}
	}
}

// pruneRunThreads deletes run threads the user never took up once they are
// older than runThreadRetention.
func (s *server) pruneRunThreads(ctx context.Context, now time.Time) {
	refs, err := s.thread.StaleScheduleThreads(ctx, now.Add(-runThreadRetention), runThreadPruneBatch)
	if err != nil {
		slog.WarnContext(ctx, "list stale run threads failed", logging.Err(err))
		return
	}
	for _, ref := range refs {
		if _, err := s.deleteThreadWithData(ctx, ref.UserID, ref.ThreadID); err != nil {
			slog.WarnContext(ctx, "prune run thread failed", "thread_id", ref.ThreadID, logging.Err(err))
		}
	}
}

// closeInterruptedRun notes under a prompt the previous process left without
// a reply. A run that stopped before it stored its prompt left none.
func (s *server) closeInterruptedRun(ctx context.Context, run schedule.InterruptedRun) {
	last, err := s.thread.ListRecentMessages(ctx, run.UserID, run.ThreadID, 1)
	if err != nil || len(last) == 0 || last[0].Role != chat.RoleUser {
		return
	}
	s.persistRunNote(ctx, run.UserID, run.ThreadID, "This scheduled run was interrupted by a restart.")
}

// persistRunNote ends a run that has no answer with a line saying why, so the
// thread never holds a prompt without a reply.
func (s *server) persistRunNote(ctx context.Context, userID, threadID, note string) {
	if _, err := s.thread.AddMessageWithCitations(ctx, userID, threadID, chat.RoleAssistant, note, chat.MessageTokenUsage{}, nil, nil, nil, nil, false); err != nil {
		slog.WarnContext(ctx, "persist scheduled run note failed", "thread_id", threadID, logging.Err(err))
	}
}

func (s *server) notify(ctx context.Context, userID string, n schedule.Notification) {
	if err := s.schedules.CreateNotification(ctx, userID, n); err != nil {
		slog.WarnContext(ctx, "create notification failed", logging.Err(err))
	}
	s.pushNotification(ctx, userID, n)
}

// scheduleNamer names a schedule from its prompt with the title generator.
type scheduleNamer struct{ s *server }

func (n scheduleNamer) NameSchedule(ctx context.Context, userID, prompt string) (string, error) {
	language := ""
	if user, found, err := n.s.users.FindByID(ctx, userID); err == nil && found {
		language = user.ResponseLanguageName()
	}
	return n.s.llm.GenerateThreadTitle(ctx, prompt, "", language)
}
