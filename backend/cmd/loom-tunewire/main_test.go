package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/loom/internal/loomuser"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/toolkit/applemusic"
	"github.com/trick77/toolkit/mcpserver"
)

const testToken = "0123456789abcdef0123456789abcdef"

// testUser is the loom user every test call is made for.
const testUser = "usr_test"

// userCtx is a tool call's context for testUser.
func userCtx() context.Context { return mcpserver.WithUser(context.Background(), testUser) }

var now = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// fakeAPI answers like Apple for the token "good"; "bad" is refused.
type fakeAPI struct {
	mu         sync.Mutex
	playlists  []applemusic.Playlist
	tracks     map[string][]applemusic.Track
	items      []applemusic.Item
	down       error // every call fails with it
	refuse     bool  // even "good" is refused now
	truncated  bool  // lists say there is more
	searched   []string
	listCalls  int
	lastTok    string                    // the token the last call used
	storefront string                    // what Storefront answers; "ch" when empty
	sizeHook   func(ctx context.Context) // runs inside LibrarySize, mid-check

	// Listening (listening_test.go, releases_test.go).
	recent, heavy, added []applemusic.Item
	recs                 []applemusic.Recommendation
	mix                  map[string][]applemusic.Item // catalog playlist id → tracks
	listenErr            map[string]error             // method name → its failure
	libArtists           []applemusic.Artist
	libTruncated         bool
	catalogIDs           map[string]string          // library artist id → catalog id
	latest               map[string]applemusic.Item // catalog artist id → latest release
	latestErr            map[string]error
	calls                map[string]int
	mixStorefront        string
	latestStorefront     string
	tracksStorefront     string // the storefront PlaylistTracks was called with
	addedStorefront      string // the storefront RecentlyAdded was called with
}

// listen runs the shared part of a listening call: the token check, the
// count, the method's own failure.
func (f *fakeAPI) listen(name, tok string) error {
	if err := f.check(tok); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name]++
	return f.listenErr[name]
}

func (f *fakeAPI) called(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

func (f *fakeAPI) RecentlyPlayed(_ context.Context, tok string) ([]applemusic.Item, error) {
	if err := f.listen("recent", tok); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recent, nil
}

func (f *fakeAPI) HeavyRotation(_ context.Context, tok string) ([]applemusic.Item, error) {
	if err := f.listen("heavy", tok); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heavy, nil
}

func (f *fakeAPI) RecentlyAdded(_ context.Context, tok, sf string) ([]applemusic.Item, error) {
	if err := f.listen("added", tok); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addedStorefront = sf
	return f.added, nil
}

func (f *fakeAPI) Recommendations(_ context.Context, tok string) ([]applemusic.Recommendation, error) {
	if err := f.listen("recs", tok); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.recs, nil
}

func (f *fakeAPI) CatalogPlaylistTracks(_ context.Context, tok, sf, id string) ([]applemusic.Item, error) {
	if err := f.listen("mix", tok); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mixStorefront = sf
	return f.mix[id], nil
}

func (f *fakeAPI) LibraryArtists(_ context.Context, tok string) ([]applemusic.Artist, bool, error) {
	if err := f.listen("artists", tok); err != nil {
		return nil, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.libArtists, f.libTruncated, nil
}

func (f *fakeAPI) ArtistCatalogID(_ context.Context, tok, id string) (string, error) {
	if err := f.listen("catalogID", tok); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.catalogIDs[id], nil
}

// LatestRelease needs no user token, like Apple's.
func (f *fakeAPI) LatestRelease(ctx context.Context, sf, id string) (applemusic.Item, bool, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls["latest"]++
	f.latestStorefront = sf
	err, down := f.latestErr[id], f.down
	it, ok := f.latest[id]
	f.mu.Unlock()
	if down != nil {
		return applemusic.Item{}, false, down
	}
	if err != nil {
		return applemusic.Item{}, false, err
	}
	if err := ctx.Err(); err != nil {
		return applemusic.Item{}, false, err
	}
	return it, ok, nil
}

func (f *fakeAPI) check(tok string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastTok = tok
	if f.down != nil {
		return f.down
	}
	// "good" and any "good-…" are real tokens: two users, two tokens.
	if !strings.HasPrefix(tok, "good") || f.refuse {
		return applemusic.ErrUserTokenExpired
	}
	return nil
}

func (f *fakeAPI) Storefront(_ context.Context, tok string) (string, error) {
	if err := f.check(tok); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.storefront == "" {
		return "ch", nil
	}
	return f.storefront, nil
}

func (f *fakeAPI) Playlists(_ context.Context, tok string) ([]applemusic.Playlist, bool, error) {
	f.listCalls++
	if err := f.check(tok); err != nil {
		return nil, false, err
	}
	return f.playlists, f.truncated, nil
}

func (f *fakeAPI) LibrarySize(ctx context.Context, tok string) (int, bool, error) {
	if f.sizeHook != nil {
		f.sizeHook(ctx)
	}
	if err := f.check(tok); err != nil {
		return 0, false, err
	}
	return len(f.playlists), !f.truncated, nil
}

func (f *fakeAPI) Playlist(_ context.Context, tok, id string) (applemusic.Playlist, error) {
	if err := f.check(tok); err != nil {
		return applemusic.Playlist{}, err
	}
	for _, p := range f.playlists {
		if p.ID == id {
			return p, nil
		}
	}
	return applemusic.Playlist{}, applemusic.ErrNotFound
}

func (f *fakeAPI) PlaylistTracks(_ context.Context, tok, sf, id string) ([]applemusic.Track, bool, error) {
	if err := f.check(tok); err != nil {
		return nil, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tracksStorefront = sf
	return f.tracks[id], f.truncated, nil
}

func (f *fakeAPI) Search(_ context.Context, sf, term string, kinds []string, limit int) ([]applemusic.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searched = append(f.searched, fmt.Sprintf("%s|%s|%s|%d", sf, term, strings.Join(kinds, ","), limit))
	if f.down != nil {
		return nil, f.down
	}
	return f.items, nil
}

func newTestService(t *testing.T) (*service, *fakeAPI, string) {
	t.Helper()
	dir := t.TempDir()
	api := &fakeAPI{
		playlists: []applemusic.Playlist{
			{ID: "p.1", Name: "Road Trip", Description: "long\n drives", LastModified: "2026-10-01T10:00:00Z", Artwork: "https://img/1.jpg"},
			{ID: "p.2", Name: "Focus"},
			{ID: "p.3", Name: "Focus Deep"},
			{ID: "p.4", Name: "Chill Evening"},
			{ID: "p.5", Name: "Chill Morning"},
		},
		tracks: map[string][]applemusic.Track{"p.1": {{Name: "Song", Artist: "Band", Album: "LP", Duration: 225 * time.Second}}},
	}
	svc, err := newService(api, fileStore{dir: dir}, "ch")
	if err != nil {
		t.Fatal(err)
	}
	return svc, api, dir
}

func TestConfig(t *testing.T) {
	env := map[string]string{"TUNEWIRE_TOKEN": testToken}
	get := func(k string) string { return env[k] }
	cfg, err := loadConfig(get)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.addr != defaultAddr || cfg.data != defaultDataDir || cfg.storefront != "ch" {
		t.Errorf("defaults: %+v", cfg)
	}
	env["TUNEWIRE_STOREFRONT"] = "US"
	if cfg, _ := loadConfig(get); cfg.storefront != "us" {
		t.Errorf("storefront = %q", cfg.storefront)
	}
	if _, err := loadConfig(func(k string) string { return map[string]string{"TUNEWIRE_TOKEN": "short"}[k] }); err == nil {
		t.Error("short token accepted")
	}
}

func TestStore_atomicAndPrivate(t *testing.T) {
	dir := t.TempDir()
	s := fileStore{dir: dir}
	if st, err := s.load(); err != nil || len(st.Users) != 0 {
		t.Fatalf("empty load: %+v %v", st, err)
	}
	three := 3
	if err := s.save(state{Users: map[string]account{testUser: {UserToken: "tok", PlaylistCount: &three}}}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, stateFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v", info.Mode(), err)
	}
	if st, _ := s.load(); st.Users[testUser].UserToken != "tok" || st.Users[testUser].PlaylistCount == nil || *st.Users[testUser].PlaylistCount != 3 {
		t.Errorf("round trip: %+v", st)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp files left: %v", entries)
	}
	// A failed write keeps the old file.
	if err := (fileStore{dir: filepath.Join(dir, "missing")}).save(state{Users: map[string]account{testUser: {UserToken: "new"}}}); err == nil {
		t.Error("save into a missing dir succeeded")
	}
	if st, _ := s.load(); st.Users[testUser].UserToken != "tok" {
		t.Errorf("old state lost: %+v", st)
	}
	if err := os.WriteFile(filepath.Join(dir, stateFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newService(&fakeAPI{}, s, "ch"); err == nil {
		t.Error("corrupt state accepted")
	}
}

func TestService_tokenLifecycle(t *testing.T) {
	svc, api, dir := newTestService(t)
	ctx := userCtx()
	if st := svc.status(testUser); st.State != "never" {
		t.Fatalf("fresh: %+v", st)
	}
	if _, _, err := svc.Playlists(ctx); !errors.Is(err, errNotConnected) {
		t.Fatalf("no token: %v", err)
	}
	if _, err := svc.SetToken(ctx, testUser, "bad"); !errors.Is(err, errRejected) {
		t.Fatalf("bad token: %v", err)
	}
	if _, err := svc.SetToken(ctx, testUser, "a b"); !errors.Is(err, errMalformed) {
		t.Fatalf("malformed: %v", err)
	}
	st, err := svc.SetToken(ctx, testUser, " media-user-token=good ")
	if err != nil {
		t.Fatal(err)
	}
	if st.State != "connected" || st.Storefront != "ch" || st.PlaylistCount == nil || *st.PlaylistCount != 5 || st.LastOKAt.IsZero() {
		t.Fatalf("after set: %+v", st)
	}
	// A refused replacement keeps the working token.
	if _, err := svc.SetToken(ctx, testUser, "bad"); !errors.Is(err, errRejected) {
		t.Fatal(err)
	}
	if tok, _ := svc.tokenOf(testUser); tok != "good" {
		t.Fatalf("token replaced by a refused one: %q", tok)
	}
	// Persisted, and never in the status JSON.
	b, _ := json.Marshal(svc.status(testUser))
	if strings.Contains(string(b), "good") {
		t.Errorf("status leaks the token: %s", b)
	}
	reloaded, _ := newService(api, fileStore{dir: dir}, "ch")
	if tok, _ := reloaded.tokenOf(testUser); tok != "good" {
		t.Errorf("not persisted: %q", tok)
	}

	api.down = errors.New("apple down")
	if st := svc.check(ctx, testUser); st.State != "error" || st.LastError != "apple down" {
		t.Errorf("down: %+v", st)
	}
	api.down, api.refuse = nil, true
	if st := svc.check(ctx, testUser); st.State != "expired" {
		t.Errorf("refused: %+v", st)
	}
	// Expired stays expired while Apple is unreachable: only a success clears it.
	api.refuse, api.down = false, errors.New("apple down")
	if st := svc.check(ctx, testUser); st.State != "expired" {
		t.Errorf("expired then down: %+v", st)
	}
	api.down = nil
	if st := svc.check(ctx, testUser); st.State != "connected" || st.LastError != "" {
		t.Errorf("recovered: %+v", st)
	}

	svc.keepDevToken(applemusic.Token{Value: "dev", Expires: time.Unix(2e9, 0)})
	if st, err := svc.ClearToken(testUser); err != nil || st.State != "never" {
		t.Errorf("cleared: %+v", st)
	}
	if svc.devToken().Value != "dev" {
		t.Error("clear dropped the developer token")
	}
}

func TestService_staleRecordIsDropped(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := svc.SetToken(context.Background(), testUser, "good"); err != nil {
		t.Fatal(err)
	}
	svc.record(testUser, "an older token", applemusic.ErrUserTokenExpired, nil)
	if svc.status(testUser).State != "connected" {
		t.Error("a call made with an old token marked the new one expired")
	}
}

func callTool(t *testing.T, h http.Handler, path, name, args string) (string, map[string]any) {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, name, args)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set(loomuser.Header, testUser)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var r struct {
		Result struct {
			Content           []struct{ Text string } `json:"content"`
			StructuredContent map[string]any          `json:"structuredContent"`
			IsError           bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil || len(r.Result.Content) == 0 {
		t.Fatalf("%s: %d %s", name, rec.Code, rec.Body.String())
	}
	text := r.Result.Content[0].Text
	if r.Result.IsError {
		text = "ERROR: " + text
	}
	return text, r.Result.StructuredContent
}

// linkDestination matches a markdown link's destination: escaped, it holds no
// space or parenthesis.
var linkDestination = regexp.MustCompile(`\]\(([^)\s]+)\)`)

// assertSourcesLinked fails unless every source URL occurs verbatim as a link
// destination in the text: the UI matches a source to its entry by exact URL,
// and a mismatch leaves the entry without its footnote and drawer card.
func assertSourcesLinked(t *testing.T, what, text string, sc map[string]any) {
	t.Helper()
	destinations := map[string]bool{}
	for _, m := range linkDestination.FindAllStringSubmatch(text, -1) {
		destinations[m[1]] = true
	}
	for _, s := range sources(sc) {
		u, _ := s["url"].(string)
		if u == "" || !destinations[u] {
			t.Errorf("%s: source %q is no link destination in the answer", what, u)
		}
	}
}

func TestLibraryTools(t *testing.T) {
	svc, api, _ := newTestService(t)
	h := newServer(config{token: testToken}, svc, "test")

	if text, _ := callTool(t, h, "/mcp/library", "list_playlists", `{}`); !strings.Contains(text, "ERROR: Apple Music is not connected") {
		t.Errorf("not connected: %s", text)
	}
	if _, err := svc.SetToken(context.Background(), testUser, "good"); err != nil {
		t.Fatal(err)
	}
	text, sc := callTool(t, h, "/mcp/library", "list_playlists", `{}`)
	if !strings.Contains(text, "- [Road Trip](https://music.apple.com/library/playlist/p.1) (id p.1) — long drives · changed 2026-10-01") ||
		!strings.Contains(text, "- [Chill Morning](https://music.apple.com/library/playlist/p.5)") {
		t.Errorf("list: %s", text)
	}
	sources := sc["sources"].([]any)
	first := sources[0].(map[string]any)
	if len(sources) != 5 || first["url"] != "https://music.apple.com/library/playlist/p.1" || first["image"] != "https://img/1.jpg" {
		t.Errorf("sources: %v", sources)
	}

	for _, tc := range []struct{ arg, want string }{
		{"p.1", `Playlist [Road Trip](https://music.apple.com/library/playlist/p.1) (id p.1), 1 tracks`},
		{"road trip", `Playlist [Road Trip](https://music.apple.com/library/playlist/p.1)`},
		{"focus", `Playlist [Focus](https://music.apple.com/library/playlist/p.2)`}, // exact beats partial
		{"chill", `ERROR: 2 playlists match "chill"; call again with one id: [Chill Evening](https://music.apple.com/library/playlist/p.4) (p.4), [Chill Morning](https://music.apple.com/library/playlist/p.5) (p.5)`},
	} {
		text, _ := callTool(t, h, "/mcp/library", "get_playlist", fmt.Sprintf(`{"playlist":%q}`, tc.arg))
		if !strings.Contains(text, tc.want) {
			t.Errorf("%q: %s", tc.arg, text)
		}
	}
	// An id is read directly, without paging through the library.
	before := api.listCalls
	text, _ = callTool(t, h, "/mcp/library", "get_playlist", `{"playlist":"p.1"}`)
	if !strings.Contains(text, "1. [Song — Band](https://music.apple.com/ch/search?term=Song+Band) · LP (3:45)") {
		t.Errorf("tracks: %s", text)
	}
	if api.listCalls != before {
		t.Errorf("an id paged through the library (%d list calls)", api.listCalls-before)
	}

	api.refuse = true
	if text, _ := callTool(t, h, "/mcp/library", "list_playlists", `{}`); !strings.Contains(text, "ERROR: Apple Music sign-in expired") {
		t.Errorf("expired: %s", text)
	}
}

func TestCatalogTool(t *testing.T) {
	svc, api, _ := newTestService(t)
	api.items = []applemusic.Item{
		{Kind: "song", Name: "Bohemian Rhapsody", Artist: "Queen", Album: "A Night at the Opera", Released: "1975-10-31", Duration: 354 * time.Second, URL: "https://music.apple.com/ch/song/1", Artwork: "https://img/s.jpg"},
		{Kind: "album", Name: "No Link", Artist: "Nobody"},
		{Kind: "artist", Name: "Queen", Artist: "Queen", URL: "https://music.apple.com/ch/artist/2"},
	}
	h := newServer(config{token: testToken}, svc, "test")
	// No user token needed.
	text, sc := callTool(t, h, "/mcp/catalog", "search_catalog", `{"query":" bohemian rhapsody "}`)
	// The hit without a link gets the search for its title, and no source.
	if !strings.Contains(text, "- song: [Bohemian Rhapsody — Queen](https://music.apple.com/ch/song/1) · A Night at the Opera · 1975 · 5:54") ||
		!strings.Contains(text, "- album: [No Link — Nobody](https://music.apple.com/ch/search?term=No+Link+Nobody)") ||
		!strings.Contains(text, "- artist: [Queen](https://music.apple.com/ch/artist/2)\n") {
		t.Errorf("text: %s", text)
	}
	if n := len(sc["sources"].([]any)); n != 2 {
		t.Errorf("%d sources, want 2", n)
	}
	s0 := sc["sources"].([]any)[0].(map[string]any)
	if s0["url"] != "https://music.apple.com/ch/song/1" || s0["image"] != "https://img/s.jpg" || s0["label"] != "Apple Music" {
		t.Errorf("source: %v", s0)
	}
	callTool(t, h, "/mcp/catalog", "search_catalog", `{"query":"x","type":"album","limit":50}`)
	if got := api.searched; got[0] != "ch|bohemian rhapsody|songs,albums,artists|5" || got[1] != "ch|x|albums|10" {
		t.Errorf("searched %v", got)
	}
	if text, _ := callTool(t, h, "/mcp/catalog", "search_catalog", `{"query":"x","type":"podcast"}`); !strings.HasPrefix(text, "ERROR: type must be") {
		t.Errorf("bad type: %s", text)
	}
	// The catalog endpoint does not offer library tools.
	if text, _ := callTool(t, h, "/mcp/library", "list_playlists", `{}`); !strings.Contains(text, "not connected") {
		t.Errorf("library: %s", text)
	}
}

func do(t *testing.T, h http.Handler, method, path, auth, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set(loomuser.Header, testUser)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestServer_routes(t *testing.T) {
	svc, api, _ := newTestService(t)
	h := newServer(config{token: testToken}, svc, "test")
	// Every route behind the token (the token rules: sidecar.TestHandler).
	for _, r := range [][2]string{{"GET", "/status"}, {"PUT", "/token"}, {"DELETE", "/token"}, {"POST", "/mcp/library"}, {"POST", "/mcp/catalog"}} {
		if code, _ := do(t, h, r[0], r[1], "", ""); code != http.StatusUnauthorized {
			t.Errorf("%v without token: %d", r, code)
		}
	}
	if code, st := do(t, h, "GET", "/status", testToken, ""); code != 200 || st["state"] != "never" {
		t.Errorf("status: %d %v", code, st)
	}
	if code, _ := do(t, h, "PUT", "/token", testToken, `{`); code != http.StatusBadRequest {
		t.Errorf("bad json: %d", code)
	}
	if code, e := do(t, h, "PUT", "/token", testToken, `{"token":"bad"}`); code != http.StatusUnprocessableEntity || e["code"] != codeRejected {
		t.Errorf("rejected: %d %v", code, e)
	}
	if code, st := do(t, h, "PUT", "/token", testToken, `{"token":"good"}`); code != 200 || st["state"] != "connected" || st["playlistCount"] != float64(5) {
		t.Errorf("set: %d %v", code, st)
	}
	api.refuse = true
	if _, st := do(t, h, "GET", "/status?check=1", testToken, ""); st["state"] != "expired" {
		t.Errorf("check: %v", st)
	}
	api.refuse, api.down = false, errors.New("unreachable")
	if code, e := do(t, h, "PUT", "/token", testToken, `{"token":"good"}`); code != http.StatusBadGateway || !strings.Contains(e["error"].(string), "unreachable") || e["code"] != errorKindUpstream {
		t.Errorf("down: %d %v", code, e)
	}
	// The bridge broke: said so, not "Apple is down".
	api.down = applemusic.ErrNoBundle
	if code, e := do(t, h, "PUT", "/token", testToken, `{"token":"good"}`); code != http.StatusBadGateway || e["code"] != errorKindBridge {
		t.Errorf("bridge: %d %v", code, e)
	}
	if code, st := do(t, h, "DELETE", "/token", testToken, ""); code != 200 || st["state"] != "never" {
		t.Errorf("delete: %d %v", code, st)
	}
}

// The container's healthcheck reaches kit's /healthz over loopback without a
// token.
func TestHealthzOverLoopback(t *testing.T) {
	svc, _, _ := newTestService(t)
	srv := httptest.NewServer(newServer(config{token: testToken}, svc, "test"))
	defer srv.Close()
	if code := httpx.Healthcheck(httpx.LocalURL(strings.TrimPrefix(srv.URL, "http://"), "/healthz")); code != 0 {
		t.Errorf("healthcheck exit %d", code)
	}
}

// A source's URL is its link's destination byte for byte — spaces and
// parentheses included: the UI compares the two exactly.
func TestResults_sourceURLsMatchTheirLinks(t *testing.T) {
	_, api, h := connected(t)
	fancy := "https://music.apple.com/ch/album/x-(deluxe) y/1?i=2"
	escaped := "https://music.apple.com/ch/album/x-%28deluxe%29%20y/1?i=2"
	api.tracks["p.1"] = []applemusic.Track{{Name: "Song", Artist: "Band", URL: fancy}}
	api.recent = []applemusic.Item{{Kind: "song", Name: "Played", Artist: "Band", URL: fancy}}
	api.items = []applemusic.Item{{Kind: "album", Name: "Deluxe", Artist: "Band", URL: fancy}}
	for _, call := range []struct{ path, name, args string }{
		{"/mcp/library", "recently_played", `{}`},
		{"/mcp/catalog", "search_catalog", `{"query":"deluxe"}`},
		{"/mcp/library", "get_playlist", `{"playlist":"p.1"}`},
		{"/mcp/library", "list_playlists", `{}`},
	} {
		text, sc := callTool(t, h, call.path, call.name, call.args)
		assertSourcesLinked(t, call.name, text, sc)
		if call.name != "list_playlists" && !strings.Contains(text, "]("+escaped+")") {
			t.Errorf("%s: the link destination is not escaped: %s", call.name, text)
		}
	}
}

// Outside text written beside a link — a description, an album, a reason
// Apple gave — cannot form a link of its own: the only "](" left unescaped
// belongs to tunewire's own links.
func TestResults_escapedOutsideText(t *testing.T) {
	svc, api, h := connected(t)
	svc.now = func() time.Time { return now }
	evil := "[x](https://evil.example)"
	api.playlists = []applemusic.Playlist{
		{ID: "p.1", Name: "Road Trip", Description: "see " + evil + " and <https://evil.example>", LastModified: evil},
		{ID: "p.2", Name: "Focus " + evil},
		{ID: "p.3", Name: "Evil " + evil},
	}
	api.tracks["p.1"] = []applemusic.Track{{Name: "Song", Artist: "Band", Album: evil, URL: "https://music.apple.com/ch/song/1"}}
	api.tracks["p.3"] = []applemusic.Track{{Name: "Song", Artist: "Band"}}
	api.recent = []applemusic.Item{{Kind: "song", Name: "Played", Artist: "Band", Album: evil}}
	api.added = []applemusic.Item{{Kind: "album", Name: "Added", Artist: "Band", URL: "https://music.apple.com/ch/album/1"}}
	api.recs = []applemusic.Recommendation{
		{Title: "Picks " + evil, Reason: "because " + evil, Items: []applemusic.Item{
			{ID: "pl.pm-1", Kind: "playlist", Name: "New Music " + evil, Artist: "Apple Music"},
		}},
	}
	api.mix = map[string][]applemusic.Item{"pl.pm-1": {{Kind: "song", Name: "Brand New", Artist: "Band"}}}
	api.items = []applemusic.Item{{Kind: "song", Name: "Hit", Artist: "Band", Album: evil}}

	for _, call := range []struct{ path, name, args string }{
		{"/mcp/library", "list_playlists", `{}`},
		{"/mcp/library", "get_playlist", `{"playlist":"p.1"}`},
		{"/mcp/library", "recently_played", `{"kind":"recent"}`},
		{"/mcp/library", "new_music", `{}`},
		{"/mcp/library", "get_playlist", `{"playlist":"zzz"}`}, // the miss list names
		{"/mcp/catalog", "search_catalog", `{"query":"hit"}`},
		{"/mcp/library", "get_playlist", `{"playlist":"p.3","from":9}`}, // the past-the-end error
	} {
		text, _ := callTool(t, h, call.path, call.name, call.args)
		if !strings.Contains(text, `\[x\](https://evil.example)`) {
			t.Errorf("%s: the outside text is not in the result, escaped:\n%s", call.name, text)
		}
		if strings.Contains(text, " <https://evil.example>") {
			t.Errorf("%s: an autolink survived: %s", call.name, text)
		}
		for i := 0; i+1 < len(text); i++ {
			if text[i] != ']' || text[i+1] != '(' {
				continue
			}
			// An odd number of backslashes escapes the bracket; an even one
			// leaves it live (a doubled escape is a literal backslash).
			n := 0
			for j := i - 1; j >= 0 && text[j] == '\\'; j-- {
				n++
			}
			if n%2 == 1 {
				continue
			}
			if !strings.HasPrefix(text[i+1:], "(https://music.apple.com/") {
				lo, hi := max(i-40, 0), min(i+40, len(text))
				t.Errorf("%s: outside text closes a link: %q", call.name, text[lo:hi])
			}
		}
	}

	// The truncated list's past-the-end error links the name too.
	api.truncated = true
	text, _ := callTool(t, h, "/mcp/library", "get_playlist", `{"playlist":"p.3","from":9}`)
	if !strings.Contains(text, `[Evil \[x\](https://evil.example)](https://music.apple.com/library/playlist/p.3) can be read`) {
		t.Errorf("the truncated error does not link the name: %s", text)
	}
}

// A playlist longer than the text budget is read in parts: the closing note
// names the track the next call starts at, that call begins there, and the two
// together show every track exactly once.
func TestGetPlaylist_longListReadsOn(t *testing.T) {
	svc, api, _ := newTestService(t)
	var long []applemusic.Track
	for i := range 300 {
		long = append(long, applemusic.Track{Name: fmt.Sprintf("Song %d", i), Artist: "Band",
			URL: fmt.Sprintf("https://music.apple.com/ch/album/%s/1?i=%d", strings.Repeat("x", 60), i)})
	}
	api.tracks["p.1"] = long
	if _, err := svc.SetToken(context.Background(), testUser, "good"); err != nil {
		t.Fatal(err)
	}
	h := newServer(config{token: testToken}, svc, "test")
	firstEntry := regexp.MustCompile(`^(\d+)\. \[`)
	numberOf := func(text string) string {
		for _, line := range strings.Split(text, "\n") {
			if m := firstEntry.FindStringSubmatch(line); m != nil {
				return m[1]
			}
		}
		return ""
	}

	first, _ := callTool(t, h, "/mcp/library", "get_playlist", `{"playlist":"p.1"}`)
	if got := numberOf(first); got != "1" {
		t.Fatalf("first call starts at %q:\n%s", got, first[:200])
	}
	note := regexp.MustCompile(`… and \d+ more tracks not shown; call get_playlist again with from=(\d+) to read on\.`)
	m := note.FindStringSubmatch(first)
	if m == nil {
		t.Fatalf("no cut note: %q", first[len(first)-150:])
	}
	next, err := strconv.Atoi(m[1])
	if err != nil || next < 2 || next > 300 {
		t.Fatalf("from=%q", m[1])
	}

	second, _ := callTool(t, h, "/mcp/library", "get_playlist", fmt.Sprintf(`{"playlist":"p.1","from":%d}`, next))
	if got := numberOf(second); got != m[1] {
		t.Errorf("the read-on call starts at %q, want %q", got, m[1])
	}
	if strings.Contains(second, "not shown") {
		t.Errorf("the rest did not fit in the second call: %q", second[len(second)-150:])
	}

	// Together: every track once, and no line past the playlist.
	seen := map[int]int{}
	for _, text := range []string{first, second} {
		for _, line := range strings.Split(text, "\n") {
			if lm := firstEntry.FindStringSubmatch(line); lm != nil {
				n, _ := strconv.Atoi(lm[1])
				seen[n]++
			}
		}
	}
	for n := 1; n <= 300; n++ {
		if seen[n] != 1 {
			t.Errorf("track %d shown %d times", n, seen[n])
		}
	}
	if len(seen) != 300 {
		t.Errorf("%d distinct tracks, want 300", len(seen))
	}
}

// A token that cannot reach the disk is not reported as connected.
func TestService_storeFailure(t *testing.T) {
	svc, _, dir := newTestService(t)
	svc.store = fileStore{dir: filepath.Join(dir, "missing")}
	if _, err := svc.SetToken(context.Background(), testUser, "good"); !errors.Is(err, errStore) {
		t.Fatalf("set: %v", err)
	}
	if svc.status(testUser).State != "never" {
		t.Error("unsaved token in effect")
	}
	svc.store = fileStore{dir: dir}
	if _, err := svc.SetToken(context.Background(), testUser, "good"); err != nil {
		t.Fatal(err)
	}
	svc.store = fileStore{dir: filepath.Join(dir, "missing")}
	if _, err := svc.ClearToken(testUser); !errors.Is(err, errStore) {
		t.Fatalf("clear: %v", err)
	}
	h := newServer(config{token: testToken}, svc, "test")
	if code, _ := do(t, h, "DELETE", "/token", testToken, ""); code != http.StatusInternalServerError {
		t.Errorf("DELETE: %d", code)
	}
	if code, _ := do(t, h, "PUT", "/token", testToken, `{"token":"good"}`); code != http.StatusInternalServerError {
		t.Errorf("PUT: %d", code)
	}
}
