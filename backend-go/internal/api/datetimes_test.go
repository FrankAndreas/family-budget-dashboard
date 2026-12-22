package api

// A booking's date as pydantic takes it (testdata, scripts/python-values.py).

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
)

func TestDatesAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/datetimes.json")
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		Cases []struct {
			In     string
			Stored *string
		}
	}
	if err := json.Unmarshal(raw, &values); err != nil || len(values.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range values.Cases {
		got := "refused"
		if parsed, err := parseDateTime(c.In); err == nil {
			if utc := amounts.ToNaiveUTC(parsed); utc.Year() >= 1 && utc.Year() <= 9999 {
				got = utc.Format("2006-01-02 15:04:05.000000")
			}
		}
		want := "refused"
		if c.Stored != nil {
			want = *c.Stored
		}
		if got != want {
			t.Errorf("%q: %s, want %s", c.In, got, want)
		}
	}
}

// The date of the payments query, as pydantic takes a date.
func TestQueryDays(t *testing.T) {
	for in, want := range map[string]bool{
		"2025-08-03": true, "2025-08-03T00:00": true, "2025-08-03T00:00:00.000000": true,
		"2025-08-03T00:00:00,0Z": true, "2025-08-03 00:00:00+02:00": true, "2025-08-03T00:00:00.0000001": true,
		"2025-08-03_00:00": true, "2025-08-03T00:00:00.000001": false, "2025-08-03T00:00:01": false, "2025-08-03Z": false,
		"": false,
	} {
		day, err := queryDay(in)
		if (err == nil) != want || want && day.Format("2006-01-02") != "2025-08-03" {
			t.Errorf("%q: %v %v", in, day, err)
		}
	}
}
