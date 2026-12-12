package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

func loadZones(t *testing.T, svc *service) map[string]storedHRZones {
	t.Helper()
	m, err := svc.store.loadMetrics(userA)
	if err != nil {
		t.Fatal(err)
	}
	return m.HRZones
}

func hrPt(id int64, max10, best20, w20 float64) hrPoint {
	v := map[string]float64{}
	if max10 > 0 {
		v["hr_max10"] = max10
	}
	if best20 > 0 {
		v["hr_20m"] = best20
	}
	if w20 > 0 {
		v["hr_20m_w"] = w20
	}
	return hrPoint{ref: hrRef{ID: id}, vals: v}
}

func TestEstimateHR(t *testing.T) {
	// 195 is a lone strap spike: nothing within 5 bpm. 183 is confirmed by 181.
	e := estimateHR([]hrPoint{hrPt(1, 195, 150, 0), hrPt(2, 183, 172, 260), hrPt(3, 181, 165, 0), hrPt(4, 170, 0, 0)})
	if e.MaxHR != 183 || e.MaxAt.ID != 2 || e.ConfirmAt.ID != 3 {
		t.Errorf("max = %v at %d confirmed by %d", e.MaxHR, e.MaxAt.ID, e.ConfirmAt.ID)
	}
	if e.Best20 != 172 || e.Best20At.ID != 2 || e.Best20W != 260 {
		t.Errorf("best 20 min = %v at %d, %v W", e.Best20, e.Best20At.ID, e.Best20W)
	}
	near(t, "LTHR", e.LTHR, 0.95*172, 1e-9)

	// Every top value alone, one activity, none: no max; no 20 min: no LTHR.
	for _, pts := range [][]hrPoint{{hrPt(1, 190, 0, 0), hrPt(2, 180, 0, 0)}, {hrPt(1, 180, 0, 0)}, nil} {
		e := estimateHR(pts)
		if !math.IsNaN(e.MaxHR) || !math.IsNaN(e.LTHR) || !math.IsNaN(e.Best20W) {
			t.Errorf("estimate of %d points = %+v", len(pts), e)
		}
	}
}

// hrFixture: Anna (FTP 250, Strava's default zones) with four cycling
// activities (a gravel ride among them), two runs, an e-bike ride and a ride
// older than a year; Ben (athlete 2) with one ride of his own.
func hrFixture(t *testing.T) (*fakeStrava, *service) {
	t.Helper()
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	f.addAthlete(2, "Ben", "code-b", 300)
	f.zones[1].(map[string]any)["heart_rate"].(map[string]any)["custom_zones"] = false
	add := func(athlete, id int64, name, sport string, day int, hrOff float64) {
		st := synthRideWith(1, 1, hrOff, false)
		f.addActivity(athlete, id, name, sport, local(2026, 10, day, 9), &st, map[string]any{"max_heartrate": 170 + hrOff})
	}
	add(1, 3001, "Spike ride", "Ride", 1, 10)  // 180: alone at the top
	add(1, 3002, "Gravel", "GravelRide", 2, 4) // 174: the max, confirmed by 172
	add(1, 3003, "Steady", "Ride", 3, 2)       // 172
	add(1, 3004, "Zwift", "VirtualRide", 4, 0) // 170
	add(1, 3005, "Trail", "TrailRun", 5, 8)    // 178
	add(1, 3006, "Run", "Run", 6, 9)           // 179
	add(1, 3007, "E-bike", "EBikeRide", 7, 30)
	old := synthRideWith(1, 1, 40, false)
	f.addActivity(1, 3008, "Last year", "Ride", local(2025, 10, 1, 9), &old, nil)
	add(2, 4001, "Ben's ride", "Ride", 8, 20)
	svc, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	connect(t, h, userB, "code-b")
	return f, svc
}

func TestHRZones(t *testing.T) {
	f, svc := hrFixture(t)
	h := newServer(config{token: testToken}, svc, "test")

	r := callTool(t, h, userA, "hr_zones", `{}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	s := buildSeries(synthRideWith(1, 1, 10, false))
	lthr := 0.95 * computeMetrics(s, 0, s.n, nil, nil).HR20m
	for _, want := range []string{
		"cycling (Ride, GravelRide, MountainBikeRide, VirtualRide): 4 with heart rate, 4 read",
		"max heart rate: 174 bpm, best 10 s in [1] 2026-10-02 · Gravel; [2] 2026-10-03 · Steady within 5 bpm (172 bpm)",
		fmt.Sprintf("threshold heart rate (LTHR): %.0f bpm", lthr),
		"running (Run, TrailRun, VirtualRun): 2 with heart rate, 2 read",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("hr_zones lacks %q:\n%s", want, r.Text)
		}
	}
	// The zones are stored with the date they were calculated, and the
	// analysis buckets with them instead of Strava's defaults.
	cyc := loadZones(t, svc)["cycling"]
	if !cyc.CalculatedAt.Equal(f.clock()) || cyc.MaxHR != 174 || math.Abs(cyc.LTHR-lthr) > 0.05 {
		t.Errorf("stored cycling zones: %+v", cyc)
	}
	wantNote := fmt.Sprintf("the user's own zones from their streams (cycling, LTHR %s, calculated 2026-11-03), not Strava's age-based defaults", bpm(cyc.LTHR))
	if ra := callTool(t, h, userA, "activity_analysis", `{"id":3002}`); !strings.Contains(ra.Text, wantNote) {
		t.Errorf("analysis zone note:\n%s", ra.Text)
	}

	// Per user: Ben sees his own ride only, never Anna's values or file.
	rb := callTool(t, h, userB, "hr_zones", `{}`)
	if rb.IsError || !strings.Contains(rb.Text, "1 with heart rate, 1 read") || strings.Contains(rb.Text, "· Gravel") {
		t.Errorf("Ben:\n%s", rb.Text)
	}
	mb, _ := svc.store.loadMetrics(userB)
	if _, ok := mb.Activities["4001"]; !ok || len(mb.Activities) != 1 {
		t.Errorf("Ben's file: %v", mb.Activities)
	}
}
