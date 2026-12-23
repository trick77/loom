package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/commute"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/weather"
)

type fakeCommutes struct {
	c      commute.Commute
	speeds []commute.Speed
	err    error
}

func (f fakeCommutes) Get(context.Context, string) (commute.Commute, string, error) {
	return f.c, "", f.err
}

func (f fakeCommutes) Speeds(context.Context, string) ([]commute.Speed, error) {
	return slices.Clone(f.speeds), nil
}

var evening = time.Date(2026, 12, 23, 20, 37, 0, 0, mustLoad(commute.Zone))

// trafficServer knows the towns by their latitude: from Rotkreuz (47.1) to
// Luzern (47.0) leads the A14, from Zug (47.2) two motorways, from Baden none.
type trafficServer struct {
	asked []string
	down  bool
	// silent has no counter with a speed, downFor fails one route.
	silent  bool
	downFor string
}

func (s *trafficServer) service() fakeMCPService {
	return fakeMCPService{
		Available: map[string]bool{commute.RouteTool: true, commute.StatusTool: true, weather.GeocodeTool: true},
		Sources:   []mcp.Source{{URL: "https://traffic.example/", Title: "credit"}},
		CallFunc: func(_ context.Context, name string, args map[string]any) (string, error) {
			switch name {
			case weather.GeocodeTool:
				lat, ok := map[string]float64{"Rotkreuz": 47.1, "Luzern": 47.0, "Zug": 47.2, "Baden": 47.47}[args["query"].(string)]
				if !ok {
					return `{"places":[]}`, nil
				}
				return fmt.Sprintf(`{"places":[{"name":%q,"latitude":%v,"longitude":8.3}]}`, args["query"], lat), nil
			case commute.RouteTool:
				switch {
				case args["from_latitude"] == 47.1 && args["to_latitude"] == 47.0:
					return `{"road":"A14","points":[{"code":"1","name":"Gisikon-Root"},{"code":"2","name":"Buchrain"},{"code":"3","name":"Emmen"}],"roads":["A14"]}`, nil
				case args["from_latitude"] == 47.2:
					return `{"road":"","points":[],"roads":["A4","A3"]}`, nil
				}
				return `{"road":"","points":[],"roads":[]}`, nil
			}
			points := strings.Join(args["points"].([]string), " ")
			if s.down || points == s.downFor {
				return "", errors.New("counters refused")
			}
			s.asked = append(s.asked, points)
			if s.silent {
				return `{"stations":[],"stationsKnown":true,"incidents":[],"incidentsKnown":true}`, nil
			}
			at := evening.Add(-time.Minute).UTC().Format(time.RFC3339)
			return fmt.Sprintf(`{"stations":[{"id":"a","ahead":"2","speed":24,"at":%q},{"id":"b","ahead":"3","speed":98,"at":%q}],"stationsKnown":true,`+
				`"incidents":[{"id":"s1","kind":"accident","from":"Gisikon-Root","to":"Buchrain","start":"2026-12-23T19:10:00Z"}],"incidentsKnown":false}`, at, at), nil
		},
	}
}

func askTraffic(t *testing.T, e *Engine, args string) (string, trafficAnswer) {
	t.Helper()
	return askTrafficAt(t, e, args, nil)
}

func askTrafficAt(t *testing.T, e *Engine, args string, page Locator) (string, trafficAnswer) {
	t.Helper()
	r := offeredRun(e, chat.Thread{ID: "t1"}, newToolGate(string(classifier.Transit), "", ""))
	r.start, r.timezone, r.locator = evening, commute.Zone, page
	out, _, handled := r.executeBuiltInTool(context.Background(),
		llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: roadTrafficToolName, Arguments: args}}, newWebSourceRegistryAfter(0))
	if !handled {
		t.Fatal("road_traffic not handled")
	}
	var a trafficAnswer
	if _, body, ok := strings.Cut(out, "{"); ok {
		if err := json.Unmarshal([]byte("{"+body), &a); err != nil {
			t.Fatalf("not an answer: %v\n%s", err, out)
		}
	}
	return out, a
}

var trafficHome = fakePlaces{place: &location.Place{Name: "Rotkreuz", Latitude: 47.1, Longitude: 8.3}}

var wayToWork = fakeCommutes{c: commute.Commute{Legs: []commute.Leg{
	{Leg: commute.Out, Road: "A14", From: "Rotkreuz", To: "Luzern", Start: "07:00", End: "09:00", Points: []commute.Point{{Code: "1", Name: "Gisikon-Root"}, {Code: "2", Name: "Buchrain"}}},
	{Leg: commute.Back, Road: "A14", From: "Luzern", To: "Rotkreuz", Start: "17:30", End: "19:30", Points: []commute.Point{{Code: "2", Name: "Buchrain"}, {Code: "1", Name: "Gisikon-Root"}}},
}}}

// "The A14 to Luzern" is driven from where the user lives.
func TestRoadTrafficBetweenTowns(t *testing.T) {
	s := &trafficServer{}
	for _, args := range []string{`{"road":"A14","to":"Luzern"}`, `{"from":"Rotkreuz","to":"Luzern"}`} {
		out, a := askTraffic(t, &Engine{mcp: s.service(), places: trafficHome}, args)
		if !strings.HasPrefix(out, "Source [1]: credit") {
			t.Fatalf("credit not cited: %s", out)
		}
		if a.Now != "20:37" || len(a.Ways) != 1 {
			t.Fatalf("answer = %+v", a)
		}
		w := a.Ways[0]
		if w.Road != "A14" || w.From != "Rotkreuz" || w.To != "Luzern" || !w.StretchesKnown || w.IncidentsKnown || w.Usually != "" {
			t.Fatalf("way = %+v", w)
		}
		if len(w.Stretches) != 2 || w.Stretches[0].Level != commute.Jam || w.Stretches[0].From != "Gisikon-Root" || w.Stretches[0].Speed != 24 || w.Stretches[1].Level != levelFree {
			t.Fatalf("stretches = %+v", w.Stretches)
		}
		if len(w.Incidents) != 1 || w.Incidents[0].Since != "2026-12-23 20:10" {
			t.Fatalf("incidents = %+v", w.Incidents)
		}
	}
}

// Without towns, or with a home the motorway does not pass, it is the way to
// work, both directions, judged by the speeds collected there.
func TestRoadTrafficOnTheWayToWork(t *testing.T) {
	work := wayToWork
	// Free until four minutes ago: the jam read now counts, not the median.
	for i := range 300 {
		work.speeds = append(work.speeds, commute.Speed{At: evening.Add(time.Duration(i-300) * 4 * time.Minute), Speed: 110})
	}
	baden := fakePlaces{place: &location.Place{Name: "Baden", Latitude: 47.47, Longitude: 8.3}}
	// The town named picks the direction.
	for args, asked := range map[string]string{`{"road":"A14","to":"Luzern"}`: "1 2", `{"road":"A14","from":"Luzern"}`: "2 1"} {
		s := &trafficServer{}
		_, a := askTraffic(t, &Engine{mcp: s.service(), places: baden, commutes: work}, args)
		if len(a.Ways) != 1 || strings.Join(s.asked, ", ") != asked {
			t.Fatalf("%s: %+v, asked %v", args, a.Ways, s.asked)
		}
	}
	for _, args := range []string{`{}`, `{"road":"a 14"}`, `{"road":"Autobahn A14"}`, `{"road":"14"}`} {
		s := &trafficServer{}
		_, a := askTraffic(t, &Engine{mcp: s.service(), places: baden, commutes: work}, args)
		if len(a.Ways) != 2 || a.Ways[0].Usually != "07:00-09:00" || a.Ways[1].To != "Rotkreuz" || strings.Join(s.asked, ", ") != "1 2, 2 1" {
			t.Fatalf("%s: %+v, asked %v", args, a.Ways, s.asked)
		}
		if got := a.Ways[0].Stretches[0]; got.Speed != 24 || got.Normal != 110 {
			t.Fatalf("%s: %+v", args, got)
		}
	}
}

// What was not measured is not known, never free; one direction failing
// leaves the other.
func TestRoadTrafficKnowsWhatItDoesNotKnow(t *testing.T) {
	_, a := askTraffic(t, &Engine{mcp: (&trafficServer{silent: true}).service()}, `{"from":"Rotkreuz","to":"Luzern"}`)
	if len(a.Ways) != 1 || a.Ways[0].StretchesKnown || !a.Ways[0].IncidentsKnown || a.Ways[0].Covers != "Gisikon-Root - Emmen" {
		t.Fatalf("no counter: %+v", a.Ways)
	}
	_, a = askTraffic(t, &Engine{mcp: (&trafficServer{downFor: "2 1"}).service(), commutes: wayToWork}, `{}`)
	if len(a.Ways) != 2 || !a.Ways[0].StretchesKnown || a.Ways[1].StretchesKnown || a.Ways[1].IncidentsKnown {
		t.Fatalf("one way failing: %+v", a.Ways)
	}
	// Two towns need no way to work.
	if _, a := askTraffic(t, &Engine{mcp: (&trafficServer{}).service(), commutes: fakeCommutes{err: errors.New("locked")}}, `{"from":"Rotkreuz","to":"Luzern"}`); len(a.Ways) != 1 {
		t.Fatalf("store down: %+v", a)
	}
}

// What cannot be answered says what to ask next.
func TestRoadTrafficSaysWhatIsMissing(t *testing.T) {
	up, down := (&trafficServer{}).service(), (&trafficServer{down: true}).service()
	for _, c := range []struct {
		name, args, want string
		e                *Engine
	}{
		{"no way to work", `{}`, "No way to work on that road", &Engine{mcp: up}},
		{"another road than the way to work", `{"road":"A1"}`, "No way to work on that road", &Engine{mcp: up, commutes: wayToWork}},
		{"several motorways", `{"from":"Zug","to":"Luzern"}`, "A4, A3", &Engine{mcp: up}},
		{"none", `{"from":"Baden","to":"Luzern"}`, "No single Swiss motorway leads from Baden to Luzern", &Engine{mcp: up}},
		{"wrong road", `{"from":"Baden","to":"Luzern","road":"A2"}`, "The A2 does not lead from Baden to Luzern: call again without road", &Engine{mcp: up}},
		{"a town the way to work does not go to", `{"road":"A14","to":"Zug"}`, "Where the user lives is not known", &Engine{mcp: up, commutes: wayToWork}},
		{"no home", `{"to":"Luzern"}`, "Where the user lives is not known", &Engine{mcp: up}},
		{"unknown town", `{"from":"Nowhere","to":"Luzern"}`, `no place called "Nowhere"`, &Engine{mcp: up}},
		{"server down", `{"from":"Rotkreuz","to":"Luzern"}`, "tool failed", &Engine{mcp: down}},
		{"store down", `{}`, "tool failed: locked", &Engine{mcp: up, commutes: fakeCommutes{err: errors.New("locked")}}},
		{"home lookup down", `{"to":"Luzern"}`, "tool failed: gone", &Engine{mcp: up, places: fakePlaces{err: errors.New("gone")}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if out, _ := askTraffic(t, c.e, c.args); !strings.Contains(out, c.want) {
				t.Fatalf("got %q", out)
			}
		})
	}
}

// Offered on travel turns while the traffic server is there, to the accounts
// it serves.
func TestRoadTrafficOffered(t *testing.T) {
	offered := func(m fakeMCPService, category classifier.Category) bool {
		_, ok := offeredRun(&Engine{mcp: m}, chat.Thread{ID: "t1"}, newToolGate(string(category), "", "")).offered[roadTrafficToolName]
		return ok
	}
	up := (&trafficServer{}).service()
	if !offered(up, classifier.Transit) || !offered(up, classifier.Planning) || offered(up, classifier.Coding) {
		t.Fatal("offered on the wrong categories")
	}
	if offered(fakeMCPService{Available: map[string]bool{weather.GeocodeTool: true}}, classifier.Transit) {
		t.Fatal("offered without the traffic server")
	}
	up.Users = map[string][]string{mcp.TrafficServer: {"someone_else"}}
	if offered(up, classifier.Transit) {
		t.Fatal("offered to an account the server is closed to")
	}
}
