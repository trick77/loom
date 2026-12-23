package main

import (
	_ "embed"
	"encoding/csv"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/trick77/loom/internal/geo"
)

// pointsCSV is the motorways' junctions, written by points_gen.go.
//
//go:embed points.csv
var pointsCSV string

// maxTownKm is how far from the motorway a town may be to join it there.
const maxTownKm = 15

// clearlyNearerKm is by how much one motorway must be nearer than the next to
// be the way. Measured on eleven ways: the right one leads by 7 km or more
// (Rotkreuz to Lucerne: A14 3.9, A4 13.7), a real choice by 1 (Zug to Zurich:
// A4 or A3).
const clearlyNearerKm = 5

// The two ways along a road as the location table counts them: positive
// follows next.
const (
	positive = "positive"
	negative = "negative"
	bothWays = "both"
)

// point is a motorway's junction, interchange or tunnel. Counters and messages
// are placed by its code.
type point struct {
	code, road, name string
	next, prev       string
	lat, lon         float64
}

type roadMap map[string]point

func loadRoads(raw string) (roadMap, error) {
	records, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read points: %w", err)
	}
	out := roadMap{}
	for _, r := range records[1:] {
		lat, errLat := strconv.ParseFloat(r[5], 64)
		lon, errLon := strconv.ParseFloat(r[6], 64)
		if errLat != nil || errLon != nil {
			return nil, fmt.Errorf("point %s has no position", r[0])
		}
		out[r[0]] = point{code: r[0], road: r[1], name: r[2], next: r[3], prev: r[4], lat: lat, lon: lon}
	}
	return out, nil
}

// roadPattern finds a motorway's number: "Autobahn A 14" is A14.
var roadPattern = regexp.MustCompile(`(?i)\bA\s*(\d+[a-z]?)\b`)

// sameRoad reports whether a user's words name the table's road.
func sameRoad(road, words string) bool {
	m := roadPattern.FindStringSubmatch(words)
	return m != nil && strings.EqualFold(road, "A"+m[1])
}

// chain is the points from one on in a direction, the first included.
func (m roadMap) chain(code, direction string) []point {
	var out []point
	seen := map[string]bool{}
	for code != "" && !seen[code] {
		p, ok := m[code]
		if !ok {
			break
		}
		seen[code] = true
		out = append(out, p)
		if code = p.next; direction == negative {
			code = p.prev
		}
	}
	return out
}

// route is a way along one road: its points in driving order.
type route struct {
	road      string
	direction string
	points    []point
	roads     roadMap
	// km is how far the two towns are from its ends, together.
	km float64
}

func (r route) codes() []string {
	out := make([]string, len(r.points))
	for i, p := range r.points {
		out[i] = p.code
	}
	return out
}

// between is the way along a road between two towns, joined and left at the
// point nearest each. A road in several parts is tried part by part: only one
// both towns are near is a way.
func (m roadMap) between(road string, fromLat, fromLon, toLat, toLon float64) (route, bool) {
	var best route
	for code, p := range m {
		if p.road != road || (p.prev != "" && m[p.prev].road != "") {
			continue // each part once, from its first point
		}
		part := m.chain(code, positive)
		from, fromKm := nearest(part, fromLat, fromLon)
		to, toKm := nearest(part, toLat, toLon)
		if from == to || fromKm > maxTownKm || toKm > maxTownKm {
			continue
		}
		if best.road != "" && fromKm+toKm >= best.km {
			continue
		}
		r := route{road: road, direction: positive, roads: m, km: fromKm + toKm}
		if from < to {
			r.points = slices.Clone(part[from : to+1])
		} else {
			r.direction = negative
			r.points = slices.Clone(part[to : from+1])
			slices.Reverse(r.points)
		}
		best = r
	}
	return best, best.road != ""
}

func nearest(points []point, lat, lon float64) (int, float64) {
	at, km := 0, geo.DistanceKm(points[0].lat, points[0].lon, lat, lon)
	for i, p := range points {
		if d := geo.DistanceKm(p.lat, p.lon, lat, lon); d < km {
			at, km = i, d
		}
	}
	return at, km
}

// follow is the route the points name again, in their order; every point must
// follow the one before on the road.
func (m roadMap) follow(codes []string) (route, error) {
	if len(codes) < 2 {
		return route{}, fmt.Errorf("points must be a way of at least two")
	}
	first, ok := m[codes[0]]
	if !ok {
		return route{}, fmt.Errorf("unknown point %q", codes[0])
	}
	for _, direction := range []string{positive, negative} {
		part := m.chain(codes[0], direction)
		if len(part) < len(codes) {
			continue
		}
		r := route{road: first.road, direction: direction, points: part[:len(codes)], roads: m}
		if slices.Equal(r.codes(), codes) {
			return r, nil
		}
	}
	return route{}, fmt.Errorf("points do not follow each other along %s", first.road)
}
