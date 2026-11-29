package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/trick77/toolkit/applemusic"
)

// connected is a test service with the token set; the sidecar's configured
// storefront is "us", the owner's own (from the token check) "ch".
func connected(t *testing.T) (*service, *fakeAPI, http.Handler) {
	t.Helper()
	svc, api, _ := newTestService(t)
	svc.storefront = "us"
	h := newServer(config{token: testToken}, svc, "test")
	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{}`); !strings.Contains(text, "ERROR: Apple Music is not connected") {
		t.Fatalf("not connected: %s", text)
	}
	if _, err := svc.SetToken(context.Background(), testUser, "good"); err != nil {
		t.Fatal(err)
	}
	return svc, api, h
}

func sources(sc map[string]any) []map[string]any {
	var out []map[string]any
	for _, s := range sc["sources"].([]any) {
		out = append(out, s.(map[string]any))
	}
	return out
}

func TestRecentlyPlayedTool(t *testing.T) {
	_, api, h := connected(t)
	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{}`); text != "The user has no recently played tracks on Apple Music." {
		t.Errorf("empty: %s", text)
	}
	api.recent = []applemusic.Item{
		{Kind: "song", Name: "Song", Artist: "Band", Album: "LP", Released: "2026-10-01", Duration: 225 * time.Second, URL: "https://music.apple.com/ch/song/1", Artwork: "https://img/1.jpg"},
		{Kind: "song", Name: "Own Rip", Artist: "Me"},
		{Kind: "song", Name: "Other", Artist: "Band", URL: "https://music.apple.com/ch/song/2"},
	}
	text, sc := callTool(t, h, "/mcp/library", "recently_played", `{"kind":"recent"}`)
	if !strings.Contains(text, "newest first (3):\n"+
		"- [Song — Band](https://music.apple.com/ch/song/1) · LP · 2026 · 3:45\n"+
		"- [Own Rip — Me](https://music.apple.com/ch/search?term=Own+Rip+Me)\n"+
		"- [Other — Band](https://music.apple.com/ch/song/2)\n") {
		t.Errorf("recent: %s", text)
	}
	if s := sources(sc); len(s) != 2 || s[0]["url"] != "https://music.apple.com/ch/song/1" || s[0]["image"] != "https://img/1.jpg" || s[1]["title"] != "Other — Band" {
		t.Errorf("sources: %v", s)
	}

	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{"kind":"heavy_rotation"}`); text != "Apple Music has no heavy rotation for the user yet." {
		t.Errorf("empty heavy: %s", text)
	}
	api.heavy = []applemusic.Item{
		{Kind: "album", Name: "LP", Artist: "Band", URL: "https://music.apple.com/ch/album/1"},
		{Kind: "playlist", Name: "Hits", Artist: "Apple Music", URL: "https://music.apple.com/ch/playlist/pl.1"},
	}
	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{"kind":"heavy_rotation"}`); !strings.Contains(text, "(heavy rotation, 2):\n"+
		"- album: [LP — Band](https://music.apple.com/ch/album/1)\n"+
		"- playlist: [Hits — Apple Music](https://music.apple.com/ch/playlist/pl.1)\n") {
		t.Errorf("heavy: %s", text)
	}

	api.listenErr = map[string]error{"recent": applemusic.ErrUserTokenExpired}
	for args, want := range map[string]string{
		`{"kind":"top"}`:    "ERROR: kind must be recent or heavy_rotation",
		`{"limit":3}`:       "ERROR: recently_played takes only kind",
		`{"kind":"recent"}`: "ERROR: Apple Music sign-in expired",
	} {
		if text, _ := callTool(t, h, "/mcp/library", "recently_played", args); !strings.HasPrefix(text, want) {
			t.Errorf("%s: %s", args, text)
		}
	}
	api.listenErr = map[string]error{"heavy": applemusic.ErrDevTokenRefused}
	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{"kind":"heavy_rotation"}`); !strings.Contains(text, "The user's own sign-in is not the problem") {
		t.Errorf("dev refused: %s", text)
	}
}

// A refused token seen by a listening call shows in the settings page.
func TestListening_recordsTheTokenState(t *testing.T) {
	svc, api, h := connected(t)
	api.refuse = true
	callTool(t, h, "/mcp/library", "new_music", `{"section":"for_you"}`)
	if st := svc.status(testUser); st.State != "expired" {
		t.Errorf("state %+v", st)
	}
}

func newMusicFixture(api *fakeAPI) {
	for i := range 12 {
		api.added = append(api.added, applemusic.Item{Kind: "album", Name: fmt.Sprintf("Added %d", i), Artist: "Band",
			Added: "2026-10-30T08:00:00Z", URL: fmt.Sprintf("https://music.apple.com/ch/album/a%d", i)})
	}
	var many []applemusic.Item
	for i := range 9 {
		many = append(many, applemusic.Item{Kind: "album", Name: fmt.Sprintf("Release %d", i), Artist: "Someone"})
	}
	api.recs = []applemusic.Recommendation{
		{Title: "Made for You", Reason: "Updated Fridays", Items: []applemusic.Item{
			{ID: "pl.pm-1", Kind: "playlist", Name: "New Music Mix", Artist: "Apple Music", URL: "https://music.apple.com/ch/playlist/pl.pm-1"},
		}},
		{Title: "New Releases", Items: many},
	}
	api.mix = map[string][]applemusic.Item{"pl.pm-1": {
		{Kind: "song", Name: "Brand New", Artist: "Band", URL: "https://music.apple.com/ch/song/n1"},
	}}
}

func TestNewMusicTool(t *testing.T) {
	_, api, h := connected(t)
	newMusicFixture(api)

	text, sc := callTool(t, h, "/mcp/library", "new_music", `{}`)
	for _, want := range []string{
		"New on Apple Music for the user (ch storefront).",
		"- album: [Added 0 — Band](https://music.apple.com/ch/album/a0) · added 2026-10-30\n",
		"- album: [Added 9 — Band](https://music.apple.com/ch/album/a9)",
		"… and 2 more; ask for section recently_added to see them.",
		"Made for You — Updated Fridays:\n- playlist: [New Music Mix — Apple Music](https://music.apple.com/ch/playlist/pl.pm-1)\n",
		"New Releases (8 of 9 listed):\n- album: [Release 0 — Someone](https://music.apple.com/ch/search?term=Release+0+Someone)\n",
		"Tracks in the user's New Music Mix:\n- [Brand New — Band](https://music.apple.com/ch/song/n1)\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Release 8") {
		t.Errorf("past maxRecItems: %s", text)
	}
	// The mix's tracks come before the picks, so their source comes right
	// after the additions'.
	if s := sources(sc); len(s) != 12 || s[10]["url"] != "https://music.apple.com/ch/song/n1" || s[11]["url"] != "https://music.apple.com/ch/playlist/pl.pm-1" {
		t.Errorf("sources: %v", s)
	}
	// The mix is read in the owner's storefront, not the configured one.
	if api.mixStorefront != "ch" {
		t.Errorf("mix storefront %q", api.mixStorefront)
	}
	// ... and it is written before Apple's picks.
	if a, b := strings.Index(text, "Tracks in the user's New Music Mix:"), strings.Index(text, "personal picks for the user"); a < 0 || b < 0 || a > b {
		t.Errorf("the mix must come before the picks")
	}

	// One section reads only its own lists.
	before := api.called("recs")
	text, _ = callTool(t, h, "/mcp/library", "new_music", `{"section":"recently_added"}`)
	if !strings.Contains(text, "Added 11") || strings.Contains(text, "For You") || api.called("recs") != before {
		t.Errorf("recently_added: %s", text)
	}
	before = api.called("added")
	text, _ = callTool(t, h, "/mcp/library", "new_music", `{"section":"for_you"}`)
	if strings.Contains(text, "Recently added") || !strings.Contains(text, "New Music Mix") || api.called("added") != before {
		t.Errorf("for_you: %s", text)
	}
}

// capsFixture fills the lists to their caps: 20 recommendations of 8 items
// (160 picks, the New Music Mix one of them) and a mix of 50 tracks, every
// entry with a ~100-byte link.
func capsFixture(api *fakeAPI) {
	var tracks []applemusic.Item
	for i := range 50 {
		tracks = append(tracks, applemusic.Item{Kind: "song", Name: fmt.Sprintf("Mix %d", i), Artist: "Band",
			URL: fmt.Sprintf("https://music.apple.com/ch/song/%s/mix-%d", strings.Repeat("m", 50), i)})
	}
	api.mix = map[string][]applemusic.Item{"pl.pm-1": tracks}
	api.recs = nil
	for r := range 20 {
		items := make([]applemusic.Item, 0, maxRecItems)
		for i := range maxRecItems {
			items = append(items, applemusic.Item{Kind: "album", Name: fmt.Sprintf("Pick %d %d", r, i), Artist: "Band",
				URL: fmt.Sprintf("https://music.apple.com/ch/album/%s/%d-%d", strings.Repeat("p", 50), r, i)})
		}
		if r == 0 {
			items[0] = applemusic.Item{ID: "pl.pm-1", Kind: "playlist", Name: "New Music Mix", Artist: "Apple Music",
				URL: "https://music.apple.com/ch/playlist/pl.pm-1"}
		}
		api.recs = append(api.recs, applemusic.Recommendation{Title: fmt.Sprintf("Rec %d", r), Items: items})
	}
}

// The mix's tracks are read before Apple's picks: at the caps the picks are
// what gets cut, never the mix.
func TestNewMusicTool_mixBeforeThePicks(t *testing.T) {
	_, api, h := connected(t)
	capsFixture(api)
	text, _ := callTool(t, h, "/mcp/library", "new_music", `{"section":"for_you"}`)
	if len(text) >= 24<<10 {
		t.Errorf("%d bytes, the cap is 24 KB", len(text))
	}
	for i := range 50 {
		if !strings.Contains(text, fmt.Sprintf("Mix %d — Band", i)) {
			t.Fatalf("mix track %d cut from the answer: %q", i, text[len(text)-300:])
		}
	}
	mix, picks := strings.Index(text, "Tracks in the user's New Music Mix:"), strings.Index(text, "personal picks for the user")
	if mix < 0 || picks < 0 || mix > picks {
		t.Errorf("the cuts must come after the mix (mix at %d, picks at %d)", mix, picks)
	}
	note := regexp.MustCompile(`\((\d+) more in this section not shown: the answer is full\)`)
	m := note.FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("no per-section note for the picks: %q", text[len(text)-300:])
	}
	left, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("%q", m[1])
	}
	written := strings.Count(text, "- album: [Pick ") + strings.Count(text, "- playlist: [New Music Mix")
	if written+left != 160 {
		t.Errorf("%d picks written + %d left out = %d, want 160", written, left, written+left)
	}
}

// Both sections at the caps: the ten additions, then all fifty mix tracks,
// then whatever the picks get.
func TestNewMusicTool_bothAtTheCaps(t *testing.T) {
	_, api, h := connected(t)
	capsFixture(api)
	for i := range 25 {
		api.added = append(api.added, applemusic.Item{Kind: "album", Name: fmt.Sprintf("Added %d", i), Artist: "Band",
			URL: fmt.Sprintf("https://music.apple.com/ch/album/%s/added-%d", strings.Repeat("a", 50), i)})
	}
	text, _ := callTool(t, h, "/mcp/library", "new_music", `{"section":"both"}`)
	if len(text) >= 24<<10 {
		t.Errorf("%d bytes, the cap is 24 KB", len(text))
	}
	for i := range 10 {
		if !strings.Contains(text, fmt.Sprintf("Added %d — Band", i)) {
			t.Errorf("recently added %d cut: %q", i, text[len(text)-300:])
		}
	}
	for i := range 50 {
		if !strings.Contains(text, fmt.Sprintf("Mix %d — Band", i)) {
			t.Fatalf("mix track %d cut: %q", i, text[len(text)-300:])
		}
	}
	added, mix, picks := strings.Index(text, "Recently added"), strings.Index(text, "Tracks in the user's"), strings.Index(text, "personal picks for the user")
	if added < 0 || mix < 0 || picks < 0 || added >= mix || mix >= picks {
		t.Errorf("order: recently added at %d, mix at %d, picks at %d", added, mix, picks)
	}
}

// An answer that is already full gets one line about the mix, not a header
// with nothing under it.
func TestWriteForYou_mixNoteWhenTheAnswerIsFull(t *testing.T) {
	var l listing
	l.b.WriteString(strings.Repeat("x", trackTextBudget))
	recs := []applemusic.Recommendation{{Title: "Picks", Items: []applemusic.Item{
		{ID: "pl.pm-1", Kind: "playlist", Name: "New Music Mix", Artist: "Apple Music"},
	}}}
	// No service: a full answer must not even read the mix.
	res, err := writeForYou(context.Background(), nil, &l, recs, nil)
	if res != nil || err != nil {
		t.Fatalf("res %v, err %v", res, err)
	}
	text := l.b.String()[trackTextBudget:]
	if !strings.Contains(text, "(the New Music Mix's tracks did not fit; ask for section for_you alone to see them)") ||
		strings.Contains(text, "Tracks in the user's") {
		t.Errorf("text: %q", text)
	}
}

// Recently added entries and playlist tracks are linked in the caller's own
// storefront, not the sidecar's configured one.
func TestListening_linksInTheCallersOwnStorefront(t *testing.T) {
	svc, api, _ := newTestService(t)
	svc.storefront = "us"
	api.storefront = "de"
	h := newServer(config{token: testToken}, svc, "test")
	if _, err := svc.SetToken(context.Background(), testUser, "good"); err != nil {
		t.Fatal(err)
	}
	callTool(t, h, "/mcp/library", "new_music", `{"section":"recently_added"}`)
	callTool(t, h, "/mcp/library", "get_playlist", `{"playlist":"p.1"}`)
	if api.addedStorefront != "de" || api.tracksStorefront != "de" {
		t.Errorf("recently added in %q, playlist tracks in %q, want the caller's de",
			api.addedStorefront, api.tracksStorefront)
	}
}

// The New Music Mix is a personal mix (pl.pm-…), in the account's language;
// an editorial playlist with "new music" in its name is not it.
func TestIsNewMusicMix(t *testing.T) {
	for _, tc := range []struct {
		it   applemusic.Item
		want bool
	}{
		{applemusic.Item{Kind: "playlist", ID: "pl.pm-1", Name: "New Music Mix"}, true},
		{applemusic.Item{Kind: "playlist", ID: "pl.pm-2", Name: "Neuheiten-Mix"}, true},
		{applemusic.Item{Kind: "playlist", ID: "pl.123", Name: "New Music Daily"}, false},
		{applemusic.Item{Kind: "playlist", ID: "pl.pm-3", Name: "Chill Mix"}, false},
		{applemusic.Item{Kind: "album", ID: "pl.pm-4", Name: "New Music Mix"}, false},
	} {
		if got := isNewMusicMix(tc.it); got != tc.want {
			t.Errorf("%+v: %v", tc.it, got)
		}
	}
}

// A mix Apple does not know is said so, not reported empty.
func TestNewMusicTool_unknownMix(t *testing.T) {
	_, api, h := connected(t)
	newMusicFixture(api)
	api.listenErr = map[string]error{"mix": applemusic.ErrNotFound}
	text, _ := callTool(t, h, "/mcp/library", "new_music", `{"section":"for_you"}`)
	if !strings.Contains(text, "Apple does not know this mix") || strings.Contains(text, "the mix is empty") {
		t.Errorf("text: %s", text)
	}
}

func TestNewMusicTool_emptyAndErrors(t *testing.T) {
	_, api, h := connected(t)
	text, _ := callTool(t, h, "/mcp/library", "new_music", `{}`)
	if !strings.Contains(text, "(nothing added lately)") || !strings.Contains(text, "(Apple has no picks for the user right now)") {
		t.Errorf("empty: %s", text)
	}

	newMusicFixture(api)
	// One list failing leaves the other.
	api.listenErr = map[string]error{"recs": errors.New("boom")}
	text, _ = callTool(t, h, "/mcp/library", "new_music", `{}`)
	if strings.HasPrefix(text, "ERROR") || !strings.Contains(text, "Added 0") || !strings.Contains(text, "(could not be read right now: boom)") {
		t.Errorf("recs down: %s", text)
	}
	api.listenErr = map[string]error{"recs": errors.New("boom"), "added": errors.New("bang")}
	if text, _ := callTool(t, h, "/mcp/library", "new_music", `{}`); !strings.HasPrefix(text, "ERROR: Apple Music is unavailable right now: bang") {
		t.Errorf("both down: %s", text)
	}
	api.listenErr = map[string]error{"added": errors.New("bang")}
	if text, _ := callTool(t, h, "/mcp/library", "new_music", `{"section":"recently_added"}`); !strings.HasPrefix(text, "ERROR:") {
		t.Errorf("only section down: %s", text)
	}
	// The mix's tracks missing leaves the picks.
	api.listenErr = map[string]error{"mix": errors.New("mix gone")}
	text, _ = callTool(t, h, "/mcp/library", "new_music", `{"section":"for_you"}`)
	if strings.HasPrefix(text, "ERROR") || !strings.Contains(text, "Made for You") || !strings.Contains(text, "(could not be read right now: mix gone)") {
		t.Errorf("mix down: %s", text)
	}
	api.listenErr = nil
	api.mix = nil
	if text, _ := callTool(t, h, "/mcp/library", "new_music", `{"section":"for_you"}`); !strings.Contains(text, "(the mix is empty right now)") {
		t.Errorf("empty mix: %s", text)
	}

	// A refused token ends the call, whichever list saw it.
	for _, tc := range []struct {
		errs map[string]error
		want string
	}{
		{map[string]error{"added": applemusic.ErrUserTokenExpired}, "ERROR: Apple Music sign-in expired"},
		{map[string]error{"recs": applemusic.ErrDevTokenRefused}, "ERROR: Apple Music is unavailable: Apple refused"},
		{map[string]error{"mix": applemusic.ErrDevTokenRefused}, "ERROR: Apple Music is unavailable: Apple refused"},
	} {
		api.listenErr = tc.errs
		if text, _ := callTool(t, h, "/mcp/library", "new_music", `{}`); !strings.HasPrefix(text, tc.want) {
			t.Errorf("%v: %s", tc.errs, text)
		}
	}
	api.listenErr = nil
	for args, want := range map[string]string{
		`{"section":"all"}`: "ERROR: section must be",
		`{"days":3}`:        "ERROR: new_music takes only section",
	} {
		if text, _ := callTool(t, h, "/mcp/library", "new_music", args); !strings.HasPrefix(text, want) {
			t.Errorf("%s: %s", args, text)
		}
	}
}

// A long list stops at the text budget and says how much is left out.
func TestListing_budget(t *testing.T) {
	l := listing{storefront: "ch"}
	long := strings.Repeat("x", 1000)
	for range 40 {
		l.add(applemusic.Item{Kind: "song", Name: long}, false, "")
	}
	res := l.result()
	if len(res.Text) > trackTextBudget+100 || !strings.Contains(res.Text, "more not shown.") || res.Sources == nil {
		t.Errorf("len %d, tail %q", len(res.Text), res.Text[len(res.Text)-40:])
	}
}

// itemLines are the result's entry lines, without the section and count
// notes around them.
func itemLines(text string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if strings.HasPrefix(line, "- ") {
			out = append(out, line)
		}
	}
	return out
}

// Every entry is a link on its title, and every entry of a list this short
// with a link of its own is a source too.
func TestListing_everyEntryIsALinkedLine(t *testing.T) {
	l := listing{storefront: "ch"}
	for i := range 25 {
		l.add(applemusic.Item{Kind: "song", Name: fmt.Sprintf("Song %d", i), Artist: "Band",
			URL: fmt.Sprintf("https://music.apple.com/ch/song/%d", i)}, false, "")
	}
	res := l.result()
	lines := itemLines(res.Text)
	if len(lines) != 25 {
		t.Fatalf("%d lines, want 25: %s", len(lines), res.Text)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, "- [") || !strings.Contains(line, "](https://music.apple.com/") {
			t.Errorf("line without a link: %q", line)
		}
	}
	if len(res.Sources) != 25 || res.Sources[0].URL != "https://music.apple.com/ch/song/0" {
		t.Errorf("%d sources: %+v", len(res.Sources), res.Sources)
	}

	// An entry Apple gave no link for gets the search, and no source.
	l = listing{storefront: "ch"}
	l.add(applemusic.Item{Kind: "song", Name: "Own Rip", Artist: "Me"}, false, "")
	res = l.result()
	if want := "- [Own Rip — Me](https://music.apple.com/ch/search?term=Own+Rip+Me)\n"; res.Text != want {
		t.Errorf("text %q, want %q", res.Text, want)
	}
	if len(res.Sources) != 0 {
		t.Errorf("sources: %+v", res.Sources)
	}
}

// A long list still gives every entry its source, up to maxSources: 60
// entries become 60 sources, and past the cap only the link in the text
// stays.
func TestRecentlyPlayed_sourcesFollowTheCap(t *testing.T) {
	_, api, h := connected(t)
	entries := func(n int) []applemusic.Item {
		items := make([]applemusic.Item, 0, n)
		for i := range n {
			items = append(items, applemusic.Item{Kind: "song", Name: fmt.Sprintf("Song %d", i), Artist: "Band",
				URL: fmt.Sprintf("https://music.apple.com/ch/song/%d", i)})
		}
		return items
	}
	api.recent = entries(60)
	_, sc := callTool(t, h, "/mcp/library", "recently_played", `{}`)
	if s := sources(sc); len(s) != 60 || s[59]["url"] != "https://music.apple.com/ch/song/59" {
		t.Errorf("60 entries: %d sources: %v", len(s), s)
	}
	api.recent = entries(maxSources + 20)
	_, sc = callTool(t, h, "/mcp/library", "recently_played", `{}`)
	if s := sources(sc); len(s) != maxSources || s[0]["url"] != "https://music.apple.com/ch/song/0" {
		t.Errorf("%d entries: %d sources, want %d", maxSources+20, len(s), maxSources)
	}
}

// trackTextBudget holds this many entries of a 110-byte URL: a pin, so a
// longer line per entry is a deliberate change.
func TestListing_budgetPin(t *testing.T) {
	u := "https://music.apple.com/ch/song/" + strings.Repeat("a", 78)
	if len(u) != 110 {
		t.Fatalf("url is %d bytes, not 110", len(u))
	}
	l := listing{storefront: "ch"}
	for range 1000 {
		l.add(applemusic.Item{Kind: "song", Name: "Song", Artist: "Band", URL: u}, false, "")
	}
	lines := itemLines(l.result().Text)
	if len(lines) != 173 {
		t.Errorf("%d entries fit trackTextBudget, want 173", len(lines))
	}
	for _, line := range lines {
		if want := "- [Song — Band](" + u + ")"; line != want {
			t.Fatalf("line %d: %q", len(line), line)
		}
	}
}

// A full answer says per section what it lost, and writes no pick headers
// claiming entries it has no room for.
func TestNewMusicTool_fullAnswerNotesPerSection(t *testing.T) {
	_, api, h := connected(t)
	newMusicFixture(api)
	// Six of these (shown next to the picks) already pass the budget: with a
	// link on every title, four of the ten fit.
	long := strings.Repeat("x", 2500)
	api.added = nil
	for i := range 25 {
		api.added = append(api.added, applemusic.Item{Kind: "album", Name: fmt.Sprintf("%s %d", long, i), Artist: "Band"})
	}
	text, _ := callTool(t, h, "/mcp/library", "new_music", `{"section":"both"}`)
	// The long section says what it lost; short picks still fit and are
	// listed, so their header stays true.
	if !strings.Contains(text, "(6 more in this section not shown: the answer is full)") ||
		!strings.Contains(text, "(8 of 9 listed)") || !strings.Contains(text, "Release 7") {
		t.Errorf("text tail: %s", text[len(text)-600:])
	}

	// Once the text is full, a pick gets no header and its entries count
	// as cut.
	var l listing
	l.b.WriteString(strings.Repeat("x", trackTextBudget))
	res, err := writeForYou(context.Background(), nil, &l, []applemusic.Recommendation{{Title: "Picks", Items: []applemusic.Item{{Kind: "album", Name: "A"}}}}, nil)
	if res != nil || err != nil || strings.Contains(l.b.String(), "Picks:") || !strings.Contains(l.b.String(), "1 more in this section not shown") {
		t.Errorf("full listing: %q", l.b.String()[trackTextBudget:])
	}
}
