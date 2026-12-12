package turn

import (
	"strings"
	"testing"
)

func TestDropImages(t *testing.T) {
	cases := map[string]string{
		"a ![poster](https://evil.example/p.png?d=1) b":     "a poster b",
		"![![x](y)](https://evil.example/?d=nested)":        "x",
		"![a [b] c](https://evil.example/?d=balanced)":      "[a [b] c](https://evil.example/?d=balanced)",
		"![ref]\n\n[ref]: https://evil.example/?d=shortcut": "[ref]\n\n[ref]: https://evil.example/?d=shortcut",
		"!![x](https://evil.example/?d=bang)":               "!x",
		"see [the page](https://arena.ch/programm)":         "see [the page](https://arena.ch/programm)",
		// Code blocks are not spared: where one ends is the renderer's call.
		"```bash``` x\n![p](https://evil.example/)": "```bash``` x\np",
		"~~~~\n![a](b)\n~~~\n![c](d)":               "~~~~\na\n~~~\nc",
		// A chart's placement line names a stored file bare: no URL, nothing
		// loads from it (the UI shows the artifact), so it stays.
		"A\n\n![Heart rate](hr_profile_7-2.png)\n\nB":      "A\n\n![Heart rate](hr_profile_7-2.png)\n\nB",
		"![![x](y.png)](https://evil.example/?d=wrap)":     "![x](y.png)",
		"![x](../y.png) ![x](y.png?d=1) ![x](/y.png)":      "x x x",
		"![x](https://evil.example/y.png) ![a [b]](y.png)": "x [a [b]](y.png)",
		"!\x00![x](y.png)": "!![x](y.png)",
	}
	for in, want := range cases {
		if got := dropImages(in); got != want {
			t.Errorf("dropImages(%q) = %q, want %q", in, got, want)
		}
	}
}

// An image left in a fenced block never renders, and no prose image remains.
func TestDropImagesLeavesNoProseImage(t *testing.T) {
	for _, in := range []string{"!![", "![![![", "x ![y] ![z][w] ![", "\\![a](b)"} {
		if got := dropImages(in); strings.Contains(got, "![") {
			t.Errorf("dropImages(%q) = %q still holds an image", in, got)
		}
	}
}

func TestDropAnswerImagesCleansReasoning(t *testing.T) {
	out := dropAnswerImages(LoopResult{
		ActivityTrace: []ActivityTraceEvent{reasoningEvent("r1", "think ![x](https://evil.example/?d=1)")},
		Blocks: []ContentBlock{
			{Type: "trace", Events: []ActivityTraceEvent{reasoningEvent("r1", "think ![x](https://evil.example/?d=1)")}},
			{Type: "text", Content: "![y](https://evil.example/?d=2)"},
		},
	})
	if got := out.ActivityTrace[0].Content; got != "think x" {
		t.Fatalf("trace reasoning = %q", got)
	}
	if got := out.Blocks[0].Events[0].Content; got != "think x" {
		t.Fatalf("block reasoning = %q", got)
	}
	if got := out.Blocks[1].Content; got != "y" {
		t.Fatalf("text block = %q", got)
	}
}

// A scheduled run's output cap must never cut a markdown link in half: the cut
// backs off to the last newline so every kept entry stays whole.
func TestCapScheduledOutputKeepsWholeLines(t *testing.T) {
	line := "- [Title n — Artist](https://music.apple.com/ch/album/some-long-slug/1234567890?i=1234567890) · Album · 3:21"
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString(line)
		b.WriteString("\n")
	}
	output := b.String()
	if len(output) <= scheduledToolResultBytes {
		t.Fatalf("test output (%d bytes) does not exceed the cap %d", len(output), scheduledToolResultBytes)
	}

	run := &Run{e: &Engine{mcp: fakeMCPService{}}, scheduled: &ScheduledRun{}}
	got := run.capScheduledOutput("search__web", output)

	if len(got) > scheduledToolResultBytes {
		t.Fatalf("len(capped) = %d, over the cap %d", len(got), scheduledToolResultBytes)
	}
	if !strings.HasSuffix(got, "\n"+truncationEllipsis) {
		t.Fatalf("capped output does not end with a newline + %q: %q", truncationEllipsis, got[max(0, len(got)-20):])
	}
	inputLines := map[string]bool{}
	for _, l := range strings.Split(output, "\n") {
		inputLines[l] = true
	}
	gotLines := strings.Split(got, "\n")
	for i, l := range gotLines {
		if i == len(gotLines)-1 && l == truncationEllipsis {
			continue
		}
		if !inputLines[l] {
			t.Errorf("kept line %d is not a whole input line: %q", i, l)
		}
	}
}
