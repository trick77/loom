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

// The search term is what a fallback link looks up: the name, and the artist
// when there is one.
// Outside text loses the brackets, backslashes and angle brackets that would
// form a link or an autolink of its own.
func TestPlain(t *testing.T) {
	for in, want := range map[string]string{
		`[x](https://evil.example)`: `\[x\](https://evil.example)`,
		`a\b`:                       `a\\b`,
		"<https://evil.example>":    `\<https://evil.example>`,
		"plain text":                "plain text",
	} {
		if got := plain(in); got != want {
			t.Errorf("plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchTerm(t *testing.T) {
	for _, tc := range []struct{ name, artist, want string }{
		{"Back in Black", "AC/DC", "Back in Black AC/DC"},
		{"Song", "", "Song"},
	} {
		if got := searchTerm(tc.name, tc.artist); got != tc.want {
			t.Errorf("searchTerm(%q, %q) = %q, want %q", tc.name, tc.artist, got, tc.want)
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
		want := applemusic.SearchURL("ch", searchTerm(it.Name, it.Artist))
		if got := entryURL(it, "ch"); got != want {
			t.Errorf("entryURL(%+v) = %q, want %q", it, got, want)
		}
	}
	if got, want := entryURL(applemusic.Item{Name: "Back in Black", Artist: "AC/DC"}, "ch"),
		"https://music.apple.com/ch/search?term=Back+in+Black+AC%2FDC"; got != want {
		t.Errorf("entryURL = %q, want %q", got, want)
	}
}

func TestTrackURL(t *testing.T) {
	// A track's own catalog page wins over any search.
	own := applemusic.Track{Name: "Song", Artist: "Band", URL: "https://music.apple.com/ch/album/x/1?i=2"}
	if got := trackURL(own, "de"); got != own.URL {
		t.Errorf("own link: %q", got)
	}
	own.URL = "http://music.apple.com/ch/album/x/1?i=2"
	if got, want := trackURL(own, "ch"), "https://music.apple.com/ch/search?term=Song+Band"; got != want {
		t.Errorf("not https: %q, want %q", got, want)
	}
	tr := applemusic.Track{Name: "Song", Artist: "Band"}
	if got, want := trackURL(tr, "ch"), "https://music.apple.com/ch/search?term=Song+Band"; got != want {
		t.Errorf("trackURL = %q, want %q", got, want)
	}
	if got, want := trackURL(applemusic.Track{Name: "Song"}, "ch"), "https://music.apple.com/ch/search?term=Song"; got != want {
		t.Errorf("trackURL without an artist = %q, want %q", got, want)
	}
}
