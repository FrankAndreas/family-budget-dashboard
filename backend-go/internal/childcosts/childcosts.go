// Package childcosts is child_costs.py: a dependent child's own costs, read-only. A child without Jugendlohn has no money
// of their own: their costs are household bookings tagged with them, or receipt items for them. They see those, by
// month and category, and nothing else: no receipts (a receipt shows the whole family's shopping), no accounts, not who
// paid.
package childcosts

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// ChildCost is one thing the child cost. Nothing more: no receipt, account or payer.
type ChildCost struct {
	Date        string  `json:"date"`
	Description string  `json:"description"`
	Category    string  `json:"category"`
	Amount      float64 `json:"amount"`
}

// ChildCategoryTotal is the month's costs of a category.
type ChildCategoryTotal struct {
	Category string  `json:"category"`
	Amount   float64 `json:"amount"`
}

// ChildCosts is a month of the child's costs, with the year's total.
type ChildCosts struct {
	Month      string               `json:"month"`
	MonthTotal float64              `json:"month_total"`
	YearTotal  float64              `json:"year_total"`
	ByCategory []ChildCategoryTotal `json:"by_category"`
	Bookings   []ChildCost          `json:"bookings"`
}

// yearOf is int(month[:4]), whatever digits the month is written in.
func yearOf(month string) (year int) {
	for _, r := range []rune(month)[:4] {
		d, _ := pytext.Digit(r)
		year = year*10 + int(d)
	}
	return year
}

// year are the child's costs of a year: a tagged plain booking, or each receipt item for them (as the reports count).
// The years Python's dates can't bound are a fault, as there.
func year(ctx context.Context, tx *q.Queries, childID string, number int) ([]ChildCost, error) {
	if number < 2 || number > 9998 {
		return nil, errors.New("a year outside Python's dates")
	}
	start := func(y int) stored.NullTime {
		first := stored.Date{Time: time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)}
		return stored.NullTime{V: stored.Time{Time: swisstime.Start(first)}, Valid: true}
	}
	found, err := tx.CostsOfChild(ctx, q.CostsOfChildParams{
		Since: start(number), Before: start(number + 1), Child: sql.NullString{String: childID, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	rows, err := tx.Categories(ctx)
	if err != nil {
		return nil, err
	}
	categories := map[string]q.Category{}
	for _, c := range rows {
		categories[c.ID] = c
	}
	name := func(c q.Category) string {
		return i18n.CategoryName(i18n.Of(ctx), i18n.Category{
			Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String,
		})
	}
	items, lines, err := itemsAndLines(ctx, tx, found)
	if err != nil {
		return nil, err
	}
	out := []ChildCost{}
	for _, t := range found {
		if !t.Date.Valid {
			return nil, errors.New("a booking without a date")
		}
		day := swisstime.Day(t.Date.V.Time).Format("2006-01-02")
		if len(items[t.ID]) == 0 {
			category, ok := categories[t.CategoryID.String]
			if !ok || category.Type.String != amounts.Expense {
				continue
			}
			// A text a parent typed in the app; an imported line (a bank statement's text can hold a payer's name or
			// account details) shows its category instead
			text := t.Description.String
			if t.Reference.String != "" || lines[t.ID] {
				text = name(category)
			}
			amount := amounts.Cost(money.FromStored(t.Amount.Int64))
			out = append(out, ChildCost{day, text, name(category), money.Cents(amount)})
			continue
		}
		for _, item := range items[t.ID] {
			category, ok := categories[item.CategoryID]
			if !ok {
				return nil, errors.New("an item without a category")
			}
			if item.PersonID.String == childID && category.Type.String == amounts.Expense {
				out = append(out, ChildCost{day, item.Name, name(category), money.Cents(money.FromStored(item.Amount))})
			}
		}
	}
	return out, nil
}

// itemsAndLines are the bookings' receipt items, and which have a bank line.
func itemsAndLines(ctx context.Context, tx *q.Queries, found []q.Transaction) (map[string][]q.TransactionItem, map[string]bool, error) {
	items, lines := map[string][]q.TransactionItem{}, map[string]bool{}
	for part := range slices.Chunk(found, db.Chunk) {
		ids, nullable := make([]string, len(part)), make([]sql.NullString, len(part))
		for i, t := range part {
			ids[i], nullable[i] = t.ID, sql.NullString{String: t.ID, Valid: true}
		}
		rows, err := tx.ItemsOfTransactions(ctx, ids)
		if err != nil {
			return nil, nil, err
		}
		for _, item := range rows {
			items[item.TransactionID] = append(items[item.TransactionID], item)
		}
		banked, err := tx.BankRowsOfTransactions(ctx, nullable)
		if err != nil {
			return nil, nil, err
		}
		for _, line := range banked {
			lines[line.TransactionID.String] = true
		}
	}
	return items, lines, nil
}

func total(costs []ChildCost) float64 {
	values := make([]float64, len(costs))
	for i, c := range costs {
		values[i] = c.Amount
	}
	return money.Cents(money.Sum(values...))
}

// Month is my_costs: the child's costs of a month (YYYY-MM).
func Month(ctx context.Context, tx *q.Queries, childID, month string) (ChildCosts, error) {
	all, err := year(ctx, tx, childID, yearOf(month))
	if err != nil {
		return ChildCosts{}, err
	}
	inMonth := []ChildCost{}
	for _, c := range all {
		if strings.HasPrefix(c.Date, month) {
			inMonth = append(inMonth, c)
		}
	}
	byCategory := []ChildCategoryTotal{}
	for _, c := range inMonth {
		i := slices.IndexFunc(byCategory, func(t ChildCategoryTotal) bool { return t.Category == c.Category })
		if i < 0 {
			i = len(byCategory)
			byCategory = append(byCategory, ChildCategoryTotal{Category: c.Category})
		}
		byCategory[i].Amount += c.Amount
	}
	// Largest first, by the sums before they are rounded
	slices.SortStableFunc(byCategory, func(a, b ChildCategoryTotal) int {
		return cmp.Or(cmp.Compare(b.Amount, a.Amount), cmp.Compare(a.Category, b.Category))
	})
	for i := range byCategory {
		byCategory[i].Amount = money.Cents(byCategory[i].Amount)
	}
	out := ChildCosts{Month: month, MonthTotal: total(inMonth), YearTotal: total(all), ByCategory: byCategory}
	// Newest first; on the same day in the order they were booked
	slices.SortStableFunc(inMonth, func(a, b ChildCost) int { return cmp.Compare(b.Date, a.Date) })
	out.Bookings = inMonth
	return out, nil
}
