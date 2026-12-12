package llm

import (
	"context"
	"strings"
	"testing"
)

func TestParseSchedule(t *testing.T) {
	var body string
	srv := intentServer(t, "```json\n{\"template\":\"~  7~22 * * ~\",\"ok\":true}\n```", &body)
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())
	template, ok, err := c.ParseSchedule(context.Background(), "einmal pro Woche")
	if err != nil || !ok || template != "~ 7~22 * * ~" {
		t.Fatalf("ParseSchedule = %q, %v, %v", template, ok, err)
	}
	if !strings.Contains(body, "einmal pro Woche") {
		t.Fatalf("the description did not reach the model: %s", body)
	}
}

func TestParseScheduleReplies(t *testing.T) {
	cases := map[string]bool{
		`{"template":"","ok":true}`:          false,
		`not json`:                           false,
		`{"template":"0 9 * * *","ok":true}`: true,
	}
	for reply, want := range cases {
		if _, ok := parseScheduleReply(reply); ok != want {
			t.Errorf("parseScheduleReply(%q) ok = %v, want %v", reply, ok, want)
		}
	}
}

func TestExtractFindings(t *testing.T) {
	var body string
	srv := intentServer(t, `{"items":[{"key":"Dune: Part Three","label":"Dune:  Part Three","source":2},{"key":"dune-part-three","label":"dup"},{"key":"","label":"no key"},{"key":"avengers-doomsday","label":"","source":-1}]}`, &body)
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())
	items, err := c.ExtractFindings(context.Background(), "find films", "Two new films [2]")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %+v", items)
	}
	if items[0] != (Finding{Key: "dune-part-three", Label: "Dune: Part Three", Source: 2}) {
		t.Fatalf("first = %+v", items[0])
	}
	// An item without a key goes by its label.
	if items[1] != (Finding{Key: "no key", Label: "no key", Source: 0}) {
		t.Fatalf("second = %+v", items[1])
	}
	if items[2] != (Finding{Key: "avengers-doomsday", Label: "avengers-doomsday", Source: 0}) {
		t.Fatalf("third = %+v", items[2])
	}
	// Earlier runs never reach the extractor: an item reported before may
	// have news again.
	if strings.Contains(body, "Known keys") || !strings.Contains(body, "Two new films [2]") {
		t.Fatalf("request names known keys or lacks the answer: %s", body)
	}
	// The run is told never to call an item new, so the extractor lists what
	// the answer reports, never only what it presents as new.
	if strings.Contains(strings.ToLower(findingsSystemPrompt), "new") {
		t.Fatalf("the extractor still filters by newness:\n%s", findingsSystemPrompt)
	}
}

func TestParseFindingsBounds(t *testing.T) {
	long := strings.Repeat("a", 100)
	items, ok := parseFindings(`{"items":[{"key":"` + long + `","label":"` + long + `"}]}`)
	if !ok || len(items) != 1 || len(items[0].Key) != 80 || len([]rune(items[0].Label)) != 80 {
		t.Fatalf("items = %+v (ok %v)", items, ok)
	}
	if items, ok := parseFindings(`{"items":[{"key":"","label":""}]}`); ok || items != nil {
		t.Fatalf("an item with neither key nor label = %+v, %v; want no items, not ok", items, ok)
	}
}

// A reply the extractor cannot read is an error, never "nothing new": the
// runner drops a nothing-new run's thread, and must not drop a real answer.
func TestExtractFindingsUnreadableReplyIsAnError(t *testing.T) {
	srv := intentServer(t, "I found nothing new.", new(string))
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())
	if items, err := c.ExtractFindings(context.Background(), "find films", "answer"); err == nil {
		t.Fatalf("prose reply: items %+v, no error", items)
	}
}
