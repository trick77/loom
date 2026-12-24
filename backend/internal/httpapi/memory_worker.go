package httpapi

import (
	"context"
	"log/slog"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/background"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/ship/kit/logging"
)

// MemoryWorker runs the periodic, activity-gated memory refresh so generation no
// longer fires on every assistant turn. It sweeps every memoryBatchInterval and,
// for each user/project, only regenerates a memory that has new activity (a
// created or updated thread) and is past its debounce window: once a day for user
// memory, once an hour for project memory. Project memory is also refreshed
// responsively after a turn (see maybeRefreshProjectMemoryAsync); this sweep is
// the backstop that catches scopes whose last activity did not re-trigger that
// path, and it is the sole driver for user memory.
type MemoryWorker struct {
	s *server
}

// ResumeQueuedTurns answers the messages a restart left queued; see
// resumeQueuedTurns. A boot task: it returns once their turns are started.
func (w *MemoryWorker) ResumeQueuedTurns(ctx context.Context) {
	w.s.resumeQueuedTurns(ctx)
}

// Run sweeps every memoryBatchInterval until ctx is cancelled. Intended to be
// launched in its own goroutine at server startup with the process-lifetime
// context, so it stops cleanly on shutdown.
func (w *MemoryWorker) Run(ctx context.Context) {
	// An initial sweep shortly after boot populates memory without waiting a full
	// interval. This matters most for user memory, which — unlike project memory —
	// has no per-turn refresh path, so without it a process that restarts more
	// often than the interval could starve user memory indefinitely. The short
	// delay keeps it off the startup hot path.
	select {
	case <-ctx.Done():
		return
	case <-time.After(memoryBatchInitialDelay):
	}
	w.runOnce(ctx)

	ticker := time.NewTicker(memoryBatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

// runOnce performs a single sweep across every user and their projects. Each
// scope is gated/debounced inside refreshMemoryIfDue, so an idle scope costs only
// a couple of cheap DB reads and never an LLM call. Every scope is isolated with
// recover so one panic (a store/LLM edge, a nil deref) cannot kill the long-lived
// worker goroutine and silently stop all future refreshes.
func (w *MemoryWorker) runOnce(ctx context.Context) {
	s := w.s
	if s.thread == nil || s.users == nil || s.llm == nil {
		return
	}
	users, err := s.users.ListUsers(ctx)
	if err != nil {
		slog.Warn("list users failed", "area", "memory sweep", logging.Err(err))
		return
	}
	for _, user := range users {
		if ctx.Err() != nil {
			return
		}
		w.safely("user:"+user.ID, func() { w.refreshUserMemory(ctx, user) })
		// After the refresh, so a place the user just named is read; facts
		// unchanged since the last time cost two queries.
		w.safely("location:"+user.ID, func() {
			if err := s.resolveLocation(ctx, user); err != nil {
				slog.Warn("deriving the user's location failed", "area", "memory sweep", "user_id", user.ID, logging.Err(err))
			}
		})
		w.safely("commute:"+user.ID, func() {
			if err := s.resolveCommute(ctx, user); err != nil {
				slog.Warn("deriving the user's commute failed", "area", "memory sweep", "user_id", user.ID, logging.Err(err))
			}
		})
		w.safely("projects:"+user.ID, func() { w.refreshProjectMemories(ctx, user) })
	}
}

// safely runs fn, recovering from any panic so a single bad scope cannot abort
// the rest of the sweep or kill the worker goroutine. Mirrors the recovery
// middleware that protects the HTTP path.
func (w *MemoryWorker) safely(label string, fn func()) {
	defer background.LogPanic("memory_sweep:" + label)
	fn()
}

// refreshUserMemory folds one user's new messages into their facts if due
// (>= memoryUserRefreshAge since the last refresh, or a full batch waiting).
// Each model call carries its own timeout, so a long backlog is not cut short.
func (w *MemoryWorker) refreshUserMemory(ctx context.Context, user auth.User) {
	err := w.s.refreshUserFactsIfDue(ctx, user, memoryUserRefreshAge)
	switch {
	case err == nil:
	case isFactRefreshSkippable(err):
		slog.Info("user facts refresh deferred to the next sweep", "area", "memory sweep", "user_id", user.ID, logging.Err(err))
	default:
		slog.Warn("user facts refresh failed", "area", "memory sweep", "user_id", user.ID, logging.Err(err))
	}
}

// refreshProjectMemories refreshes each of the user's (non-archived) projects'
// memory if due and stale (>= memoryProjectDebounce since its last refresh).
func (w *MemoryWorker) refreshProjectMemories(ctx context.Context, user auth.User) {
	projects, err := w.s.thread.ListProjects(ctx, user.ID, false)
	if err != nil {
		slog.Warn("list projects failed", "area", "memory sweep", "user_id", user.ID, logging.Err(err))
		return
	}
	for _, project := range projects {
		if ctx.Err() != nil {
			return
		}
		w.safely("project:"+project.ID, func() { w.refreshProjectMemory(ctx, user, project) })
	}
}

func (w *MemoryWorker) refreshProjectMemory(ctx context.Context, user auth.User, project chat.Project) {
	rctx, cancel := context.WithTimeout(ctx, memoryBackgroundTimeout)
	defer cancel()
	if err := w.s.refreshMemoryIfDue(rctx, user, w.s.projectMemoryScope(user, project), memoryProjectDebounce); err != nil {
		slog.Warn("project memory refresh failed", "area", "memory sweep", "project_id", project.ID, logging.Err(err))
	}
	// Refresh the project's big-picture description (a summary of its thread titles)
	// as the count-gated backstop to the per-title trigger: the gate is a cheap no-op
	// when no new thread has been titled, and catches any thread titled during a
	// debounce window that no later trigger swept up. Best-effort; errors are logged
	// inside refreshProjectDescriptionIfDue.
	if err := w.s.refreshProjectDescriptionIfDue(rctx, user, project.ID); err != nil {
		slog.Warn("project description refresh failed", "area", "memory sweep", "project_id", project.ID, logging.Err(err))
	}
}
