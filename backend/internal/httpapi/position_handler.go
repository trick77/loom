package httpapi

import (
	"context"
	"crypto/rand"
	"maps"
	"net/http"
	"sync"
	"time"

	"github.com/trick77/loom/internal/turn"
	"github.com/trick77/ship/kit/httpx"
)

// locateHeader is sent with a message by a page that can answer a
// position_request: without it the turn never asks, so an old tab or a
// browser without geolocation holds nothing up.
const locateHeader = "X-Loom-Locate"

// locatableSends are the sends whose page said so. By send, not by turn: a
// message queued behind a turn may come from another page than the turn's.
type locatableSends struct {
	mu    sync.Mutex
	sends map[locatableSend]time.Time
	// now is time.Now; tests replace it.
	now func() time.Time
}

type locatableSend struct{ userID, sendID string }

// locatableFor outlives any wait in the queue; a forgotten send is not asked.
const locatableFor = time.Hour

func (l *locatableSends) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

// note remembers the request's send when its page can answer.
func (l *locatableSends) note(r *http.Request, userID, sendID string) {
	if sendID == "" || r.Header.Get(locateHeader) != "1" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	maps.DeleteFunc(l.sends, func(_ locatableSend, at time.Time) bool { return now.Sub(at) >= locatableFor })
	if l.sends == nil {
		l.sends = map[locatableSend]time.Time{}
	}
	l.sends[locatableSend{userID, sendID}] = now
}

func (l *locatableSends) has(userID, sendID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.sends[locatableSend{userID, sendID}]
	return ok && l.clock().Sub(at) < locatableFor
}

// positionRequest asks the page that sent SendID for the browser's position.
// Every page following the thread reads it, a second device too: only the
// sender's own answers.
type positionRequest struct {
	ID     string `json:"id"`
	SendID string `json:"sendId"`
}

// positionAsk is a position the turn waits for.
type positionAsk struct {
	id     string
	answer chan positionAnswer
}

type positionAnswer struct {
	point turn.Point
	err   error
}

// Position asks over the turn's events: the request goes
// out like any event, the answer comes back by handleAnswerPosition. The point
// is only handed on, never stored or logged, and is no event.
func (h *turnHub) Position(ctx context.Context, sendID string) (turn.Point, error) {
	ask := &positionAsk{id: rand.Text(), answer: make(chan positionAnswer, 1)}
	h.mu.Lock()
	h.asked = ask
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		if h.asked == ask {
			h.asked = nil
		}
		h.mu.Unlock()
	}()
	if err := h.SendJSON("position_request", positionRequest{ID: ask.id, SendID: sendID}); err != nil {
		return turn.Point{}, err
	}
	select {
	case got := <-ask.answer:
		return got.point, got.err
	case <-ctx.Done():
		return turn.Point{}, context.Cause(ctx)
	}
}

// answerPosition hands the turn its answer, once; false when it does not wait
// for this one.
func (h *turnHub) answerPosition(id string, answer positionAnswer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asked == nil || h.asked.id != id {
		return false
	}
	h.asked.answer <- answer
	h.asked = nil
	return true
}

// handleAnswerPosition is the page's answer to a position_request: the point,
// or none when the user or the browser refused. 409 when the thread's turn
// waits for no such answer (any more).
func (s *server) handleAnswerPosition(w http.ResponseWriter, r *http.Request) {
	user, ok := currentUser(w, r)
	if !ok {
		return
	}
	var body struct {
		pointBody
		RequestID string `json:"requestId"`
		// Failed: there is no position; the point is then left out.
		Failed bool `json:"failed"`
	}
	if !httpx.DecodeJSON(w, r, &body, maxLocationBody) {
		return
	}
	answer := positionAnswer{err: turn.ErrNoPosition}
	if !body.Failed {
		if !body.valid() {
			httpx.WriteError(w, http.StatusBadRequest, pointProblem)
			return
		}
		answer = positionAnswer{point: turn.Point{Latitude: *body.Latitude, Longitude: *body.Longitude}}
	}
	hub := s.activeStreams.lookup(user.ID, r.PathValue("threadID"))
	if hub == nil || !hub.answerPosition(body.RequestID, answer) {
		httpx.WriteError(w, http.StatusConflict, "no position is asked for")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// locator is what the turn answering sendID asks for the position; nil when
// the page that sent it cannot answer.
func (c *turnChain) locator(sendID string) turn.Locator {
	if !c.s.locatable.has(c.user.ID, sendID) {
		return nil
	}
	return pageLocator{c}
}

// pageLocator implements turn.Locator. It checks the send again: by then the
// turn may answer a queued message of another page.
type pageLocator struct{ c *turnChain }

func (p pageLocator) Position(ctx context.Context, sendID string) (turn.Point, error) {
	if !p.c.s.locatable.has(p.c.user.ID, sendID) {
		return turn.Point{}, turn.ErrNoPosition
	}
	return p.c.hub.Position(ctx, sendID)
}
