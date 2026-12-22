package api

// accounts_api.py and crud.py's accounts: a person's bank accounts, cash and clearing accounts.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ibans"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// Account is schemas.Account.
type Account struct {
	Name    string  `json:"name"`
	Type    string  `json:"type" enum:"CASH,BANK,SAVINGS,CLEARING"`
	Iban    *string `json:"iban" nullable:"true"`
	ID      string  `json:"id"`
	UserID  string  `json:"user_id"`
	Balance float64 `json:"balance"`
	// OpenPoints and NotConfirmed are the reconciliation's (reconcile.summary), which only GET /accounts fills
	OpenPoints   int     `json:"open_points"`
	NotConfirmed float64 `json:"not_confirmed"`
}

// AccountCreate is a new account; user_id makes it for someone who shared their finances with EDIT.
type AccountCreate struct {
	Name   string  `json:"name"`
	Type   string  `json:"type,omitempty" enum:"CASH,BANK,SAVINGS,CLEARING"`
	Iban   *string `json:"iban,omitempty" nullable:"true"`
	UserID *string `json:"user_id,omitempty" nullable:"true"`
}

// AccountUpdate changes what is sent; a null name or type says nothing, a null or empty IBAN takes it away.
type AccountUpdate struct {
	Name *string    `json:"name,omitempty" nullable:"true"`
	Type *string    `json:"type,omitempty" nullable:"true" enum:"CASH,BANK,SAVINGS,CLEARING"`
	Iban textChange `json:"iban,omitempty"`
}

// accountOf is the account with its balance: the sum of its bookings in cents, from the database.
func accountOf(ctx context.Context, tx *q.Queries, a q.Account) (Account, error) {
	balance, err := tx.AccountBalance(ctx, nullString{String: a.ID, Valid: true})
	return Account{
		Name: a.Name.String, Type: a.Type.String, Iban: pointer(a.Iban), ID: a.ID, UserID: a.UserID.String,
		Balance: money.FromStored(balance),
	}, err
}

// checkedIBAN is the IBAN compact, NULL for none; 400 when it isn't one or another account than except has it.
func checkedIBAN(ctx context.Context, tx *q.Queries, value *string, except string) (nullString, error) {
	if value == nil || pytext.Strip(*value) == "" {
		return nullString{}, nil
	}
	if !ibans.Valid(*value) {
		return nullString{}, messages.Error(ctx, http.StatusBadRequest, "iban_invalid", nil)
	}
	iban := nullString{String: ibans.Compact(*value), Valid: true}
	_, err := tx.AccountByOtherIBAN(ctx, q.AccountByOtherIBANParams{
		Iban: iban, ExceptID: nullString{String: except, Valid: except != ""},
	})
	switch {
	case err == nil:
		return nullString{}, messages.Error(ctx, http.StatusBadRequest, "iban_taken", nil)
	case errors.Is(err, sql.ErrNoRows):
		return iban, nil
	}
	return nullString{}, err
}

type accountBody struct{ Body Account }

func (s *server) accountRoutes() {
	huma.Register(s.api, s.loggedIn("get_accounts", http.MethodGet, "/api/v1/accounts"), s.getAccounts)
	huma.Register(s.api, s.loggedIn("create_account", http.MethodPost, "/api/v1/accounts"), s.createAccount)
	huma.Register(s.api, s.loggedIn("update_account", http.MethodPut, "/api/v1/accounts/{account_id}"), s.updateAccount)
	huma.Register(s.api, s.loggedIn("delete_account", http.MethodDelete, "/api/v1/accounts/{account_id}"), s.deleteAccount)
}

// getAccounts lists the accounts the person may see: their own, the other parents' shared ones, children's without
// privacy.
func (s *server) getAccounts(ctx context.Context, _ *struct{}) (*struct{ Body []Account }, error) {
	out := &struct{ Body []Account }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		rows, err := privacy.AccessibleAccounts(ctx, tx, auth.From(ctx))
		if err != nil {
			return err
		}
		for _, row := range rows {
			account, err := accountOf(ctx, tx, row)
			if err != nil {
				return err
			}
			if account.OpenPoints, account.NotConfirmed, err = reconcile.Summary(ctx, tx, row); err != nil {
				return err
			}
			out.Body = append(out.Body, account)
		}
		return nil
	})
	return out, err
}

func (s *server) createAccount(ctx context.Context, in *struct{ Body AccountCreate }) (*accountBody, error) {
	me, account := auth.From(ctx), in.Body
	noAccounts := func(ctx context.Context) error {
		return messages.Error(ctx, http.StatusForbidden, "no_accounts_without_allowance", nil)
	}
	if me.IsDependent() {
		return nil, noAccounts(ctx)
	}
	if account.Type == "" {
		account.Type = amounts.Bank
	}
	out := &accountBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		owner := me
		if account.UserID != nil && *account.UserID != "" {
			var err error
			if owner, err = privacy.CheckUser(ctx, tx, me, *account.UserID, true); err != nil {
				return err
			}
		}
		if owner.IsDependent() {
			return noAccounts(ctx)
		}
		if account.Iban != nil && *account.Iban != "" && !me.IsParent() {
			return messages.Error(ctx, http.StatusForbidden, "only_parents_set_iban", nil)
		}
		iban, err := checkedIBAN(ctx, tx, account.Iban, "")
		if err != nil {
			return err
		}
		row := q.Account{
			ID: db.NewID(), UserID: nullString{String: owner.ID, Valid: true},
			Name: nullString{String: account.Name, Valid: true}, Type: nullString{String: account.Type, Valid: true}, Iban: iban,
		}
		if err := tx.InsertAccount(ctx, q.InsertAccountParams(row)); err != nil {
			return err
		}
		out.Body, err = accountOf(ctx, tx, row)
		return err
	})
	return out, err
}

// ownAccount is get_own_account: for the owner, or someone they shared their finances with as EDIT.
func ownAccount(ctx context.Context, tx *q.Queries, id string) (q.Account, error) {
	return privacy.CheckAccount(ctx, tx, auth.From(ctx), id, true)
}

func (s *server) updateAccount(ctx context.Context, in *struct {
	AccountID string `path:"account_id"`
	Body      AccountUpdate
}) (*accountBody, error) {
	update := in.Body
	if update.Iban.Set && !auth.From(ctx).IsParent() {
		return nil, messages.Error(ctx, http.StatusForbidden, "only_parents_set_iban", nil)
	}
	out := &accountBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		account, err := ownAccount(ctx, tx, in.AccountID)
		if err != nil {
			return err
		}
		if update.Iban.Set {
			if account.Iban, err = checkedIBAN(ctx, tx, update.Iban.Value, account.ID); err != nil {
				return err
			}
		}
		if update.Name != nil {
			account.Name = nullString{String: *update.Name, Valid: true}
		}
		if update.Type != nil {
			account.Type = nullString{String: *update.Type, Valid: true}
		}
		err = tx.UpdateAccount(ctx, q.UpdateAccountParams{
			Name: account.Name, Type: account.Type, Iban: account.Iban, ID: account.ID,
		})
		if err != nil {
			return err
		}
		out.Body, err = accountOf(ctx, tx, account)
		return err
	})
	return out, err
}

// deleteAccount deletes the account with its bookings and bank lines, and answers it as it was.
func (s *server) deleteAccount(ctx context.Context, in *struct {
	AccountID string `path:"account_id"`
}) (*accountBody, error) {
	out := &accountBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		account, err := ownAccount(ctx, tx, in.AccountID)
		if err != nil {
			return err
		}
		if out.Body, err = accountOf(ctx, tx, account); err != nil {
			return err
		}
		if err := tx.DeleteBankRowsOfAccount(ctx, account.ID); err != nil {
			return err
		}
		if err := tx.DeleteTransactionsOfAccount(ctx, nullString{String: account.ID, Valid: true}); err != nil {
			return err
		}
		return tx.DeleteAccount(ctx, account.ID)
	})
	return out, err
}
