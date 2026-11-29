package main

import (
	"testing"

	"github.com/trick77/toolkit/applemusic"
)

// A bracket or a backslash in the title and a parenthesis or a space in the
// url cannot end the link early.
func TestLink_escapesTitleAndURL(t *testing.T) {
	for _, tc := range []struct{ title, url, want string }{
		{`A [B] \ C`, "https://music.apple.com/ch/song/1 (live)", `[A \[B\] \\ C](https://music.apple.com/ch/song/1%20%28live%29)`},
		{"Song — Band", "https://music.apple.com/ch/song/1", "[Song — Band](https://music.apple.com/ch/song/1)"},
		{"[", "https://x/(", `[\[](https://x/%28)`},
	} {
		if got := link(tc.title, tc.url); got != tc.want {
			t.Errorf("link(%q, %q) = %q, want %q", tc.title, tc.url, got, tc.want)
		}
	}
}

func TestSearchURL(t *testing.T) {
	for _, tc := range []struct{ storefront, term, want string }{
		{"ch", "Back in Black AC/DC", "https://music.apple.com/ch/search?term=Back+in+Black+AC%2FDC"},
		{"de", "Übermaß Grüße", "https://music.apple.com/de/search?term=%C3%9Cberma%C3%9F+Gr%C3%BC%C3%9Fe"},
	} {
		if got := searchURL(tc.storefront, tc.term); got != tc.want {
			t.Errorf("searchURL(%q, %q) = %q, want %q", tc.storefront, tc.term, got, tc.want)
		}
	}
}

func TestEntryURL(t *testing.T) {
	own := applemusic.Item{Kind: "song", Name: "Song", Artist: "Band", URL: "https://music.apple.com/ch/song/1"}
	if got := entryURL(own, "de"); got != own.URL {
		t.Errorf("own link: %q", got)
	}
	// No link at all, and a link that is not https: the search stands in.
	for _, it := range []applemusic.Item{
		{Kind: "song", Name: "Own Rip", Artist: "Me"},
		{Kind: "song", Name: "Unsecured", Artist: "Me", URL: "http://music.apple.com/ch/song/2"},
		{Kind: "artist", Name: "Solo"},
	} {
		want := searchURL("ch", searchTerm(it.Name, it.Artist))
		if got := entryURL(it, "ch"); got != want {
			t.Errorf("entryURL(%+v) = %q, want %q", it, got, want)
		}
	}
}

func TestTrackURL(t *testing.T) {
	tr := applemusic.Track{Name: "Song", Artist: "Band"}
	if got, want := trackURL(tr, "ch"), "https://music.apple.com/ch/search?term=Song+Band"; got != want {
		t.Errorf("trackURL = %q, want %q", got, want)
	}
	if got, want := trackURL(applemusic.Track{Name: "Song"}, "ch"), "https://music.apple.com/ch/search?term=Song"; got != want {
		t.Errorf("trackURL without an artist = %q, want %q", got, want)
	}
}
