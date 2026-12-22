// Package swisstime has the Swiss days and months (reports.py): "today" and the month of a booking are Europe/Zurich's,
// and stored times are UTC.
package swisstime

import (
	"time"
	_ "time/tzdata" // the zone, also where the system has none

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

var zurich = func() *time.Location {
	location, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		panic(err)
	}
	return location
}()

func date(year int, month time.Month, day int) stored.Date {
	return stored.Date{Time: time.Date(year, month, day, 0, 0, 0, 0, time.UTC)}
}

// Zone is Europe/Zurich.
func Zone() *time.Location { return zurich }

// Day is the Swiss day of a moment (reports.swiss_day).
func Day(t time.Time) stored.Date { return date(t.In(zurich).Date()) }

// Today is the Swiss day of now (reports.today); the caller has the clock, which tests set.
func Today(now time.Time) stored.Date { return Day(now) }

// Start is midnight of a Swiss day, in UTC as dates are stored (reports.utc_start).
func Start(d stored.Date) time.Time {
	year, month, day := d.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, zurich).UTC()
}

// MonthStart is the first day of the month so many months before d's (reports.month_start); a negative back is after.
func MonthStart(d stored.Date, back int) stored.Date {
	// time.Date carries a month outside the year into the years
	return date(d.Year(), d.Month()-time.Month(back), 1)
}

// Offset is the offset from UTC, in seconds, of a Swiss wall time (given as if it were UTC), as Python's zoneinfo reads
// one with fold=0: of a time that comes twice the first; of one that is skipped the offset before the change.
func Offset(wall time.Time) int {
	offsetAt := func(t time.Time) int {
		_, offset := t.In(zurich).Zone()
		return offset
	}
	before, after := offsetAt(wall.Add(-24*time.Hour)), offsetAt(wall.Add(24*time.Hour))
	if offsetAt(wall.Add(-time.Duration(before)*time.Second)) != before &&
		offsetAt(wall.Add(-time.Duration(after)*time.Second)) == after {
		return after
	}
	return before
}
