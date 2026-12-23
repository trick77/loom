package commute

import (
	"maps"
	"math"
	"slices"
	"time"
)

// How slow the traffic is.
const (
	Clear = ""
	Slow  = "slow"
	Jam   = "jam"
)

// Start values of 2026-12-23, to be checked against the speeds collected.
const (
	// slowShare and jamShare are of a station's free speed; a way that was
	// slow is clear again only above clearShare, or it would flicker.
	slowShare  = 0.65
	jamShare   = 0.40
	clearShare = 0.75
	// slowSpeed, jamSpeed and clearSpeed (km/h) hold until a station's free
	// speed is known.
	slowSpeed, jamSpeed, clearSpeed = 60, 35, 70

	// freeShare is the percentile of the collected speeds that is the free
	// speed, minFree how many it takes: some 13 hours at one every 4 minutes.
	freeShare = 0.85
	minFree   = 200
	// freeWithin is how far back they count, so a long roadworks limit
	// becomes the free speed.
	freeWithin = 14 * 24 * time.Hour

	// The usual speed is a median over days of the same kind (dayKind) around
	// this time, known once enough of them were seen. No calendar: holidays
	// differ by canton. It is the slowest of three, for a push that comes for
	// nothing is worse than one that stays away: all days (outweigh six weeks
	// of school holidays), the last usualRecent (outweigh a Christmas
	// fortnight the collecting began with, and learn new roadworks in a week)
	// and the same weekday (a jam every Friday).
	usualAround   = 15 * time.Minute
	usualWorkdays = 15
	usualWeekends = 4
	usualRecent   = 10
	usualSame     = 4
	// A way is unusually slow this far below the usual speed, both.
	unusualShare = 0.70
	unusualGap   = 15

	// recent is how many of the last measurements make the speed now: one
	// minute alone is a lorry overtaking.
	recent       = 3
	recentWithin = 15 * time.Minute
)

// Incident is a message on the way as the traffic server gives it.
type Incident struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	Start time.Time `json:"start"`
}

// pushed are the kinds of incident worth a push whatever the speed: they come
// unannounced. Roadworks are announced, and a queue is what the A14 is every
// morning.
var pushed = []string{"accident", "closure", "obstruction", "breakdown", "lane", "weather"}

// Station is a counter on the way: the point ahead and its speeds, oldest
// first.
type Station struct {
	Key    string
	Ahead  string
	Speeds []Speed
}

// Stretch is how slow a way is between two of its points.
type Stretch struct {
	Level string `json:"level"`
	// Normal is the usual speed where Usual is set, else the free speed; 0
	// while neither is known.
	Speed  int    `json:"speed"`
	Normal int    `json:"normal"`
	Usual  bool   `json:"usual"`
	From   string `json:"from"`
	To     string `json:"to"`
}

// Status is the traffic on a way now: its slowest stretch and its gravest
// incident.
type Status struct {
	Stretch
	Incident *Incident `json:"incident"`

	pushes []Push
}

// Shown reports whether the start page has a line for it.
func (s Status) Shown() bool { return s.Level != Clear || s.Disrupted() }

// Disrupted reports whether an unannounced incident is on the way.
func (s Status) Disrupted() bool { return s.Incident != nil && s.Incident.unannounced() }

func (i Incident) unannounced() bool { return slices.Contains(pushed, i.Kind) }

// PushSlow is the push key of unusually slow traffic without an incident.
const PushSlow = "slow"

// Push is one thing worth telling, each key once a way.
type Push struct {
	Key    string
	Status Status
}

// Pushes is what is worth a push, the gravest first: every unannounced
// incident, whatever stands beside it, or without one the stretch that is
// clearly slower than usual at this time, even where the daily jam
// elsewhere is slower still.
func (s Status) Pushes() []Push { return s.pushes }

// Judge reads the traffic on a way. before is each station's level the last
// time; the levels now are returned for the next.
func Judge(leg Leg, stations []Station, incidents []Incident, before map[string]string, now time.Time) (Status, map[string]string) {
	var out Status
	levels := map[string]string{}
	worst, worstUnusual := math.Inf(1), math.Inf(1)
	var unusual *Stretch
	for _, st := range stations {
		speed, ok := speedNow(st.Speeds, now)
		if !ok {
			continue
		}
		stretch, free := leg.stretch(st, speed, before[st.Key], now)
		levels[st.Key] = stretch.Level
		if stretch.Level == Clear {
			continue
		}
		share := float64(speed) / float64(max(free, 1))
		if free == 0 {
			share = float64(speed) / 100
		}
		if share < worst {
			worst, out.Stretch = share, stretch
		}
		if usual := stretch.Normal; stretch.Usual && share < worstUnusual && float64(speed) <= unusualShare*float64(usual) && usual-speed >= unusualGap {
			worstUnusual, unusual = share, &stretch
		}
	}
	// The server lists the gravest first.
	for i := range incidents {
		if out.Incident == nil {
			out.Incident = &incidents[i]
		}
		if incidents[i].unannounced() {
			out.pushes = append(out.pushes, Push{incidents[i].ID, Status{Stretch: out.Stretch, Incident: &incidents[i]}})
		}
	}
	if len(out.pushes) == 0 && unusual != nil {
		out.pushes = []Push{{PushSlow, Status{Stretch: *unusual}}}
	}
	return out, levels
}

// stretch is what speed says of the traffic at one counter, and its free
// speed.
func (l Leg) stretch(st Station, speed int, before string, now time.Time) (Stretch, int) {
	free := freeSpeed(st.Speeds, now)
	out := Stretch{Level: levelOf(speed, free, before), Speed: speed, Normal: free, From: l.before(st.Ahead), To: l.pointName(st.Ahead)}
	if usual, ok := usualSpeed(st.Speeds, now); ok && usual > speed {
		out.Normal, out.Usual = usual, true
	}
	return out, free
}

// Stretches is the traffic at every counter on the way, in driving order, the
// free ones too. By the last measurement alone: who asks wants to know now,
// where a push waits for the median.
func Stretches(leg Leg, stations []Station, now time.Time) []Stretch {
	out := []Stretch{}
	for _, st := range stations {
		if n := len(st.Speeds); n > 0 && now.Sub(st.Speeds[n-1].At) <= recentWithin {
			s, _ := leg.stretch(st, st.Speeds[n-1].Speed, Clear, now)
			out = append(out, s)
		}
	}
	return out
}

func levelOf(speed, free int, before string) string {
	jam, slow, clear := float64(jamSpeed), float64(slowSpeed), float64(clearSpeed)
	if free > 0 {
		jam, slow, clear = jamShare*float64(free), slowShare*float64(free), clearShare*float64(free)
	}
	switch v := float64(speed); {
	case v < jam:
		return Jam
	case v < slow, before != Clear && v < clear:
		return Slow
	}
	return Clear
}

// speedNow is the median of the last measurements.
func speedNow(speeds []Speed, now time.Time) (int, bool) {
	var last []int
	for _, s := range slices.Backward(speeds) {
		if len(last) == recent || now.Sub(s.At) > recentWithin {
			break
		}
		last = append(last, s.Speed)
	}
	if len(last) == 0 {
		return 0, false
	}
	return percentile(last, 0.5), true
}

// freeSpeed is how fast the station is driven past without traffic; 0 while
// too little was collected.
func freeSpeed(speeds []Speed, now time.Time) int {
	var all []int
	for _, s := range speeds {
		if now.Sub(s.At) <= freeWithin {
			all = append(all, s.Speed)
		}
	}
	if len(all) < minFree {
		return 0
	}
	return percentile(all, freeShare)
}

// dayKind is what a day is compared with: Monday to Friday are one kind,
// Saturday and Sunday each their own. It is the kind's first weekday, and how
// many such days make a habit.
func dayKind(t time.Time) (time.Weekday, int) {
	if d := t.Weekday(); d == time.Saturday || d == time.Sunday {
		return d, usualWeekends
	}
	return time.Monday, usualWorkdays
}

// usualSpeed is the station's speed at this time on such a day; false until
// enough of them were seen. Today does not count.
func usualSpeed(speeds []Speed, now time.Time) (int, bool) {
	minute := func(t time.Time) int { return t.Hour()*60 + t.Minute() }
	byDay := map[string][]int{}
	weekday := map[string]bool{}
	kind, enough := dayKind(now)
	today := now.Format(time.DateOnly)
	for _, s := range speeds {
		at := s.At.In(now.Location())
		if d := minute(at) - minute(now); d < -int(usualAround.Minutes()) || d > int(usualAround.Minutes()) {
			continue
		}
		day := at.Format(time.DateOnly)
		if k, _ := dayKind(at); k != kind || day == today {
			continue
		}
		byDay[day] = append(byDay[day], s.Speed)
		weekday[day] = at.Weekday() == now.Weekday()
	}
	if len(byDay) < enough {
		return 0, false
	}
	// One value a day: a day with gaps counts as much as a full one.
	var all, same []int
	for _, day := range slices.Sorted(maps.Keys(byDay)) {
		speed := percentile(byDay[day], 0.5)
		all = append(all, speed)
		if weekday[day] {
			same = append(same, speed)
		}
	}
	usual := min(lowerMedian(all), lowerMedian(all[max(0, len(all)-usualRecent):]))
	if len(same) >= usualSame {
		usual = min(usual, lowerMedian(same))
	}
	return usual, true
}

// lowerMedian is the median, of two middle values the slower; values stay as
// they are.
func lowerMedian(values []int) int {
	sorted := slices.Sorted(slices.Values(values))
	return sorted[(len(sorted)-1)/2]
}

// percentile sorts values and returns the one at share.
func percentile(values []int, share float64) int {
	slices.Sort(values)
	return values[min(int(share*float64(len(values))), len(values)-1)]
}
