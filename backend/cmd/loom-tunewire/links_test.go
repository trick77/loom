package main

import (
	"testing"
)

// A bracket or a backslash in the title and a parenthesis or a space in the
// url cannot end the link early.
func TestLink_escapesTitleAndURL(t *testing.T) {
	for _, tc := range []struct{ title, url, want string }{
		{`A [B] \ C`, "https://music.apple.com/ch/song/1 (live)", `[A \[B\] \\ C](https://music.apple.com/ch/song/1%20%28live%29)`},
		{"Song — Band", "https://music.apple.com/ch/song/1", "[Song — Band](https://music.apple.com/ch/song/1)"},
	} {
		if got := link(tc.title, tc.url); got != tc.want {
			t.Errorf("link(%q, %q) = %q, want %q", tc.title, tc.url, got, tc.want)
		}
	}
}
