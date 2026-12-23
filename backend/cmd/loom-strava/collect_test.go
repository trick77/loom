package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCollect_storesNewActivitiesUnasked(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	ctx := context.Background()
	svc.collectAll(ctx)
	for _, id := range []int64{1001, 1002, 1003, 1004, 1007, 1008} {
		if !exists(storedFile(dir, id, kindDetail)) || !exists(storedFile(dir, id, kindStreams)) {
			t.Errorf("%d not stored in full", id)
		}
	}
	if !exists(storedFile(dir, 1005, kindDetail)) {
		t.Error("the run without streams has no detail")
	}
	if f.count("/activities/1006") != 0 {
		t.Error("an activity older than the window was read")
	}
	if n := svc.cache(userA).streams.len(); n > 1 { // 1005's empty set
		t.Errorf("%d parsed streams stay in memory", n)
	}

	// Nothing new: one look at the list, nothing read twice, a 404 for
	// streams included.
	reads := len(f.seen)
	svc.collectAll(ctx)
	if got := f.seen[reads:]; len(got) != 1 || got[0] != "1:/athlete/activities" {
		t.Errorf("a round without news read %v", got)
	}

	// A new upload waits until it is settled: cropped meanwhile, neither the
	// streams nor the copy a question read before may pass for the final one.
	st := synthRideWith(1, 1, 0, false)
	f.addActivity(1, 1010, "Fresh ride", "Ride", local(2026, 11, 3, 9), &st, nil)
	svc.collectAll(ctx)
	if f.count("/activities/1010") != 0 || f.count("/activities/1010/streams") != 0 {
		t.Fatal("read before it settled")
	}
	if _, err := svc.activity(ctx, userA, 1010, false); err != nil {
		t.Fatal(err)
	}
	f.setField(1010, "name", "Fresh ride, cropped")
	f.advance(collectEvery)
	svc.collectAll(ctx)
	d, err := svc.activity(ctx, userA, 1010, false)
	if err != nil || d.Name != "Fresh ride, cropped" || !exists(storedFile(dir, 1010, kindDetail)) || !exists(storedFile(dir, 1010, kindStreams)) {
		t.Errorf("the settled activity is not stored: %q %v", d.Name, err)
	}
}

// What the user changes after the upload reaches the store: a crop drops the
// streams from before it, whenever they were read, and a note written later
// in the day is read a day after.
func TestCollect_followsEdits(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	ctx := context.Background()
	later := func(d time.Duration) { // a new 15-minute window with it
		f.advance(d)
		f.mu.Lock()
		f.rateUsed15 = 0
		f.mu.Unlock()
	}
	h := newServer(config{token: testToken}, svc, "test")
	svc.collectAll(ctx) // the list is known: what comes now is new
	st := synthRideWith(1, 1, 0, false)
	f.addActivity(1, 1010, "Fresh ride", "Ride", local(2026, 11, 3, 9), &st, nil)
	svc.collectAll(ctx)
	// Asked before it settled: the streams are stored at once.
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1010}`); r.IsError || !exists(storedFile(dir, 1010, kindStreams)) {
		t.Fatal(r.Text)
	}
	later(collectEvery)
	svc.collectAll(ctx)
	if f.count("/activities/1010/streams") != 2 {
		t.Error("streams from before settling kept next to the settled detail")
	}

	// Written while its day lasts, so the file's time is the fake's.
	stamp := f.clock()
	if err := os.Chtimes(storedFile(dir, 1010, kindDetail), stamp, stamp); err != nil {
		t.Fatal(err)
	}
	details := f.count("/activities/1010")
	f.setField(1010, "private_note", "knee hurt")
	later(editDay)
	svc.collectAll(ctx)
	if d, err := svc.activity(ctx, userA, 1010, false); err != nil || d.PrivateNote != "knee hurt" {
		t.Errorf("the note did not arrive: %q %v", d.PrivateNote, err)
	}
	later(collectEvery)
	svc.collectAll(ctx)
	if n := f.count("/activities/1010"); n != details+1 {
		t.Errorf("%d reads for the second look, want 1", n-details)
	}

	// Cropped days later: the list shows it.
	streams := f.count("/activities/1010/streams")
	f.setField(1010, "distance", 8000.0)
	later(collectEvery)
	svc.collectAll(ctx)
	if d, _ := svc.activity(ctx, userA, 1010, false); d.Distance != 8000 || f.count("/activities/1010/streams") != streams+1 {
		t.Error("the crop did not reach the store")
	}
}

// The token endpoint refusing says nothing about the activity read next.
func TestCollect_tokenRefusalIsNotTheActivitys(t *testing.T) {
	_, svc, _ := analysisFixture(t)
	reads := 0
	refuse := func(context.Context) error {
		reads++
		return &apiError{status: 429, path: oauthPath}
	}
	for range 2 {
		if err := svc.collectRead(context.Background(), userA, 1001, kindDetail, refuse); err == nil {
			t.Error("the round goes on")
		}
	}
	if reads != 2 {
		t.Error("the activity is passed over")
	}
}

// More new activities than one page: merging the page alone would move the
// newest one past a stretch no later read covers.
func TestCollect_leavesNoGapInTheList(t *testing.T) {
	f, svc, _ := analysisFixture(t)
	ctx := context.Background()
	svc.collectAll(ctx)
	f.advance(90 * 24 * time.Hour)
	for i := range 45 { // two a day apart: 90 days
		f.addActivity(1, int64(2000+i), "Ride", "Ride", local(2026, 11, 4, 9).AddDate(0, 0, 2*i), nil, nil)
	}
	svc.collectAll(ctx)
	sl := svc.slot(userA)
	sl.dataMu.Lock()
	defer sl.dataMu.Unlock()
	x := svc.indexLocked(userA, sl)
	for i := range 45 {
		if _, ok := x.Activities[fmt.Sprint(2000+i)]; !ok {
			t.Fatalf("activity %d of the gap is not listed", i)
		}
	}
}

// One activity that cannot be read neither blocks the ones after it nor is
// given up for a day; a round ends at the first such failure.
func TestCollect_passesOverABrokenActivity(t *testing.T) {
	for name, status := range map[string]int{"Strava down": 503, "does not decode": 200} {
		t.Run(name, func(t *testing.T) {
			f, svc, dir := analysisFixture(t)
			ctx := context.Background()
			f.broken = map[string]int{"/activities/1007": status}
			svc.collectAll(ctx)
			if f.count("/activities/1001") != 0 {
				t.Error("read on after a failure")
			}
			f.advance(collectEvery)
			svc.collectAll(ctx)
			if !exists(storedFile(dir, 1001, kindDetail)) || f.count("/activities/1007") != 1 {
				t.Error("the broken activity holds up the others")
			}
			f.broken = nil
			f.advance(collectRetry)
			svc.collectAll(ctx)
			if !exists(storedFile(dir, 1007, kindDetail)) {
				t.Error("not read again once Strava answers")
			}
		})
	}
}

// Answers that cannot be stored end the round after one read.
func TestCollect_stopsWhenNothingCanBeStored(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	if err := os.MkdirAll(filepath.Join(dir, activitiesDir), 0o700); err != nil {
		t.Fatal(err)
	}
	// A file where the user's directory goes: every write fails.
	if err := os.WriteFile(filepath.Join(dir, activitiesDir, userA), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	svc.collectAll(context.Background())
	if f.count("/activities/1007") != 1 || f.count("/activities/1001") != 0 {
		t.Errorf("read on without storing: %v", f.seen)
	}
}

func TestCollect_leavesBudgetForQuestions(t *testing.T) {
	for name, spend := range map[string]func(*fakeStrava){
		"15 minutes": func(f *fakeStrava) { f.rateUsed15 = 22 },
		"day":        func(f *fakeStrava) { f.rateUsedDay = 497 },
	} {
		t.Run(name, func(t *testing.T) {
			f, svc, dir := analysisFixture(t)
			spend(f)
			svc.collectAll(context.Background())
			if n := len(f.seen); n == 0 || n > 4 {
				t.Errorf("%d reads past the background's share", n)
			}
			if exists(storedFile(dir, 1008, kindDetail)) {
				t.Error("collected on without budget")
			}
			// The next day it goes on where it stopped.
			f.mu.Lock()
			f.rateUsed15, f.rateUsedDay = 0, 0
			f.mu.Unlock()
			f.advance(24 * time.Hour)
			svc.collectAll(context.Background())
			if !exists(storedFile(dir, 1008, kindDetail)) {
				t.Error("not resumed")
			}
		})
	}
}

func TestCollect_onlyConnectedListedUsers(t *testing.T) {
	f, svc, _ := analysisFixture(t)
	svc.collectFor = []string{userB}
	svc.collectAll(context.Background())
	if len(f.seen) != 0 {
		t.Errorf("read %v for a user taken off the list", f.seen)
	}
	svc.collectFor = []string{userA}
	if _, err := svc.disconnect(context.Background(), userA); err != nil {
		t.Fatal(err)
	}
	svc.collectAll(context.Background())
	if len(f.seen) != 0 {
		t.Errorf("read %v for a disconnected user", f.seen)
	}
}
