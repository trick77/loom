// Package commute is the user's way to work by car as loom watches it: the way
// and its times read from their memory, the speeds loom collects along it, and
// the judgement what of it is worth a line or a push. Plain code: no model
// judges the traffic.
package commute

import (
	"slices"
	"time"
)

// Zone is the clock every way is driven by: the traffic is Switzerland's.
const Zone = "Europe/Zurich"

// The two ways of a day.
const (
	Out  = "out"
	Back = "back"
)

// Lead is how long before its time a way is watched and shown.
const Lead = 30 * time.Minute

// Point is a junction on a way; its code is the traffic server's.
//
// Table: -
type Point struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Leg is one way of the day: the motorway from one junction to another, on
// which weekdays and between which times.
//
// Table: commute_legs
type Leg struct {
	Leg    string  `json:"leg"`
	Road   string  `json:"road"`
	From   string  `json:"from"`
	To     string  `json:"to"`
	Points []Point `json:"points"`
	// Days are ISO weekdays, 1 Monday to 7 Sunday.
	Days []int `json:"days"`
	// Start and End are HH:MM on Zone's clock, the same day.
	Start string `json:"start"`
	End   string `json:"end"`
}

// Codes are the way's points as the traffic server takes them.
func (l Leg) Codes() []string {
	out := make([]string, len(l.Points))
	for i, p := range l.Points {
		out[i] = p.Code
	}
	return out
}

func (l Leg) pointName(code string) string {
	if i := slices.IndexFunc(l.Points, func(p Point) bool { return p.Code == code }); i >= 0 {
		return l.Points[i].Name
	}
	return ""
}

// before is the name of the point ahead of code on the way.
func (l Leg) before(code string) string {
	if i := slices.IndexFunc(l.Points, func(p Point) bool { return p.Code == code }); i > 0 {
		return l.Points[i-1].Name
	}
	return ""
}

// Watched reports whether the way is driven soon or now, and the day it
// belongs to.
func (l Leg) Watched(now time.Time) (day string, ok bool) {
	start, end, ok := l.window(now)
	return start.Format(time.DateOnly), ok && !now.Before(start.Add(-Lead)) && now.Before(end)
}

// Begins is when the way is watched later today; false when it is not.
func (l Leg) Begins(now time.Time) (time.Time, bool) {
	start, _, ok := l.window(now)
	at := start.Add(-Lead)
	return at, ok && at.After(now)
}

// window is the way's time on now's day; false when it is not driven that day.
// Built from the clock, not by adding to midnight: a day of the clock change
// has 23 or 25 hours.
func (l Leg) window(now time.Time) (start, end time.Time, ok bool) {
	at := func(clock string) (time.Time, bool) {
		c, err := time.Parse("15:04", clock)
		return time.Date(now.Year(), now.Month(), now.Day(), c.Hour(), c.Minute(), 0, 0, now.Location()), err == nil
	}
	start, okStart := at(l.Start)
	end, okEnd := at(l.End)
	weekday := (int(now.Weekday())+6)%7 + 1
	return start, end, okStart && okEnd && slices.Contains(l.Days, weekday)
}

// Why no way is watched although the memory names one.
const (
	// ProblemRoad: more than one motorway leads there, the memory must name it.
	ProblemRoad = "road"
	// ProblemRoute: no motorway leads from one place to the other.
	ProblemRoute = "route"
)

// Commute is what the memory says of the way to work, and the user's switches.
//
// Table: commutes
type Commute struct {
	Legs    []Leg  `json:"legs"`
	Problem string `json:"problem"`
	// Roads are the motorways to choose from on ProblemRoad.
	Roads  []string `json:"roads"`
	Paused bool     `json:"paused"`
	Push   bool     `json:"push"`
	// FactID is the fact it was read from.
	FactID string `json:"factId"`
}

// Trip is one day's way: what was pushed, and whether its line was clicked
// away.
//
// Table: commute_trips
type Trip struct {
	Pushed []string
	Hidden bool
}

// Speed is what one station measured in one minute. Station names the counter
// and the point ahead: a counter has one number for both directions.
//
// Table: traffic_speeds
type Speed struct {
	Station string
	At      time.Time
	Speed   int
}
