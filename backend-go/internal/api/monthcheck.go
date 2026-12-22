package api

// month_check.py's routes: the months of a clearing account that don't add up (the rules are in package monthcheck).

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/monthcheck"
)

func (s *server) monthCheckRoutes() {
	const path = "/api/v1/accounts/{account_id}/month-check"
	huma.Register(s.api, s.loggedIn("get_month_check", http.MethodGet, path),
		func(ctx context.Context, in *struct {
			AccountID string `path:"account_id"`
		}) (out *struct{ Body []monthcheck.Month }, err error) {
			out = &struct{ Body []monthcheck.Month }{}
			err = db.InTx(ctx, s.DB, func(tx *q.Queries) (err error) {
				out.Body, err = monthcheck.List(ctx, tx, auth.From(ctx), in.AccountID, s.Now())
				return err
			})
			return out, err
		})
	huma.Register(s.api, s.loggedIn("book_month_check", http.MethodPost, path+"/{month}"),
		func(ctx context.Context, in *struct {
			AccountID string `path:"account_id"`
			Month     string `path:"month"`
		}) (*transactionBody, error) {
			me := auth.From(ctx)
			return s.save(ctx, false, func(ctx context.Context, tx *q.Queries) (bookings.Saved, error) {
				id, err := monthcheck.Book(ctx, tx, me, in.AccountID, in.Month, s.Now())
				return bookings.Saved{ID: id}, err
			})
		})
}
