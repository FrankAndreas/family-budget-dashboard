package reports

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// Monthly is the period of a budget of a month; every other one is a year's.
const Monthly = "MONTHLY"

// Budget is schemas.Budget: a limit for a category or a tag, and what was spent of it in the current period.
type Budget struct {
	CategoryID *string `json:"category_id" nullable:"true"`
	TagID      *string `json:"tag_id" nullable:"true"`
	Limit      float64 `json:"limit"`
	Period     string  `json:"period"`
	ID         string  `json:"id"`
	UserID     string  `json:"user_id"`
	Spent      float64 `json:"spent"`
	Percentage float64 `json:"percentage"`
}

func pointer(s sql.NullString) *string {
	if !s.Valid {
		return nil
	}
	return &s.String
}

// plain is the budget with nothing spent (the answer of a deletion). One without limit, period or owner is a fault, as
// in Python.
func plain(b q.Budget) (Budget, error) {
	if !b.Limit.Valid || !b.Period.Valid || !b.UserID.Valid {
		return Budget{}, errors.New("a budget without limit, period or owner")
	}
	return Budget{
		CategoryID: pointer(b.CategoryID), TagID: pointer(b.TagID), Limit: money.FromStored(b.Limit.Int64),
		Period: b.Period.String, ID: b.ID, UserID: b.UserID.String,
	}, nil
}

// periodOf are the first day of the budget's current period and the first day after it.
func periodOf(period string, today stored.Date) (string, *stored.Date, *stored.Date) {
	name := "year"
	if period == Monthly {
		name = "month"
	}
	return name, rangeStart(name, today), rangeEnd(name, today)
}

// spending adds what was spent to budgets of one owner, reading the lines of each period once.
type spending struct {
	today stored.Date
	lines map[string][]Line
}

func (s *spending) of(ctx context.Context, tx *q.Queries, b q.Budget) (Budget, error) {
	out, err := plain(b)
	if err != nil {
		return out, err
	}
	name, since, until := periodOf(out.Period, s.today)
	key := out.UserID + " " + name
	lines, ok := s.lines[key]
	if !ok {
		if lines, err = Lines(ctx, tx, out.UserID, since, until); err != nil {
			return out, err
		}
		s.lines[key] = lines
	}
	// A tag budget counts every line carrying the tag (an item with several tags counts in each of their budgets)
	var counted []float64
	for _, line := range lines {
		if line.Type != amounts.Expense {
			continue
		}
		if b.TagID.Valid && slices.Contains(line.TagIDs, b.TagID.String) ||
			!b.TagID.Valid && b.CategoryID.Valid && line.Category.ID == b.CategoryID.String {
			counted = append(counted, line.Amount)
		}
	}
	out.Spent = money.Cents(money.Sum(counted...))
	if out.Limit != 0 {
		out.Percentage = money.Round1(out.Spent / out.Limit * 100)
	}
	return out, nil
}

func newSpending(today stored.Date) *spending { return &spending{today, map[string][]Line{}} }

// BudgetOut is budget_out.
func BudgetOut(ctx context.Context, tx *q.Queries, b q.Budget, today stored.Date) (Budget, error) {
	return newSpending(today).of(ctx, tx, b)
}

// owner is the person named, who me may see (with write: manage); "" is me.
func owner(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (*auth.User, error) {
	if id == "" {
		return me, nil
	}
	return privacy.CheckUser(ctx, tx, me, id, write)
}

// Budgets are the person's budgets ("": me's own).
func Budgets(ctx context.Context, tx *q.Queries, me *auth.User, userID string, today stored.Date) ([]Budget, error) {
	person, err := owner(ctx, tx, me, userID, false)
	if err != nil {
		return nil, err
	}
	rows, err := tx.BudgetsOfUser(ctx, sql.NullString{String: person.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	out, spent := []Budget{}, newSpending(today)
	for _, row := range rows {
		b, err := spent.of(ctx, tx, row)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// BudgetIn is a new budget (schemas.BudgetCreate); exactly one of CategoryID and TagID, which the route checks.
type BudgetIn struct {
	CategoryID, TagID *string
	Limit             float64
	Period            string
	// UserID is set to create the budget for someone who shared their finances with EDIT.
	UserID *string
}

func cents(francs float64) (sql.NullInt64, error) {
	n, err := reconcile.Cents(money.Cents(francs))
	return sql.NullInt64{Int64: n, Valid: true}, err
}

// CreateBudget writes a new budget and returns its row.
func CreateBudget(ctx context.Context, tx *q.Queries, me *auth.User, in BudgetIn) (q.Budget, error) {
	b := q.Budget{ID: db.NewID()}
	var userID string
	if in.UserID != nil {
		userID = *in.UserID
	}
	person, err := owner(ctx, tx, me, userID, true)
	if err != nil {
		return b, err
	}
	if person.IsDependent() {
		return b, messages.Error(ctx, http.StatusForbidden, "no_budgets_without_allowance", nil)
	}
	if in.CategoryID != nil {
		if _, err := tx.CategoryByID(ctx, *in.CategoryID); errors.Is(err, sql.ErrNoRows) {
			return b, messages.Error(ctx, http.StatusBadRequest, "category_not_found", nil)
		} else if err != nil {
			return b, err
		}
	}
	if in.TagID != nil {
		if _, err := tx.TagByID(ctx, *in.TagID); errors.Is(err, sql.ErrNoRows) {
			return b, messages.Error(ctx, http.StatusBadRequest, "tag_not_found", nil)
		} else if err != nil {
			return b, err
		}
	}
	b.UserID = sql.NullString{String: person.ID, Valid: true}
	b.CategoryID, b.TagID = db.Null(in.CategoryID), db.Null(in.TagID)
	b.Period = sql.NullString{String: in.Period, Valid: true}
	if b.Limit, err = cents(in.Limit); err != nil {
		return b, err
	}
	return b, tx.InsertBudget(ctx, q.InsertBudgetParams{
		ID: b.ID, UserID: b.UserID, CategoryID: b.CategoryID, TagID: b.TagID, Limit: b.Limit, Period: b.Period,
	})
}

// manageable is the budget if it is me's own or of someone who shared with EDIT, else 404.
func manageable(ctx context.Context, tx *q.Queries, me *auth.User, id string) (q.Budget, error) {
	notFound := messages.Error(ctx, http.StatusNotFound, "budget_not_found", nil)
	b, err := tx.BudgetByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return b, notFound
	}
	if err != nil {
		return b, err
	}
	row, err := tx.UserByID(ctx, b.UserID.String)
	if errors.Is(err, sql.ErrNoRows) {
		return b, notFound
	}
	if err != nil {
		return b, err
	}
	level, err := privacy.Access(ctx, tx, me, auth.FromRow(row))
	if err == nil && !level.CanWrite() {
		err = notFound
	}
	return b, err
}

// UpdateBudget changes the limit and the period given (nil: as it is), and returns the row.
func UpdateBudget(ctx context.Context, tx *q.Queries, me *auth.User, id string, limit *float64, period *string) (q.Budget, error) {
	b, err := manageable(ctx, tx, me, id)
	if err != nil {
		return b, err
	}
	if limit != nil {
		if b.Limit, err = cents(*limit); err != nil {
			return b, err
		}
	}
	if period != nil {
		b.Period = sql.NullString{String: *period, Valid: true}
	}
	return b, tx.UpdateBudget(ctx, q.UpdateBudgetParams{Limit: b.Limit, Period: b.Period, ID: b.ID})
}

// DeleteBudget deletes the budget and answers it as it was.
func DeleteBudget(ctx context.Context, tx *q.Queries, me *auth.User, id string) (Budget, error) {
	b, err := manageable(ctx, tx, me, id)
	if err != nil {
		return Budget{}, err
	}
	out, err := plain(b)
	if err != nil {
		return out, err
	}
	return out, tx.DeleteBudget(ctx, b.ID)
}
