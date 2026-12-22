// Package ownership is ownership.py: who an item belongs to (a person, or all parents through a split), who may see and
// change it, and where its money goes. Used for investments, yearly bills and planned costs. An id of "" is none.
//
// The functions read with tx, as package privacy does.
package ownership

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
)

// GetSplit is get_split: the split, else 400 split_not_found.
func GetSplit(ctx context.Context, tx *q.Queries, id string) (q.Split, error) {
	split, err := tx.SplitByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Split{}, messages.Error(ctx, http.StatusBadRequest, "split_not_found", nil)
	}
	return split, err
}

// Visible is visible_owner: common items belong to all parents; a personal item follows the access rules for its
// owner's money.
func Visible(ctx context.Context, tx *q.Queries, me *auth.User, ownerID, splitID string, write bool) (bool, error) {
	if splitID != "" {
		return true, nil
	}
	row, err := tx.UserByID(ctx, ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	level, err := privacy.Access(ctx, tx, me, auth.FromRow(row))
	if write {
		return level.CanWrite(), err
	}
	return level != privacy.None, err
}

// CheckOwner refuses an owner and split that are not exactly one of the two, or that me may not manage.
func CheckOwner(ctx context.Context, tx *q.Queries, me *auth.User, ownerID, splitID string) error {
	if (ownerID != "") == (splitID != "") {
		return messages.Error(ctx, http.StatusBadRequest, "owner_or_split", nil)
	}
	if splitID != "" {
		_, err := GetSplit(ctx, tx, splitID)
		return err
	}
	ok, err := Visible(ctx, tx, me, ownerID, "", true)
	if err == nil && !ok {
		return messages.Error(ctx, http.StatusForbidden, "cant_manage_items", nil)
	}
	return err
}

// CheckTags is check_tags: the tags with these ids, else 400 tag_not_found.
func CheckTags(ctx context.Context, tx *q.Queries, ids []string) ([]q.Tag, error) {
	wanted := slices.Compact(slices.Sorted(slices.Values(ids)))
	tags, err := tx.TagsByID(ctx, wanted)
	if err != nil {
		return nil, err
	}
	if len(tags) != len(wanted) {
		return nil, messages.Error(ctx, http.StatusBadRequest, "tag_not_found", nil)
	}
	return tags, nil
}

// MonthlyShares is each person's part of a monthly amount: the split's parents', or the owner's alone.
func MonthlyShares(ctx context.Context, tx *q.Queries, monthly float64, ownerID, splitID string) (finance.Amounts, error) {
	if splitID != "" {
		split, err := tx.SplitByID(ctx, splitID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return finance.SplitAmount(monthly, split.Shares.V), nil
	}
	if ownerID != "" {
		return finance.Amounts{{UserID: ownerID, Amount: monthly}}, nil
	}
	return finance.Amounts{}, nil
}

// UnlinkAndDeleteAsset deletes the investment; its follow-up expenses stay as normal expenses.
func UnlinkAndDeleteAsset(ctx context.Context, tx *q.Queries, id string) error {
	if err := tx.UnlinkAsset(ctx, text(id)); err != nil {
		return err
	}
	return tx.DeleteAsset(ctx, id)
}
