package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// effFixture: Anna's easy runs over a year get faster at the same heart
// rate; a few hard ones stay out of the trend.
func effFixture(t *testing.T) (*fakeStrava, *service) {
	t.Helper()
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250) // Strava's custom zones: Z2 123–153
	for i := range 12 {
		day := local(2026, 10, 28, 7).AddDate(0, -i, 0)
		f.addActivity(1, int64(6000+i), fmt.Sprintf("Easy %d", i), "Run", day, nil, map[string]any{"distance": 10000.0,
			"moving_time": 3300 + i*30, "total_elevation_gain": 50.0, "average_heartrate": 140.0})
		f.addActivity(1, int64(6100+i), fmt.Sprintf("Tempo %d", i), "Run", day.AddDate(0, 0, 2), nil, map[string]any{"distance": 10000.0,
			"moving_time": 2700, "total_elevation_gain": 50.0, "average_heartrate": 168.0})
	}
	f.addActivity(1, 6200, "Treadmill", "VirtualRun", local(2026, 10, 20, 7), nil, map[string]any{"average_heartrate": 140.0})
	svc, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	return f, svc
}

func TestEfficiencyTrend(t *testing.T) {
	f, svc := effFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	r := callTool(t, h, userA, "efficiency_trend", `{"sport":"running"}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	for _, want := range []string{
		"aerobic efficiency of the user's outdoor runs", "24 with heart rate, 12 easy (average heart rate below 153 bpm, where Z3 starts",
		"their custom Strava zones", "monthly median, easy only:", "1 indoor in the window left out",
		`loomcharts.efficiency_trend("in/strava_efficiency.csv", "out/efficiency_trend_running_12m.png", sport="running", lang=L)`,
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
	// The easy runs got faster at the same heart rate: a rise, n 3 and 3.
	if !regexp.MustCompile(`last 3 months: [0-9.]+ against [0-9.]+ in the 3 months before: \+[0-9.]+ % \(n 3 and 3\)`).MatchString(r.Text) {
		t.Errorf("trend:\n%s", r.Text)
	}
	// Summaries only: not one stream or detail read.
	for _, c := range f.seen {
		if strings.Contains(c, "/activities/") {
			t.Errorf("read %s", c)
		}
	}
	if r := callTool(t, h, userA, "efficiency_trend", `{"sport":"swim"}`); !r.IsError {
		t.Error("sport swim accepted")
	}
}
