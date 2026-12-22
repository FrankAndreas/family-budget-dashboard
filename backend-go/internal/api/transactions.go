package api

// transactions_api.py's routes: the bookings of an account (the rules are in package bookings).

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/attachments"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

type transactionBody struct{ Body TransactionOut }

type transactionsBody struct{ Body []TransactionOut }

// boolQuery is pydantic's bool of a query parameter, false when not sent.
func boolQuery(name, value string) (bool, error) {
	switch strings.ToLower(value) {
	case "", "0", "off", "f", "false", "n", "no":
		return false, nil
	case "1", "on", "t", "true", "y", "yes":
		return true, nil
	}
	return false, huma.Error422UnprocessableEntity("validation failed",
		&huma.ErrorDetail{Location: "query." + name, Message: "Input should be a valid boolean"})
}

// booleanParameter describes a parameter read with boolQuery as the boolean it is: in the document only.
func (s *server) booleanParameter(path, name string) {
	for _, p := range s.api.OpenAPI().Paths[path].Get.Parameters {
		if p.Name == name {
			p.Schema = &huma.Schema{Type: huma.TypeBoolean, Default: false}
		}
	}
}

// annotated are the bookings with their states, as answered.
func annotated(ctx context.Context, tx *q.Queries, rows []q.Transaction) ([]TransactionOut, error) {
	found, err := reconcile.Annotate(ctx, tx, rows)
	if err != nil {
		return nil, err
	}
	return transactionsOut(ctx, tx, found)
}

// answerOf is the booking as answered; with its state, or (as create, delete and the month check answer) without.
func answerOf(ctx context.Context, tx *q.Queries, t q.Transaction, withState bool) (TransactionOut, error) {
	load := reconcile.Load
	if withState {
		load = reconcile.Annotate
	}
	found, err := load(ctx, tx, []q.Transaction{t})
	if err != nil {
		return TransactionOut{}, err
	}
	out, err := transactionsOut(ctx, tx, found)
	if err != nil {
		return TransactionOut{}, err
	}
	return out[0], nil
}

func answerByID(ctx context.Context, tx *q.Queries, id string, withState bool) (TransactionOut, error) {
	t, err := tx.TransactionByID(ctx, id)
	if err != nil {
		return TransactionOut{}, err
	}
	return answerOf(ctx, tx, t, withState)
}

// save runs a change of bookings in one transaction, answers the booking it saved, and then removes the files that the
// change left behind: after the commit, and so only with a failure logged, as the booking is saved.
func (s *server) save(
	ctx context.Context, withState bool, change func(ctx context.Context, tx *q.Queries) (bookings.Saved, error),
) (*transactionBody, error) {
	out := &transactionBody{}
	var saved bookings.Saved
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
		if saved, err = change(ctx, tx); err != nil {
			return err
		}
		out.Body, err = answerByID(ctx, tx, saved.ID, withState)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.removeFiles(saved.Remove)
	return out, nil
}

func (s *server) removeFiles(names []string) {
	if err := s.attachmentFiles().Files.Remove(names...); err != nil {
		slog.Error("A file of a saved booking could not be removed", "error", err)
	}
}

func (s *server) transactionRoutes() {
	const list, all, one = "/api/v1/accounts/{account_id}/transactions", "/api/v1/transactions",
		"/api/v1/transactions/{transaction_id}"
	huma.Register(s.api, s.loggedIn("get_transactions", http.MethodGet, list), s.getTransactions)
	s.booleanParameter(list, "open")
	huma.Register(s.api, s.loggedIn("get_transaction", http.MethodGet, one), s.getTransaction)
	huma.Register(s.api, s.loggedIn("create_transaction", http.MethodPost, all),
		func(ctx context.Context, in *struct{ Body TransactionCreate }) (*transactionBody, error) {
			me := auth.From(ctx)
			return s.save(ctx, false, func(ctx context.Context, tx *q.Queries) (bookings.Saved, error) {
				return bookings.Create(ctx, tx, me, in.Body.in())
			})
		})
	huma.Register(s.api, s.loggedIn("update_transaction", http.MethodPut, one),
		func(ctx context.Context, in *struct {
			TransactionID string `path:"transaction_id"`
			Body          TransactionUpdate
		}) (*transactionBody, error) {
			me := auth.From(ctx)
			return s.save(ctx, true, func(ctx context.Context, tx *q.Queries) (bookings.Saved, error) {
				return bookings.Update(ctx, tx, me, in.TransactionID, in.Body.change())
			})
		})
	huma.Register(s.api, s.loggedIn("delete_transaction", http.MethodDelete, one), s.deleteTransaction)
}

func (s *server) getTransactions(ctx context.Context, in *struct {
	AccountID string `path:"account_id"`
	Skip      int64  `query:"skip" default:"0"`
	Limit     int64  `query:"limit" default:"100"`
	Open      string `query:"open"`
}) (*transactionsBody, error) {
	open, err := boolQuery("open", in.Open)
	if err != nil {
		return nil, err
	}
	out := &transactionsBody{}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		// Check if user has access to this account (with privacy enforcement)
		if _, err := privacy.CheckAccount(ctx, tx, auth.From(ctx), in.AccountID, false); err != nil {
			return err
		}
		page := q.TransactionsPageParams{
			AccountID: sql.NullString{String: in.AccountID, Valid: true}, Limit: in.Limit, Offset: in.Skip,
		}
		if open {
			// All open points, however old: they are what is left to do
			page.Limit, page.Offset = -1, 0
		}
		rows, err := tx.TransactionsPage(ctx, page)
		if err != nil {
			return err
		}
		found, err := reconcile.Annotate(ctx, tx, rows)
		if err != nil {
			return err
		}
		if open {
			found = slices.DeleteFunc(found, func(t reconcile.Annotated) bool { return !reconcile.IsOpen(*t.State) })
		}
		out.Body, err = transactionsOut(ctx, tx, found)
		return err
	})
	return out, err
}

func (s *server) getTransaction(ctx context.Context, in *struct {
	TransactionID string `path:"transaction_id"`
}) (*transactionBody, error) {
	out := &transactionBody{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		notFound := messages.Error(ctx, http.StatusNotFound, "transaction_not_found", nil)
		t, err := tx.TransactionByID(ctx, in.TransactionID)
		if errors.Is(err, sql.ErrNoRows) {
			return notFound
		}
		if err != nil {
			return err
		}
		ok, err := attachments.CanAccess(ctx, tx, auth.From(ctx), t.ID, false)
		if err != nil {
			return err
		}
		if !ok {
			return notFound
		}
		out.Body, err = answerOf(ctx, tx, t, true)
		return err
	})
	return out, err
}

func (s *server) deleteTransaction(ctx context.Context, in *struct {
	TransactionID string `path:"transaction_id"`
}) (*transactionBody, error) {
	me := auth.From(ctx)
	out := &transactionBody{}
	var saved bookings.Saved
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
		// The answer shows the deleted booking with its items, attachments and bank lines
		saved, err = bookings.Delete(ctx, tx, me, in.TransactionID, func(t q.Transaction) (err error) {
			out.Body, err = answerOf(ctx, tx, t, false)
			return err
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	s.removeFiles(saved.Remove)
	return out, nil
}
