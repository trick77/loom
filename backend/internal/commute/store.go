package commute

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/trick77/loom/internal/sqlutil"
)

// speedRetention keeps enough workdays (some 85) that six weeks of school
// holidays stay the smaller part, or their speed would become the usual one.
const speedRetention = 120 * 24 * time.Hour

const stamp = "2006-01-02 15:04:05"

// Store persists ways to work and the speeds along them. Everything of a
// user's is scoped by user.
type Store struct{ db *sql.DB }

// NewStore returns a store backed by db.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

// Get is the user's way to work and the hash of the facts it was read from; ""
// when they never were read.
func (s *Store) Get(ctx context.Context, userID string) (Commute, string, error) {
	c := Commute{Legs: []Leg{}, Roads: []string{}, Push: true}
	var hash, roads string
	err := s.db.QueryRowContext(ctx, `SELECT facts_hash, fact_id, problem, roads, paused, push FROM commutes WHERE user_id = ?`, userID).
		Scan(&hash, &c.FactID, &c.Problem, &roads, &c.Paused, &c.Push)
	if errors.Is(err, sql.ErrNoRows) {
		return c, "", nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(roads), &c.Roads)
	}
	if err != nil {
		return c, "", fmt.Errorf("read commute: %w", err)
	}
	c.Legs, err = s.legs(ctx, userID)
	return c, hash, err
}

func (s *Store) legs(ctx context.Context, userID string) ([]Leg, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT leg, road, from_name, to_name, points, days, start_time, end_time
FROM commute_legs WHERE user_id = ? ORDER BY leg DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list commute legs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []Leg{}
	for rows.Next() {
		var l Leg
		var points, days string
		if err := rows.Scan(&l.Leg, &l.Road, &l.From, &l.To, &points, &days, &l.Start, &l.End); err != nil {
			return nil, fmt.Errorf("scan commute leg: %w", err)
		}
		if err := errors.Join(json.Unmarshal([]byte(points), &l.Points), json.Unmarshal([]byte(days), &l.Days)); err != nil {
			return nil, fmt.Errorf("read commute leg: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Save replaces what the memory says; the user's switches stay as they are.
func (s *Store) Save(ctx context.Context, userID, factsHash string, c Commute) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save commute: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO commutes (user_id, facts_hash, fact_id, problem, roads) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (user_id) DO UPDATE SET facts_hash = excluded.facts_hash, fact_id = excluded.fact_id,
    problem = excluded.problem, roads = excluded.roads, resolved_at = datetime('now')`,
		userID, factsHash, c.FactID, c.Problem, list(c.Roads)); err != nil {
		return fmt.Errorf("save commute: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM commute_legs WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("save commute: clear: %w", err)
	}
	for _, l := range c.Legs {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO commute_legs (user_id, leg, road, from_name, to_name, points, days, start_time, end_time)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, userID, l.Leg, l.Road, l.From, l.To, list(l.Points), list(l.Days), l.Start, l.End); err != nil {
			return fmt.Errorf("save commute: %s: %w", l.Leg, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save commute: commit: %w", err)
	}
	return nil
}

// list is a JSON array; an empty one is [], never null.
func list[T any](values []T) string {
	if len(values) == 0 {
		return "[]"
	}
	out, _ := json.Marshal(values) // plain strings, ints and points never fail
	return string(out)
}

// SetSwitches keeps the user's switches; false when they have no way to work.
func (s *Store) SetSwitches(ctx context.Context, userID string, paused, push bool) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE commutes SET paused = ?, push = ? WHERE user_id = ?`, paused, push, userID)
	if err != nil {
		return false, fmt.Errorf("set commute switches: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Watched is every user's way that is not paused, by user id.
func (s *Store) Watched(ctx context.Context) (map[string]Commute, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT user_id FROM commutes WHERE paused = 0 AND EXISTS (SELECT 1 FROM commute_legs l WHERE l.user_id = commutes.user_id)`)
	if err != nil {
		return nil, fmt.Errorf("list commutes: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan commute: %w", err)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("list commutes: %w", err)
	}
	out := map[string]Commute{}
	for _, id := range ids {
		if out[id], _, err = s.Get(ctx, id); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Trip is the day's way so far.
func (s *Store) Trip(ctx context.Context, userID, day, leg string) (Trip, error) {
	var t Trip
	var pushed string
	err := s.db.QueryRowContext(ctx, `SELECT pushed, hidden FROM commute_trips WHERE user_id = ? AND day = ? AND leg = ?`, userID, day, leg).
		Scan(&pushed, &t.Hidden)
	if errors.Is(err, sql.ErrNoRows) {
		return t, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(pushed), &t.Pushed)
	}
	if err != nil {
		return t, fmt.Errorf("read commute trip: %w", err)
	}
	return t, nil
}

// ClaimPush notes a push before it is sent; false when it went out before or
// the way has had its most. Only the worker claims, one way at a time.
func (s *Store) ClaimPush(ctx context.Context, userID, day, leg, key string, most int) (bool, error) {
	t, err := s.Trip(ctx, userID, day, leg)
	if err != nil || len(t.Pushed) >= most || slices.Contains(t.Pushed, key) {
		return false, err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO commute_trips (user_id, day, leg, pushed) VALUES (?, ?, ?, ?)
ON CONFLICT (user_id, day, leg) DO UPDATE SET pushed = excluded.pushed`, userID, day, leg, list(append(t.Pushed, key)))
	if err != nil {
		return false, fmt.Errorf("claim commute push: %w", err)
	}
	return true, nil
}

// Hide keeps the way's line off the start page for the day.
func (s *Store) Hide(ctx context.Context, userID, day, leg string) error {
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO commute_trips (user_id, day, leg, hidden) VALUES (?, ?, ?, 1)
ON CONFLICT (user_id, day, leg) DO UPDATE SET hidden = 1`, userID, day, leg); err != nil {
		return fmt.Errorf("hide commute: %w", err)
	}
	return nil
}

// AddSpeeds keeps measurements; one already kept stays.
func (s *Store) AddSpeeds(ctx context.Context, speeds []Speed) error {
	for _, v := range speeds {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO traffic_speeds (station, at, speed) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			v.Station, v.At.UTC().Format(stamp), v.Speed); err != nil {
			return fmt.Errorf("add traffic speed: %w", err)
		}
	}
	return nil
}

// Speeds is all that is kept of a station, oldest first.
func (s *Store) Speeds(ctx context.Context, station string) ([]Speed, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, speed FROM traffic_speeds WHERE station = ? ORDER BY at`, station)
	if err != nil {
		return nil, fmt.Errorf("list traffic speeds: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Speed
	for rows.Next() {
		var at string
		v := Speed{Station: station}
		if err := rows.Scan(&at, &v.Speed); err != nil {
			return nil, fmt.Errorf("scan traffic speed: %w", err)
		}
		if v.At, err = sqlutil.ParseTime(at); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Prune drops speeds too old to tell what is usual and trips long over.
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	oldest := now.Add(-speedRetention).UTC()
	_, errSpeeds := s.db.ExecContext(ctx, `DELETE FROM traffic_speeds WHERE at < ?`, oldest.Format(stamp))
	_, errTrips := s.db.ExecContext(ctx, `DELETE FROM commute_trips WHERE day < ?`, oldest.Format(time.DateOnly))
	if err := errors.Join(errSpeeds, errTrips); err != nil {
		return fmt.Errorf("prune commutes: %w", err)
	}
	return nil
}
