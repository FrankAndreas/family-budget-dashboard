package finance

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

func load(t *testing.T, file string, into any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(err)
	}
}

func day(t *testing.T, text string) stored.Date {
	t.Helper()
	parsed, err := time.Parse("2006-01-02", text)
	if err != nil {
		t.Fatal(err)
	}
	return stored.Date{Time: parsed}
}

func same(a, b float64) bool { return math.Float64bits(a) == math.Float64bits(b) }

type pair struct {
	ID     string
	Number float64
}

func (p *pair) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &[]any{&p.ID, &p.Number})
}

func shares(pairs []pair) Shares {
	out := Shares{}
	for _, p := range pairs {
		out = append(out, Share{p.ID, int(p.Number)})
	}
	return out
}

func amounts(pairs []pair) Amounts {
	out := Amounts{}
	for _, p := range pairs {
		out = append(out, Amount{p.ID, p.Number})
	}
	return out
}

type expenseCase struct {
	Payer  string
	Amount float64
	Shares []pair
}

func (e *expenseCase) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &[]any{&e.Payer, &e.Amount, &e.Shares})
}

type settlementCase struct {
	From, To string
	Amount   float64
}

func (s *settlementCase) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &[]any{&s.From, &s.To, &s.Amount})
}

func TestSplitsAsPython(t *testing.T) {
	var table struct {
		Split []struct {
			Amount         float64
			Shares, Result []pair
		}
		Balances []struct {
			Expenses    []expenseCase
			Settlements []settlementCase
			Result      []pair
		}
	}
	load(t, "splits.json", &table)
	for _, c := range table.Split {
		if got := SplitAmount(c.Amount, shares(c.Shares)); !equalAmounts(got, amounts(c.Result)) {
			t.Errorf("SplitAmount(%v, %v) = %v, want %v", c.Amount, c.Shares, got, c.Result)
		}
	}
	for i, c := range table.Balances {
		var expenses []Expense
		for _, e := range c.Expenses {
			expenses = append(expenses, Expense{e.Payer, e.Amount, shares(e.Shares)})
		}
		var settlements []Settlement
		for _, s := range c.Settlements {
			settlements = append(settlements, Settlement{s.From, s.To, s.Amount})
		}
		if got := Balances(expenses, settlements); !equalAmounts(got, amounts(c.Result)) {
			t.Errorf("balances %d: %v, want %v", i, got, c.Result)
		}
	}
}

func TestDatesAsPython(t *testing.T) {
	var table struct {
		Shifts []struct {
			Day, Months, Years string
			N                  int
		}
		Due []struct {
			Today, Next, Other string
			Month              int
			Soon               bool
			OtherSoon          bool `json:"other_soon"`
		}
		Monthly []struct {
			Amount, Result float64
			Frequency      string
		}
	}
	load(t, "dates.json", &table)
	for _, c := range table.Shifts {
		if got := AddMonths(day(t, c.Day), c.N); got != day(t, c.Months) {
			t.Errorf("AddMonths(%s, %d) = %v, want %s", c.Day, c.N, got, c.Months)
		}
		if got := AddYears(day(t, c.Day), c.N); got != day(t, c.Years) {
			t.Errorf("AddYears(%s, %d) = %v, want %s", c.Day, c.N, got, c.Years)
		}
	}
	for _, c := range table.Due {
		today := day(t, c.Today)
		next := NextDue(c.Month, today)
		if next != day(t, c.Next) || IsDueSoon(next, today) != c.Soon || IsDueSoon(day(t, c.Other), today) != c.OtherSoon {
			t.Errorf("due month %d on %s: %v", c.Month, c.Today, next)
		}
	}
	for _, c := range table.Monthly {
		if got := MonthlyEquivalent(c.Amount, c.Frequency); !same(got, c.Result) {
			t.Errorf("MonthlyEquivalent(%v, %s) = %v, want %v", c.Amount, c.Frequency, got, c.Result)
		}
	}
}

func TestAssetPlansAsPython(t *testing.T) {
	var table struct {
		Cases []struct {
			Price    float64
			Bought   string
			Lifespan int
			FollowUp float64 `json:"follow_up"`
			Today    string
			Lease    []float64
			Stats    struct {
				AgeYears        float64 `json:"age_years"`
				Planned         bool    `json:"planned"`
				ReplacementDue  string  `json:"replacement_due"`
				IsDue           bool    `json:"is_due"`
				MonthlySetAside float64 `json:"monthly_set_aside"`
				MonthlyRate     float64 `json:"monthly_rate"`
				MonthlyLoad     float64 `json:"monthly_load"`
				LeaseEnd        *string `json:"lease_end"`
				TotalCost       float64 `json:"total_cost"`
				CostPerYear     float64 `json:"cost_per_year"`
			}
		}
	}
	load(t, "assets.json", &table)
	for i, c := range table.Cases {
		var lease *Lease
		if c.Lease != nil {
			lease = &Lease{Rate: c.Lease[0], Months: int(c.Lease[1]), Final: c.Lease[2]}
		}
		got := AssetStats(c.Price, day(t, c.Bought), c.Lifespan, c.FollowUp, day(t, c.Today), lease)
		want := c.Stats
		if !same(got.AgeYears, want.AgeYears) || got.Planned != want.Planned ||
			got.ReplacementDue != day(t, want.ReplacementDue) || got.IsDue != want.IsDue ||
			!same(got.MonthlySetAside, want.MonthlySetAside) || !same(got.MonthlyRate, want.MonthlyRate) ||
			!same(got.MonthlyLoad, want.MonthlyLoad) || !same(got.TotalCost, want.TotalCost) ||
			!same(got.CostPerYear, want.CostPerYear) || (got.LeaseEnd == nil) != (want.LeaseEnd == nil) ||
			got.LeaseEnd != nil && *got.LeaseEnd != day(t, *want.LeaseEnd) {
			t.Errorf("case %d (%+v): %+v, want %+v", i, lease, got, want)
		}
		plan := AssetPlan(c.Price, day(t, c.Bought), c.Lifespan, day(t, c.Today), lease)
		if !same(plan.MonthlyLoad, want.MonthlyLoad) {
			t.Errorf("case %d: AssetPlan %+v", i, plan)
		}
	}
}
