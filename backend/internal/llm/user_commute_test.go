package llm

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestResolveUserCommute(t *testing.T) {
	var body string
	srv := intentServer(t, `{"commute":{"road":" A14 ","from":{"place":" Rotkreuz ","country":"ch"},"to":{"place":"Luzern","country":"Schweiz"},`+
		`"days":[5,1,2,3,4,1,9],"out":{"start":"07:00","end":"08:00"},"back":{"start":"17:00","end":"18:00"},"fact":"f1"}}`, &body)
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())
	got, err := c.ResolveUserCommute(context.Background(), []FactInput{{ID: "f1", Content: "Drives to work via A14", LastSeen: "2026-12-20"}})
	if err != nil {
		t.Fatal(err)
	}
	want := &UserCommute{Road: "A14", From: CommutePlace{Place: "Rotkreuz", Country: "CH"}, To: CommutePlace{Place: "Luzern"}, Days: []int{1, 2, 3, 4, 5},
		Out: &CommuteTime{"07:00", "08:00"}, Back: &CommuteTime{"17:00", "18:00"}, FactID: "f1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
	if !strings.Contains(body, "Drives to work via A14") {
		t.Fatal("the facts are not in the request")
	}
}

func TestParseUserCommuteDropsWhatItCannotTrust(t *testing.T) {
	facts := []FactInput{{ID: "f1"}}
	places := `"from":{"place":"Rotkreuz"},"to":{"place":"Luzern"},"days":[1],`
	for reply, want := range map[string]bool{
		`{"commute":null}`: false,
		"null":             false,
		" null\n":          false,
		`{"commute":{` + places + `"out":{"start":"07:00","end":"08:00"},"fact":"f1"}}`:                                             true,
		`{"commute":{` + places + `"back":{"start":"17:00","end":"18:00"},"fact":"f1"}}`:                                            true,
		`{"commute":{` + places + `"out":{"start":"07:00","end":"08:00"},"fact":"f9"}}`:                                             false,
		`{"commute":{` + places + `"out":{"start":"08:00","end":"07:00"},"fact":"f1"}}`:                                             false,
		`{"commute":{` + places + `"out":{"start":"06:00","end":"18:00"},"fact":"f1"}}`:                                             false,
		`{"commute":{` + places + `"out":{"start":"7","end":"25:00"},"fact":"f1"}}`:                                                 false,
		`{"commute":{` + places + `"fact":"f1"}}`:                                                                                   false,
		`{"commute":{"from":{"place":"Rotkreuz"},"to":{"place":" "},"days":[1],"out":{"start":"07:00","end":"08:00"},"fact":"f1"}}`: false,
	} {
		got, ok := parseUserCommute(reply, facts)
		if !ok || (got != nil) != want {
			t.Errorf("%s: %+v, readable %v", reply, got, ok)
		}
	}
	if _, ok := parseUserCommute("no json", facts); ok {
		t.Error("prose read as a commute")
	}
}

func TestResolveUserCommuteKeepsAnUnreadableReplyOutOfTheError(t *testing.T) {
	var body string
	srv := intentServer(t, "They drive from Rotkreuz", &body)
	defer srv.Close()
	c := mustClient(t, Config{BaseURL: srv.URL, APIKey: "k"}, srv.Client())
	_, err := c.ResolveUserCommute(context.Background(), []FactInput{{ID: "f1"}})
	if err == nil || !strings.Contains(err.Error(), "finish_reason=") || strings.Contains(err.Error(), "Rotkreuz") {
		t.Fatalf("err = %v", err)
	}
}
