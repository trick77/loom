package httpapi

import (
	"bytes"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// errStorage is what the failing fakes answer; storageErr is how a line
// carries it.
const errStorage = storageError("disk I/O error")

type storageError string

func (e storageError) Error() string { return string(e) }

const storageErr = `err="disk I/O error"`

// lockedLogs is a log a test may read while background work writes it.
type lockedLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLogs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLogs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func recordLogs(t *testing.T) *lockedLogs {
	t.Helper()
	logs := &lockedLogs{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

// has reports whether one line carries msg and every attr (key=value).
func (l *lockedLogs) has(msg string, attrs ...string) bool {
	for line := range strings.Lines(l.String()) {
		if !strings.Contains(line, fmt.Sprintf("msg=%q", msg)) {
			continue
		}
		found := true
		for _, attr := range attrs {
			found = found && strings.Contains(line, " "+attr)
		}
		if found {
			return true
		}
	}
	return false
}

func (l *lockedLogs) want(t *testing.T, msg string, attrs ...string) {
	t.Helper()
	if !l.has(msg, attrs...) {
		t.Errorf("no line %q with %v in:\n%s", msg, attrs, l.String())
	}
}

// breakTable makes every statement on table fail, reads included.
func breakTable(t *testing.T, db *sql.DB, table string) {
	t.Helper()
	if _, err := db.Exec(`ALTER TABLE ` + table + ` RENAME TO ` + table + `_gone`); err != nil {
		t.Fatal(err)
	}
}

// refuseWrites makes the writes that match event ("INSERT ON threads",
// "UPDATE OF status ON schedule_runs", with WHEN if needed) fail; reads and
// other writes go on.
func refuseWrites(t *testing.T, db *sql.DB, event string) {
	t.Helper()
	if _, err := db.Exec(`CREATE TRIGGER refuse_writes BEFORE ` + event + ` BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`); err != nil {
		t.Fatal(err)
	}
}

// countRows is a SELECT COUNT(*) on the rest of the query.
func countRows(t *testing.T, db *sql.DB, from string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM `+from, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
