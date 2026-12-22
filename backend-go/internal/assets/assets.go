// Package assets is assets.py and assets_api.py's writes: investments, what one costs per month and year, its
// replacement, and who carries it. Parents only, which the routes see to. The functions run in the caller's
// transaction; today is the Swiss day.
package assets

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// The kinds.
const (
	Purchased = "PURCHASE"
	Leased    = "LEASE"
)

// View is an investment with what is calculated from it.
type View struct {
	Asset  q.Asset
	TagIDs []string
	finance.Stats
	// Shares is each person's part of the monthly load.
	Shares finance.Amounts
	// Purchase is the booking that bought it; nil: price and date are estimates.
	Purchase *Purchase
}

// Purchase is the booking that bought an investment.
type Purchase struct {
	TransactionID string
	Amount        float64
	Date          stored.Date
	Attachments   []q.Attachment
}

func francs(n sql.NullInt64) float64 { return money.FromStored(n.Int64) }

// lease is Asset.lease: nil for what was bought.
func lease(a q.Asset) *finance.Lease {
	if a.Kind != Leased || !a.LeaseRate.Valid || a.LeaseMonths.Int64 == 0 {
		return nil
	}
	return &finance.Lease{Rate: francs(a.LeaseRate), Months: int(a.LeaseMonths.Int64), Final: francs(a.LeaseFinal)}
}

// Out is asset_out. An investment without price, date or lifespan, or one whose replacement is after the year 9999, is
// a fault, as in Python.
func Out(ctx context.Context, tx *q.Queries, a q.Asset, today stored.Date) (View, error) {
	view := View{Asset: a, Shares: finance.Amounts{}}
	if !a.Price.Valid || !a.PurchaseDate.Valid || !a.LifespanYears.Valid {
		return view, errors.New("an investment without price, date or lifespan")
	}
	linked, err := tx.TransactionsOfAsset(ctx, sql.NullString{String: a.ID, Valid: true})
	if err != nil {
		return view, err
	}
	// The purchase is in the price already
	var followUps []float64
	var purchase *q.Transaction
	for _, t := range linked {
		switch {
		case !t.AssetPurchase:
			followUps = append(followUps, amounts.Cost(francs(t.Amount)))
		case purchase == nil:
			purchase = &t
		}
	}
	// An archived investment is seen as on the day it left: age and cost per year stop there
	day := today
	if a.ArchivedOn.Valid {
		day = a.ArchivedOn.V
	}
	view.Stats = finance.AssetStats(
		francs(a.Price), a.PurchaseDate.V, int(a.LifespanYears.Int64), money.Sum(followUps...), day, lease(a))
	if view.ReplacementDue.Year() > 9999 || view.LeaseEnd != nil && view.LeaseEnd.Year() > 9999 {
		return view, errors.New("an investment replaced after the year 9999")
	}
	if a.ArchivedOn.Valid {
		view.MonthlySetAside, view.MonthlyRate, view.MonthlyLoad, view.IsDue = 0, 0, 0, false
	} else {
		view.Shares, err = ownership.MonthlyShares(ctx, tx, view.MonthlyLoad, a.OwnerID.String, a.SplitID.String)
		if err != nil {
			return view, err
		}
	}
	if view.TagIDs, err = tx.TagsOfAsset(ctx, a.ID); err != nil {
		return view, err
	}
	if purchase != nil {
		if !purchase.Date.Valid {
			return view, errors.New("a booking without a date")
		}
		files, err := tx.AttachmentsOfTransactions(ctx, []sql.NullString{{String: purchase.ID, Valid: true}})
		if err != nil {
			return view, err
		}
		view.Purchase = &Purchase{
			TransactionID: purchase.ID, Amount: max(francs(purchase.Amount), -francs(purchase.Amount)),
			Date: swisstime.Day(purchase.Date.V.Time), Attachments: files,
		}
	}
	return view, nil
}

// Get is get_asset: the investment if me may see (with write: change) it, else 404.
func Get(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (q.Asset, error) {
	notFound := messages.Error(ctx, http.StatusNotFound, "investment_not_found", nil)
	asset, err := tx.AssetByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Asset{}, notFound
	}
	if err != nil {
		return q.Asset{}, err
	}
	ok, err := ownership.Visible(ctx, tx, me, asset.OwnerID.String, asset.SplitID.String, write)
	if err == nil && !ok {
		err = notFound
	}
	return asset, err
}

// Plan is what the investment needs each month (finance.asset_plan). One without price, date or lifespan is a fault.
func Plan(a q.Asset, today stored.Date) (finance.Plan, error) {
	if !a.Price.Valid || !a.PurchaseDate.Valid || !a.LifespanYears.Valid {
		return finance.Plan{}, errors.New("an investment without price, date or lifespan")
	}
	return finance.AssetPlan(francs(a.Price), a.PurchaseDate.V, int(a.LifespanYears.Int64), today, lease(a)), nil
}

// Share is the person's part of an amount divided by these percentages.
func Share(amount float64, shares finance.Shares, userID string) float64 {
	return finance.SplitAmount(amount, shares).Of(userID)
}

// CommonItem is a common cost of a month, with each parent's part.
type CommonItem struct {
	ID      string
	Name    string
	Monthly float64
	Shares  finance.Amounts
}

// CommonItems is common_asset_items: what the common investments that are still there need a month.
func CommonItems(ctx context.Context, tx *q.Queries, today stored.Date) ([]CommonItem, error) {
	rows, err := tx.CommonAssets(ctx)
	if err != nil {
		return nil, err
	}
	out := []CommonItem{}
	for _, a := range rows {
		plan, err := Plan(a, today)
		if err != nil {
			return nil, err
		}
		shares, err := ownership.MonthlyShares(ctx, tx, plan.MonthlyLoad, "", a.SplitID.String)
		if err != nil {
			return nil, err
		}
		out = append(out, CommonItem{a.ID, a.Name.String, plan.MonthlyLoad, shares})
	}
	return out, nil
}

// In is an investment as sent (schemas.AssetIn), its name stripped. A lease's price is the down payment, its purchase
// date the lease start.
type In struct {
	Name          string
	Price         float64
	PurchaseDate  stored.Date
	LifespanYears int
	OwnerID       *string
	SplitID       *string
	Notes         *string
	TagIDs        []string
	Kind          string
	LeaseRate     *float64
	LeaseMonths   *int
	LeaseFinal    *float64
}

func deref(value *string) string { return db.Null(value).String }

func storedAmount(value *float64) (sql.NullInt64, error) {
	if value == nil {
		return sql.NullInt64{}, nil
	}
	cents, err := reconcile.Cents(*value)
	return sql.NullInt64{Int64: cents, Valid: true}, err
}

// row checks the values (owner, tags, lease, in this order) and puts them on the row; it returns the tags.
func row(ctx context.Context, tx *q.Queries, me *auth.User, in In, a *q.Asset) ([]q.Tag, error) {
	if err := ownership.CheckOwner(ctx, tx, me, deref(in.OwnerID), deref(in.SplitID)); err != nil {
		return nil, err
	}
	tags, err := ownership.CheckTags(ctx, tx, in.TagIDs)
	if err != nil {
		return nil, err
	}
	// A lease has a rate and a term, shorter than the time the car is kept; a purchase keeps no lease values
	switch {
	case in.Kind == Purchased:
		in.LeaseRate, in.LeaseMonths, in.LeaseFinal = nil, nil, nil
	case in.LeaseRate == nil || in.LeaseMonths == nil || *in.LeaseMonths == 0 || *in.LeaseMonths >= in.LifespanYears*12:
		return nil, messages.Error(ctx, http.StatusBadRequest, "lease_incomplete", nil)
	}
	price := money.Cents(in.Price)
	if a.Price, err = storedAmount(&price); err != nil {
		return nil, err
	}
	if a.LeaseRate, err = storedAmount(in.LeaseRate); err != nil {
		return nil, err
	}
	if a.LeaseFinal, err = storedAmount(in.LeaseFinal); err != nil {
		return nil, err
	}
	a.LeaseMonths = sql.NullInt64{}
	if in.LeaseMonths != nil {
		a.LeaseMonths = sql.NullInt64{Int64: int64(*in.LeaseMonths), Valid: true}
	}
	a.Name = sql.NullString{String: in.Name, Valid: true}
	a.PurchaseDate = stored.NullDate{V: in.PurchaseDate, Valid: true}
	a.LifespanYears = sql.NullInt64{Int64: int64(in.LifespanYears), Valid: true}
	a.OwnerID, a.SplitID, a.Notes, a.Kind = db.Null(in.OwnerID), db.Null(in.SplitID), db.Null(in.Notes), in.Kind
	return tags, nil
}

func setTags(ctx context.Context, tx *q.Queries, id string, tags []q.Tag) error {
	if err := tx.DeleteAssetTags(ctx, id); err != nil {
		return err
	}
	for _, tag := range tags {
		if err := tx.InsertAssetTag(ctx, q.InsertAssetTagParams{AssetID: id, TagID: tag.ID}); err != nil {
			return err
		}
	}
	return nil
}

// Create writes a new investment and returns its row as stored.
func Create(ctx context.Context, tx *q.Queries, me *auth.User, in In) (q.Asset, error) {
	a := q.Asset{ID: db.NewID()}
	tags, err := row(ctx, tx, me, in, &a)
	if err != nil {
		return a, err
	}
	if err := tx.InsertAsset(ctx, q.InsertAssetParams(a)); err != nil {
		return a, err
	}
	if err := setTags(ctx, tx, a.ID, tags); err != nil {
		return a, err
	}
	return tx.AssetByID(ctx, a.ID)
}

// Update changes every value but the archive day, and returns the row as stored.
func Update(ctx context.Context, tx *q.Queries, me *auth.User, id string, in In) (q.Asset, error) {
	a, err := Get(ctx, tx, me, id, true)
	if err != nil {
		return a, err
	}
	tags, err := row(ctx, tx, me, in, &a)
	if err != nil {
		return a, err
	}
	err = tx.UpdateAsset(ctx, q.UpdateAssetParams{
		Name: a.Name, Price: a.Price, PurchaseDate: a.PurchaseDate, LifespanYears: a.LifespanYears, OwnerID: a.OwnerID,
		SplitID: a.SplitID, Notes: a.Notes, ArchivedOn: a.ArchivedOn, Kind: a.Kind, LeaseRate: a.LeaseRate,
		LeaseMonths: a.LeaseMonths, LeaseFinal: a.LeaseFinal, ID: a.ID,
	})
	if err != nil {
		return a, err
	}
	if err := setTags(ctx, tx, a.ID, tags); err != nil {
		return a, err
	}
	return tx.AssetByID(ctx, a.ID)
}

// Archive sets the day the investment left (sold, scrapped), not before it was bought and not in the future; nil brings
// it back. It returns the row as stored.
func Archive(ctx context.Context, tx *q.Queries, me *auth.User, id string, day *stored.Date, today stored.Date) (q.Asset, error) {
	a, err := Get(ctx, tx, me, id, true)
	if err != nil {
		return a, err
	}
	a.ArchivedOn = stored.NullDate{}
	if day != nil {
		if !a.PurchaseDate.Valid {
			return a, errors.New("an investment without a date")
		}
		if day.Before(a.PurchaseDate.V.Time) || day.After(today.Time) {
			return a, messages.Error(ctx, http.StatusBadRequest, "archive_date_invalid", nil)
		}
		a.ArchivedOn = stored.NullDate{V: *day, Valid: true}
	}
	return a, tx.SetAssetArchived(ctx, q.SetAssetArchivedParams{ArchivedOn: a.ArchivedOn, ID: a.ID})
}
