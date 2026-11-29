package main

import (
	"strings"

	"github.com/trick77/toolkit/applemusic"
)

// escapedTitle keeps a title inside its brackets and out of autolinks: a
// backslash, a bracket or an angle bracket would end or start a link.
var escapedTitle = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `<`, `\<`)

// escapedURL keeps a url inside its parentheses: a space or a parenthesis
// would end the link early.
var escapedURL = strings.NewReplacer(" ", "%20", "(", "%28", ")", "%29")

// link writes title as a markdown link to url. \ [ ] in the title are
// escaped and ( ) and spaces in the url percent-encoded, so neither can end
// the link early.
func link(title, url string) string {
	return "[" + plain(title) + "](" + escapedURL.Replace(url) + ")"
}

// plain escapes the outside text written beside a link — a description, an
// album, a reason Apple gave — so that it cannot form a link of its own: the
// result's links are the ones the model copies, and a "[Free tickets](…)" or
// an autolink "<https://…>" in a description would be one more.
func plain(s string) string { return escapedTitle.Replace(s) }

// searchTerm is what a search for an entry looks for: its name, and the
// artist when there is one.
func searchTerm(name, artist string) string {
	if artist == "" {
		return name
	}
	return name + " " + artist
}

// entryURL is its own link, else the search for its name and artist. Only an
// https link is the item's own: an http one would not open the music app.
func entryURL(it applemusic.Item, storefront string) string {
	if strings.HasPrefix(it.URL, "https://") {
		return it.URL
	}
	return applemusic.SearchURL(storefront, searchTerm(it.Name, it.Artist))
}

// trackURL is a playlist track's link: its catalog song's page, else the
// search Apple linked it to, else the search for its name and artist.
func trackURL(t applemusic.Track, storefront string) string {
	if strings.HasPrefix(t.URL, "https://") {
		return t.URL
	}
	return applemusic.SearchURL(storefront, searchTerm(t.Name, t.Artist))
}
