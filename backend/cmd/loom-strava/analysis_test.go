package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func local(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }

// analysisFixture: Anna (FTP 250) rides 1001 on Sun 2026-11-01. In the six
// weeks before: two rides on the same loop (1002, 1008), one elsewhere
// (1003), a Zwift ride (1004), a run (1005); outside the window 1006 (too
// old) and 1007 (after).
func analysisFixture(t *testing.T) (*fakeStrava, *service, string) {
	t.Helper()
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	this, same1, other, virt, same2 := synthRideWith(1.05, 1.03, 0, false), synthRideWith(1, 0.97, 0, false),
		synthRideWith(0.9, 1, 0, false), synthRideWith(1.1, 1, 0, false), synthRideWith(0.95, 0.95, 0, false)
	f.addActivity(1, 1001, "Albis loop", "Ride", local(2026, 11, 1, 9), &this, map[string]any{"average_speed": 7.0, "total_elevation_gain": 130.0})
	f.addActivity(1, 1002, "Albis loop", "Ride", local(2026, 10, 28, 9), &same1, map[string]any{"average_speed": 6.5})
	f.addActivity(1, 1003, "Greifensee", "Ride", local(2026, 10, 20, 9), &other, map[string]any{"average_speed": 6.0, "end_latlng": []float64{47.5, 8.5}})
	f.addActivity(1, 1004, "Zwift Watopia", "VirtualRide", local(2026, 10, 22, 18), &virt, map[string]any{"average_speed": 9.0, "trainer": true})
	f.addActivity(1, 1005, "Lunch run", "Run", local(2026, 10, 23, 12), nil, map[string]any{"average_speed": 3.2, "device_watts": false, "weighted_average_watts": 0.0})
	f.addActivity(1, 1006, "Old ride", "Ride", local(2026, 9, 1, 9), &other, nil)
	f.addActivity(1, 1007, "Later ride", "Ride", local(2026, 11, 2, 9), &other, nil)
	f.addActivity(1, 1008, "Albis loop", "Ride", local(2026, 10, 10, 9), &same2, map[string]any{"average_speed": 6.8})
	svc, h, dir := newTestService(t, f)
	connect(t, h, userA, "code-a")
	return f, svc, dir
}

// The window starts on a local Monday; an activity there in another UTC
// offset than the analysed one (summer time, travel) still belongs to it.
// The list read padded the start by the analysed activity's offset alone,
// so Strava never sent it.
func TestAnalysis_comparisonWindowAcrossOffsets(t *testing.T) {
	f, svc, _ := analysisFixture(t)
	early := synthRideWith(1, 1, 0, false)
	// Mon 2026-09-14 00:30 local in summer time (UTC+2): Sun 22:30 UTC, while
	// the analysed ride on 2026-11-01 is in winter time (UTC+1).
	f.addActivity(1, 1009, "Midnight ride", "Ride", local(2026, 9, 14, 0).Add(30*time.Minute), &early,
		map[string]any{"start_date": "2026-09-13T22:30:00Z"})
	h := newServer(config{token: testToken}, svc, "test")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`)
	if r.IsError || !strings.Contains(r.Text, "compared with 4 rides (Ride), 2026-09-14") {
		t.Fatalf("the window's first-Monday ride in summer time is missing:\n%s", r.Text)
	}
}

func TestAnalysis_comparison(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`)
	if r.IsError {
		t.Fatalf("analysis: %s", r.Text)
	}
	text := r.Text
	for _, want := range []string{
		"[1] Activity 1001 · Albis loop · Ride · Sun 2026-11-01 09:00",
		"power: avg", "NP", "TSS", "(FTP 250 W, 74 kg)",
		"(computed from the streams: Strava's own activity zones needs a Strava subscription)", // 402
		// Baseline: the three outdoor rides of the window; Zwift, the run,
		// the old, the later ride and the ride itself are out.
		"compared with 3 rides (Ride), 2026-09-14 – 2026-10-31",
		"Avg speed | 25.2 km/h | 23.4 km/h | +8 % | 1st best of 4 · best in window",
		"same route (start and end within 200 m",
		"before this one (the last 2, any sport):\n  [2] Wed 2026-10-28 09:00 · Albis loop · Ride",
		"attached for run_python: strava_1001_streams.csv",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("analysis lacks %q:\n%s", want, text)
		}
	}
	for _, not := range []string{"Zwift", "Old ride", "Later ride", "Greifensee"} {
		if strings.Contains(text, not) {
			t.Errorf("analysis mentions %q", not)
		}
	}
	if len(r.Sources) != 4 || r.Sources[0]["url"] != "https://www.strava.com/activities/1001" || r.Sources[1]["url"] != "https://www.strava.com/activities/1002" {
		t.Errorf("sources = %v", r.Sources)
	}

	// The file contract, header by header.
	heads := map[string]string{
		"strava_1001_streams.csv":     hdrStreams,
		"strava_1001_climbs.csv":      hdrClimbs,
		"strava_1001_power_curve.csv": hdrPowerCurve,
		"strava_1001_baseline.csv":    hdrBaseline,
		"strava_1001_same_route.csv":  "distance_km,gap_s_2026-10-28,gap_s_2026-10-10",
		"strava_weeks.csv":            hdrWeeks,
		"strava_1001_load.csv":        hdrLoad,
		"strava_1001_wbal.csv":        hdrWBal,
	}
	if len(r.Files) != len(heads) || r.Files[0].URI != "file:///strava_1001_streams.csv" {
		t.Errorf("files = %d, the streams first: %v", len(r.Files), r.Files[0].URI)
	}
	for name, head := range heads {
		body := r.file(name)
		if first, _, _ := strings.Cut(body, "\n"); first != head {
			t.Errorf("%s header = %q, want %q", name, first, head)
		}
	}
	if hdrStreams != "elapsed_s,distance_km,lat,lng,altitude_m,speed_kmh,hr,cadence,watts,grade_pct,temp_c,moving,power_zone,hr_zone" ||
		hdrClimbs != "n,from_km,to_km,len_km,gain_m,grade_pct,secs,vam,avg_w,wkg,avg_hr" ||
		hdrPowerCurve != "duration_s,this_w,window_best_w,window_median_w" ||
		hdrBaseline != "activity_id,date,name,sport_type,is_this,same_route,distance_km,moving_s,avg_kmh,gain_m,np_w,tss,ef,decoupling_pct,best_20m_w,avg_hr,elapsed_time_s,not_recorded_s,avg_w,temp_c" ||
		hdrLoad != "date,load,ctl,atl,form,acwr,ramp,monotony,strain,ctl_before,atl_before" ||
		hdrWeeks != "week_start,iso_week,sport_type,count,distance_km,moving_s,gain_m,tss" ||
		hdrActivities != "activity_id,date,name,sport_type,trainer,distance_km,moving_s,gain_m,avg_kmh,avg_hr,avg_w,weighted_w,kj,suffer_score,elapsed_time_s" {
		t.Error("a CSV header drifted from the chart module's contract")
	}
	// A fresh process over the same /data: no baseline streams again.
	svc2, err := newService(config{clientID: testClientID, clientSecret: testSecret, base: svc.base}, f.srv.Client(), fileStore{dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	svc2.now = f.clock
	h2 := newServer(config{token: testToken}, svc2, "test")
	before := f.count("/activities/1003/streams")
	if r := callTool(t, h2, userA, "activity_analysis", `{"id":1001}`); r.IsError || strings.Contains(r.Text, "partial") {
		t.Fatalf("second analysis: %s", r.Text)
	}
	if f.count("/activities/1003/streams") != before {
		t.Error("the metric store was not reused: baseline streams fetched again")
	}
}

// A token answer without the athlete keeps the one known, and the metrics
// with it; a connection that never learnt its athlete takes it from
// /athlete, and another athlete's metric file goes.
func TestMetrics_athleteGuard(t *testing.T) {
	f, svc, dir := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`); r.IsError {
		t.Fatal(r.Text)
	}
	path := filepath.Join(dir, metricsDir, userA+".json")
	f.noAthlete = true
	f.addAthlete(1, "Anna", "code-a2", 250)
	connect(t, h, userA, "code-a2")
	if c, _ := svc.conn(userA); c.AthleteID != 1 || c.AthleteName != "Anna Test" {
		t.Errorf("athlete lost on reconnect: %+v", c)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("the same athlete's metrics were wiped")
	}

	// A connection without an athlete, and a metric file of athlete 2.
	svc.mu.Lock()
	c := svc.st.Users[userA]
	c.AthleteID = 0
	svc.st.Users[userA] = c
	svc.mu.Unlock()
	if err := svc.store.saveMetrics(userA, metricFile{Athlete: 2, Activities: map[string]storedMetrics{"9999": {V: metricsVersion}}}); err != nil {
		t.Fatal(err)
	}
	tl := &tools{svc: svc}
	tl.viewMetrics(userA, 1).store(map[string]storedMetrics{"1": {V: metricsVersion}}, nil, nil)
	if m, _ := svc.store.loadMetrics(userA); m.Athlete != 2 || len(m.Activities) != 1 {
		t.Errorf("athlete 1's metrics went into athlete 2's file: %+v", m)
	}
	if got := tl.metricFileOf(userA, 1).Activities; len(got) != 0 {
		t.Errorf("athlete 1 read athlete 2's metrics: %v", got)
	}
	f.advance(2 * time.Hour) // the cached /athlete expires
	if r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`); r.IsError {
		t.Fatal(r.Text)
	}
	if c, _ := svc.conn(userA); c.AthleteID != 1 {
		t.Errorf("athlete not learnt: %+v", c)
	}
	m, _ := svc.store.loadMetrics(userA)
	if _, foreign := m.Activities["9999"]; foreign || m.Athlete != 1 || len(m.Activities) == 0 {
		t.Errorf("metric file after learning: athlete %d, %d entries, foreign %v", m.Athlete, len(m.Activities), foreign)
	}
}

func TestListActivities(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	start := local(2026, 1, 1, 8)
	for i := range 250 {
		sport := "Ride"
		if i%5 == 0 {
			sport = "VirtualRide"
		}
		f.addActivity(1, int64(10000+i), fmt.Sprintf("Ride %d", i), sport, start.Add(time.Duration(i)*24*time.Hour), nil, map[string]any{"trainer": sport == "VirtualRide"})
	}
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")

	// The newest 30 need one page: the history is not read for them.
	r := callTool(t, h, userA, "list_activities", `{}`)
	if r.IsError || !strings.Contains(r.Text, "newest first: 30\n") || !strings.Contains(r.Text, "[1] Mon 2026-09-07 08:00 · Ride 249") ||
		f.count("/athlete/activities") != 1 {
		t.Fatalf("default list (%d list calls):\n%s", f.count("/athlete/activities"), r.Text)
	}
	if callTool(t, h, userA, "list_activities", `{}`); f.count("/athlete/activities") != 1 {
		t.Error("a repeat list read Strava again")
	}
	acts := strings.Split(strings.TrimSpace(r.file("strava_activities.csv")), "\n")
	if len(acts) < 2 || acts[0] != hdrActivities {
		t.Errorf("activities file:\n%v", acts)
	}

	// A filter reads on to the end (the second page, then the one that brings
	// nothing older): three calls in all.
	r = callTool(t, h, userA, "list_activities", `{"limit":500,"sport_type":"virtualride"}`)
	if !strings.Contains(r.Text, "newest first: 50\n") || f.count("/athlete/activities") != 3 {
		t.Errorf("paged filter (%d list calls):\n%.300s", f.count("/athlete/activities"), r.Text)
	}
	if r := callTool(t, h, userA, "list_activities", `{"after":"March"}`); !r.IsError {
		t.Error("a malformed date accepted")
	}
}

func TestSimpleTools(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	ride := synthRide(false)
	f.addActivity(1, 1001, "Albis loop", "Ride", local(2026, 11, 1, 9), &ride, map[string]any{
		"private_note": "Legs heavy",
		"laps":         []map[string]any{{"distance": 5000.0, "moving_time": 600, "average_speed": 8.3, "average_watts": 200.0}, {"distance": 5000.0, "moving_time": 900, "average_speed": 5.5, "average_watts": 260.0}},
	})
	ride2 := synthRideWith(0.9, 0.9, 5, false)
	f.addActivity(1, 1002, "Albis loop", "Ride", local(2026, 10, 1, 9), &ride2, nil)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")

	cases := []struct {
		tool, args string
		want       []string
		sources    int
	}{
		{"profile", `{}`, []string{"[1] Strava profile: Anna Test · Zurich, Switzerland · units metric", "FTP 250 W · weight 74.0 kg · 3.38 W/kg"}, 1},
		{"totals", `{}`, []string{"last 4 weeks:", "ride: 8 · 412.0 km"}, 0},
		{"get_activity", `{"id":"1001"}`, []string{"[1] Activity 1001 · Albis loop · Ride", "private note: Legs heavy", "laps (2):"}, 1},
		{"compare_activities", `{"ids":[1001,1002]}`, []string{"metric | [1] | [2]", "all on the same route"}, 2},
		{"gear", `{}`, []string{"Anna's bike (id b1) · 12,345 km · Canyon Ultimate CF SLX · road · primary"}, 0},
		{"routes", `{}`, []string{"[1] Albis loop · ride · 74.3 km · 880 m · est. 2:30:00 · starred · id 3141592653589793238"}, 1},
		{"segments", `{"segment_id":77}`, []string{"[1] Segment 77 · Albis climb",
			"effort history on a segment needs a Strava subscription (Summit); only the PR is shown"}, 1},
	}
	for _, c := range cases {
		r := callTool(t, h, userA, c.tool, c.args)
		if r.IsError {
			t.Errorf("%s %s: %s", c.tool, c.args, r.Text)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(r.Text, w) {
				t.Errorf("%s %s lacks %q:\n%s", c.tool, c.args, w, r.Text)
			}
		}
		if len(r.Sources) != c.sources {
			t.Errorf("%s %s: %d sources, want %d", c.tool, c.args, len(r.Sources), c.sources)
		}
	}
	errs := []struct{ tool, args, want string }{
		{"get_activity", `{}`, "needs an activity id"},
		{"get_activity", `{"id":424242}`, "not one of the user's activities"},
		{"compare_activities", `{"ids":[1001]}`, "2 to 5"},
	}
	for _, e := range errs {
		if r := callTool(t, h, userA, e.tool, e.args); !r.IsError || !strings.Contains(r.Text, e.want) {
			t.Errorf("%s %s: %+v, want error %q", e.tool, e.args, r, e.want)
		}
	}
	if r := callTool(t, h, userB, "list_activities", `{}`); r.Text != msgNotConnected {
		t.Errorf("unconnected user: %q", r.Text)
	}
}

// A paused recording names the gap apart from stopped: a model shown only
// "stopped 0:07" told a user their 2-minute pause was 7 seconds.
func TestAnalysis_paused(t *testing.T) {
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	ride := synthRide(true) // 5 minutes paused
	f.addActivity(1, 1001, "Albis loop", "Ride", local(2026, 11, 1, 9), &ride, nil)
	_, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	r := callTool(t, h, userA, "activity_analysis", `{"id":1001}`)
	if r.IsError || !strings.Contains(r.Text, "not recorded 5:00 (gaps over 10 s: watch paused, auto-pause or a dropout; not in stopped)") {
		t.Errorf("pause not reported:\n%s", r.Text)
	}
	// The files carry it too, and say what their time columns mean: a model
	// summed elapsed_s per zone, then took it for milliseconds.
	base := strings.Split(strings.TrimSpace(r.file("strava_1001_baseline.csv")), "\n")
	if len(base) < 2 || !strings.HasSuffix(base[1], ",1600,300,220,") {
		t.Errorf("baseline row lacks elapsed_time_s 1600, not_recorded_s 300: %v", base)
	}
	for _, want := range []string{"strava_1001_streams.csv: one row per 5 s of recording; elapsed_s is seconds since the start",
		"a jump larger than the step is a gap with the recording off", "never a sum of elapsed_s",
		"not_recorded_s is the clock the recording skipped",
		// Where the recording was off, so no km or climb across it reads as run.
		"recording off (paused, auto-pause or a dropout", "km 5.0 · 5:00"} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("attach line lacks %q:\n%s", want, r.Text)
		}
	}
	// get_activity lists the gap; the line about Strava's splits only where
	// there are splits (this ride has none).
	if g := callTool(t, h, userA, "get_activity", `{"id":1001}`); !strings.Contains(g.Text, "recording off (") ||
		strings.Contains(g.Text, "Strava's splits above") {
		t.Errorf("get_activity gap lines:\n%s", g.Text)
	}
	f.addActivity(1, 1002, "Seckle", "Run", local(2026, 11, 2, 9), &ride, map[string]any{
		"splits_metric": []map[string]any{{"split": 1, "distance": 1000.0, "moving_time": 300, "average_speed": 3.3, "elevation_difference": 42.0}}})
	if g := callTool(t, h, userA, "get_activity", `{"id":1002}`); !strings.Contains(g.Text, "Strava's splits above leave each gap's time out of their pace") {
		t.Errorf("get_activity with splits and a gap:\n%s", g.Text)
	}
	// A section across the pause gives its clock time too.
	r = callTool(t, h, userA, "activity_analysis", `{"id":1001,"from_km":1,"to_km":9}`)
	if r.IsError || !strings.Contains(r.Text, " recorded (") || !strings.Contains(r.Text, " on the clock)") || !strings.Contains(r.Text, "not recorded 5:00") {
		t.Errorf("section across the pause:\n%s", r.Text)
	}
}
