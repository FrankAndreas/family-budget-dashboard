package api

// planned_costs_api.py: yearly bills and monthly common costs. Parents only.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/plannedcosts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// PlannedCostIn is a planned cost as sent.
type PlannedCostIn struct {
	Name       splitName      `json:"name"`
	CategoryID string         `json:"category_id"`
	Amount     positiveAmount `json:"amount" exclusiveMinimum:"0"`
	Frequency  string         `json:"frequency" enum:"MONTHLY,YEARLY"`
	DueMonth   *int           `json:"due_month,omitempty" nullable:"true" minimum:"1" maximum:"12"`
	OwnerID    *string        `json:"owner_id,omitempty" nullable:"true"`
	SplitID    *string        `json:"split_id,omitempty" nullable:"true"`
	Notes      *string        `json:"notes,omitempty" nullable:"true"`
}

func (c PlannedCostIn) in() plannedcosts.In {
	return plannedcosts.In{
		Name: string(c.Name), CategoryID: c.CategoryID, Amount: float64(c.Amount), Frequency: c.Frequency, DueMonth: c.DueMonth,
		OwnerID: c.OwnerID, SplitID: c.SplitID, Notes: c.Notes,
	}
}

// PlannedCost is schemas.PlannedCost: a planned cost as answered.
type PlannedCost struct {
	Name       string  `json:"name"`
	CategoryID string  `json:"category_id"`
	Amount     float64 `json:"amount"`
	Frequency  string  `json:"frequency" enum:"MONTHLY,YEARLY"`
	DueMonth   *int64  `json:"due_month" nullable:"true"`
	OwnerID    *string `json:"owner_id" nullable:"true"`
	SplitID    *string `json:"split_id" nullable:"true"`
	Notes      *string `json:"notes" nullable:"true"`
	ID         string  `json:"id"`
	Monthly    float64 `json:"monthly"`
	NextDue    *string `json:"next_due" format:"date" nullable:"true"`
	DueSoon    bool    `json:"due_soon"`
	// Monthly amount per person
	Shares personAmounts `json:"shares"`
}

type plannedCostBody struct{ Body PlannedCost }

func plannedCostOf(v plannedcosts.View) PlannedCost {
	c := v.Cost
	out := PlannedCost{
		Name: c.Name.String, CategoryID: c.CategoryID.String, Amount: money.FromStored(c.Amount.Int64),
		Frequency: c.Frequency.String, OwnerID: pointer(c.OwnerID), SplitID: pointer(c.SplitID), Notes: pointer(c.Notes),
		ID: c.ID, Monthly: v.Monthly, DueSoon: v.DueSoon, Shares: personAmounts{v.Shares},
	}
	if c.DueMonth.Valid {
		out.DueMonth = &c.DueMonth.Int64
	}
	if v.NextDue != nil {
		next := v.NextDue.Format(day)
		out.NextDue = &next
	}
	return out
}

func (s *server) plannedCostRoutes() {
	const all, one = "/api/v1/planned-costs", "/api/v1/planned-costs/{cost_id}"
	huma.Register(s.api, s.parentsOnly("list_planned_costs", http.MethodGet, all), s.listPlannedCosts)
	huma.Register(s.api, s.parentsOnly("create_planned_cost", http.MethodPost, all), s.createPlannedCost)
	huma.Register(s.api, s.parentsOnly("update_planned_cost", http.MethodPut, one), s.updatePlannedCost)
	huma.Register(s.api, s.parentsOnly("delete_planned_cost", http.MethodDelete, one), s.deletePlannedCost)
}

func (s *server) listPlannedCosts(ctx context.Context, in *struct {
	Frequency string `query:"frequency"`
	rawQuery
}) (*struct{ Body []PlannedCost }, error) {
	frequency, _ := in.last("frequency")
	out := &struct{ Body []PlannedCost }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		views, err := plannedcosts.List(ctx, tx, auth.From(ctx), frequency, swisstime.Today(s.Now()))
		for _, v := range views {
			out.Body = append(out.Body, plannedCostOf(v))
		}
		return err
	})
	return out, err
}

// writtenPlannedCost runs a change and answers the cost as it is then.
func (s *server) writtenPlannedCost(
	ctx context.Context, change func(ctx context.Context, tx *q.Queries, me *auth.User) (q.PlannedCost, error),
) (*plannedCostBody, error) {
	me, out := auth.From(ctx), &plannedCostBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		cost, err := change(ctx, tx, me)
		if err != nil {
			return err
		}
		view, err := plannedcosts.Out(ctx, tx, cost, swisstime.Today(s.Now()))
		out.Body = plannedCostOf(view)
		return err
	})
	return out, err
}

func (s *server) createPlannedCost(ctx context.Context, in *struct{ Body PlannedCostIn }) (*plannedCostBody, error) {
	return s.writtenPlannedCost(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.PlannedCost, error) {
		return plannedcosts.Create(ctx, tx, me, in.Body.in())
	})
}

func (s *server) updatePlannedCost(ctx context.Context, in *struct {
	CostID string `path:"cost_id"`
	Body   PlannedCostIn
}) (*plannedCostBody, error) {
	return s.writtenPlannedCost(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.PlannedCost, error) {
		return plannedcosts.Update(ctx, tx, me, in.CostID, in.Body.in())
	})
}

func (s *server) deletePlannedCost(ctx context.Context, in *struct {
	CostID string `path:"cost_id"`
}) (*deletedBody, error) {
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		cost, err := plannedcosts.Get(ctx, tx, auth.From(ctx), in.CostID, true)
		if err != nil {
			return err
		}
		return tx.DeletePlannedCost(ctx, cost.ID)
	})
	return deleted(in.CostID), err
}
