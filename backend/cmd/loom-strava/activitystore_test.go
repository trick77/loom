package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// restart is a fresh process over the same /data.
func restart(t *testing.T, f *fakeStrava, svc *service, dir string) (*service, http.Handler) {
	t.Helper()
	svc2, err := newService(config{clientID: testClientID, clientSecret: testSecret, base: svc.base}, f.srv.Client(), fileStore{dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	svc2.now = f.clock
	return svc2, newServer(config{token: testToken}, svc2, "test")
}

func storedFile(dir string, id int64, kind string) string {
	return filepath.Join(dir, activitiesDir, userA, fmt.Sprintf("%d.%s.json.gz", id, kind))
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// setField changes one of athlete 1's activities on Strava.
func (f *fakeStrava) setField(id int64, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.activities[1] {
		if a["id"] == id {
			a[key] = v
		}
	}
}

// setStreams replaces one activity's streams on Strava.
func (f *fakeStrava) setStreams(id int64, s streamSet) {
	b, _ := json.Marshal(streamJSON(s))
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.streams[id] = m
}

// deleteActivity deletes one of athlete 1's activities on Strava.
func (f *fakeStrava) deleteActivity(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var keep []map[string]any
	for _, a := range f.activities[1] {
		if a["id"] != id {
			keep = append(keep, a)
		}
	}
	f.activities[1] = keep
}

// After a restart an analysis asked before costs no Strava read of the
// activity, its streams or the list; the store is per user and private.
func TestStore_restartReadsTheStore(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`); r.IsError {
		t.Fatal(r.Text)
	}
	for _, p := range []string{storedFile(dir, 1001, kindDetail), storedFile(dir, 1001, kindStreams), storedFile(dir, 1003, kindStreams),
		filepath.Join(dir, activitiesDir, userA, indexFile)} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("not stored: %s", p)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v", p, fi.Mode().Perm())
		}
	}
	paths := []string{"/activities/1001", "/activities/1001/streams", "/activities/1003/streams", "/athlete/activities"}
	before := map[string]int{}
	for _, p := range paths {
		before[p] = f.count(p)
	}
	_, h2 := restart(t, f, svc, dir)
	r := callTool(t, h2, userA, "activity_analysis", `{"id":1001}`)
	if r.IsError || strings.Contains(r.Text, "partial") || !strings.Contains(r.Text, "compared with 3 rides") {
		t.Fatalf("after restart: %s", r.Text)
	}
	for _, p := range paths {
		if f.count(p) != before[p] {
			t.Errorf("%s read again after a restart: %d -> %d", p, before[p], f.count(p))
		}
	}
	// The 5-minute head: past it, one head read (its page and the empty one
	// that ends it) and still no activity read.
	f.advance(6 * time.Minute)
	if r := callTool(t, h2, userA, "list_activities", `{}`); r.IsError || !strings.Contains(r.Text, "Albis loop") {
		t.Fatalf("list: %s", r.Text)
	}
	if f.count("/athlete/activities") != before["/athlete/activities"]+2 {
		t.Errorf("list calls %d, want one head read of two pages", f.count("/athlete/activities")-before["/athlete/activities"])
	}
}

// refresh reads the activity again, replaces the stored copy and the list
// row, drops what came from the old streams; not twice in 10 minutes.
func TestStore_refresh(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`); r.IsError {
		t.Fatal(r.Text)
	}
	f.setField(1001, "name", "Albis loop (cropped)")
	f.setStreams(1001, synthRideWith(0.8, 1.03, 0, false))
	m0, _ := svc.store.loadMetrics(userA)
	oldNP := m0.Activities["1001"].Vals["np"]
	details := f.count("/activities/1001")
	if r := callTool(t, h, userA, "get_activity", `{"id":1001}`); strings.Contains(r.Text, "cropped") || f.count("/activities/1001") != details {
		t.Fatalf("a plain read went to Strava: %s", r.Text)
	}
	streams := f.count("/activities/1001/streams")
	r := callTool(t, h, userA, "get_activity", `{"id":1001,"refresh":true}`)
	if !strings.Contains(r.Text, "Albis loop (cropped)") || f.count("/activities/1001") != details+1 {
		t.Fatalf("refresh: %s", r.Text)
	}
	// A recent activity: its streams are read again right away, and the
	// metrics stored from them are the new ones.
	if f.count("/activities/1001/streams") != streams+1 || r.file("strava_1001_streams.csv") == "" {
		t.Error("the old streams survived a refresh")
	}
	if m, _ := svc.store.loadMetrics(userA); oldNP == 0 || m.Activities["1001"].Vals["np"] == oldNP {
		t.Errorf("the old metrics survived a refresh: np %v → %v", oldNP, m.Activities["1001"].Vals["np"])
	}
	if strings.Contains(r.Text, "not read from Strava again") {
		t.Error("a refresh that went through says it did not")
	}
	// Debounced: the store answers, and says so.
	for _, tool := range []string{"get_activity", "activity_analysis"} {
		if r := callTool(t, h, userA, tool, `{"id":1001,"refresh":true}`); !strings.Contains(r.Text, "not read from Strava again") {
			t.Errorf("%s passes the stored copy off as refreshed:\n%s", tool, r.Text)
		}
	}
	if f.count("/activities/1001") != details+1 {
		t.Error("a second refresh within 10 minutes went to Strava")
	}
	// Gone on Strava: a refresh drops what was kept.
	f.deleteActivity(1001)
	f.advance(11 * time.Minute)
	if r := callTool(t, h, userA, "get_activity", `{"id":1001,"refresh":true}`); !r.IsError {
		t.Fatalf("deleted activity: %s", r.Text)
	}
	if exists(storedFile(dir, 1001, kindDetail)) || exists(storedFile(dir, 1001, kindStreams)) {
		t.Error("a deleted activity's files stayed")
	}
	if r := callTool(t, h, userA, "list_activities", `{}`); strings.Contains(r.Text, "id 1001") {
		t.Errorf("a deleted activity is still listed:\n%s", r.Text)
	}
}

// The head brings uploads and drops deletions within its window; older
// rows stay untouched.
func TestStore_headSync(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1002}`); r.IsError {
		t.Fatal(r.Text)
	}
	f.addActivity(1, 1009, "Fresh upload", "Ride", local(2026, 11, 3, 8), nil, nil)
	f.deleteActivity(1002)
	f.deleteActivity(1006) // 2026-09-01: before the head's 30 days
	r := callTool(t, h, userA, "list_activities", `{}`)
	if strings.Contains(r.Text, "Fresh upload") {
		t.Errorf("the head was read within 5 minutes:\n%s", r.Text)
	}
	f.advance(6 * time.Minute)
	r = callTool(t, h, userA, "list_activities", `{}`)
	if !strings.Contains(r.Text, "Fresh upload") || strings.Contains(r.Text, "id 1002") || !strings.Contains(r.Text, "id 1006") {
		t.Errorf("after the head:\n%s", r.Text)
	}
	if exists(storedFile(dir, 1002, kindDetail)) || exists(storedFile(dir, 1002, kindStreams)) {
		t.Error("a deleted activity's files stayed")
	}
	// Nor served from memory or kept in the metrics.
	if r := callTool(t, h, userA, "get_activity", `{"id":1002}`); !r.IsError {
		t.Errorf("a deleted activity served from memory: %.200s", r.Text)
	}
	if m, _ := svc.store.loadMetrics(userA); m.Activities["1002"].V != 0 {
		t.Error("a deleted activity's metrics stayed")
	}
}

func TestStore_shortHeadPageDropsNothingUnseen(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.mu.Lock()
	start := f.now.Add(-25 * 24 * time.Hour)
	f.mu.Unlock()
	for i := range 250 { // all in the head's 30 days
		f.addActivity(1, int64(30000+i), fmt.Sprintf("Ride %d", i), "Ride", start.Add(time.Duration(i)*2*time.Hour), nil, nil)
	}
	svc, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	callTool(t, h, userA, "list_activities", `{"limit":500}`)
	if n := svc.indexed(userA); n != 250 {
		t.Fatalf("indexed %d, want 250", n)
	}

	f.mu.Lock()
	f.hidden = map[int64]bool{30100: true} // the head's first page comes back short
	f.mu.Unlock()
	f.advance(10 * time.Minute)
	callTool(t, h, userA, "list_activities", `{"limit":5}`)
	if n := svc.indexed(userA); n != 249 {
		t.Fatalf("indexed %d after a short head page, want 249: the head dropped activities it never read", n)
	}
}

// Disconnect deletes the store; another athlete starts with an empty one.
func TestStore_goneWithTheConnection(t *testing.T) {
	_, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`); r.IsError {
		t.Fatal(r.Text)
	}
	if code, _ := request(t, h, http.MethodDelete, "/connection", userA, ""); code != 200 {
		t.Fatal(code)
	}
	if exists(filepath.Join(dir, activitiesDir, userA)) {
		t.Error("the activity store survived a disconnect")
	}
}

func TestStore_reconnectToAnotherAthlete(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	if r := callTool(t, h, userA, "get_activity", `{"id":1001}`); r.IsError {
		t.Fatal(r.Text)
	}
	if !exists(storedFile(dir, 1001, kindDetail)) {
		t.Fatal("not stored")
	}
	f.addAthlete(2, "Ben", "code-b", 300)
	connect(t, h, userA, "code-b")
	if exists(filepath.Join(dir, activitiesDir, userA)) {
		t.Error("athlete 1's store survived a reconnect to athlete 2")
	}
}

// Calls of one user at once neither lose index rows nor race.
func TestStore_concurrentCalls(t *testing.T) {
	_, svc, _ := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	var wg sync.WaitGroup
	for _, args := range []string{`{"id":1001}`, `{"id":1002}`, `{"id":1003}`} {
		wg.Add(2)
		go func() {
			defer wg.Done()
			callTool(t, h, userA, "activity_analysis", args)
		}()
		go func() {
			defer wg.Done()
			callTool(t, h, userA, "list_activities", `{}`)
		}()
	}
	wg.Wait()
	idx := svc.store.loadIndex(userA)
	if idx == nil || len(idx.Activities) != 8 || !idx.Complete {
		t.Fatalf("index after concurrent calls: %+v", idx)
	}
}
