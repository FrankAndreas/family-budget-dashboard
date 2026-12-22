// Package monthcheck is month_check.py: on a clearing account (Migros, ...) money comes in by transfer and goes out by
// receipts, so each completed month's own bookings should add up to 0. The gap is booked once as "Unknown expense"
// (money without receipts) or "Other Income" (receipts paid partly by gift cards or vouchers).
package monthcheck

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// Python's \d is any decimal digit, and its $ also matches before a last newline
var monthFormat = regexp.MustCompile(`^\p{Nd}{4}-(0[1-9]|1[0-2])\n?$`)

var germanMonths = [...]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September",
	"Oktober", "November", "Dezember"}

// Month is one month of a clearing account.
type Month struct {
	Month      string  `json:"month"`
	MoneyIn    float64 `json:"money_in"`
	MoneyOut   float64 `json:"money_out"`
	Difference float64 `json:"difference"`
	Booked     bool    `json:"booked"`
}

// monthOf is the Swiss calendar month (YYYY-MM) of a moment.
func monthOf(t time.Time) string { return swisstime.Day(t).Format("2006-01") }

func reference(month string) string { return "month-check:" + month }

// account is the clearing account me may see (with write: book on).
func account(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (q.Account, error) {
	found, err := privacy.CheckAccount(ctx, tx, me, id, write)
	if err == nil && found.Type.String != amounts.Clearing {
		err = messages.Error(ctx, http.StatusBadRequest, "month_check_clearing_only", nil)
	}
	return found, err
}

// Months are, per Swiss month of the account: money in, money out, their difference, and whether its month-check booking
// exists; in the bookings' order.
func Months(ctx context.Context, tx *q.Queries, accountID string) ([]Month, error) {
	bookings, err := tx.TransactionsOfAccount(ctx, sql.NullString{String: accountID, Valid: true})
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	out := []Month{}
	references := map[string]bool{}
	for _, t := range bookings {
		if !t.Date.Valid || !t.Amount.Valid {
			return nil, errors.New("a booking without date or amount")
		}
		month := monthOf(t.Date.V.Time)
		i, ok := at[month]
		if !ok {
			i = len(out)
			at[month] = i
			out = append(out, Month{Month: month})
		}
		amount := money.FromStored(t.Amount.Int64)
		if amount >= 0 {
			out[i].MoneyIn += math.Abs(amount)
		} else {
			out[i].MoneyOut += math.Abs(amount)
		}
		if t.Reference.Valid {
			references[t.Reference.String] = true
		}
	}
	for i, m := range out {
		out[i] = Month{
			Month: m.Month, MoneyIn: money.Cents(m.MoneyIn), MoneyOut: money.Cents(m.MoneyOut),
			// Rounded to cents, so float noise counts as 0
			Difference: money.Cents(m.MoneyIn - m.MoneyOut), Booked: references[reference(m.Month)],
		}
	}
	return out, nil
}

// List are the completed months that don't add up, the newest first.
func List(ctx context.Context, tx *q.Queries, me *auth.User, accountID string, now time.Time) ([]Month, error) {
	found, err := account(ctx, tx, me, accountID, false)
	if err != nil {
		return nil, err
	}
	months, err := Months(ctx, tx, found.ID)
	if err != nil {
		return nil, err
	}
	months = slices.DeleteFunc(months, func(m Month) bool { return m.Month >= monthOf(now) || m.Difference == 0 })
	slices.SortFunc(months, func(a, b Month) int { return strings.Compare(b.Month, a.Month) })
	return months, nil
}

// Book books a completed month's gap and returns the booking's id.
func Book(ctx context.Context, tx *q.Queries, me *auth.User, accountID, month string, now time.Time) (string, error) {
	refused := func(status int, key string) error { return messages.Error(ctx, status, key, nil) }
	found, err := account(ctx, tx, me, accountID, true)
	if err != nil {
		return "", err
	}
	if !monthFormat.MatchString(month) {
		return "", refused(http.StatusBadRequest, "month_format")
	}
	if month >= monthOf(now) {
		return "", refused(http.StatusBadRequest, "month_check_completed_only")
	}
	months, err := Months(ctx, tx, found.ID)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(months, func(m Month) bool { return m.Month == month })
	if i < 0 || months[i].Difference == 0 {
		return "", refused(http.StatusBadRequest, "month_adds_up")
	}
	if months[i].Booked {
		return "", refused(http.StatusConflict, "month_check_booked")
	}
	key := seed.OtherIncome
	if months[i].Difference > 0 {
		key = seed.UnknownExpense
	}
	category, err := seed.SystemCategory(ctx, tx, key)
	if err != nil {
		return "", err
	}
	year, err := strconv.Atoi(month[:4])
	if err != nil {
		return "", err
	}
	number, err := strconv.Atoi(month[5:7])
	if err != nil {
		return "", err
	}
	// In the language of the person who books it, like the rest of the app
	name := time.Month(number).String()
	if i18n.Of(ctx) == i18n.DE {
		name = germanMonths[number-1]
	}
	amount, err := reconcile.Cents(amounts.SignedAmount(math.Abs(months[i].Difference), category.Type.String, false))
	if err != nil {
		return "", err
	}
	// Noon UTC on the last day: that day in Switzerland too (same as a date-only import)
	noon := time.Date(year, time.Month(number)+1, 0, 12, 0, 0, 0, time.UTC)
	id := db.NewID()
	return id, tx.InsertTransaction(ctx, q.InsertTransactionParams{
		ID: id, AccountID: sql.NullString{String: found.ID, Valid: true},
		CategoryID: sql.NullString{String: category.ID, Valid: true}, Amount: sql.NullInt64{Int64: amount, Valid: true},
		Date: stored.NullTime{V: stored.Time{Time: noon}, Valid: true},
		Description: sql.NullString{
			String: messages.Text(i18n.Of(ctx), "month_check_description",
				messages.Args{"month": name + " " + strconv.Itoa(year)}),
			Valid: true,
		},
		Reference: sql.NullString{String: reference(month), Valid: true},
	})
}
