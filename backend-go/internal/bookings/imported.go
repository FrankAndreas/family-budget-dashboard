package bookings

// The bookings of an import: rows checked before (package importer), and lines that confirm a booking.

import (
	"context"
	"database/sql"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// Book is create_transaction: a plain booking whose account, tags, split and investment the caller has checked.
func Book(
	ctx context.Context, tx *q.Queries, in In, category q.Category, shares finance.Shares, receiptExpected bool,
) (q.Transaction, error) {
	t, err := plain(in, category, shares)
	if err != nil {
		return t, err
	}
	t.ReceiptExpected = receiptExpected
	return t, insert(ctx, tx, t)
}

// AddBankRow links a new bank line to its booking, which takes the bank's amount (reconcile.Fit). The line's
// TransactionID is set here.
func AddBankRow(ctx context.Context, tx *q.Queries, transactionID string, row q.InsertBankRowParams) error {
	row.TransactionID = sql.NullString{String: transactionID, Valid: true}
	if err := tx.InsertBankRow(ctx, row); err != nil {
		return err
	}
	t, err := tx.TransactionByID(ctx, transactionID)
	if err != nil {
		return err
	}
	if err := reconcile.Fit(ctx, tx, &t); err != nil {
		return err
	}
	return write(ctx, tx, t)
}

// ImportReceipt puts a receipt's items on a booking: the one that paid it, or with isNew a new one (t has its ID and
// account). The caller has set its description, date and reference and checked the account. On a booking the bank
// confirmed, the receipt keeps the bank's amount (reconcile.Fit).
func ImportReceipt(ctx context.Context, tx *q.Queries, me *auth.User, t *q.Transaction, isNew bool, items []Item) error {
	applied, err := ApplyItems(ctx, tx, me, t, items)
	if err != nil {
		return err
	}
	if isNew {
		// split_shares is left out: Python stores SQL NULL here, not the text null of a typed booking
		err = tx.InsertImportedReceipt(ctx, q.InsertImportedReceiptParams{
			ID: t.ID, AccountID: t.AccountID, CategoryID: t.CategoryID, Amount: t.Amount, Date: t.Date,
			Description: t.Description, Reference: t.Reference,
		})
	} else {
		err = write(ctx, tx, *t)
	}
	if err != nil {
		return err
	}
	if err := applied.Write(ctx, tx, t.ID); err != nil {
		return err
	}
	if err := reconcile.Fit(ctx, tx, t); err != nil {
		return err
	}
	return write(ctx, tx, *t)
}
