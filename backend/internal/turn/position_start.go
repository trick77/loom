package turn

import (
	"log/slog"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/trick77/loom/internal/chat"
	"github.com/trick77/loom/internal/llm"
)

// startGuard holds back a trip whose start the user never named: told only by
// the tool, the model still took the home from the memory. Each start is
// refused once; the model repeats the call when the user did mean it in words
// that do not match ("from home", Genf for Genève, "yes").
type startGuard struct {
	// refused holds the round each start was refused in. A second call of the
	// same round is no repeat: the model wrote both before reading why.
	refused map[string]int
	// rearmed is set once the refusals were forgotten because the position
	// was not to be had: the model then falls back to the home it knows.
	rearmed bool
}

func (g *startGuard) rearm() {
	if !g.rearmed {
		*g = startGuard{rearmed: true}
	}
}

const (
	startNotNamed = "Not run: the user did not name this start. Call the connections tool with \"" + herePlace + "\" as the start: loom asks their browser."
	// boardNotNamed is for a board, which takes no position.
	boardNotNamed = "Not run: the user did not name this stop. If they named a destination, call the connections tool with \"" + herePlace +
		"\" as the start: loom asks their browser. If they named none, ask them which stop they mean."
	boardNotHere = "Not run: this tool takes a stop's name, not \"" + herePlace + "\". If the user named a destination, call the connections tool with \"" +
		herePlace + "\" as the start. If they named none, ask them which stop they mean."
	startRepeat = " Only if the user did mean this place (spelled differently, as their home or work, by confirming it or pointing at it, or as a stop of the trip they asked for), repeat the same call."
)

// guessedStart refuses a call that starts at a place the user did not name;
// "" lets it run. Only where the page can be asked instead.
func (t *Run) guessedStart(call llm.ToolCall, round int) string {
	policy := t.e.toolPolicy(call.Function.Name)
	if policy.startArg == "" || t.locator == nil {
		return ""
	}
	args, err := parseToolArguments(call.Function.Arguments)
	if err != nil {
		return "" // the call itself reports it
	}
	start := stringArg(args, policy.startArg)
	takesHere := slices.Contains(policy.positionArgs, policy.startArg)
	if isHere(start) {
		if takesHere {
			return ""
		}
		return boardNotHere
	}
	if notStart, _ := args[policy.startUnless].(bool); notStart || strings.TrimSpace(start) == "" {
		return ""
	}
	if t.here != nil && t.here.err == nil {
		return "" // the start is known: this looks at a stop on the way
	}
	if t.userNamed(start, stringArg(args, "to")) {
		return ""
	}
	key := startKey(start)
	if at, ok := t.tripStart.refused[key]; ok && at != round {
		return ""
	}
	if t.tripStart.refused == nil {
		t.tripStart.refused = map[string]int{}
	}
	t.tripStart.refused[key] = round
	slog.Info("trip start not named by the user", "thread_id", t.thread.ID, "tool", call.Function.Name)
	switch {
	case t.here != nil:
		return noPosition + startRepeat
	case t.readOutside || t.ideasRead:
		return positionAfterOutside + startRepeat
	case !takesHere:
		return boardNotNamed + startRepeat
	}
	return startNotNamed + startRepeat
}

// The words that tell a start from a destination, without accents, in the
// languages of the timetable.
var (
	// kindWords say what kind of place it is, not which. "Zug" is a town too.
	kindWords   = []string{"bahnhof", "hauptbahnhof", "hbf", "station", "gare", "stazione", "bus", "tram", "zug", "train", "main", "schweiz", "switzerland", "suisse", "svizzera"}
	fromWords   = []string{"from", "von", "vom", "ab", "in", "im", "at", "near", "bei", "depuis", "de", "du", "da", "dal", "dalla"}
	towardWords = []string{"to", "nach", "zu", "zum", "zur", "bis", "a", "au", "vers", "pour", "per", "towards", "until"}
	articles    = []string{"the", "der", "die", "das", "dem", "den", "la", "le", "il", "lo"}
)

// zugTown is the town whose name is also the German word for a train: only
// "von Zug" names it.
const zugTown = "zug"

// startKey is a place without the words for its kind: Rotkreuz and "Rotkreuz,
// Bahnhof" are one start.
func startKey(place string) string {
	words := placeWords(place)
	telling := slices.DeleteFunc(slices.Clone(words), func(w string) bool { return slices.Contains(kindWords, w) })
	if len(telling) == 0 {
		telling = words
	}
	return strings.Join(telling, " ")
}

// saidPlaces are the words of the user that may name a start.
type saidPlaces struct {
	// start are the words said as one ("from Bern", "Bern to Zug"), in any
	// message of the thread.
	start map[string]bool
	// loose are all words but the destinations of the messages this turn
	// answers. Not of earlier ones: a town mentioned there is no start.
	loose map[string]bool
}

// userNamed reports whether the user wrote a word of the place as a start. A
// loose word the destination has too tells nothing: they named that one.
func (t *Run) userNamed(place, destination string) bool {
	other := placeWords(destination)
	var telling, short []string
	town := false
	for _, w := range placeWords(place) {
		switch {
		case slices.Contains(kindWords, w):
			town = town || w == zugTown
		case len([]rune(w)) < 3:
			short = append(short, w)
		default:
			telling = append(telling, w)
		}
	}
	if len(telling) == 0 {
		telling = short // the town Au
	}
	if len(telling) == 0 {
		return town && t.said.start[zugTown]
	}
	return slices.ContainsFunc(telling, func(w string) bool {
		return t.said.start[w] || t.said.loose[w] && !slices.Contains(other, w)
	})
}

// noteUserWords adds what the user wrote; a quoted passage is not theirs.
// answered are messages this turn answers.
func (t *Run) noteUserWords(answered bool, messages ...chat.Message) {
	if t.locator == nil {
		return
	}
	if t.said.start == nil {
		t.said = saidPlaces{start: map[string]bool{}, loose: map[string]bool{}}
	}
	for _, m := range messages {
		if m.Role == chat.RoleUser {
			t.said.note(placeWords(chat.WithoutOutsideText(m)), answered)
		}
	}
}

// placeSpan is how many words after "from" or "to" may name the place.
const placeSpan = 3

func (s *saidPlaces) note(words []string, answered bool) {
	var into string // "from" or "toward" while in such a span
	left := 0
	for i, w := range words {
		switch {
		case slices.Contains(fromWords, w):
			into, left = "from", placeSpan
			continue
		// "Au" is a town where a start is expected ("von Au").
		case slices.Contains(towardWords, w) && (into != "from" || left < placeSpan):
			// "Bern to Zug": what stands before is the start.
			if i > 0 && into != "toward" && !slices.Contains(kindWords, words[i-1]) {
				s.start[words[i-1]] = true
			}
			into, left = "toward", placeSpan
			continue
		case slices.Contains(articles, w):
			if left < placeSpan {
				into = "" // "ab Bern der Zug"
			}
			continue
		}
		if into == "from" {
			s.start[w] = true
		}
		if answered && into != "toward" {
			s.loose[w] = true
		}
		if left--; left <= 0 {
			into = ""
		}
	}
}

// placeWords are the words of text in lower case without accents.
func placeWords(text string) []string {
	plain := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, norm.NFKD.String(text))
	return strings.FieldsFunc(plain, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}
