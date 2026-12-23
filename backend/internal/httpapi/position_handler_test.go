package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/trick77/loom/internal/auth"
	"github.com/trick77/loom/internal/turn"
	"github.com/trick77/ship/kit/waittest"
)

func postPosition(s *server, threadID, body string) int {
	rec := httptest.NewRecorder()
	req := authenticatedRequest(http.MethodPost, "/api/threads/"+threadID+"/messages:position", body)
	req.SetPathValue("threadID", threadID)
	s.requireAuth(http.HandlerFunc(s.handleAnswerPosition)).ServeHTTP(rec, req)
	return rec.Code
}

// askPosition has the hub ask, and returns the request's id and the answer.
func askPosition(t *testing.T, hub *turnHub) (string, <-chan positionAnswer) {
	t.Helper()
	from := hub.replayStart()
	hub.startReplayHere()
	got := make(chan positionAnswer, 1)
	go func() {
		p, err := hub.Position(context.Background(), "send_1")
		got <- positionAnswer{point: p, err: err}
	}()
	events, _, _ := hub.wait(waittest.Context(t), max(from, hub.replayStart()), 30_000_000_000, 1<<20)
	if len(events) != 1 || events[0].Name != "position_request" {
		t.Fatalf("events = %v", events)
	}
	var req positionRequest
	if err := json.Unmarshal([]byte(events[0].Data), &req); err != nil || req.ID == "" || req.SendID != "send_1" {
		t.Fatalf("request = %s", events[0].Data)
	}
	return req.ID, got
}

func TestAnswerPosition(t *testing.T) {
	s := newPollServer(t)
	hub := newTurnHub()
	_, unregister := s.activeStreams.registerStream(testUser.ID, "thr_1", "send_1", func(error) {}, hub)
	defer unregister()
	other := newTurnHub()
	_, unregisterOther := s.activeStreams.registerStream("someone_else", "thr_2", "send_1", func(error) {}, other)
	defer unregisterOther()

	id, got := askPosition(t, hub)
	point := `"latitude":47.052,"longitude":8.301}`
	for body, want := range map[string]int{
		`{"requestId":"nope",` + point:                           http.StatusConflict,
		`{"requestId":"` + id + `"}`:                             http.StatusBadRequest,
		`{"requestId":"` + id + `","latitude":91,"longitude":8}`: http.StatusBadRequest,
	} {
		if code := postPosition(s, "thr_1", body); code != want {
			t.Errorf("%s = %d, want %d", body, code, want)
		}
	}
	if code := postPosition(s, "thr_1", `{"requestId":"`+id+`",`+point); code != http.StatusNoContent {
		t.Fatalf("answer = %d", code)
	}
	if a := waittest.Recv(t, "the position", got); a.err != nil || a.point != (turn.Point{Latitude: 47.052, Longitude: 8.301}) {
		t.Fatalf("turn got %+v", a)
	}
	if code := postPosition(s, "thr_1", `{"requestId":"`+id+`",`+point); code != http.StatusConflict {
		t.Fatalf("second answer = %d, want 409", code)
	}

	id, got = askPosition(t, hub)
	if code := postPosition(s, "thr_1", `{"requestId":"`+id+`","failed":true}`); code != http.StatusNoContent {
		t.Fatalf("refusal = %d", code)
	}
	if a := waittest.Recv(t, "the refusal", got); !errors.Is(a.err, turn.ErrNoPosition) {
		t.Fatalf("turn got %+v", a)
	}

	// Another user's turn takes no answer from this one.
	id, _ = askPosition(t, other)
	if code := postPosition(s, "thr_2", `{"requestId":"`+id+`",`+point); code != http.StatusConflict {
		t.Fatalf("another user's turn = %d, want 409", code)
	}
	if !other.answerPosition(id, positionAnswer{}) {
		t.Fatal("the other user's turn no longer waits")
	}

	// The log every follower replays names no point.
	for _, e := range hub.events {
		if strings.Contains(e.Data, "47.05") {
			t.Fatalf("event holds the position: %s", e.Data)
		}
	}
}

// Whether a page can be asked goes by the send, not by the turn: a queued
// message may come from another page.
func TestLocatorGoesByTheSend(t *testing.T) {
	now := time.Now()
	s := &server{}
	s.locatable.now = func() time.Time { return now }
	send := func(id, header string) {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set(locateHeader, header)
		s.locatable.note(r, "u1", id)
	}
	send("phone", "1")
	send("old_tab", "")
	send("", "1")
	c := &turnChain{s: s, user: auth.User{ID: "u1"}, hub: newTurnHub()}
	if c.locator("old_tab") != nil || c.locator("") != nil || (&turnChain{s: s, user: auth.User{ID: "u2"}}).locator("phone") != nil {
		t.Fatal("a page that did not say so is asked")
	}
	page := c.locator("phone")
	if page == nil {
		t.Fatal("a page that can answer is not asked")
	}
	// The turn went on to the old tab's queued message: no event, no wait.
	if _, err := page.Position(context.Background(), "old_tab"); !errors.Is(err, turn.ErrNoPosition) || len(c.hub.events) != 0 {
		t.Fatalf("old tab asked: %v %v", err, c.hub.events)
	}
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if _, err := page.Position(ctx, "phone"); !errors.Is(err, context.Canceled) {
		t.Fatalf("stopped turn: %v", err)
	}
	if c.hub.asked != nil {
		t.Fatal("still waiting after the stop")
	}
	now = now.Add(locatableFor)
	if c.locator("phone") != nil {
		t.Fatal("an expired send is asked")
	}
	if send("next", "1"); len(s.locatable.sends) != 1 {
		t.Fatalf("sends kept = %v", s.locatable.sends)
	}
}
