package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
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

	api.heavy = []applemusic.Item{
		{Kind: "album", Name: "LP", Artist: "Band", URL: "https://music.apple.com/ch/album/1"},
	}
	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{"kind":"heavy_rotation"}`); !strings.Contains(text, "(heavy rotation, 1):\n"+
		"- album: [LP — Band](https://music.apple.com/ch/album/1)\n") {
		t.Errorf("heavy: %s", text)
	}

	if text, _ := callTool(t, h, "/mcp/library", "recently_played", `{"kind":"top"}`); !strings.HasPrefix(text, "ERROR: kind must be recent or heavy_rotation") {
		t.Errorf("bad kind: %s", text)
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
		"… and 2 more; ask for section recently_added to see them.",
		"Made for You — Updated Fridays:\n- playlist: [New Music Mix — Apple Music](https://music.apple.com/ch/playlist/pl.pm-1)\n",
		"New Releases (8 of 9 listed):\n- album: [Release 0 — Someone](https://music.apple.com/ch/search?term=Release+0+Someone)\n",
		"Tracks in the user's New Music Mix:\n- [Brand New — Band](https://music.apple.com/ch/song/n1)\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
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

	// One section reads only its own lists.
	before := api.called("recs")
	text, _ = callTool(t, h, "/mcp/library", "new_music", `{"section":"recently_added"}`)
	if !strings.Contains(text, "Added 11") || strings.Contains(text, "For You") || api.called("recs") != before {
		t.Errorf("recently_added: %s", text)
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

func TestNewMusicTool_errors(t *testing.T) {
	_, api, h := connected(t)
	newMusicFixture(api)
	// One list failing leaves the other.
	api.listenErr = map[string]error{"recs": errors.New("boom")}
	text, _ := callTool(t, h, "/mcp/library", "new_music", `{}`)
	if strings.HasPrefix(text, "ERROR") || !strings.Contains(text, "Added 0") || !strings.Contains(text, "(could not be read right now: boom)") {
		t.Errorf("recs down: %s", text)
	}
	// A refused token ends the call.
	api.listenErr = map[string]error{"added": applemusic.ErrUserTokenExpired}
	if text, _ := callTool(t, h, "/mcp/library", "new_music", `{}`); !strings.HasPrefix(text, "ERROR: Apple Music sign-in expired") {
		t.Errorf("expired: %s", text)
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
