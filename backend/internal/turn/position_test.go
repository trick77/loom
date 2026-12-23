package turn

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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
			if name := tool.Function.Name; strings.HasPrefix(name, "transit__") && strings.Contains(tool.Function.Description, "never the") != (page != nil) {
				t.Errorf("%s, page %v: description = %q", name, page != nil, tool.Function.Description)
			}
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

// guardTurn runs a turn on a thread with prior messages and returns what the
// model read by call id, and the starts the server got.
func guardTurn(t *testing.T, page Locator, prior []chat.Message, content string, inbox Inbox, rounds ...[]llm.ToolCall) (map[string]string, []string) {
	t.Helper()
	var results []llm.StreamResult
	for _, calls := range rounds {
		results = append(results, llm.StreamResult{ToolCalls: calls})
	}
	model := &fakeToolChatClient{Results: append(results, llm.StreamResult{Content: "Done."})}
	store := &fakeThreadStore{Thread: chat.Thread{ID: "thr_1", UserID: testUser.ID, Title: "t"}, Messages: prior}
	var starts []string
	out := driveTurn(t, Config{LLM: model, MCP: fakeMCPService{
		ToolList: []llm.Tool{placeTool(connectionsName, "from", "to"), placeTool(departuresName, "stop"), placeTool("fetch__fetch")},
		CallFunc: func(_ context.Context, name string, args map[string]any) (string, error) {
			if name != "fetch__fetch" {
				starts = append(starts, stringArg(args, "from")+stringArg(args, "stop"))
			}
			return "a train", nil
		},
	}}, store, content, inbox, nil, page)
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
	return outputs, starts
}

const departuresName = "transit__departures"

func trip(id, from, to string) llm.ToolCall {
	return call(id, connectionsName, `{"from":"`+from+`","to":"`+to+`"}`)
}

func board(id, stop string) llm.ToolCall { return call(id, departuresName, `{"stop":"`+stop+`"}`) }

func TestGuessedStartIsRefusedForHere(t *testing.T) {
	page := inLucerne()
	// Both calls of the round are refused: the model wrote them together.
	outputs, starts := guardTurn(t, page, nil, "when is the next train to zug departing?", nil,
		[]llm.ToolCall{trip("c1", "Rotkreuz", "Zug"), board("c2", "Rotkreuz, Bahnhof")},
		[]llm.ToolCall{trip("c3", "here", "Zug")},
		// A stop on the way, once the start is known.
		[]llm.ToolCall{board("c4", "Ebikon")})
	if !slices.Equal(starts, []string{"47.052,8.301", "Ebikon"}) || page.asked != 1 {
		t.Fatalf("server got %q, asked %d times", starts, page.asked)
	}
	for id, want := range map[string]string{"c1": startNotNamed, "c2": boardNotNamed} {
		if !strings.HasPrefix(outputs[id], want) {
			t.Errorf("%s reads %q", id, outputs[id])
		}
	}
}

func TestNamedStartRuns(t *testing.T) {
	said := func(role chat.Role, text string) []chat.Message {
		return []chat.Message{{ID: "m1", Role: role, Content: text}}
	}
	quoted := []chat.Message{{ID: "m1", Role: chat.RoleUser, Content: "from Rotkreuz", ReadOutside: true}}
	page := inLucerne()
	for name, c := range map[string]struct {
		prior   []chat.Message
		content string
		call    llm.ToolCall
		page    Locator
		runs    bool
	}{
		"this message":        {nil, "from zurich to Bern", trip("c1", "Zürich HB", "Bern"), page, true},
		"without from":        {nil, "Bern to Zug", trip("c1", "Bern", "Zug"), page, true},
		"no preposition":      {nil, "departures Olten please", board("c1", "Olten"), page, true},
		"both in one town":    {nil, "from Zürich to Zürich Flughafen", trip("c1", "Zürich HB", "Zürich Flughafen"), page, true},
		"earlier message":     {said(chat.RoleUser, "I am in Rotkreuz"), "to Zug?", trip("c1", "Rotkreuz", "Zug"), page, true},
		"earlier trip":        {said(chat.RoleUser, "Bern to Zug"), "and tomorrow?", trip("c1", "Bern", "Zug"), page, true},
		"short name":          {nil, "von Au nach Bern", trip("c1", "Au", "Bern"), page, true},
		"the town Zug":        {nil, "der nächste Zug von Zug nach Bern", trip("c1", "Zug, Bahnhof", "Bern"), page, true},
		"arrivals":            {nil, "when does the train from Bern get in?", call("c1", departuresName, `{"stop":"Rotkreuz","arrivals":true}`), page, true},
		"no page to be asked": {nil, "to Zug?", trip("c1", "Rotkreuz", "Zug"), nil, true},
		"earlier destination": {said(chat.RoleUser, "next train to Rotkreuz?"), "and to Zug?", trip("c1", "Rotkreuz", "Zug"), page, false},
		"loom said it":        {said(chat.RoleAssistant, "From Rotkreuz at 9"), "to Zug?", trip("c1", "Rotkreuz", "Zug"), page, false},
		"a quote said it":     {quoted, "to Zug?", trip("c1", "Rotkreuz", "Zug"), page, false},
		"only the end named":  {nil, "to Zürich HB", trip("c1", "Zürich Oerlikon", "Zürich HB"), page, false},
		"board of the end":    {nil, "next train to Olten?", board("c1", "Olten"), page, false},
		"Zug is a train":      {nil, "ab Bern der nächste Zug nach Basel?", trip("c1", "Zug", "Basel"), page, false},
	} {
		t.Run(name, func(t *testing.T) {
			outputs, starts := guardTurn(t, c.page, c.prior, c.content, nil, []llm.ToolCall{c.call})
			if got := len(starts) == 1; got != c.runs {
				t.Fatalf("ran = %v, the model reads %q", got, outputs["c1"])
			}
		})
	}
}

// One start named or repeated says nothing of another.
func TestEachStartIsCheckedOnItsOwn(t *testing.T) {
	_, starts := guardTurn(t, inLucerne(), nil, "from Bern home, and then to Basel", nil,
		[]llm.ToolCall{trip("c1", "Bern", "Rotkreuz"), trip("c2", "Rotkreuz", "Basel")},
		[]llm.ToolCall{board("c3", "Cham")},
		[]llm.ToolCall{board("c4", "Rotkreuz, Bahnhof")})
	if !slices.Equal(starts, []string{"Bern", "Rotkreuz, Bahnhof"}) {
		t.Fatalf("server got %q", starts)
	}
}

// Told that the position is not asked for, the model falls back to the home.
func TestGuessIsRefusedAgainAfterOutside(t *testing.T) {
	guess := trip("c3", "Rotkreuz", "Zug")
	outputs, starts := guardTurn(t, inLucerne(), nil, "to Zug?", nil,
		[]llm.ToolCall{trip("c1", "Rotkreuz", "Zug"), call("f", "fetch__fetch", `{}`)},
		[]llm.ToolCall{trip("c2", "here", "Zug")}, []llm.ToolCall{guess}, []llm.ToolCall{trip("c4", "here", "Zug")},
		[]llm.ToolCall{trip("c5", "Rotkreuz", "Zug")})
	if !strings.HasPrefix(outputs["c3"], positionAfterOutside) || !slices.Equal(starts, []string{"Rotkreuz"}) {
		t.Fatalf("server got %q, the model reads %q", starts, outputs["c3"])
	}
}

func TestRepeatedStartRuns(t *testing.T) {
	_, starts := guardTurn(t, inLucerne(), nil, "from home to Zug", nil,
		[]llm.ToolCall{trip("c1", "Rotkreuz", "Zug")}, []llm.ToolCall{trip("c2", "Rotkreuz", "Zug")})
	if !slices.Equal(starts, []string{"Rotkreuz"}) {
		t.Fatalf("server got %q", starts)
	}
}

func TestGuessedStartWithoutAPosition(t *testing.T) {
	denied := &fakeLocator{err: ErrNoPosition}
	outputs, starts := guardTurn(t, denied, nil, "to Zug?", nil,
		[]llm.ToolCall{trip("c1", "Rotkreuz", "Zug")}, []llm.ToolCall{trip("c2", "here", "Zug")}, []llm.ToolCall{trip("c3", "Rotkreuz", "Zug")})
	if len(starts) != 0 || !strings.HasPrefix(outputs["c3"], noPosition) {
		t.Fatalf("server got %q, the model reads %q", starts, outputs["c3"])
	}
	outputs, starts = guardTurn(t, inLucerne(), nil, "to Zug?", nil,
		[]llm.ToolCall{call("f", "fetch__fetch", `{}`)}, []llm.ToolCall{trip("c1", "Rotkreuz", "Zug")})
	if len(starts) != 0 || !strings.HasPrefix(outputs["c1"], positionAfterOutside) {
		t.Fatalf("server got %q, the model reads %q", starts, outputs["c1"])
	}
}

// A board takes no position: "here" must not reach the server as a name.
func TestBoardRefusesHere(t *testing.T) {
	outputs, starts := guardTurn(t, inLucerne(), nil, "next trains from here?", nil, []llm.ToolCall{board("c1", "here")}, []llm.ToolCall{board("c2", "Here")})
	if len(starts) != 0 || outputs["c2"] != boardNotHere {
		t.Fatalf("server got %q, the model reads %q", starts, outputs["c2"])
	}
}

func TestQueuedMessageGuardsItsOwnStart(t *testing.T) {
	inbox := &onceInbox{message: chat.Message{ID: "q1", Role: chat.RoleUser, Content: "and from Baar?", ClientMessageID: "phone"}}
	outputs, starts := guardTurn(t, inLucerne(), nil, "Bern to Zug", inbox,
		[]llm.ToolCall{trip("c1", "Bern", "Zug")}, []llm.ToolCall{trip("c2", "Rotkreuz", "Zug")}, []llm.ToolCall{trip("c3", "Baar", "Zug")})
	if !slices.Equal(starts, []string{"Bern", "Baar"}) {
		t.Fatalf("server got %q, the model reads %q", starts, outputs)
	}
}
