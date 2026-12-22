package api

// assets_api.py: investments. Parents only.

import (
	"context"
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/assets"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// AssetIn is an investment as sent. A lease: price is the down payment, purchase_date the lease start.
type AssetIn struct {
	Name          splitName         `json:"name"`
	Price         positiveAmount    `json:"price" exclusiveMinimum:"0"`
	PurchaseDate  dayText           `json:"purchase_date"`
	LifespanYears int               `json:"lifespan_years" minimum:"1" maximum:"100"`
	OwnerID       *string           `json:"owner_id,omitempty" nullable:"true"`
	SplitID       *string           `json:"split_id,omitempty" nullable:"true"`
	Notes         *string           `json:"notes,omitempty" nullable:"true"`
	TagIDs        nonNull[[]string] `json:"tag_ids,omitempty"`
	Kind          assetKind         `json:"kind,omitempty" enum:"PURCHASE,LEASE" default:"PURCHASE"`
	LeaseRate     *float64          `json:"lease_rate,omitempty" nullable:"true" minimum:"0"`
	LeaseMonths   *int              `json:"lease_months,omitempty" nullable:"true" minimum:"1" maximum:"240"`
	LeaseFinal    *float64          `json:"lease_final,omitempty" nullable:"true" minimum:"0"`
}

// assetKind is how an investment was got; not sent is bought, and it may not be null.
type assetKind string

// UnmarshalJSON implements json.Unmarshaler.
func (k *assetKind) UnmarshalJSON(raw []byte) error {
	var kind nonNull[string]
	err := kind.UnmarshalJSON(raw)
	*k = assetKind(kind.V)
	return err
}

func (a AssetIn) in() assets.In {
	kind := string(a.Kind)
	if kind == "" {
		kind = assets.Purchased
	}
	return assets.In{
		Name: string(a.Name), Price: float64(a.Price), PurchaseDate: a.PurchaseDate.Date, LifespanYears: a.LifespanYears,
		OwnerID: a.OwnerID, SplitID: a.SplitID, Notes: a.Notes, TagIDs: a.TagIDs.V, Kind: kind,
		LeaseRate: a.LeaseRate, LeaseMonths: a.LeaseMonths, LeaseFinal: a.LeaseFinal,
	}
}

// AssetArchive is the day an investment left.
type AssetArchive struct {
	ArchivedOn dayText `json:"archived_on"`
}

// AssetPurchase is the booking that bought an investment.
type AssetPurchase struct {
	TransactionID string          `json:"transaction_id"`
	Amount        float64         `json:"amount"`
	Date          string          `json:"date" format:"date"`
	Attachments   []AttachmentOut `json:"attachments"`
}

// Asset is schemas.Asset: an investment as answered.
type Asset struct {
	Name          string   `json:"name"`
	Price         float64  `json:"price"`
	PurchaseDate  string   `json:"purchase_date" format:"date"`
	LifespanYears int      `json:"lifespan_years"`
	OwnerID       *string  `json:"owner_id" nullable:"true"`
	SplitID       *string  `json:"split_id" nullable:"true"`
	Notes         *string  `json:"notes" nullable:"true"`
	TagIDs        []string `json:"tag_ids"`
	Kind          string   `json:"kind" enum:"PURCHASE,LEASE"`
	LeaseRate     *float64 `json:"lease_rate" nullable:"true"`
	LeaseMonths   *int64   `json:"lease_months" nullable:"true"`
	LeaseFinal    *float64 `json:"lease_final" nullable:"true"`
	ID            string   `json:"id"`
	ArchivedOn    *string  `json:"archived_on" format:"date" nullable:"true"`
	// The booking that bought it; none: price and date are estimates
	Purchase *AssetPurchase `json:"purchase"`
	AgeYears float64        `json:"age_years"`
	// Purchase date in the future: not bought yet
	Planned         bool    `json:"planned"`
	ReplacementDue  string  `json:"replacement_due" format:"date"`
	IsDue           bool    `json:"is_due"`
	MonthlySetAside float64 `json:"monthly_set_aside"`
	// A lease's rate while it runs; the load is both together (what the Common tab divides)
	MonthlyRate float64 `json:"monthly_rate"`
	MonthlyLoad float64 `json:"monthly_load"`
	LeaseEnd    *string `json:"lease_end" format:"date" nullable:"true"`
	TotalCost   float64 `json:"total_cost"`
	CostPerYear float64 `json:"cost_per_year"`
	// Monthly set-aside per person
	Shares personAmounts `json:"shares"`
}

// AssetDetail is an investment with its follow-up expenses.
type AssetDetail struct {
	Asset
	Expenses []TransactionOut `json:"expenses"`
}

type assetBody struct{ Body Asset }

const day = "2006-01-02"

func francsOrNull(n sql.NullInt64) *float64 {
	if !n.Valid {
		return nil
	}
	francs := money.FromStored(n.Int64)
	return &francs
}

func assetOf(v assets.View) Asset {
	a := v.Asset
	out := Asset{
		Name: a.Name.String, Price: money.FromStored(a.Price.Int64), PurchaseDate: a.PurchaseDate.V.Format(day),
		LifespanYears: int(a.LifespanYears.Int64), OwnerID: pointer(a.OwnerID), SplitID: pointer(a.SplitID),
		Notes: pointer(a.Notes), TagIDs: v.TagIDs, Kind: a.Kind, LeaseRate: francsOrNull(a.LeaseRate),
		LeaseFinal: francsOrNull(a.LeaseFinal), ID: a.ID, AgeYears: v.AgeYears, Planned: v.Planned,
		ReplacementDue: v.ReplacementDue.Format(day), IsDue: v.IsDue, MonthlySetAside: v.MonthlySetAside,
		MonthlyRate: v.MonthlyRate, MonthlyLoad: v.MonthlyLoad, TotalCost: v.TotalCost, CostPerYear: v.CostPerYear,
		Shares: personAmounts{v.Shares},
	}
	if a.LeaseMonths.Valid {
		out.LeaseMonths = &a.LeaseMonths.Int64
	}
	if a.ArchivedOn.Valid {
		archived := a.ArchivedOn.V.Format(day)
		out.ArchivedOn = &archived
	}
	if v.LeaseEnd != nil {
		end := v.LeaseEnd.Format(day)
		out.LeaseEnd = &end
	}
	if p := v.Purchase; p != nil {
		out.Purchase = &AssetPurchase{TransactionID: p.TransactionID, Amount: p.Amount, Date: p.Date.Format(day)}
		for _, f := range p.Attachments {
			out.Purchase.Attachments = append(out.Purchase.Attachments, attachmentOf(f))
		}
	}
	return out
}

func (s *server) assetRoutes() {
	const all, one, archive = "/api/v1/assets", "/api/v1/assets/{asset_id}", "/api/v1/assets/{asset_id}/archive"
	huma.Register(s.api, s.parentsOnly("list_assets", http.MethodGet, all), s.listAssets)
	huma.Register(s.api, s.parentsOnly("read_asset", http.MethodGet, one), s.readAsset)
	huma.Register(s.api, s.parentsOnly("create_asset", http.MethodPost, all), s.createAsset)
	huma.Register(s.api, s.parentsOnly("update_asset", http.MethodPut, one), s.updateAsset)
	huma.Register(s.api, s.parentsOnly("archive_asset", http.MethodPost, archive), s.archiveAsset)
	huma.Register(s.api, s.parentsOnly("restore_asset", http.MethodDelete, archive), s.restoreAsset)
	huma.Register(s.api, s.parentsOnly("delete_asset", http.MethodDelete, one), s.deleteAsset)
}

// listAssets lists the investments the person may see, the next to replace first.
func (s *server) listAssets(ctx context.Context, _ *struct{}) (*struct{ Body []Asset }, error) {
	me, today := auth.From(ctx), swisstime.Today(s.Now())
	out := &struct{ Body []Asset }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		rows, err := tx.Assets(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			ok, err := ownership.Visible(ctx, tx, me, row.OwnerID.String, row.SplitID.String, false)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			view, err := assets.Out(ctx, tx, row, today)
			if err != nil {
				return err
			}
			out.Body = append(out.Body, assetOf(view))
		}
		return nil
	})
	slices.SortStableFunc(out.Body, func(a, b Asset) int {
		return strings.Compare(a.ReplacementDue, b.ReplacementDue)
	})
	return out, err
}

func (s *server) readAsset(ctx context.Context, in *struct {
	AssetID string `path:"asset_id"`
}) (*struct{ Body AssetDetail }, error) {
	out := &struct{ Body AssetDetail }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		asset, err := assets.Get(ctx, tx, auth.From(ctx), in.AssetID, false)
		if err != nil {
			return err
		}
		view, err := assets.Out(ctx, tx, asset, swisstime.Today(s.Now()))
		if err != nil {
			return err
		}
		out.Body.Asset = assetOf(view)
		rows, err := tx.ExpensesOfAsset(ctx, nullString{String: asset.ID, Valid: true})
		if err != nil {
			return err
		}
		loaded, err := reconcile.Load(ctx, tx, rows)
		if err != nil {
			return err
		}
		out.Body.Expenses, err = transactionsOut(ctx, tx, loaded)
		return err
	})
	return out, err
}

// writtenAsset runs a change and answers the investment as it is then.
func (s *server) writtenAsset(
	ctx context.Context, change func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Asset, error),
) (*assetBody, error) {
	me, out := auth.From(ctx), &assetBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		asset, err := change(ctx, tx, me)
		if err != nil {
			return err
		}
		view, err := assets.Out(ctx, tx, asset, swisstime.Today(s.Now()))
		out.Body = assetOf(view)
		return err
	})
	return out, err
}

func (s *server) createAsset(ctx context.Context, in *struct{ Body AssetIn }) (*assetBody, error) {
	return s.writtenAsset(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Asset, error) {
		return assets.Create(ctx, tx, me, in.Body.in())
	})
}

func (s *server) updateAsset(ctx context.Context, in *struct {
	AssetID string `path:"asset_id"`
	Body    AssetIn
}) (*assetBody, error) {
	return s.writtenAsset(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Asset, error) {
		return assets.Update(ctx, tx, me, in.AssetID, in.Body.in())
	})
}

func (s *server) archiveAsset(ctx context.Context, in *struct {
	AssetID string `path:"asset_id"`
	Body    AssetArchive
}) (*assetBody, error) {
	return s.writtenAsset(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Asset, error) {
		return assets.Archive(ctx, tx, me, in.AssetID, &in.Body.ArchivedOn.Date, swisstime.Today(s.Now()))
	})
}

func (s *server) restoreAsset(ctx context.Context, in *struct {
	AssetID string `path:"asset_id"`
}) (*assetBody, error) {
	return s.writtenAsset(ctx, func(ctx context.Context, tx *q.Queries, me *auth.User) (q.Asset, error) {
		return assets.Archive(ctx, tx, me, in.AssetID, nil, swisstime.Today(s.Now()))
	})
}

func (s *server) deleteAsset(ctx context.Context, in *struct {
	AssetID string `path:"asset_id"`
}) (*deletedBody, error) {
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		asset, err := assets.Get(ctx, tx, auth.From(ctx), in.AssetID, true)
		if err != nil {
			return err
		}
		return ownership.UnlinkAndDeleteAsset(ctx, tx, asset.ID)
	})
	return deleted(in.AssetID), err
}
