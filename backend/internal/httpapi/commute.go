package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/commute"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/location"
	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/loom/internal/weather"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
)

// CommuteLLM reads the way to work from the user's facts; *llm.Client is one.
type CommuteLLM interface {
	ResolveUserCommute(ctx context.Context, facts []llm.FactInput) (*llm.UserCommute, error)
}

const (
	// commutePoll is how often a way driven soon or now is read.
	commutePoll = 2 * time.Minute
	// commuteIdle is how often it is read otherwise, to learn what is usual.
	// Below 5 minutes: the traffic sidecar then pulls changes only.
	commuteIdle = 4 * time.Minute
	// commuteStale is how long a reading stands when the next ones fail.
	commuteStale = 10 * time.Minute
	// commutePushes is the most one way sends.
	commutePushes = 2
	// commuteReadTimeout bounds one reading.
	commuteReadTimeout = 45 * time.Second
	// commutePushTTL: traffic older than this is no news to a phone that was
	// off.
	commutePushTTL = 20 * time.Minute
)

// commuteZone is the clock ways are driven by.
var commuteZone = sync.OnceValue(func() *time.Location {
	loc, err := time.LoadLocation(commute.Zone)
	if err != nil {
		return time.UTC
	}
	return loc
})

// commuteOn reports whether ways to work can be read and watched: the store,
// the model, the place lookup and the traffic server.
func (s *server) commuteOn() bool {
	return s.commutes != nil && s.commuteLLM != nil && s.mcp != nil && s.mcp.HasTool(weather.GeocodeTool) && commute.On(s.mcp)
}

// resolveCommute reads the user's way to work from their memory when the facts
// changed since the last time, like resolveLocation. One that fails is tried
// again at the next visit or sweep.
func (s *server) resolveCommute(ctx context.Context, user auth.User) error {
	if !s.commuteOn() || s.thread == nil {
		return nil
	}
	release, ok := s.inflight.tryAcquire("commute:" + user.ID)
	if !ok {
		return nil
	}
	defer release()
	facts, err := s.thread.ListActiveUserFacts(ctx, user.ID)
	if err != nil {
		return err
	}
	hash := location.HashFacts(facts)
	_, kept, err := s.commutes.Get(ctx, user.ID)
	if err != nil || kept == hash {
		return err
	}
	if len(facts) == 0 {
		return s.commutes.Save(ctx, user.ID, hash, commute.Commute{})
	}
	ctx, cancel := context.WithTimeout(ctx, locationTimeout)
	defer cancel()
	inference := llm.InferenceMetadata{UserID: user.ID, Username: user.Username, Purpose: "user_commute", Round: 1}
	read, err := s.commuteLLM.ResolveUserCommute(llm.WithInferenceMetadata(ctx, inference), factInputs(facts, userZone(user)))
	if err != nil {
		return fmt.Errorf("read commute: %w", err)
	}
	c, err := s.routeCommute(ctx, user, read)
	if err != nil {
		return err
	}
	slog.Info("user commute derived", "user_id", user.ID, "legs", len(c.Legs), "problem", c.Problem)
	return s.commutes.Save(ctx, user.ID, hash, c)
}

// routeCommute lays what the facts say onto a motorway. One it cannot is kept
// with the reason, so the settings can say what the memory lacks.
func (s *server) routeCommute(ctx context.Context, user auth.User, read *llm.UserCommute) (commute.Commute, error) {
	if read == nil {
		return commute.Commute{}, nil
	}
	out := commute.Commute{FactID: read.FactID}
	var spots [2]commute.Spot
	for i, p := range []llm.CommutePlace{read.From, read.To} {
		// Only Swiss motorways are watched: a name without a country is the
		// Swiss town first ("Baden").
		country := p.Country
		if country == "" {
			country = "CH"
		}
		found, err := s.geocode(ctx, user, p.Place, country)
		if err != nil {
			return out, err
		}
		if found == nil {
			out.Problem = commute.ProblemRoute
			return out, nil
		}
		spots[i] = commute.Spot{Latitude: found.Latitude, Longitude: found.Longitude}
	}
	legs := []struct {
		leg        string
		time       *llm.CommuteTime
		from, to   string
		start, end commute.Spot
	}{
		{commute.Out, read.Out, read.From.Place, read.To.Place, spots[0], spots[1]},
		{commute.Back, read.Back, read.To.Place, read.From.Place, spots[1], spots[0]},
	}
	for _, l := range legs {
		if l.time == nil {
			continue
		}
		route, err := commute.FindRoute(ctx, s.mcp, read.Road, l.start, l.end)
		if err != nil {
			return out, err
		}
		if len(route.Points) < 2 {
			out.Legs, out.Problem = nil, commute.ProblemRoute
			if len(route.Roads) > 1 {
				out.Problem, out.Roads = commute.ProblemRoad, route.Roads
			}
			return out, nil
		}
		out.Legs = append(out.Legs, commute.Leg{Leg: l.leg, Road: route.Road, From: l.from, To: l.to, Points: route.Points,
			Days: read.Days, Start: l.time.Start, End: l.time.End})
	}
	return out, nil
}

// commuteState is a way's traffic as last read.
type commuteState struct {
	day    string
	leg    commute.Leg
	status commute.Status
	levels map[string]string
	at     time.Time
}

// commuteStates holds the ways driven soon or now, by user and leg. Memory
// only: the next reading after a restart fills it.
type commuteStates struct {
	mu sync.Mutex
	m  map[commuteKey]commuteState
}

type commuteKey struct{ userID, leg string }

func (c *commuteStates) get(k commuteKey) (commuteState, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, ok := c.m[k]
	return st, ok
}

func (c *commuteStates) set(k commuteKey, st commuteState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[commuteKey]commuteState{}
	}
	c.m[k] = st
}

// keep drops every way not in watched and returns whose they were.
func (c *commuteStates) keep(watched map[commuteKey]bool) (over []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.m {
		if !watched[k] {
			delete(c.m, k)
			over = append(over, k.userID)
		}
	}
	return over
}

// CommuteWorker watches the ways to work and tells of what disturbs them.
type CommuteWorker struct {
	s *server
	// idle is when every way was last read, pruned when old speeds last went.
	idle, pruned time.Time
	// swept is set once the news from before the start was looked at.
	swept bool
	// known is what each route's halves last said, by its codes.
	known map[string]knownReading
}

// knownReading stands in for a half that fails, for commuteStale: a refused
// request is no cleared accident.
type knownReading struct {
	stations                []commute.StationNow
	incidents               []commute.Incident
	stationsAt, incidentsAt time.Time
}

// Run reads the ways until ctx ends.
func (w *CommuteWorker) Run(ctx context.Context) {
	if w.s.commutes == nil {
		return
	}
	ticker := time.NewTicker(commutePoll)
	defer ticker.Stop()
	for {
		w.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// poll reads every way driven soon or now, and each fourth minute all others.
// A route shared by users is read once.
func (w *CommuteWorker) poll(ctx context.Context) {
	s := w.s
	if !s.commuteOn() {
		return
	}
	now := s.clock().In(commuteZone())
	if now.Sub(w.pruned) >= 24*time.Hour {
		w.pruned = now
		if err := s.commutes.Prune(ctx, now); err != nil {
			slog.Warn("prune commutes failed", logging.Err(err))
		}
	}
	all, err := s.commutes.Watched(ctx)
	if err != nil {
		slog.Warn("list commutes failed", logging.Err(err))
		return
	}
	// Half a poll of slack: the ticker is not exact.
	idle := now.Sub(w.idle) >= commuteIdle-commutePoll/2
	if idle {
		w.idle = now
	}
	type trip struct {
		userID string
		push   bool
		day    string
		leg    commute.Leg
	}
	routes := map[string][]string{}
	trips := map[string][]trip{}
	watched := map[commuteKey]bool{}
	for userID, c := range all {
		for _, leg := range c.Legs {
			codes := leg.Codes()
			route := strings.Join(codes, " ")
			day, on := leg.Watched(now)
			if on || idle {
				routes[route] = codes
			}
			if on {
				trips[route] = append(trips[route], trip{userID, c.Push, day, leg})
				watched[commuteKey{userID, leg.Leg}] = true
			}
		}
	}
	over := s.commuteNow.keep(watched)
	if !w.swept {
		// Ways that ended while loom was down left their news behind.
		w.swept = true
		for userID := range all {
			if !watched[commuteKey{userID, commute.Out}] && !watched[commuteKey{userID, commute.Back}] {
				over = append(over, userID)
			}
		}
	}
	w.endTrips(ctx, over)
	for route, codes := range routes {
		reading, stations, err := w.read(ctx, route, codes, len(trips[route]) > 0, now)
		if err != nil {
			slog.Warn("read traffic failed", logging.Err(err))
			continue
		}
		for _, t := range trips[route] {
			key := commuteKey{t.userID, t.leg.Leg}
			before, _ := s.commuteNow.get(key)
			status, levels := commute.Judge(t.leg, stations, reading.Incidents, before.levels, now)
			s.commuteNow.set(key, commuteState{day: t.day, leg: t.leg, status: status, levels: levels, at: now})
			if t.push {
				w.push(ctx, t.userID, t.day, t.leg, status)
			}
		}
	}
}

// read asks for a route's traffic and keeps the speeds; with history it
// returns what is kept of each station, to judge by.
func (w *CommuteWorker) read(ctx context.Context, route string, codes []string, history bool, now time.Time) (commute.Reading, []commute.Station, error) {
	ctx, cancel := context.WithTimeout(ctx, commuteReadTimeout)
	defer cancel()
	reading, err := commute.Read(ctx, w.s.mcp, codes)
	if err != nil {
		return reading, nil, err
	}
	w.bridge(route, &reading, now)
	speeds := make([]commute.Speed, len(reading.Stations))
	for i, st := range reading.Stations {
		speeds[i] = commute.Speed{Station: st.Key(), At: st.At, Speed: st.Speed}
	}
	if err := w.s.commutes.AddSpeeds(ctx, speeds); err != nil || !history {
		return reading, nil, err
	}
	stations := make([]commute.Station, len(reading.Stations))
	for i, st := range reading.Stations {
		kept, err := w.s.commutes.Speeds(ctx, st.Key())
		if err != nil {
			return reading, nil, err
		}
		stations[i] = commute.Station{Key: st.Key(), Ahead: st.Ahead, Speeds: kept}
	}
	return reading, stations, nil
}

// bridge fills a half that could not be read with the last one known.
func (w *CommuteWorker) bridge(route string, reading *commute.Reading, now time.Time) {
	last := w.known[route]
	switch {
	case reading.StationsKnown:
		last.stations, last.stationsAt = reading.Stations, now
	case now.Sub(last.stationsAt) <= commuteStale:
		reading.Stations = last.stations
	}
	switch {
	case reading.IncidentsKnown:
		last.incidents, last.incidentsAt = reading.Incidents, now
	case now.Sub(last.incidentsAt) <= commuteStale:
		reading.Incidents = last.incidents
	}
	if w.known == nil {
		w.known = map[string]knownReading{}
	}
	w.known[route] = last
	maps.DeleteFunc(w.known, func(_ string, k knownReading) bool {
		return now.Sub(k.stationsAt) > commuteStale && now.Sub(k.incidentsAt) > commuteStale
	})
}

// endTrips takes the news of ways that are over out of the bell.
func (w *CommuteWorker) endTrips(ctx context.Context, userIDs []string) {
	if w.s.schedules == nil {
		return
	}
	for _, userID := range userIDs {
		if err := w.s.schedules.ReadKind(ctx, userID, schedule.KindCommute); err != nil {
			slog.Warn("read commute news failed", "user_id", userID, logging.Err(err))
		}
	}
}

// push tells the user the gravest thing on their way not told yet, one a
// poll: a second push takes the first one's place on the phone. After a first
// push only a new incident is worth another.
func (w *CommuteWorker) push(ctx context.Context, userID, day string, leg commute.Leg, status commute.Status) {
	s := w.s
	pushes := status.Pushes()
	if len(pushes) == 0 || s.schedules == nil {
		return
	}
	user, found, err := s.users.FindByID(ctx, userID)
	if err != nil || !found {
		slog.Warn("user not found", "area", "commute push", "user_id", userID, logging.Err(err))
		return
	}
	for _, p := range pushes {
		most := commutePushes
		if p.Key == commute.PushSlow {
			most = 1
		}
		claimed, err := s.commutes.ClaimPush(ctx, userID, day, leg.Leg, p.Key, most)
		if err != nil {
			slog.Warn("claim commute push failed", "user_id", userID, logging.Err(err))
			return
		}
		if claimed {
			title, body := commuteText(weather.Language(user.ResponseLanguage), leg, p.Status)
			s.notify(ctx, userID, schedule.Notification{Kind: schedule.KindCommute, Title: title, Body: body})
			return
		}
	}
}

// commuteWords are what a push says, in the UI's two languages.
type commuteWords struct {
	kinds map[string]string
	// title takes what, road and town; between two junctions; usual, instead
	// and plain the speeds; slowest a speed after an incident.
	title, between, at, usual, instead, plain, slowest string
}

var commuteLanguages = map[string]commuteWords{
	"de": {
		kinds: map[string]string{"accident": "Unfall", "closure": "Sperrung", "obstruction": "Hindernis", "breakdown": "Pannenfahrzeug",
			"lane": "Fahrstreifen gesperrt", "weather": "Unwetter", commute.Jam: "Stau", commute.Slow: "Stockender Verkehr"},
		title: "%s auf der %s Richtung %s", between: "Zwischen %s und %s", at: "Bei %s",
		usual: "%d statt üblich %d km/h", instead: "%d statt %d km/h", plain: "%d km/h", slowest: "Langsamste Stelle: %s",
	},
	"en": {
		kinds: map[string]string{"accident": "Accident", "closure": "Road closed", "obstruction": "Obstruction", "breakdown": "Broken-down vehicle",
			"lane": "Lane closed", "weather": "Severe weather", commute.Jam: "Traffic jam", commute.Slow: "Slow traffic"},
		title: "%s on the %s towards %s", between: "Between %s and %s", at: "At %s",
		usual: "%d instead of the usual %d km/h", instead: "%d instead of %d km/h", plain: "%d km/h", slowest: "Slowest stretch: %s",
	},
}

// commuteText is a push's title and body: the incident first, then the speed.
func commuteText(language string, leg commute.Leg, st commute.Status) (title, body string) {
	words, ok := commuteLanguages[language]
	if !ok {
		words = commuteLanguages["en"]
	}
	speed := ""
	if st.Level != commute.Clear {
		switch {
		case st.Usual:
			speed = fmt.Sprintf(words.usual, st.Speed, st.Normal)
		case st.Normal > 0:
			speed = fmt.Sprintf(words.instead, st.Speed, st.Normal)
		default:
			speed = fmt.Sprintf(words.plain, st.Speed)
		}
	}
	what, from, to := st.Level, st.From, st.To
	incident := st.Disrupted()
	if incident {
		what, from, to = st.Incident.Kind, st.Incident.From, st.Incident.To
	}
	where := ""
	switch {
	case from != "" && to != "" && from != to:
		where = fmt.Sprintf(words.between, from, to)
	case from != "" || to != "":
		where = fmt.Sprintf(words.at, max(from, to))
	}
	title = fmt.Sprintf(words.title, words.kinds[what], leg.Road, leg.To)
	switch {
	case where == "" || speed == "":
		return title, where + speed
	case incident:
		return title, where + ". " + fmt.Sprintf(words.slowest, speed)
	}
	return title, where + ", " + speed
}

// todayCommute is the start page's line on the way to work.
type todayCommute struct {
	Day  string `json:"day"`
	Leg  string `json:"leg"`
	Road string `json:"road"`
	// Towards is the town the way leads to.
	Towards string `json:"towards"`
	commute.Status
}

// commuteToday is the line for the way driven soon or now, nil when nothing
// disturbs it or the user clicked it away, and when to look again: every poll
// during a way, else when the next begins (zero: not today).
func (s *server) commuteToday(ctx context.Context, user auth.User, now time.Time) (*todayCommute, time.Time) {
	if !s.commuteOn() {
		return nil, time.Time{}
	}
	c, _, err := s.commutes.Get(ctx, user.ID)
	if err != nil {
		slog.Warn("read commute failed", "user_id", user.ID, logging.Err(err))
		return nil, time.Time{}
	}
	if c.Paused {
		return nil, time.Time{}
	}
	now = now.In(commuteZone())
	var line *todayCommute
	var next time.Time
	for _, leg := range c.Legs {
		day, on := leg.Watched(now)
		at := now.Add(commutePoll)
		if !on {
			begins, later := leg.Begins(now)
			if !later {
				continue
			}
			// The worker's first reading may take a poll.
			at = begins.Add(commutePoll)
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
		st, ok := s.commuteNow.get(commuteKey{user.ID, leg.Leg})
		// A reading of another route is from before the memory changed.
		if !on || line != nil || !ok || st.day != day || now.Sub(st.at) > commuteStale || !st.status.Shown() ||
			!slices.Equal(st.leg.Codes(), leg.Codes()) {
			continue
		}
		trip, err := s.commutes.Trip(ctx, user.ID, day, leg.Leg)
		if err != nil || trip.Hidden {
			if err != nil {
				slog.Warn("read commute trip failed", "user_id", user.ID, logging.Err(err))
			}
			continue
		}
		line = &todayCommute{Day: day, Leg: leg.Leg, Road: leg.Road, Towards: leg.To, Status: st.status}
	}
	return line, next
}

const maxCommuteBody = 1 << 10

type commuteResponse struct {
	// Available is false where loom has no traffic server: nothing to show.
	Available bool             `json:"available"`
	Commute   *commute.Commute `json:"commute"`
}

// handleGetCommute is the way to work as read from the memory, for the memory
// settings; none when the memory names none.
func (s *server) handleGetCommute(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(w, r)
	if !ok {
		return
	}
	if !s.commuteOn() {
		httpx.WriteJSON(w, http.StatusOK, commuteResponse{})
		return
	}
	// A fact just edited shows its way at the settings' next look.
	s.spawnCommute(r.Context(), user)
	c, _, err := s.commutes.Get(r.Context(), user.ID)
	if err != nil {
		serverError(w, r, err, "read commute failed")
		return
	}
	out := commuteResponse{Available: true}
	if len(c.Legs) > 0 || c.Problem != "" {
		out.Commute = &c
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// spawnCommute reads the way to work in the background; unchanged facts cost
// two queries.
func (s *server) spawnCommute(ctx context.Context, user auth.User) {
	s.background.Spawn(context.WithoutCancel(ctx), "user_commute", func(ctx context.Context) {
		if err := s.resolveCommute(ctx, user); err != nil {
			slog.Warn("derive commute failed", "user_id", user.ID, logging.Err(err))
		}
	})
}

func (s *server) handleUpdateCommute(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Paused bool `json:"paused"`
		Push   bool `json:"push"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxCommuteBody) {
		return
	}
	err := errCommuteNone
	if s.commuteOn() {
		var found bool
		if found, err = s.commutes.SetSwitches(r.Context(), user.ID, body.Paused, body.Push); err == nil && !found {
			err = errCommuteNone
		}
	}
	commuteDone(w, r, err)
}

// handleHideCommute takes the line off the start page for this way.
func (s *server) handleHideCommute(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Day string `json:"day"`
		Leg string `json:"leg"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxCommuteBody) {
		return
	}
	if _, err := time.Parse(time.DateOnly, body.Day); err != nil || (body.Leg != commute.Out && body.Leg != commute.Back) {
		httpx.WriteError(w, http.StatusBadRequest, "day and leg are required")
		return
	}
	err := errCommuteNone
	if s.commuteOn() {
		err = s.commutes.Hide(r.Context(), user.ID, body.Day, body.Leg)
	}
	commuteDone(w, r, err)
}

var errCommuteNone = errors.New("no way to work is known")

func commuteDone(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errCommuteNone):
		httpx.WriteError(w, http.StatusNotFound, err.Error())
	case err != nil:
		serverError(w, r, err, "save commute failed")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
