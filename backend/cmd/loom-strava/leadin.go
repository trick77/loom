package main

import (
	"fmt"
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
func writeLeadIn(b *strings.Builder, c *comparison, d detailedActivity, lc loadCtx, u units, sources []mcpserver.Source) []mcpserver.Source {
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
	}
	// A truncated window would make a habit of its last days.
	if !c.listPartial {
		b.WriteString(restText(c.all))
	}
	return sources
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
