package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trick77/loom/internal/mcp"
	"github.com/trick77/ship/kit/ratelimit"
)

var reverseName = mcp.ExposedToolName(mcp.WeatherServer, mcp.WeatherReverseGeocodeTool)

// fakeReverse answers the reverse lookup like the map provider and the
// place-name search like the weather provider: two towns named Baden, the
// German one first.
type fakeReverse struct {
	reverses, searches atomic.Int32
	// address is the reverse lookup's answer; "" answers it found nothing.
	address string
	mu      sync.Mutex
	queries []string
}

func (f *fakeReverse) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.queries = append(f.queries, r.URL.Path+"?"+r.URL.RawQuery)
		f.mu.Unlock()
		switch r.URL.Path {
		case "/reverse":
			f.reverses.Add(1)
			if f.address == "" {
				_, _ = w.Write([]byte(`{"error":"Unable to geocode"}`))
				return
			}
			_, _ = w.Write([]byte(`{"lat":"47.4801","lon":"8.3158","address":` + f.address + `}`))
		case "/v1/search":
			f.searches.Add(1)
			towns := map[string][]string{
				"Baden": {
					`{"name":"Baden-Baden","latitude":48.76,"longitude":8.24,"timezone":"Europe/Berlin","country":"Deutschland","country_code":"DE","admin1":"Baden-Württemberg"}`,
					`{"name":"Baden","latitude":47.47,"longitude":8.31,"timezone":"Europe/Zurich","country":"Schweiz","country_code":"CH","admin1":"Aargau"}`,
				},
			}[r.URL.Query().Get("name")]
			var results []string
			for _, town := range towns {
				if cc := r.URL.Query().Get("countryCode"); cc == "" || strings.Contains(town, `"country_code":"`+cc+`"`) {
					results = append(results, town)
				}
			}
			if len(results) == 0 {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[` + strings.Join(results, ",") + `]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *fakeReverse) query(path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.queries) - 1; i >= 0; i-- {
		if strings.HasPrefix(f.queries[i], path) {
			return f.queries[i]
		}
	}
	return ""
}

func reverseService(t *testing.T, provider, reverseURL string) *mcp.Service {
	t.Helper()
	cfg := config{token: testToken, forecastURL: provider, geocodingURL: provider, airQualityURL: provider, reverseURL: reverseURL}
	srv := httptest.NewServer(newServerAt(cfg, http.DefaultClient, "test", time.Now))
	t.Cleanup(srv.Close)
	svc, err := mcp.NewServiceFromConfigs(context.Background(), mcp.Config{}, mcp.Config{Servers: map[string]mcp.ServerConfig{
		mcp.WeatherServer: mcp.WeatherServerConfig(srv.URL, testToken),
	}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func noReverseWait(t *testing.T) {
	t.Helper()
	was := reverseInterval
	reverseInterval = time.Nanosecond // the throttle refuses 0
	t.Cleanup(func() { reverseInterval = was })
}

func reversePlaces(t *testing.T, text string) reverseAnswer {
	t.Helper()
	var got reverseAnswer
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, text)
	}
	return got
}

// A point is named by the map provider's town and answered as the weather
// provider's match nearest to it: the Swiss Baden, though the search lists
// the German one first.
func TestReverseGeocodeNamesTheNearestTown(t *testing.T) {
	noReverseWait(t)
	fake := &fakeReverse{address: `{"town":"Baden","county":"Bezirk Baden","state":"Aargau","country":"Schweiz","country_code":"ch"}`}
	url := fake.server(t).URL
	svc := reverseService(t, url, url)
	text, err := svc.CallTool(context.Background(), reverseName, map[string]any{"latitude": 47.47712, "longitude": 8.30851, "language": "de"})
	if err != nil {
		t.Fatal(err)
	}
	got := reversePlaces(t, text)
	want := Place{Name: "Baden", Region: "Aargau", Country: "Schweiz", CountryCode: "CH", Latitude: 47.47, Longitude: 8.31, Timezone: "Europe/Zurich"}
	if len(got.Places) != 1 || got.Places[0] != want {
		t.Fatalf("places = %+v", got.Places)
	}
	if !strings.Contains(got.Attribution.Text, "OpenStreetMap") || got.Attribution.URL == "" {
		t.Fatalf("attribution = %+v", got.Attribution)
	}
	// The point leaves rounded to about a kilometre, asked at town level,
	// under a name of its own.
	q := fake.query("/reverse")
	for _, part := range []string{"lat=47.48", "lon=8.31", "zoom=13", "accept-language=de", "format=jsonv2"} {
		if !strings.Contains(q, part) {
			t.Fatalf("reverse query %q lacks %q", q, part)
		}
	}
	if strings.Contains(q, "47.477") {
		t.Fatalf("reverse query %q carries the exact point", q)
	}
	// A point within the same kilometre is kept.
	if _, err := svc.CallTool(context.Background(), reverseName, map[string]any{"latitude": 47.4789, "longitude": 8.3112, "language": "de"}); err != nil || fake.reverses.Load() != 1 {
		t.Fatalf("repeat: %d reverse calls, %v", fake.reverses.Load(), err)
	}
}

// Nothing there (the sea): no place, not an error.
func TestReverseGeocodeFindsNothing(t *testing.T) {
	noReverseWait(t)
	fake := &fakeReverse{}
	url := fake.server(t).URL
	svc := reverseService(t, url, url)
	text, err := svc.CallTool(context.Background(), reverseName, map[string]any{"latitude": 38.0, "longitude": -12.0})
	if err != nil {
		t.Fatal(err)
	}
	if got := reversePlaces(t, text); len(got.Places) != 0 {
		t.Fatalf("places = %+v", got.Places)
	}
}

func TestReverseGeocodeErrors(t *testing.T) {
	noReverseWait(t)
	fake := &fakeReverse{}
	url := fake.server(t).URL
	svc := reverseService(t, url, url)
	if _, err := svc.CallToolResult(context.Background(), reverseName, map[string]any{"latitude": 1}); err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("no point: %v", err)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	svc = reverseService(t, url, dead.URL)
	if _, err := svc.CallTool(context.Background(), reverseName, map[string]any{"latitude": 1, "longitude": 2}); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("dead provider: %v", err)
	}
}

// Turned off, the sidecar has no reverse lookup: loom shows no button.
func TestReverseGeocodeOff(t *testing.T) {
	cfg, err := loadConfig(vars(map[string]string{"WEATHER_TOKEN": testToken, "WEATHER_REVERSE_URL": "off"}))
	if err != nil || cfg.reverseURL != "" {
		t.Fatalf("off: %q, %v", cfg.reverseURL, err)
	}
	svc := reverseService(t, "http://127.0.0.1:1", "")
	if svc.HasTool(reverseName) {
		t.Fatal("reverse lookup offered while off")
	}
}

// The map provider allows one request a second from the whole sidecar; a
// queue longer than maxWait is refused as busy, not grown.
func TestReverseLimiterSpacesCalls(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"address":{"town":"Baden"}}`))
	}))
	defer srv.Close()
	at := func(gap, maxWait time.Duration) nominatim {
		return nominatim{http: srv.Client(), url: srv.URL, limit: ratelimit.NewThrottle(gap, maxWait)}
	}
	ctx := context.Background()

	full := at(time.Hour, 0)
	if got, err := full.reverse(ctx, 47.47, 8.31, "de"); err != nil || len(got.names) != 1 {
		t.Fatalf("first: %v %v", got, err)
	}
	// The second's turn is an hour out, past the queue: refused at once.
	if _, err := full.reverse(ctx, 47.47, 8.31, "de"); !errors.Is(err, errMapBusy) {
		t.Fatalf("past the queue: %v", err)
	}
	// A caller gone before its turn asks nothing and is not told busy.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := at(time.Hour, 0).reverse(gone, 47.47, 8.31, "de"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled wait: %v", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("map provider asked %d times, want 1", n)
	}
}
