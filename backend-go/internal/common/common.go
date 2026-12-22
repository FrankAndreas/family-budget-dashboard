// Package common is common_budget.py, the common budget's part of splits_api.py and common_api.py's overview: shared
// expenses (booked with a split's percents), settlements between parents and what the common costs need a month.
// Parents only, which the routes see to. The functions run in the caller's transaction.
package common

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/assets"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

// NoLimit asks for every shared expense.
const NoLimit = -1

// SharedTransactions are every shared expense (or the newest limit) with its payer, newest first.
func SharedTransactions(ctx context.Context, tx *q.Queries, limit int) ([]q.SharedTransactionsRow, error) {
	return tx.SharedTransactions(ctx, int64(limit))
}

// cost is what a shared booking cost: a shared refund (negative) lowers what the others owe.
func cost(t q.Transaction) float64 { return amounts.Cost(money.FromStored(t.Amount.Int64)) }

// Balances is the net position per parent: the payers and sharers as they come, then the other active parents at 0.
func Balances(ctx context.Context, tx *q.Queries) (finance.Amounts, error) {
	shared, err := SharedTransactions(ctx, tx, NoLimit)
	if err != nil {
		return nil, err
	}
	expenses := make([]finance.Expense, len(shared))
	for i, row := range shared {
		expenses[i] = finance.Expense{
			PayerID: row.PayerID.String, Amount: cost(row.Transaction), Shares: row.Transaction.SplitShares.V,
		}
	}
	rows, err := tx.Settlements(ctx)
	if err != nil {
		return nil, err
	}
	settlements := make([]finance.Settlement, len(rows))
	for i, s := range rows {
		settlements[i] = finance.Settlement{
			FromID: s.FromUserID.String, ToID: s.ToUserID.String, Amount: money.FromStored(s.Amount.Int64),
		}
	}
	net := finance.Balances(expenses, settlements)
	parents, err := privacy.ActiveParents(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, p := range parents {
		if !slices.ContainsFunc(net, func(a finance.Amount) bool { return a.UserID == p.ID }) {
			net = append(net, finance.Amount{UserID: p.ID})
		}
	}
	return net, nil
}

// Expense is a shared expense as the Common tab lists it.
type Expense struct {
	TransactionID string
	Date          time.Time
	Description   sql.NullString
	Amount        float64
	PayerID       string
	// SplitName is NULL once the split is deleted.
	SplitName sql.NullString
	Shares    finance.Amounts
}

// Expenses are the newest limit shared expenses, or all (NoLimit).
func Expenses(ctx context.Context, tx *q.Queries, limit int) ([]Expense, error) {
	splits, err := tx.Splits(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]sql.NullString{}
	for _, s := range splits {
		names[s.ID] = s.Name
	}
	rows, err := SharedTransactions(ctx, tx, limit)
	if err != nil {
		return nil, err
	}
	out := []Expense{}
	for _, row := range rows {
		t := row.Transaction
		if !t.Date.Valid {
			return nil, errors.New("a booking without a date")
		}
		out = append(out, Expense{
			TransactionID: t.ID, Date: t.Date.V.Time, Description: t.Description, Amount: cost(t),
			PayerID: row.PayerID.String, SplitName: names[t.SplitID.String],
			Shares: finance.SplitAmount(cost(t), t.SplitShares.V),
		})
	}
	return out, nil
}

// SettleIn is a new settlement (schemas.SettlementCreate).
type SettleIn struct {
	FromUserID, ToUserID       string
	Amount                     float64
	FromAccountID, ToAccountID string
	Date                       *time.Time // nil: now
}

// Settle books that one parent paid another: a transfer on each one's account, and the settlement that holds them.
func Settle(ctx context.Context, tx *q.Queries, in SettleIn) (q.Settlement, error) {
	bad := func(key string) error { return messages.Error(ctx, http.StatusBadRequest, key, nil) }
	none := q.Settlement{}
	ids, err := tx.ParentIDs(ctx)
	if err != nil {
		return none, err
	}
	if in.FromUserID == in.ToUserID || !slices.Contains(ids, in.FromUserID) || !slices.Contains(ids, in.ToUserID) {
		return none, bad("settle_two_parents")
	}
	for _, side := range [][2]string{{in.FromAccountID, in.FromUserID}, {in.ToAccountID, in.ToUserID}} {
		account, user := side[0], side[1]
		row, err := tx.AccountByID(ctx, account)
		if errors.Is(err, sql.ErrNoRows) || err == nil && row.UserID.String != user {
			return none, bad("settle_pick_accounts")
		}
		if err != nil {
			return none, err
		}
	}
	category, err := seed.SystemCategory(ctx, tx, seed.SettleUp)
	if err != nil {
		return none, err
	}
	cents, err := reconcile.Cents(money.Cents(in.Amount))
	if err != nil {
		return none, err
	}
	at := time.Now()
	if in.Date != nil {
		at = *in.Date
	}
	at = amounts.ToNaiveUTC(at)
	if at.Year() < 1 || at.Year() > 9999 {
		return none, errors.New("a date outside the years 1 to 9999")
	}
	when := stored.NullTime{V: stored.Time{Time: at}, Valid: true}
	text := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	book := func(account string, amount int64) (string, error) {
		id := db.NewID()
		return id, tx.InsertSettlementBooking(ctx, q.InsertSettlementBookingParams{
			ID: id, AccountID: text(account), CategoryID: text(category.ID),
			Amount: sql.NullInt64{Int64: amount, Valid: true}, Date: when,
			Description: text(messages.Text(i18n.Of(ctx), "settle_up_description", nil)),
		})
	}
	paid, err := book(in.FromAccountID, -cents)
	if err != nil {
		return none, err
	}
	received, err := book(in.ToAccountID, cents)
	if err != nil {
		return none, err
	}
	settlement := q.Settlement{
		ID: db.NewID(), FromUserID: text(in.FromUserID), ToUserID: text(in.ToUserID),
		Amount: sql.NullInt64{Int64: cents, Valid: true}, Date: when, FromTransactionID: text(paid),
		ToTransactionID: text(received),
	}
	return settlement, tx.InsertSettlement(ctx, q.InsertSettlementParams(settlement))
}

// Unsettle deletes the settlement and its two bookings; removeAfterCommit are the files of those.
func Unsettle(ctx context.Context, tx *q.Queries, id string) (s q.Settlement, removeAfterCommit []string, err error) {
	s, err = tx.SettlementByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil, messages.Error(ctx, http.StatusNotFound, "settlement_not_found", nil)
	}
	if err != nil {
		return s, nil, err
	}
	// The record points to its two bookings, so it goes first
	if err := tx.DeleteSettlement(ctx, id); err != nil {
		return s, nil, err
	}
	for _, booking := range []sql.NullString{s.FromTransactionID, s.ToTransactionID} {
		files, err := tx.AttachmentsOfTransactions(ctx, []sql.NullString{booking})
		if err != nil {
			return s, nil, err
		}
		for _, f := range files {
			removeAfterCommit = append(removeAfterCommit, f.ID)
		}
		if err := tx.DeleteTransaction(ctx, booking.String); err != nil {
			return s, nil, err
		}
	}
	return s, removeAfterCommit, nil
}

// Item is a common cost of a month: a planned cost or an investment.
type Item struct {
	Kind string
	assets.CommonItem
}

// Overview is what the common planned costs and investments need a month, and each parent's total.
func Overview(ctx context.Context, tx *q.Queries, today stored.Date) (items []Item, totals finance.Amounts, err error) {
	costs, err := tx.CommonPlannedCosts(ctx)
	if err != nil {
		return nil, nil, err
	}
	items = []Item{}
	for _, c := range costs {
		monthly := finance.MonthlyEquivalent(money.FromStored(c.Amount.Int64), c.Frequency.String)
		shares, err := ownership.MonthlyShares(ctx, tx, monthly, "", c.SplitID.String)
		if err != nil {
			return nil, nil, err
		}
		items = append(items, Item{ownership.KindPlanned, assets.CommonItem{
			ID: c.ID, Name: c.Name.String, Monthly: monthly, Shares: shares,
		}})
	}
	invested, err := assets.CommonItems(ctx, tx, today)
	if err != nil {
		return nil, nil, err
	}
	for _, i := range invested {
		items = append(items, Item{ownership.KindAsset, i})
	}
	totals = finance.Amounts{}
	for _, item := range items {
		for _, share := range item.Shares {
			i := slices.IndexFunc(totals, func(a finance.Amount) bool { return a.UserID == share.UserID })
			if i < 0 {
				i = len(totals)
				totals = append(totals, finance.Amount{UserID: share.UserID})
			}
			totals[i].Amount = money.Cents(totals[i].Amount + share.Amount)
		}
	}
	return items, totals, nil
}
