package api

// child_costs.py's route, one of the two a child without Jugendlohn may reach (auth.childRoutes).

import (
	"context"
	"net/http"
	"regexp"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/childcosts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// monthPattern is child_costs.MONTH; pydantic's \d is any decimal digit.
var monthPattern = regexp.MustCompile(`^\p{Nd}{4}-(0[1-9]|1[0-2])$`)

func (s *server) childCostRoutes() {
	const path = "/api/v1/my-costs"
	huma.Register(s.api, s.loggedIn("my_costs", http.MethodGet, path), s.myCosts)
	s.describeParameter(path, "month",
		&huma.Schema{Type: huma.TypeString, Nullable: true, Pattern: `^\d{4}-(0[1-9]|1[0-2])$`})
}

func (s *server) myCosts(ctx context.Context, in *struct {
	Month string `query:"month"`
	rawQuery
}) (*struct{ Body childcosts.ChildCosts }, error) {
	month, sent := in.last("month")
	if sent && !monthPattern.MatchString(month) {
		return nil, queryRefused("month", "String should match pattern")
	}
	me := auth.From(ctx)
	if !me.IsDependent() {
		return nil, messages.Error(ctx, http.StatusForbidden, "my_costs_dependent_only", nil)
	}
	if !sent {
		month = swisstime.Today(s.Now()).Format("2006-01")
	}
	out := &struct{ Body childcosts.ChildCosts }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		out.Body, err = childcosts.Month(ctx, tx, me.ID, month)
		return err
	})
	return out, err
}
