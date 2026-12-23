package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/toolkit/mcpserver"
)

const testToken = "0123456789abcdef0123456789abcdef"

// testNow is a workday, 07:30 in Switzerland.
var testNow = time.Date(2026, 12, 23, 6, 30, 0, 0, time.UTC)

// toLucerne is the A14 from Rotkreuz to Lucerne, toRotkreuz the way back.
var (
	toLucerne  = []string{"10109", "10370", "26364", "27403", "27402", "10369", "10069"}
	toRotkreuz = []string{"10069", "10369", "27402", "27403", "26364", "10370", "10109"}
)

func vars(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func TestLoadConfig(t *testing.T) {
	cfg, err := loadConfig(vars(nil))
	if err != nil || cfg.addr != defaultAddr || cfg.url != defaultURL || cfg.token != "" || cfg.countersKey != "" || cfg.situationsKey != "" {
		t.Fatalf("defaults %+v, %v", cfg, err)
	}
	cfg, err = loadConfig(vars(map[string]string{"TRAFFIC_TOKEN": testToken, "TRAFFIC_COUNTERS_KEY": "c",
		"TRAFFIC_SITUATIONS_KEY": "s", "TRAFFIC_URL": "https://tdp.example/x", "TRAFFIC_ADDR": ":9000"}))
	if err != nil || cfg.addr != ":9000" || cfg.url != "https://tdp.example/x" || cfg.token != testToken || cfg.countersKey != "c" || cfg.situationsKey != "s" {
		t.Fatalf("overrides %+v, %v", cfg, err)
	}
	for name, values := range map[string]map[string]string{
		"short token": {"TRAFFIC_TOKEN": "short"},
		"bad url":     {"TRAFFIC_URL": "tdp.example"},
	} {
		if _, err := loadConfig(vars(values)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestServerNeedsTheToken(t *testing.T) {
	for _, token := range []string{testToken, ""} {
		h, err := newServer(config{token: token, countersKey: "c"}, http.DefaultClient, "test", time.Now)
		if err != nil {
			t.Fatal(err)
		}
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
	if mcp.TrafficServer != serverName || mcp.TrafficRouteTool != routeTool || mcp.TrafficStatusTool != statusTool {
		t.Fatal("loom's traffic contract names drifted from loom-traffic's")
	}
}

// fakeTDP is the platform; the shapes are a real answer's, cut down.
type fakeTDP struct {
	mu         sync.Mutex
	asked      []string // the SOAP actions, "+since" for a changes-only pull
	situations string
	speeds     string
	refuse     string // a SOAP action answered with 403
}

func (f *fakeTDP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	action := strings.TrimPrefix(r.Header.Get("SOAPAction"), actionBase)
	key := "Bearer counters"
	if action == "pullTrafficMessages" {
		key = "Bearer situations"
	}
	if r.Header.Get("Authorization") != key || action == f.refuse {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body := map[string]string{"pullMeasurementSiteTable": testSites, "pullMeasuredData": f.speeds, "pullTrafficMessages": f.situations}[action]
	if r.Header.Get("If-Modified-Since") != "" {
		action += "+since"
	}
	f.asked = append(f.asked, action)
	_, _ = io.WriteString(w, `<S:Envelope xmlns:S="http://schemas.xmlsoap.org/soap/envelope/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns="http://datex2.eu/schema/2/2_0"><S:Body>`+body+`</S:Body></S:Envelope>`)
}

func (f *fakeTDP) count(action string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, a := range f.asked {
		if a == action {
			n++
		}
	}
	return n
}

func site(id, ahead, direction, carriageway string) string {
	value := func(index int, kind, vehicle string) string {
		return fmt.Sprintf(`<measurementSpecificCharacteristics index="%d"><measurementSpecificCharacteristics><specificMeasurementValueType>%s</specificMeasurementValueType>`+
			`<specificVehicleCharacteristics><vehicleType>%s</vehicleType></specificVehicleCharacteristics></measurementSpecificCharacteristics></measurementSpecificCharacteristics>`, index, kind, vehicle)
	}
	return `<measurementSiteRecord id="` + id + `">` + value(11, "trafficFlow", "car") + value(12, "trafficSpeed", "car") + value(22, "trafficSpeed", "lorry") +
		`<measurementSiteLocation><carriageway>` + carriageway + `</carriageway><alertCDirectionCoded>` + direction + `</alertCDirectionCoded><specificLocation>` + ahead +
		`</specificLocation></measurementSiteLocation></measurementSiteRecord>`
}

var testSites = site("CH:0541.01", "10370", negative, "mainCarriageway") + site("CH:0541.02", "10370", negative, "mainCarriageway") +
	site("CH:0541.03", "10109", positive, "mainCarriageway") + site("CH:0694.01", "27403", negative, "mainCarriageway") +
	site("CH:0167.01", "10369", negative, "mainCarriageway") + site("CH:0167.09", "10369", negative, "exitSlipRoad") +
	site("ZH.CH:12.01", "10109", negative, "mainCarriageway") + site("CH:0001.01", "99999", negative, "mainCarriageway")

func speed(id string, flow, kmh int, at time.Time) string {
	return fmt.Sprintf(`<siteMeasurements><measurementSiteReference id="%s"/><measurementTimeDefault>%s</measurementTimeDefault>`+
		`<measuredValue index="11"><measuredValue><basicData><vehicleFlow><vehicleFlowRate>%d</vehicleFlowRate></vehicleFlow></basicData></measuredValue></measuredValue>`+
		`<measuredValue index="12"><measuredValue><basicData><averageVehicleSpeed><speed>%d</speed></averageVehicleSpeed></basicData></measuredValue></measuredValue>`+
		`<measuredValue index="22"><measuredValue><basicData><averageVehicleSpeed><speed>80</speed></averageVehicleSpeed></basicData></measuredValue></measuredValue></siteMeasurements>`,
		id, at.Format("2006-01-02T15:04:05.000000Z"), flow, kmh)
}

const brokenCounter = `<siteMeasurements><measurementSiteReference id="CH:0167.01"/><measurementTimeDefault>2026-12-23T06:29:00Z</measurementTimeDefault>` +
	`<measuredValue index="12"><measuredValue><basicData><averageVehicleSpeed><dataError>true</dataError><speed>146</speed></averageVehicleSpeed></basicData></measuredValue></measuredValue></siteMeasurements>`

type message struct {
	id, kind, extra, direction string
	points                     []string
	start, changed             time.Time
	periods                    string
}

func (m message) xml() string {
	loc := ""
	for _, p := range m.points {
		loc += "<specificLocation>" + p + "</specificLocation>"
	}
	if m.changed.IsZero() {
		m.changed = testNow.Add(-10 * time.Minute)
	}
	if m.start.IsZero() {
		m.start = m.changed
	}
	return `<situation id="` + m.id + `"><situationRecord xsi:type="dx223:` + m.kind + `"><situationRecordVersionTime>` + m.changed.Format(time.RFC3339) +
		`</situationRecordVersionTime><validity><validityStatus>active</validityStatus><overallStartTime>` + m.start.Format(time.RFC3339) + `</overallStartTime>` + m.periods +
		`</validity><alertCDirectionCoded>` + m.direction + `</alertCDirectionCoded>` + loc + m.extra + `</situationRecord></situation>`
}

func validFrom(start, end time.Time) string {
	return `<validPeriod><startOfPeriod>` + start.Format(time.RFC3339) + `</startOfPeriod><endOfPeriod>` + end.Format(time.RFC3339) + `</endOfPeriod></validPeriod>`
}

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func testServer(t *testing.T, f *fakeTDP, cfg config) (mcpserver.Server, *clock) {
	t.Helper()
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	cfg.url = ts.URL
	roads, err := loadRoads(pointsCSV)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{at: testNow}
	return mcpServer(cfg, roads, ts.Client(), "test", c.now), c
}

var bothKeys = config{countersKey: "counters", situationsKey: "situations"}

func call(t *testing.T, s mcpserver.Server, name string, args, into any) mcpserver.Result {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(s.Tools, func(tool mcpserver.Tool) bool { return tool.Name == name })
	if i < 0 {
		t.Fatalf("no tool %s", name)
	}
	res := s.Tools[i].Run(context.Background(), raw)
	if into != nil {
		if res.IsError {
			t.Fatalf("%s: %s", name, res.Text)
		}
		if err := json.Unmarshal([]byte(res.Text), into); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func status(t *testing.T, s mcpserver.Server, points []string) statusReply {
	t.Helper()
	var out statusReply
	call(t, s, statusTool, map[string]any{"points": points}, &out)
	return out
}

func TestNoToolWithoutTheCountersKey(t *testing.T) {
	if s, _ := testServer(t, &fakeTDP{}, config{situationsKey: "situations"}); len(s.Tools) != 0 {
		t.Fatalf("tools = %d", len(s.Tools))
	}
}

func TestResolveRoute(t *testing.T) {
	s, _ := testServer(t, &fakeTDP{}, bothKeys)
	rotkreuz, lucerne, geneva := [2]float64{47.141, 8.431}, [2]float64{47.050, 8.306}, [2]float64{46.204, 6.143}
	ask := func(road string, from, to [2]float64) routeReply {
		var out routeReply
		call(t, s, routeTool, map[string]any{"road": road, "from_latitude": from[0], "from_longitude": from[1], "to_latitude": to[0], "to_longitude": to[1]}, &out)
		return out
	}
	codes := func(r routeReply) []string {
		var out []string
		for _, p := range r.Points {
			out = append(out, p.Code)
		}
		return out
	}
	for _, road := range []string{"A14", "a 14", "Autobahn A14"} {
		if r := ask(road, rotkreuz, lucerne); r.Road != "A14" || !slices.Equal(codes(r), toLucerne) {
			t.Errorf("%s: %+v", road, r)
		}
	}
	// No road named: the one clearly nearest, else those to choose from.
	if r := ask("", rotkreuz, lucerne); r.Road != "A14" || !slices.Equal(codes(r), toLucerne) {
		t.Errorf("no road named: %+v", r)
	}
	if r := ask("", [2]float64{47.172, 8.517}, [2]float64{47.367, 8.55}); r.Road != "" || len(r.Points) != 0 || !slices.Equal(r.Roads, []string{"A4", "A3"}) {
		t.Errorf("Zug to Zurich: %+v", r)
	}
	if r := ask("A14", lucerne, rotkreuz); !slices.Equal(codes(r), toRotkreuz) {
		t.Errorf("way back: %+v", r)
	}
	if r := ask("A14", rotkreuz, geneva); r.Road != "" || len(r.Points) != 0 {
		t.Errorf("a town off the road: %+v", r)
	}
	if r := ask("Kantonsstrasse", rotkreuz, lucerne); r.Road != "" {
		t.Errorf("no motorway named: %+v", r)
	}
}

func TestStationsAlongTheRoute(t *testing.T) {
	minute := testNow.Add(-time.Minute)
	f := &fakeTDP{speeds: speed("CH:0541.01", 300, 60, minute) + speed("CH:0541.02", 100, 100, minute) + speed("CH:0541.03", 100, 110, minute) +
		speed("CH:0694.01", 100, 95, testNow.Add(-time.Hour)) + brokenCounter + speed("CH:0167.09", 100, 40, minute) + speed("ZH.CH:12.01", 100, 90, minute)}
	s, _ := testServer(t, f, bothKeys)
	// The lanes weigh by their cars; the silent, the broken, the slip road's
	// and the one before the route's start are left out.
	got := status(t, s, toLucerne)
	if len(got.Stations) != 1 || got.Stations[0].ID != "CH:0541" || got.Stations[0].Speed != 70 || got.Stations[0].Flow != 400 || got.Stations[0].Ahead != "10370" {
		t.Fatalf("to Lucerne: %+v", got.Stations)
	}
	got = status(t, s, toRotkreuz)
	if len(got.Stations) != 1 || got.Stations[0].Speed != 110 {
		t.Fatalf("to Rotkreuz: %+v", got.Stations)
	}
	if n := f.count("pullMeasuredData"); n != 1 {
		t.Fatalf("%d requests for one minute", n)
	}
}

func TestIncidentsOnTheRoute(t *testing.T) {
	old := testNow.Add(-21 * 24 * time.Hour)
	next := testNow.Add(17 * 24 * time.Hour)
	works := `</situationRecord><situationRecord xsi:type="dx223:MaintenanceWorks"><specificLocation>10370</specificLocation><specificLocation>27403</specificLocation>`
	closed := `<roadOrCarriagewayOrLaneManagementType>roadClosed</roadOrCarriagewayOrLaneManagementType>`
	lane := `<roadOrCarriagewayOrLaneManagementType>laneClosures</roadOrCarriagewayOrLaneManagementType>`
	queue := `<abnormalTrafficType>stationaryTraffic</abnormalTrafficType>`
	for _, c := range []struct {
		name string
		m    message
		want string
	}{
		{"accident", message{kind: "Accident", direction: negative, points: []string{"27403", "10370"}}, "accident Gisikon-Root-Buchrain"},
		{"at one point, both ways", message{kind: "Accident", direction: bothWays, points: []string{"27403"}}, "accident Buchrain-Buchrain"},
		{"other direction", message{kind: "Accident", direction: positive, points: []string{"10370", "27403"}}, ""},
		{"other road", message{kind: "Accident", direction: negative, points: []string{"10106", "10565"}}, ""},
		{"no motorway", message{kind: "Accident", direction: bothWays, points: []string{"21844", "21843"}}, ""},
		{"cancelled", message{kind: "Accident", direction: negative, points: []string{"27403", "10370"}, extra: "<cancel>true</cancel>"}, ""},
		{"forgotten breakdown", message{kind: "VehicleObstruction", direction: negative, points: []string{"27403", "10370"}, changed: old,
			extra: "<vehicleObstructionType>brokenDownVehicle</vehicleObstructionType>"}, ""},
		{"breakdown", message{kind: "VehicleObstruction", direction: negative, points: []string{"27403", "10370"},
			extra: "<vehicleObstructionType>brokenDownVehicle</vehicleObstructionType>"}, "breakdown Gisikon-Root-Buchrain"},
		{"convoy next month", message{kind: "VehicleObstruction", direction: bothWays, points: []string{"27403", "10370"}, periods: validFrom(next, next.Add(24*time.Hour))}, ""},
		{"long closure", message{kind: "RoadOrCarriagewayOrLaneManagement", direction: negative, points: []string{"27403", "10370"}, extra: closed, changed: testNow.Add(-48 * time.Hour)}, "closure Gisikon-Root-Buchrain"},
		{"planned closure", message{kind: "RoadOrCarriagewayOrLaneManagement", direction: negative, points: []string{"27403", "10370"}, extra: closed + works}, "roadworks Gisikon-Root-Buchrain"},
		{"the queue is over, the accident is not", message{kind: "Accident", direction: negative, points: []string{"27403", "10370"},
			extra: `</situationRecord><situationRecord xsi:type="dx223:AbnormalTraffic"><cancel>true</cancel><specificLocation>10370</specificLocation>` + queue}, "accident Gisikon-Root-Buchrain"},
		{"one lane", message{kind: "RoadOrCarriagewayOrLaneManagement", direction: negative, points: []string{"27403", "10370"}, extra: lane}, "lane Gisikon-Root-Buchrain"},
		{"planned lane closure", message{kind: "RoadOrCarriagewayOrLaneManagement", direction: negative, points: []string{"27403", "10370"}, extra: lane + works}, "roadworks Gisikon-Root-Buchrain"},
		{"roadworks now", message{kind: "MaintenanceWorks", direction: negative, points: []string{"10369"}, changed: old, periods: validFrom(old, next)}, "roadworks Emmen-Süd-Emmen-Süd"},
		{"roadworks ahead", message{kind: "MaintenanceWorks", direction: negative, points: []string{"10369"}, periods: validFrom(next, next.Add(5*time.Hour))}, ""},
		{"queue", message{kind: "AbnormalTraffic", direction: negative, points: []string{"10069", "10370"}, extra: queue}, "queue Gisikon-Root-Verzweigung Rotsee"},
		{"unknown kind", message{kind: "CarParks", direction: negative, points: []string{"10369"}}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.m.id = "s1"
			s, _ := testServer(t, &fakeTDP{situations: c.m.xml()}, bothKeys)
			got := status(t, s, toLucerne)
			text := ""
			for _, i := range got.Incidents {
				text += i.Kind + " " + i.From + "-" + i.To
			}
			if text != c.want || !got.IncidentsKnown {
				t.Fatalf("got %q, want %q", text, c.want)
			}
		})
	}
}

// A stretch that enters the route lies on it from where it joins.
func TestIncidentIsClippedToTheRoute(t *testing.T) {
	m := message{id: "s1", kind: "Accident", direction: negative, points: []string{"10369", "10109"}}
	s, _ := testServer(t, &fakeTDP{situations: m.xml()}, bothKeys)
	got := status(t, s, toLucerne[2:5])
	if len(got.Incidents) != 1 || got.Incidents[0].From != "St. Katharina" || got.Incidents[0].To != "Rathausen-Tunnel" {
		t.Fatalf("%+v", got.Incidents)
	}
	if got := status(t, s, toLucerne[5:]); len(got.Incidents) != 0 {
		t.Fatalf("touching the end only: %+v", got.Incidents)
	}
}

// After a whole pull only changes are asked for: they add, replace and
// cancel; a day later, or after a gap, everything is read anew.
func TestMessagesArePulledAsChanges(t *testing.T) {
	first := message{id: "s1", kind: "Accident", direction: negative, points: []string{"27403", "10370"}}
	second := message{id: "s2", kind: "GeneralObstruction", direction: negative, points: []string{"10369"}}
	f := &fakeTDP{situations: first.xml()}
	s, c := testServer(t, f, bothKeys)
	ids := func() string {
		out := ""
		for _, i := range status(t, s, toLucerne).Incidents {
			out += i.ID
		}
		return out
	}
	set := func(xml string) { f.mu.Lock(); f.situations = xml; f.mu.Unlock(); c.add(2 * time.Minute) }
	if got := ids(); got != "s1" {
		t.Fatalf("whole pull: %q", got)
	}
	set(second.xml())
	if got := ids(); got != "s1s2" {
		t.Fatalf("an addition: %q", got)
	}
	first.extra = "<cancel>true</cancel>"
	set(first.xml())
	if got := ids(); got != "s2" {
		t.Fatalf("a cancellation: %q", got)
	}
	if whole, changes := f.count("pullTrafficMessages"), f.count("pullTrafficMessages+since"); whole != 1 || changes != 2 {
		t.Fatalf("whole %d, changes %d", whole, changes)
	}
	c.add(time.Hour)
	if got := ids(); got != "" || f.count("pullTrafficMessages") != 2 {
		t.Fatalf("after a gap: %q, whole pulls %d", got, f.count("pullTrafficMessages"))
	}
}

func TestOneServiceFailingLeavesTheOther(t *testing.T) {
	accident := message{id: "s1", kind: "Accident", direction: negative, points: []string{"10369"}}
	speeds := speed("CH:0541.01", 300, 60, testNow)
	s, _ := testServer(t, &fakeTDP{situations: accident.xml(), speeds: speeds, refuse: "pullTrafficMessages"}, bothKeys)
	if got := status(t, s, toLucerne); len(got.Stations) != 1 || !got.StationsKnown || got.IncidentsKnown {
		t.Fatalf("messages refused: %+v", got)
	}
	first := s
	s, _ = testServer(t, &fakeTDP{situations: accident.xml(), speeds: speeds, refuse: "pullMeasuredData"}, bothKeys)
	if got := status(t, s, toLucerne); len(got.Stations) != 0 || got.StationsKnown || len(got.Incidents) != 1 || !got.IncidentsKnown {
		t.Fatalf("counters refused: %+v", got)
	}
	s, _ = testServer(t, &fakeTDP{speeds: speeds, refuse: "pullMeasuredData"}, config{countersKey: "counters"})
	res := call(t, s, statusTool, map[string]any{"points": toLucerne}, nil)
	if ok := call(t, first, statusTool, map[string]any{"points": toLucerne}, nil); len(ok.Sources) != 1 || !strings.Contains(ok.Sources[0].Title, "FEDRO") {
		t.Fatalf("credit = %+v", ok.Sources)
	}
	if !res.IsError || !strings.Contains(res.Text, "TRAFFIC_COUNTERS_KEY") || strings.Contains(res.Text, "Bearer") {
		t.Fatalf("nothing left: %+v", res)
	}
}

func TestStatusRejectsBadPoints(t *testing.T) {
	s, _ := testServer(t, &fakeTDP{}, bothKeys)
	for name, points := range map[string][]string{"one": {"10370"}, "unknown": {"1", "2"}, "a gap": {"10109", "27403"}} {
		if res := call(t, s, statusTool, map[string]any{"points": points}, nil); !res.IsError {
			t.Errorf("%s: %s", name, res.Text)
		}
	}
}
