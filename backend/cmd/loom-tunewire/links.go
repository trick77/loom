package main

import (
	"net/url"
	"strings"

	"github.com/trick77/toolkit/applemusic"
)

// escapedTitle keeps a title inside its brackets: a backslash, an opening or a
// closing bracket would end the link early.
var escapedTitle = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`)

// escapedURL keeps a url inside its parentheses: a space or a parenthesis
// would end the link early.
var escapedURL = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29")

// link writes title as a markdown link to url. \ [ ] in the title are
// escaped and ( ) and spaces in the url percent-encoded, so neither can end
// the link early.
func link(title, url string) string {
	return "[" + escapedTitle.Replace(title) + "](" + escapedURL.Replace(url) + ")"
}

// searchURL is the Apple Music web search for term in a storefront: the
// link of an entry Apple gave none for (a library entry without a catalog
// match, the user's own files).
func searchURL(storefront, term string) string {
	return "https://music.apple.com/" + url.PathEscape(storefront) + "/search?term=" + url.QueryEscape(term)
}

// searchTerm is what a search for an entry looks for: its name, and the
// artist when there is one.
func searchTerm(name, artist string) string {
	if artist == "" {
		return name
	}
	return name + " " + artist
}

// entryURL is it's own link, else the search for its name and artist. Only an
// https link is the item's own: an http one would not open the music app.
func entryURL(it applemusic.Item, storefront string) string {
	if strings.HasPrefix(it.URL, "https://") {
		return it.URL
	}
	return searchURL(storefront, searchTerm(it.Name, it.Artist))
}

// trackURL is a playlist track's link: applemusic.Track carries none yet,
// so it is the search for the track.
func trackURL(t applemusic.Track, storefront string) string {
	return searchURL(storefront, searchTerm(t.Name, t.Artist))
}
