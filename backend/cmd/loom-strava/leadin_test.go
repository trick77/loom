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

// A run yesterday and a swim the day before: both are columns, the run with
// every figure, the swim with the shared ones.
func TestAnalysis_leadInRunAndSwim(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addActivity(1, 1, "Today", "Run", local(2026, 11, 3, 8), nil, map[string]any{"average_speed": 3.0,
		"device_watts": false, "weighted_average_watts": 0.0, "average_watts": 0.0, "suffer_score": 50.0})
	f.addActivity(1, 2, "Yesterday", "Run", local(2026, 11, 2, 8), nil, map[string]any{"average_speed": 3.3,
		"device_watts": false, "weighted_average_watts": 0.0, "average_watts": 0.0})
	f.addActivity(1, 3, "Pool", "Swim", local(2026, 11, 1, 18), nil, map[string]any{"average_speed": 0.9, "distance": 2000.0,
		"moving_time": 3000, "suffer_score": 35.0, "device_watts": false, "weighted_average_watts": 0.0, "average_heartrate": 126.0})
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	for _, want := range []string{
		"metric | this | [2] Run | [3] Swim\n",
		"  Avg pace | 5:33 /km | 5:03 /km (this +10 %, worse) | other sport\n",
		"  Moving time | 25:00 | 25:00 (this ±0 %) | 50:00 (this -50 %)\n",
		"  Avg HR | 140 bpm | 140 bpm (this ±0 %) | 126 bpm\n",
		"  Relative effort | 50 | n/a | 35 (this +43 %)\n",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
}

// Indoor is another sport here unless mixed (as in the baseline): a Zwift
// ride gets the shared figures, with mix_indoor every one.
func TestAnalysis_leadInIndoor(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addActivity(1, 1, "Today", "Ride", local(2026, 11, 3, 9), nil, nil)
	f.addActivity(1, 2, "Zwift", "VirtualRide", local(2026, 11, 2, 18), nil, map[string]any{"trainer": true})
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	if !strings.Contains(r.Text, "metric | this | [2] VirtualRide\n") || !strings.Contains(r.Text, "  Moving time | 25:00 | 25:00 (this ±0 %)\n") {
		t.Errorf("the Zwift ride is not compared:\n%s", r.Text)
	}
	if strings.Contains(r.Text, "Distance | 10.0 km | 10.0 km (this") {
		t.Errorf("an outdoor distance set against an indoor one:\n%s", r.Text)
	}
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1,"mix_indoor":true}`); !strings.Contains(r.Text, "  Distance | 10.0 km | 10.0 km (this ±0 %)\n") {
		t.Errorf("mix_indoor compares every figure:\n%s", r.Text)
	}
}

// Back to back on consecutive days, unusual for this user: the gap and how
// often it happens in the window.
func TestAnalysis_leadInBackToBack(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	run := map[string]any{"average_speed": 3.0, "device_watts": false, "weighted_average_watts": 0.0, "average_watts": 0.0}
	f.addActivity(1, 1, "Today", "Run", local(2026, 11, 3, 8), nil, run)
	f.addActivity(1, 2, "Yesterday", "Run", local(2026, 11, 2, 8), nil, map[string]any{"average_speed": 3.3,
		"device_watts": false, "weighted_average_watts": 0.0, "average_watts": 0.0, "average_heartrate": 150.0})
	f.addActivity(1, 3, "Before", "Run", local(2026, 10, 29, 8), nil, run)
	f.addActivity(1, 4, "Earlier", "Run", local(2026, 10, 25, 8), nil, run)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	for _, want := range []string{
		"[2] Mon 2026-11-02 08:00 · Yesterday · Run",
		"ended 23 h before this start",
		"[3] Thu 2026-10-29 08:00 · Before · Run",
		// The habit before today: yesterday after a 4-day gap, never back to back.
		"rest in the window before it (any sport): median 4 d between active days; 0 of 2 the day after another",
		// Today against yesterday and the one before, figure by figure.
		// Only runs: no other-sport wording.
		"this vs the ones above within 7 days (each cell: theirs, then this one's change against it):\n  metric | this | [2] Run | [3] Run\n",
		// Pace changes as pace: slower is more, and worse.
		"Avg pace | 5:33 /km | 5:03 /km (this +10 %, worse) | 5:33 /km (this ±0 %)",
		"Avg HR | 140 bpm | 150 bpm (this -7 %) | 140 bpm (this ±0 %)",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
}

// One earlier activity: the header counts it. A long event started first but
// ended last sets the rest. Two sessions on one day are no back to back.
func TestAnalysis_leadInOneAndLongEvent(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addActivity(1, 1, "Today", "Ride", local(2026, 11, 3, 18), nil, nil)
	f.addActivity(1, 2, "Only", "Ride", local(2026, 11, 2, 9), nil, nil)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	if !strings.Contains(r.Text, "before this one (the last 1, any sport):\n  [2] Mon 2026-11-02 09:00 · Only") {
		t.Errorf("one earlier activity:\n%s", r.Text)
	}

	f = newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addActivity(1, 1, "Today", "Run", local(2026, 11, 5, 9), nil, nil)
	// Starts 11-01 06:00, 90 h long: ends 11-05 00:00, after the commute pair.
	f.addActivity(1, 2, "Ultra", "Run", local(2026, 11, 1, 6), nil, map[string]any{"elapsed_time": 90 * 3600, "moving_time": 80 * 3600})
	f.addActivity(1, 3, "Commute out", "Ride", local(2026, 11, 3, 7), nil, nil)
	f.addActivity(1, 4, "Commute home", "Ride", local(2026, 11, 3, 17), nil, nil)
	f.addActivity(1, 5, "Before", "Ride", local(2026, 10, 25, 9), nil, nil)
	_, h, _ = newTestService(t, f)
	connect(t, h, userA, "code-a")
	r = callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	for _, want := range []string{
		"[2] Sun 2026-11-01 06:00 · Ultra · Run",
		"ended 9 h before this start",
		"Commute home",
		// Active days 10-25, 11-01, 11-03: gaps 7 and 2.
		"median 4 d between active days; 0 of 2 the day after another",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
}

// Nothing before in the whole window: rested, not silence.
func TestAnalysis_leadInEmptyWindow(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addActivity(1, 1, "Comeback", "Ride", local(2026, 11, 20, 9), nil, nil)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1,"weeks":2}`)
	if !strings.Contains(r.Text, "nothing in the window before: rested since 2026-11-02 at least") {
		t.Errorf("lacks the rest note:\n%s", r.Text)
	}
}

// Both last activities more than a week back: no lead-in block.
func TestAnalysis_leadInStale(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addActivity(1, 1, "Comeback", "Ride", local(2026, 11, 20, 9), nil, nil)
	f.addActivity(1, 2, "Last", "Ride", local(2026, 11, 10, 9), nil, nil)
	f.addActivity(1, 3, "Before", "Run", local(2026, 11, 8, 9), nil, nil)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	if strings.Contains(r.Text, "before this one (the last 2") {
		t.Errorf("a lead-in for activities over a week old:\n%s", r.Text)
	}
	if !strings.Contains(r.Text, "nothing in the 7 days before: rested (last activity 9 d before)") {
		t.Errorf("lacks the rest note:\n%s", r.Text)
	}
}
