package people

// crud.delete_user: a removed person's data goes for good.

import (
	"context"
	"database/sql"
	"slices"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/finance"
)

// Delete deletes the person's row and data in the caller's transaction, children before parents (the links are
// enforced): their accounts with all bookings and bank lines, budgets, wishes, settlements and shares. Household
// expenses tagged with them stay without the tag, splits stop naming them. Their investments and planned costs must be
// gone or moved before (ownership.ApplyDecisions). removeAfterCommit are the receipt files of the deleted bookings.
func Delete(ctx context.Context, tx *q.Queries, id string) (removeAfterCommit []string, err error) {
	person := sql.NullString{String: id, Valid: true}
	// The payments stay on the other parent's account; the settlement records go with the person, first, because they
	// point to the bookings deleted below
	if err := tx.DeleteSettlementsOfPerson(ctx, person); err != nil {
		return nil, err
	}
	accounts, err := tx.AccountsOfUser(ctx, person)
	if err != nil {
		return nil, err
	}
	for _, account := range accounts {
		of := sql.NullString{String: account.ID, Valid: true}
		files, err := tx.AttachmentIDsOfAccount(ctx, of)
		if err != nil {
			return nil, err
		}
		removeAfterCommit = append(removeAfterCommit, files...)
		if err := tx.DeleteBankRowsOfAccount(ctx, account.ID); err != nil {
			return nil, err
		}
		if err := tx.DeleteTransactionsOfAccount(ctx, of); err != nil {
			return nil, err
		}
	}
	for _, delete := range []func(context.Context, sql.NullString) error{
		tx.DeleteAccountsOfUser, tx.DeleteBudgetsOfUser, tx.DeleteWishesOfOwner, tx.UntagMember, tx.DeleteSharesOfPerson,
	} {
		if err := delete(ctx, person); err != nil {
			return nil, err
		}
	}
	// Parents edit the splits to add up to 100 again
	splits, err := tx.Splits(ctx)
	if err != nil {
		return nil, err
	}
	for _, split := range splits {
		kept := finance.Shares{}
		for _, share := range split.Shares.V {
			if share.UserID != id {
				kept = append(kept, share)
			}
		}
		if len(kept) == len(split.Shares.V) {
			continue
		}
		err := tx.SetSplitSharesOfSplit(ctx, q.SetSplitSharesOfSplitParams{
			Shares: finance.StoredShares{V: slices.Clip(kept)}, ID: split.ID,
		})
		if err != nil {
			return nil, err
		}
	}
	return removeAfterCommit, tx.DeleteUser(ctx, id)
}
