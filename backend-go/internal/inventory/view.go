package inventory

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/assets"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// InventoryItem is a receipt item, in cents; its sign stays (negative is a discount or a deposit).
type InventoryItem struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	AmountCents int64  `json:"amount_cents"`
	PersonHubID *int64 `json:"person_hub_id" nullable:"true"`
}

// InventoryAttachment is a receipt file.
type InventoryAttachment struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
}

// InventoryTransaction is a booking as the inventory reads it, people by their hub id (it knows the hub, not this app's ids).
type InventoryTransaction struct {
	ID                string                `json:"id"`
	Date              string                `json:"date" format:"date"`
	Text              string                `json:"text"`
	AmountCents       int64                 `json:"amount_cents"`
	AccountOwnerHubID *int64                `json:"account_owner_hub_id" nullable:"true"`
	MemberHubID       *int64                `json:"member_hub_id" nullable:"true"`
	AssetID           *string               `json:"asset_id" nullable:"true"`
	Items             []InventoryItem       `json:"items"`
	Attachments       []InventoryAttachment `json:"attachments"`
}

// InventoryAsset is an investment as the inventory reads it.
type InventoryAsset struct {
	ID                    string  `json:"id"`
	Name                  string  `json:"name"`
	PriceCents            *int64  `json:"price_cents" nullable:"true"`
	PurchaseDate          *string `json:"purchase_date" format:"date" nullable:"true"`
	OwnerHubID            *int64  `json:"owner_hub_id" nullable:"true"`
	Common                bool    `json:"common"`
	PurchaseTransactionID *string `json:"purchase_transaction_id" nullable:"true"`
}

func hubID(ctx context.Context, tx *q.Queries, userID sql.NullString) (*int64, error) {
	if !userID.Valid {
		return nil, nil
	}
	row, err := tx.UserByID(ctx, userID.String)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !row.HubID.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row.HubID.Int64, nil
}

// readable is the booking if me may see it, else 404.
func readable(ctx context.Context, tx *q.Queries, me *auth.User, id string) (q.Transaction, error) {
	notFound := messages.Error(ctx, http.StatusNotFound, "transaction_not_found", nil)
	t, err := tx.TransactionByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return t, notFound
	}
	if err != nil {
		return t, err
	}
	ok, err := attachments.CanAccess(ctx, tx, me, t.ID, false)
	if err == nil && !ok {
		err = notFound
	}
	return t, err
}

// TransactionView is transaction_view.
func TransactionView(ctx context.Context, tx *q.Queries, me *auth.User, id string) (InventoryTransaction, error) {
	t, err := readable(ctx, tx, me, id)
	if err != nil {
		return InventoryTransaction{}, err
	}
	if !t.Date.Valid || !t.Amount.Valid {
		return InventoryTransaction{}, errors.New("a booking without a date or amount")
	}
	out := InventoryTransaction{
		ID: t.ID, Date: swisstime.Day(t.Date.V.Time).Format("2006-01-02"), Text: t.Description.String,
		AmountCents: max(t.Amount.Int64, -t.Amount.Int64), Items: []InventoryItem{}, Attachments: []InventoryAttachment{},
	}
	account, err := tx.AccountByID(ctx, t.AccountID.String)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if out.AccountOwnerHubID, err = hubID(ctx, tx, account.UserID); err != nil {
		return out, err
	}
	if out.MemberHubID, err = hubID(ctx, tx, t.MemberID); err != nil {
		return out, err
	}
	if t.AssetPurchase && t.AssetID.Valid {
		out.AssetID = &t.AssetID.String
	}
	items, err := tx.ItemsOfTransactions(ctx, []string{t.ID})
	if err != nil {
		return out, err
	}
	for _, i := range items {
		person, err := hubID(ctx, tx, i.PersonID)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, InventoryItem{i.ID, i.Name, i.Amount, person})
	}
	files, err := tx.AttachmentsOfTransactions(ctx, []sql.NullString{{String: t.ID, Valid: true}})
	for _, f := range files {
		out.Attachments = append(out.Attachments, InventoryAttachment{f.ID, f.Filename, f.ContentType})
	}
	return out, err
}

// purchaseOf is the booking that bought the investment, "" without one.
func purchaseOf(ctx context.Context, tx *q.Queries, assetID string) (string, error) {
	t, err := tx.PurchaseOfAsset(ctx, sql.NullString{String: assetID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return t.ID, err
}

// AssetView is asset_view; the route is for parents only.
func AssetView(ctx context.Context, tx *q.Queries, me *auth.User, id string) (InventoryAsset, error) {
	a, err := assets.Get(ctx, tx, me, id, false)
	if err != nil {
		return InventoryAsset{}, err
	}
	purchase, err := purchaseOf(ctx, tx, a.ID)
	if err != nil {
		return InventoryAsset{}, err
	}
	out := InventoryAsset{ID: a.ID, Name: a.Name.String, Common: a.SplitID.Valid}
	if purchase != "" {
		out.PurchaseTransactionID = &purchase
	}
	if a.Price.Valid {
		out.PriceCents = &a.Price.Int64
	}
	if a.PurchaseDate.Valid {
		day := a.PurchaseDate.V.Format("2006-01-02")
		out.PurchaseDate = &day
	}
	out.OwnerHubID, err = hubID(ctx, tx, a.OwnerID)
	return out, err
}

// Ask is what the inventory is asked about a booking or an investment, and the pages it is found under.
type Ask struct {
	// Param and ID are what a new thing is made of.
	Param, ID string
	// TransactionID and AssetID are both asked for ("": none): a purchase booking and its investment ask for each other,
	// so one purchase counts once.
	TransactionID, AssetID string
}

// AskFor is the budget's own access check of links(): for the booking, or (transactionID nil) the investment.
func AskFor(ctx context.Context, tx *q.Queries, me *auth.User, transactionID, assetID *string) (Ask, error) {
	if transactionID != nil {
		t, err := readable(ctx, tx, me, *transactionID)
		if err != nil {
			return Ask{}, err
		}
		ask := Ask{Param: "budget_transaction", ID: t.ID, TransactionID: t.ID}
		if t.AssetPurchase {
			ask.AssetID = t.AssetID.String
		}
		return ask, nil
	}
	if err := privacy.ParentsOnly(ctx, me, "common_parents_only"); err != nil {
		return Ask{}, err
	}
	a, err := assets.Get(ctx, tx, me, *assetID, false)
	if err != nil {
		return Ask{}, err
	}
	purchase, err := purchaseOf(ctx, tx, a.ID)
	return Ask{Param: "budget_asset", ID: a.ID, TransactionID: purchase, AssetID: a.ID}, err
}
