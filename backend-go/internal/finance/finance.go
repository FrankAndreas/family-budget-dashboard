// Package finance is finance.py: the calculations for the common budget, yearly bills and investments. Pure functions,
// no database.
package finance

import (
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
)

// Yearly is the frequency of a planned cost whose amount is a year's.
const Yearly = "YEARLY"

// MonthlyEquivalent is what a planned cost of this frequency is a month.
func MonthlyEquivalent(amount float64, frequency string) float64 {
	if frequency == Yearly {
		amount /= 12
	}
	return money.Cents(amount)
}

// date is Python's date(year, month, day) of a valid one.
func date(year int, month time.Month, day int) stored.Date {
	return stored.Date{Time: time.Date(year, month, day, 0, 0, 0, 0, time.UTC)}
}

// NextDue is the first day of the coming due month; the current month counts as coming.
func NextDue(dueMonth int, today stored.Date) stored.Date {
	year := today.Year()
	if dueMonth < int(today.Month()) {
		year++
	}
	return date(year, time.Month(dueMonth), 1)
}

// IsDueSoon: due in this month or the next two.
func IsDueSoon(due, today stored.Date) bool {
	ahead := (due.Year()-today.Year())*12 + int(due.Month()) - int(today.Month())
	return 0 <= ahead && ahead <= 2
}

// SplitAmount is each person's part of amount, in the order of the shares.
func SplitAmount(amount float64, shares Shares) Amounts {
	out := make(Amounts, 0, len(shares))
	for _, s := range shares {
		out = append(out, Amount{s.UserID, money.Cents(amount * float64(s.Percent) / 100)})
	}
	return out
}

// Expense is what a parent paid for the common budget, with the split's percentages.
type Expense struct {
	PayerID string
	Amount  float64
	Shares  Shares
}

// Settlement is what one parent paid another.
type Settlement struct {
	FromID, ToID string
	Amount       float64
}

// Balances is the net position per parent: positive, the others owe them; negative, they owe. A parent missing from a
// split's percentages has a share of 0. The people come in the order Python's dict gets them.
func Balances(expenses []Expense, settlements []Settlement) Amounts {
	net := Amounts{}
	at := map[string]int{}
	// of is where a person's position is, from 0 on the first time
	of := func(userID string) int {
		i, ok := at[userID]
		if !ok {
			i = len(net)
			at[userID] = i
			net = append(net, Amount{UserID: userID})
		}
		return i
	}
	for _, e := range expenses {
		payer := of(e.PayerID)
		for _, part := range SplitAmount(e.Amount, e.Shares) {
			if part.UserID == e.PayerID {
				continue
			}
			net[payer].Amount += part.Amount
			other := of(part.UserID)
			net[other].Amount -= part.Amount
		}
	}
	for _, s := range settlements {
		from := of(s.FromID)
		net[from].Amount += s.Amount
		to := of(s.ToID)
		net[to].Amount -= s.Amount
	}
	for i := range net {
		// + 0.0 turns -0.0 into 0.0, so a settled balance shows without a minus
		net[i].Amount = money.Cents(net[i].Amount) + 0.0
	}
	return net
}

// AddYears is the same day so many years on; 29 February becomes the 28th where there is none.
func AddYears(day stored.Date, years int) stored.Date {
	year, month, d := day.Date()
	if month == time.February && d == 29 && date(year+years, month, d).Month() != month {
		d = 28
	}
	return date(year+years, month, d)
}

// AddMonths is the same day so many months on, or that month's last where it is shorter.
func AddMonths(day stored.Date, months int) stored.Date {
	total := int(day.Month()) - 1 + months
	years, month := total/12, total%12
	if month < 0 { // Python's divmod rounds down
		years, month = years-1, month+12
	}
	year := day.Year() + years
	last := date(year, time.Month(month+2), 0).Day()
	return date(year, time.Month(month+1), min(day.Day(), last))
}

// Lease is a leased investment's monthly rate, term and final payment.
type Lease struct {
	Rate   float64
	Months int
	Final  float64
}

// Plan is what an investment needs each month.
type Plan struct {
	MonthlySetAside float64
	MonthlyRate     float64
	MonthlyLoad     float64
	// LeaseEnd is nil for what was bought.
	LeaseEnd *stored.Date
}

// AssetPlan: bought (lease nil), the price spread over the lifespan. Leased: during the term the rate plus the buy-out
// saved up over the term; afterwards, like a bought car, what it cost in all (down payment, rates, buy-out) spread
// over the rest of its lifespan, for the next one.
func AssetPlan(price float64, purchaseDate stored.Date, lifespanYears int, today stored.Date, lease *Lease) Plan {
	if lease == nil {
		setAside := money.Cents(price / float64(lifespanYears*12))
		return Plan{MonthlySetAside: setAside, MonthlyLoad: setAside}
	}
	end := AddMonths(purchaseDate, lease.Months)
	var setAside, rate float64
	if today.Before(end.Time) {
		setAside, rate = money.Cents(lease.Final/float64(lease.Months)), lease.Rate
	} else {
		paid := price + float64(lease.Rate*float64(lease.Months)) + lease.Final
		setAside = money.Cents(paid / float64(lifespanYears*12-lease.Months))
	}
	return Plan{
		MonthlySetAside: setAside,
		MonthlyRate:     rate,
		MonthlyLoad:     money.Cents(setAside + rate),
		LeaseEnd:        &end,
	}
}

// Stats are an investment's age, costs and plan.
type Stats struct {
	AgeYears       float64
	Planned        bool
	ReplacementDue stored.Date
	IsDue          bool
	Plan
	TotalCost   float64
	CostPerYear float64
}

// AssetStats is finance.asset_stats. A purchase date in the future means the investment is planned, not bought yet:
// age 0.
func AssetStats(
	price float64, purchaseDate stored.Date, lifespanYears int, followUpCosts float64, today stored.Date, lease *Lease,
) Stats {
	planned := purchaseDate.After(today.Time)
	age := 0.0
	if !planned {
		days := (today.Unix() - purchaseDate.Unix()) / (24 * 60 * 60)
		age = money.Round1(float64(days) / 365.25)
	}
	due := AddYears(purchaseDate, lifespanYears)
	total := money.Cents(price + followUpCosts)
	return Stats{
		AgeYears:       age,
		Planned:        planned,
		ReplacementDue: due,
		IsDue:          !today.Before(due.Time),
		Plan:           AssetPlan(price, purchaseDate, lifespanYears, today, lease),
		TotalCost:      total,
		CostPerYear:    money.Cents(total / max(age, 1)),
	}
}
