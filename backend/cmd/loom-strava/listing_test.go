package main

import (
	"strings"
	"testing"
)

func TestListActivities_query(t *testing.T) {
	f, svc, _ := analysisFixture(t)
	h := newServer(config{token: testToken}, svc, "test")
	r := callTool(t, h, userA, "list_activities", `{"query":" LOOP albis "}`)
	if !strings.Contains(r.Text, `name has "loop albis"), newest first: 3`) || strings.Contains(r.Text, "Greifensee") {
		t.Errorf("all words, any order and case:\n%s", r.Text)
	}
	r = callTool(t, h, userA, "list_activities", `{"query":"albis","before":"2026-10-20"}`)
	if !strings.Contains(r.Text, "newest first: 1") || !strings.Contains(r.Text, "id 1008") {
		t.Errorf("with a date:\n%s", r.Text)
	}
	if r = callTool(t, h, userA, "list_activities", `{"query":"gotthard"}`); !strings.Contains(r.Text, `No Strava activities match (name has "gotthard")`) {
		t.Errorf("no match:\n%s", r.Text)
	}
	if r = callTool(t, h, userA, "list_activities", `{"query":" "}`); !strings.Contains(r.Text, "Greifensee") || strings.Contains(r.Text, "name has") {
		t.Errorf("a blank query filters:\n%s", r.Text)
	}

	// Older than the pages a filter reads: a name is looked for on, with a
	// before too, although its window is full of other names.
	for i := range (filterPages + 1) * activitiesPerPage {
		f.addActivity(1, int64(5000+i), "Commute", "Ride", local(2026, 8, 30, 9).AddDate(0, 0, -i), nil, nil)
	}
	f.addActivity(1, 9000, "Gotthard", "Ride", local(2024, 1, 1, 9), nil, nil)
	for _, args := range []string{`{"query":"gotthard"}`, `{"query":"gotthard","before":"2026-10-01"}`} {
		svc2, h2, _ := newTestService(t, f)
		f.mu.Lock()
		f.codes["code-again"] = 1
		f.mu.Unlock()
		connect(t, h2, userA, "code-again")
		if r = callTool(t, h2, userA, "list_activities", args); !strings.Contains(r.Text, "id 9000") || strings.Contains(r.Text, "still being read") {
			t.Errorf("%s: not found that far back (%d indexed):\n%s", args, svc2.indexed(userA), r.Text)
		}
	}
}
