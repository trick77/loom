package commute_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/trick77/loom/internal/commute"
	"github.com/trick77/loom/internal/store"
)

func openStore(t *testing.T) (*commute.Store, *sql.DB) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, id := range []string{"u1", "u2"} {
		if _, err := db.Exec(`INSERT INTO users (id, oidc_subject, username, role) VALUES (?, ?, ?, 'user')`, id, "sub-"+id, id); err != nil {
			t.Fatal(err)
		}
	}
	return commute.NewStore(db), db
}

func leg(name string) commute.Leg {
	return commute.Leg{Leg: name, Road: "A14", From: "Rotkreuz", To: "Luzern", Points: []commute.Point{{Code: "1", Name: "a"}, {Code: "2", Name: "b"}},
		Days: []int{1, 5}, Start: "07:00", End: "08:00"}
}

func TestStoreKeepsTheCommute(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	if c, hash, err := st.Get(ctx, "u1"); err != nil || hash != "" || len(c.Legs) != 0 || !c.Push || c.Paused {
		t.Fatalf("never read: %+v %q %v", c, hash, err)
	}
	if ok, err := st.SetSwitches(ctx, "u1", true, true); err != nil || ok {
		t.Fatalf("switches without a commute: %v %v", ok, err)
	}
	want := commute.Commute{Legs: []commute.Leg{leg(commute.Out), leg(commute.Back)}, FactID: "f1"}
	if err := st.Save(ctx, "u1", "h1", want); err != nil {
		t.Fatal(err)
	}
	got, hash, err := st.Get(ctx, "u1")
	if err != nil || hash != "h1" || got.FactID != "f1" || !reflect.DeepEqual(got.Legs, want.Legs) {
		t.Fatalf("got %+v %q %v", got, hash, err)
	}
	if c, _, err := st.Get(ctx, "u2"); err != nil || len(c.Legs) != 0 {
		t.Fatalf("another user: %+v %v", c, err)
	}
	if w, err := st.Watched(ctx); err != nil || len(w) != 1 || len(w["u1"].Legs) != 2 {
		t.Fatalf("watched: %+v %v", w, err)
	}
	// The switches outlive a new reading.
	if ok, err := st.SetSwitches(ctx, "u1", true, false); err != nil || !ok {
		t.Fatalf("switches: %v %v", ok, err)
	}
	if err := st.Save(ctx, "u1", "h2", commute.Commute{Problem: commute.ProblemRoad, Roads: []string{"A14", "A4"}}); err != nil {
		t.Fatal(err)
	}
	got, hash, err = st.Get(ctx, "u1")
	if err != nil || hash != "h2" || len(got.Legs) != 0 || got.Problem != commute.ProblemRoad || len(got.Roads) != 2 || !got.Paused || got.Push {
		t.Fatalf("read again: %+v %q %v", got, hash, err)
	}
	if w, err := st.Watched(ctx); err != nil || len(w) != 0 {
		t.Fatalf("paused, no way: %+v %v", w, err)
	}
}

func TestTripClaimsEachPushOnce(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	claim := func(user, day, key string) bool {
		ok, err := st.ClaimPush(ctx, user, day, commute.Out, key, 2)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !claim("u1", "2027-02-10", "s1") || claim("u1", "2027-02-10", "s1") {
		t.Fatal("a push goes out once")
	}
	if err := st.Hide(ctx, "u1", "2027-02-10", commute.Out); err != nil {
		t.Fatal(err)
	}
	if !claim("u1", "2027-02-10", "s2") || claim("u1", "2027-02-10", "s3") {
		t.Fatal("two at most")
	}
	if !claim("u1", "2027-02-11", "s1") || !claim("u2", "2027-02-10", "s1") {
		t.Fatal("another day, another user")
	}
	if trip, err := st.Trip(ctx, "u1", "2027-02-10", commute.Out); err != nil || !trip.Hidden || len(trip.Pushed) != 2 {
		t.Fatalf("trip %+v %v", trip, err)
	}
	if trip, err := st.Trip(ctx, "u2", "2027-02-10", commute.Out); err != nil || trip.Hidden {
		t.Fatalf("another user's %+v %v", trip, err)
	}
}

func TestSpeedsAreKeptAndPruned(t *testing.T) {
	ctx := context.Background()
	st, _ := openStore(t)
	now := time.Date(2027, 2, 10, 6, 30, 0, 0, time.UTC)
	old := commute.Speed{Station: "a", At: now.AddDate(0, 0, -121), Speed: 80}
	fresh := commute.Speed{Station: "a", At: now, Speed: 90}
	if err := st.AddSpeeds(ctx, []commute.Speed{fresh, old, {Station: "b", At: now, Speed: 50}, fresh}); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Speeds(ctx, "a"); err != nil || len(got) != 2 || got[0].Speed != 80 || !got[1].At.Equal(now) {
		t.Fatalf("speeds %+v %v", got, err)
	}
	if err := st.Prune(ctx, now); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Speeds(ctx, "a"); err != nil || len(got) != 1 || got[0].Speed != 90 {
		t.Fatalf("pruned %+v %v", got, err)
	}
}

// The rebuild of notifications keeps the kinds there were and takes the new one.
func TestNotificationsTakeTheCommuteKind(t *testing.T) {
	_, db := openStore(t)
	for kind, ok := range map[string]bool{"idea_due": true, "commute": true, "other": false} {
		if _, err := db.Exec(`INSERT INTO notifications (id, user_id, kind, title) VALUES (?, 'u1', ?, 't')`, kind, kind); (err == nil) != ok {
			t.Errorf("%s: %v", kind, err)
		}
	}
}
