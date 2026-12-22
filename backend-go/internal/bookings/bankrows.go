package bookings

// The bank statement's lines: a booking made from one, and linking and unlinking them.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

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
