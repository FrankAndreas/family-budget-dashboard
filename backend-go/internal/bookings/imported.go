package bookings

// The bookings of an import: rows checked before (package importer), and lines that confirm a booking.

import (
	"context"
	"database/sql"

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
