package main

import "time"

// nextHour is the top of the hour after now: the hours change with model
// runs, some of which run hourly, and loom reads "now" from the hourly values
// itself, so one fetch per place and hour shows everything there is.
func nextHour(now time.Time) time.Time {
	return now.Truncate(time.Hour).Add(time.Hour)
}

// nextThreeHours is the next three-hour mark (UTC) after now: the days barely
// move between the runs of the models behind them (every three hours for
// Switzerland's, six for the global one), so an hourly fetch would only spend
// the provider's daily call limit.
func nextThreeHours(now time.Time) time.Time {
	return now.Truncate(3 * time.Hour).Add(3 * time.Hour)
}

// nextSixHours is the next six-hour mark (UTC) after now: the air's models
// run once or twice a day (Europe's) and every twelve hours (the global one).
func nextSixHours(now time.Time) time.Time {
	return now.Truncate(6 * time.Hour).Add(6 * time.Hour)
}

// geocodeTTL keeps a place-name lookup: names and their coordinates do not move.
const geocodeTTL = 7 * 24 * time.Hour

func afterGeocodeTTL(now time.Time) time.Time { return now.Add(geocodeTTL) }
