package main

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/toolkit/mcpserver"
)

const (
	// leadInN: how many activities before the analysed one set its context.
	leadInN = 2
	// leadInDays: past this a session no longer tires the body for the next.
	leadInDays = 7
)

// writeLeadIn writes the last activities of any sport before d, when one of
// them ended within leadInDays: a hard session yesterday explains a slower
// one today, whatever the sport. The window's rest pattern before d says
// whether back to back is the user's habit.
func writeLeadIn(b *strings.Builder, c *comparison, d detailedActivity, whole rideMetrics, lc loadCtx, u units, sources []mcpserver.Source) []mcpserver.Source {
	this := baseEntry{act: d.summaryActivity, sm: storedFrom(whole, d.localStart()), known: true}
	start := d.utcStart()
	end := func(x summaryActivity) time.Time { return x.utcStart().Add(time.Duration(x.ElapsedTime) * time.Second) }
	// By end, not start: rest runs from the end, and a long event started
	// before a short session may end after it.
	prev := slices.Clone(c.all)
	slices.SortStableFunc(prev, func(p, q summaryActivity) int { return end(q).Compare(end(p)) })
	if len(prev) == 0 {
		if !c.listPartial {
			fmt.Fprintf(b, "\nnothing in the window before: rested since %s at least\n", c.from.Format("2006-01-02"))
		}
		return sources
	}
	if rest := start.Sub(end(prev[0])); rest > leadInDays*24*time.Hour {
		fmt.Fprintf(b, "\nnothing in the %d days before: rested (last activity %s before)\n", leadInDays, span(rest))
		return sources
	}
	prev = prev[:min(leadInN, len(prev))]
	fmt.Fprintf(b, "\nbefore this one (the last %d, any sport):\n", len(prev))
	var cols []leadCol
	for _, x := range prev {
		n := slices.IndexFunc(sources, func(s mcpserver.Source) bool { return s.URL == activityURL(x.ID) })
		if n < 0 {
			n = len(sources)
			sources = append(sources, activitySource(x))
		}
		line := fmt.Sprintf("  %s %s · %s · %s", marker(n), day(x.localStart()), x.Name, x.SportType)
		if x.Distance > 0 {
			line += " · " + u.dist(x.Distance)
		}
		line += " · moving " + clock(float64(x.MovingTime))
		sm, ok := lc.stored[strconv.FormatInt(x.ID, 10)]
		if s, ok2 := c.added[strconv.FormatInt(x.ID, 10)]; ok2 {
			sm, ok = s, true
		}
		effort := false
		if v, _ := lc.load(x, sm, ok); finite(v) {
			line += " · TSS " + num(v, 0)
			effort = true
		}
		if x.SufferScore > 0 {
			line += " · relative effort " + num(x.SufferScore, 0)
			effort = true
		}
		if !effort && x.HasHeartrate && x.AverageHeartrate > 0 {
			line += " · avg " + num(x.AverageHeartrate, 0) + " bpm"
		}
		b.WriteString(line + " · ended " + span(start.Sub(end(x))) + " before this start\n")
		// Every recent one, any sport: a swim tires the legs for a run as
		// a run does. An old one weighs little and gets no column.
		if start.Sub(end(x)) <= leadInDays*24*time.Hour {
			mark := marker(n)
			if mark == "-" {
				mark = x.localStart().Format("2006-01-02")
			}
			cols = append(cols, leadCol{e: baseEntry{act: x, sm: sm, known: ok}, mark: mark + " " + x.SportType,
				same: sameFamily(x.SportType, d.SportType, c.mixIndoor)})
		}
	}
	b.WriteString(sideBySide(this, cols, d.SportType, lc, u))
	// A truncated window would make a habit of its last days.
	if !c.listPartial {
		b.WriteString(restText(c.all))
	}
	return sources
}

// leadCol is one column of the side-by-side: a lead-in activity of the last
// 7 days; same: of this one's sport (indoor apart unless mixed).
type leadCol struct {
	e    baseEntry
	mark string
	same bool
}

// sharedKeys are the figures not tied to one sport: another sport's column
// shows only these (a run's pace set against a swim's says nothing). Its
// heart rate shows without a change: a swim's runs lower for the same effort.
var sharedKeys = []string{"moving", "tss", "suffer", "avg_hr"}

// leadRows are the baseline's metric rows plus Strava's relative effort
// after the load: the one effort figure a swim mostly has.
func leadRows(u units, sport string) []metricRow {
	rows := metricRows(u, sport)
	i := slices.IndexFunc(rows, func(r metricRow) bool { return r.key == "tss" }) + 1
	return slices.Insert(rows, i, metricRow{"suffer", "Relative effort", kindVolume, func(v float64) string { return num(v, 0) }})
}

// sideBySide sets this activity against every lead-in one of the last 7
// days, any sport, metric by metric: the lead-in's rows alone carry load and
// rest, no figure to set against this one's. Each cell says how this one
// changed against it, as shown (a pace row in pace, not speed) and, where a
// metric has a better side, whether that is better or worse.
func sideBySide(this baseEntry, cols []leadCol, sport string, lc loadCtx, u units) string {
	if len(cols) == 0 {
		return ""
	}
	var b strings.Builder
	marks := make([]string, len(cols))
	other := false
	for i, c := range cols {
		marks[i] = c.mark
		other = other || !c.same
	}
	note := ""
	if other {
		note = "; another sport: time, load and relative effort, its heart rate without a change"
	}
	fmt.Fprintf(&b, "  this vs the ones above within %d days (each cell: theirs, then this one's change against it%s):\n  metric | this | %s\n",
		leadInDays, note, strings.Join(marks, " | "))
	for _, r := range leadRows(u, sport) {
		v := this.val(r.key, lc)
		if !finite(v) {
			continue
		}
		cells, has := make([]string, 0, len(cols)), false
		for _, c := range cols {
			if !c.same && !slices.Contains(sharedKeys, r.key) {
				cells = append(cells, "other sport")
				continue
			}
			o := c.e.val(r.key, lc)
			if !finite(o) {
				cells = append(cells, "n/a")
				continue
			}
			has = true
			if !c.same && r.key == "avg_hr" {
				cells = append(cells, r.format(o))
				continue
			}
			cells = append(cells, r.format(o)+change(r, v, o, sport))
		}
		if has {
			fmt.Fprintf(&b, "  %s | %s | %s\n", r.label, r.format(v), strings.Join(cells, " | "))
		}
	}
	// Another sport's TSS too comes from the streams' NP where read: its
	// column gets the note when it has power.
	for _, c := range cols {
		if !c.e.known && !c.e.act.Manual && (c.same || c.e.act.DeviceWatts) {
			fmt.Fprintf(&b, "  %s: streams not read yet (rate budget), its stream metrics n/a until a later call\n", c.mark)
		}
	}
	return b.String()
}

// change is this one's value v against o: the shown figure's change, and
// better or worse where the metric has a better side.
func change(r metricRow, v, o float64, sport string) string {
	if o == 0 {
		return ""
	}
	d := (v - o) / o
	if r.key == "speed" && paceSport(sport) {
		d = o/v - 1 // pace is time per distance: slower is more
	}
	pct := math.Round(d * 100)
	if pct == 0 {
		return " (this ±0 %)"
	}
	word := ""
	switch r.kind {
	case kindPerf:
		word = map[bool]string{true: ", better", false: ", worse"}[v > o]
	case kindLower:
		word = map[bool]string{true: ", worse", false: ", better"}[v > o]
	}
	return fmt.Sprintf(" (this %+.0f %%%s)", pct, word)
}

// restText is the habit before the analysed activity: the gaps between the
// window's active local days (two sessions on one day count once, so a
// commute pair or a brick is no back to back), and how many followed the day
// before.
func restText(all []summaryActivity) string {
	var days []time.Time
	for _, x := range all {
		ls := x.localStart()
		days = append(days, time.Date(ls.Year(), ls.Month(), ls.Day(), 0, 0, 0, 0, time.UTC))
	}
	slices.SortFunc(days, time.Time.Compare)
	days = slices.Compact(days)
	if len(days) < 2 {
		return ""
	}
	gaps := make([]float64, 0, len(days)-1)
	b2b := 0
	for i := 1; i < len(days); i++ {
		g := days[i].Sub(days[i-1]).Hours() / 24
		gaps = append(gaps, g)
		if g <= 1 {
			b2b++
		}
	}
	return fmt.Sprintf("  rest in the window before it (any sport): median %s d between active days; %d of %d the day after another\n",
		num(median(gaps), 0), b2b, len(gaps))
}

// span is a rest: hours under two days, else days.
func span(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d d", int(d.Hours()/24))
}
