package api

// The common budget: the balance and the shared expenses, settlements, and what the common costs need a month. Parents
// only.

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/common"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// Balance is what a parent is owed (positive) or owes (negative).
type Balance struct {
	UserID string  `json:"user_id"`
	Amount float64 `json:"amount"`
}

// SharedExpense is a shared expense with each parent's part.
type SharedExpense struct {
	TransactionID string        `json:"transaction_id"`
	Date          string        `json:"date" format:"date-time"`
	Description   *string       `json:"description" nullable:"true"`
	Amount        float64       `json:"amount"`
	PayerID       string        `json:"payer_id"`
	SplitName     *string       `json:"split_name" nullable:"true"`
	Shares        personAmounts `json:"shares"`
}

// SettlementCreate is a new settlement.
type SettlementCreate struct {
	FromUserID    string        `json:"from_user_id"`
	ToUserID      string        `json:"to_user_id"`
	Amount        float64       `json:"amount" exclusiveMinimum:"0"`
	FromAccountID string        `json:"from_account_id"`
	ToAccountID   string        `json:"to_account_id"`
	Date          *dateTimeText `json:"date,omitempty"`
}

// Settlement is a payment between parents.
type Settlement struct {
	ID         string  `json:"id"`
	FromUserID string  `json:"from_user_id"`
	ToUserID   string  `json:"to_user_id"`
	Amount     float64 `json:"amount"`
	Date       string  `json:"date" format:"date-time"`
}

// OverviewItem is a common cost of a month.
type OverviewItem struct {
	Kind    string        `json:"kind" enum:"planned,asset"`
	ID      string        `json:"id"`
	Name    string        `json:"name"`
	Monthly float64       `json:"monthly"`
	Shares  personAmounts `json:"shares"`
}

// Overview is the common costs of a month and each parent's total.
type Overview struct {
	Items  []OverviewItem `json:"items"`
	Totals personAmounts  `json:"totals"`
}

type settlementBody struct{ Body Settlement }

func settlementOf(s q.Settlement) Settlement {
	return Settlement{
		ID: s.ID, FromUserID: s.FromUserID.String, ToUserID: s.ToUserID.String,
		Amount: money.FromStored(s.Amount.Int64), Date: naiveTime(s.Date.V.Time),
	}
}

func (s *server) commonRoutes() {
	const settlements = "/api/v1/settlements"
	huma.Register(s.api, s.parentsOnly("common_balance", http.MethodGet, "/api/v1/common/balance"), s.commonBalance)
	huma.Register(s.api, s.parentsOnly("common_expenses", http.MethodGet, "/api/v1/common/expenses"), s.commonExpenses)
	lowest := 1.0
	s.describeParameter("/api/v1/common/expenses", "limit",
		&huma.Schema{Type: huma.TypeInteger, Format: "int64", Nullable: true, Minimum: &lowest})
	huma.Register(s.api, s.parentsOnly("common_overview", http.MethodGet, "/api/v1/common/overview"), s.commonOverview)
	huma.Register(s.api, s.parentsOnly("list_settlements", http.MethodGet, settlements), s.listSettlements)
	huma.Register(s.api, s.parentsOnly("create_settlement", http.MethodPost, settlements), s.createSettlement)
	huma.Register(s.api, s.parentsOnly("delete_settlement", http.MethodDelete, settlements+"/{settlement_id}"),
		s.deleteSettlement)
}

func (s *server) commonBalance(ctx context.Context, _ *struct{}) (*struct{ Body []Balance }, error) {
	out := &struct{ Body []Balance }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		net, err := common.Balances(ctx, tx)
		for _, a := range net {
			out.Body = append(out.Body, Balance{UserID: a.UserID, Amount: a.Amount})
		}
		return err
	})
	return out, err
}

// commonExpenses lists the shared expenses, newest first; the Common tab asks only for the newest.
func (s *server) commonExpenses(ctx context.Context, in *struct {
	Limit string `query:"limit"`
	rawQuery
}) (*struct{ Body []SharedExpense }, error) {
	limit, err := in.integer("limit", common.NoLimit)
	if err != nil {
		return nil, err
	}
	if _, sent := in.last("limit"); sent && limit < 1 {
		return nil, queryRefused("limit", "Input should be greater than or equal to 1")
	}
	out := &struct{ Body []SharedExpense }{}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		found, err := common.Expenses(ctx, tx, int(limit))
		for _, e := range found {
			out.Body = append(out.Body, SharedExpense{
				TransactionID: e.TransactionID, Date: naiveTime(e.Date), Description: pointer(e.Description),
				Amount: e.Amount, PayerID: e.PayerID, SplitName: pointer(e.SplitName), Shares: personAmounts{e.Shares},
			})
		}
		return err
	})
	return out, err
}

func (s *server) commonOverview(ctx context.Context, _ *struct{}) (*struct{ Body Overview }, error) {
	out := &struct{ Body Overview }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		items, totals, err := common.Overview(ctx, tx, swisstime.Today(s.Now()))
		out.Body.Totals = personAmounts{totals}
		for _, i := range items {
			out.Body.Items = append(out.Body.Items, OverviewItem{
				Kind: i.Kind, ID: i.ID, Name: i.Name, Monthly: i.Monthly, Shares: personAmounts{i.Shares},
			})
		}
		return err
	})
	return out, err
}

func (s *server) listSettlements(ctx context.Context, _ *struct{}) (*struct{ Body []Settlement }, error) {
	rows, err := q.New(s.DB).SettlementsByDate(ctx)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []Settlement }{}
	for _, row := range rows {
		out.Body = append(out.Body, settlementOf(row))
	}
	return out, nil
}

func (s *server) createSettlement(ctx context.Context, in *struct{ Body SettlementCreate }) (*settlementBody, error) {
	body := in.Body
	out := &settlementBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		settled, err := common.Settle(ctx, tx, common.SettleIn{
			FromUserID: body.FromUserID, ToUserID: body.ToUserID, Amount: body.Amount,
			FromAccountID: body.FromAccountID, ToAccountID: body.ToAccountID, Date: body.Date.time(),
		})
		if err != nil {
			return err
		}
		out.Body = settlementOf(settled)
		return nil
	})
	return out, err
}

func (s *server) deleteSettlement(ctx context.Context, in *struct {
	SettlementID string `path:"settlement_id"`
}) (*settlementBody, error) {
	out := &settlementBody{}
	var files []string
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		settled, gone, err := common.Unsettle(ctx, tx, in.SettlementID)
		if err != nil {
			return err
		}
		files, out.Body = gone, settlementOf(settled)
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.removeFiles(files)
	return out, nil
}
