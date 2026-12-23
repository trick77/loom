package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/loom/internal/mcp"
)

const (
	testToken = "0123456789abcdef0123456789abcdef"
	testKey   = "secret-provider-key"
)

var (
	connectionsName = mcp.ExposedToolName(mcp.TransitServer, mcp.TransitConnectionsTool)
	departuresName  = mcp.ExposedToolName(mcp.TransitServer, mcp.TransitDeparturesTool)
	// testNow is 10:40 in Switzerland.
	testNow = time.Date(2026, 12, 23, 9, 40, 30, 0, time.UTC)
)

func vars(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(vars(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.addr != defaultAddr || cfg.ojpURL != defaultOJPURL || cfg.token != "" || cfg.ojpKey != "" || cfg.zone.String() != swissZone {
		t.Fatalf("defaults %+v", cfg)
	}
	cfg, err = loadConfig(vars(map[string]string{"TRANSIT_TOKEN": testToken, "TRANSIT_OJP_KEY": testKey,
		"TRANSIT_OJP_URL": "https://ojp.example/v2", "TRANSIT_ADDR": ":9000"}))
	if err != nil || cfg.ojpURL != "https://ojp.example/v2" || cfg.ojpKey != testKey || cfg.addr != ":9000" || cfg.token != testToken {
		t.Fatalf("overrides %+v, %v", cfg, err)
	}
	for name, values := range map[string]map[string]string{
		"short token": {"TRANSIT_TOKEN": "short"},
		"bad url":     {"TRANSIT_OJP_URL": "ojp.example"},
	} {
		if _, err := loadConfig(vars(values)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestServerNeedsTheToken(t *testing.T) {
	for _, token := range []string{testToken, ""} {
		h := newServer(config{token: token, ojpKey: testKey, zone: time.UTC}, http.DefaultClient, "test", time.Now)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("token %q, no bearer: %d", token, rec.Code)
		}
	}
}

// loom addresses the contract by its own copy of the names: they must match
// the server's.
func TestContractNamesMatchLoom(t *testing.T) {
	if mcp.TransitServer != serverName || mcp.TransitConnectionsTool != connectionsTool || mcp.TransitDeparturesTool != departuresTool {
		t.Fatal("loom's transit contract names drifted from loom-transit's")
	}
}

// fakeOJP is the planner: places by the name asked, one answer for trips and
// one for boards. The shapes are a real answer's, cut down.
type fakeOJP struct {
	mu       sync.Mutex
	requests []string
	headers  []http.Header
	places   map[string]string // request substring -> PlaceResults
	trips    string
	board    string
	status   int
	raw      string // answers everything when set
}

func (f *fakeOJP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, string(body))
	f.headers = append(f.headers, r.Header)
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if f.raw != "" {
		_, _ = io.WriteString(w, f.raw)
		return
	}
	req, inner := string(body), ""
	switch {
	case strings.Contains(req, "<OJPLocationInformationRequest>"):
		for name, results := range f.places {
			if strings.Contains(req, name) {
				inner = results
			}
		}
		inner = "<OJPLocationInformationDelivery>" + inner + "</OJPLocationInformationDelivery>"
	case strings.Contains(req, "<OJPTripRequest>"):
		inner = "<OJPTripDelivery>" + f.trips + "</OJPTripDelivery>"
	default:
		inner = "<OJPStopEventDelivery>" + f.board + "</OJPStopEventDelivery>"
	}
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?><OJP xmlns="http://www.vdv.de/ojp" xmlns:siri="http://www.siri.org.uk/siri" version="2.0">`+
		"<OJPResponse><siri:ServiceDelivery>"+inner+"</siri:ServiceDelivery></OJPResponse></OJP>")
}

// sent is the requests of a kind.
func (f *fakeOJP) sent(kind string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if strings.Contains(r, "<"+kind+">") {
			out = append(out, r)
		}
	}
	return out
}

func stopResult(name, ref string) string {
	return `<PlaceResult><Place><StopPlace><StopPlaceRef>` + ref + `</StopPlaceRef></StopPlace><Name><Text xml:lang="de">` + name +
		`</Text></Name><GeoPosition><siri:Longitude>8.3</siri:Longitude><siri:Latitude>47.4</siri:Latitude></GeoPosition></Place></PlaceResult>`
}

func newFake() *fakeOJP {
	return &fakeOJP{places: map[string]string{
		"<Name>Baden</Name>":  stopResult("Baden-Baden", "8014277") + stopResult("Baden", "ch:1:sloid:3504"),
		"<Name>Bern</Name>":   stopResult("Bern", "ch:1:sloid:7000"),
		"<Name>Zürich</Name>": stopResult("Zürich HB", "ch:1:sloid:3000") + stopResult("Zürich Oerlikon", "ch:1:sloid:3006"),
	}}
}

// loomService is loom's own MCP client on a sidecar in front of the planner.
func loomService(t *testing.T, planner http.Handler, key string, now func() time.Time) *mcp.Service {
	t.Helper()
	upstream := httptest.NewServer(planner)
	t.Cleanup(upstream.Close)
	zone, err := time.LoadLocation(swissZone)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{token: testToken, ojpURL: upstream.URL, ojpKey: key, zone: zone}
	srv := httptest.NewServer(newServer(cfg, http.DefaultClient, "test", now))
	t.Cleanup(srv.Close)
	svc, err := mcp.NewServiceFromConfigs(context.Background(), mcp.Config{}, mcp.Config{Servers: map[string]mcp.ServerConfig{
		mcp.TransitServer: mcp.TransitServerConfig(srv.URL, testToken),
	}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func fixedNow() time.Time { return testNow }

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func quay(tag, v string) string {
	if v == "" {
		return ""
	}
	return "<" + tag + `><Text xml:lang="de">` + v + "</Text></" + tag + ">"
}

func times(tag, planned, estimated string) string {
	out := "<" + tag + "><TimetabledTime>2026-12-23T" + planned + ":00Z</TimetabledTime>"
	if estimated != "" {
		out += "<EstimatedTime>2026-12-23T" + estimated + "Z</EstimatedTime>"
	}
	return out + "</" + tag + ">"
}

func refs(numbers ...string) string {
	if len(numbers) == 0 {
		return ""
	}
	out := "<SituationFullRefs>"
	for _, n := range numbers {
		out += "<SituationFullRef><siri:ParticipantRef>ski</siri:ParticipantRef><siri:SituationNumber>" + n + "</siri:SituationNumber></SituationFullRef>"
	}
	return out + "</SituationFullRefs>"
}

func situation(number, lang, summary, more string) string {
	return "<PtSituation><siri:SituationNumber>" + number + "</siri:SituationNumber>" +
		"<siri:ValidityPeriod><siri:StartTime>2026-12-23T05:00:00Z</siri:StartTime><siri:EndTime>2026-12-23T17:00:00Z</siri:EndTime></siri:ValidityPeriod>" +
		"<siri:PublishingActions><siri:PublishingAction><siri:PassengerInformationAction>" +
		`<siri:TextualContent><siri:SummaryContent><siri:SummaryText xml:lang="` + lang + `">` + summary + "</siri:SummaryText></siri:SummaryContent></siri:TextualContent>" +
		`<siri:TextualContent><siri:SummaryContent><siri:SummaryText xml:lang="` + lang + `">` + summary + "</siri:SummaryText></siri:SummaryContent>" + more +
		"</siri:TextualContent></siri:PassengerInformationAction></siri:PublishingAction></siri:PublishingActions></PtSituation>"
}

// disruptedTrip leaves late from another platform, on a ride with a notice,
// and ends on foot; a second one is cancelled.
var disruptedTrip = `<TripResponseContext><Situations>` +
	situation("sit-1", "de", "Linie Olten - Bern unterbrochen", `<siri:ReasonContent><siri:ReasonText xml:lang="de">Fahrleitungsstörung</siri:ReasonText></siri:ReasonContent>`+
		`<siri:RecommendationContent><siri:RecommendationText xml:lang="de">Reisen Sie via Biel.</siri:RecommendationText></siri:RecommendationContent>`+
		`<siri:DurationContent><siri:DurationText xml:lang="de">Bis ca. 14 Uhr</siri:DurationText></siri:DurationContent>`) +
	situation("sit-2", "de", "Lift in Bern ausser Betrieb", "") +
	`</Situations></TripResponseContext>
<TripResult><Id>1</Id><Trip><Id>1</Id><Duration>PT1H15M</Duration><StartTime>2026-12-23T10:22:00Z</StartTime><EndTime>2026-12-23T11:37:00Z</EndTime><Transfers>0</Transfers>
<Leg><Id>1</Id><TimedLeg><LegBoard><StopPointName><Text xml:lang="de">Baden</Text></StopPointName>` + quay("PlannedQuay", "3") + quay("EstimatedQuay", "5") +
	times("ServiceDeparture", "10:22", "10:26:40") + `</LegBoard><LegAlight><StopPointName><Text xml:lang="de">Bern</Text></StopPointName>` + quay("PlannedQuay", "12") +
	times("ServiceArrival", "11:24", "11:24:00") + `</LegAlight><Service><Mode><PtMode>rail</PtMode></Mode><PublishedServiceName><Text xml:lang="de">IR16</Text></PublishedServiceName>
<DestinationText><Text xml:lang="de">Bern</Text></DestinationText>` + refs("sit-1") + `</Service></TimedLeg></Leg>
<Leg><Id>2</Id><TransferLeg><LegEnd><Name><Text xml:lang="de">Bern, Bundesplatz</Text></Name></LegEnd><Duration>PT13M</Duration></TransferLeg></Leg></Trip></TripResult>
<TripResult><Id>2</Id><Trip><Id>2</Id><Duration>PT58M</Duration><StartTime>2026-12-23T10:52:00Z</StartTime><EndTime>2026-12-23T11:50:00Z</EndTime><Transfers>0</Transfers>
<Leg><Id>1</Id><TimedLeg><LegBoard><StopPointName><Text xml:lang="de">Baden</Text></StopPointName>` + times("ServiceDeparture", "10:52", "") +
	`</LegBoard><LegAlight><StopPointName><Text xml:lang="de">Bern</Text></StopPointName>` + times("ServiceArrival", "11:50", "") +
	`</LegAlight><Service><Mode><PtMode>bus</PtMode></Mode><PublishedServiceName><Text xml:lang="de">EV1</Text></PublishedServiceName><Cancelled>true</Cancelled>` +
	refs("sit-1") + `</Service></TimedLeg></Leg></Trip></TripResult>`

// loom, through its own MCP client, gets a connection with everything that is
// wrong with it: the contract end to end.
func TestConnectionsWithDisruptions(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip
	svc := loomService(t, fake, testKey, fixedNow)
	got, err := svc.CallToolResult(context.Background(), connectionsName, map[string]any{"from": "Baden", "to": "Bern", "language": "de-CH"})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got.Text,
		"Baden → Bern, leaving from Wed 23 Dec 2026 10:40",
		"Connection 1: 11:22 → 12:37, 1 h 15 min, direct\n",
		"- IR16 to Bern: 11:22 (+4 min) Baden, platform 5 (CHANGED from 3) → 12:24 Bern, platform 12 [disruption A]\n",
		"- walk 13 min to Bern, Bundesplatz\n",
		"Connection 2: 11:52 → 12:50, 58 min, direct, CANCELLED",
		"- bus EV1 CANCELLED: 11:52 Baden → 12:50 Bern [disruption A]\n",
		"A: Linie Olten - Bern unterbrochen | Fahrleitungsstörung | Reisen Sie via Biel. | Bis ca. 14 Uhr | valid until Wed 23 Dec 2026 18:00\n",
		"not tied to one ride:\n- Lift in Bern ausser Betrieb")
	if n := strings.Count(got.Text, "Fahrleitungsstörung"); n != 1 {
		t.Errorf("the notice is told %d times, want once", n)
	}
	// The exact name wins over the provider's first match, without a note.
	if strings.Contains(got.Text, "was read as") {
		t.Errorf("an exact match was called a guess:\n%s", got.Text)
	}
	if len(got.Sources) != 2 || got.Sources[0].URL != timetableSource.URL || got.Sources[1].URL != footpathSource.URL {
		t.Errorf("sources %+v", got.Sources)
	}
	trips := fake.sent("OJPTripRequest")
	if len(trips) != 1 {
		t.Fatalf("%d trip requests", len(trips))
	}
	contains(t, trips[0], "<Origin><PlaceRef><StopPlaceRef>ch:1:sloid:3504</StopPlaceRef>", "<DepArrTime>2026-12-23T09:40:00Z</DepArrTime></Origin>",
		"<NumberOfResults>4</NumberOfResults>", "<siri:Language>de</siri:Language>")
	for _, h := range fake.headers {
		if h.Get("Authorization") != "Bearer "+testKey || h.Get("Content-Type") != "application/xml" ||
			h.Get("User-Agent") != "loom-transit/test (+https://github.com/trick77/loom)" {
			t.Fatalf("headers %v", h)
		}
	}
}

func TestConnectionsArriveByAndGuess(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip
	svc := loomService(t, fake, testKey, fixedNow)
	got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{
		"from": "Zürich", "to": "46.9481, 7.4474", "time": "2026-07-01T09:00", "arrive_by": true, "max_results": 50.0})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got, `"Zürich" was read as Zürich HB; other matches: Zürich Oerlikon.`, "arriving by Wed 1 Jul 2026 09:00")
	// Summer time: 09:00 in Switzerland is 07:00 UTC.
	contains(t, fake.sent("OJPTripRequest")[0], "<siri:Longitude>7.447400</siri:Longitude>", "<siri:Latitude>46.948100</siri:Latitude>",
		"<DepArrTime>2026-07-01T07:00:00Z</DepArrTime></Destination>", "<NumberOfResults>6</NumberOfResults>")
}

// A name with a number is an address before it is a stop; a name no stop has
// is looked for everywhere.
func TestAddressLookup(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip
	fake.places["<Name>Bundesplatz 3, Bern</Name>"] = `<PlaceResult><Place><Address/><Name><Text xml:lang="de">Bern, Bundesplatz 3</Text></Name>` +
		`<GeoPosition><siri:Longitude>7.444</siri:Longitude><siri:Latitude>46.947</siri:Latitude></GeoPosition></Place></PlaceResult>`
	svc := loomService(t, fake, testKey, fixedNow)
	if _, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Bundesplatz 3, Bern", "to": "Baden"}); err != nil {
		t.Fatal(err)
	}
	contains(t, fake.sent("OJPLocationInformationRequest")[0], "<Type>address</Type><Type>poi</Type>")
	contains(t, fake.sent("OJPTripRequest")[0], "<siri:Longitude>7.444000</siri:Longitude>")

	_, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Xqzzwv", "to": "Baden"})
	if err == nil || !strings.Contains(err.Error(), `no place found for from "Xqzzwv"`) {
		t.Fatalf("unknown place: %v", err)
	}
	if n := len(fake.sent("OJPLocationInformationRequest")); n != 4 {
		t.Fatalf("%d lookups, want one for the address, Baden, and two rounds for the unknown", n)
	}
}

func TestPlatform(t *testing.T) {
	quay := func(v string) ojpText {
		if v == "" {
			return nil
		}
		return ojpText{{Lang: "de", Text: v}}
	}
	for _, tc := range [][3]string{
		{"43/44", "44", ", platform 44"},
		{"44", "43/44", ", platform 43/44"},
		{"13AB", "13", ", platform 13"},
		{"13AB", "13CD", ", platform 13CD (CHANGED from 13AB)"},
		{"13A-C", "13B", ", platform 13B"},
		{"13A-C", "13D", ", platform 13D (CHANGED from 13A-C)"},
		{"13ABC", "13CD", ", platform 13CD"},
		{"A1", "B1", ", platform B1 (CHANGED from A1)"},
		{"1A", "1B", ", platform 1B (CHANGED from 1A)"},
		{"3", "13", ", platform 13 (CHANGED from 3)"},
		{"43/44", "42", ", platform 42 (CHANGED from 43/44)"},
		{"A", "B", ", platform B (CHANGED from A)"},
		{"7", "", ", platform 7"},
		{"", "7", ", platform 7"},
		{"", "", ""},
	} {
		if got := platform(ojpCall{PlannedQuay: quay(tc[0]), EstimatedQuay: quay(tc[1])}, "de"); got != tc[2] {
			t.Errorf("%q, %q: %q, want %q", tc[0], tc[1], got, tc[2])
		}
	}
}

// The live planner's place answers, cut down: a town behind every name, a
// score, and noise for a name that is none.
func TestLivePlaceAnswers(t *testing.T) {
	result := func(kind, name, full, probability string) string {
		return "<PlaceResult><Place>" + kind + name + `<Name><Text xml:lang="de">` + full + "</Text></Name>" +
			"<GeoPosition><siri:Longitude>7.4442</siri:Longitude><siri:Latitude>46.94678</siri:Latitude></GeoPosition></Place>" +
			"<Complete>true</Complete><Probability>" + probability + "</Probability></PlaceResult>"
	}
	stop := func(ref, name, town, probability string) string {
		return result("<StopPlace><StopPlaceRef>"+ref+"</StopPlaceRef>", `<StopPlaceName><Text xml:lang="de">`+name+"</Text></StopPlaceName></StopPlace>",
			name+" ("+town+")", probability)
	}
	fake := newFake()
	fake.trips = disruptedTrip
	fake.places = map[string]string{
		"<Name>5400 Baden</Name>":          stop("ch:1:sloid:3504", "Baden", "Baden (AG)", "0.612") + stop("ch:1:sloid:9", "Baden, Kehl", "Baden (AG)", "0.533"),
		"<Name>4153 Reinach</Name>":        stop("1", "Reinach AG", "Reinach AG", "0.572") + stop("2", "Reinach BL, Dorf", "Reinach BL", "0.552"),
		"<Name>Bahnhof Bern</Name>":        stop("3", "Bern, Bahnhof", "Bern", "0.9") + stop("4", "Bern", "Bern", "0.8"),
		"<Name>Dorf</Name>":                stop("5", "Dorf", "Aa", "0.9") + stop("6", "Dorf", "Bb", "0.9") + stop("7", "Dorfplatz", "Cc", "0.8"),
		"<Name>Verkehrshaus Luzern</Name>": stop("ch:1:sloid:5010", "Luzern Verkehrshaus", "Luzern", "0.8"),
		"<Name>Bundesplatz 3, Bern</Name>": result("<Address>", `<Name><Text xml:lang="de">Bern, Bundesplatz 3</Text></Name></Address>`, "Bundesplatz 3 (Bern)", "0.8"),
		"<Name>Xqzzwv</Name>":              stop("8714412", "Xertigny", "Unbekannt", "0.262"),
	}
	svc := loomService(t, fake, testKey, fixedNow)
	for query, name := range map[string]string{"5400 Baden": "Baden", "Verkehrshaus Luzern": "Luzern Verkehrshaus"} {
		got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": query, "to": "Bundesplatz 3, Bern"})
		if err != nil {
			t.Fatal(err)
		}
		contains(t, got, name+" → Bern, Bundesplatz 3, leaving")
		if strings.Contains(got, "other matches") {
			t.Errorf("%s was called a guess:\n%s", query, got)
		}
	}
	if n := len(fake.sent("OJPLocationInformationRequest")); n != 3 {
		t.Errorf("%d lookups, want one per place", n)
	}
	// Where the name leaves a choice, the answer says so.
	for query, note := range map[string]string{
		"4153 Reinach": `"4153 Reinach" was read as Reinach AG; other matches: Reinach BL, Dorf.`,
		"Bahnhof Bern": `"Bahnhof Bern" was read as Bern, Bahnhof; other matches: Bern.`,
		"Dorf":         `"Dorf" was read as Dorf; other matches: Dorf (Bb).`,
	} {
		got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": query, "to": "Bundesplatz 3, Bern"})
		if err != nil {
			t.Fatal(err)
		}
		contains(t, got, note)
	}
	if got, err := svc.CallTool(context.Background(), departuresName, map[string]any{"stop": "Xqzzwv"}); err == nil || !strings.Contains(err.Error(), "no place found") {
		t.Errorf("noise was taken for a stop: %q, %v", got, err)
	}
}

// The planner's answers of 2026-12-23: a main station goes by its town, "HB" is
// letters to it outside Zürich, and a "Bahnhof" is the bus stop.
func TestStationNames(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip
	fake.places = map[string]string{}
	for query, names := range map[string][]string{
		"Bern":                {"Bern", "Bern, Wankdorf Center"},
		"Bern HB":             {"Muri b. Bern, Hübeliweg", "Bern, Hochbühlweg"},
		"Bern Bahnhof":        {"Bern, Bahnhof", "Bern, Hauptbahnhof"},
		"Bahnhof Bern":        {"Bern, Bahnhof"},
		"Bern, Bahnhof":       {"Bern, Bahnhof"},
		"Zürich":              {"Zürich", "Zürich Stadelhofen"},
		"Zürich HB":           {"Zürich HB"},
		"Zürich Hauptbahnhof": {"Zürich Hardbrücke, Bahnhof"},
		"Zürich Main Station": {"Zürich Bus Station"},
		"Basel":               {"Basel SBB", "Basel EuroAirport"},
		"Basel HB":            {"Basel, Hochbergerstrasse"},
		"Lausanne":            {"Lausanne", "Lausanne-Flon"},
		"Gare de Lausanne":    {"Lausanne, gare"},
		"Yverdon":             {"Yverdon-les-Bains"},
		"Triengen":            {"Triengen, Dorf", "Triengen, Forum"},
		"Triengen Bahnhof":    {"Triengen, Forum"},
		"Baden Bahnhof West":  {"Baden, Bahnhof West"},
		"Bahnhofstrasse Bern": {"Bern, Bahnhofstrasse"},
		"Olten":               {"Olten"},
	} {
		var results strings.Builder
		for _, name := range names {
			results.WriteString(stopResult(name, "ref:"+name))
		}
		fake.places["<Name>"+query+"</Name>"] = results.String()
	}
	for query, want := range map[string]string{
		"Bern HB":             "Bern",
		"Bern, HB":            "Bern", // the planner has nothing for it
		"Bern hb":             "Bern",
		"Bern Bahnhof":        "Bern",
		"Bahnhof Bern":        "Bern",
		"Bern, Bahnhof":       "Bern, Bahnhof",
		"Zürich HB":           "Zürich HB",
		"Zürich Hauptbahnhof": "Zürich",
		"Zürich Main Station": "Zürich",
		"Basel HB":            "Basel SBB",
		"Gare de Lausanne":    "Lausanne",
		"Triengen Bahnhof":    "Triengen, Forum", // no railway there
		"Baden Bahnhof West":  "Baden, Bahnhof West",
		"Bahnhofstrasse Bern": "Bern, Bahnhofstrasse",
	} {
		// Its own sidecar: together the lookups pass the request limit.
		svc := loomService(t, fake, testKey, fixedNow)
		got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": query, "to": "Olten"})
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		if !strings.Contains(got, "\n"+want+" → Olten, leaving") && !strings.HasPrefix(got, want+" → Olten, leaving") {
			t.Errorf("%s is not %s:\n%.300s", query, want, got)
		}
		if query == "Bern Bahnhof" {
			contains(t, got, `"Bern Bahnhof" was read as Bern; other matches: Bern, Bahnhof.`)
		}
	}

	// A board keeps the bus stop, with the railway station beside it.
	svc := loomService(t, fake, testKey, fixedNow)
	for query, note := range map[string]string{
		"Bern Bahnhof": `"Bern Bahnhof" was read as Bern, Bahnhof; other matches: Bern.`,
		"Bern HB":      `"Bern HB" was read as Bern.`,
	} {
		got, err := svc.CallTool(context.Background(), departuresName, map[string]any{"stop": query})
		if err != nil && !strings.Contains(err.Error(), note) {
			t.Errorf("board of %s: %v", query, err)
		} else if err == nil {
			contains(t, got, note)
		}
	}
	// A planner that fails says nothing of the stop: no other one is taken.
	fake.mu.Lock()
	fake.status = http.StatusServiceUnavailable
	fake.mu.Unlock()
	if got, err := svc.CallTool(context.Background(), departuresName, map[string]any{"stop": "Bern, Bahnhof"}); err == nil {
		t.Errorf("a failed lookup of Bern, Bahnhof answered:\n%.300s", got)
	}

	for query, town := range map[string]string{"gare d'Yverdon": "Yverdon", "Stazione di Lugano": "Lugano", "8001 Zürich HB": "", "Bern": "", "Station": ""} {
		if got := stationTown(query); got != town {
			t.Errorf("stationTown(%q) = %q, want %q", query, got, town)
		}
	}
}

// A guess names the other kind's matches too, and an exact name of the second
// kind beats a fuzzy one of the first.
func TestBothKindsAreLookedUp(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip
	fake.places["<Name>Baden 5</Name></InitialInput><Restrictions><Type>address"] = stopResult("Badenerstrasse 5", "")
	fake.places["<Name>Baden 5</Name></InitialInput><Restrictions><Type>stop"] = stopResult("Baden", "ch:1:sloid:3504")
	fake.places["<Name>Kunsthaus</Name></InitialInput><Restrictions><Type>stop"] = stopResult("Zürich, Kunsthaus", "ch:1:sloid:9")
	fake.places["<Name>Kunsthaus</Name></InitialInput><Restrictions><Type>address"] = stopResult("Kunsthaus", "")
	svc := loomService(t, fake, testKey, fixedNow)
	got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Baden 5", "to": "Bern"})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got, `"Baden 5" was read as Badenerstrasse 5; other matches: Baden.`)
	got, err = svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Kunsthaus", "to": "Bern"})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got, "Kunsthaus → Bern")
	if strings.Contains(got, "Zürich, Kunsthaus") {
		t.Fatalf("the fuzzy stop won:\n%s", got)
	}
}

// With a latest arrival and more trips than asked for, the last to arrive stays.
func TestArriveByKeepsTheClosest(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip // arrivals 12:37 and 12:50
	svc := loomService(t, fake, testKey, fixedNow)
	got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{
		"from": "Baden", "to": "Bern", "time": "13:00", "arrive_by": true, "max_results": 1.0})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got, "Connection 1: 11:52 → 12:50")
	if strings.Contains(got, "12:37") {
		t.Fatalf("the earlier one stayed:\n%s", got)
	}
}

func TestValidity(t *testing.T) {
	at := func(day, hour int) time.Time { return time.Date(2026, 12, day, hour, 0, 0, 0, time.UTC) }
	period := func(from, to time.Time) ojpPeriod { return ojpPeriod{Start: from, End: &to} }
	nights := []ojpPeriod{period(at(21, 22), at(22, 5)), period(at(22, 22), at(23, 5)), period(at(23, 22), at(24, 5))}
	for name, tc := range map[string]struct {
		periods []ojpPeriod
		from    time.Time
		want    string
	}{
		"current night": {nights, at(22, 23), "valid until Wed 23 Dec 2026 05:00"},
		"next night":    {nights, at(23, 9), "valid from Wed 23 Dec 2026 22:00 until Thu 24 Dec 2026 05:00"},
		"over":          {nights, at(25, 9), "valid until Thu 24 Dec 2026 05:00"},
		"open":          {[]ojpPeriod{{Start: at(1, 0)}}, at(23, 9), ""},
		"open, to come": {[]ojpPeriod{{Start: at(28, 0)}}, at(23, 9), "valid from Mon 28 Dec 2026 00:00"},
		"none":          {nil, at(23, 9), ""},
	} {
		if got := strings.Join(validity(tc.periods, time.UTC, window{tc.from, tc.from.Add(time.Hour)}), ""); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestDepartures(t *testing.T) {
	event := func(name, when, estimated, extra string) string {
		return `<StopEventResult><StopEvent><ThisCall><CallAtStop><StopPointName><Text xml:lang="de">` + name + `</Text></StopPointName>` +
			quay("PlannedQuay", "1") + times("ServiceArrival", when, estimated) + times("ServiceDeparture", when, estimated) + extra +
			`</CallAtStop></ThisCall><Service><Mode><PtMode>rail</PtMode></Mode><PublishedServiceName><Text xml:lang="de">S12</Text></PublishedServiceName>` +
			`<OriginText><Text xml:lang="de">Brugg AG</Text></OriginText><DestinationText><Text xml:lang="de">Schaffhausen</Text></DestinationText></Service></StopEvent></StopEventResult>`
	}
	fake := newFake()
	fake.board = "<StopEventResponseContext><Situations>" + situation("s", "fr", "Travaux", "") + "</Situations></StopEventResponseContext>" +
		event("Baden", "09:47", "09:49:59", refs("s")) + event("Baden, Postautostation", "09:50", "", "<NotServicedStop>true</NotServicedStop>")
	svc := loomService(t, fake, testKey, fixedNow)
	got, err := svc.CallTool(context.Background(), departuresName, map[string]any{"stop": "Baden", "time": "10:45", "max_results": 2.0})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got, "Departures from Baden from Wed 23 Dec 2026 10:45", "- 10:47 (+2 min) S12 to Schaffhausen, platform 1 [disruption A]\n",
		"- 10:50 S12 to Schaffhausen, at Baden, Postautostation, platform 1, STOP NOT SERVED\n", "A: Travaux")
	contains(t, fake.sent("OJPStopEventRequest")[0], "<StopEventType>departure</StopEventType>", "<DepArrTime>2026-12-23T09:45:00Z</DepArrTime>")
	got, err = svc.CallTool(context.Background(), departuresName, map[string]any{"stop": "Baden", "arrivals": true})
	if err != nil {
		t.Fatal(err)
	}
	contains(t, got, "Arrivals at Baden", "S12 from Brugg AG")
}

// The same question within the feed's interval is one request; places stay.
func TestAnswersAreKept(t *testing.T) {
	fake := newFake()
	fake.trips = disruptedTrip
	var mu sync.Mutex
	clock := testNow
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return clock
	}
	svc := loomService(t, fake, testKey, now)
	ask := func() {
		t.Helper()
		if _, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Baden", "to": "Bern", "time": "2026-12-23T12:00"}); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	ask()
	if n := len(fake.sent("OJPTripRequest")); n != 1 {
		t.Fatalf("%d trip requests, want one kept", n)
	}
	mu.Lock()
	clock = clock.Add(liveTTL)
	mu.Unlock()
	ask()
	if trips, places := len(fake.sent("OJPTripRequest")), len(fake.sent("OJPLocationInformationRequest")); trips != 2 || places != 2 {
		t.Fatalf("%d trip and %d place requests, want 2 and 2", trips, places)
	}
}

func TestNothingFound(t *testing.T) {
	for name, tc := range map[string]struct{ delivery, want string }{
		"empty": {"", "nothing found"},
		"code":  {"<TripResult><ErrorCondition><TripProblemType>TRIP_NOTRIPFOUND</TripProblemType></ErrorCondition></TripResult>", "nothing found."},
		"date":  {"<siri:ErrorCondition><TripProblemType>TRIP_DATEOUTOFRANGE</TripProblemType></siri:ErrorCondition>", "outside the timetable"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFake()
			fake.trips = tc.delivery
			svc := loomService(t, fake, testKey, fixedNow)
			got, err := svc.CallToolResult(context.Background(), connectionsName, map[string]any{"from": "Baden", "to": "Bern"})
			if err != nil {
				t.Fatal(err)
			}
			contains(t, got.Text, "No connection from Baden to Bern", tc.want)
			if len(got.Sources) != 0 {
				t.Errorf("sources %+v", got.Sources)
			}
		})
	}
	fake := newFake()
	svc := loomService(t, fake, testKey, fixedNow)
	if got, err := svc.CallTool(context.Background(), departuresName, map[string]any{"stop": "Baden"}); err != nil || !strings.Contains(got, "No service at Baden") {
		t.Fatalf("empty board: %q, %v", got, err)
	}
}

// A failure sent with status 200 is an error, never "no train runs".
func TestFailureInsideAnAnswer(t *testing.T) {
	for condition, want := range map[string]string{
		"<siri:OtherError><siri:ErrorText>backend unavailable</siri:ErrorText></siri:OtherError>": "provider reported an error",
		"<TripProblemType>TRIP_ORIGINUNKNOWN</TripProblemType>":                                   "provider reported TRIP_ORIGINUNKNOWN",
	} {
		fake := newFake()
		fake.trips = "<siri:ErrorCondition>" + condition + "</siri:ErrorCondition>"
		svc := loomService(t, fake, testKey, fixedNow)
		if got, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Baden", "to": "Bern"}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q, %v, want the error %q", got, err, want)
		}
	}
}

// Every failure is an error the model can read, and none carries the key.
func TestProviderFailures(t *testing.T) {
	for want, fake := range map[string]*fakeOJP{
		"refused the API key":     {status: http.StatusForbidden},
		"too many timetable":      {status: http.StatusTooManyRequests},
		"returned 500":            {status: http.StatusInternalServerError},
		"no readable answer":      {raw: "not xml <"},
		"answer is too large":     {raw: strings.Repeat(" ", maxProviderBody+1)},
		`looking up "Baden" fail`: {status: http.StatusBadGateway},
	} {
		t.Run(want, func(t *testing.T) {
			svc := loomService(t, fake, testKey, fixedNow)
			_, err := svc.CallTool(context.Background(), connectionsName, map[string]any{"from": "Baden", "to": "Bern"})
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), testKey) {
				t.Fatalf("err = %v, want %q and no key", err, want)
			}
		})
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	planner := newOJP(config{ojpURL: dead.URL, ojpKey: testKey}, http.DefaultClient, "test", fixedNow)
	if _, err := planner.places(context.Background(), "Bern", "de", []string{"stop"}); err == nil || err.Error() != "timetable provider unreachable" {
		t.Fatalf("dead provider: %v", err)
	}
}

// The free plan's limit is kept on this side: past the burst a request waits
// for its turn, a crowd is refused, and no minute sees more than 50.
func TestRequestLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		planner := newOJP(config{ojpKey: testKey}, http.DefaultClient, "test", time.Now)
		start := time.Now()
		for i := range requestBurst {
			if err := planner.turn(context.Background()); err != nil {
				t.Fatalf("request %d: %v", i+1, err)
			}
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("the burst waited %v", waited)
		}
		sent := requestBurst
		for time.Since(start) < time.Minute {
			if err := planner.turn(context.Background()); err != nil {
				t.Fatalf("queued request: %v", err)
			}
			sent++
		}
		if sent > 51 { // the last one goes out as the minute ends
			t.Fatalf("%d requests in a minute", sent)
		}
		gone, cancel := context.WithCancel(context.Background())
		cancel()
		if err := planner.turn(gone); !errors.Is(err, context.Canceled) {
			t.Fatalf("a caller that left: %v", err)
		}
	})
	// The limiter's clock stands still: no turn ever comes.
	synctest.Test(t, func(t *testing.T) {
		planner := newOJP(config{ojpKey: testKey}, http.DefaultClient, "test", fixedNow)
		for range requestBurst {
			if err := planner.turn(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if err := planner.turn(context.Background()); !errors.Is(err, errBusy) {
			t.Fatalf("no turn in sight: %v", err)
		}
	})
}

// Changing trains in one station is a change, not a walk to the place the
// traveller already is at, and needs no footpath credit.
func TestChangeInOneStation(t *testing.T) {
	stop := func(name string) ojpText { return ojpText{{Lang: "de", Text: name}} }
	ride := func(from, to string) *ojpTimedLeg {
		return &ojpTimedLeg{Board: ojpCall{Stop: stop(from)}, Alight: ojpCall{Stop: stop(to)}, Service: ojpService{Name: stop("IC1")}}
	}
	trip := ojpTrip{Transfers: 1, Legs: make([]ojpLeg, 3)}
	trip.Legs[0].Timed = ride("Baden", "Olten")
	trip.Legs[1].Transfer = &ojpWalk{End: stop("Olten"), Duration: "PT4M"}
	trip.Legs[2].Timed = ride("Olten", "Bern")
	tr := &transit{zone: time.UTC}
	got := tr.renderTrips(match{}, match{}, testNow, false, "de", tripAnswer{trips: []ojpTrip{trip}})
	contains(t, got.Text, "- change at Olten, 4 min on foot\n", "1 transfer")
	if len(got.Sources) != 1 {
		t.Fatalf("sources %+v", got.Sources)
	}
}

func TestBadArguments(t *testing.T) {
	fake := newFake()
	svc := loomService(t, fake, testKey, fixedNow)
	for want, args := range map[string]map[string]any{
		"from is required":         {"from": " ", "to": "Bern"},
		"time must be":             {"from": "Baden", "to": "Bern", "time": "tomorrow"},
		"max_results must be":      {"from": "Baden", "to": "Bern", "max_results": 1.5},
		"are the same place":       {"from": "Baden", "to": "Baden"},
		"no valid latitude,longit": {"from": "95.0, 7.4", "to": "Bern"},
	} {
		if _, err := svc.CallTool(context.Background(), connectionsName, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
	if n := len(fake.sent("OJPTripRequest")); n != 0 {
		t.Fatalf("%d trip requests for bad arguments", n)
	}
}

// Without the provider's key the sidecar serves no tool, and loom boots.
func TestNoKeyNoTool(t *testing.T) {
	svc := loomService(t, newFake(), "", fixedNow)
	if len(svc.Tools()) != 0 {
		t.Fatalf("tools %+v", svc.Tools())
	}
}

// More notices than are worth their tokens: the ones on a ride come first,
// the rest is counted.
func TestNoticesAreCapped(t *testing.T) {
	var all []ojpSituation
	for i := range maxNotices + 3 {
		all = append(all, ojpSituation{Number: fmt.Sprint(i), Summary: ojpText{{Lang: "de", Text: fmt.Sprintf("Meldung %d.", i)}}})
	}
	full := newNotices(all, "de", time.UTC, window{})
	for i := range maxNotices {
		full.mark([]string{fmt.Sprint(i)})
	}
	if got := full.mark([]string{"0", "9"}) + full.mark([]string{"10"}); got != " [disruption A, notice left out] [disruption notice left out]" {
		t.Fatalf("past the last letter: %q", got)
	}
	n := newNotices(append(all, all[0]), "it", time.UTC, window{})
	if got := n.mark([]string{"10", "unknown", "10"}, []string{"9"}); got != " [disruption A, B]" {
		t.Fatalf("mark = %q", got)
	}
	text := n.text()
	contains(t, text, "A: Meldung 10.", "B: Meldung 9.", "- Meldung 5.", "3 more notices left out.")
	if strings.Contains(text, "Meldung 6.") {
		t.Fatalf("more than %d notices:\n%s", maxNotices, text)
	}
}

func TestMinutes(t *testing.T) {
	for iso, want := range map[string]int{"PT56M": 56, "PT1H14M": 74, "P1DT2H": 1560, "PT45S": 0, "PT2M30S": 2, "": 0, "soon": 0} {
		if got := minutes(iso); got != want {
			t.Errorf("minutes(%q) = %d, want %d", iso, got, want)
		}
	}
}
