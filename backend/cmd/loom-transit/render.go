package main

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/trick77/toolkit/mcpserver"
)

const (
	// maxNotices and maxNoticeRunes keep a day of trouble a few thousand
	// tokens: a notice's parts are each cut to maxNoticeRunes.
	maxNotices     = len(noticeLetters)
	maxNoticeRunes = 400
	noticeLetters  = "ABCDEFGH"
)

// The credits the timetable's terms and the footpaths' licence ask for; as
// sources, so a chat answer cites them.
var (
	timetableSource = mcpserver.Source{URL: "https://opentransportdata.swiss/", Title: "Timetable data: opentransportdata.swiss"}
	footpathSource  = mcpserver.Source{URL: "https://www.openstreetmap.org/copyright", Title: "Footpaths © OpenStreetMap contributors"}
)

// matchNotes says which place each name was taken for where that was a guess.
func matchNotes(matches ...match) string {
	var b strings.Builder
	for _, m := range matches {
		if len(m.others) == 0 && strings.EqualFold(m.name, m.query) {
			continue
		}
		fmt.Fprintf(&b, "%q was read as %s", m.query, m.name)
		if len(m.others) > 0 {
			fmt.Fprintf(&b, "; other matches: %s", strings.Join(m.others, " / "))
		}
		b.WriteString(".\n")
	}
	return b.String()
}

func (t *transit) renderTrips(from, to match, at time.Time, arriveBy bool, lang string, answer tripAnswer) mcpserver.Result {
	var b strings.Builder
	mode := "leaving from"
	if arriveBy {
		mode = "arriving by"
	}
	fmt.Fprintf(&b, "%s → %s, %s %s, Swiss time. A time is the timetable's, with the delay after it.\n",
		from.name, to.name, mode, at.In(t.zone).Format("Mon 2 Jan 2006 15:04"))
	b.WriteString(matchNotes(from, to))
	travel := window{at, at}
	for i, trip := range answer.trips {
		if i == 0 {
			travel = window{trip.Start, trip.End}
		}
		travel = travel.with(trip.Start).with(trip.End)
	}
	notices := newNotices(answer.situations, lang, t.zone, travel)
	walks := false
	for i, trip := range answer.trips {
		fmt.Fprintf(&b, "\nConnection %d: %s → %s", i+1, t.clock(trip.Start, at), t.clock(trip.End, trip.Start))
		if m := minutes(trip.Duration); m > 0 {
			fmt.Fprintf(&b, ", %s", span(m))
		}
		switch trip.Transfers {
		case 0:
			b.WriteString(", direct")
		case 1:
			b.WriteString(", 1 transfer")
		default:
			fmt.Fprintf(&b, ", %d transfers", trip.Transfers)
		}
		// A leg may be cancelled without the trip saying so.
		cancelled, infeasible := trip.Cancelled, trip.Infeasible
		for _, leg := range trip.Legs {
			if leg.Timed != nil {
				cancelled = cancelled || leg.Timed.Service.Cancelled
				infeasible = infeasible || leg.Timed.Service.Infeasible
			}
		}
		if cancelled {
			b.WriteString(", CANCELLED, not possible as listed")
		} else if infeasible {
			b.WriteString(", NOT POSSIBLE as listed (a transfer is missed)")
		}
		b.WriteString("\n")
		at := "" // the stop the last ride ended at
		for _, leg := range trip.Legs {
			switch {
			case leg.Transfer != nil && at != "" && leg.Transfer.End.in(lang) == at:
				fmt.Fprintf(&b, "- change at %s, %s on foot\n", at, span(minutes(leg.Transfer.Duration)))
			case leg.Timed != nil:
				l := leg.Timed
				at = l.Alight.Stop.in(lang)
				fmt.Fprintf(&b, "- %s: %s → %s%s\n", serviceName(l.Service, lang, false), t.call(l.Board, l.Board.Departure, trip.Start, lang),
					t.call(l.Alight, l.Alight.Arrival, trip.Start, lang), notices.mark(l.Service.Refs, l.Board.Refs, l.Alight.Refs))
			case leg.Transfer != nil:
				walks = true
				b.WriteString(walk(*leg.Transfer, to, lang))
			case leg.Continuous != nil:
				walks = true
				b.WriteString(walk(*leg.Continuous, to, lang))
			}
		}
		if m := notices.mark(trip.Refs); m != "" {
			fmt.Fprintf(&b, "- whole connection%s\n", m)
		}
	}
	b.WriteString(notices.text())
	sources := []mcpserver.Source{timetableSource}
	if walks {
		sources = append(sources, footpathSource)
	}
	return mcpserver.Result{Text: b.String(), Sources: sources}
}

func (t *transit) renderBoard(stop match, at time.Time, arrivals bool, lang string, answer boardAnswer) mcpserver.Result {
	var b strings.Builder
	kind := "Departures from"
	if arrivals {
		kind = "Arrivals at"
	}
	fmt.Fprintf(&b, "%s %s from %s, Swiss time. A time is the timetable's, with the delay after it.\n",
		kind, stop.name, at.In(t.zone).Format("Mon 2 Jan 2006 15:04"))
	b.WriteString(matchNotes(stop))
	timeOf := func(e ojpEvent) *ojpTime {
		if arrivals {
			return e.Call.Arrival
		}
		return e.Call.Departure
	}
	shown := window{at, at}
	for _, e := range answer.events {
		if when := timeOf(e); when != nil {
			shown = shown.with(when.Timetabled)
		}
	}
	notices := newNotices(answer.situations, lang, t.zone, shown)
	for _, e := range answer.events {
		when := timeOf(e)
		if when == nil {
			continue
		}
		fmt.Fprintf(&b, "- %s %s", t.live(*when, at), serviceName(e.Service, lang, arrivals))
		// A stop area holds several stops: name the one it leaves from.
		if name := e.Call.Stop.in(lang); name != "" && name != stop.name {
			fmt.Fprintf(&b, ", at %s", name)
		}
		b.WriteString(platform(e.Call, lang))
		b.WriteString(callState(e.Call))
		b.WriteString(notices.mark(e.Service.Refs, e.Call.Refs) + "\n")
	}
	b.WriteString(notices.text())
	return mcpserver.Result{Text: b.String(), Sources: []mcpserver.Source{timetableSource}}
}

// serviceName is a ride's line and direction ("IC 81 to Interlaken Ost"), its
// origin on an arrivals board.
func serviceName(s ojpService, lang string, arriving bool) string {
	name := s.Name.in(lang)
	if name == "" {
		name = strings.TrimSpace(s.Mode + " " + s.Number)
	}
	if s.Mode != "" && s.Mode != "rail" && !strings.HasPrefix(strings.ToLower(name), s.Mode) {
		name = s.Mode + " " + name
	}
	if from := s.Origin.in(lang); arriving && from != "" {
		name += " from " + from
	} else if to := s.Destination.in(lang); !arriving && to != "" {
		name += " to " + to
	}
	if s.Unplanned {
		name += " (extra service)"
	}
	if s.Cancelled {
		name += " CANCELLED"
	}
	return name
}

// call is one stop of a ride: time, delay, name, platform.
func (t *transit) call(c ojpCall, when *ojpTime, day time.Time, lang string) string {
	var out string
	if when != nil {
		out = t.live(*when, day) + " "
	}
	return out + c.Stop.in(lang) + platform(c, lang) + callState(c)
}

func callState(c ojpCall) string {
	switch {
	case c.NotServiced:
		return ", STOP NOT SERVED"
	case c.NoBoarding:
		return ", no boarding"
	case c.NoAlighting:
		return ", no getting off"
	}
	return ""
}

func platform(c ojpCall, lang string) string {
	planned, estimated := c.PlannedQuay.in(lang), c.EstimatedQuay.in(lang)
	switch {
	case estimated != "" && planned != "" && samePlatform(planned, estimated):
		return ", platform " + estimated
	case estimated != "" && planned != "":
		return fmt.Sprintf(", platform %s (CHANGED from %s)", estimated, planned)
	case planned != "":
		return ", platform " + planned
	case estimated != "":
		return ", platform " + estimated
	}
	return ""
}

// platformPattern is a track in a platform's name: a bay's letter, the number,
// its sectors ("B2", "13AB", "12A-C").
var platformPattern = regexp.MustCompile(`([A-Z]*)(\d+)([A-Z]*(?:-[A-Z]+)?)`)

// samePlatform: one of the two may name a pair ("43/44") or the sectors
// ("13AB") of the track the other names; a traveller changes nothing then.
func samePlatform(planned, estimated string) bool {
	if planned == estimated {
		return true
	}
	for _, p := range platformPattern.FindAllStringSubmatch(strings.ToUpper(planned), -1) {
		for _, e := range platformPattern.FindAllStringSubmatch(strings.ToUpper(estimated), -1) {
			if p[1] == e[1] && p[2] == e[2] && sectorsMeet(strings.Trim(p[3], "-"), strings.Trim(e[3], "-")) {
				return true
			}
		}
	}
	return false
}

// sectorsMeet compares two ranges of sectors, from the first to the last
// letter; without any it is the whole track.
func sectorsMeet(a, b string) bool {
	return a == "" || b == "" || a[0] <= b[len(b)-1] && b[0] <= a[len(a)-1]
}

// live is a timetabled time with its delay; without real time, the time only.
func (t *transit) live(v ojpTime, day time.Time) string {
	out := t.clock(v.Timetabled, day)
	if v.Estimated == nil {
		return out
	}
	// Rounded down, as the boards at the station do.
	switch late := int(math.Floor(v.Estimated.Sub(v.Timetabled).Minutes())); {
	case late > 0:
		out += fmt.Sprintf(" (+%d min)", late)
	case late < -1:
		out += fmt.Sprintf(" (%d min early)", -late)
	}
	return out
}

// clock is a time of day, with the date where it is another day than day's.
func (t *transit) clock(v, day time.Time) string {
	v, day = v.In(t.zone), day.In(t.zone)
	if v.Format(time.DateOnly) != day.Format(time.DateOnly) {
		return v.Format("Mon 2 Jan 15:04")
	}
	return v.Format("15:04")
}

func span(m int) string {
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

// walk is a way on foot (or by the mode it names) to the next stop.
func walk(w ojpWalk, to match, lang string) string {
	how := "walk"
	if w.Mode != "" && w.Mode != "foot" {
		how = w.Mode
	}
	end := w.End.in(lang)
	// The planner names a bare point "END".
	if end == "" || strings.EqualFold(end, "end") {
		end = to.name
	}
	return fmt.Sprintf("- %s %s to %s\n", how, span(minutes(w.Duration)), end)
}

// notices letters the disruption notices as the rides refer to them: numbers
// are loom's own, for sources.
type notices struct {
	byNumber map[string]string
	order    []string // every notice's number, as sent
	used     []string // the numbers referred to, in letter order
}

// window is the time an answer's rides cover.
type window struct{ from, to time.Time }

func (w window) with(t time.Time) window {
	if t.Before(w.from) {
		w.from = t
	}
	if t.After(w.to) {
		w.to = t
	}
	return w
}

func newNotices(situations []ojpSituation, lang string, zone *time.Location, rides window) *notices {
	n := &notices{byNumber: map[string]string{}}
	for _, s := range situations {
		s.Number = strings.TrimSpace(s.Number)
		text := noticeText(s, lang, zone, rides)
		if _, seen := n.byNumber[s.Number]; seen || text == "" {
			continue
		}
		n.byNumber[s.Number] = text
		n.order = append(n.order, s.Number)
	}
	return n
}

// mark is the letters of the notices a ride refers to, "" for none. A notice
// past the last letter still marks its ride: unmarked it would read as fine.
func (n *notices) mark(refs ...[]string) string {
	var letters []string
	leftOut := false
	for _, list := range refs {
		for _, ref := range list {
			ref = strings.TrimSpace(ref)
			if n.byNumber[ref] == "" {
				continue
			}
			i := slices.Index(n.used, ref)
			if i < 0 {
				if len(n.used) == maxNotices {
					leftOut = true
					continue
				}
				i = len(n.used)
				n.used = append(n.used, ref)
			}
			if letter := noticeLetters[i : i+1]; !slices.Contains(letters, letter) {
				letters = append(letters, letter)
			}
		}
	}
	if leftOut {
		letters = append(letters, "notice left out")
	}
	if len(letters) == 0 {
		return ""
	}
	return " [disruption " + strings.Join(letters, ", ") + "]"
}

// text lists the notices: the marked ones, then the ones the provider ties
// to no ride. Both together at most maxNotices.
func (n *notices) text() string {
	var b strings.Builder
	if len(n.used) > 0 {
		b.WriteString("\nDisruptions:\n")
		for i, number := range n.used {
			fmt.Fprintf(&b, "%s: %s\n", noticeLetters[i:i+1], n.byNumber[number])
		}
	}
	room, left := maxNotices-len(n.used), 0
	first := true
	for _, number := range n.order {
		if slices.Contains(n.used, number) {
			continue
		}
		if room == 0 {
			left++
			continue
		}
		if first {
			b.WriteString("\nDisruptions reported around this route, not tied to one ride:\n")
			first = false
		}
		fmt.Fprintf(&b, "- %s\n", n.byNumber[number])
		room--
	}
	if left > 0 {
		fmt.Fprintf(&b, "%d more notices left out.\n", left)
	}
	return b.String()
}

// noticeText is one notice in a line: what, why, the consequence, what to do,
// how long. A notice carries its texts several times (by audience and
// length): the fullest one is taken, so its parts belong together.
func noticeText(s ojpSituation, lang string, zone *time.Location, rides window) string {
	var best []string
	for _, n := range s.Texts {
		parts := joinable(n.Summary.in(lang), n.Reason.in(lang), n.Description.in(lang), n.Consequence.in(lang),
			n.Recommendation.in(lang), n.Duration.in(lang))
		if len(parts) > len(best) {
			best = parts
		}
	}
	if len(best) == 0 {
		best = joinable(s.Summary.in(lang), s.Description.in(lang))
	}
	if len(best) == 0 {
		return ""
	}
	return strings.Join(append(best, validity(s.Validity, zone, rides)...), " | ")
}

// validity says when a notice applies: the period the rides fall in, else the
// next one, else the last. Its start is told only where it is still to come
// as the rides begin.
func validity(periods []ojpPeriod, zone *time.Location, rides window) []string {
	if len(periods) == 0 {
		return nil
	}
	periods = slices.Clone(periods)
	slices.SortStableFunc(periods, func(a, b ojpPeriod) int { return a.Start.Compare(b.Start) })
	// In order of start, the first not over yet is the current or the next.
	p := periods[len(periods)-1]
	if i := slices.IndexFunc(periods, func(p ojpPeriod) bool { return p.End == nil || !p.End.Before(rides.from) }); i >= 0 {
		p = periods[i]
	}
	const layout = "Mon 2 Jan 2006 15:04"
	var out string
	if p.Start.After(rides.from) {
		out = " from " + p.Start.In(zone).Format(layout)
	}
	if p.End != nil {
		out += " until " + p.End.In(zone).Format(layout)
	}
	if out == "" {
		return nil
	}
	return []string{"valid" + out}
}

// joinable is the parts that say something, each on one line and once.
func joinable(parts ...string) []string {
	var out []string
	for _, p := range parts {
		if p = clean(p); p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
