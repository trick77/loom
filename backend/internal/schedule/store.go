package schedule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/trick77/loom/internal/sqlutil"
)

// MaxSchedulesPerUser bounds how many schedules one account keeps.
const MaxSchedulesPerUser = 10

// Field limits, enforced by the service before anything is stored.
const (
	MaxNameLength = 120
	// MaxPromptLength keeps a schedule's task to what a short run covers: a
	// 3 KB research brief once ran past the time limit.
	MaxPromptLength   = 2000
	MaxIntervalLength = 200
)

// Run statuses.
const (
	StatusRunning    = "running"
	StatusNew        = "new"
	StatusNothingNew = "nothing_new"
	StatusTokenLimit = "token_limit"
	StatusTimeout    = "timeout"
	StatusFailed     = "failed"
)

// Reasons loom gives a schedule it disabled: runs went past the time limit,
// or their news went unread.
const (
	DisabledTimeout = "timeout"
	DisabledUnread  = "unread"
)

// Notification kinds.
const (
	KindScheduleRun      = "schedule_run"
	KindScheduleDisabled = "schedule_disabled"
	// KindIdeaDue is an idea's follow-up before its due date (IdeaID set).
	KindIdeaDue = "idea_due"
	// KindCommute is what disturbs the way to work now; a click only clears it.
	KindCommute = "commute"
)

// ErrNotFound is a schedule that does not exist for the user.
var ErrNotFound = errors.New("schedule not found")

// ErrLimitReached is a create past MaxSchedulesPerUser.
var ErrLimitReached = fmt.Errorf("at most %d schedules per account", MaxSchedulesPerUser)

// DBTX is the subset of *sql.DB the store uses.
type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

// Store persists schedules, their runs and memory, and notifications. Every
// query is scoped by user id, except the worker's claim across all users.
type Store struct {
	db DBTX
}

// NewStore returns a store backed by db.
func NewStore(db DBTX) *Store {
	return &Store{db: db}
}

// Finding is one item a run reported.
type Finding struct {
	Label     string
	SourceURL string
}

// ts formats a time the way SQLite's datetime('now') does, so stored times
// compare as strings.
func ts(t time.Time) string { return t.UTC().Format(time.DateTime) }

func nullTS(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}

func parseNull(v sql.NullString) (*time.Time, error) {
	if !v.Valid || v.String == "" {
		return nil, nil
	}
	t, err := sqlutil.ParseTime(v.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func nullString(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

const scheduleColumns = "id, user_id, name, prompt, interval_text, cron_template, cron, timezone, enabled, next_run_at, running_at, disabled_reason, disabled_at, created_at, updated_at"

type rowScanner interface{ Scan(...any) error }

func scanSchedule(row rowScanner) (Schedule, error) {
	var s Schedule
	var nextRunAt, runningAt, disabledReason, disabledAt sql.NullString
	var createdAt, updatedAt string
	if err := row.Scan(&s.ID, &s.UserID, &s.Name, &s.Prompt, &s.IntervalText, &s.CronTemplate, &s.Cron, &s.Timezone, &s.Enabled,
		&nextRunAt, &runningAt, &disabledReason, &disabledAt, &createdAt, &updatedAt); err != nil {
		return Schedule{}, err
	}
	s.Running = runningAt.Valid
	s.DisabledReason = disabledReason.String
	var err error
	if s.NextRunAt, err = parseNull(nextRunAt); err != nil {
		return Schedule{}, err
	}
	if s.DisabledAt, err = parseNull(disabledAt); err != nil {
		return Schedule{}, err
	}
	if s.CreatedAt, err = sqlutil.ParseTime(createdAt); err != nil {
		return Schedule{}, err
	}
	if s.UpdatedAt, err = sqlutil.ParseTime(updatedAt); err != nil {
		return Schedule{}, err
	}
	return s, nil
}

// CreateSchedule inserts s for its user, refusing past MaxSchedulesPerUser.
// The count and the insert are one statement, so two concurrent creates cannot
// both slip under the limit.
func (st *Store) CreateSchedule(ctx context.Context, s Schedule) (Schedule, error) {
	id := sqlutil.NewID()
	res, err := st.db.ExecContext(ctx, `
INSERT INTO schedules (id, user_id, name, prompt, interval_text, cron_template, cron, timezone, enabled, next_run_at)
SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
WHERE (SELECT COUNT(*) FROM schedules WHERE user_id = ?) < ?`,
		id, s.UserID, s.Name, s.Prompt, s.IntervalText, s.CronTemplate, s.Cron, s.Timezone, s.Enabled, nullTS(s.NextRunAt),
		s.UserID, MaxSchedulesPerUser)
	if err != nil {
		return Schedule{}, fmt.Errorf("insert schedule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Schedule{}, ErrLimitReached
	}
	return st.GetSchedule(ctx, s.UserID, id)
}

// GetSchedule returns one of the user's schedules, or ErrNotFound.
func (st *Store) GetSchedule(ctx context.Context, userID, id string) (Schedule, error) {
	s, err := scanSchedule(st.db.QueryRowContext(ctx, `SELECT `+scheduleColumns+` FROM schedules WHERE user_id = ? AND id = ?`, userID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	if err != nil {
		return Schedule{}, fmt.Errorf("get schedule: %w", err)
	}
	return s, nil
}

// ListSchedules returns the user's schedules, oldest first.
func (st *Store) ListSchedules(ctx context.Context, userID string) ([]Schedule, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+scheduleColumns+` FROM schedules WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Schedule{}
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan schedule: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SaveSchedule writes the editable fields of s back: name, prompt, interval,
// cron, timezone, enabled, next run and the disabled reason. The user's edit
// starts the unread run count anew.
func (st *Store) SaveSchedule(ctx context.Context, s Schedule) (Schedule, error) {
	var reason any
	if s.DisabledReason != "" {
		reason = s.DisabledReason
	}
	res, err := st.db.ExecContext(ctx, `
UPDATE schedules
SET name = ?, prompt = ?, interval_text = ?, cron_template = ?, cron = ?, timezone = ?, enabled = ?,
    next_run_at = ?, disabled_reason = ?, disabled_at = ?, unread_runs = 0, updated_at = datetime('now')
WHERE user_id = ? AND id = ?`,
		s.Name, s.Prompt, s.IntervalText, s.CronTemplate, s.Cron, s.Timezone, s.Enabled,
		nullTS(s.NextRunAt), reason, nullTS(s.DisabledAt), s.UserID, s.ID)
	if err != nil {
		return Schedule{}, fmt.Errorf("save schedule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Schedule{}, ErrNotFound
	}
	return st.GetSchedule(ctx, s.UserID, s.ID)
}

// SaveScheduleEdit is SaveSchedule for an edit that did not touch enabled:
// enabled and the disabled reason stay as stored, and the next run is s's
// only while the row is still on. An edit reads the row, may ask the model
// for seconds, then writes: a Disable loom decided meanwhile (a timed-out
// run) must stand, not be re-enabled by the edit's stale copy.
func (st *Store) SaveScheduleEdit(ctx context.Context, s Schedule) (Schedule, error) {
	res, err := st.db.ExecContext(ctx, `
UPDATE schedules
SET name = ?, prompt = ?, interval_text = ?, cron_template = ?, cron = ?, timezone = ?,
    next_run_at = CASE WHEN enabled = 1 THEN ? ELSE NULL END, unread_runs = 0, updated_at = datetime('now')
WHERE user_id = ? AND id = ?`,
		s.Name, s.Prompt, s.IntervalText, s.CronTemplate, s.Cron, s.Timezone,
		nullTS(s.NextRunAt), s.UserID, s.ID)
	if err != nil {
		return Schedule{}, fmt.Errorf("save schedule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Schedule{}, ErrNotFound
	}
	return st.GetSchedule(ctx, s.UserID, s.ID)
}

// DeleteSchedule removes the schedule with its runs and memory. Run threads
// still here stay, as ordinary threads.
func (st *Store) DeleteSchedule(ctx context.Context, userID, id string) error {
	res, err := st.db.ExecContext(ctx, `DELETE FROM schedules WHERE user_id = ? AND id = ?`, userID, id)
	if err != nil {
		return fmt.Errorf("delete schedule: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DueSchedules lists enabled, idle schedules whose next run is at or before
// now, across all users, earliest first.
func (st *Store) DueSchedules(ctx context.Context, now time.Time, limit int) ([]Schedule, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT `+scheduleColumns+` FROM schedules
WHERE enabled = 1 AND running_at IS NULL AND next_run_at IS NOT NULL AND next_run_at <= ?
ORDER BY next_run_at LIMIT ?`, ts(now), limit)
	if err != nil {
		return nil, fmt.Errorf("due schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Schedule
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("scan schedule: %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// Claim marks the schedule running for a run outside its slots ("Run now"),
// keeping its next run. It reports false when another run already holds it.
func (st *Store) Claim(ctx context.Context, userID, id string, now time.Time) (bool, error) {
	return st.claim(ctx, `UPDATE schedules SET running_at = ?
WHERE user_id = ? AND id = ? AND running_at IS NULL`, ts(now), userID, id)
}

// ClaimDue marks a due schedule running and moves its next run to next. nil
// leaves it without one: a schedule whose next slot cannot be computed must
// not stay due and run on every tick.
func (st *Store) ClaimDue(ctx context.Context, userID, id string, now time.Time, next *time.Time) (bool, error) {
	return st.claim(ctx, `UPDATE schedules SET running_at = ?, next_run_at = ?
WHERE user_id = ? AND id = ? AND running_at IS NULL`, ts(now), nullTS(next), userID, id)
}

func (st *Store) claim(ctx context.Context, query string, args ...any) (bool, error) {
	res, err := st.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("claim schedule: %w", err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Release ends the schedule's run. A slot that passed while it ran (a "Run
// now" just before it) moves on to next, so the schedule does not run again
// right after.
func (st *Store) Release(ctx context.Context, userID, id string, now time.Time, next *time.Time) error {
	_, err := st.db.ExecContext(ctx, `
UPDATE schedules SET running_at = NULL,
    next_run_at = CASE WHEN next_run_at IS NOT NULL AND next_run_at <= ? THEN ? ELSE next_run_at END
WHERE user_id = ? AND id = ?`, ts(now), nullTS(next), userID, id)
	if err != nil {
		return fmt.Errorf("release schedule: %w", err)
	}
	return nil
}

// Disable turns the schedule off for reason, as loom's own decision.
func (st *Store) Disable(ctx context.Context, userID, id, reason string, at time.Time) error {
	_, err := st.db.ExecContext(ctx, `
UPDATE schedules SET enabled = 0, next_run_at = NULL, disabled_reason = ?, disabled_at = ?, updated_at = datetime('now')
WHERE user_id = ? AND id = ?`, reason, ts(at), userID, id)
	if err != nil {
		return fmt.Errorf("disable schedule: %w", err)
	}
	return nil
}

// ResetInterrupted clears every claim and fails every run left running: at
// boot nothing runs yet, so they are what a previous process left behind.
// It returns the threads those runs wrote into, so the caller can close each
// with a note.
func (st *Store) ResetInterrupted(ctx context.Context) ([]InterruptedRun, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT user_id, thread_id FROM schedule_runs
WHERE status = 'running' AND thread_id IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("list interrupted runs: %w", err)
	}
	var out []InterruptedRun
	for rows.Next() {
		var r InterruptedRun
		if err := rows.Scan(&r.UserID, &r.ThreadID); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan interrupted run: %w", err)
		}
		out = append(out, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := st.db.ExecContext(ctx, `UPDATE schedules SET running_at = NULL WHERE running_at IS NOT NULL`); err != nil {
		return nil, fmt.Errorf("reset schedule claims: %w", err)
	}
	if _, err := st.db.ExecContext(ctx, `
UPDATE schedule_runs SET status = 'failed', error = 'interrupted by a restart', finished_at = datetime('now')
WHERE status = 'running'`); err != nil {
		return nil, fmt.Errorf("fail interrupted runs: %w", err)
	}
	return out, nil
}

// StartRun records a run that begins now.
func (st *Store) StartRun(ctx context.Context, userID, scheduleID string, at time.Time) (string, error) {
	id := sqlutil.NewID()
	_, err := st.db.ExecContext(ctx, `INSERT INTO schedule_runs (id, schedule_id, user_id, started_at) VALUES (?, ?, ?, ?)`,
		id, scheduleID, userID, ts(at))
	if err != nil {
		return "", fmt.Errorf("start run: %w", err)
	}
	return id, nil
}

// AttachRunThread records the thread a run started.
func (st *Store) AttachRunThread(ctx context.Context, userID, runID, threadID string) error {
	_, err := st.db.ExecContext(ctx, `UPDATE schedule_runs SET thread_id = ? WHERE user_id = ? AND id = ?`, threadID, userID, runID)
	if err != nil {
		return fmt.Errorf("attach run thread: %w", err)
	}
	return nil
}

// RunningInThread reports whether a run of the user's is still writing into
// threadID.
func (st *Store) RunningInThread(ctx context.Context, userID, threadID string) (bool, error) {
	var running bool
	err := st.db.QueryRowContext(ctx, `
SELECT EXISTS (SELECT 1 FROM schedule_runs WHERE user_id = ? AND thread_id = ? AND status = 'running')`,
		userID, threadID).Scan(&running)
	if err != nil {
		return false, fmt.Errorf("running in thread: %w", err)
	}
	return running, nil
}

// FinishRun writes a finished run's outcome.
func (st *Store) FinishRun(ctx context.Context, userID string, r Run, at time.Time) error {
	_, err := st.db.ExecContext(ctx, `
UPDATE schedule_runs
SET message_id = ?, finished_at = ?, status = ?, rounds = ?, tokens = ?, cost_nano_usd = ?, duration_ms = ?, error = ?
WHERE user_id = ? AND id = ?`,
		r.MessageID, ts(at), r.Status, r.Rounds, r.Tokens, r.CostNanoUSD, r.DurationMS, r.Error, userID, r.ID)
	if err != nil {
		return fmt.Errorf("finish run: %w", err)
	}
	return nil
}

// SetRunUsage records what a finished run spent, for spending that came after
// FinishRun (its notification's summary).
func (st *Store) SetRunUsage(ctx context.Context, userID, runID string, tokens, costNanoUSD int64) error {
	if _, err := st.db.ExecContext(ctx, `UPDATE schedule_runs SET tokens = ?, cost_nano_usd = ? WHERE user_id = ? AND id = ?`,
		tokens, costNanoUSD, userID, runID); err != nil {
		return fmt.Errorf("set run usage: %w", err)
	}
	return nil
}

const runColumns = "id, schedule_id, thread_id, message_id, started_at, finished_at, status, rounds, tokens, cost_nano_usd, duration_ms, error"

func scanRun(row rowScanner) (Run, error) {
	var r Run
	var threadID, messageID, finishedAt sql.NullString
	var startedAt string
	if err := row.Scan(&r.ID, &r.ScheduleID, &threadID, &messageID, &startedAt, &finishedAt, &r.Status, &r.Rounds, &r.Tokens, &r.CostNanoUSD, &r.DurationMS, &r.Error); err != nil {
		return Run{}, err
	}
	r.ThreadID, r.MessageID = nullString(threadID), nullString(messageID)
	var err error
	if r.StartedAt, err = sqlutil.ParseTime(startedAt); err != nil {
		return Run{}, err
	}
	if r.FinishedAt, err = parseNull(finishedAt); err != nil {
		return Run{}, err
	}
	return r, nil
}

// ListRuns returns the schedule's latest runs, newest first.
func (st *Store) ListRuns(ctx context.Context, userID, scheduleID string, limit int) ([]Run, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+runColumns+` FROM schedule_runs WHERE user_id = ? AND schedule_id = ? ORDER BY started_at DESC, rowid DESC LIMIT ?`,
		userID, scheduleID, limit)
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	runs := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan run: %w", err)
		}
		runs = append(runs, r)
	}
	_ = rows.Close()
	return runs, rows.Err()
}

// lastAnsweredRunStart is when the schedule's latest run that reported
// (something, nothing or as much as the token limit allowed) started; zero
// before any.
func (st *Store) lastAnsweredRunStart(ctx context.Context, userID, scheduleID string) (time.Time, error) {
	var started string
	err := st.db.QueryRowContext(ctx, `
SELECT started_at FROM schedule_runs
WHERE user_id = ? AND schedule_id = ? AND status IN (?, ?, ?)
ORDER BY started_at DESC, rowid DESC LIMIT 1`, userID, scheduleID, StatusNew, StatusNothingNew, StatusTokenLimit).Scan(&started)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("last answered run: %w", err)
	}
	return sqlutil.ParseTime(started)
}

// LastRuns returns each of the user's schedules' latest run, by schedule id.
func (st *Store) LastRuns(ctx context.Context, userID string) (map[string]Run, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT `+runColumns+` FROM schedule_runs r
WHERE r.user_id = ? AND r.rowid = (
    SELECT l.rowid FROM schedule_runs l
    WHERE l.user_id = r.user_id AND l.schedule_id = r.schedule_id
    ORDER BY l.started_at DESC, l.rowid DESC LIMIT 1)`, userID)
	if err != nil {
		return nil, fmt.Errorf("last runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		out[r.ScheduleID] = r
	}
	return out, rows.Err()
}

// DeleteSources forgets one learned source, or all of them when urlKey is "".
func (st *Store) DeleteSources(ctx context.Context, userID, scheduleID, urlKey string) error {
	return st.deleteMemory(ctx, "schedule_sources", "url_key", userID, scheduleID, urlKey)
}

// DeleteQueries forgets one search, or all of them when query is "".
func (st *Store) DeleteQueries(ctx context.Context, userID, scheduleID, query string) error {
	return st.deleteMemory(ctx, "schedule_queries", "query", userID, scheduleID, query)
}

func (st *Store) deleteMemory(ctx context.Context, table, keyColumn, userID, scheduleID, key string) error {
	query := `DELETE FROM ` + table + ` WHERE user_id = ? AND schedule_id = ?`
	args := []any{userID, scheduleID}
	if key != "" {
		query += ` AND ` + keyColumn + ` = ?`
		args = append(args, key)
	}
	if _, err := st.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("delete from %s: %w", table, err)
	}
	return nil
}

// ListSources returns the schedule's learned sources, most finds first.
func (st *Store) ListSources(ctx context.Context, userID, scheduleID string) ([]Source, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT url_key, prefer, fetch_failed_at, browser_ok_at, runs, finds, last_used_at FROM schedule_sources
WHERE user_id = ? AND schedule_id = ? ORDER BY finds DESC, runs DESC, last_used_at DESC, url_key`, userID, scheduleID)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Source{}
	for rows.Next() {
		var s Source
		var failed, ok sql.NullString
		var used string
		if err := rows.Scan(&s.URLKey, &s.Prefer, &failed, &ok, &s.Runs, &s.Finds, &used); err != nil {
			return nil, fmt.Errorf("scan source: %w", err)
		}
		if s.FetchFailedAt, err = parseNull(failed); err != nil {
			return nil, err
		}
		if s.BrowserOKAt, err = parseNull(ok); err != nil {
			return nil, err
		}
		if s.LastUsedAt, err = sqlutil.ParseTime(used); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListQueries returns the schedule's remembered searches, most finds first.
func (st *Store) ListQueries(ctx context.Context, userID, scheduleID string) ([]Query, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT query, runs, finds, empty_runs, last_used_at FROM schedule_queries
WHERE user_id = ? AND schedule_id = ? ORDER BY finds DESC, last_used_at DESC, query`, userID, scheduleID)
	if err != nil {
		return nil, fmt.Errorf("list queries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Query{}
	for rows.Next() {
		var q Query
		var used string
		if err := rows.Scan(&q.Query, &q.Runs, &q.Finds, &q.EmptyRuns, &used); err != nil {
			return nil, fmt.Errorf("scan query: %w", err)
		}
		if q.LastUsedAt, err = sqlutil.ParseTime(used); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// CreateNotification adds an item to the user's inbox.
func (st *Store) CreateNotification(ctx context.Context, userID string, n Notification) error {
	_, err := st.db.ExecContext(ctx, `
INSERT INTO notifications (id, user_id, kind, schedule_id, thread_id, message_id, idea_id, title, body)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, sqlutil.NewID(), userID, n.Kind, n.ScheduleID, n.ThreadID, n.MessageID, n.IdeaID, n.Title, n.Body)
	if err != nil {
		return fmt.Errorf("create notification: %w", err)
	}
	return nil
}

// ReadKind marks all of the user's notifications of a kind read.
func (st *Store) ReadKind(ctx context.Context, userID, kind string) error {
	if _, err := st.db.ExecContext(ctx, `
UPDATE notifications SET read_at = datetime('now') WHERE user_id = ? AND kind = ? AND read_at IS NULL`, userID, kind); err != nil {
		return fmt.Errorf("read notifications: %w", err)
	}
	return nil
}

// CreateRunNews stores a run's news (kind schedule_run, n.ScheduleID set) and,
// when count is set, counts it as one more unread run of the schedule. It
// returns that count: runs with news since the schedule's news was last read
// or the schedule last saved, 0 when not counted. One step: a read right after
// the news lands resets a count that already holds it.
func (st *Store) CreateRunNews(ctx context.Context, userID string, n Notification, count bool) (int, error) {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("create run news: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO notifications (id, user_id, kind, schedule_id, thread_id, message_id, title, body)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, sqlutil.NewID(), userID, KindScheduleRun, n.ScheduleID, n.ThreadID, n.MessageID, n.Title, n.Body); err != nil {
		return 0, fmt.Errorf("create run news: %w", err)
	}
	unread := 0
	if count && n.ScheduleID != nil {
		err := tx.QueryRowContext(ctx, `
UPDATE schedules SET unread_runs = unread_runs + 1 WHERE user_id = ? AND id = ?
RETURNING unread_runs`, userID, *n.ScheduleID).Scan(&unread)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("count unread run: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("create run news: %w", err)
	}
	return unread, nil
}

// ListNotifications returns the user's latest notifications, newest first.
func (st *Store) ListNotifications(ctx context.Context, userID string, limit int) ([]Notification, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT `+notificationColumns+` FROM notifications
WHERE user_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("list notifications: %w", err)
	}
	return scanNotifications(rows)
}

// ListUnread returns the user's unread notifications of kind, newest first.
func (st *Store) ListUnread(ctx context.Context, userID, kind string, limit int) ([]Notification, error) {
	rows, err := st.db.QueryContext(ctx, `
SELECT `+notificationColumns+` FROM notifications
WHERE user_id = ? AND kind = ? AND read_at IS NULL ORDER BY created_at DESC, rowid DESC LIMIT ?`, userID, kind, limit)
	if err != nil {
		return nil, fmt.Errorf("list unread notifications: %w", err)
	}
	return scanNotifications(rows)
}

const notificationColumns = "id, kind, schedule_id, thread_id, message_id, idea_id, title, body, created_at, read_at"

func scanNotifications(rows *sql.Rows) ([]Notification, error) {
	defer func() { _ = rows.Close() }()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		var scheduleID, threadID, messageID, ideaID, readAt sql.NullString
		var created string
		var err error
		if err = rows.Scan(&n.ID, &n.Kind, &scheduleID, &threadID, &messageID, &ideaID, &n.Title, &n.Body, &created, &readAt); err != nil {
			return nil, fmt.Errorf("scan notification: %w", err)
		}
		n.ScheduleID, n.ThreadID, n.MessageID, n.IdeaID = nullString(scheduleID), nullString(threadID), nullString(messageID), nullString(ideaID)
		if n.CreatedAt, err = sqlutil.ParseTime(created); err != nil {
			return nil, err
		}
		if n.ReadAt, err = parseNull(readAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// UnreadCount is how many of the user's notifications are unread.
func (st *Store) UnreadCount(ctx context.Context, userID string) (int, error) {
	var n int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE user_id = ? AND read_at IS NULL`, userID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count unread notifications: %w", err)
	}
	return n, nil
}

// MarkRead marks one notification read, or all of the user's when id is "".
func (st *Store) MarkRead(ctx context.Context, userID, id string) error {
	if id == "" {
		return st.markRead(ctx, readAll, userID)
	}
	return st.markRead(ctx, readOne, userID, id)
}

// MarkThreadRead marks the run news pointing at a thread read; a notice that
// the schedule was disabled stays for the bell.
func (st *Store) MarkThreadRead(ctx context.Context, userID, threadID string) error {
	return st.markRead(ctx, readThread, userID, threadID)
}

// MarkIdeaRead marks an idea's follow-up notices read: the user marked it
// done or hid the follow-up, the bell has nothing left to say about it.
func (st *Store) MarkIdeaRead(ctx context.Context, userID, ideaID string) error {
	return st.markRead(ctx, readIdea, userID, ideaID)
}

// readScope picks the unread notifications a read marks: reset starts the
// unread run count of their schedules anew, mark marks them. Both take the
// user id (?1), then the scope's own argument (?2).
type readScope struct{ reset, mark string }

var (
	readAll    = newReadScope("")
	readOne    = newReadScope(` AND id = ?2`)
	readThread = newReadScope(` AND thread_id = ?2 AND kind = '` + KindScheduleRun + `'`)
	readIdea   = newReadScope(` AND idea_id = ?2 AND kind = '` + KindIdeaDue + `'`)
)

// newReadScope builds a scope from its filter on the user's unread
// notifications, the same in both statements.
func newReadScope(filter string) readScope {
	return readScope{
		reset: `UPDATE schedules SET unread_runs = 0 WHERE user_id = ?1 AND id IN (
  SELECT schedule_id FROM notifications
  WHERE user_id = ?1 AND read_at IS NULL AND kind = '` + KindScheduleRun + `' AND schedule_id IS NOT NULL` + filter + `)`,
		mark: `UPDATE notifications SET read_at = datetime('now') WHERE user_id = ?1 AND read_at IS NULL` + filter,
	}
}

// markRead marks the user's unread notifications in scope read. Reading a
// schedule's run news starts its unread run count anew, in the same step: a
// run counted between the two would be lost.
func (st *Store) markRead(ctx context.Context, scope readScope, args ...any) error {
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mark notifications read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, scope.reset, args...); err != nil {
		return fmt.Errorf("reset unread runs: %w", err)
	}
	if _, err := tx.ExecContext(ctx, scope.mark, args...); err != nil {
		return fmt.Errorf("mark notifications read: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mark notifications read: %w", err)
	}
	return nil
}

// DeleteThreadNews deletes the unread run news pointing at a thread a newer
// run replaces: the newer news supersedes it, and its thread is gone.
func (st *Store) DeleteThreadNews(ctx context.Context, userID, threadID string) error {
	if _, err := st.db.ExecContext(ctx, `
DELETE FROM notifications WHERE user_id = ? AND thread_id = ? AND kind = ? AND read_at IS NULL`,
		userID, threadID, KindScheduleRun); err != nil {
		return fmt.Errorf("delete thread news: %w", err)
	}
	return nil
}

// Prune drops notifications older than notificationRetention and learned
// sources and searches unused for memoryRetention, across all users.
func (st *Store) Prune(ctx context.Context, now time.Time) error {
	for _, stmt := range []struct {
		query string
		age   time.Duration
	}{
		{`DELETE FROM notifications WHERE created_at < ?`, notificationRetention},
		{`DELETE FROM schedule_runs WHERE started_at < ? AND status != 'running'`, runRetention},
		{`DELETE FROM schedule_sources WHERE last_used_at < ?`, memoryRetention},
		{`DELETE FROM schedule_queries WHERE last_used_at < ?`, memoryRetention},
	} {
		if _, err := st.db.ExecContext(ctx, stmt.query, ts(now.Add(-stmt.age))); err != nil {
			return fmt.Errorf("prune: %w", err)
		}
	}
	return nil
}

const (
	notificationRetention = 30 * 24 * time.Hour
	memoryRetention       = 30 * 24 * time.Hour
	// runRetention keeps half a year of run history.
	runRetention = 180 * 24 * time.Hour
)

// trimText cuts s to at most n runes on a rune boundary.
func trimText(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}
