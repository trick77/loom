package main

import (
	"strings"
	"testing"
)

// runFixture: Anna (cycling FTP 250) runs 2001 on Sun 2026-11-01 with
// running power; two earlier runs with heart-rate streams (the running
// threshold comes from them) and an earlier ride with power.
func runFixture(t *testing.T) (*fakeStrava, *service) {
	t.Helper()
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.zones[1].(map[string]any)["heart_rate"].(map[string]any)["custom_zones"] = false
	run := func(id int64, day int, v1, v2 float64) {
		st := synthRun(v1, v2)
		f.addActivity(1, id, "Run", "Run", local(2026, 10, day, 7), &st, map[string]any{"distance": 7500.0, "moving_time": 3000,
			"average_speed": 2.5, "max_speed": 3.04, "average_heartrate": 146.0, "max_heartrate": 160.0, "average_watts": 221.0,
			"weighted_average_watts": 224.0, "device_watts": true, "average_cadence": 81.0,
			"splits_metric": []map[string]any{{"split": 1, "distance": 1000.0, "average_speed": 2.5, "average_grade_adjusted_speed": 2.47}}})
	}
	run(2002, 20, 2.5, 2.5)
	run(2003, 27, 2.45, 2.5)
	ride := synthRide(false)
	f.addActivity(1, 2004, "Ride", "Ride", local(2026, 10, 25, 9), &ride, nil)
	st := synthRun(2.55, 2.5)
	f.addActivity(1, 2001, "Morning run", "Run", local(2026, 11, 1, 7), &st, map[string]any{"distance": 7500.0, "moving_time": 3000,
		"average_speed": 2.51, "max_speed": 3.04, "average_heartrate": 146.0, "max_heartrate": 160.0, "average_watts": 221.0,
		"weighted_average_watts": 224.0, "device_watts": true, "average_cadence": 81.0,
		"splits_metric": []map[string]any{{"split": 1, "distance": 1000.0, "average_speed": 2.5, "average_grade_adjusted_speed": 2.47}}})
	svc, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	return f, svc
}

// Strava's run cadence is per leg: get_activity gives the steps, as the
// analysis does.
func TestGetActivity_runCadence(t *testing.T) {
	_, svc := runFixture(t)
	r := callTool(t, newServer(config{token: testToken}, svc, "test"), userA, "get_activity", `{"id":2001}`)
	if !strings.Contains(r.Text, "cadence 162 steps/min") {
		t.Errorf("run cadence:\n%s", r.Text)
	}
}

func TestAnalysis_run(t *testing.T) {
	f, svc := runFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	r := callTool(t, h, userA, "activity_analysis", `{"id":2001}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	for _, want := range []string{
		"pace | avg 6:38 /km | grade-adjusted", "power | avg 220 W",
		// Strava's FTP is cycling's: no IF, TSS or power zones for a run.
		"(no IF, TSS or power zones for this sport: Strava keeps only a cycling FTP)",
		"threshold heart rate calculated now from the user's streams for running",
		"fitness and fatigue on 2026-11-01", "this activity: load ",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
	for _, not := range []string{" · IF ", "time in power zones"} {
		if strings.Contains(r.Text, not) {
			t.Errorf("a run against the cycling FTP: %q\n%s", not, r.Text)
		}
	}
	// Everything kept: a repeat asks Strava nothing and the threshold stays.
	before := len(f.seen)
	r2 := callTool(t, h, userA, "activity_analysis", `{"id":2001}`)
	if r2.IsError || strings.Contains(r2.Text, "calculated now") || !strings.Contains(r2.Text, "this activity: load 92") {
		t.Errorf("repeat:\n%s", r2.Text)
	}
	if n := len(f.seen) - before; n != 0 {
		t.Errorf("a repeat made %d Strava calls: %v", n, f.seen[before:])
	}
}
