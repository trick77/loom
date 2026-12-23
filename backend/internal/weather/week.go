package weather

import (
	"math"
	"slices"
	"time"

	"github.com/trick77/loom/internal/sun"
)

// Rain levels of a day.
const (
	RainDry     = "dry"
	RainShowers = "showers"
	RainWet     = "wet"
)

// A day is dry under dryMM and dryChance, wet from wetDayMM, or from
// likelyChance with likelyMM; showers between. The sums take in the night:
// a day's numbers are rough next to its hours.
const (
	dryMM        = 0.5
	dryChance    = 40
	wetDayMM     = 3
	likelyChance = 70
	likelyMM     = 1
	stormCode    = 95
)

// WeekInput is the week ahead at a place: the forecast's days from today.
type WeekInput struct {
	Forecast            Forecast
	Now                 time.Time
	Loc                 *time.Location
	Latitude, Longitude float64
	Activity            Activity
	Minutes             int
	// Planned are the days already planned hour by hour (today, tomorrow):
	// their time left, rain and wind come from those windows, so the week and
	// the day never disagree.
	Planned []Outlook
}

// DayOutlook is a day of the week ahead read off its daily forecast. Wind
// and gusts are the day's strongest, night included.
type DayOutlook struct {
	Date string `json:"date"`
	// Weekday is given because a model working it out from the date gets it
	// wrong.
	Weekday    string   `json:"weekday"`
	Sunrise    string   `json:"sunrise,omitempty"`
	Sunset     string   `json:"sunset,omitempty"`
	Polar      string   `json:"polar,omitempty"`
	High       float64  `json:"high"`
	Low        float64  `json:"low"`
	Code       int      `json:"code"`
	RainMM     *float64 `json:"rainMM,omitempty"`
	RainChance *int     `json:"rainChance,omitempty"`
	SunHours   *float64 `json:"sunHours,omitempty"`
	WindMax    *float64 `json:"windMax,omitempty"`
	GustsMax   *float64 `json:"gustsMax,omitempty"`
	WindFrom   string   `json:"windFrom,omitempty"`
	// Rain is RainDry, RainShowers or RainWet; Wind the level for the
	// activity.
	Rain string `json:"rain"`
	Wind string `json:"wind,omitempty"`
	// Cold: the high is below the activity's cold limit (days carry no
	// feels-like; the sunny limit with sun sunnyShare of daylight). Lenient
	// next to a window's: a week day may pass that the day's windows fail.
	Cold bool `json:"cold,omitempty"`
	// None is why the day has no time to go out (NoneDark, NoneShort,
	// NoneOver: today's daylight left is too short); such a day ranks last.
	None string `json:"none,omitempty"`
	// Hot: the high is past the activity's comfort band. A word of warning,
	// it never makes a day less good: early or late may still be fine.
	Hot bool `json:"hot,omitempty"`
	// Good: worth going out whatever the other days are like. The sun has no
	// say: it only ranks. Against is why a day is not good (Against*).
	Good    bool     `json:"good"`
	Against []string `json:"against,omitempty"`
	// Rank is 1 for the best day to go out: a good one, then one with time
	// for it, then no strong wind, then warm enough, then drier, then calmer, then
	// sunnier, then milder, then sooner. 0: left out.
	Rank int `json:"rank,omitempty"`
}

// What speaks against a day.
const (
	AgainstTime = "time"
	AgainstRain = "rain"
	AgainstCold = "cold"
	AgainstWind = "wind"
)

// Week is the days from today on, each with its rank.
func Week(in WeekInput) []DayOutlook {
	loc := in.Loc
	if loc == nil {
		loc = time.UTC
	}
	now := in.Now.In(loc)
	today := now.Format(time.DateOnly)
	c := in.Activity.comfort()
	dur := time.Duration(max(in.Minutes, 1)) * time.Minute
	planned := map[string]Outlook{}
	for _, p := range in.Planned {
		planned[p.Date] = p
	}
	out := []DayOutlook{}
	for _, d := range in.Forecast.Daily {
		if d.Date < today {
			continue
		}
		date, err := time.ParseInLocation(time.DateOnly, d.Date, loc)
		if err != nil {
			continue
		}
		// Midnight does not exist where the clocks go forward at it (Chile):
		// it reads as the day before.
		noon := date.Add(12 * time.Hour)
		o := DayOutlook{Date: d.Date, Weekday: noon.Weekday().String(), High: d.High, Low: d.Low, Code: d.Code,
			RainMM: d.PrecipitationSum, RainChance: d.PrecipitationProbability, Hot: d.High > c.high,
			SunHours: d.SunshineHours, WindMax: d.WindSpeedMax,
			GustsMax: d.WindGustsMax, Rain: rainLevel(d), Wind: c.limits.Level(d.WindSpeedMax, d.WindGustsMax)}
		if d.WindDirection != nil {
			o.WindFrom = compass(*d.WindDirection)
		}
		s := sun.On(noon, in.Latitude, in.Longitude, loc)
		o.Polar = string(s.Polar)
		daylight := 24.0
		switch s.Polar {
		case sun.PolarNight:
			o.None = NoneDark
		case sun.NotPolar:
			daylight = s.Set.Sub(s.Rise).Hours()
			o.Sunrise, o.Sunset = s.Rise.In(loc).Format("15:04"), s.Set.In(loc).Format("15:04")
			if s.Set.Sub(s.Rise) < dur {
				o.None = NoneShort
			} else if d.Date == today && now.After(s.Set.Add(-dur)) {
				o.None = NoneOver
			}
		}
		// The cold reads every day off its high, planned or not: a window's
		// coldest feels-like is stricter than a high, and today and tomorrow
		// judged so would sink below a later day as warm.
		o.Cold = c.limits.TooCold(d.High, value(d.SunshineHours) >= sunnyShare*daylight)
		cold := o.Cold
		if p, ok := planned[d.Date]; ok {
			// The day's hours know better than its totals: the rain and the
			// wind in daylight, not at 03:00, and the time left on the step
			// grid. The cold too, for the verdict only (the rank: above).
			o.None, o.Wind = p.None, ""
			if len(p.Windows) > 0 {
				w := p.Windows[0]
				o.Wind, cold = w.Wind, w.Cold
				if w.Dry {
					o.Rain = RainDry
				} else if o.Rain == RainDry {
					o.Rain = RainShowers
				}
			} else if o.None == "" {
				o.None = NoneOver
			}
		}
		for _, a := range []struct {
			why string
			is  bool
		}{
			{AgainstTime, o.None != ""},
			{AgainstRain, o.Rain != RainDry},
			{AgainstCold, cold},
			{AgainstWind, o.Wind == WindStrong},
		} {
			if a.is {
				o.Against = append(o.Against, a.why)
			}
		}
		o.Good = len(o.Against) == 0
		out = append(out, o)
	}
	order := slices.Clone(out)
	slices.SortStableFunc(order, func(a, b DayOutlook) int {
		// Rank 1 is a good day whenever there is one: the chart marks it, the
		// answer calls it the best.
		if n := sinks(!a.Good, !b.Good); n != 0 {
			return n
		}
		if n := sinks(a.None != "", b.None != ""); n != 0 {
			return n
		}
		// Strong wind sinks a day below every other, then cold, as they
		// do a window.
		if n := sinks(a.Wind == WindStrong, b.Wind == WindStrong); n != 0 {
			return n
		}
		if n := sinks(a.Cold, b.Cold); n != 0 {
			return n
		}
		// Among cold days the warmest leads, as among cold windows.
		if a.Cold {
			if ha, hb := math.Round(a.High), math.Round(b.High); ha != hb {
				return cmp(hb, ha)
			}
		}
		if ra, rb := rainRank(a.Rain), rainRank(b.Rain); ra != rb {
			return ra - rb
		}
		if wa, wb := windRank(a.Wind), windRank(b.Wind); wa != wb {
			return wa - wb
		}
		if sa, sb := math.Round(value(a.SunHours)), math.Round(value(b.SunHours)); sa != sb {
			return cmp(sb, sa)
		}
		if pa, pb := c.dayPain(a.High), c.dayPain(b.High); pa != pb {
			return cmp(pa, pb)
		}
		return 0
	})
	rank := map[string]int{}
	for i, d := range order {
		rank[d.Date] = i + 1
	}
	for i := range out {
		out[i].Rank = rank[out[i].Date]
	}
	return out
}

// rainLevel reads a day's rain; without numbers its code stands in. A day
// with a thunderstorm is never dry, however little falls.
func rainLevel(d Day) string {
	sum, chance := 0.0, 0
	switch {
	case d.Code >= 61:
		sum, chance = wetDayMM, 80
	case d.Code >= wetCode:
		sum, chance = likelyMM, 80
	}
	if d.PrecipitationSum != nil {
		sum = *d.PrecipitationSum
	}
	if d.PrecipitationProbability != nil {
		chance = *d.PrecipitationProbability
	}
	switch {
	case sum >= wetDayMM || chance >= likelyChance && sum >= likelyMM:
		return RainWet
	case sum < dryMM && chance < dryChance && d.Code < stormCode:
		return RainDry
	}
	return RainShowers
}

func rainRank(level string) int {
	return slices.Index([]string{RainDry, RainShowers, RainWet}, level)
}

func windRank(level string) int {
	return slices.Index([]string{"", WindWindy, WindStrong}, level)
}

// dayPain is how far a day's high is from the activity's band. The band is
// feels-like and days carry no feels-like: the high stands in, the last
// tie-break after rain, wind and sun.
func (c comfort) dayPain(high float64) float64 {
	return math.Round(max(0, c.low-high) + max(0, high-c.high))
}

func value(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}
