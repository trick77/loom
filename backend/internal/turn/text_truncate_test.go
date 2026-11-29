package turn

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Every cut in this package lands on a rune boundary, whichever helper made it.
func TestTruncateHelpersNeverSplitRunes(t *testing.T) {
	euro := strings.Repeat("€", 500) // 3 bytes each: any byte cut not on a multiple of 3 splits a rune
	cases := map[string]string{
		"head":            truncateBytesOnRuneBoundary(euro, 100),
		"tail":            truncateTailToBytes(euro, 100),
		"snippetFromText": snippetFromText(euro),
		"capToolOutput":   capToolOutput(strings.Repeat("€", maxToolResultContentBytes)),
		"summarizeForLog": summarizeForLog(euro),
		"truncateHead":    truncateHead(euro, 100),
		"snippet":         snippet(euro),
	}
	for name, got := range cases {
		if !utf8.ValidString(got) {
			t.Errorf("%s produced invalid UTF-8: %q", name, got)
		}
	}
	if got := truncateBytesOnRuneBoundary(euro, 100); len(got) != 99 {
		t.Errorf("head cut = %d bytes, want 99 (33 whole runes)", len(got))
	}
	if got := truncateBytesOnRuneBoundary(euro, 0); got != "" {
		t.Errorf("head cut to 0 bytes = %q, want empty", got)
	}
	if got := truncateBytesOnRuneBoundary("short", 100); got != "short" {
		t.Errorf("head cut of a short string = %q, want unchanged", got)
	}
	if got := truncateTailToBytes("abc"+euro, 100); !strings.HasPrefix(got, truncationEllipsis) || len(got) > 100 || strings.Contains(got, "abc") || !utf8.ValidString(got) {
		t.Errorf("tail cut = %q (%d bytes), want the ellipsis plus the tail within 100 bytes", got, len(got))
	}
	if got := truncateTailToBytes("short", 100); got != "short" {
		t.Errorf("tail cut of a short string = %q, want unchanged", got)
	}
}

// A head cut backs off to a line end within the last 512 bytes, so a list line
// is never cut in half; farther back it cuts on the rune boundary.
func TestTruncateBytesOnLineBoundary(t *testing.T) {
	near := strings.Repeat("x", 650) + "\n" + strings.Repeat("y", 400)
	if got := truncateBytesOnLineBoundary(near, 700); got != strings.Repeat("x", 650) {
		t.Errorf("newline within the backoff: got %d bytes, want the 650 before it", len(got))
	}

	far := strings.Repeat("x", 100) + "\n" + strings.Repeat("y", 1000)
	if got := truncateBytesOnLineBoundary(far, 700); got != far[:700] {
		t.Errorf("newline farther back: got %d bytes, want the rune cut at 700", len(got))
	}

	none := strings.Repeat("z", 1000)
	if got := truncateBytesOnLineBoundary(none, 700); got != none[:700] {
		t.Errorf("no newline: got %d bytes, want 700", len(got))
	}

	euroLine := strings.Repeat("€", 300) + "\n" + strings.Repeat("x", 500)
	if got := truncateBytesOnLineBoundary(euroLine, 1100); got != strings.Repeat("€", 300) || !utf8.ValidString(got) {
		t.Errorf("multi-byte line end: got %d bytes, valid %v", len(got), utf8.ValidString(got))
	}

	midRune := strings.Repeat("€", 500)
	if got := truncateBytesOnLineBoundary(midRune, 1000); len(got) != 999 || !utf8.ValidString(got) {
		t.Errorf("rune-boundary fallback: got %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}
