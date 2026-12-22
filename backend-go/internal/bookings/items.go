package bookings

// items.py: a receipt's lines.

import (
	"context"
	"database/sql"
	"errors"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// Item is one line of a receipt, its name stripped (schemas.ItemIn).
type Item struct {
	Name       string
	Amount     float64
	CategoryID string
	PersonID   *string
	TagIDs     []string
}

// Applied is a receipt's items, checked and ready to be written.
type Applied struct {
	items []q.InsertItemParams
	tags  [][]string // per item
}

// ApplyItems checks the items and puts them on the booking: it sets amount, category (the largest item total, on a tie
// the one that comes first on the receipt) and no member; Applied.Write replaces the items it had.
func ApplyItems(ctx context.Context, tx *q.Queries, me *auth.User, t *q.Transaction, items []Item) (Applied, error) {
	var out Applied
	rows, err := tx.Tags(ctx)
	if err != nil {
		return out, err
	}
	tags := map[string]bool{}
	for _, tag := range rows {
		tags[tag.ID] = true
	}
	for _, item := range items {
		found, ok, err := category(ctx, tx, item.CategoryID)
		if err != nil {
			return out, err
		}
		if !ok || found.Type.String != amounts.Expense {
			return out, bad(ctx, "items_need_expense_category")
		}
		for _, id := range item.TagIDs {
			if !tags[id] {
				return out, bad(ctx, "item_tag_not_found")
			}
		}
		if item.PersonID != nil && *item.PersonID != "" {
			row, err := tx.UserByID(ctx, *item.PersonID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return out, err
			}
			if err != nil || row.IsActive.Valid && !row.IsActive.Bool || !privacy.CanList(me, auth.FromRow(row)) {
				return out, bad(ctx, "item_person_not_found")
			}
		}
	}
	values := make([]float64, len(items))
	for i, item := range items {
		values[i] = money.Cents(item.Amount)
	}
	total := money.Cents(money.Sum(values...))
	if total <= 0 {
		return out, bad(ctx, "items_sum_positive")
	}

	perCategory := map[string]float64{}
	order := []string{} // the categories as they first appear
	for i, item := range items {
		if _, seen := perCategory[item.CategoryID]; !seen {
			order = append(order, item.CategoryID)
		}
		perCategory[item.CategoryID] += values[i]
	}
	main := order[0]
	for _, id := range order[1:] {
		if perCategory[id] > perCategory[main] {
			main = id
		}
	}

	for position, item := range items {
		cents, err := reconcile.Cents(values[position])
		if err != nil {
			return out, err
		}
		out.items = append(out.items, q.InsertItemParams{
			ID: db.NewID(), TransactionID: t.ID, Position: int64(position), Name: item.Name, Amount: cents,
			CategoryID: item.CategoryID, PersonID: null(item.PersonID),
		})
		seen := map[string]bool{}
		linked := []string{}
		for _, id := range item.TagIDs {
			if !seen[id] {
				seen[id] = true
				linked = append(linked, id)
			}
		}
		out.tags = append(out.tags, linked)
	}
	if t.Amount, err = storedAmount(-total); err != nil {
		return out, err
	}
	t.CategoryID = sql.NullString{String: main, Valid: true}
	// The person sits on the items
	t.MemberID = sql.NullString{}
	return out, nil
}

// Write replaces the booking's items. The booking must be there.
func (a Applied) Write(ctx context.Context, tx *q.Queries, transactionID string) error {
	if err := tx.DeleteItems(ctx, transactionID); err != nil {
		return err
	}
	for i, item := range a.items {
		if err := tx.InsertItem(ctx, item); err != nil {
			return err
		}
		for _, tag := range a.tags[i] {
			if err := tx.InsertItemTag(ctx, q.InsertItemTagParams{ItemID: item.ID, TagID: tag}); err != nil {
				return err
			}
		}
	}
	return nil
}
