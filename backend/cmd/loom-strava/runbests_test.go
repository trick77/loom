package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// Daniels' published table: VDOT 50 runs 5K in 19:57, 10K in 41:21, the
// half in 1:31:35, the marathon in 3:10:49; T pace 4:15 /km.
func TestDaniels(t *testing.T) {
	if v := vdotOf(5000, 19*60+57); !within(v, 50, 0.1) {
		t.Errorf("VDOT of 5K 19:57 = %.2f, want 50", v)
	}
	for _, c := range []struct {
		dist float64
		want float64
	}{{5000, 19*60 + 57}, {10000, 41*60 + 21}, {21097.5, 3600 + 31*60 + 35}, {42195, 3*3600 + 10*60 + 49}} {
		if got := timeFor(50, c.dist); !within(got, c.want, c.want*0.006) {
			t.Errorf("VDOT 50 over %.0f m: %s, want %s", c.dist, clock(got), clock(c.want))
		}
	}
	if pace := 1000 / thresholdSpeed(50); !within(pace, 255, 3) {
		t.Errorf("T pace at VDOT 50: %s /km, want 4:15", clock(pace))
	}
	if got := riegel(1200, 5000, 10000); !within(got, 1200*math.Pow(2, 1.06), 1e-9) {
		t.Errorf("Riegel %v", got)
	}
	// A run without heart rate gets rTSS from the threshold pace: an hour at
	// it is 100.
	lc := loadCtx{runMS: 4, lthr: map[string]float64{}}
	if v, why := lc.of(summaryActivity{SportType: "Run", MovingTime: 3600, Distance: 14400}); !within(v, 100, 1e-9) || why != "" {
		t.Errorf("rTSS = %v (%q)", v, why)
	}
	// One glitched run does not set the VDOT: the best another run confirms.
	run := func(id int64, v float64) bestEffortOf { return bestEffortOf{act: summaryActivity{ID: id}, vdot: v} }
	if top, ok := topVDOT([]bestEffortOf{run(1, 75), run(2, 50), run(3, 49)}); !ok || top.act.ID != 2 {
		t.Errorf("glitch: picked %+v confirmed %v", top, ok)
	}
}

// bestsFixture: Anna's runs over a year with best efforts in their details.
func bestsFixture(t *testing.T) (*fakeStrava, *service) {
	t.Helper()
	f := newFakeStrava(t)
	f.addAthlete(1, "Anna", "code-a", 250)
	for i := range 12 {
		day := local(2026, 10, 30, 7).AddDate(0, -i, 0)
		fiveK := 25*60 + i*10 // faster lately
		efforts := []map[string]any{
			{"name": "1k", "distance": 1000.0, "elapsed_time": 280 + i, "pr_rank": nil},
			{"name": "5k", "distance": 5000.0, "elapsed_time": fiveK},
		}
		if i%3 == 0 {
			efforts = append(efforts, map[string]any{"name": "10k", "distance": 10000.0, "elapsed_time": 2*fiveK + 120})
		}
		f.addActivity(1, int64(5000+i), fmt.Sprintf("Run %d", i), "Run", day, nil, map[string]any{"distance": 10500.0,
			"moving_time": 3300, "average_speed": 3.2, "best_efforts": efforts})
	}
	f.addActivity(1, 5100, "Ride", "Ride", local(2026, 10, 29, 9), nil, nil)
	svc, h, _ := newTestService(t, f)
	connect(t, h, userA, "code-a")
	return f, svc
}

func TestRunBests(t *testing.T) {
	f, svc := bestsFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	r := callTool(t, h, userA, "run_bests", `{}`)
	if r.IsError {
		t.Fatal(r.Text)
	}
	for _, want := range []string{
		"12 of 12 runs read", "5k | 25:00 | 5:00 /km | [1] 2026-10-30",
		"prediction (Daniels VDOT", "threshold pace (Daniels T", "gets its load (rTSS) from it",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("lacks %q:\n%s", want, r.Text)
		}
	}
	if first, _, _ := strings.Cut(r.file("strava_run_bests.csv"), "\n"); first != hdrRunBests {
		t.Errorf("bests header %q", first)
	}
	// The threshold comes from the kept efforts, no Strava read.
	tl := &tools{svc: svc}
	if lc := tl.loadCtxOf(tl.viewMetrics(userA, 1), athlete{ID: 1}, nil, nil); lc.runMS <= 0 {
		t.Fatalf("no threshold from the kept efforts: %+v", lc)
	}

	// Kept: a repeat reads nothing from Strava.
	before := len(f.seen)
	if r2 := callTool(t, h, userA, "run_bests", `{}`); r2.IsError || len(f.seen) != before {
		t.Errorf("repeat made %d calls: %v", len(f.seen)-before, f.seen[before:])
	}
	if r := callTool(t, h, userA, "run_bests", `{"months":30}`); !r.IsError {
		t.Error("months 30 accepted")
	}
}
