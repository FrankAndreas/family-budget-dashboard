package swisstime

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

func instant(t *testing.T, text string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSwissDays(t *testing.T) {
	for utc, want := range map[string]string{
		// Winter time: an hour ahead of UTC
		"2026-10-31T22:30:00Z": "2026-10-31",
		"2026-10-31T23:30:00Z": "2026-11-01",
		// The clocks go forward on 29 March: the day starts at 23:00 UTC and ends at 22:00
		"2026-03-28T22:59:59Z": "2026-03-28",
		"2026-03-28T23:00:00Z": "2026-03-29",
		"2026-03-29T21:59:59Z": "2026-03-29",
		"2026-03-29T22:00:00Z": "2026-03-30",
		// and back on 25 October
		"2026-10-24T21:59:59Z": "2026-10-24",
		"2026-10-24T22:00:00Z": "2026-10-25",
		"2026-10-25T22:59:59Z": "2026-10-25",
		"2026-10-25T23:00:00Z": "2026-10-26",
	} {
		if got := Day(instant(t, utc)).Format("2006-01-02"); got != want {
			t.Errorf("Day(%s) = %s, want %s", utc, got, want)
		}
		if got := Today(instant(t, utc)); got != Day(instant(t, utc)) {
			t.Errorf("Today(%s) = %v", utc, got)
		}
	}
}

func TestDaysAsPython(t *testing.T) {
	var table struct {
		Days, Starts []struct{ UTC, Day string }
		Months       []struct {
			Day, Start string
			Back       int
		}
	}
	raw, err := os.ReadFile("testdata/days.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	date := func(text string) time.Time { return instant(t, text+"T00:00:00Z") }
	for _, c := range table.Days {
		if got := Day(instant(t, c.UTC)); got.Time != date(c.Day) {
			t.Errorf("Day(%s) = %v, want %s", c.UTC, got, c.Day)
		}
	}
	for _, c := range table.Starts {
		d := Day(instant(t, c.Day+"T12:00:00Z"))
		if got := Start(d); got != instant(t, c.UTC) {
			t.Errorf("Start(%s) = %v, want %s", c.Day, got, c.UTC)
		}
	}
	for _, c := range table.Months {
		d := Day(instant(t, c.Day+"T12:00:00Z"))
		if got := MonthStart(d, c.Back); got.Time != date(c.Start) {
			t.Errorf("MonthStart(%s, %d) = %v, want %s", c.Day, c.Back, got, c.Start)
		}
	}
}
