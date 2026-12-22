package api

// reports.py's route and budgets_api.py: the Analytics numbers, and limits per category or tag.

import (
	"context"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reports"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

func (s *server) today() stored.Date { return swisstime.Today(s.Now()) }

func (s *server) reportRoutes() {
	const path = "/api/v1/reports/summary"
	huma.Register(s.api, s.loggedIn("get_summary", http.MethodGet, path), s.getSummary)
	s.describeParameter(path, "range",
		&huma.Schema{Type: huma.TypeString, Enum: []any{"month", "3months", "year", "all"}, Default: "month"})
}

func (s *server) getSummary(ctx context.Context, in *struct {
	UserID string `query:"user_id"`
	Range  string `query:"range"`
	rawQuery
}) (*struct{ Body reports.Report }, error) {
	period, sent := in.last("range")
	if !sent {
		period = "month"
	}
	if !slices.Contains(reports.Ranges, period) {
		return nil, queryRefused("range", "Input should be 'month', '3months', 'year' or 'all'")
	}
	userID, _ := in.last("user_id")
	me, out := auth.From(ctx), &struct{ Body reports.Report }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
		owner := me
		if userID != "" {
			if owner, err = privacy.CheckUser(ctx, tx, me, userID, false); err != nil {
				return err
			}
		}
		out.Body, err = reports.Summary(ctx, tx, owner, period, s.today())
		return err
	})
	return out, err
}
