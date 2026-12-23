package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/classifier"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/weather"
)

type fakePlaces struct {
	place *location.Place
	err   error
}

func (f fakePlaces) UserPlace(context.Context, auth.User) (*location.Place, error) {
	return f.place, f.err
}

var home = &location.Place{Name: "Baden", Region: "Aargau", Country: "Schweiz", Latitude: 47.47, Longitude: 8.3, Timezone: "Europe/Zurich"}

// weatherServer answers the weather tools: two dry, grey days in Zurich from
// 2026-11-09 00:00, Luzern for a lookup, and records what it was asked.
type weatherServer struct {
	mu      sync.Mutex
	asked   []string
	args    []map[string]any
	callers []string
	// noDays: the forecast comes with its hours only.
	noDays bool
	// wet: rain every hour of every day, no day is good.
	wet bool
}

func (w *weatherServer) service() fakeMCPService {
	return fakeMCPService{
		Available: map[string]bool{weather.ForecastTool: true, weather.GeocodeTool: true},
		Sources:   []mcp.Source{{URL: "https://weather.example/credit", Title: "credit"}},
		CallFunc: func(ctx context.Context, name string, args map[string]any) (string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.asked, w.args = append(w.asked, name), append(w.args, args)
			if p, ok := mcp.PrincipalFrom(ctx); ok && name == weather.ForecastTool {
				w.callers = append(w.callers, p.ID)
			}
			switch name {
			case weather.GeocodeTool:
				return `{"places":[{"name":"Luzern","region":"Luzern","country":"Schweiz","latitude":47.05,"longitude":8.31,"timezone":"Europe/Zurich"}]}`, nil
			case weather.ForecastTool:
				chance := 0
				if w.wet {
					chance = 90
				}
				var hours []string
				for i := range 48 {
					t := time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Hour)
					hours = append(hours, fmt.Sprintf(`{"time":%q,"temperature":%d,"code":3,"precipitationProbability":%d,"sunshineMinutes":0}`,
						t.Format("2006-01-02T15:04"), 4+i%24/3, chance))
				}
				var days []string
				for i := range 7 {
					if w.noDays {
						break
					}
					rain := i % 2 * 5
					if w.wet {
						rain = 5
					}
					days = append(days, fmt.Sprintf(`{"date":"2026-11-%02d","high":%d,"low":2,"code":3,"precipitationSum":%d,`+
						`"precipitationProbability":10,"sunshineHours":%d,"windSpeedMax":%d,"windGustsMax":30,"windDirection":250}`,
						9+i, 8+i, rain, i, 10+i*4))
				}
				return `{"hourly":[` + strings.Join(hours, ",") + `],"daily":[` + strings.Join(days, ",") + `]}`, nil
			}
			return "", errors.New("unknown tool")
		},
	}
}

func outdoorRun(e *Engine, at time.Time) *Run {
	r := offeredRun(e, chat.Thread{ID: "t1"}, newToolGate(string(classifier.Weather), "", ""))
	r.start, r.timezone = at, "Europe/Zurich"
	return r
}

func callOutdoor(t *testing.T, r *Run, args string, reg *webSourceRegistry) string {
	t.Helper()
	out, _, handled := r.executeBuiltInTool(context.Background(),
		llm.ToolCall{ID: "c1", Type: "function", Function: llm.ToolCallFunction{Name: outdoorWindowsToolName, Arguments: args}}, reg)

	if !handled {
		t.Fatal("outdoor_windows not handled")
	}
	return out
}

func answerOf(t *testing.T, out string) outdoorAnswer {
	t.Helper()
	_, body, _ := strings.Cut(out, "{")
	var a outdoorAnswer
	if err := json.Unmarshal([]byte("{"+body), &a); err != nil {
		t.Fatalf("not an answer: %v\n%s", err, out)
	}
	return a
}

var morning = time.Date(2026, 11, 9, 8, 0, 0, 0, mustLoad("Europe/Zurich"))

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// The tool comes with the weather, on weather turns, not on coding ones, and
// never to an account the weather server is closed to.
func TestOutdoorWindowsOffered(t *testing.T) {
	w := &weatherServer{}
	offered := func(e *Engine, category string) bool {
		for _, tool := range e.availableTools(chat.Thread{}, newToolGate(category, "", "")) {
			if tool.Function.Name == outdoorWindowsToolName {
				return true
			}
		}
		return false
	}
	if !offered(&Engine{mcp: w.service()}, string(classifier.Weather)) || offered(&Engine{mcp: w.service()}, string(classifier.Coding)) {
		t.Fatal("offered on the wrong categories")
	}
	if offered(&Engine{mcp: fakeMCPService{}}, string(classifier.Weather)) {
		t.Fatal("offered without the weather")
	}
	closed := w.service()
	closed.Users = map[string][]string{mcp.WeatherServer: {"someone_else"}}
	if offered(&Engine{mcp: closed}, string(classifier.Weather)) {
		t.Fatal("offered to an account the weather is closed to")
	}
}

// Without a place it plans where the user is, and cites the weather's credit.
func TestOutdoorWindowsAtHome(t *testing.T) {
	w := &weatherServer{}
	r := outdoorRun(&Engine{mcp: w.service(), places: fakePlaces{place: home}}, morning)
	out := callOutdoor(t, r, `{"activity":"ride"}`, newWebSourceRegistryAfter(0))
	if !strings.HasPrefix(out, "Source [1]: credit") {
		t.Fatalf("credit not cited: %s", out)
	}
	a := answerOf(t, out)
	if a.Place != "Baden, Aargau, Schweiz" || a.Activity != "ride" || a.Minutes != 120 || a.Date != "2026-11-09" ||
		a.Now != "08:00" || len(a.Windows) == 0 || a.Sunset == "" || a.Guide == "" {
		t.Fatalf("answer = %+v", a)
	}
	for _, win := range a.Windows {
		if win.To > a.Sunset {
			t.Fatalf("window past sunset: %+v", a)
		}
	}
	if len(w.asked) != 1 || w.args[0]["latitude"] != 47.47 || w.args[0]["timezone"] != "Europe/Zurich" {
		t.Fatalf("asked %v %v", w.asked, w.args)
	}
	// The weather is asked as the user, as every MCP call of a turn is.
	if len(w.callers) != 1 || w.callers[0] != testUser.ID {
		t.Fatalf("asked as %v", w.callers)
	}
	if out := callOutdoor(t, outdoorRun(&Engine{mcp: w.service()}, morning), `{"activity":"run"}`, nil); !strings.Contains(out, "No place is known") {
		t.Fatalf("no place = %s", out)
	}
}

// "Wann kann ich heute in Luzern joggen?": a named place is looked up.
func TestOutdoorWindowsElsewhere(t *testing.T) {
	w := &weatherServer{}
	r := outdoorRun(&Engine{mcp: w.service(), places: fakePlaces{place: home}}, morning)
	a := answerOf(t, callOutdoor(t, r, `{"activity":"run","place":"Luzern","country":"ch","minutes":45}`, nil))
	if a.Place != "Luzern, Schweiz" || a.Minutes != 45 {
		t.Fatalf("answer = %+v", a)
	}
	if w.asked[0] != weather.GeocodeTool || w.args[0]["country"] != "CH" || w.args[1]["latitude"] != 47.05 {
		t.Fatalf("asked %v %v", w.asked, w.args)
	}
}

// The week tells the model each day's weekday and whether it is good, the
// days that are not included.
func TestOutdoorWindowsWeek(t *testing.T) {
	w := &weatherServer{}
	r := outdoorRun(&Engine{mcp: w.service(), places: fakePlaces{place: home}}, morning)
	out := callOutdoor(t, r, `{"activity":"run","day":"week"}`, nil)
	a := answerOf(t, out)
	if len(a.Week) != 7 || a.Week[0].Weekday != "Monday" || !a.Week[0].Good || a.Week[3].Weekday != "Thursday" || a.Week[3].Good {
		t.Fatalf("week = %+v", a.Week)
	}
	if !strings.Contains(out, `"good":false`) {
		t.Fatalf("a day that is not good does not say so: %s", out)
	}
	// Without its days the forecast must not read as a week without a good one.
	w.noDays = true
	if out := callOutdoor(t, r, `{"activity":"run","day":"week"}`, nil); !strings.HasPrefix(out, "tool failed") {
		t.Fatalf("no days = %s", out)
	}
}

// The week's days carry a rank only when the best is asked for or none is
// good: with one beside them the model listed the good days out of order.
func TestOutdoorWindowsWeekRank(t *testing.T) {
	for name, tc := range map[string]struct {
		args  string
		wet   bool
		guide string
		rank  bool
	}{
		"good days":     {`{"activity":"run","day":"week"}`, false, outdoorWeekByDate, false},
		"best asked":    {`{"activity":"run","day":"week","best":true}`, false, outdoorWeekBest, true},
		"best, no day":  {`{"activity":"run","best":true}`, false, outdoorWeekBest, true},
		"no good day":   {`{"activity":"run","day":"week"}`, true, outdoorWeekNoneGood, true},
		"best, no good": {`{"activity":"run","day":"week","best":true}`, true, outdoorWeekNoneGood, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := &weatherServer{wet: tc.wet}
			r := outdoorRun(&Engine{mcp: w.service(), places: fakePlaces{place: home}}, morning)
			r.offered[sandboxToolName] = &toolSpec{name: sandboxToolName}
			a := answerOf(t, strings.SplitN(callOutdoor(t, r, tc.args, nil), "\n\n[", 2)[0])
			if len(a.Week) != 7 {
				t.Fatalf("week = %+v", a.Week)
			}
			for i, d := range a.Week {
				if (d.Rank > 0) != tc.rank {
					t.Errorf("%s rank = %d, want one: %v", d.Date, d.Rank, tc.rank)
				}
				if i > 0 && d.Date <= a.Week[i-1].Date {
					t.Errorf("%s comes after %s", d.Date, a.Week[i-1].Date)
				}
			}
			for _, g := range []string{outdoorWeekByDate, outdoorWeekBest, outdoorWeekNoneGood} {
				if strings.Contains(a.Guide, g) != (g == tc.guide) {
					t.Errorf("guide = %s", a.Guide)
				}
			}
			// The chart marks the best day whatever the model is told.
			days := string(r.toolFiles[weather.ChartDays].Data)
			best := 0
			for _, line := range strings.Split(strings.TrimSpace(days), "\n")[1:] {
				if cols := strings.Split(line, ","); cols[len(cols)-2] == "1" {
					best++
				}
			}
			if best != 1 {
				t.Errorf("%d best days in the chart file:\n%s", best, days)
			}
		})
	}
	r := outdoorRun(&Engine{mcp: (&weatherServer{}).service(), places: fakePlaces{place: home}}, morning)
	if a := answerOf(t, callOutdoor(t, r, `{"activity":"run"}`, nil)); strings.Contains(a.Guide, outdoorWeekGuide) {
		t.Fatalf("a day's guide speaks of the week: %s", a.Guide)
	}
}

// With run_python on the turn, the chart files come along and are named.
func TestOutdoorWindowsChartFiles(t *testing.T) {
	w := &weatherServer{}
	r := outdoorRun(&Engine{mcp: w.service(), places: fakePlaces{place: home}}, morning)
	out := callOutdoor(t, r, `{"activity":"run"}`, nil)
	if strings.Contains(out, weather.ChartHours) || strings.Contains(out, "loomcharts") {
		t.Fatalf("files or charts named without run_python: %s", out)
	}
	r.offered[sandboxToolName] = &toolSpec{name: sandboxToolName}
	out = callOutdoor(t, r, `{"activity":"run"}`, nil)
	for _, name := range []string{weather.ChartHours, weather.ChartWindows, weather.ChartDays, weather.ChartLimits} {
		if !strings.Contains(out, name) || r.toolFiles[name].Data == nil {
			t.Fatalf("%s missing: %s", name, out)
		}
	}
	a := answerOf(t, strings.SplitN(out, "\n\n[", 2)[0])
	if !strings.Contains(a.Guide, `loomcharts.outdoor_day("in/outdoor_hours.csv"`) {
		t.Fatalf("day guide = %s", a.Guide)
	}
}
