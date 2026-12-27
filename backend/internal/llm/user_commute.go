package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trick77/toolkit/llmwire"
)

// UserCommute is the way to work by car as the user's facts state it.
type UserCommute struct {
	// Road is the motorway as the facts name it ("A14"), "" when they do not.
	Road string       `json:"road"`
	From CommutePlace `json:"from"`
	To   CommutePlace `json:"to"`
	// Days are ISO weekdays, 1 Monday to 7 Sunday.
	Days []int `json:"days"`
	// Out and Back are when each way is driven; nil when the facts do not say.
	Out    *CommuteTime `json:"out"`
	Back   *CommuteTime `json:"back"`
	FactID string       `json:"fact"`
}

// CommutePlace is a town as a map search finds it.
type CommutePlace struct {
	Place   string `json:"place"`
	Country string `json:"country"`
}

// CommuteTime is HH:MM to HH:MM of one day.
type CommuteTime struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

const userCommuteMaxCompletionTokens = 400

const userCommuteSystemPrompt = `You read the facts known about a user and say how they drive to work by car. Reply with ONLY a JSON object: {"commute":{"road":"...","from":{"place":"...","country":".."},"to":{"place":"...","country":".."},"days":[1,2,3,4,5],"out":{"start":"HH:MM","end":"HH:MM"} or null,"back":{"start":"HH:MM","end":"HH:MM"} or null,"fact":"<id>"} or null}.

- Only a regular drive to work by car that the facts state. By train, bus, bike or on foot, a single trip, or no word of how: {"commute":null}. Never guess one from a home and an employer.
- road: the motorway they take, as its number ("A14"), only when the facts name it, else "".
- from: where the drive to work starts, to: where it ends. place: the town as a map search finds it, no street. The start is not stated but the home is: the home. country: its ISO 3166-1 alpha-2 code only when the facts state it, else "".
- days: ISO weekdays, 1 is Monday. Not stated: Monday to Friday.
- out: when they drive to work, back: when they drive home, 24-hour clock. A single time given ("around 7") is the middle of an hour: "06:30" to "07:30". Not stated: null, never a guess.
- When facts disagree, the one seen last wins. fact: the id of the fact that states the drive.`

// ResolveUserCommute reads the user's way to work by car from their facts; nil
// when they name none. A gate call: the answer is places and times, never
// prose. An unreadable reply is an error.
func (c *Client) ResolveUserCommute(ctx context.Context, facts []FactInput) (*UserCommute, error) {
	var b strings.Builder
	b.WriteString("Facts (JSON):\n")
	writeJSON(&b, facts)
	b.WriteString("\n\nJSON:")
	reply, err := c.shortGate(ctx, []Message{
		{Role: "system", Content: userCommuteSystemPrompt},
		{Role: "user", Content: b.String()},
	}, userCommuteMaxCompletionTokens, nil)
	if err != nil {
		return nil, err
	}
	if reply.Empty {
		return nil, errors.New("commute reply is empty")
	}
	out, ok := parseUserCommute(reply.Content, facts)
	if !ok {
		return nil, fmt.Errorf("commute reply is not a commute object (finish_reason=%q completion_tokens=%d)", reply.FinishReason, reply.Usage.CompletionTokens)
	}
	return out, nil
}

var clockPattern = regexp.MustCompile(`^\d{2}:\d{2}$`)

// maxCommuteWindow bounds a way's time: "during the day" is no time to watch.
const maxCommuteWindow = 5 * time.Hour

// parseUserCommute reads the reply; one without both places, a time or a fact
// in the list is no commute rather than trusted. A bare null is none too: an
// error would ask again at every sweep.
func parseUserCommute(reply string, facts []FactInput) (*UserCommute, bool) {
	if strings.TrimSpace(reply) == "null" {
		return nil, true
	}
	raw, found := llmwire.JSONObject(reply)
	if !found {
		return nil, false
	}
	var body struct {
		Commute *UserCommute `json:"commute"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		return nil, false
	}
	c := body.Commute
	if c == nil {
		return nil, true
	}
	c.Road = strings.TrimSpace(c.Road)
	c.From, c.To = cleanPlace(c.From), cleanPlace(c.To)
	c.Out, c.Back = cleanTime(c.Out), cleanTime(c.Back)
	c.Days = slices.DeleteFunc(c.Days, func(d int) bool { return d < 1 || d > 7 })
	slices.Sort(c.Days)
	c.Days = slices.Compact(c.Days)
	known := slices.ContainsFunc(facts, func(f FactInput) bool { return f.ID == c.FactID })
	if !known || len(c.Days) == 0 || (c.Out == nil && c.Back == nil) || c.From.Place == "" || c.To.Place == "" ||
		len([]rune(c.Road)) > 40 {
		return nil, true
	}
	return c, true
}

func cleanPlace(p CommutePlace) CommutePlace {
	p.Place = strings.Join(strings.Fields(p.Place), " ")
	p.Country = strings.ToUpper(strings.TrimSpace(p.Country))
	if len(p.Country) != 2 {
		p.Country = ""
	}
	if len([]rune(p.Place)) > 100 {
		p.Place = ""
	}
	return p
}

func cleanTime(t *CommuteTime) *CommuteTime {
	if t == nil || !clockPattern.MatchString(t.Start) || !clockPattern.MatchString(t.End) {
		return nil
	}
	start, errStart := time.Parse("15:04", t.Start)
	end, errEnd := time.Parse("15:04", t.End)
	if d := end.Sub(start); errStart != nil || errEnd != nil || d <= 0 || d > maxCommuteWindow {
		return nil
	}
	return t
}
