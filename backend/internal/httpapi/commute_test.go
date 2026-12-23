package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/background"
	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/commute"
	"github.com/trick77/loom/internal/llm"
	"github.com/trick77/loom/internal/schedule"
	"github.com/trick77/loom/internal/weather"
	"github.com/trick77/loom/internal/webpush"
	"github.com/trick77/ship/kit/waittest"
)

type fakeCommuteLLM struct {
	calls int
	read  *llm.UserCommute
	err   error
}

func (f *fakeCommuteLLM) ResolveUserCommute(_ context.Context, facts []llm.FactInput) (*llm.UserCommute, error) {
	f.calls++
	if f.read == nil || f.err != nil {
		return nil, f.err
	}
	out := *f.read
	out.FactID = facts[0].ID
	return &out, nil
}

// commuteFixture is a loom whose traffic server answers what the test sets.
type commuteFixture struct {
	*scheduleFixture
	s     *server
	w     *CommuteWorker
	model *fakeCommuteLLM
	push  *fakePush
	bg    *background.Group
	// mu guards now: a push in the background reads the clock too.
	mu       sync.Mutex
	now      time.Time
	speed    int
	incident string
	roads    string
	down     bool
	// noSpeeds and noMessages: that half could not be read.
	noSpeeds, noMessages bool
	reads                int
}

const (
	accident = `{"id":"s1","kind":"accident","from":"Gisikon-Root","to":"Buchrain","start":"2027-02-10T06:00:00Z"}`
	closure  = `{"id":"s2","kind":"closure","from":"Buchrain","to":"Buchrain","start":"2027-02-10T06:20:00Z"}`
)

func newCommuteFixture(t *testing.T) *commuteFixture {
	t.Helper()
	f := &commuteFixture{scheduleFixture: newScheduleFixture(t), push: &fakePush{}, speed: 100,
		now: time.Date(2027, 2, 10, 7, 0, 0, 0, commuteZone())} // a Wednesday
	f.model = &fakeCommuteLLM{read: &llm.UserCommute{Road: "A14", From: llm.CommutePlace{Place: "Rotkreuz"}, To: llm.CommutePlace{Place: "Luzern"},
		Days: []int{1, 2, 3, 4, 5}, Out: &llm.CommuteTime{Start: "07:00", End: "08:00"}, Back: &llm.CommuteTime{Start: "17:00", End: "18:00"}}}
	f.bg = background.New(context.Background())
	t.Cleanup(func() { _ = f.bg.Stop(waittest.HangGuard) })
	f.deps.Background = f.bg
	f.deps.Commutes, f.deps.CommuteLLM = commute.NewStore(f.db), f.model
	f.deps.Push, f.deps.PushStore = f.push, webpush.NewStore(f.db)
	f.deps.MCP = fakeMCPService{
		Available: map[string]bool{weather.GeocodeTool: true, commute.RouteTool: true, commute.StatusTool: true},
		CallFunc:  f.call,
	}
	f.s = newServer(f.deps)
	f.s.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.now
	}
	f.w = &CommuteWorker{s: f.s}
	return f
}

func (f *commuteFixture) call(_ context.Context, name string, args map[string]any) (string, error) {
	if f.down {
		return "", errors.New("down")
	}
	switch name {
	case weather.GeocodeTool:
		switch args["query"] {
		case "Rotkreuz":
			return `{"places":[{"name":"Rotkreuz","latitude":47.14,"longitude":8.43}]}`, nil
		case "Luzern":
			return `{"places":[{"name":"Luzern","latitude":47.05,"longitude":8.31}]}`, nil
		}
		return `{"places":[]}`, nil
	case commute.RouteTool:
		if f.roads != "" {
			return `{"road":"","points":[],"roads":` + f.roads + `}`, nil
		}
		points := `{"code":"1","name":"Gisikon-Root"},{"code":"2","name":"Buchrain"}`
		if args["from_latitude"] == 47.05 {
			points = `{"code":"2","name":"Buchrain"},{"code":"1","name":"Gisikon-Root"}`
		}
		return `{"road":"A14","points":[` + points + `],"roads":["A14"]}`, nil
	}
	f.reads++
	codes := args["points"].([]string)
	stations := fmt.Sprintf(`{"id":"CH:1","ahead":%q,"speed":%d,"flow":900,"at":%q}`, codes[1], f.speed, f.now.UTC().Format(time.RFC3339))
	incidents := f.incident
	if f.noSpeeds {
		stations = ""
	}
	if f.noMessages {
		incidents = ""
	}
	return fmt.Sprintf(`{"stations":[%s],"stationsKnown":%v,"incidents":[%s],"incidentsKnown":%v}`, stations, !f.noSpeeds, incidents, !f.noMessages), nil
}

// remember gives the user a fact and reads the way from it.
func (f *commuteFixture) remember(t *testing.T) {
	t.Helper()
	if _, err := f.chat.AddUserFact(t.Context(), testUser.ID, "", chat.FactCategoryPersonal, "Drives to work", true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.resolveCommute(t.Context(), testUser); err != nil {
		t.Fatal(err)
	}
}

// poll moves the clock two minutes on and reads the traffic.
func (f *commuteFixture) poll(t *testing.T, speed int, incident string) {
	t.Helper()
	f.mu.Lock()
	f.now = f.now.Add(commutePoll)
	f.mu.Unlock()
	f.speed, f.incident = speed, incident
	f.w.poll(t.Context())
}

func (f *commuteFixture) news(t *testing.T) []schedule.Notification {
	t.Helper()
	notes, err := f.store.ListNotifications(t.Context(), testUser.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	return notes
}

func (f *commuteFixture) request(t *testing.T, h http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	auth.NewMiddleware(fakeSessionStore{userID: testUser.ID}, fakeUserStore{user: testUser, ok: true}).RequireAuth(h).
		ServeHTTP(rec, authenticatedRequest(method, "/", body))
	return rec
}

func (f *commuteFixture) line(t *testing.T) *todayCommute {
	t.Helper()
	line, _ := f.s.commuteToday(t.Context(), testUser, f.now)
	return line
}

func TestCommuteIsReadOncePerMemory(t *testing.T) {
	f := newCommuteFixture(t)
	f.remember(t)
	if err := f.s.resolveCommute(t.Context(), testUser); err != nil || f.model.calls != 1 {
		t.Fatalf("model asked %d times, %v", f.model.calls, err)
	}
	got := decodeInto[commuteResponse](t, f.request(t, f.s.handleGetCommute, http.MethodGet, ""))
	if !got.Available || got.Commute == nil || len(got.Commute.Legs) != 2 || !got.Commute.Push {
		t.Fatalf("commute = %+v", got)
	}
	back := got.Commute.Legs[1]
	if back.Leg != commute.Back || back.From != "Luzern" || back.To != "Rotkreuz" || back.Points[0].Name != "Buchrain" || back.Start != "17:00" {
		t.Fatalf("back = %+v", back)
	}
}

// What cannot be laid onto one motorway is said, not guessed.
func TestCommuteSaysWhatTheMemoryLacks(t *testing.T) {
	for name, c := range map[string]struct {
		set     func(*commuteFixture)
		problem string
	}{
		"several motorways": {func(f *commuteFixture) { f.roads = `["A14","A4"]` }, commute.ProblemRoad},
		"none":              {func(f *commuteFixture) { f.roads = `[]` }, commute.ProblemRoute},
		"unknown town":      {func(f *commuteFixture) { f.model.read.To.Place = "Nowhere" }, commute.ProblemRoute},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCommuteFixture(t)
			c.set(f)
			f.remember(t)
			got := decodeInto[commuteResponse](t, f.request(t, f.s.handleGetCommute, http.MethodGet, ""))
			if got.Commute == nil || got.Commute.Problem != c.problem || len(got.Commute.Legs) != 0 {
				t.Fatalf("commute = %+v", got.Commute)
			}
		})
	}
}

// A model or server that fails leaves the memory unread, to try again.
func TestCommuteFailureIsTriedAgain(t *testing.T) {
	f := newCommuteFixture(t)
	f.down = true
	if _, err := f.chat.AddUserFact(t.Context(), testUser.ID, "", chat.FactCategoryPersonal, "Drives to work", true); err != nil {
		t.Fatal(err)
	}
	if err := f.s.resolveCommute(t.Context(), testUser); err == nil {
		t.Fatal("no error")
	}
	f.down = false
	if err := f.s.resolveCommute(t.Context(), testUser); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := f.s.commutes.Get(t.Context(), testUser.ID); len(c.Legs) != 2 {
		t.Fatalf("legs = %+v", c.Legs)
	}
}

// The daily jam is a line without a push, an accident a push at once; the
// second push only for something new, a third never.
func TestCommutePushesIncidentsNotTheDailyJam(t *testing.T) {
	f := newCommuteFixture(t)
	if err := f.deps.PushStore.Save(t.Context(), testUser.ID, webpush.Subscription{Endpoint: "https://web.push.apple.com/x", P256dh: "p", Auth: "a"}, "", "BPUBLIC"); err != nil {
		t.Fatal(err)
	}
	f.remember(t)
	f.poll(t, 100, "")
	if line := f.line(t); line != nil {
		t.Fatalf("free road shows %+v", line)
	}
	for range 3 {
		f.poll(t, 25, "")
	}
	if line := f.line(t); line == nil || line.Level != commute.Jam || line.Towards != "Luzern" || line.Speed != 25 {
		t.Fatalf("jam shows %+v", line)
	}
	if n := f.news(t); len(n) != 0 {
		t.Fatalf("the daily jam pushed %+v", n)
	}
	f.poll(t, 25, accident)
	f.poll(t, 25, accident)
	notes := f.news(t)
	if len(notes) != 1 || notes[0].Kind != schedule.KindCommute || notes[0].Title != "Accident on the A14 towards Luzern" ||
		notes[0].Body != "Between Gisikon-Root and Buchrain. Slowest stretch: 25 km/h" {
		t.Fatalf("accident: %+v", notes)
	}
	// The accident is still there and stands first.
	f.poll(t, 25, accident+","+closure)
	if n := f.news(t); len(n) != 2 || !strings.HasPrefix(n[0].Title+n[1].Title, "Road closed") && !strings.HasPrefix(n[1].Title, "Road closed") {
		t.Fatalf("a closure beside the accident: %+v", n)
	}
	f.poll(t, 25, strings.Replace(accident, "s1", "s9", 1))
	if n := f.news(t); len(n) != 2 {
		t.Fatalf("news = %+v", n)
	}
	if err := f.bg.Stop(waittest.HangGuard); err != nil {
		t.Fatal(err)
	}
	if len(f.push.sent) != 2 {
		t.Fatalf("pushed %+v", f.push.sent)
	}
	for _, sent := range f.push.sent {
		if p := sent.payload; !p.Sticky || p.Tag != "commute" {
			t.Fatalf("payload = %+v", p)
		}
	}
}

func TestCommuteSwitchesAndHiding(t *testing.T) {
	f := newCommuteFixture(t)
	if rec := f.request(t, f.s.handleUpdateCommute, http.MethodPatch, `{"paused":false,"push":false}`); rec.Code != http.StatusNotFound {
		t.Fatalf("without a commute = %d", rec.Code)
	}
	f.remember(t)
	if rec := f.request(t, f.s.handleUpdateCommute, http.MethodPatch, `{"paused":false,"push":false}`); rec.Code != http.StatusNoContent {
		t.Fatalf("push off = %d", rec.Code)
	}
	f.poll(t, 100, accident)
	if n := f.news(t); len(n) != 0 {
		t.Fatalf("push off, still %+v", n)
	}
	line := f.line(t)
	if line == nil || line.Incident == nil {
		t.Fatalf("line = %+v", line)
	}
	if rec := f.request(t, f.s.handleHideCommute, http.MethodPost, `{"day":"x","leg":"out"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad day = %d", rec.Code)
	}
	if rec := f.request(t, f.s.handleHideCommute, http.MethodPost, fmt.Sprintf(`{"day":%q,"leg":%q}`, line.Day, line.Leg)); rec.Code != http.StatusNoContent {
		t.Fatalf("hide = %d", rec.Code)
	}
	if f.line(t) != nil {
		t.Fatal("hidden line shows")
	}
	// The way back is another way.
	f.now = time.Date(2027, 2, 10, 17, 0, 0, 0, commuteZone())
	f.poll(t, 100, accident)
	if line := f.line(t); line == nil || line.Towards != "Rotkreuz" {
		t.Fatalf("way back = %+v", line)
	}
	if rec := f.request(t, f.s.handleUpdateCommute, http.MethodPatch, `{"paused":true,"push":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("pause = %d", rec.Code)
	}
	if f.line(t) != nil {
		t.Fatal("paused line shows")
	}
	reads := f.reads
	for range 4 {
		f.poll(t, 100, accident)
	}
	if f.reads != reads {
		t.Fatal("a paused way is read")
	}
}

// A reading that cannot be renewed is not shown as now for long.
func TestCommuteReadingGoesStale(t *testing.T) {
	f := newCommuteFixture(t)
	f.remember(t)
	f.poll(t, 100, accident)
	f.down = true
	f.poll(t, 100, "")
	if f.line(t) == nil {
		t.Fatal("one failed reading took the line away")
	}
	for range 5 {
		f.poll(t, 100, "")
	}
	if line := f.line(t); line != nil {
		t.Fatalf("after 12 minutes: %+v", line)
	}
}

// One service failing keeps its last word for a while: neither the accident
// nor the jam is over because a request was refused.
func TestCommuteBridgesAFailingHalf(t *testing.T) {
	f := newCommuteFixture(t)
	f.remember(t)
	for range 3 {
		f.poll(t, 25, accident)
	}
	f.noMessages = true
	f.poll(t, 25, "")
	if line := f.line(t); line == nil || line.Incident == nil {
		t.Fatalf("messages refused: %+v", line)
	}
	f.noMessages, f.noSpeeds = false, true
	f.poll(t, 0, "")
	if line := f.line(t); line == nil || line.Incident != nil || line.Level != commute.Jam {
		t.Fatalf("counters refused: %+v", line)
	}
	for range 6 {
		f.poll(t, 0, "")
	}
	if line := f.line(t); line != nil {
		t.Fatalf("after 14 minutes: %+v", line)
	}
}

// A way that ended while loom was down leaves no news in the bell.
func TestCommuteNewsEndsAcrossARestart(t *testing.T) {
	f := newCommuteFixture(t)
	f.remember(t)
	f.poll(t, 100, accident)
	f.s.commuteNow, f.w = commuteStates{}, &CommuteWorker{s: f.s}
	f.poll(t, 100, accident)
	if unread, _ := f.store.UnreadCount(t.Context(), testUser.ID); unread != 1 {
		t.Fatalf("back during the way: unread = %d", unread)
	}
	f.s.commuteNow, f.w = commuteStates{}, &CommuteWorker{s: f.s}
	f.now = time.Date(2027, 2, 10, 12, 0, 0, 0, commuteZone())
	f.poll(t, 100, accident)
	if unread, _ := f.store.UnreadCount(t.Context(), testUser.ID); unread != 0 {
		t.Fatalf("back after it: unread = %d", unread)
	}
}

// Off the way it is read every fourth minute, and the news of a way that is
// over leaves the bell.
func TestCommuteOffTheWay(t *testing.T) {
	f := newCommuteFixture(t)
	f.remember(t)
	f.poll(t, 100, accident)
	if unread, _ := f.store.UnreadCount(t.Context(), testUser.ID); unread != 1 {
		t.Fatalf("unread = %d", unread)
	}
	f.now = time.Date(2027, 2, 10, 12, 0, 0, 0, commuteZone())
	f.reads = 0
	for range 4 {
		f.poll(t, 100, accident)
	}
	if f.reads != 4 { // both ways, twice in eight minutes
		t.Fatalf("read %d times", f.reads)
	}
	if unread, _ := f.store.UnreadCount(t.Context(), testUser.ID); unread != 0 {
		t.Fatalf("unread after the way = %d", unread)
	}
	// The page looks again when the way back begins.
	if line, next := f.s.commuteToday(t.Context(), testUser, f.now); line != nil || next.Format("15:04") != "16:32" {
		t.Fatalf("line %+v, next %v", line, next)
	}
}

func TestCommuteText(t *testing.T) {
	leg := commute.Leg{Road: "A14", To: "Luzern"}
	for _, c := range []struct {
		lang, title, body string
		st                commute.Status
	}{
		{"de", "Stau auf der A14 Richtung Luzern", "Zwischen Gisikon-Root und Buchrain, 24 statt üblich 98 km/h",
			commute.Status{Stretch: commute.Stretch{Level: commute.Jam, Speed: 24, Normal: 98, Usual: true, From: "Gisikon-Root", To: "Buchrain"}}},
		{"de", "Sperrung auf der A14 Richtung Luzern", "Bei Buchrain",
			commute.Status{Incident: &commute.Incident{Kind: "closure", From: "Buchrain", To: "Buchrain"}}},
		{"fr", "Slow traffic on the A14 towards Luzern", "At Buchrain, 50 instead of 100 km/h",
			commute.Status{Stretch: commute.Stretch{Level: commute.Slow, Speed: 50, Normal: 100, To: "Buchrain"}}},
	} {
		if title, body := commuteText(c.lang, leg, c.st); title != c.title || body != c.body {
			t.Errorf("%q, %q", title, body)
		}
	}
}

// The start page carries the line and comes back with the next reading.
func TestTodayCarriesTheCommute(t *testing.T) {
	f := newCommuteFixture(t)
	f.remember(t)
	f.poll(t, 100, accident)
	got := decodeInto[todayResponse](t, f.request(t, f.s.handleToday, http.MethodGet, ""))
	if got.Commute == nil || got.Commute.Incident.Kind != "accident" || got.Commute.Road != "A14" {
		t.Fatalf("today = %+v", got.Commute)
	}
	if got.RefreshAt == nil || !got.RefreshAt.Equal(f.now.Add(commutePoll)) {
		t.Fatalf("refresh at %v", got.RefreshAt)
	}
}
