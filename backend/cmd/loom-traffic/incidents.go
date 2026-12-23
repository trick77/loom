package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"
)

// The kinds of incident, the gravest first.
const (
	kindAccident    = "accident"
	kindClosure     = "closure"
	kindObstruction = "obstruction"
	kindBreakdown   = "breakdown"
	kindLane        = "lane" // one lane closed, the road open
	kindWeather     = "weather"
	kindRoadworks   = "roadworks"
	kindQueue       = "queue"
)

var gravity = []string{kindAccident, kindClosure, kindObstruction, kindBreakdown, kindLane, kindWeather, kindRoadworks, kindQueue}

// How long a message without an end is believed after its last change. The
// provider forgets some: a car broken down on 2 December was still "active" on
// the 23rd. A closure may last (a rockfall).
const (
	staleAfter        = 12 * time.Hour
	staleClosureAfter = 7 * 24 * time.Hour
)

// incident is one situation, of the gravest kind its records name.
type incident struct {
	id, kind  string
	direction string
	from, to  string // the points it lies between; the same for one point
	start     time.Time
	changed   time.Time
	periods   []period
}

type period struct{ start, end time.Time }

func (p period) holds(at time.Time) bool {
	return !at.Before(p.start) && (p.end.IsZero() || at.Before(p.end))
}

// readIncident reads a situation's live records: the queue behind an accident
// may be cancelled before the accident is. False when none of them is placed
// on a motorway and of a kind that matters to a driver.
func readIncident(n *node, roads roadMap) (incident, bool) {
	out := incident{id: n.attr("id")}
	kinds := map[string]bool{}
	for _, r := range n.all("situationRecord") {
		if r.value("cancel") == "true" || r.value("validityStatus") == "suspended" {
			continue
		}
		if t := r.time("situationRecordVersionTime"); t.After(out.changed) {
			out.changed = t
		}
		kind := recordKind(r)
		if kind == "" {
			continue
		}
		kinds[kind] = true
		// The gravest record is where and when it is.
		if out.kind != "" && slices.Index(gravity, kind) >= slices.Index(gravity, out.kind) {
			continue
		}
		codes := r.all("specificLocation")
		if len(codes) == 0 {
			continue
		}
		from, to := strings.TrimSpace(codes[0].Text), strings.TrimSpace(codes[len(codes)-1].Text)
		if _, ok := roads[from]; !ok {
			continue
		}
		if _, ok := roads[to]; !ok {
			continue
		}
		out.kind, out.from, out.to = kind, from, to
		out.direction = r.value("alertCDirectionCoded")
		out.start = r.time("overallStartTime")
		out.periods = periodsOf(r)
	}
	// A planned closure is roadworks: it is announced, not an incident.
	if (out.kind == kindClosure || out.kind == kindLane) && kinds[kindRoadworks] {
		out.kind = kindRoadworks
	}
	return out, out.kind != ""
}

func recordKind(r *node) string {
	switch r.kind() {
	case "Accident":
		return kindAccident
	case "VehicleObstruction":
		if r.value("vehicleObstructionType") == "brokenDownVehicle" {
			return kindBreakdown
		}
		return kindObstruction
	case "GeneralObstruction", "EnvironmentalObstruction", "InfrastructureDamageObstruction", "AnimalPresenceObstruction":
		return kindObstruction
	case "PoorEnvironmentConditions", "WeatherRelatedRoadConditions", "NonWeatherRelatedRoadConditions":
		return kindWeather
	case "MaintenanceWorks", "ConstructionWorks":
		return kindRoadworks
	case "RoadOrCarriagewayOrLaneManagement":
		switch r.value("roadOrCarriagewayOrLaneManagementType") {
		case "roadClosed", "carriagewayClosures":
			return kindClosure
		case "laneClosures":
			return kindLane
		}
	case "AbnormalTraffic":
		switch r.value("abnormalTrafficType") {
		case "stationaryTraffic", "queuingTraffic", "slowTraffic":
			return kindQueue
		}
	}
	return ""
}

func periodsOf(r *node) []period {
	var out []period
	for _, p := range r.all("validPeriod") {
		out = append(out, period{start: p.time("startOfPeriod"), end: p.time("endOfPeriod")})
	}
	if end := r.time("overallEndTime"); len(out) == 0 && !end.IsZero() {
		out = append(out, period{start: r.time("overallStartTime"), end: end})
	}
	return out
}

// holds reports whether the incident is there now. "active" does not say so:
// roadworks weeks ahead are active too.
func (i incident) holds(now time.Time) bool {
	if i.start.After(now) {
		return false
	}
	ends := false
	for _, p := range i.periods {
		ends = ends || !p.end.IsZero()
	}
	if len(i.periods) > 0 && !slices.ContainsFunc(i.periods, func(p period) bool { return p.holds(now) }) {
		return false
	}
	if ends || i.kind == kindRoadworks {
		return true
	}
	limit := staleAfter
	if i.kind == kindClosure {
		limit = staleClosureAfter
	}
	return now.Sub(i.changed) < limit
}

// on reports whether the incident lies on the route in its direction, and
// between which of its points, in driving order. A stretch that only touches
// the route's end is beyond it.
func (i incident) on(r route) (from, to point, ok bool) {
	if i.direction != bothWays && i.direction != r.direction {
		return point{}, point{}, false
	}
	at := func(code string) int { return slices.IndexFunc(r.points, func(p point) bool { return p.code == code }) }
	a, b := at(i.from), at(i.to)
	if i.from == i.to {
		if a < 0 {
			return point{}, point{}, false
		}
		return r.points[a], r.points[a], true
	}
	if a < 0 || b < 0 {
		// One end is off the route: the stretch enters or leaves it, or
		// covers it whole.
		a, b = clip(i, r)
	}
	if a < 0 || a == b {
		return point{}, point{}, false
	}
	return r.points[min(a, b)], r.points[max(a, b)], true
}

// clip is the part of a stretch on the route, as indexes of the route's
// points; -1 when it has none.
func clip(i incident, r route) (int, int) {
	for _, direction := range []string{positive, negative} {
		stretch := r.roads.chain(i.from, direction)
		end := slices.IndexFunc(stretch, func(p point) bool { return p.code == i.to })
		if end < 0 {
			continue
		}
		first, last := -1, -1
		for n, p := range r.points {
			if slices.ContainsFunc(stretch[:end+1], func(q point) bool { return q.code == p.code }) {
				if first < 0 {
					first = n
				}
				last = n
			}
		}
		return first, last
	}
	return -1, -1
}

// board is the messages known. The provider asks for one whole pull a day and
// only what changed after it, looking back at most five minutes.
type board struct {
	incidents map[string]incident
	whole     time.Time // the last whole pull
	last      time.Time // the last pull
}

const (
	wholeEvery = 24 * time.Hour
	// lookBack covers a message that arrived while the last pull ran.
	lookBack = 30 * time.Second
	// maxGap is the longest a changes-only pull may look back.
	maxGap = 5 * time.Minute
)

// refresh returns the board brought up to date; the old one is left as it is.
func (d *datex) refresh(ctx context.Context, old board, roads roadMap) (board, error) {
	now := d.now()
	next, since := board{incidents: map[string]incident{}, whole: now, last: now}, time.Time{}
	if from := old.last.Add(-lookBack); now.Sub(old.whole) < wholeEvery && now.Sub(from) <= maxGap {
		since, next.whole = from, old.whole
		maps.Copy(next.incidents, old.incidents)
	}
	err := d.pull(ctx, messages, since, "situation", func(n *node) {
		i, ok := readIncident(n, roads)
		if !ok {
			// Cancelled, or no longer one after the change.
			delete(next.incidents, n.attr("id"))
			return
		}
		next.incidents[i.id] = i
	})
	if err != nil {
		return old, err
	}
	return next, nil
}
