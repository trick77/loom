package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/trick77/toolkit/applemusic"
)

func TestRankArtists_listeningFirstThenTheLibrary(t *testing.T) {
	lib := []applemusic.Artist{
		{ID: "r.1", Name: "Alpha", CatalogID: "1"},
		{ID: "r.2", Name: "Beta"},
		{ID: "r.3", Name: "Gamma", CatalogID: "3"},
		{ID: "r.4", Name: "gamma"},                 // same name, kept once
		{ID: "r.5", Name: "Delta", CatalogID: "3"}, // same catalog artist as Gamma
	}
	recent := []applemusic.Item{
		{Kind: "song", Name: "s1", Artist: "Gamma"},
		{Kind: "song", Name: "s2", Artist: "Gamma"},
		{Kind: "song", Name: "s3", Artist: "Beta & Nobody"}, // Beta by its part
		{Kind: "song", Name: "s4", Artist: "Zeta", ArtistID: "z.9"},
		{Kind: "song", Name: "s5", Artist: "Unknown"}, // no id: cannot be checked
		{Kind: "song", Name: "s6", Artist: ""},
	}
	heavy := []applemusic.Item{
		{Kind: "album", Name: "LP", Artist: "Beta", ArtistID: "b.2"},
		{Kind: "playlist", Name: "Hits", Artist: "Alpha"}, // a curator, not a band
	}
	top, fromListening := rankArtists(lib, signal{recent, weightPlayed}, signal{heavy, weightHeavy})
	var got []string
	for _, c := range top {
		got = append(got, fmt.Sprintf("%s:%s:%d", c.name, c.key("u"), c.score))
	}
	if want := "Beta:b.2:4 Gamma:3:2 Zeta:z.9:1 Alpha:1:0"; strings.Join(got, " ") != want {
		t.Errorf("ranked %v, want %s", got, want)
	}
	if fromListening != 3 {
		t.Errorf("fromListening %d", fromListening)
	}

	var many []applemusic.Artist
	for i := range maxReleaseArtists + 10 {
		many = append(many, applemusic.Artist{ID: fmt.Sprintf("r.%d", i), Name: fmt.Sprintf("Band %d", i)})
	}
	top, fromListening = rankArtists(many)
	// A library-only artist is keyed by its user: library ids are per library.
	if len(top) != maxReleaseArtists || fromListening != 0 || top[0].key("u") != "l:u:r.0" || top[0].key("v") == top[0].key("u") {
		t.Errorf("%d picked, %d from listening, first %+v", len(top), fromListening, top[0])
	}
}

// The main artist is credited by its catalog id: "X feat. A" credits X even
// when only A is in the library, and "X" and "X & B" are one candidate.
func TestRankArtists_mainArtistByCatalogID(t *testing.T) {
	lib := []applemusic.Artist{{ID: "r.1", Name: "A", CatalogID: "1"}}
	played := []applemusic.Item{
		{Kind: "song", Name: "s1", Artist: "X feat. A", ArtistID: "7"},
		{Kind: "song", Name: "s2", Artist: "X & B", ArtistID: "7"},
		{Kind: "song", Name: "s3", Artist: "X", ArtistID: "7"},
	}
	top, fromListening := rankArtists(lib, signal{played, weightPlayed})
	if len(top) != 2 || top[0].catalogID != "7" || top[0].score != 3 || top[1].name != "A" || top[1].score != 1 || fromListening != 2 {
		t.Errorf("top = %+v, fromListening %d", top, fromListening)
	}
}

// releasesFixture: Beta and Zeta listened to, Alpha, Eta and Theta in the
// library only.
func releasesFixture(api *fakeAPI) {
	api.libArtists = []applemusic.Artist{
		{ID: "r.1", Name: "Alpha", CatalogID: "1"},
		{ID: "r.2", Name: "Beta", CatalogID: "2"},
		{ID: "r.5", Name: "Eta"},   // catalog id only from the relationship call
		{ID: "r.6", Name: "Theta"}, // no catalog artist at all
	}
	api.catalogIDs = map[string]string{"r.5": "5"}
	api.recent = []applemusic.Item{{Kind: "song", Name: "s", Artist: "Beta"}, {Kind: "song", Name: "z", Artist: "Zeta", ArtistID: "9"}}
	api.latest = map[string]applemusic.Item{
		"2": {Kind: "album", Name: "Fresh", Artist: "Beta", Released: "2026-10-20", URL: "https://music.apple.com/ch/album/f", Artwork: "https://img/f.jpg"},
		"9": {Kind: "album", Name: "Soon", Artist: "Zeta", Released: "2026-11-20", URL: "https://music.apple.com/ch/album/s"},
		"5": {Kind: "album", Name: "Old", Artist: "Eta", Released: "2025-01-01", URL: "https://music.apple.com/ch/album/o"},
	}
}

func TestNewReleasesTool(t *testing.T) {
	svc, api, h := connected(t)
	svc.now = func() time.Time { return now }
	releasesFixture(api)
	api.libTruncated = true
	text, sc := callTool(t, h, "/mcp/library", "new_releases", `{}`)
	for _, want := range []string{
		"New releases from the user's artists on Apple Music (ch storefront), last 30 days.",
		"Artists picked: 5 artists, 2 by recent listening, 3 more artists from the library in library order (only its first 4 artists were read).",
		"- [Soon — Zeta](https://music.apple.com/ch/album/s) · out 2026-11-20 (pre-release)\n" +
			"- [Fresh — Beta](https://music.apple.com/ch/album/f) · released 2026-10-20\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Old") || strings.Contains(text, "Partial") || strings.Contains(text, "could not be checked") {
		t.Errorf("text: %s", text)
	}
	if s := sources(sc); len(s) != 2 || s[1]["image"] != "https://img/f.jpg" {
		t.Errorf("sources %v", s)
	}
	if api.latestStorefront != "ch" || api.called("catalogID") != 2 || api.called("latest") != 4 {
		t.Errorf("storefront %q, %d catalog id calls, %d latest calls", api.latestStorefront, api.called("catalogID"), api.called("latest"))
	}

	// Asked again: the releases and the library come from memory.
	text, _ = callTool(t, h, "/mcp/library", "new_releases", `{"days":1000}`)
	if !strings.Contains(text, "last 120 days") || !strings.Contains(text, "Fresh") || strings.Contains(text, "Old") {
		t.Errorf("120 days: %s", text)
	}
	if api.called("latest") != 4 || api.called("catalogID") != 2 || api.called("artists") != 1 {
		t.Errorf("cache missed: %d latest, %d catalog id, %d library calls", api.called("latest"), api.called("catalogID"), api.called("artists"))
	}
	// Past the cache's time the releases are read again.
	delete(api.latest, "9")
	svc.now = func() time.Time { return now.Add(releaseTTL) }
	if text, _ := callTool(t, h, "/mcp/library", "new_releases", `{"days":5}`); !strings.Contains(text, "None of the 5 artists checked released anything in the last 5 days.") {
		t.Errorf("none: %s", text)
	}

	if text, _ := callTool(t, h, "/mcp/library", "new_releases", `{"artist":"x"}`); !strings.HasPrefix(text, "ERROR: new_releases takes only days") {
		t.Errorf("bad args: %s", text)
	}
}

func TestNewReleasesTool_errors(t *testing.T) {
	svc, api, h := connected(t)
	svc.now = func() time.Time { return now }
	releasesFixture(api)

	// One artist failing is counted, not fatal.
	api.latestErr = map[string]error{"9": errors.New("apple returned 500")}
	text, _ := callTool(t, h, "/mcp/library", "new_releases", `{}`)
	if !strings.Contains(text, "Fresh") || !strings.Contains(text, "1 artist could not be checked: Apple answered with an error.") {
		t.Errorf("one failed: %s", text)
	}
	// The failure was not cached: the next call asks again.
	api.latestErr = nil
	if text, _ := callTool(t, h, "/mcp/library", "new_releases", `{}`); !strings.Contains(text, "Soon") {
		t.Errorf("retry: %s", text)
	}

	// A refused token ends the call.
	svc.artists = artistsCache{}
	api.listenErr = map[string]error{"recent": applemusic.ErrUserTokenExpired}
	if text, _ := callTool(t, h, "/mcp/library", "new_releases", `{}`); !strings.HasPrefix(text, "ERROR: Apple Music sign-in expired") {
		t.Errorf("expired: %s", text)
	}
}
