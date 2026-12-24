package turn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/loom/internal/geo"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/loom/internal/weather"
	"github.com/trick77/ship/kit/logging"
)

// herePlace is what the model writes for where the user is now. The point
// itself never reaches it: loom puts it into the call to the server only, so
// neither the prompt, the stored trace nor a log ever holds it.
const herePlace = "here"

// positionWait bounds one ask: the browser's own prompt waits for the user.
const positionWait = 45 * time.Second

// Point is where the user's browser says they are.
type Point struct{ Latitude, Longitude float64 }

// Locator asks the page that sent a message for the browser's position. nil
// for a turn no page can answer (a schedule's run, a browser without it).
type Locator interface {
	// Position asks the page that sent sendID; it returns ErrNoPosition when
	// the user or the browser refuses.
	Position(ctx context.Context, sendID string) (Point, error)
}

// ErrNoPosition is the page saying that it has no position.
var ErrNoPosition = errors.New("no position")

// herePosition is the turn's one ask, answered or not. It lives in the Run
// and goes with it: a position is a start for this turn, never a place loom
// keeps (location.Located is another matter, set by a click).
type herePosition struct {
	point Point
	err   error
	// town is the point's town, looked up once for road_traffic; credit is
	// the map data its name came from.
	town   *location.Place
	credit []mcp.Source
}

const (
	noPosition = "The user's position is not available. Ask them where they start from; do not assume their home or any other place."
	// positionAfterOutside: a page must not be what asks for the position.
	positionAfterOutside = "The user's position is not asked for in a turn that already read content from other tools. Ask the user where they start from; do not assume their home."
)

func isHere(name string) bool { return strings.EqualFold(strings.TrimSpace(name), herePlace) }

// position is where the user is, asked once a turn; the text is what to tell
// the model when it is not known. Call it before a tool's own timeout starts:
// the user may take a while to answer the browser.
func (t *Run) position(ctx context.Context) (Point, string) {
	if t.here == nil {
		if t.locator == nil {
			return Point{}, noPosition
		}
		if t.readOutside || t.ideasRead {
			t.tripStart.rearm()
			return Point{}, positionAfterOutside
		}
		askCtx, cancel := context.WithTimeout(ctx, positionWait)
		defer cancel()
		p, err := t.locator.Position(askCtx, t.sendID)
		t.here = &herePosition{point: Point{Latitude: geo.Fine(p.Latitude), Longitude: geo.Fine(p.Longitude)}, err: err}
		if err != nil {
			slog.Info("no position from the browser", "thread_id", t.thread.ID, logging.Err(err))
			t.tripStart.rearm()
		}
	}
	if t.here.err != nil {
		return Point{}, noPosition
	}
	return t.here.point, ""
}

// hereArgs are the arguments of an MCP call that say here, with the point in
// its place; nil when none does. The text refuses the call.
func (t *Run) hereArgs(ctx context.Context, call llm.ToolCall) (map[string]any, string) {
	names := t.e.toolPolicy(call.Function.Name).positionArgs
	if len(names) == 0 {
		return nil, ""
	}
	args, err := parseToolArguments(call.Function.Arguments)
	if err != nil {
		return nil, "" // the call itself reports it
	}
	var filled map[string]any
	for _, name := range names {
		if !isHere(stringArg(args, name)) {
			continue
		}
		p, refusal := t.position(ctx)
		if refusal != "" {
			return nil, refusal
		}
		if filled == nil {
			filled = map[string]any{}
		}
		filled[name] = p.String()
	}
	return filled, ""
}

// String is the point as the transit contract takes it, "latitude,longitude".
func (p Point) String() string { return fmt.Sprintf("%.3f,%.3f", p.Latitude, p.Longitude) }

// hidePosition takes the point back out of what a server answered: its text,
// sources and error may name the start by it, and all go to the model, the
// page and the database. A source linking to the point is dropped, and so are
// files: the contract has none (docs/transit.md), and they cannot be read
// through here.
func (t *Run) hidePosition(run toolRun) toolRun {
	p := t.here.point
	run.output = p.hide(run.output)
	if run.err != nil {
		if text := run.err.Error(); p.hide(text) != text {
			run.err = errors.New(p.hide(text))
		}
	}
	run.files, run.images, run.documents = nil, nil, nil
	var sources []mcp.Source
	for _, s := range run.sources {
		link := s.URL
		if plain, err := url.QueryUnescape(link); err == nil {
			link = plain
		}
		if p.hide(link) != link {
			continue
		}
		s.Title, s.Label, s.Snippet = p.hide(s.Title), p.hide(s.Label), p.hide(s.Snippet)
		sources = append(sources, s)
	}
	run.sources = sources
	return run
}

var numberPattern = regexp.MustCompile(`-?\d+(?:\.\d+)?`)

// pairGap is how far apart a point's two numbers may stand: `,"longitude":`.
const pairGap = 20

// hide replaces the point in text by herePlace. By value, not by spelling: a
// server that parses 47.100 writes 47.1. A number with fewer than three
// decimals counts only beside its other half, since "8.3" alone may be
// anything.
func (p Point) hide(text string) string {
	const lat, lon = 1, 2
	spans := numberPattern.FindAllStringIndex(text, -1)
	kinds := make([]int, len(spans))
	for i, s := range spans {
		v, err := strconv.ParseFloat(text[s[0]:s[1]], 64)
		switch {
		case err != nil:
		case geo.Fine(v) == p.Latitude:
			kinds[i] = lat
		case geo.Fine(v) == p.Longitude:
			kinds[i] = lon
		}
	}
	paired := func(i, j int) bool {
		return i >= 0 && j < len(spans) && kinds[i]+kinds[j] == lat+lon && kinds[i]*kinds[j] != 0 && spans[j][0]-spans[i][1] <= pairGap
	}
	var b strings.Builder
	end := 0
	for i, s := range spans {
		_, decimals, _ := strings.Cut(text[s[0]:s[1]], ".")
		if kinds[i] == 0 || (len(decimals) < 3 && !paired(i-1, i) && !paired(i, i+1)) {
			continue
		}
		between := text[end:s[0]]
		// "47.052, 8.301" is one place, not two.
		if end == 0 || !paired(i-1, i) || strings.Trim(between, ",; ") != "" {
			b.WriteString(between + herePlace)
		}
		end = s[1]
	}
	return b.String() + text[end:]
}

// hereTown is the town the user is in, for a tool that thinks in towns: the
// point leaves loom as coarse as the start page's, and nothing is saved. A
// point without a name still serves as a start.
func (t *Run) hereTown(ctx context.Context) (*location.Place, string) {
	p, refusal := t.position(ctx)
	if refusal != "" {
		return nil, refusal
	}
	if t.here.town == nil {
		lat, lon := geo.Coarse(p.Latitude), geo.Coarse(p.Longitude)
		town, credit, err := weather.Locate(ctx, t.e.mcp, lat, lon, weather.Language(t.user.ResponseLanguage))
		if err != nil || town == nil {
			slog.Info("the position's town could not be named", "thread_id", t.thread.ID)
			town = &location.Place{Name: "the current position", Latitude: lat, Longitude: lon}
		} else if credit.URL != "" {
			t.here.credit = []mcp.Source{{URL: credit.URL, Title: credit.Text}}
		}
		t.here.town = town
	}
	return t.here.town, ""
}

// hereNote ends the description of each argument that takes herePlace.
const hereNote = ` Or "` + herePlace + `": where the user is right now, which loom asks their browser for. When the user names no start, ` +
	`the start is "` + herePlace + `": never the home their memory names, and do not ask first. A place named in the conversation wins.`

// The start rule, said by the tool itself: at the end of an argument alone
// the model passed over it. boardNote is for a tool that takes no position.
const (
	startNote = ` When the user names no start, from is "` + herePlace + `", never the home their memory names.`
	boardNote = ` When the user names a destination but no stop to leave from, use the connections tool from "` + herePlace + `" instead; never the stop of the home their memory names.`
)

// withHere is a tool that says where a trip starts, and whose position
// arguments say they take herePlace. The shared definition is not written.
func withHere(tool llm.Tool, policy *toolSpec) llm.Tool {
	names := policy.positionArgs
	switch {
	case policy.startArg != "" && len(names) > 0:
		tool.Function.Description += startNote
	case policy.startArg != "":
		tool.Function.Description += boardNote
	}
	if len(names) == 0 {
		return tool
	}
	props, ok := tool.Function.Parameters["properties"].(map[string]any)
	if !ok {
		return tool
	}
	props = maps.Clone(props)
	for _, name := range names {
		prop, ok := props[name].(map[string]any)
		if !ok {
			continue
		}
		prop = maps.Clone(prop)
		description, _ := prop["description"].(string)
		prop["description"] = strings.TrimSpace(description + hereNote)
		props[name] = prop
	}
	params := maps.Clone(tool.Function.Parameters)
	params["properties"] = props
	tool.Function.Parameters = params
	return tool
}
