// Package privacy is privacy.py: who sees and changes whose money. Every route asks here.
//
//   - Everyone has full access to their own money (Own)
//   - A parent's money is private; another parent gets View or Edit only if it was shared with them
//   - A child with own allowance: parents view by default; the child can share Edit with a parent or hide from one
//     ("NONE"); privacy mode hides everything from all parents
//   - A dependent child has no money of their own; all parents manage them (Edit)
//   - Children only see themselves
//   - Someone removed in the family hub is hidden with all their money
//
// The functions read with tx: inside db.InTx its transaction, else q.New(the database).
package privacy

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

// Level is what someone may do with a person's money.
type Level int

// The levels, each more than the one before.
const (
	None Level = iota
	View
	Edit
	Own
)

// CanWrite is can_write.
func (l Level) CanWrite() bool { return l == Edit || l == Own }

// ParentsOnly is parents_only: the refusal with this text unless me is a parent.
func ParentsOnly(ctx context.Context, me *auth.User, key string) error {
	if !me.IsParent() {
		return messages.Error(ctx, http.StatusForbidden, key, nil)
	}
	return nil
}

// Access is access_level: what me may do with target's money.
func Access(ctx context.Context, tx *q.Queries, me, target *auth.User) (Level, error) {
	switch {
	case target.ID == me.ID:
		return Own, nil
	case !target.IsActive, me.Role != auth.RoleParent:
		return None, nil
	case target.IsDependent():
		return Edit, nil
	case target.Role == auth.RoleChild && target.PrivacyEnabled:
		return None, nil
	}
	share, err := tx.ShareBetween(ctx, q.ShareBetweenParams{
		OwnerID: sql.NullString{String: target.ID, Valid: true}, GranteeID: sql.NullString{String: me.ID, Valid: true},
	})
	switch {
	case errors.Is(err, sql.ErrNoRows), err == nil && !share.Level.Valid:
		if target.Role == auth.RoleChild {
			return View, nil
		}
		return None, nil
	case err != nil:
		return None, err
	case share.Level.String == "VIEW":
		return View, nil
	case share.Level.String == "EDIT":
		return Edit, nil
	}
	return None, nil
}

// allowed says whether me may read, or with write change, target's money.
func allowed(ctx context.Context, tx *q.Queries, me, target *auth.User, write bool) (bool, error) {
	level, err := Access(ctx, tx, me, target)
	return level != None && (!write || level.CanWrite()), err
}

// user is the person with this id, nil if there is none.
func user(ctx context.Context, tx *q.Queries, id string) (*auth.User, error) {
	row, err := tx.UserByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return auth.FromRow(row), nil
}

// CheckUser is check_user_access: the person if me may see (with write: manage) their money, else 404 user_not_found or
// 403 no_access_user.
func CheckUser(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (*auth.User, error) {
	target, err := user(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, messages.Error(ctx, http.StatusNotFound, "user_not_found", nil)
	}
	ok, err := allowed(ctx, tx, me, target, write)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, messages.Error(ctx, http.StatusForbidden, "no_access_user", nil)
	}
	return target, nil
}

// CheckAccount is check_account_access: the account if me may see (with write: change) it, else 404 account_not_found
// or 403 no_access_account.
func CheckAccount(ctx context.Context, tx *q.Queries, me *auth.User, id string, write bool) (q.Account, error) {
	account, err := tx.AccountByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return q.Account{}, messages.Error(ctx, http.StatusNotFound, "account_not_found", nil)
	}
	if err != nil {
		return q.Account{}, err
	}
	var owner *auth.User
	if account.UserID.Valid {
		if owner, err = user(ctx, tx, account.UserID.String); err != nil {
			return q.Account{}, err
		}
	}
	ok := false
	if owner != nil {
		if ok, err = allowed(ctx, tx, me, owner, write); err != nil {
			return q.Account{}, err
		}
	}
	if !ok {
		return q.Account{}, messages.Error(ctx, http.StatusForbidden, "no_access_account", nil)
	}
	return account, nil
}

// AccessibleAccounts is get_accessible_accounts: every account me may see.
func AccessibleAccounts(ctx context.Context, tx *q.Queries, me *auth.User) ([]q.Account, error) {
	rows, err := tx.AllUsers(ctx)
	if err != nil {
		return nil, err
	}
	ids := []sql.NullString{}
	for _, row := range rows {
		level, err := Access(ctx, tx, me, auth.FromRow(row))
		if err != nil {
			return nil, err
		}
		if level != None {
			ids = append(ids, sql.NullString{String: row.ID, Valid: true})
		}
	}
	return tx.AccountsOfUsers(ctx, ids)
}

// CanList is can_list_user: parents see everyone except children with privacy on; children see themselves and the
// parents (to choose whom to share with).
func CanList(me, target *auth.User) bool {
	switch {
	case target.ID == me.ID:
		return true
	case !target.IsActive:
		return false
	case target.Role == auth.RoleParent:
		return true
	}
	return me.Role == auth.RoleParent && !target.PrivacyEnabled
}

// ActiveParents is active_parents.
func ActiveParents(ctx context.Context, tx *q.Queries) ([]*auth.User, error) {
	rows, err := tx.ActiveParents(ctx)
	if err != nil {
		return nil, err
	}
	parents := make([]*auth.User, len(rows))
	for i, row := range rows {
		parents[i] = auth.FromRow(row)
	}
	return parents, nil
}
