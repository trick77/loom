package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/trick77/loom/internal/sidecar"
	"github.com/trick77/loom/internal/ttlcache"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/toolkit/mcpserver"
)

// The traffic contract (docs/traffic.md). loom keeps its own copy of the names
// (mcp.TrafficServer, …); the tests hold the two together.
const (
	serverName = "traffic"
	routeTool  = "resolve_route"
	statusTool = "route_status"

	// lanesTTL keeps the counters' table, liveTTL a minute's readings and the
	// messages: every user asking shares the one request.
	lanesTTL = 24 * time.Hour
	liveTTL  = 50 * time.Second
	// maxReadingAge drops a counter that fell silent.
	maxReadingAge = 10 * time.Minute
	maxPoints     = 200
)

type traffic struct {
	provider *datex
	roads    roadMap
	now      func() time.Time
	lanes    *ttlcache.Cache[map[string]lane]
	readings *ttlcache.Cache[map[string]reading]
	boards   *ttlcache.Cache[board]

	mu    sync.Mutex
	board board // the last one, what the next pull builds on
}

// newServer mounts kit's health probes and, behind the bearer token, the
// traffic tools at /mcp.
func newServer(cfg config, client *http.Client, version string, now func() time.Time) (http.Handler, error) {
	roads, err := loadRoads(pointsCSV)
	if err != nil {
		return nil, err
	}
	api := http.NewServeMux()
	api.Handle("/mcp", mcpserver.New(mcpServer(cfg, roads, client, version, now)))
	return sidecar.Handler(cfg.token, api), nil
}

// mcpServer is the traffic server; without the counters' key it has no tool.
func mcpServer(cfg config, roads roadMap, client *http.Client, version string, now func() time.Time) mcpserver.Server {
	srv := mcpserver.Server{Name: serverName, Version: version}
	if cfg.countersKey == "" {
		return srv
	}
	keys := map[service]string{siteTable: cfg.countersKey, measured: cfg.countersKey, messages: cfg.situationsKey}
	t := &traffic{
		provider: &datex{http: client, url: cfg.url, keys: keys, userAgent: sidecar.UserAgent("loom-traffic", version), now: now},
		roads:    roads,
		now:      now,
		lanes:    ttlcache.New[map[string]lane](now, 1),
		readings: ttlcache.New[map[string]reading](now, 1),
		boards:   ttlcache.New[board](now, 1),
	}
	number := map[string]any{"type": "number"}
	srv.Tools = []mcpserver.Tool{{
		Name:        routeTool,
		Title:       "Motorway route",
		Description: "The way along a Swiss motorway between two towns, as the points route_status takes.",
		Schema: mcpserver.ObjectSchema(map[string]any{
			"road":           map[string]any{"type": "string", "description": "The motorway, e.g. A14. Empty: the one both towns are nearest to."},
			"from_latitude":  number,
			"from_longitude": number,
			"to_latitude":    number,
			"to_longitude":   number,
		}, "from_latitude", "from_longitude", "to_latitude", "to_longitude"),
		ReadOnly: true,
		Run:      t.runRoute,
	}, {
		Name:        statusTool,
		Title:       "Traffic on a route",
		Description: "The speed at the counters along a route now, and the incidents on it in its direction.",
		Schema: mcpserver.ObjectSchema(map[string]any{
			"points": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 2, "maxItems": maxPoints,
				"description": "The route's point codes in driving order, from resolve_route."},
		}, "points"),
		ReadOnly:  true,
		OpenWorld: true,
		Run:       t.runStatus,
	}}
	return srv
}

type routeArgs struct {
	Road    string  `json:"road"`
	FromLat float64 `json:"from_latitude"`
	FromLon float64 `json:"from_longitude"`
	ToLat   float64 `json:"to_latitude"`
	ToLon   float64 `json:"to_longitude"`
}

type routePoint struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type routeReply struct {
	// Road is empty when no motorway leads from one town to the other, or
	// more than one about as near; Roads then names those, the nearest first.
	Road   string       `json:"road"`
	Points []routePoint `json:"points"`
	Roads  []string     `json:"roads"`
}

func (t *traffic) runRoute(_ context.Context, raw json.RawMessage) mcpserver.Result {
	var args routeArgs
	if err := mcpserver.DecodeArgs(raw, &args); err != nil {
		return mcpserver.ErrorResult("invalid arguments: " + err.Error())
	}
	names := map[string]bool{}
	for _, p := range t.roads {
		names[p.road] = true
	}
	var found []route
	for road := range names {
		if args.Road != "" && !sameRoad(road, args.Road) {
			continue
		}
		if r, ok := t.roads.between(road, args.FromLat, args.FromLon, args.ToLat, args.ToLon); ok {
			found = append(found, r)
		}
	}
	slices.SortFunc(found, func(a, b route) int { return cmp.Or(cmp.Compare(a.km, b.km), cmp.Compare(a.road, b.road)) })
	found = slices.DeleteFunc(found, func(r route) bool { return r.km-found[0].km >= clearlyNearerKm })
	out := routeReply{Points: []routePoint{}, Roads: []string{}}
	for _, r := range found {
		out.Roads = append(out.Roads, r.road)
	}
	if len(found) == 1 {
		out.Road = found[0].road
		for _, p := range found[0].points {
			out.Points = append(out.Points, routePoint{Code: p.code, Name: p.name})
		}
	}
	return reply(out)
}

type statusIncident struct {
	ID    string    `json:"id"`
	Kind  string    `json:"kind"`
	From  string    `json:"from"`
	To    string    `json:"to"`
	Start time.Time `json:"start"`
}

type statusReply struct {
	// StationsKnown and IncidentsKnown false say the service could not be
	// read, not that there is nothing.
	Stations      []station `json:"stations"`
	StationsKnown bool      `json:"stationsKnown"`
	// Incidents is the gravest first.
	Incidents      []statusIncident `json:"incidents"`
	IncidentsKnown bool             `json:"incidentsKnown"`
}

func (t *traffic) runStatus(ctx context.Context, raw json.RawMessage) mcpserver.Result {
	var args struct {
		Points []string `json:"points"`
	}
	if err := mcpserver.DecodeArgs(raw, &args); err != nil {
		return mcpserver.ErrorResult("invalid arguments: " + err.Error())
	}
	if len(args.Points) > maxPoints {
		return mcpserver.ErrorResult(fmt.Sprintf("at most %d points", maxPoints))
	}
	r, err := t.roads.follow(args.Points)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	// Speeds and messages stand alone: one failing leaves the other.
	var out statusReply
	var incidentsErr error
	var wg sync.WaitGroup
	wg.Go(func() { out.Incidents, incidentsErr = t.incidents(ctx, r) })
	stations, err := t.stations(ctx, r)
	wg.Wait()
	if err != nil && (incidentsErr != nil || !t.hasMessages()) {
		return mcpserver.ErrorResult("traffic failed: " + err.Error())
	}
	if err != nil {
		slog.Warn("counters failed", logging.Err(err))
		stations = []station{}
	}
	if incidentsErr != nil {
		slog.Warn("traffic messages failed", logging.Err(incidentsErr))
	}
	out.Stations, out.StationsKnown = stations, err == nil
	out.IncidentsKnown = t.hasMessages() && incidentsErr == nil
	if out.Incidents == nil {
		out.Incidents = []statusIncident{}
	}
	res := reply(out)
	res.Sources = []mcpserver.Source{credit}
	return res
}

// credit is what the provider's terms ask to show.
var credit = mcpserver.Source{URL: "https://opentransportdata.swiss/", Title: "Federal Roads Office (FEDRO) Traffic Data Platform (TDP)"}

func (t *traffic) hasMessages() bool { return t.provider.keys[messages] != "" }

func (t *traffic) stations(ctx context.Context, r route) ([]station, error) {
	lanes, err := t.lanes.Get(ctx, "", after(lanesTTL), func(ctx context.Context) (map[string]lane, error) {
		return t.provider.lanes(ctx, t.roads)
	})
	if err != nil {
		return nil, err
	}
	readings, err := t.readings.Get(ctx, "", after(liveTTL), func(ctx context.Context) (map[string]reading, error) {
		return t.provider.readings(ctx, lanes)
	})
	if err != nil {
		return nil, err
	}
	return along(r, lanes, readings, t.now().Add(-maxReadingAge)), nil
}

func (t *traffic) incidents(ctx context.Context, r route) ([]statusIncident, error) {
	if !t.hasMessages() {
		return nil, nil
	}
	b, err := t.boards.Get(ctx, "", after(liveTTL), func(ctx context.Context) (board, error) {
		t.mu.Lock()
		defer t.mu.Unlock()
		next, err := t.provider.refresh(ctx, t.board, t.roads)
		if err == nil {
			t.board = next
		}
		return next, err
	})
	if err != nil {
		return nil, err
	}
	now := t.now()
	out := []statusIncident{}
	for _, i := range b.incidents {
		if !i.holds(now) {
			continue
		}
		if from, to, ok := i.on(r); ok {
			out = append(out, statusIncident{ID: i.id, Kind: i.kind, From: from.name, To: to.name, Start: i.start})
		}
	}
	slices.SortFunc(out, func(a, b statusIncident) int {
		return cmp.Or(cmp.Compare(slices.Index(gravity, a.Kind), slices.Index(gravity, b.Kind)), b.Start.Compare(a.Start), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

func after(d time.Duration) func(time.Time) time.Time {
	return func(now time.Time) time.Time { return now.Add(d) }
}

func reply(v any) mcpserver.Result {
	text, err := json.Marshal(v)
	if err != nil {
		return mcpserver.ErrorResult("answer could not be written")
	}
	return mcpserver.Result{Text: string(text)}
}
