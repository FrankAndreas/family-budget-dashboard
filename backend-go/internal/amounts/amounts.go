// Package amounts has crud.py's rules for a booking's amount and time. They are apart from the bookings, which other
// packages that need them can't import.
package amounts

import (
	"math"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
)

// The category types, as stored.
const (
	Income   = "INCOME"
	Expense  = "EXPENSE"
	Transfer = "TRANSFER"
)

// The account types, as stored.
const (
	Cash     = "CASH"
	Bank     = "BANK"
	Savings  = "SAVINGS"
	Clearing = "CLEARING"
)

// SignedAmount is the amount as booked: the category decides the sign. Income is positive, expenses are negative,
// transfers keep theirs. A refund is money back in an expense category: positive, and it lowers that spending.
func SignedAmount(amount float64, categoryType string, refund bool) float64 {
	switch {
	case categoryType == Transfer:
		return money.Cents(amount)
	case categoryType == Income || refund:
		return money.Cents(math.Abs(amount))
	}
	return money.Cents(-math.Abs(amount))
}

// IsRefund: money back in an expense category. categoryType is "" for a booking without a category.
func IsRefund(amount float64, categoryType string) bool { return categoryType == Expense && amount > 0 }

// Cost is what a booking in an expense category costs: positive for an expense, negative for a refund. Every sum of
// spending uses this, never the absolute value, so a refund lowers it.
func Cost(amount float64) float64 { return -amount }

// ToNaiveUTC is a time as it is stored: UTC, to the microsecond (Python's datetime holds no more). A time sent without
// a zone is UTC already, which its reader sees to.
func ToNaiveUTC(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }
