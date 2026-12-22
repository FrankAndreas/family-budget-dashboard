package api

// reconcile.py's routes: the payments a receipt could go onto, and linking, unlinking, listing and booking the lines of
// a bank statement.

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

// BookRow is what a booking from a bank line needs besides it.
type BookRow struct {
	CategoryID string `json:"category_id"`
}

type rowPath struct {
	TransactionID string `path:"transaction_id"`
	RowID         string `path:"row_id"`
}

// Seconds and fraction of midnight: digits beyond the microsecond are cut off
var midnightSeconds = regexp.MustCompile(`^(:00([.,](0{1,6}|0{6}\d*))?)?$`)

// queryDay is pydantic's date of a query parameter: a day, or a day and time at midnight.
func queryDay(value string) (time.Time, error) {
	_, err := parseDateTime(value)
	// The day as written: its zone doesn't move it
	m := dateTimePattern.FindStringSubmatch(value)
	if err != nil || (m[2] != "" && m[2] != "00:00") || !midnightSeconds.MatchString(m[3]) {
		return time.Time{}, huma.Error422UnprocessableEntity("validation failed",
			&huma.ErrorDetail{Location: "query.date", Message: "Input should be a valid date"})
	}
	return time.Parse("2006-01-02", m[1])
}

func (s *server) bankRowRoutes() {
	const link = "/api/v1/transactions/{transaction_id}/bank-rows/{row_id}"
	const rows, payments = "/api/v1/accounts/{account_id}/bank-rows", "/api/v1/accounts/{account_id}/payments"

	// For the receipt form: the bank bookings this receipt may have been paid with
	huma.Register(s.api, s.loggedIn("list_payments", http.MethodGet, payments), s.listPayments)
	for _, p := range s.api.OpenAPI().Paths[payments].Get.Parameters {
		if p.Name == "date" {
			p.Schema = &huma.Schema{Type: huma.TypeString, Format: "date"}
		}
	}

	huma.Register(s.api, s.loggedIn("link_row", http.MethodPost, link),
		func(ctx context.Context, in *rowPath) (*transactionBody, error) {
			me := auth.From(ctx)
			return s.save(ctx, true, func(ctx context.Context, tx *q.Queries) (bookings.Saved, error) {
				return bookings.Saved{ID: in.TransactionID}, bookings.Link(ctx, tx, me, in.TransactionID, in.RowID)
			})
		})
	huma.Register(s.api, s.loggedIn("unlink_row", http.MethodDelete, link),
		func(ctx context.Context, in *rowPath) (*transactionBody, error) {
			me := auth.From(ctx)
			return s.save(ctx, true, func(ctx context.Context, tx *q.Queries) (bookings.Saved, error) {
				return bookings.Saved{ID: in.TransactionID}, bookings.Unlink(ctx, tx, me, in.TransactionID, in.RowID)
			})
		})
	huma.Register(s.api, s.loggedIn("list_rows", http.MethodGet, rows), s.listRows)
	s.describeParameter(rows, "unlinked", &huma.Schema{Type: huma.TypeBoolean, Default: false})
	huma.Register(s.api, s.loggedIn("book_row", http.MethodPost, "/api/v1/bank-rows/{row_id}/book"),
		func(ctx context.Context, in *struct {
			RowID string `path:"row_id"`
			Body  BookRow
		}) (*transactionBody, error) {
			me := auth.From(ctx)
			return s.save(ctx, true, func(ctx context.Context, tx *q.Queries) (bookings.Saved, error) {
				return bookings.FromBankRow(ctx, tx, me, in.RowID, in.Body.CategoryID)
			})
		})
}

func (s *server) listPayments(ctx context.Context, in *struct {
	AccountID string  `path:"account_id"`
	Date      string  `query:"date" required:"true"`
	Total     float64 `query:"total" required:"true"`
}) (*transactionsBody, error) {
	day, err := queryDay(in.Date)
	if err != nil {
		return nil, err
	}
	out := &transactionsBody{}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		account, err := privacy.CheckAccount(ctx, tx, auth.From(ctx), in.AccountID, true)
		if err != nil {
			return err
		}
		found, err := reconcile.PaymentsForReceipt(ctx, tx, account, day, in.Total)
		if err != nil {
			return err
		}
		out.Body, err = annotated(ctx, tx, found)
		return err
	})
	return out, err
}

func (s *server) listRows(ctx context.Context, in *struct {
	AccountID string `path:"account_id"`
	Unlinked  string `query:"unlinked"`
	rawQuery
}) (*struct{ Body []BankRowListed }, error) {
	unlinked, err := in.boolean("unlinked")
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []BankRowListed }{}
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		if _, err := privacy.CheckAccount(ctx, tx, auth.From(ctx), in.AccountID, false); err != nil {
			return err
		}
		list := tx.BankRowsOfAccount
		if unlinked {
			list = tx.UnlinkedBankRowsOfAccount
		}
		rows, err := list(ctx, in.AccountID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out.Body = append(out.Body, BankRowListed{BankRowOut: bankRowOf(r), TransactionID: pointer(r.TransactionID)})
		}
		return nil
	})
	return out, err
}
