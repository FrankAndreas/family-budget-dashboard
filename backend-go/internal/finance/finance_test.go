package finance

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

func on(year, month, day int) stored.Date {
	return stored.Date{Time: time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)}
}

func TestMonthlyEquivalent(t *testing.T) {
	for _, c := range []struct {
		amount    float64
		frequency string
		want      float64
	}{{1200, "YEARLY", 100}, {100, "YEARLY", 8.33}, {55.5, "MONTHLY", 55.5}} {
		if got := MonthlyEquivalent(c.amount, c.frequency); got != c.want {
			t.Errorf("MonthlyEquivalent(%v, %s) = %v, want %v", c.amount, c.frequency, got, c.want)
		}
	}
}

func TestNextDueThisMonthLaterAndNextYear(t *testing.T) {
	today := on(2026, 10, 14)
	for _, c := range []struct {
		month       int
		today, want stored.Date
	}{
		{10, today, on(2026, 10, 1)},
		{12, today, on(2026, 12, 1)},
		{1, today, on(2027, 1, 1)},
		{1, on(2026, 12, 31), on(2027, 1, 1)},
	} {
		if got := NextDue(c.month, c.today); got != c.want {
			t.Errorf("NextDue(%d, %v) = %v, want %v", c.month, c.today, got, c.want)
		}
	}
}

func TestDueSoonIsWithinTwoMonths(t *testing.T) {
	today := on(2026, 11, 20)
	if !IsDueSoon(on(2026, 11, 1), today) || !IsDueSoon(on(2027, 1, 1), today) || IsDueSoon(on(2027, 2, 1), today) {
		t.Error("due soon is this month or the next two")
	}
}

func equalAmounts(a, b Amounts) bool {
	return slices.EqualFunc(a, b, func(x, y Amount) bool {
		return x.UserID == y.UserID && math.Float64bits(x.Amount) == math.Float64bits(y.Amount)
	})
}

func TestSplitAmountRoundsAndCoversTotal(t *testing.T) {
	got := SplitAmount(100, Shares{{"a", 70}, {"b", 30}})
	if want := (Amounts{{"a", 70}, {"b", 30}}); !equalAmounts(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	got = SplitAmount(10, Shares{{"a", 33}, {"b", 33}, {"c", 34}})
	if want := (Amounts{{"a", 3.3}, {"b", 3.3}, {"c", 3.4}}); !equalAmounts(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestBalancesTwoParents(t *testing.T) {
	// Mum paid 100 at 50/50, Dad paid 40 at 70/30 (Mum 70)
	expenses := []Expense{
		{"mum", 100, Shares{{"mum", 50}, {"dad", 50}}},
		{"dad", 40, Shares{{"mum", 70}, {"dad", 30}}},
	}
	if got, want := Balances(expenses, nil), (Amounts{{"mum", 22}, {"dad", -22}}); !equalAmounts(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	// Dad settles 22
	got := Balances(expenses, []Settlement{{"dad", "mum", 22}})
	if want := (Amounts{{"mum", 0}, {"dad", 0}}); !equalAmounts(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestBalancesMissingParentCountsAsZero(t *testing.T) {
	// A third parent added after the split was made isn't in its shares
	got := Balances([]Expense{{"mum", 90, Shares{{"mum", 50}, {"dad", 50}}}}, nil)
	if want := (Amounts{{"mum", 45}, {"dad", -45}}); !equalAmounts(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestAssetStats(t *testing.T) {
	stats := AssetStats(2400, on(2022, 10, 14), 8, 300, on(2026, 10, 14), nil)
	if stats.AgeYears != 4.0 || stats.ReplacementDue != on(2030, 10, 14) || stats.IsDue ||
		stats.MonthlySetAside != 25.0 || stats.TotalCost != 2700 || stats.CostPerYear != 675.0 {
		t.Errorf("%+v", stats)
	}
}

func TestAssetStatsNewAndLeapDay(t *testing.T) {
	stats := AssetStats(1000, on(2024, 2, 29), 1, 0, on(2024, 6, 1), nil)
	// Less than a year old: cost per year is the total so far
	if stats.ReplacementDue != on(2025, 2, 28) || stats.CostPerYear != 1000 {
		t.Errorf("%+v", stats)
	}
	if !AssetStats(1000, on(2020, 1, 1), 3, 0, on(2026, 1, 1), nil).IsDue {
		t.Error("due after its lifespan")
	}
}

func TestAssetBoughtInTheFutureIsPlanned(t *testing.T) {
	stats := AssetStats(1200, on(2027, 3, 3), 4, 0, on(2026, 10, 16), nil)
	if stats.AgeYears != 0 || !stats.Planned || stats.IsDue || stats.ReplacementDue != on(2031, 3, 3) ||
		stats.MonthlySetAside != 25.0 {
		t.Errorf("%+v", stats)
	}
	bought := AssetStats(1200, on(2026, 10, 16), 4, 0, on(2026, 10, 16), nil)
	if bought.Planned || bought.AgeYears != 0 {
		t.Errorf("%+v", bought)
	}
}

// The stored split percentages are a JSON object whose order counts, as a Python dict's does.
func TestSharesKeepTheirOrderAsStored(t *testing.T) {
	for _, text := range []string{`{"b": 30, "a": 70}`, `{}`, `null`} {
		var column stored.JSON[Shares]
		if err := column.Scan(text); err != nil {
			t.Fatal(err)
		}
		value, err := column.Value()
		if err != nil || value != text {
			t.Errorf("%s stored again as %v (%v)", text, value, err)
		}
	}
	var shares Shares
	// As json.loads reads a key that comes twice: the last value, at the first one's place
	if err := json.Unmarshal([]byte(`{"a": 1, "b": 2, "a": 3.0}`), &shares); err != nil || !slices.Equal(shares, Shares{{"a", 3}, {"b", 2}}) {
		t.Errorf("%v %v", shares, err)
	}
	for _, bad := range []string{`[]`, `{"a": 1.5}`, `{"a": "1"}`, `{"a": null}`} {
		if err := json.Unmarshal([]byte(bad), &shares); err == nil {
			t.Errorf("%s was read", bad)
		}
	}
	raw, err := json.Marshal(Amounts{{"z", 3.5}, {"a", -0.25}})
	if err != nil || string(raw) != `{"z":3.5,"a":-0.25}` {
		t.Errorf("%s %v", raw, err)
	}
	if got := (Amounts{{"z", 3.5}}); got.Of("z") != 3.5 || got.Of("nobody") != 0 {
		t.Error("Of")
	}
}
