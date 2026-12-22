// Package bookings is bookings.py, items.py and crud.py's bookings: the checks a booking must pass and how it is saved.
// A request saves once, after every check: all functions run in the caller's transaction, and an error from any of them
// must roll it back. Files are removed by the caller after the commit (Saved.Remove).
package bookings

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// In is a new booking (schemas.TransactionCreate). nil is None: not sent, or null.
type In struct {
	AccountID     string
	CategoryID    *string
	Amount        *float64
	Description   *string
	Date          *time.Time // with its zone
	MemberID      *string
	SplitID       *string
	AssetID       *string
	AssetPurchase bool
	Reference     *string
	AttachmentIDs []string
	Items         *[]Item // nil: a plain booking
	Refund        bool
}

// Item is one line of a receipt, its name stripped (schemas.ItemIn).
type Item struct {
	Name       string
	Amount     float64
	CategoryID string
	PersonID   *string
	TagIDs     []string
}

// Field is a field of a change: Set when it was sent, and then Value is nil for null.
type Field[T any] struct {
	Set   bool
	Value *T
}

// Change is a change of a booking (schemas.TransactionUpdate).
type Change struct {
	ReceiptExpected    Field[bool]
	DifferenceAccepted Field[bool]
	Amount             Field[float64]
	Description        Field[string]
	Date               Field[time.Time]
	CategoryID         Field[string]
	MemberID           Field[string]
	SplitID            Field[string]
	AssetID            Field[string]
	AssetPurchase      Field[bool]
	Items              Field[[]Item]
	Refund             Field[bool]
	AttachmentIDs      Field[[]string]
}

// onlySent says whether no field but the allowed ones was sent.
func (c Change) onlySent(description, date, assetPurchase bool) bool {
	return !c.Amount.Set && !c.CategoryID.Set && !c.MemberID.Set && !c.SplitID.Set && !c.AssetID.Set && !c.Items.Set &&
		!c.Refund.Set && !c.AttachmentIDs.Set && (description || !c.Description.Set) && (date || !c.Date.Set) &&
		(assetPurchase || !c.AssetPurchase.Set)
}

// Saved is what a request saved: the booking, and the files to delete once it is committed.
type Saved struct {
	ID     string
	Remove []string
}

// items is the items of a change or a new booking, nil for none.
func (c Change) items() []Item {
	if c.Items.Value == nil {
		return nil
	}
	return *c.Items.Value
}

func (c Change) attachmentIDs() []string {
	if c.AttachmentIDs.Value == nil {
		return nil
	}
	return *c.AttachmentIDs.Value
}

func refused(ctx context.Context, status int, key string) error {
	return messages.Error(ctx, status, key, nil)
}

func bad(ctx context.Context, key string) error { return refused(ctx, http.StatusBadRequest, key) }

func null(value *string) (out sql.NullString) {
	if value != nil {
		out.String, out.Valid = *value, true
	}
	return out
}

func francs(n sql.NullInt64) float64 { return money.FromStored(n.Int64) }

func storedAmount(value float64) (sql.NullInt64, error) {
	cents, err := reconcile.Cents(value)
	return sql.NullInt64{Int64: cents, Valid: true}, err
}

// when is a time as stored; one outside Python's years is a fault there.
func when(t time.Time) (stored.NullTime, error) {
	t = amounts.ToNaiveUTC(t)
	if t.Year() < 1 || t.Year() > 9999 {
		return stored.NullTime{}, errors.New("a date outside the years 1 to 9999")
	}
	return stored.NullTime{V: stored.Time{Time: t}, Valid: true}, nil
}

// whenOrNow is the date sent, or now.
func whenOrNow(t *time.Time) (stored.NullTime, error) {
	if t == nil {
		return when(time.Now())
	}
	return when(*t)
}

// category is get_category; false for none with the id.
func category(ctx context.Context, tx *q.Queries, id string) (q.Category, bool, error) {
	row, err := tx.CategoryByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Category{}, false, nil
	}
	return row, err == nil, err
}

// categoryOf is the category of a booking that has one (Python fails on one without).
func categoryOf(ctx context.Context, tx *q.Queries, t q.Transaction) (q.Category, error) {
	row, ok, err := category(ctx, tx, t.CategoryID.String)
	if err == nil && !ok {
		err = errors.New("a booking without a category")
	}
	return row, err
}

// booking is the booking; false for none with the id.
func booking(ctx context.Context, tx *q.Queries, id string) (q.Transaction, bool, error) {
	t, err := tx.TransactionByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Transaction{}, false, nil
	}
	return t, err == nil, err
}

// writable is the booking me may change, else 404 or 403.
func writable(ctx context.Context, tx *q.Queries, me *auth.User, id string) (q.Transaction, error) {
	t, ok, err := booking(ctx, tx, id)
	if err != nil {
		return q.Transaction{}, err
	}
	if !ok {
		return q.Transaction{}, refused(ctx, http.StatusNotFound, "transaction_not_found")
	}
	_, err = privacy.CheckAccount(ctx, tx, me, t.AccountID.String, true)
	return t, err
}

// Writable is writable_booking.
func Writable(ctx context.Context, tx *q.Queries, me *auth.User, id string) (q.Transaction, error) {
	return writable(ctx, tx, me, id)
}

// owner is the account's owner, nil without account or owner.
func owner(ctx context.Context, tx *q.Queries, accountID string) (*auth.User, error) {
	account, err := tx.AccountByID(ctx, accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row, err := tx.UserByID(ctx, account.UserID.String)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return auth.FromRow(row), nil
}

// CheckMemberTag: a booking may only be tagged with a dependent child, and only on a household (parent) account.
func CheckMemberTag(ctx context.Context, tx *q.Queries, memberID *string, accountID string) error {
	if memberID == nil {
		return nil
	}
	row, err := tx.UserByID(ctx, *memberID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !auth.FromRow(row).IsDependent() {
		return bad(ctx, "tag_child_without_allowance")
	}
	if err != nil {
		return err
	}
	parent, err := owner(ctx, tx, accountID)
	if err == nil && (parent == nil || !parent.IsParent()) {
		return bad(ctx, "tag_household_only")
	}
	return err
}

// CheckShared: a shared expense is an expense on a parent's account with an existing split. It returns the percents to
// keep, nil when not shared.
func CheckShared(
	ctx context.Context, tx *q.Queries, splitID *string, accountID, categoryType string,
) (finance.Shares, error) {
	if splitID == nil {
		return nil, nil
	}
	if categoryType != amounts.Expense {
		return nil, bad(ctx, "share_expenses_only")
	}
	parent, err := owner(ctx, tx, accountID)
	if err != nil {
		return nil, err
	}
	if parent == nil || !parent.IsParent() {
		return nil, bad(ctx, "share_parent_only")
	}
	split, err := ownership.GetSplit(ctx, tx, *splitID)
	if err == nil && split.Shares.V == nil {
		err = errors.New("a split without shares")
	}
	return split.Shares.V, err
}

// CheckAsset: an expense can belong to an investment me can see; to an archived one only if it already did (linked).
func CheckAsset(ctx context.Context, tx *q.Queries, me *auth.User, assetID *string, linked sql.NullString) error {
	if assetID == nil {
		return nil
	}
	asset, err := tx.AssetByID(ctx, *assetID)
	if errors.Is(err, sql.ErrNoRows) {
		return bad(ctx, "investment_not_found")
	}
	if err != nil {
		return err
	}
	visible, err := ownership.Visible(ctx, tx, me, asset.OwnerID.String, asset.SplitID.String, false)
	if err != nil {
		return err
	}
	if !visible {
		return bad(ctx, "investment_not_found")
	}
	if asset.ArchivedOn.Valid && null(assetID) != linked {
		return bad(ctx, "investment_archived")
	}
	return nil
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

// MarkPurchase marks (wanted true) or unmarks the booking as the one that bought its investment; marking fills the
// investment's price and date. A booking linked to another investment than before, or to none, is no purchase any more
// (unless marked). t.AssetPurchase is the caller's to write.
func MarkPurchase(
	ctx context.Context, tx *q.Queries, me *auth.User, t *q.Transaction, wanted *bool, before sql.NullString,
) error {
	linked := t.AssetID.Valid && t.AssetID.String != ""
	if wanted == nil || !*wanted {
		if wanted != nil || t.AssetID != before || !linked {
			t.AssetPurchase = false
		}
		return nil
	}
	if !linked {
		return bad(ctx, "purchase_needs_investment")
	}
	// Money back can't be what bought it
	if francs(t.Amount) > 0 {
		return bad(ctx, "refund_no_purchase")
	}
	asset, err := tx.AssetByID(ctx, t.AssetID.String)
	if err != nil {
		return err
	}
	ok, err := ownership.Visible(ctx, tx, me, asset.OwnerID.String, asset.SplitID.String, true)
	if err != nil {
		return err
	}
	if !ok {
		return refused(ctx, http.StatusForbidden, "cant_manage_items")
	}
	if t.AssetPurchase {
		return nil
	}
	err = tx.UnmarkOtherPurchases(ctx, q.UnmarkOtherPurchasesParams{AssetID: t.AssetID, ID: t.ID})
	if err != nil {
		return err
	}
	price := t.Amount.Int64
	t.AssetPurchase = true
	return tx.SetAssetPurchase(ctx, q.SetAssetPurchaseParams{
		Price:        sql.NullInt64{Int64: max(price, -price), Valid: true},
		PurchaseDate: stored.NullDate{V: swisstime.Day(t.Date.V.Time), Valid: true}, ID: asset.ID,
	})
}

// insert writes a new booking. A booking that isn't shared has the text null in split_shares, as Python writes it.
func insert(ctx context.Context, tx *q.Queries, t q.Transaction) error {
	return tx.InsertTransaction(ctx, q.InsertTransactionParams(t))
}

func write(ctx context.Context, tx *q.Queries, t q.Transaction) error {
	return tx.UpdateTransaction(ctx, q.UpdateTransactionParams{
		AccountID: t.AccountID, CategoryID: t.CategoryID, Amount: t.Amount, Date: t.Date, Description: t.Description,
		MemberID: t.MemberID, SplitID: t.SplitID, AssetID: t.AssetID, Reference: t.Reference,
		ReceiptExpected: t.ReceiptExpected, Difference: t.Difference, DifferenceAccepted: t.DifferenceAccepted,
		AssetPurchase: t.AssetPurchase, ID: t.ID,
	})
}

// setShares writes the booking's percents if they changed: the same ones in another order are no change (SQLAlchemy
// compares the dicts).
func setShares(ctx context.Context, tx *q.Queries, t *q.Transaction, shares finance.Shares) error {
	if same(t.SplitShares.V, shares) {
		return nil
	}
	t.SplitShares = finance.StoredShares{V: shares}
	return tx.SetSplitShares(ctx, q.SetSplitSharesParams{SplitShares: t.SplitShares, ID: t.ID})
}

func same(a, b finance.Shares) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	percents := map[string]int{}
	for _, share := range a {
		percents[share.UserID] = share.Percent
	}
	for _, share := range b {
		if percent, ok := percents[share.UserID]; !ok || percent != share.Percent {
			return false
		}
	}
	return true
}

// suggestRules: a booked receipt proposes article rules for its lines (not discounts); nothing becomes a rule by itself.
func suggestRules(ctx context.Context, tx *q.Queries, me *auth.User, transactionID string) error {
	items, err := tx.ItemsOfTransactions(ctx, []string{transactionID})
	if err != nil {
		return err
	}
	links, err := tx.ItemTagsOfTransactions(ctx, []string{transactionID})
	if err != nil {
		return err
	}
	tags := map[string][]string{}
	for _, l := range links {
		tags[l.ItemID] = append(tags[l.ItemID], l.TagID)
	}
	lines := []articlerules.Line{}
	for _, item := range items {
		if item.Amount > 0 {
			lines = append(lines, articlerules.Line{Name: item.Name, CategoryID: item.CategoryID, TagIDs: tags[item.ID]})
		}
	}
	_, err = articlerules.Suggest(ctx, tx, me, lines)
	return err
}

// Create is a new booking, plain or with items.
func Create(ctx context.Context, tx *q.Queries, me *auth.User, in In) (Saved, error) {
	if _, err := privacy.CheckAccount(ctx, tx, me, in.AccountID, true); err != nil {
		return Saved{}, err
	}
	if in.Items != nil {
		return createReceipt(ctx, tx, me, in)
	}
	// Without items the body has both (api.TransactionCreate)
	if in.CategoryID == nil || in.Amount == nil {
		return Saved{}, errors.New("a plain booking without amount or category")
	}
	found, ok, err := category(ctx, tx, *in.CategoryID)
	if err != nil {
		return Saved{}, err
	}
	if !ok {
		return Saved{}, bad(ctx, "category_not_found")
	}
	if found.Type.String == amounts.Transfer {
		return Saved{}, bad(ctx, "transfers_via_settle_up")
	}
	if err := CheckMemberTag(ctx, tx, in.MemberID, in.AccountID); err != nil {
		return Saved{}, err
	}
	shares, err := CheckShared(ctx, tx, in.SplitID, in.AccountID, found.Type.String)
	if err != nil {
		return Saved{}, err
	}
	if err := CheckAsset(ctx, tx, me, in.AssetID, sql.NullString{}); err != nil {
		return Saved{}, err
	}
	t, err := plain(in, found, shares)
	if err != nil {
		return Saved{}, err
	}
	if err := insert(ctx, tx, t); err != nil {
		return Saved{}, err
	}
	return finish(ctx, tx, me, t, in)
}

// plain is create_transaction's row.
func plain(in In, category q.Category, shares finance.Shares) (q.Transaction, error) {
	amount, err := storedAmount(amounts.SignedAmount(*in.Amount, category.Type.String, in.Refund))
	if err != nil {
		return q.Transaction{}, err
	}
	date, err := whenOrNow(in.Date)
	return q.Transaction{
		ID: db.NewID(), AccountID: sql.NullString{String: in.AccountID, Valid: true}, CategoryID: null(in.CategoryID),
		Amount: amount, Date: date, Description: null(in.Description), MemberID: null(in.MemberID),
		SplitID: null(in.SplitID), SplitShares: finance.StoredShares{V: shares}, AssetID: null(in.AssetID),
		Reference: null(in.Reference),
	}, err
}

// finish links the pending uploads and marks the purchase of a new booking.
func finish(ctx context.Context, tx *q.Queries, me *auth.User, t q.Transaction, in In) (Saved, error) {
	remove, err := attachments.Link(ctx, tx, me, t.ID, in.AttachmentIDs)
	if err != nil {
		return Saved{}, err
	}
	if in.Items != nil {
		if err := suggestRules(ctx, tx, me, t.ID); err != nil {
			return Saved{}, err
		}
	}
	var wanted *bool
	if in.AssetPurchase {
		wanted = &in.AssetPurchase
	}
	if err := MarkPurchase(ctx, tx, me, &t, wanted, sql.NullString{}); err != nil {
		return Saved{}, err
	}
	return Saved{ID: t.ID, Remove: remove}, write(ctx, tx, t)
}

// createReceipt is a booking with items (issue #56): amount and category come from the items.
func createReceipt(ctx context.Context, tx *q.Queries, me *auth.User, in In) (Saved, error) {
	date, err := whenOrNow(in.Date)
	if err != nil {
		return Saved{}, err
	}
	t := q.Transaction{
		ID: db.NewID(), AccountID: sql.NullString{String: in.AccountID, Valid: true}, Date: date,
		Description: null(in.Description), SplitID: null(in.SplitID), AssetID: null(in.AssetID), Reference: null(in.Reference),
	}
	applied, err := ApplyItems(ctx, tx, me, &t, *in.Items)
	if err != nil {
		return Saved{}, err
	}
	// The main category is an expense one, as all items'
	shares, err := CheckShared(ctx, tx, in.SplitID, in.AccountID, amounts.Expense)
	if err != nil {
		return Saved{}, err
	}
	t.SplitShares = finance.StoredShares{V: shares}
	if err := CheckAsset(ctx, tx, me, in.AssetID, sql.NullString{}); err != nil {
		return Saved{}, err
	}
	if err := insert(ctx, tx, t); err != nil {
		return Saved{}, err
	}
	if err := applied.Write(ctx, tx, t.ID); err != nil {
		return Saved{}, err
	}
	return finish(ctx, tx, me, t, in)
}

// Update changes a booking. The reconciliation marks alone need only write access.
func Update(ctx context.Context, tx *q.Queries, me *auth.User, id string, change Change) (Saved, error) {
	if change.ReceiptExpected.Set || change.DifferenceAccepted.Set {
		t, err := writable(ctx, tx, me, id)
		if err != nil {
			return Saved{}, err
		}
		if f := change.ReceiptExpected; f.Set {
			t.ReceiptExpected = f.Value != nil && *f.Value
		}
		if f := change.DifferenceAccepted; f.Set {
			t.DifferenceAccepted = f.Value != nil && *f.Value
		}
		if err := write(ctx, tx, t); err != nil {
			return Saved{}, err
		}
		if change.onlySent(false, false, false) {
			return Saved{ID: id}, nil
		}
	}
	t, err := writable(ctx, tx, me, id)
	if err != nil {
		return Saved{}, err
	}
	assetBefore := t.AssetID
	remove, linked, err := changeBooking(ctx, tx, me, &t, change)
	if err != nil {
		return Saved{}, err
	}
	// updateReceipt links them itself
	if !linked {
		if remove, err = attachments.Link(ctx, tx, me, id, change.attachmentIDs()); err != nil {
			return Saved{}, err
		}
	}
	if err := MarkPurchase(ctx, tx, me, &t, change.AssetPurchase.Value, assetBefore); err != nil {
		return Saved{}, err
	}
	return Saved{ID: id, Remove: remove}, write(ctx, tx, t)
}

// changeBooking is change_transaction: it changes t and writes its items and percents. linked: the change had items,
// whose path links the pending uploads (remove are the files to delete then).
func changeBooking(
	ctx context.Context, tx *q.Queries, me *auth.User, t *q.Transaction, change Change,
) (remove []string, linked bool, err error) {
	current, err := categoryOf(ctx, tx, *t)
	if err != nil {
		return nil, false, err
	}
	linked = len(change.items()) > 0
	if current.Type.String == amounts.Transfer {
		if linked {
			return nil, false, bad(ctx, "items_need_expense_category")
		}
		return nil, false, updateTransfer(ctx, tx, t, change, current)
	}
	if linked {
		remove, err = updateReceipt(ctx, tx, me, t, change, current)
		return remove, true, err
	}
	itemized, err := tx.CountItems(ctx, t.ID)
	if err != nil {
		return nil, false, err
	}
	if itemized > 0 {
		if !change.Items.Set {
			// Amount and category follow the items; only text and date can change on their own
			if !change.onlySent(true, true, true) {
				return nil, false, bad(ctx, "edit_items_instead")
			}
			return nil, false, apply(ctx, tx, t, change, current, current, t.SplitShares.V)
		}
		// items: [] turns the receipt back into a plain booking with the amount and category sent
		if change.Amount.Value == nil || change.CategoryID.Value == nil {
			return nil, false, bad(ctx, "edit_items_instead")
		}
		if err := tx.DeleteItems(ctx, t.ID); err != nil {
			return nil, false, err
		}
	}
	id := t.CategoryID.String
	if v := change.CategoryID.Value; v != nil && *v != "" {
		id = *v
	}
	found, ok, err := category(ctx, tx, id)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, bad(ctx, "category_not_found")
	}
	if found.Type.String == amounts.Transfer {
		return nil, false, bad(ctx, "transfers_via_settle_up")
	}
	if err := CheckMemberTag(ctx, tx, change.MemberID.Value, t.AccountID.String); err != nil {
		return nil, false, err
	}
	if change.AssetID.Set {
		if err := CheckAsset(ctx, tx, me, change.AssetID.Value, t.AssetID); err != nil {
			return nil, false, err
		}
	}
	// The split's percents are read again only when the split itself changes; otherwise the booked copy stays (also when
	// that split was deleted since)
	shares := t.SplitShares.V
	if change.SplitID.Set && null(change.SplitID.Value) != t.SplitID {
		if shares, err = CheckShared(ctx, tx, change.SplitID.Value, t.AccountID.String, found.Type.String); err != nil {
			return nil, false, err
		}
	} else if len(shares) > 0 && found.Type.String != amounts.Expense {
		return nil, false, bad(ctx, "share_expenses_only")
	}
	return nil, false, apply(ctx, tx, t, change, found, current, shares)
}

// apply is crud.update_transaction: the fields sent, the sign by the category, and the percents given. current is the
// category the booking has, category the one it gets. A null date or category changes nothing (Python stores NULL and
// then fails); a null amount is a fault, as in Python.
func apply(
	ctx context.Context, tx *q.Queries, t *q.Transaction, change Change, category, current q.Category,
	shares finance.Shares,
) error {
	old := francs(t.Amount)
	// A refund stays one unless the change says otherwise (or the new category isn't an expense)
	refund := amounts.IsRefund(old, current.Type.String)
	if change.Refund.Value != nil {
		refund = *change.Refund.Value
	}
	amount := old
	if change.Amount.Set {
		if change.Amount.Value == nil {
			return errors.New("amount null")
		}
		amount = *change.Amount.Value
	}
	if change.Description.Set {
		t.Description = null(change.Description.Value)
	}
	if v := change.Date.Value; v != nil {
		date, err := when(*v)
		if err != nil {
			return err
		}
		t.Date = date
	}
	if v := change.CategoryID.Value; v != nil {
		t.CategoryID = null(v)
	}
	if change.MemberID.Set {
		t.MemberID = null(change.MemberID.Value)
	}
	if change.SplitID.Set {
		t.SplitID = null(change.SplitID.Value)
	}
	if change.AssetID.Set {
		t.AssetID = null(change.AssetID.Value)
	}
	var err error
	if t.Amount, err = storedAmount(amounts.SignedAmount(amount, category.Type.String, refund)); err != nil {
		return err
	}
	return setShares(ctx, tx, t, shares)
}

// updateTransfer: an imported transfer keeps its amount and category (delete and import again); Settle up stays as
// booked.
func updateTransfer(ctx context.Context, tx *q.Queries, t *q.Transaction, change Change, current q.Category) error {
	if current.SystemKey.String == seed.SettleUp {
		return bad(ctx, "undo_settlement_in_common")
	}
	// Its own category again is no change
	ownCategory := change.CategoryID.Value != nil && *change.CategoryID.Value == t.CategoryID.String
	rest := change
	if ownCategory {
		rest.CategoryID = Field[string]{}
	}
	rest.Description, rest.Date = Field[string]{}, Field[time.Time]{}
	if !rest.onlySent(false, false, false) {
		return bad(ctx, "transfer_date_description_only")
	}
	// As update_transaction without split_shares: none
	return apply(ctx, tx, t, change, current, current, nil)
}

// updateReceipt changes a booking's items, and with them its amount and category; the split's percents stay as booked.
func updateReceipt(
	ctx context.Context, tx *q.Queries, me *auth.User, t *q.Transaction, change Change, current q.Category,
) (remove []string, err error) {
	if change.Description.Set {
		t.Description = null(change.Description.Value)
	}
	if v := change.Date.Value; v != nil {
		if t.Date, err = when(*v); err != nil {
			return nil, err
		}
	}
	applied, err := ApplyItems(ctx, tx, me, t, change.items())
	if err != nil {
		return nil, err
	}
	if err := applied.Write(ctx, tx, t.ID); err != nil {
		return nil, err
	}
	// On a booking the bank confirmed, the receipt keeps the bank's amount (the difference becomes an item)
	if err := reconcile.Fit(ctx, tx, t); err != nil {
		return nil, err
	}
	if change.SplitID.Set && null(change.SplitID.Value) != t.SplitID {
		shares, err := CheckShared(ctx, tx, change.SplitID.Value, t.AccountID.String, amounts.Expense)
		if err != nil {
			return nil, err
		}
		if err := setShares(ctx, tx, t, shares); err != nil {
			return nil, err
		}
		t.SplitID = null(change.SplitID.Value)
	}
	if change.AssetID.Set {
		if err := CheckAsset(ctx, tx, me, change.AssetID.Value, t.AssetID); err != nil {
			return nil, err
		}
		t.AssetID = null(change.AssetID.Value)
	}
	if remove, err = attachments.Link(ctx, tx, me, t.ID, change.attachmentIDs()); err != nil {
		return nil, err
	}
	return remove, suggestRules(ctx, tx, me, t.ID)
}

// Delete deletes a booking with its items and files; its bank lines stay, unlinked. answer is called after every check,
// while the booking is still there. The files to delete are Saved.Remove.
func Delete(ctx context.Context, tx *q.Queries, me *auth.User, id string, answer func(q.Transaction) error) (Saved, error) {
	// Same access rules as adding bookings on the account
	t, err := writable(ctx, tx, me, id)
	if err != nil {
		return Saved{}, err
	}
	found, err := categoryOf(ctx, tx, t)
	if err != nil {
		return Saved{}, err
	}
	if found.SystemKey.String == seed.SettleUp {
		return Saved{}, bad(ctx, "undo_settlement_in_common")
	}
	files, err := tx.AttachmentsOfTransactions(ctx, []sql.NullString{{String: id, Valid: true}})
	if err != nil {
		return Saved{}, err
	}
	saved := Saved{ID: id}
	for _, a := range files {
		saved.Remove = append(saved.Remove, a.ID)
	}
	if err := answer(t); err != nil {
		return Saved{}, err
	}
	return saved, tx.DeleteTransaction(ctx, id)
}

// FromBankRow is book_row: a plain booking from a bank line without one (its booking was deleted, or it was unlinked).
func FromBankRow(ctx context.Context, tx *q.Queries, me *auth.User, rowID, categoryID string) (Saved, error) {
	row, err := BankRow(ctx, tx, rowID)
	if err != nil {
		return Saved{}, err
	}
	if _, err := privacy.CheckAccount(ctx, tx, me, row.AccountID, true); err != nil {
		return Saved{}, err
	}
	if row.TransactionID.Valid && row.TransactionID.String != "" {
		return Saved{}, bad(ctx, "bank_row_linked")
	}
	found, ok, err := category(ctx, tx, categoryID)
	if err != nil {
		return Saved{}, err
	}
	if !ok {
		return Saved{}, refused(ctx, http.StatusNotFound, "category_not_found")
	}
	if found.SystemKey.String == seed.SettleUp {
		return Saved{}, bad(ctx, "settle_up_not_importable")
	}
	value := money.FromStored(row.Amount)
	expected := amounts.Income
	if value < 0 {
		expected = amounts.Expense
	}
	if found.Type.String != expected && found.Type.String != amounts.Transfer {
		return Saved{}, bad(ctx, "bank_row_category_sign")
	}
	if value == 0 {
		return Saved{}, errors.New("a bank line of 0") // TransactionCreate refuses it
	}
	// A transfer keeps its sign (SignedAmount); income and expenses take it from the category
	noon := row.BookedOn.Add(12 * time.Hour)
	t, err := plain(In{
		AccountID: row.AccountID, CategoryID: &found.ID, Amount: &value, Description: &row.Text, Date: &noon,
	}, found, nil)
	if err != nil {
		return Saved{}, err
	}
	if err := insert(ctx, tx, t); err != nil {
		return Saved{}, err
	}
	return Saved{ID: t.ID}, tx.SetBankRowTransaction(ctx, q.SetBankRowTransactionParams{
		TransactionID: sql.NullString{String: t.ID, Valid: true}, ID: row.ID,
	})
}

// BankRow is get_row: the bank line, else 404.
func BankRow(ctx context.Context, tx *q.Queries, id string) (q.BankRow, error) {
	row, err := tx.BankRowByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.BankRow{}, refused(ctx, http.StatusNotFound, "bank_row_not_found")
	}
	return row, err
}

// Link is link_row: the bank line onto the booking (moving it from the one it had).
func Link(ctx context.Context, tx *q.Queries, me *auth.User, transactionID, rowID string) error {
	t, err := writable(ctx, tx, me, transactionID)
	if err != nil {
		return err
	}
	row, err := BankRow(ctx, tx, rowID)
	if err != nil {
		return err
	}
	if row.AccountID != t.AccountID.String {
		return bad(ctx, "bank_row_other_account")
	}
	err = tx.SetBankRowTransaction(ctx, q.SetBankRowTransactionParams{
		TransactionID: sql.NullString{String: t.ID, Valid: true}, ID: row.ID,
	})
	if err != nil {
		return err
	}
	if err := reconcile.Fit(ctx, tx, &t); err != nil {
		return err
	}
	return write(ctx, tx, t)
}

// Unlink is unlink_row: the booking's bank line is linked to nothing.
func Unlink(ctx context.Context, tx *q.Queries, me *auth.User, transactionID, rowID string) error {
	t, err := writable(ctx, tx, me, transactionID)
	if err != nil {
		return err
	}
	row, err := BankRow(ctx, tx, rowID)
	if err != nil {
		return err
	}
	if !row.TransactionID.Valid || row.TransactionID.String != t.ID {
		return refused(ctx, http.StatusNotFound, "bank_row_not_found")
	}
	return tx.SetBankRowTransaction(ctx, q.SetBankRowTransactionParams{ID: row.ID})
}
