package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/trick77/loom/internal/sidecar"
	"github.com/trick77/loom/internal/ttlcache"
	"github.com/trick77/toolkit/mcpserver"
)

// The transit contract (docs/transit.md). loom keeps its own copy of the names
// (mcp.TransitServer, …); the tests hold the two together.
const (
	serverName      = "transit"
	connectionsTool = "connections"
	departuresTool  = "departures"

	defaultConnections = 4
	maxConnections     = 6
	defaultDepartures  = 10
	maxDepartures      = 30
	// maxQueryRunes bounds a place name.
	maxQueryRunes = 120
	// maxOthers bounds the other matches told beside a guess.
	maxOthers = 4
	// placeLimit and liveLimit bound the caches' entries. An expired one stays
	// until its cache is full: a live answer is large and soon stale, so few.
	placeLimit = 1024
	liveLimit  = 64
	// liveTTL is how long a real-time answer stands: the feed behind it is
	// renewed every 30 seconds.
	liveTTL = 30 * time.Second
	// placeTTL keeps a place lookup: stops do not move.
	placeTTL = 7 * 24 * time.Hour
)

// languages are the timetable's; notices come in German at least.
var languages = []string{"de", "fr", "it", "en"}

const fallbackLanguage = "de"

// transit is the tools' state: the planner and its caches.
type transit struct {
	planner *ojp
	zone    *time.Location
	now     func() time.Time
	places  *ttlcache.Cache[[]place]
	trips   *ttlcache.Cache[tripAnswer]
	boards  *ttlcache.Cache[boardAnswer]
}

// newServer mounts kit's health probes and, behind the bearer token, the
// transit tools at /mcp.
func newServer(cfg config, client *http.Client, version string, now func() time.Time) http.Handler {
	api := http.NewServeMux()
	api.Handle("/mcp", mcpserver.New(mcpServer(cfg, client, version, now)))
	return sidecar.Handler(cfg.token, api)
}

// mcpServer is the transit server; without the planner's key it has no tool.
func mcpServer(cfg config, client *http.Client, version string, now func() time.Time) mcpserver.Server {
	srv := mcpserver.Server{Name: serverName, Version: version}
	if cfg.ojpKey == "" {
		return srv
	}
	t := &transit{
		planner: newOJP(cfg, client, sidecar.UserAgent("loom-transit", version), now),
		zone:    cfg.zone,
		now:     now,
		places:  ttlcache.New[[]place](now, placeLimit),
		trips:   ttlcache.New[tripAnswer](now, liveLimit),
		boards:  ttlcache.New[boardAnswer](now, liveLimit),
	}
	timeArg := map[string]any{"type": "string",
		"description": "Swiss local time, YYYY-MM-DDTHH:MM, or HH:MM for today. Leave out for now."}
	languageArg := map[string]any{"type": "string", "enum": languages,
		"description": "The language of the user's conversation, for disruption notices; de for any other."}
	srv.Tools = []mcpserver.Tool{{
		Name:  connectionsTool,
		Title: "Public transport connections",
		Description: "Swiss public transport connections (train, tram, bus, boat, cable car) between two places, in real time: " +
			"departure and arrival, delays, platforms and platform changes, lines, transfers, walks, cancellations, and the " +
			"disruption notices that apply to them. Covers Switzerland and stations just across the border. No fares.",
		Schema: mcpserver.ObjectSchema(map[string]any{
			"from": map[string]any{"type": "string", "description": "Start: a stop (Zürich HB), an address with its town, a place of interest, or latitude,longitude."},
			"to":   map[string]any{"type": "string", "description": "Destination, like from."},
			"time": timeArg,
			"arrive_by": map[string]any{"type": "boolean",
				"description": "true when time is the latest arrival, not the departure."},
			"language": languageArg,
			"max_results": map[string]any{"type": "integer", "minimum": 1, "maximum": maxConnections,
				"description": fmt.Sprintf("How many connections, default %d.", defaultConnections)},
		}, "from", "to"),
		ReadOnly:  true,
		OpenWorld: true,
		Run:       t.runConnections,
	}, {
		Name:  departuresTool,
		Title: "Departure board",
		Description: "The departures or arrivals at a Swiss public transport stop, in real time: line, direction, delay, platform, " +
			"cancellations, and the disruption notices that apply to them. For a way from A to B use " + connectionsTool + ".",
		Schema: mcpserver.ObjectSchema(map[string]any{
			"stop":     map[string]any{"type": "string", "description": "The stop's name, e.g. Bern or Baden, Bahnhof West."},
			"time":     timeArg,
			"arrivals": map[string]any{"type": "boolean", "description": "true for arrivals instead of departures."},
			"language": languageArg,
			"max_results": map[string]any{"type": "integer", "minimum": 1, "maximum": maxDepartures,
				"description": fmt.Sprintf("How many entries, default %d.", defaultDepartures)},
		}, "stop"),
		ReadOnly:  true,
		OpenWorld: true,
		Run:       t.runDepartures,
	}}
	return srv
}

func after(d time.Duration) func(time.Time) time.Time {
	return func(now time.Time) time.Time { return now.Add(d) }
}

// connectionsArgs reads max_results as a number: some models send 4.0 for 4.
type connectionsArgs struct {
	From       string  `json:"from"`
	To         string  `json:"to"`
	Time       string  `json:"time"`
	ArriveBy   bool    `json:"arrive_by"`
	Language   string  `json:"language"`
	MaxResults float64 `json:"max_results"`
}

func (t *transit) runConnections(ctx context.Context, raw json.RawMessage) mcpserver.Result {
	var args connectionsArgs
	if err := mcpserver.DecodeArgs(raw, &args); err != nil {
		return mcpserver.ErrorResult("invalid arguments: " + err.Error())
	}
	n, err := count(args.MaxResults, defaultConnections, maxConnections)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	at, err := t.when(args.Time)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	lang := languageOf(args.Language)
	from, err := t.find(ctx, "from", args.From, lang, false)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	to, err := t.find(ctx, "to", args.To, lang, false)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	if from.key() == to.key() {
		return mcpserver.ErrorResult(fmt.Sprintf("from and to are the same place: %s", from.name))
	}
	key := fmt.Sprintf("%s|%s|%s|%v|%d|%s", from.key(), to.key(), stamp(at), args.ArriveBy, n, lang)
	answer, err := t.trips.Get(ctx, key, after(liveTTL), func(ctx context.Context) (tripAnswer, error) {
		return t.planner.trips(ctx, from.place, to.place, at, args.ArriveBy, n, lang)
	})
	if errors.Is(err, errNotFound) {
		return mcpserver.Result{Text: fmt.Sprintf("No connection from %s to %s: %v.\n%s", from.name, to.name, err, matchNotes(from, to)),
			Sources: []mcpserver.Source{}}
	}
	if err != nil {
		return mcpserver.ErrorResult("connection search failed: " + err.Error())
	}
	return t.renderTrips(from, to, at, args.ArriveBy, lang, answer)
}

type departuresArgs struct {
	Stop       string  `json:"stop"`
	Time       string  `json:"time"`
	Arrivals   bool    `json:"arrivals"`
	Language   string  `json:"language"`
	MaxResults float64 `json:"max_results"`
}

func (t *transit) runDepartures(ctx context.Context, raw json.RawMessage) mcpserver.Result {
	var args departuresArgs
	if err := mcpserver.DecodeArgs(raw, &args); err != nil {
		return mcpserver.ErrorResult("invalid arguments: " + err.Error())
	}
	n, err := count(args.MaxResults, defaultDepartures, maxDepartures)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	at, err := t.when(args.Time)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	lang := languageOf(args.Language)
	stop, err := t.find(ctx, "stop", args.Stop, lang, true)
	if err != nil {
		return mcpserver.ErrorResult(err.Error())
	}
	key := fmt.Sprintf("%s|%s|%v|%d|%s", stop.key(), stamp(at), args.Arrivals, n, lang)
	answer, err := t.boards.Get(ctx, key, after(liveTTL), func(ctx context.Context) (boardAnswer, error) {
		return t.planner.board(ctx, stop.place, at, args.Arrivals, n, lang)
	})
	if errors.Is(err, errNotFound) {
		return mcpserver.Result{Text: fmt.Sprintf("No service at %s: %v.\n%s", stop.name, err, matchNotes(stop)), Sources: []mcpserver.Source{}}
	}
	if err != nil {
		return mcpserver.ErrorResult("departure board failed: " + err.Error())
	}
	return t.renderBoard(stop, at, args.Arrivals, lang, answer)
}

// count is a max_results within the contract; more than the cap is lowered
// to it.
func count(v float64, fallback, most int) (int, error) {
	switch {
	case v == 0:
		return fallback, nil
	case v < 0 || v != math.Trunc(v):
		return 0, fmt.Errorf("max_results must be a whole number between 1 and %d", most)
	}
	return int(min(v, float64(most))), nil
}

func languageOf(raw string) string {
	base, _, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(raw)), "_", "-"), "-")
	if slices.Contains(languages, base) {
		return base
	}
	return fallbackLanguage
}

// when reads a time argument on the Swiss clock; a stamp with an offset is
// taken at its word. Now, and every time, counts by the minute.
func (t *transit) when(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	now := t.now().In(t.zone)
	if raw == "" || strings.EqualFold(raw, "now") {
		return now.Truncate(time.Minute), nil
	}
	if at, err := time.Parse(time.RFC3339, raw); err == nil {
		return at.In(t.zone).Truncate(time.Minute), nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05"} {
		if at, err := time.ParseInLocation(layout, raw, t.zone); err == nil {
			return at.Truncate(time.Minute), nil
		}
	}
	if clock, err := time.Parse("15:04", raw); err == nil {
		return time.Date(now.Year(), now.Month(), now.Day(), clock.Hour(), clock.Minute(), 0, 0, t.zone), nil
	}
	return time.Time{}, errors.New("time must be YYYY-MM-DDTHH:MM or HH:MM, Swiss local time")
}

// match is the place a name was taken for.
type match struct {
	place
	query string
	// others are the next best names when the query is none of them exactly:
	// the model can tell a wrong guess and ask again.
	others []string
}

var (
	pointPattern = regexp.MustCompile(`^(-?\d{1,2}(?:\.\d+)?)\s*[,;]\s*(-?\d{1,3}(?:\.\d+)?)$`)
	digitPattern = regexp.MustCompile(`\d`)
	// postcodePattern is a town behind its postcode. No stop's name holds one,
	// and the planner does not tell two towns of a name apart by it.
	postcodePattern = regexp.MustCompile(`^(?:CH-)?\d{4} (\D+)$`)
)

// settle is the place a name means beyond a guess: the one of that name to the
// letter, with any namesake in another town beside it; else the best match if
// it has the same words in another order ("Verkehrshaus Luzern" is the stop
// Luzern Verkehrshaus), with the next ones, since "Bahnhof Bern" is a bus stop.
func settle(name, query string, found []place) (match, bool) {
	if i := slices.IndexFunc(found, func(p place) bool { return strings.EqualFold(p.name, name) }); i >= 0 {
		m := match{place: found[i], query: query}
		for _, p := range found {
			if strings.EqualFold(p.name, name) {
				m.add(p)
			}
		}
		return m, true
	}
	if slices.Equal(words(found[0].name), words(name)) {
		return guess(query, [][]place{found}), true
	}
	return match{}, false
}

// add names another match, by its town where it shares the chosen one's name.
func (m *match) add(p place) {
	name := p.name
	if name == m.name {
		name = p.full
	}
	if len(m.others) < maxOthers && name != "" && name != m.name && name != m.full && !slices.Contains(m.others, name) {
		m.others = append(m.others, name)
	}
}

func words(s string) []string {
	out := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	slices.Sort(out)
	return out
}

// find is the place a name means. A name with a number reads as an address
// first: among stops alone its street would match a stop in another town. Only
// an exact name settles it; else the other kind is looked up too, so a wrong
// guess is told with the right place beside it.
func (t *transit) find(ctx context.Context, arg, query, lang string, stopsOnly bool) (match, error) {
	query = strings.Join(strings.Fields(query), " ")
	if query == "" || len([]rune(query)) > maxQueryRunes {
		return match{}, fmt.Errorf("%s is required, at most %d characters", arg, maxQueryRunes)
	}
	if m := pointPattern.FindStringSubmatch(query); m != nil {
		lat, errLat := strconv.ParseFloat(m[1], 64)
		lon, errLon := strconv.ParseFloat(m[2], 64)
		if errLat != nil || errLon != nil || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
			return match{}, fmt.Errorf("%s is no valid latitude,longitude", arg)
		}
		return match{place: place{name: query, lat: lat, lon: lon}, query: query}, nil
	}
	stops, anywhere := []string{"stop"}, []string{"address", "poi"}
	if m, ok, err := t.station(ctx, query, lang, stops, stopsOnly); err != nil {
		return match{}, fmt.Errorf("looking up %q failed: %w", query, err)
	} else if ok {
		return m, nil
	}
	rounds := [][]string{stops, anywhere}
	name, town := query, postcodePattern.FindStringSubmatch(query)
	switch {
	case stopsOnly:
		rounds = rounds[:1]
	case town != nil:
	case digitPattern.MatchString(query):
		rounds = [][]string{anywhere, stops}
	}
	if town != nil {
		name = town[1]
	}
	var hits [][]place
	for _, types := range rounds {
		found, err := t.lookup(ctx, query, lang, types)
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			if len(hits) > 0 {
				break // the first kind's match stands
			}
			return match{}, fmt.Errorf("looking up %q failed: %w", query, err)
		}
		if m, ok := settle(name, query, found); ok {
			return m, nil
		}
		hits = append(hits, found)
		if town != nil {
			break // the addresses of a bare town are any of its streets
		}
	}
	if len(hits) == 0 {
		return match{}, fmt.Errorf("no place found for %s %q; try the stop's or the town's name", arg, query)
	}
	return guess(query, hits), nil
}

// lookup asks the planner for the places of a name, or the cache.
func (t *transit) lookup(ctx context.Context, name, lang string, types []string) ([]place, error) {
	return t.places.Get(ctx, strings.ToLower(name)+"|"+lang+"|"+types[0], after(placeTTL), func(ctx context.Context) ([]place, error) {
		return t.planner.places(ctx, name, lang, types)
	})
}

// station is the railway station a name like "Bern HB" asks for. The planner
// knows HB in Zürich only and takes it for letters elsewhere (Bern HB: Muri b.
// Bern, Hübeliweg), and "Bern Bahnhof" for the bus stop outside; it calls a
// town's main station by the town alone. A stop of exactly the name comes
// first ("Zürich HB", "Sursee, Bahnhof"), and a board keeps the bus stop: no
// walk leads from there to the trains, and either may be meant. false leaves
// the name to the usual lookup.
func (t *transit) station(ctx context.Context, query, lang string, stops []string, board bool) (match, bool, error) {
	town := stationTown(query)
	if town == "" {
		return match{}, false, nil
	}
	// A failed lookup is no missing stop: the name may be one to the letter.
	own, err := t.lookup(ctx, query, lang, stops)
	if err != nil && !errors.Is(err, errNotFound) {
		return match{}, false, err
	}
	if slices.ContainsFunc(own, func(p place) bool { return strings.EqualFold(p.name, query) }) {
		return match{}, false, nil
	}
	found, err := t.lookup(ctx, town, lang, stops)
	if errors.Is(err, errNotFound) {
		return match{}, false, nil
	}
	if err != nil {
		return match{}, false, err
	}
	m, ok := settle(town, query, found)
	if !ok {
		// "Basel SBB", "Reinach AG"; a bus stop in the town has a comma.
		rest, in := strings.CutPrefix(strings.ToLower(found[0].name), strings.ToLower(town)+" ")
		if !in || strings.Contains(rest, ",") {
			return match{}, false, nil
		}
		m = guess(query, [][]place{found})
	}
	// The one not taken is told first, should it be the one meant.
	if len(own) > 0 && slices.Equal(words(own[0].name), words(query)) {
		taken, other := m.place, own[0]
		if board {
			taken, other = other, taken
		}
		both := match{place: taken, query: query}
		both.add(other)
		for _, name := range m.others {
			if len(both.others) < maxOthers && !slices.Contains(both.others, name) && name != taken.name {
				both.others = append(both.others, name)
			}
		}
		m = both
	}
	return m, true, nil
}

var (
	stationAfter  = regexp.MustCompile(`(?i)^(\D+?),?\s+(?:hb|hbf|bhf|(?:haupt)?bahnhof|(?:(?:main|central|train|railway) )?station|gare|stazione)$`)
	stationBefore = regexp.MustCompile(`(?i)^(?:gare d['’]|(?:(?:haupt)?bahnhof|gare(?: de)?|stazione(?: di)?)\s+)(\D+)$`)
)

// stationTown is the town of a name that says it means the station, "" for
// any other. A number makes it an address or a postcode.
func stationTown(query string) string {
	for _, p := range []*regexp.Regexp{stationAfter, stationBefore} {
		if m := p.FindStringSubmatch(query); m != nil {
			return m[1]
		}
	}
	return ""
}

// guess is the first kind's best match, with the next ones of each kind in
// turn beside it.
func guess(query string, hits [][]place) match {
	m := match{place: hits[0][0], query: query}
	longest := 0
	for _, found := range hits {
		longest = max(longest, len(found))
	}
	for i := range longest {
		for _, found := range hits {
			if i < len(found) {
				m.add(found[i])
			}
		}
	}
	return m
}
