// Package reports is reports.py and budgets_api.py: budgets' spending and the Analytics numbers, calculated on the server
// in Swiss time. A scope is one person's money: their accounts only. Transfers never count; income and expenses follow
// the category type. The functions run in the caller's transaction; today is the Swiss day.
package reports

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// Line is what counts: a plain booking, or one item of a receipt. Amount above 0 is a cost or an income; a discount item
// is negative and lowers its category.
type Line struct {
	Date     stored.NullTime
	Amount   float64
	Type     string
	Category q.Category
	// PersonID and MemberID are "" for nobody.
	PersonID, MemberID string
	// TagIDs has each tag once: the item's, and those of the investment the booking is linked to.
	TagIDs []string
}

type booking struct {
	transaction q.Transaction
	category    q.Category
}

func bookings(ctx context.Context, tx *q.Queries, ownerID string, since, until *stored.Date) ([]booking, error) {
	owner := sql.NullString{String: ownerID, Valid: true}
	var out []booking
	if since == nil && until == nil {
		rows, err := tx.ReportBookings(ctx, owner)
		for _, r := range rows {
			out = append(out, booking{r.Transaction, r.Category})
		}
		return out, err
	}
	// The ends of Python's dates, for a range with one end only
	first, after := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	if since != nil {
		first = swisstime.Start(*since)
	}
	if until != nil {
		after = swisstime.Start(*until)
	}
	moment := func(t time.Time) stored.NullTime { return stored.NullTime{V: stored.Time{Time: t}, Valid: true} }
	rows, err := tx.ReportBookingsBetween(ctx, q.ReportBookingsBetweenParams{
		Owner: owner, Since: moment(first), Before: moment(after),
	})
	for _, r := range rows {
		out = append(out, booking{r.Transaction, r.Category})
	}
	return out, err
}

// Lines are the owner's incomes and expenses (no transfers) from a Swiss day on and before another (until, not included):
// one line per plain booking, one per item. nil: no end on that side.
func Lines(ctx context.Context, tx *q.Queries, ownerID string, since, until *stored.Date) ([]Line, error) {
	found, err := bookings(ctx, tx, ownerID, since, until)
	if err != nil {
		return nil, err
	}
	// A booking linked to an investment counts under each of its tags (the purchase and its follow-up costs)
	links, err := tx.AllAssetTags(ctx)
	if err != nil {
		return nil, err
	}
	assetTags := map[string][]string{}
	for _, l := range links {
		assetTags[l.AssetID] = append(assetTags[l.AssetID], l.TagID)
	}
	items, itemTags, err := itemsOf(ctx, tx, found)
	if err != nil {
		return nil, err
	}
	rows, err := tx.Categories(ctx)
	if err != nil {
		return nil, err
	}
	categories := map[string]q.Category{}
	for _, c := range rows {
		categories[c.ID] = c
	}
	out := []Line{}
	for _, b := range found {
		t := b.transaction
		var viaAsset []string
		if t.AssetID.Valid {
			viaAsset = assetTags[t.AssetID.String]
		}
		if len(items[t.ID]) == 0 {
			amount := money.FromStored(t.Amount.Int64)
			// An expense costs -amount (a refund is negative and lowers it); income is positive as stored
			if b.category.Type.String == amounts.Expense {
				amount = amounts.Cost(amount)
			}
			out = append(out, Line{
				Date: t.Date, Amount: amount, Type: b.category.Type.String, Category: b.category,
				MemberID: t.MemberID.String, TagIDs: viaAsset,
			})
			continue
		}
		for _, item := range items[t.ID] {
			category, ok := categories[item.CategoryID]
			if !ok {
				return nil, errors.New("an item without a category")
			}
			tags := slices.Clone(itemTags[item.ID])
			for _, id := range viaAsset {
				if !slices.Contains(tags, id) {
					tags = append(tags, id)
				}
			}
			out = append(out, Line{
				Date: t.Date, Amount: money.FromStored(item.Amount), Type: category.Type.String, Category: category,
				PersonID: item.PersonID.String, TagIDs: tags,
			})
		}
	}
	return out, nil
}

// itemsOf are the bookings' receipt items by booking, in their order, and their tags by item, by name.
func itemsOf(ctx context.Context, tx *q.Queries, found []booking) (map[string][]q.TransactionItem, map[string][]string, error) {
	items, tags := map[string][]q.TransactionItem{}, map[string][]string{}
	ids := make([]string, len(found))
	for i, b := range found {
		ids[i] = b.transaction.ID
	}
	for part := range slices.Chunk(ids, db.Chunk) {
		rows, err := tx.ItemsOfTransactions(ctx, part)
		if err != nil {
			return nil, nil, err
		}
		for _, item := range rows {
			items[item.TransactionID] = append(items[item.TransactionID], item)
		}
		links, err := tx.ItemTagsOfTransactions(ctx, part)
		if err != nil {
			return nil, nil, err
		}
		for _, l := range links {
			tags[l.ItemID] = append(tags[l.ItemID], l.TagID)
		}
	}
	return items, tags, nil
}
