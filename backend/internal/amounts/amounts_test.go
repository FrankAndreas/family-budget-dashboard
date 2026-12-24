package amounts

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"
)

func TestAsPython(t *testing.T) {
	var table struct {
		Signed []struct {
			Amount, Signed float64
			Type           string
			Refund         bool
		}
		Refunds []struct {
			Amount float64
			Type   string
			Refund bool
		}
		Costs []struct{ Amount, Cost float64 }
		Times []struct{ In, UTC string }
	}
	raw, err := os.ReadFile("testdata/amounts.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	same := func(a, b float64) bool { return math.Float64bits(a) == math.Float64bits(b) }
	for _, c := range table.Signed {
		if got := SignedAmount(c.Amount, c.Type, c.Refund); !same(got, c.Signed) {
			t.Errorf("SignedAmount(%v, %s, %v) = %v, want %v", c.Amount, c.Type, c.Refund, got, c.Signed)
		}
	}
	for _, c := range table.Refunds {
		if got := IsRefund(c.Amount, c.Type); got != c.Refund {
			t.Errorf("IsRefund(%v, %q) = %v", c.Amount, c.Type, got)
		}
	}
	for _, c := range table.Costs {
		if got := Cost(c.Amount); !same(got, c.Cost) {
			t.Errorf("Cost(%v) = %v, want %v", c.Amount, got, c.Cost)
		}
	}
	for _, c := range table.Times {
		in, err := time.Parse(time.RFC3339Nano, c.In)
		if err != nil {
			t.Fatal(err)
		}
		got := ToNaiveUTC(in)
		if got.Location() != time.UTC || got.Format("2006-01-02 15:04:05.000000") != c.UTC {
			t.Errorf("ToNaiveUTC(%s) = %v, want %s", c.In, got, c.UTC)
		}
	}
	// Python holds microseconds: what Go reads beyond them is cut, so a time compares as it is stored
	if got := ToNaiveUTC(time.Date(2026, 1, 1, 0, 0, 0, 1999, time.UTC)); got.Nanosecond() != 1000 {
		t.Errorf("nanoseconds: %d", got.Nanosecond())
	}
}
