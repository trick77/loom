package turn

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/commute"
	"github.com/trick77/loom/internal/geo"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/weather"
	"github.com/trick77/ship/kit/logging"
)

// roadTrafficToolName answers "how is the traffic on the A14?". loom's own:
// the traffic server knows no town and no user, and its point codes are of no
// use to a model.
const roadTrafficToolName = "road_traffic"

// roadTrafficTimeout bounds one call: the server's first one of the day reads
// the country's counters, 15 MiB.
const roadTrafficTimeout = 45 * time.Second

// roadTrafficCategories are the turns the tool is offered in.
var roadTrafficCategories = []classifier.Category{classifier.Transit, classifier.Planning, classifier.LocalInfo}

// Commutes is the users' ways to work and the speeds collected along them;
// nil leaves the tool to the towns named.
type Commutes interface {
	Get(ctx context.Context, userID string) (commute.Commute, string, error)
	Speeds(ctx context.Context, station string) ([]commute.Speed, error)
}

var roadTrafficToolSpec = toolSpec{
	name:         roadTrafficToolName,
	positionArgs: []string{"from", "to"},
	schema:       roadTrafficTool,
	offered: func(e *Engine, _ chat.Thread, gate toolGate) bool {
		return e.mcp != nil && commute.On(e.mcp) && e.mcp.HasTool(weather.GeocodeTool) && gate.offersIn(roadTrafficCategories)
	},
	allowed: func(e *Engine, user auth.User) bool {
		return e.mcp.ToolAllowed(MCPPrincipal(user), commute.StatusTool) && e.mcp.ToolAllowed(MCPPrincipal(user), weather.GeocodeTool)
	},
	cites: func(ctx context.Context, t *Run, args map[string]any) (string, []mcp.Source) {
		return t.roadTraffic(ctx, args)
	},
}

func roadTrafficTool() llm.Tool {
	town := func(what string) map[string]any {
		return map[string]any{"type": "string", "description": what}
	}
	return llm.Tool{
		Type: "function",
		Function: llm.ToolFunction{
			Name: roadTrafficToolName,
			Description: "Live road traffic on a Swiss motorway between two towns, in that direction: the speed now on each stretch, " +
				"jams, accidents, closures, breakdowns and roadworks. Call it for every question about traffic, jams or accidents on a " +
				"Swiss road, and never search the web for them. For the user's own way to work leave from and to out: it answers for " +
				"both directions. A question that names no direction (\"between Bern and Zurich\") takes two calls, there and back. " +
				"One motorway a call: for a drive over several, call it once for each with the towns where it is " +
				"joined and left. For a motorway as a whole name the towns at its ends.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"from": town("The town driven from, e.g. Rotkreuz; leave out for where the user lives."),
					"to":   town("The town driven to, e.g. Luzern."),
					"road": town("The motorway when known, e.g. A14."),
				},
			},
		},
	}
}

// trafficWay is one direction of a motorway as the model reads it.
type trafficWay struct {
	Road string `json:"road"`
	From string `json:"from"`
	To   string `json:"to"`
	// Covers is the part of the drive on the motorway, first junction to
	// last: the towns may lie 15 km off it.
	Covers string `json:"covers"`
	// Usually is when the user drives it, for a way to work.
	Usually string `json:"usually,omitempty"`
	// Stretches is in driving order; not known is not "free".
	Stretches      []commute.Stretch `json:"stretches"`
	StretchesKnown bool              `json:"stretchesKnown"`
	Incidents      []trafficIncident `json:"incidents"`
	IncidentsKnown bool              `json:"incidentsKnown"`
}

type trafficIncident struct {
	Kind  string `json:"kind"`
	From  string `json:"from"`
	To    string `json:"to"`
	Since string `json:"since"`
}

type trafficAnswer struct {
	Now   string       `json:"now"`
	Ways  []trafficWay `json:"ways"`
	Guide string       `json:"guide"`
}

// levelFree is what the model reads for commute.Clear.
const levelFree = "free"

const roadTrafficGuide = "Speeds in km/h, measured in the last minutes at the counters between two junctions; level free, slow or jam. " +
	"normal is the speed there otherwise (usual true: on such a day, workday or weekend, at this time), 0 when not known yet: then name the speed " +
	"alone. Lead with whether the way is free; name accidents and closures first, then the slow stretches with their speed; do " +
	"not list the free ones. incidents: lane is one lane closed, the road open; roadworks alone are no disturbance. " +
	"stretchesKnown or incidentsKnown false: that half is not known, say so, never that it is free or that there is nothing. " +
	"covers is the only part read, first junction to last: when the drive goes on beyond it, say the rest is not covered. No travel " +
	"times, no forecast: do not invent any. A way is one direction only: say which, and say nothing " +
	"of the other unless it was read too. Of two ways answer for the one asked."

// roadTraffic answers the tool, citing the traffic data's credit.
func (t *Run) roadTraffic(ctx context.Context, args map[string]any) (string, []mcp.Source) {
	from, to := strings.TrimSpace(stringArg(args, "from")), strings.TrimSpace(stringArg(args, "to"))
	here := isHere(from) || isHere(to)
	if here {
		if _, refusal := t.position(ctx); refusal != "" {
			return refusal, nil
		}
	}
	ctx, cancel := context.WithTimeout(t.toolCallContext(ctx), roadTrafficTimeout)
	defer cancel()
	legs, failure := t.trafficLegs(ctx, from, to, roadName(stringArg(args, "road")))
	if len(legs) == 0 {
		return failure, nil
	}
	zone := weather.Zone(commute.Zone, "")
	now := t.now().In(zone)
	out := trafficAnswer{Now: now.Format("15:04"), Guide: roadTrafficGuide}
	var sources []mcp.Source
	var failed error
	for _, leg := range legs {
		// One direction failing leaves the other; it is then not known.
		reading, err := commute.Read(ctx, t.e.mcp, leg.Codes())
		if err != nil {
			slog.Warn("read traffic failed", logging.Err(err))
			failed, reading = err, commute.Reading{Sources: sources}
		}
		way := trafficWay{Road: leg.Road, From: leg.From, To: leg.To, Covers: leg.Points[0].Name + " - " + leg.Points[len(leg.Points)-1].Name,
			Stretches: t.stretches(ctx, leg, reading.Stations, now), Incidents: []trafficIncident{}, IncidentsKnown: reading.IncidentsKnown}
		// No counter with a speed is no free road.
		way.StretchesKnown = reading.StationsKnown && len(way.Stretches) > 0
		if leg.Start != "" {
			way.Usually = leg.Start + "-" + leg.End
		}
		for _, i := range reading.Incidents {
			way.Incidents = append(way.Incidents, trafficIncident{Kind: i.Kind, From: i.From, To: i.To, Since: i.Start.In(zone).Format("2006-01-02 15:04")})
		}
		out.Ways, sources = append(out.Ways, way), reading.Sources
	}
	if failed != nil && !slices.ContainsFunc(out.Ways, func(w trafficWay) bool { return w.StretchesKnown || w.IncidentsKnown }) {
		return "tool failed: " + failed.Error(), nil
	}
	text, err := json.Marshal(out)
	if err != nil {
		return "tool failed: " + err.Error(), nil
	}
	if here {
		sources = slices.Concat(sources, t.here.credit)
	}
	return string(text), sources
}

// stretches is the way's traffic by the speeds just read, judged by those
// collected where the way is somebody's way to work.
func (t *Run) stretches(ctx context.Context, leg commute.Leg, read []commute.StationNow, now time.Time) []commute.Stretch {
	stations := make([]commute.Station, len(read))
	for i, st := range read {
		var speeds []commute.Speed
		if t.e.commutes != nil {
			// Without them the speed stands alone.
			speeds, _ = t.e.commutes.Speeds(ctx, st.Key())
		}
		if n := len(speeds); n == 0 || speeds[n-1].At.Before(st.At) {
			speeds = append(speeds, commute.Speed{Station: st.Key(), At: st.At, Speed: st.Speed})
		}
		stations[i] = commute.Station{Key: st.Key(), Ahead: st.Ahead, Speeds: speeds}
	}
	out := commute.Stretches(leg, stations, now)
	for i := range out {
		if out[i].Level == commute.Clear {
			out[i].Level = levelFree
		}
	}
	return out
}

// trafficLegs is the way asked for: the motorway between two towns, one of
// them where the user lives when only the other is named, or their way to
// work. None comes with what to tell the model.
func (t *Run) trafficLegs(ctx context.Context, from, to, road string) ([]commute.Leg, string) {
	if from == "" && to == "" {
		work, err := t.commuteLegs(ctx, road)
		if err != nil {
			return nil, "tool failed: " + err.Error()
		}
		if len(work) == 0 {
			return nil, "No way to work on that road is known for the user: call again with from and to, the towns at both ends, or ask."
		}
		return work, ""
	}
	start, failure := t.trafficPlace(ctx, from)
	if failure != "" {
		return nil, failure
	}
	end, failure := t.trafficPlace(ctx, to)
	if failure != "" {
		return nil, failure
	}
	var route commute.Route
	if start != nil && end != nil {
		var err error
		route, err = commute.FindRoute(ctx, t.e.mcp, road, spot(start), spot(end))
		if err != nil {
			return nil, "tool failed: " + err.Error()
		}
	}
	switch {
	case len(route.Points) > 1:
		return []commute.Leg{{Road: route.Road, From: start.Name, To: end.Name, Points: route.Points}}, ""
	case len(route.Roads) > 1:
		return nil, "More than one motorway leads there: " + strings.Join(route.Roads, ", ") + ". Call again with road, once for each worth it."
	}
	fromHome, toHome := from == "" || isHere(from) && t.atHome(ctx, start), to == "" || isHere(to) && t.atHome(ctx, end)
	if fromHome || toHome {
		// "The A14 to Luzern" from a home off the A14: the way to work goes there.
		if leg := t.commuteLegAt(ctx, road, start, end, fromHome); leg != nil {
			return []commute.Leg{*leg}, ""
		}
	}
	switch {
	case start == nil || end == nil:
		return nil, "Where the user lives is not known: call again with both from and to, or ask."
	case road != "":
		return nil, fmt.Sprintf("The %s does not lead from %s to %s: call again without road, or with the towns where it is joined and left.", road, start.Name, end.Name)
	}
	return nil, fmt.Sprintf("No single Swiss motorway leads from %s to %s. For a drive over several, call again once for each with the "+
		"towns where it is joined and left; other roads have no data.", start.Name, end.Name)
}

// atHome reports whether the town the browser is in is the user's own.
func (t *Run) atHome(ctx context.Context, here *location.Place) bool {
	home, _ := t.trafficPlace(ctx, "")
	return home != nil && here != nil && geo.DistanceKm(home.Latitude, home.Longitude, here.Latitude, here.Longitude) <= sameTownKm
}

// commuteLegs is the user's way to work, on road when one is named.
func (t *Run) commuteLegs(ctx context.Context, road string) ([]commute.Leg, error) {
	if t.e.commutes == nil {
		return nil, nil
	}
	c, _, err := t.e.commutes.Get(ctx, t.user.ID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(c.Legs, func(l commute.Leg) bool { return road != "" && !strings.EqualFold(l.Road, road) }), nil
}

// sameTownKm is how near two lookups of a town are.
const sameTownKm = 5

// commuteLegAt is the way to work that ends (toward), else begins, in the one
// town named; nil when none does.
func (t *Run) commuteLegAt(ctx context.Context, road string, start, end *location.Place, toward bool) *commute.Leg {
	named := start
	if toward {
		named = end
	}
	work, err := t.commuteLegs(ctx, road)
	if err != nil || named == nil {
		return nil
	}
	for i, leg := range work {
		town := leg.From
		if toward {
			town = leg.To
		}
		if p, _ := t.trafficPlace(ctx, town); p != nil && geo.DistanceKm(p.Latitude, p.Longitude, named.Latitude, named.Longitude) <= sameTownKm {
			return &work[i]
		}
	}
	return nil
}

// roadPattern finds a motorway's number: "Autobahn A 14", "14".
var roadPattern = regexp.MustCompile(`(?i)(?:\bA\s*|^)(\d+[a-z]?)\b`)

// roadName is the motorway as the traffic server and the ways to work name
// it, A14; words without a number stay.
func roadName(words string) string {
	words = strings.TrimSpace(words)
	if m := roadPattern.FindStringSubmatch(words); m != nil {
		return "A" + strings.ToUpper(m[1])
	}
	return words
}

// trafficPlace is the town named, the Swiss one first, the one the browser is
// in for herePlace, or the user's own when none is named; nil when that is not known.
func (t *Run) trafficPlace(ctx context.Context, name string) (*location.Place, string) {
	if isHere(name) {
		return t.hereTown(ctx)
	}
	if name != "" {
		return t.outdoorPlace(ctx, name, "CH")
	}
	if t.e.places == nil {
		return nil, ""
	}
	p, err := t.e.places.UserPlace(ctx, t.user)
	if err != nil {
		return nil, "tool failed: " + err.Error()
	}
	return p, ""
}

func spot(p *location.Place) commute.Spot {
	return commute.Spot{Latitude: p.Latitude, Longitude: p.Longitude}
}
