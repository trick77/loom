package main

import (
	"strings"
	"testing"
)

// A run the day after a swim: the swim is the run's context although no
// earlier run is in the window; the second-last activity, two weeks back,
// still shows (one of the two is within 7 days).
func TestAnalysis_leadInAcrossSports(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	noPower := map[string]any{"average_speed": 3.0, "device_watts": false, "weighted_average_watts": 0.0, "average_watts": 0.0}
	f.addActivity(1, 1, "Morning run", "Run", local(2026, 11, 3, 8), nil, noPower)
	f.addActivity(1, 2, "Pool", "Swim", local(2026, 11, 2, 18), nil, map[string]any{"average_speed": 0.9, "distance": 2000.0,
		"moving_time": 2400, "elapsed_time": 3000, "suffer_score": 35.0, "device_watts": false, "weighted_average_watts": 0.0})
	f.addActivity(1, 3, "Long ride", "Ride", local(2026, 10, 20, 9), nil, nil)
	f.addActivity(1, 4, "Older ride", "Ride", local(2026, 10, 18, 9), nil, nil)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	for _, want := range []string{
		"no earlier runs in the window",
		"before this one (the last 2, any sport):",
		"[2] Mon 2026-11-02 18:00 · Pool · Swim · 2.0 km · moving 40:00 · relative effort 35 · ended 13 h before this start",
		"[3] Tue 2026-10-20 09:00 · Long ride · Ride · 10.0 km · moving 25:00 · TSS",
		"ended 13 d before this start",
		"rest in the window before it (any sport): median",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
	if strings.Contains(r.Text, "Older ride") {
		t.Error("more than the last 2")
	}
	// The swim yesterday is compared too, by the figures both sports have;
	// the ride 13 days back is no column (a week back weighs little).
	for _, want := range []string{
		"this vs the ones above within 7 days (each cell: theirs, then this one's change against it; " +
			"another sport: time, load and relative effort, its heart rate without a change):\n  metric | this | [2] Swim\n",
		"  Moving time | 25:00 | 40:00 (this -38 %)\n",
		// A swim's heart rate runs lower for the same effort: no change.
		"  Avg HR | 140 bpm | 140 bpm\n",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
	// A pace is no figure to set against a swim's.
	if strings.Contains(r.Text, "Avg pace | 5:33 /km | other sport") {
		t.Errorf("a row with nothing to compare:\n%s", r.Text)
	}
	if len(r.Sources) != 3 || r.Sources[1]["url"] != "https://www.strava.com/activities/2" {
		t.Errorf("sources = %v", r.Sources)
	}
}
