package weather

import (
	"strings"
	"testing"
	"time"
)

func dayOf(date string, high float64, rain float64, chance int, sunH, wind, gusts float64, dir int) Day {
	return Day{Date: date, High: high, Low: high - 8, Code: 3, PrecipitationSum: &rain, PrecipitationProbability: &chance,
		SunshineHours: &sunH, WindSpeedMax: &wind, WindGustsMax: &gusts, WindDirection: &dir}
}

func TestWeekRanksTheDays(t *testing.T) {
	f := Forecast{Daily: []Day{
		dayOf("2026-11-08", 14, 0, 0, 5, 10, 20, 250),    // yesterday: left out
		dayOf("2026-11-09", 14, 6, 90, 0, 10, 20, 250),   // wet
		dayOf("2026-11-10", 15, 0.2, 10, 6, 18, 38, 270), // dry, windy for a ride
		dayOf("2026-11-11", 13, 0, 5, 7, 8, 18, 90),      // dry, calm, sunny: best
		dayOf("2026-11-12", 16, 1.2, 50, 3, 10, 20, 200), // showers
		dayOf("2026-11-13", 17, 0, 0, 2, 45, 60, 300),    // dry but stormy
	}}
	week := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31, Activity: Ride})
	if len(week) != 5 || week[0].Date != "2026-11-09" {
		t.Fatalf("week = %+v", week)
	}
	by := map[string]DayOutlook{}
	for _, d := range week {
		by[d.Date] = d
	}
	for date, want := range map[string]struct {
		rain, wind string
		rank       int
	}{
		"2026-11-09": {"wet", "", 4},
		"2026-11-10": {"dry", WindWindy, 2},
		"2026-11-11": {"dry", "", 1},
		"2026-11-12": {"showers", "", 3},
		// Dry, but strong gusts sink it below the rain.
		"2026-11-13": {"dry", WindStrong, 5},
	} {
		d := by[date]
		if d.Rain != want.rain || d.Wind != want.wind || d.Rank != want.rank {
			t.Errorf("%s = %+v, want %+v", date, d, want)
		}
	}
	if d := by["2026-11-11"]; d.Sunrise == "" || d.Sunset == "" || d.WindFrom != "E" {
		t.Fatalf("best day = %+v", d)
	}
	// A runner shrugs off the ride's windy day.
	run := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31, Activity: Run})
	for _, d := range run {
		if d.Date == "2026-11-10" && d.Wind != "" {
			t.Fatalf("run's windy day = %+v", d)
		}
	}
}

// A day whose high is below the cold limit sinks below every warm one, rain
// or not; a sunny one (sun 3/4 of daylight) only 3 °C lower. Strong wind
// stays worse. Every day reads it off its high, a planned one too: its
// window's stricter feels-like would sink it below a later day as warm.
func TestWeekColdDays(t *testing.T) {
	f := Forecast{Daily: []Day{
		dayOf("2026-11-09", 12, 0, 0, 0, 5, 10, 90),   // planned, its window cold: warm by the high
		dayOf("2026-11-10", 11, 6, 90, 0, 5, 10, 90),  // wet but warm
		dayOf("2026-11-11", 8, 0, 0, 2, 5, 10, 90),    // dry, cold
		dayOf("2026-11-12", 8, 0, 0, 8, 5, 10, 90),    // dry, 8 h of ~9.5: sunny, warm enough
		dayOf("2026-11-13", 14, 0, 0, 2, 45, 60, 300), // warm but stormy
		dayOf("2026-11-14", 6, 0, 0, 8.5, 5, 10, 90),  // sunny but too cold even so
	}}
	planned := []Outlook{{Date: "2026-11-09", Windows: []Window{{From: "10:00", To: "12:00", Dry: true, Cold: true}}}}
	week := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31,
		Activity: Ride, Minutes: 120, Planned: planned})
	want := map[string]struct {
		cold bool
		rank int
	}{
		"2026-11-12": {false, 1},
		"2026-11-09": {false, 2},
		"2026-11-10": {false, 3},
		// The cold ones among themselves: the warmer first, sun or not.
		"2026-11-11": {true, 4},
		"2026-11-14": {true, 5},
		"2026-11-13": {false, 6},
	}
	for _, d := range week {
		if w := want[d.Date]; d.Cold != w.cold || d.Rank != w.rank {
			t.Errorf("%s = cold %v rank %d, want %+v", d.Date, d.Cold, d.Rank, w)
		}
	}
	// A runner's limit is 5: the same 8 °C day is warm.
	run := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31, Activity: Run})
	for _, d := range run {
		if d.Date == "2026-11-11" && d.Cold {
			t.Fatalf("run's 8 °C day = %+v", d)
		}
	}
}

// After dark today has no time left: it ranks last, whatever its weather.
func TestWeekTodayOver(t *testing.T) {
	f := Forecast{Daily: []Day{
		dayOf("2026-11-09", 12, 0, 0, 8, 5, 10, 90),
		dayOf("2026-11-10", 8, 1.2, 50, 2, 10, 20, 90),
	}}
	week := Week(WeekInput{Forecast: f, Now: at(0, 20, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31,
		Activity: Ride, Minutes: 120})
	if week[0].None != NoneOver || week[0].Rank != 2 || week[1].Rank != 1 || week[1].None != "" {
		t.Fatalf("week = %+v", week)
	}
	morning := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31,
		Activity: Ride, Minutes: 120})
	if morning[0].None != "" || morning[0].Rank != 1 {
		t.Fatalf("week in the morning = %+v", morning)
	}
}

// A planned day takes its time left and wind from its windows: gusts at
// 03:00 do not sink a calm day, and a day planned over is over.
func TestWeekTakesThePlannedDays(t *testing.T) {
	f := Forecast{Daily: []Day{
		dayOf("2026-11-09", 12, 0, 0, 8, 10, 60, 90), // the daily max: a night gust
		dayOf("2026-11-10", 8, 0, 0, 2, 10, 20, 90),
	}}
	planned := []Outlook{
		{Date: "2026-11-09", Windows: []Window{{From: "10:00", To: "12:00", Dry: true}}},
		{Date: "2026-11-10", None: NoneOver},
	}
	week := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31,
		Activity: Ride, Minutes: 120, Planned: planned})
	if week[0].Wind != "" || week[0].None != "" || week[0].Rank != 1 || week[1].None != NoneOver || week[1].Rank != 2 {
		t.Fatalf("week = %+v", week)
	}
}

// Good is a day's own verdict, not its place in the ranking: a dry, grey 8 °C
// day is good for a run however many sunnier ones rank before it.
func TestWeekGoodDays(t *testing.T) {
	f := Forecast{Daily: []Day{
		dayOf("2026-12-23", 9, 0, 0, 2, 5, 10, 90),    // planned: no time left
		dayOf("2026-12-24", 8, 0, 0, 0, 5, 10, 90),    // dry, no sun
		dayOf("2026-12-25", 8, 1.2, 50, 0, 5, 10, 90), // showers
		dayOf("2026-12-26", 8, 6, 90, 0, 5, 10, 90),   // wet
		dayOf("2026-12-27", 3, 0, 0, 0, 5, 10, 90),    // cold
		dayOf("2026-12-28", 8, 0, 0, 2, 45, 60, 90),   // stormy
		dayOf("2026-12-29", 8, 0, 0, 7.3, 25, 30, 90), // sunny, windy for a run
	}}
	in := WeekInput{Forecast: f, Now: time.Date(2026, 12, 23, 9, 0, 0, 0, zurich), Loc: zurich, Latitude: 47.05,
		Longitude: 8.31, Activity: Run, Minutes: 60, Planned: []Outlook{{Date: "2026-12-23", None: NoneOver}}}
	want := []struct {
		weekday string
		good    bool
	}{{"Wednesday", false}, {"Thursday", true}, {"Friday", false}, {"Saturday", false}, {"Sunday", false},
		{"Monday", false}, {"Tuesday", true}}
	week := Week(in)
	if len(week) != len(want) {
		t.Fatalf("week = %+v", week)
	}
	for i, d := range week {
		if d.Weekday != want[i].weekday || d.Good != want[i].good {
			t.Errorf("%s = %s good %v, want %+v", d.Date, d.Weekday, d.Good, want[i])
		}
	}
	// A ride's cold limit is 10: the same grey 8 °C day is not good.
	in.Activity = Ride
	if d := Week(in)[1]; d.Good || !d.Cold {
		t.Fatalf("ride at 8 °C = %+v", d)
	}
}

// A planned day is judged by its windows: rain at 03:00 does not speak against
// a dry afternoon, and a day whose best window is wet or too cold is not good.
func TestWeekGoodPlannedDays(t *testing.T) {
	dry, nightRain := dayOf("2026-11-09", 6, 0, 0, 2, 5, 10, 90), dayOf("2026-11-09", 6, 4, 90, 2, 5, 10, 90)
	for name, tc := range map[string]struct {
		day     Day
		window  Window
		against string
	}{
		"night rain":  {nightRain, Window{Dry: true}, ""},
		"wet windows": {dry, Window{}, AgainstRain},
		"feels cold":  {dry, Window{Dry: true, Cold: true}, AgainstCold},
		"strong wind": {dry, Window{Dry: true, Wind: WindStrong}, AgainstWind},
	} {
		d := Week(WeekInput{Forecast: Forecast{Daily: []Day{tc.day}}, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05,
			Longitude: 8.31, Activity: Run, Minutes: 60, Planned: []Outlook{{Date: "2026-11-09", Windows: []Window{tc.window}}}})[0]
		if got := strings.Join(d.Against, ","); got != tc.against || d.Good != (tc.against == "") {
			t.Errorf("%s = %+v, want against %q", name, d, tc.against)
		}
	}
}

// A sunnier day whose window feels too cold ranks behind a good grey one:
// rank 1 is what the chart marks and the answer calls the best.
func TestWeekRanksGoodDaysFirst(t *testing.T) {
	week := Week(WeekInput{Forecast: Forecast{Daily: []Day{
		dayOf("2026-11-09", 6, 0, 0, 5, 5, 10, 90), dayOf("2026-11-10", 6, 0, 0, 0, 5, 10, 90),
	}}, Now: at(0, 9, 0), Loc: zurich, Latitude: 47.05, Longitude: 8.31, Activity: Run, Minutes: 60,
		Planned: []Outlook{{Date: "2026-11-09", Windows: []Window{{Dry: true, Cold: true}}}}})
	if week[0].Good || week[0].Cold || week[0].Rank != 2 || !week[1].Good || week[1].Rank != 1 {
		t.Fatalf("week = %+v", week)
	}
}

// Little rain does not make a thunderstorm's day dry; heat is named and the
// day stays good.
func TestWeekStormAndHeat(t *testing.T) {
	storm, hot := dayOf("2026-07-14", 22, 0.4, 35, 5, 5, 10, 90), dayOf("2026-07-15", 34, 0, 0, 12, 5, 10, 90)
	storm.Code = 95
	week := Week(WeekInput{Forecast: Forecast{Daily: []Day{storm, hot}}, Now: time.Date(2026, 7, 13, 9, 0, 0, 0, zurich),
		Loc: zurich, Latitude: 47.05, Longitude: 8.31, Activity: Run, Minutes: 60})
	if week[0].Good || week[0].Rain != RainShowers || week[0].Hot || !week[1].Good || !week[1].Hot {
		t.Fatalf("week = %+v", week)
	}
}

// Santiago's clocks go forward at midnight: that Sunday has no 00:00.
func TestWeekWeekdayWithoutMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	week := Week(WeekInput{Forecast: Forecast{Daily: []Day{dayOf("2026-09-06", 15, 0, 0, 5, 5, 10, 90)}},
		Now: time.Date(2026, 9, 5, 9, 0, 0, 0, loc), Loc: loc, Latitude: -33.45, Longitude: -70.67, Activity: Run, Minutes: 60})
	if week[0].Weekday != "Sunday" {
		t.Fatalf("weekday = %s", week[0].Weekday)
	}
}

// Missing values stay unknown and never fail: the code stands in for the
// rain.
func TestWeekWithoutValues(t *testing.T) {
	f := Forecast{Daily: []Day{{Date: "2026-11-09", High: 9, Low: 2, Code: 61}}}
	week := Week(WeekInput{Forecast: f, Now: at(0, 9, 0), Loc: zurich, Activity: Run})
	if len(week) != 1 || week[0].Rain != "wet" || week[0].Rank != 1 {
		t.Fatalf("week = %+v", week)
	}
	if got := Week(WeekInput{Now: time.Now(), Loc: zurich}); len(got) != 0 {
		t.Fatalf("no days = %+v", got)
	}
}
