package main

import (
	"compress/gzip"
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.IsNaN(want) {
		if !math.IsNaN(got) {
			t.Errorf("%s = %v, want NaN", name, got)
		}
		return
	}
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Errorf("%s = %v, want %v (±%v)", name, got, want, tol)
	}
}

func TestZones(t *testing.T) {
	edges := []float64{124, 155, 170, 180}
	for _, c := range []struct {
		v    float64
		want int
	}{{90, 1}, {124, 2}, {160, 3}, {175, 4}, {180, 5}, {230, 5}} {
		if got := zoneOf(c.v, edges); got != c.want {
			t.Errorf("zoneOf(%v) = %d, want %d", c.v, got, c.want)
		}
	}
	e := powerEdges(athleteZones{}, 200)
	near(t, "Z2 from FTP", e[0], 110, 1e-9)
	near(t, "Z5 from FTP", e[3], 210, 1e-9)
	if powerEdges(athleteZones{}, 0) != nil || hrEdges(athleteZones{}) != nil {
		t.Error("edges without zones or FTP")
	}
	var z athleteZones
	if err := jsonUnmarshal(`{"heart_rate":{"custom_zones":false,"zones":[{"min":0,"max":123},{"min":123,"max":153},{"min":153,"max":169},{"min":169,"max":184},{"min":184,"max":-1}]},
		"power":{"zones":[{"min":0,"max":145},{"min":146,"max":198},{"min":199,"max":238},{"min":239,"max":278},{"min":279,"max":318},{"min":319,"max":397},{"min":398,"max":-1}]}}`, &z); err != nil {
		t.Fatal(err)
	}
	// Strava's Z5..Z7 fold into our Z5.
	if e := powerEdges(z, 265); e[0] != 146 || e[3] != 279 {
		t.Errorf("strava power edges = %v", e)
	}
	if e := hrEdges(z); e[0] != 123 || e[3] != 184 {
		t.Errorf("hr edges = %v", e)
	}
}

// synthRide is a 1 Hz ride: 5 km flat at 200 W, 2 km at 6 % at 300 W, 3 km
// flat at 200 W; HR 130 on the flat, 165 on the climb, drifting up 5 bpm in
// the second half.
func synthRide(stop bool) streamSet { return synthRideWith(1, 1, 0, stop) }

// synthRideWith scales the power by pf and the speed by vf, and adds hrOff
// to the heart rate.
func synthRideWith(pf, vf, hrOff float64, stop bool) streamSet {
	var tm, dist, alt, vel, w, hr, cad, grade, temp floats
	var ll [][]float64
	var moving []bool
	d, a, t := 0.0, 400.0, 0.0
	for d < 10000 {
		v, p, g, h := 30/3.6, 200.0, 0.0, 130.0
		if d >= 5000 && d < 7000 {
			v, p, g, h = 15/3.6, 300, 6, 165
		}
		if d > 5000 {
			h += 5
		}
		v, p, h = v*vf, p*pf, h+hrOff
		tm = append(tm, t)
		dist = append(dist, d)
		alt = append(alt, a)
		vel = append(vel, v)
		w = append(w, p)
		hr = append(hr, h)
		cad = append(cad, 88)
		grade = append(grade, g)
		temp = append(temp, 12)
		ll = append(ll, []float64{47.3 + d/111000, 8.5})
		moving = append(moving, true)
		d += v
		a += v * g / 100
		t++
		if stop && t == 600 {
			t += 300 // a pause: no samples for 5 minutes
		}
	}
	return streamSet{
		Time: &struct{ Data floats }{tm}, Distance: &struct{ Data floats }{dist}, Altitude: &struct{ Data floats }{alt},
		Velocity: &struct{ Data floats }{vel}, Watts: &struct{ Data floats }{w}, HR: &struct{ Data floats }{hr},
		Cadence: &struct{ Data floats }{cad}, Grade: &struct{ Data floats }{grade}, Temp: &struct{ Data floats }{temp},
		LatLng: &struct{ Data [][]float64 }{ll}, Moving: &struct{ Data []bool }{moving},
	}
}

// testdata/albis_streams.json.gz is the design prototype's simulated 74 km
// ride (1 Hz, three stops), as Strava sends streams; the values are the
// prototype's (pandas) on the same rounded data.
func TestPrototypeRide(t *testing.T) {
	fh, err := os.Open("testdata/albis_streams.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fh.Close() }()
	zr, err := gzip.NewReader(fh)
	if err != nil {
		t.Fatal(err)
	}
	var set streamSet
	if err := json.NewDecoder(zr).Decode(&set); err != nil {
		t.Fatal(err)
	}
	s := buildSeries(set)
	m := computeMetrics(s, 0, s.n, powerEdges(athleteZones{}, 265), nil)
	near(t, "NP", m.NP, 208.16788615451375, 1e-6)
	near(t, "avg W", m.AvgW, 183.09934115019544, 1e-6)
	near(t, "avg HR", m.AvgHR, 144.8607146845338, 1e-6)
	near(t, "TSS", tss(m.MovingS, m.NP, 265), 153.49661616912923, 1e-6)
	near(t, "best 20 min", m.MeanMax[slices.Index(curveDurations, 1200)], 260.38233333333335, 1e-6)
	near(t, "best 5 s", m.MeanMax[slices.Index(curveDurations, 5)], 675.64, 1e-6)
	near(t, "decoupling", m.Decoupling, 7.38, 0.1)
	if m.MovingS != 8955 {
		t.Errorf("moving = %d", m.MovingS)
	}
	cl := climbs(s, 0, s.n, 74)
	if len(cl) != 2 {
		t.Fatalf("climbs = %+v", cl)
	}
	for i, want := range [][2]float64{{17900, 24300}, {47000, 51800}} {
		near(t, "climb from", cl[i].FromM, want[0], 200)
		near(t, "climb to", cl[i].ToM, want[1], 200)
	}
}
