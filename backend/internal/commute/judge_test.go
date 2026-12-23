package commute

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var zurich = func() *time.Location {
	loc, err := time.LoadLocation(Zone)
	if err != nil {
		panic(err)
	}
	return loc
}()

// wednesday is a workday, 07:30.
var wednesday = time.Date(2027, 2, 10, 7, 30, 0, 0, zurich)

var testLeg = Leg{Leg: Out, Road: "A14", From: "Rotkreuz", To: "Luzern", Days: []int{1, 2, 3, 4, 5}, Start: "07:00", End: "08:00",
	Points: []Point{{"1", "Rütihof"}, {"2", "Gisikon-Root"}, {"3", "Buchrain"}, {"4", "Emmen-Süd"}}}

func TestWatched(t *testing.T) {
	at := func(day, hour, minute int) time.Time { return time.Date(2027, 2, day, hour, minute, 0, 0, zurich) }
	for name, c := range map[string]struct {
		now  time.Time
		want bool
	}{
		"half an hour before": {at(10, 6, 30), true},
		"too early":           {at(10, 6, 29), false},
		"during":              {at(10, 7, 59), true},
		"over":                {at(10, 8, 0), false},
		"Sunday":              {at(14, 7, 30), false},
	} {
		if day, ok := testLeg.Watched(c.now); ok != c.want || (ok && day != "2027-02-10") {
			t.Errorf("%s: %q %v", name, day, ok)
		}
	}
	// The clocks change on Sunday 28 March 2027: 07:00 stays 07:00.
	sunday := testLeg
	sunday.Days = []int{7}
	for hour, want := range map[int]bool{5: false, 7: true, 8: false} {
		if _, ok := sunday.Watched(time.Date(2027, 3, 28, hour, 0, 0, 0, zurich)); ok != want {
			t.Errorf("clock change, %d:00: %v", hour, ok)
		}
	}
}

// drove is a station whose last three measurements were now.
func drove(ahead string, history []Speed, now ...int) Station {
	s := Station{Key: "k" + ahead, Ahead: ahead, Speeds: history}
	for i, v := range now {
		s.Speeds = append(s.Speeds, Speed{At: wednesday.Add(time.Duration(i-len(now)) * 2 * time.Minute), Speed: v})
	}
	return s
}

// fourWeeks is a free road at 100 km/h that is at rush on every weekday
// between 07:00 and 08:00.
func fourWeeks(rush int) []Speed {
	var out []Speed
	for at := wednesday.AddDate(0, 0, -28); at.Before(wednesday.Add(-12 * time.Hour)); at = at.Add(4 * time.Minute) {
		v := 100
		if at.Hour() == 7 {
			v = rush
		}
		out = append(out, Speed{At: at, Speed: v})
	}
	return out
}

func pushKeys(s Status) string {
	var keys []string
	for _, p := range s.Pushes() {
		keys = append(keys, p.Key)
	}
	return strings.Join(keys, " ")
}

func TestJudge(t *testing.T) {
	accident := []Incident{{ID: "s1", Kind: "accident", From: "Gisikon-Root", To: "Buchrain"}}
	for _, c := range []struct {
		name      string
		stations  []Station
		incidents []Incident
		before    map[string]string
		level     string
		speed     int
		normal    int
		usual     bool
		shown     bool
		push      string
	}{
		{name: "nothing known"},
		{name: "first day, free", stations: []Station{drove("2", nil, 95, 97, 96)}},
		{name: "first day, slow", stations: []Station{drove("2", nil, 50, 52, 51)}, level: Slow, speed: 51, shown: true},
		{name: "first day, jam", stations: []Station{drove("2", nil, 20, 22, 21)}, level: Jam, speed: 21, shown: true},
		{name: "one slow minute is none", stations: []Station{drove("2", nil, 95, 97, 20)}},
		{name: "the daily jam: a line, no push", stations: []Station{drove("3", fourWeeks(35), 33, 34, 33)}, level: Jam, speed: 33, normal: 35, usual: true, shown: true},
		{name: "slower than ever: a push", stations: []Station{drove("3", fourWeeks(90), 30, 31, 30)}, level: Jam, speed: 30, normal: 90, usual: true, shown: true, push: "slow"},
		{name: "faster than usual, still slow", stations: []Station{drove("3", fourWeeks(35), 55, 55, 55)}, level: Slow, speed: 55, normal: 100, shown: true},
		{name: "the slowest stretch", stations: []Station{drove("2", nil, 50, 50, 50), drove("3", nil, 20, 20, 20), drove("4", nil, 55, 55, 55)}, level: Jam, speed: 20, shown: true},
		{name: "accident on a free road", stations: []Station{drove("2", nil, 95, 95, 95)}, incidents: accident, shown: true, push: "s1"},
		{name: "accident without a counter", incidents: accident, shown: true, push: "s1"},
		{name: "a closure beside the accident", incidents: append(slices.Clone(accident), Incident{ID: "s2", Kind: "closure"}, Incident{ID: "s3", Kind: "roadworks"}), shown: true, push: "s1 s2"},
		{name: "roadworks alone", incidents: []Incident{{ID: "s2", Kind: "roadworks"}}},
		{name: "a queue alone", incidents: []Incident{{ID: "s3", Kind: "queue"}}},
		{name: "slow stays slow a while", stations: []Station{drove("2", nil, 65, 65, 65)}, before: map[string]string{"k2": Slow}, level: Slow, speed: 65, shown: true},
		{name: "slow is over", stations: []Station{drove("2", nil, 75, 75, 75)}, before: map[string]string{"k2": Slow}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, _ := Judge(testLeg, c.stations, c.incidents, c.before, wednesday)
			if got.Level != c.level || got.Speed != c.speed || got.Normal != c.normal || got.Usual != c.usual || got.Shown() != c.shown || pushKeys(got) != c.push {
				t.Fatalf("got %+v, shown %v, push %q", got, got.Shown(), pushKeys(got))
			}
		})
	}
	// The line is on the daily jam, the push on the stretch that is unusual.
	jams, _ := Judge(testLeg, []Station{drove("2", fourWeeks(32), 30, 30, 30), drove("3", fourWeeks(95), 45, 45, 45)}, nil, nil, wednesday)
	if p := jams.Pushes(); jams.Speed != 30 || len(p) != 1 || p[0].Status.Speed != 45 || p[0].Status.To != "Buchrain" {
		t.Fatalf("line %+v, pushes %+v", jams.Stretch, p)
	}
	got, levels := Judge(testLeg, []Station{drove("3", nil, 20, 20, 20)}, nil, nil, wednesday)
	if got.From != "Gisikon-Root" || got.To != "Buchrain" || levels["k3"] != Jam {
		t.Fatalf("stretch = %+v, levels %v", got, levels)
	}
}

// A station that fell silent says nothing about now.
func TestJudgeIgnoresOldSpeeds(t *testing.T) {
	old := Station{Key: "k", Ahead: "2", Speeds: []Speed{{At: wednesday.Add(-time.Hour), Speed: 10}}}
	if got, _ := Judge(testLeg, []Station{old}, nil, nil, wednesday); got.Shown() {
		t.Fatalf("got %+v", got)
	}
}

// daysAt is one speed at 07:30 on each day before wednesday, by daysBefore.
func daysAt(days int, speed func(daysBefore int, at time.Time) int) []Speed {
	var out []Speed
	for i := days; i > 0; i-- {
		at := wednesday.AddDate(0, 0, -i)
		out = append(out, Speed{At: at, Speed: speed(i, at)})
	}
	return out
}

// Workdays are one kind, known after 15; a weekend day only counts for its
// own, known after 4.
func TestUsualByKindOfDay(t *testing.T) {
	byKind := func(_ int, at time.Time) int {
		switch at.Weekday() {
		case time.Saturday:
			return 90
		case time.Sunday:
			return 110
		}
		return 40
	}
	saturday := wednesday.AddDate(0, 0, 3)
	for _, c := range []struct {
		name string
		days int
		now  time.Time
		want int
		ok   bool
	}{
		{"15 workdays", 21, wednesday, 40, true},
		{"14 workdays", 20, wednesday, 0, false},
		{"four Saturdays", 28, saturday, 90, true},
		{"three Saturdays", 21, saturday, 0, false},
	} {
		if v, ok := usualSpeed(daysAt(c.days, byKind), c.now); ok != c.ok || v != c.want {
			t.Errorf("%s: %d %v", c.name, v, ok)
		}
	}
}

// The daily jam at 40 stays the usual speed however the free days lie, with no
// calendar.
func TestUsualKeepsTheDailyJam(t *testing.T) {
	kept := int(speedRetention.Hours() / 24)
	for name, c := range map[string]struct {
		days int
		free func(daysBefore int, at time.Time) bool
	}{
		// Three weeks, the first ten workdays of them free.
		"collecting began with a fortnight off": {21, func(d int, _ time.Time) bool { return d > 7 }},
		"six weeks of summer":                   {kept, func(d int, _ time.Time) bool { return d <= 42 }},
		"roadworks for a week":                  {kept, func(d int, _ time.Time) bool { return d > 7 }},
		"only ever on this weekday":             {28, func(_ int, at time.Time) bool { return at.Weekday() != wednesday.Weekday() }},
	} {
		speeds := daysAt(c.days, func(d int, at time.Time) int {
			if c.free(d, at) {
				return 100
			}
			return 40
		})
		// A free day read more often weighs no more.
		for _, s := range slices.Clone(speeds) {
			if s.Speed == 100 {
				speeds = append(speeds, Speed{At: s.At.Add(2 * time.Minute), Speed: 100}, Speed{At: s.At.Add(4 * time.Minute), Speed: 100})
			}
		}
		if v, ok := usualSpeed(speeds, wednesday); !ok || v != 40 {
			t.Errorf("%s: %d %v", name, v, ok)
		}
	}
}
