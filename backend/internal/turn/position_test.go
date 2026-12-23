package turn

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/weather"
)

const connectionsName = "transit__connections"

// fakeLocator answers with a point, an error, or never (hang).
type fakeLocator struct {
	point Point
	err   error
	hang  bool
	asked int
}

func (f *fakeLocator) Position(ctx context.Context, _ string) (Point, error) {
	f.asked++
	if f.hang {
		<-ctx.Done()
		return Point{}, ctx.Err()
	}
	return f.point, f.err
}

func inLucerne() *fakeLocator {
	return &fakeLocator{point: Point{Latitude: 47.0521234, Longitude: 8.3009876}}
}

func placeTool(name string, args ...string) llm.Tool {
	props := map[string]any{}
	for _, a := range args {
		props[a] = map[string]any{"type": "string", "description": "A place."}
	}
	return llm.Tool{Type: "function", Function: llm.ToolFunction{Name: name, Parameters: map[string]any{"type": "object", "properties": props}}}
}

// hereTurn runs a turn whose model makes the rounds of calls.
func hereTurn(t *testing.T, page Locator, callFunc func(name string, args map[string]any) (string, error), rounds ...[]llm.ToolCall) (map[string]string, turnOutcome, *fakeThreadStore) {
	t.Helper()
	results := make([]llm.StreamResult, 0, len(rounds)+1)
	for _, calls := range rounds {
		results = append(results, llm.StreamResult{ToolCalls: calls})
	}
	model := &fakeToolChatClient{Results: append(results, llm.StreamResult{Content: "Done."})}
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "t"}}
	out := runLocatedTurn(t, Config{LLM: model, MCP: fakeMCPService{
		ToolList: []llm.Tool{placeTool(connectionsName, "from", "to"), placeTool("fetch__fetch")},
		Sources:  []mcp.Source{{URL: "https://map.example/?at=47.052,8.301", Title: "map"}, {URL: "https://timetable.example/", Title: "timetable"}},
		CallFunc: func(_ context.Context, name string, args map[string]any) (string, error) { return callFunc(name, args) },
	}}, store, "next train to Zurich?", page)
	if out.err != nil {
		t.Fatal(out.err)
	}
	outputs := map[string]string{}
	for _, history := range model.Histories {
		for _, m := range history {
			if m.Role == "tool" {
				outputs[m.ToolCallID] = m.Content
			}
		}
	}
	return outputs, out, store
}

// The point reaches the server and nothing else: not the model, the page's
// events or the stored message.
func TestHereGoesToTheServerOnly(t *testing.T) {
	var from []any
	page := inLucerne()
	outputs, out, store := hereTurn(t, page, func(_ string, args map[string]any) (string, error) {
		from = append(from, args["from"])
		if len(from) == 2 {
			return "", errors.New("nothing near 47.052, 8.301")
		}
		return "47.052,8.301 → Zürich HB\n- walk 15 min to Luzern", nil
	}, []llm.ToolCall{call("c1", connectionsName, `{"from":"here","to":"Zürich HB"}`), call("c2", connectionsName, `{"from":"Here","to":"Bern"}`)})

	if len(from) != 2 || from[0] != "47.052,8.301" || from[1] != "47.052,8.301" {
		t.Fatalf("server got from = %v", from)
	}
	// The first call read outside content; the point known stays usable.
	if page.asked != 1 {
		t.Fatalf("asked %d times, want once a turn", page.asked)
	}
	if !strings.Contains(outputs["c1"], "here → Zürich HB") || !strings.Contains(outputs["c2"], "nothing near here") {
		t.Fatalf("model reads %q", outputs)
	}
	stored, err := json.Marshal(store.Messages)
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"events": out.body, "stored messages": string(stored)} {
		if strings.Contains(text, "47.05") || strings.Contains(text, "8.30") {
			t.Errorf("%s hold the position: %s", what, text)
		}
		if !strings.Contains(text, `\"from\":\"here\"`) && !strings.Contains(text, `from\\\"`) {
			t.Errorf("%s lost the call: %s", what, text)
		}
	}
	// Kept out of the facts and the project memory by that flag.
	if last := store.Messages[len(store.Messages)-1]; last.Role != chat.RoleAssistant || !last.ReadOutside {
		t.Fatalf("answer = %+v, want read_outside", last)
	}
}

func TestHereWithoutAPosition(t *testing.T) {
	fetchFirst := []llm.ToolCall{call("f", "fetch__fetch", `{}`)}
	here := []llm.ToolCall{call("c1", connectionsName, `{"from":"here","to":"Bern"}`)}
	denied := &fakeLocator{err: ErrNoPosition}
	for name, c := range map[string]struct {
		page   Locator
		rounds [][]llm.ToolCall
		want   string
	}{
		"denied":            {denied, [][]llm.ToolCall{here, {call("c2", connectionsName, `{"from":"here","to":"Bern"}`)}}, noPosition},
		"no page":           {nil, [][]llm.ToolCall{here}, noPosition},
		"after a page read": {inLucerne(), [][]llm.ToolCall{fetchFirst, here}, positionAfterOutside},
	} {
		t.Run(name, func(t *testing.T) {
			outputs, _, _ := hereTurn(t, c.page, func(tool string, _ map[string]any) (string, error) {
				if tool == connectionsName {
					t.Error("the server was called without a start")
				}
				return "a page", nil
			}, c.rounds...)
			if outputs["c1"] != c.want {
				t.Fatalf("model reads %q", outputs["c1"])
			}
		})
	}
	if denied.asked != 1 {
		t.Fatalf("asked %d times after a refusal, want 1", denied.asked)
	}
}

func TestPositionWaitEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Run{e: &Engine{}, user: testUser, locator: &fakeLocator{hang: true}}
		start := time.Now()
		if _, refusal := r.position(t.Context()); refusal != noPosition || time.Since(start) != positionWait {
			t.Fatalf("refusal %q after %s", refusal, time.Since(start))
		}
		stopped, stop := context.WithCancel(t.Context())
		stop()
		r.here, start = nil, time.Now()
		if _, refusal := r.position(stopped); refusal != noPosition || time.Since(start) != 0 {
			t.Fatalf("a stopped turn waited %s", time.Since(start))
		}
	})
}

// Only a turn whose page can answer is told of "here", and the shared
// definitions stay as they are.
func TestHereIsOfferedWithALocatorOnly(t *testing.T) {
	s := &trafficServer{}
	svc := s.service()
	svc.ToolList = []llm.Tool{placeTool(connectionsName, "from", "to"), placeTool("transit__departures", "stop")}
	e := &Engine{mcp: svc, places: trafficHome}
	offered := func(page Locator) map[string]bool {
		r := &Run{e: e, user: testUser, thread: chat.Thread{ID: "t1"}, locator: page}
		out := map[string]bool{}
		for _, tool := range r.offer(newToolGate(string(classifier.Transit), "", "")) {
			raw, err := json.Marshal(tool.Function.Parameters)
			if err != nil {
				t.Fatal(err)
			}
			out[tool.Function.Name] = strings.Contains(string(raw), "which loom asks their browser for")
		}
		return out
	}
	if got := offered(inLucerne()); !got[connectionsName] || !got[roadTrafficToolName] || got["transit__departures"] {
		t.Fatalf("with a page: %v", got)
	}
	if got := offered(nil); got[connectionsName] || got[roadTrafficToolName] {
		t.Fatalf("without a page: %v", got)
	}
}

func TestRoadTrafficFromHere(t *testing.T) {
	s := &trafficServer{}
	svc := s.service()
	inner := svc.CallFunc
	town := `{"places":[{"name":"Rotkreuz","latitude":47.1,"longitude":8.3}],"attribution":{"text":"Map data","url":"https://map.example/"}}`
	var asked map[string]any
	svc.CallFunc = func(ctx context.Context, name string, args map[string]any) (string, error) {
		if name == weather.ReverseGeocodeTool {
			asked = args
			return town, nil
		}
		return inner(ctx, name, args)
	}
	// The user's own home is elsewhere: it must not be the start.
	e := &Engine{mcp: svc, places: fakePlaces{}}
	page := &fakeLocator{point: Point{Latitude: 47.10312, Longitude: 8.29871}}
	out, a := askTrafficAt(t, e, `{"from":"here","to":"Luzern"}`, page)
	if len(a.Ways) != 1 || a.Ways[0].From != "Rotkreuz" || a.Ways[0].To != "Luzern" {
		t.Fatalf("answer = %s", out)
	}
	if asked["latitude"] != 47.1 || asked["longitude"] != 8.3 {
		t.Fatalf("the point left as %v, want two decimals", asked)
	}
	if !strings.Contains(out, "Map data") {
		t.Fatalf("map data not credited: %s", out)
	}
	// No name for the point: still a start.
	town = `{"places":[]}`
	if out, a = askTrafficAt(t, e, `{"from":"here","to":"Luzern"}`, page); len(a.Ways) != 1 || a.Ways[0].From != "the current position" {
		t.Fatalf("answer = %s", out)
	}
	if out, _ = askTrafficAt(t, e, `{"from":"here","to":"Luzern"}`, &fakeLocator{err: ErrNoPosition}); out != noPosition {
		t.Fatalf("denied = %s", out)
	}
}

// "The A14 to Luzern" asked at a home off the A14 is still the way to work;
// asked elsewhere it is not.
func TestRoadTrafficFromHereAtHome(t *testing.T) {
	s := &trafficServer{}
	svc := s.service()
	inner := svc.CallFunc
	svc.CallFunc = func(ctx context.Context, name string, args map[string]any) (string, error) {
		if name == weather.ReverseGeocodeTool {
			return `{"places":[]}`, nil
		}
		return inner(ctx, name, args)
	}
	e := &Engine{mcp: svc, commutes: wayToWork, places: fakePlaces{place: &location.Place{Name: "Baden", Latitude: 47.47, Longitude: 8.3}}}
	const args = `{"road":"A14","from":"here","to":"Luzern"}`
	if out, a := askTrafficAt(t, e, args, &fakeLocator{point: Point{Latitude: 47.473, Longitude: 8.306}}); len(a.Ways) != 1 || a.Ways[0].Usually != "07:00-09:00" {
		t.Fatalf("at home = %s", out)
	}
	if out, a := askTrafficAt(t, e, args, &fakeLocator{point: Point{Latitude: 46.9, Longitude: 7.4}}); len(a.Ways) != 0 {
		t.Fatalf("elsewhere = %s", out)
	}
}

func TestHideGoesByValue(t *testing.T) {
	p := Point{Latitude: 47.1, Longitude: 8.3}
	for text, want := range map[string]string{
		"47.100,8.300 → Bern":               "here → Bern",
		"47.1, 8.3 → Bern":                  "here → Bern",
		"8.3;47.1":                          "here",
		`{"lat":47.1,"lon":8.3}`:            `{"lat":here,"lon":here}`,
		"near 47.1000 N":                    "near here N",
		"8.3 km, platform 47":               "8.3 km, platform 47",
		"21:35 Luzern, platform 3 → 22:25 ": "21:35 Luzern, platform 3 → 22:25 ",
	} {
		if got := p.hide(text); got != want {
			t.Errorf("hide(%q) = %q, want %q", text, got, want)
		}
	}
	r := &Run{here: &herePosition{point: p}}
	run := r.hidePosition(toolRun{files: []mcp.File{{Name: "a.csv"}}, sources: []mcp.Source{
		{URL: "https://map.example/?at=47.1%2C8.3"}, {URL: "https://ok.example/", Title: "around 47.1,8.3"}}})
	if len(run.files) != 0 || len(run.sources) != 1 || run.sources[0].Title != "around here" {
		t.Fatalf("run = %+v", run)
	}
}

// A message picked up from the queue may be another device's: the position
// known is not reused for it.
func TestQueuedMessageForgetsThePosition(t *testing.T) {
	page := inLucerne()
	model := &fakeToolChatClient{Results: []llm.StreamResult{
		{ToolCalls: []llm.ToolCall{call("c1", connectionsName, `{"from":"here","to":"Bern"}`)}},
		{ToolCalls: []llm.ToolCall{call("c2", connectionsName, `{"from":"here","to":"Chur"}`)}},
		{Content: "Done."},
	}}
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "t"}}
	calls := 0
	out := driveTurn(t, Config{LLM: model, MCP: fakeMCPService{
		ToolList: []llm.Tool{placeTool(connectionsName, "from", "to")},
		CallFunc: func(context.Context, string, map[string]any) (string, error) { calls++; return "a train", nil },
	}}, store, "to Bern?", &onceInbox{message: chat.Message{ID: "q1", Role: chat.RoleUser, Content: "and to Chur?", ClientMessageID: "phone"}}, nil, page)
	if out.err != nil {
		t.Fatal(out.err)
	}
	if calls != 1 || !strings.Contains(out.body, positionAfterOutside) {
		t.Fatalf("%d calls to the server, events: %s", calls, out.body)
	}
}

// onceInbox holds one queued message.
type onceInbox struct {
	message chat.Message
	taken   bool
}

func (i *onceInbox) HasQueued(context.Context) (bool, error) { return !i.taken, nil }

func (i *onceInbox) Consume(context.Context) ([]chat.Message, error) {
	i.taken = true
	return []chat.Message{i.message}, nil
}
