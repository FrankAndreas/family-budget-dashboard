// Package plannedcosts is planned_costs.py and planned_costs_api.py: yearly bills and monthly common costs, their
// monthly amount, next due date and shares. Parents only, which the routes see to. The functions run in the caller's
// transaction; today is the Swiss day.
package plannedcosts

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// Monthly is the frequency of a common cost of each month.
const Monthly = "MONTHLY"

// View is a planned cost with what is calculated from it.
type View struct {
	Cost    q.PlannedCost
	Monthly float64
	// NextDue is nil without a due month.
	NextDue *stored.Date
	DueSoon bool
	Shares  finance.Amounts
}

func monthly(c q.PlannedCost) float64 {
	return finance.MonthlyEquivalent(money.FromStored(c.Amount.Int64), c.Frequency.String)
}

// Out is planned_cost_out.
func Out(ctx context.Context, tx *q.Queries, c q.PlannedCost, today stored.Date) (View, error) {
	view := View{Cost: c, Monthly: monthly(c)}
	if c.DueMonth.Int64 != 0 {
		due := finance.NextDue(int(c.DueMonth.Int64), today)
		view.NextDue, view.DueSoon = &due, finance.IsDueSoon(due, today)
	}
	var err error
	view.Shares, err = ownership.MonthlyShares(ctx, tx, view.Monthly, c.OwnerID.String, c.SplitID.String)
	return view, err
}

// List is the planned costs me may see, the next due first (without a due month last), then by name; frequency "" is
// all of them.
func List(ctx context.Context, tx *q.Queries, me *auth.User, frequency string, today stored.Date) ([]View, error) {
	var rows []q.PlannedCost
	var err error
	if frequency == "" {
		rows, err = tx.PlannedCosts(ctx)
	} else {
		rows, err = tx.PlannedCostsByFrequency(ctx, sql.NullString{String: frequency, Valid: true})
	}
	if err != nil {
		return nil, err
	}
	out := []View{}
	for _, c := range rows {
		ok, err := ownership.Visible(ctx, tx, me, c.OwnerID.String, c.SplitID.String, false)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		view, err := Out(ctx, tx, c, today)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	due := func(v View) string {
		if v.NextDue == nil {
			return "9999-12-31"
		}
		return v.NextDue.Format("2006-01-02")
	}
	slices.SortStableFunc(out, func(a, b View) int {
		return cmp.Or(cmp.Compare(due(a), due(b)), cmp.Compare(a.Cost.Name.String, b.Cost.Name.String))
	})
	return out, nil
}

// In is a planned cost as sent (schemas.PlannedCostIn), its name stripped.
type In struct {
	Name       string
	CategoryID string
	Amount     float64
	Frequency  string
	DueMonth   *int
	OwnerID    *string
	SplitID    *string
	Notes      *string
}

func null(value *string) (out sql.NullString) {
	if value != nil {
		out.String, out.Valid = *value, true
	}
	return out
}

// row checks the values (validate_planned_cost) and puts them on the row.
func row(ctx context.Context, tx *q.Queries, me *auth.User, in In, c *q.PlannedCost) error {
	bad := func(key string) error { return messages.Error(ctx, http.StatusBadRequest, key, nil) }
	if err := ownership.CheckOwner(ctx, tx, me, null(in.OwnerID).String, null(in.SplitID).String); err != nil {
		return err
	}
	if in.Frequency == finance.Yearly && in.DueMonth == nil {
		return bad("bill_due_month")
	}
	if in.Frequency == Monthly && null(in.SplitID).String == "" {
		return bad("monthly_costs_need_split")
	}
	if _, err := tx.CategoryByID(ctx, in.CategoryID); errors.Is(err, sql.ErrNoRows) {
		return bad("category_not_found")
	} else if err != nil {
		return err
	}
	cents, err := reconcile.Cents(money.Cents(in.Amount))
	if err != nil {
		return err
	}
	c.Name = sql.NullString{String: in.Name, Valid: true}
	c.CategoryID = sql.NullString{String: in.CategoryID, Valid: true}
	c.Amount = sql.NullInt64{Int64: cents, Valid: true}
	c.Frequency = sql.NullString{String: in.Frequency, Valid: true}
	c.DueMonth = sql.NullInt64{}
	if in.DueMonth != nil {
		c.DueMonth = sql.NullInt64{Int64: int64(*in.DueMonth), Valid: true}
	}
	c.OwnerID, c.SplitID, c.Notes = null(in.OwnerID), null(in.SplitID), null(in.Notes)
	return nil
}

// Get is get_planned_cost: the cost if me may see (with write: change) it, else 404.
func Get(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (q.PlannedCost, error) {
	notFound := messages.Error(ctx, http.StatusNotFound, "planned_cost_not_found", nil)
	c, err := tx.PlannedCostByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return c, notFound
	}
	if err != nil {
		return c, err
	}
	ok, err := ownership.Visible(ctx, tx, me, c.OwnerID.String, c.SplitID.String, write)
	if err == nil && !ok {
		err = notFound
	}
	return c, err
}

// Create writes a new planned cost and returns its row.
func Create(ctx context.Context, tx *q.Queries, me *auth.User, in In) (q.PlannedCost, error) {
	c := q.PlannedCost{ID: db.NewID()}
	if err := row(ctx, tx, me, in, &c); err != nil {
		return c, err
	}
	return c, tx.InsertPlannedCost(ctx, q.InsertPlannedCostParams(c))
}

// Update changes every value and returns the row.
func Update(ctx context.Context, tx *q.Queries, me *auth.User, id string, in In) (q.PlannedCost, error) {
	c, err := Get(ctx, tx, me, id, true)
	if err != nil {
		return c, err
	}
	if err := row(ctx, tx, me, in, &c); err != nil {
		return c, err
	}
	return c, tx.UpdatePlannedCost(ctx, q.UpdatePlannedCostParams{
		Name: c.Name, CategoryID: c.CategoryID, Amount: c.Amount, Frequency: c.Frequency, DueMonth: c.DueMonth,
		OwnerID: c.OwnerID, SplitID: c.SplitID, Notes: c.Notes, ID: c.ID,
	})
}
