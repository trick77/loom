package main

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

// lane is one counter over one lane. ahead is the point it stands before,
// seen in its driving direction.
type lane struct {
	station, ahead, direction string
	// speedIndex and flowIndex are where its values of cars stand in an answer.
	speedIndex, flowIndex string
}

// reading is one lane's last minute.
type reading struct {
	speed, flow float64
	at          time.Time
}

// station is the counters over one carriageway: its lanes' speeds weighted by
// their cars.
type station struct {
	ID    string    `json:"id"`
	Ahead string    `json:"ahead"`
	Speed int       `json:"speed"`
	Flow  int       `json:"flow"`
	At    time.Time `json:"at"`
}

// lanes reads the counters' table: those on a motorway's main carriageway.
func (d *datex) lanes(ctx context.Context, roads roadMap) (map[string]lane, error) {
	out := map[string]lane{}
	err := d.pull(ctx, siteTable, time.Time{}, "measurementSiteRecord", func(n *node) {
		l := lane{ahead: n.value("specificLocation"), direction: n.value("alertCDirectionCoded")}
		if _, ok := roads[l.ahead]; !ok || n.value("carriageway") != "mainCarriageway" {
			return
		}
		// The lane is behind the last dot; a canton's id has one of its own
		// ("ZH.CH:12.01").
		id := n.attr("id")
		if l.station = id; strings.Contains(id, ".") {
			l.station = id[:strings.LastIndex(id, ".")]
		}
		for _, c := range n.all("measurementSpecificCharacteristics") {
			if c.attr("index") == "" || c.value("vehicleType") != "car" {
				continue
			}
			switch c.value("specificMeasurementValueType") {
			case "trafficSpeed":
				l.speedIndex = c.attr("index")
			case "trafficFlow":
				l.flowIndex = c.attr("index")
			}
		}
		if l.speedIndex != "" {
			out[id] = l
		}
	})
	if err == nil && len(out) == 0 {
		err = errors.New("traffic provider's counter table is empty")
	}
	return out, err
}

// readings is the last minute of every lane known; one that reports an error
// or saw no car is left out.
func (d *datex) readings(ctx context.Context, lanes map[string]lane) (map[string]reading, error) {
	out := map[string]reading{}
	err := d.pull(ctx, measured, time.Time{}, "siteMeasurements", func(n *node) {
		refs := n.all("measurementSiteReference")
		if len(refs) == 0 {
			return
		}
		id := refs[0].attr("id")
		l, ok := lanes[id]
		if !ok {
			return
		}
		r := reading{at: n.time("measurementTimeDefault")}
		for _, v := range n.all("measuredValue") {
			switch index := v.attr("index"); {
			case index == "" || (index != l.speedIndex && index != l.flowIndex):
			case v.value("dataError") == "true":
				return
			case index == l.speedIndex:
				r.speed = v.number("speed")
			default:
				r.flow = v.number("vehicleFlowRate")
			}
		}
		if r.speed > 0 && !r.at.IsZero() {
			out[id] = r
		}
	})
	return out, err
}

// along is the stations on a route, in driving order. A station stands before
// the point it names, so one before the route's first point is not on it.
func along(r route, lanes map[string]lane, readings map[string]reading, oldest time.Time) []station {
	out := []station{}
	for _, p := range r.points[1:] {
		sum, weight, found := map[string]float64{}, map[string]float64{}, map[string]station{}
		for id, l := range lanes {
			v, ok := readings[id]
			if !ok || l.ahead != p.code || l.direction != r.direction || v.at.Before(oldest) {
				continue
			}
			w := max(v.flow, 1)
			sum[l.station] += v.speed * w
			weight[l.station] += w
			s := found[l.station]
			s.ID, s.Ahead, s.Flow = l.station, p.code, s.Flow+int(v.flow)
			if v.at.After(s.At) {
				s.At = v.at
			}
			found[l.station] = s
		}
		ids := make([]string, 0, len(found))
		for id := range found {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			s := found[id]
			s.Speed = int(math.Round(sum[id] / weight[id]))
			out = append(out, s)
		}
	}
	return out
}
