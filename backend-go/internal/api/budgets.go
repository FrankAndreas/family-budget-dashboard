package api

// budgets_api.py: a limit per category or tag, per month or year.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reports"
)

// BudgetCreate is a new budget: for a category or for a tag, exactly one of the two.
type BudgetCreate struct {
	CategoryID *string      `json:"category_id,omitempty" nullable:"true"`
	TagID      *string      `json:"tag_id,omitempty" nullable:"true"`
	Limit      float64      `json:"limit" exclusiveMinimum:"0"`
	Period     budgetPeriod `json:"period,omitempty" enum:"MONTHLY,YEARLY" default:"MONTHLY"`
	// Set to create the budget for someone who shared their finances with EDIT
	UserID *string `json:"user_id,omitempty" nullable:"true"`
}

// budgetPeriod is a new budget's period: not sent is monthly, null is refused (Huma would take it for not sent).
type budgetPeriod string

// UnmarshalJSON implements json.Unmarshaler.
func (p *budgetPeriod) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("period is null")
	}
	return json.Unmarshal(raw, (*string)(p))
}

// Resolve implements huma.Resolver.
func (b *BudgetCreate) Resolve(huma.Context) []error {
	if (b.CategoryID == nil) == (b.TagID == nil) {
		return []error{&huma.ErrorDetail{Location: "body", Message: "a budget is for either a category or a tag"}}
	}
	return nil
}

// BudgetUpdate changes what is sent. A null changes nothing: Python fails on it (500).
type BudgetUpdate struct {
	Limit  *float64 `json:"limit,omitempty" nullable:"true" exclusiveMinimum:"0"`
	Period *string  `json:"period,omitempty" nullable:"true" enum:"MONTHLY,YEARLY"`
}

type budgetBody struct{ Body reports.Budget }

func (s *server) budgetRoutes() {
	const all, one = "/api/v1/budgets", "/api/v1/budgets/{budget_id}"
	huma.Register(s.api, s.loggedIn("get_budgets", http.MethodGet, all), s.getBudgets)
	huma.Register(s.api, s.loggedIn("create_budget", http.MethodPost, all), s.createBudget)
	huma.Register(s.api, s.loggedIn("update_budget", http.MethodPut, one), s.updateBudget)
	huma.Register(s.api, s.loggedIn("delete_budget", http.MethodDelete, one), s.deleteBudget)
}

func (s *server) getBudgets(ctx context.Context, in *struct {
	UserID string `query:"user_id"`
	rawQuery
}) (*struct{ Body []reports.Budget }, error) {
	userID, _ := in.last("user_id")
	out := &struct{ Body []reports.Budget }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		out.Body, err = reports.Budgets(ctx, tx, auth.From(ctx), userID, s.today())
		return err
	})
	return out, err
}

// writtenBudget runs a change and answers the budget as it is then.
func (s *server) writtenBudget(
	ctx context.Context, change func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Budget, error),
) (*budgetBody, error) {
	me, out := auth.From(ctx), &budgetBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		row, err := change(ctx, tx, me)
		if err != nil {
			return err
		}
		out.Body, err = reports.BudgetOut(ctx, tx, row, s.today())
		return err
	})
	return out, err
}

func (s *server) createBudget(ctx context.Context, in *struct{ Body BudgetCreate }) (*budgetBody, error) {
	b := in.Body
	return s.writtenBudget(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Budget, error) {
		return reports.CreateBudget(ctx, tx, me, reports.BudgetIn{
			CategoryID: b.CategoryID, TagID: b.TagID, Limit: b.Limit, Period: string(b.Period), UserID: b.UserID,
		})
	})
}

func (s *server) updateBudget(ctx context.Context, in *struct {
	BudgetID string `path:"budget_id"`
	Body     BudgetUpdate
}) (*budgetBody, error) {
	return s.writtenBudget(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Budget, error) {
		return reports.UpdateBudget(ctx, tx, me, in.BudgetID, in.Body.Limit, in.Body.Period)
	})
}

func (s *server) deleteBudget(ctx context.Context, in *struct {
	BudgetID string `path:"budget_id"`
}) (*budgetBody, error) {
	out := &budgetBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
		out.Body, err = reports.DeleteBudget(ctx, tx, auth.From(ctx), in.BudgetID)
		return err
	})
	return out, err
}
