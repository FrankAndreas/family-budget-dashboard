package reconcile_test

// The states, open points, candidates, payments, months, fitted amounts and items' totals Python computes for invented
// accounts (testdata, scripts/python-values.py).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/monthcheck"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
)

type ledger struct {
	Type     string
	Bookings []struct {
		ID                 string
		Amount             int64
		Date               string
		Reference          *string
		ReceiptExpected    bool `json:"receipt_expected"`
		Difference         *int64
		DifferenceAccepted bool `json:"difference_accepted"`
		Items              []int64
		Files              int
	}
	Rows []struct {
		ID          string
		Transaction *string
		Amount      int64
		BookedOn    string `json:"booked_on"`
	}
	Page    []string
	Page23  []string `json:"page_2_3"`
	States  map[string][]any
	Summary struct {
		OpenPoints   int     `json:"open_points"`
		NotConfirmed float64 `json:"not_confirmed"`
	}
	Months     []monthcheck.Month
	Candidates []struct {
		Day     *string
		Amount  float64
		Exclude []string
		IDs     []string
	}
	Payments []struct {
		Day   string
		Total float64
		IDs   []string
	}
}

type fit struct {
	Amount       int64
	Items, Lines []int64
	Fitted       int64
	Difference   *int64
	Added        [][]any
}

type apply struct {
	Amounts    []float64
	Categories []string
	Refused    string
	Total      int64
	Main       string
	Items      []int64
}

func values(t *testing.T) (out struct {
	Ledgers []ledger
	Fits    []fit
	Items   []apply
}) {
	t.Helper()
	raw, err := os.ReadFile("testdata/ledger.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func open(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func accountWith(t *testing.T, conn *sql.DB, kind string, categories ...string) {
	t.Helper()
	exec(t, conn, "INSERT INTO users (id, username, role, is_active) VALUES ('u', 'Muster', 'PARENT', 1)")
	exec(t, conn, "INSERT INTO accounts (id, user_id, name, type) VALUES ('a', 'u', 'Bank', ?)", kind)
	for _, c := range categories {
		exec(t, conn, "INSERT INTO categories (id, name, type) VALUES (?, ?, 'EXPENSE')", c, c)
	}
}

func fill(t *testing.T, conn *sql.DB, l ledger) {
	t.Helper()
	accountWith(t, conn, l.Type, "c")
	for _, b := range l.Bookings {
		exec(t, conn, `INSERT INTO transactions (id, account_id, category_id, amount, date, reference, receipt_expected,
			difference, difference_accepted) VALUES (?, 'a', 'c', ?, ?, ?, ?, ?, ?)`, b.ID, b.Amount, b.Date, b.Reference,
			b.ReceiptExpected, b.Difference, b.DifferenceAccepted)
		for i, cents := range b.Items {
			exec(t, conn, `INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id)
				VALUES (?, ?, ?, 'x', ?, 'c')`, fmt.Sprint(b.ID, "-", i), b.ID, i, cents)
		}
		for i := range b.Files {
			exec(t, conn, `INSERT INTO attachments (id, transaction_id, filename, content_type, size, sha256, created_at)
				VALUES (?, ?, 'f', 'x', 1, '0', '2026-09-01 00:00:00.000000')`, fmt.Sprint(b.ID, "-", i), b.ID)
		}
	}
	for _, r := range l.Rows {
		exec(t, conn, `INSERT INTO bank_rows (id, account_id, transaction_id, booked_on, text, amount, reference, imported_at)
			VALUES (?, 'a', ?, ?, 'x', ?, ?, '2026-09-30 00:00:00.000000')`, r.ID, r.Transaction, r.BookedOn, r.Amount, r.ID)
	}
}

func idsOf(found []q.Transaction) []string {
	out := []string{}
	for _, t := range found {
		out = append(out, t.ID)
	}
	return out
}

func day(t *testing.T, text string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", text)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestReconciliationAsPython(t *testing.T) {
	cases := values(t).Ledgers
	if len(cases) < 30 {
		t.Fatalf("%d ledgers", len(cases))
	}
	for n, l := range cases {
		conn := open(t)
		fill(t, conn, l)
		ctx := t.Context()
		err := db.InTx(ctx, conn, func(tx *q.Queries) error {
			check := func(what string, got, want any) {
				if !reflect.DeepEqual(got, want) {
					t.Errorf("ledger %d, %s: %v, want %v", n, what, got, want)
				}
			}
			account, err := tx.AccountByID(ctx, "a")
			if err != nil {
				return err
			}
			id := sql.NullString{String: "a", Valid: true}
			page, err := tx.TransactionsPage(ctx, q.TransactionsPageParams{AccountID: id, Limit: -1})
			if err != nil {
				return err
			}
			check("page", idsOf(page), l.Page)
			part, err := tx.TransactionsPage(ctx, q.TransactionsPageParams{AccountID: id, Limit: 3, Offset: 2})
			if err != nil {
				return err
			}
			check("part of the page", idsOf(part), l.Page23)
			annotated, err := reconcile.Annotate(ctx, tx, page)
			if err != nil {
				return err
			}
			states := map[string][]any{}
			for _, a := range annotated {
				var confirmation any
				if a.State.Confirmation != nil {
					confirmation = *a.State.Confirmation
				}
				states[a.ID] = []any{map[string]any{
					"confirmation": confirmation, "receipt_missing": a.State.ReceiptMissing, "differs": a.State.Differs,
				}, reconcile.IsOpen(*a.State)}
			}
			check("states", states, l.States)
			points, unconfirmed, err := reconcile.Summary(ctx, tx, account)
			if err != nil {
				return err
			}
			check("open points", points, l.Summary.OpenPoints)
			check("not confirmed", unconfirmed, l.Summary.NotConfirmed)
			months, err := monthcheck.Months(ctx, tx, "a")
			if err != nil {
				return err
			}
			slices.SortFunc(months, func(a, b monthcheck.Month) int { return strings.Compare(a.Month, b.Month) })
			check("months", months, l.Months)
			for _, c := range l.Candidates {
				var on *stored.Date
				if c.Day != nil {
					on = &stored.Date{Time: day(t, *c.Day)}
				}
				exclude := map[string]bool{}
				for _, x := range c.Exclude {
					exclude[x] = true
				}
				found, err := reconcile.CandidatesForLine(ctx, tx, account, on, c.Amount, exclude)
				if err != nil {
					return err
				}
				check(fmt.Sprint("candidates ", c.Day, c.Amount), idsOf(found), c.IDs)
			}
			for _, p := range l.Payments {
				found, err := reconcile.PaymentsForReceipt(ctx, tx, account, day(t, p.Day), p.Total)
				if err != nil {
					return err
				}
				check(fmt.Sprint("payments ", p.Day, p.Total), idsOf(found), p.IDs)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestFitAsPython(t *testing.T) {
	ctx := i18n.With(t.Context(), i18n.DE)
	for _, c := range values(t).Fits {
		conn := open(t)
		accountWith(t, conn, "BANK", "c")
		exec(t, conn, "INSERT INTO transactions (id, account_id, category_id, amount) VALUES ('t', 'a', 'c', ?)", c.Amount)
		for i, cents := range c.Items {
			exec(t, conn, `INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id)
				VALUES (?, 't', ?, 'x', ?, 'c')`, fmt.Sprint(i), i, cents)
		}
		for i, cents := range c.Lines {
			exec(t, conn, `INSERT INTO bank_rows (id, account_id, transaction_id, booked_on, text, amount, reference, imported_at)
				VALUES (?, 'a', 't', '2026-09-01', 'x', ?, ?, '2026-09-01 00:00:00.000000')`, fmt.Sprint(i), cents, fmt.Sprint(i))
		}
		err := db.InTx(ctx, conn, func(tx *q.Queries) error {
			booking, err := tx.TransactionByID(ctx, "t")
			if err != nil {
				return err
			}
			if err := reconcile.Fit(ctx, tx, &booking); err != nil {
				return err
			}
			if booking.Amount.Int64 != c.Fitted || booking.Difference.Valid != (c.Difference != nil) ||
				c.Difference != nil && booking.Difference.Int64 != *c.Difference {
				t.Errorf("%+v: %d %v", c, booking.Amount.Int64, booking.Difference)
			}
			items, err := tx.ItemsOfTransactions(ctx, []string{"t"})
			if err != nil {
				return err
			}
			added := [][]any{}
			for _, i := range items[len(c.Items):] {
				added = append(added, []any{float64(i.Position), i.Name, float64(i.Amount), i.CategoryID})
			}
			if !reflect.DeepEqual(added, c.Added) {
				t.Errorf("%+v: added %v", c, added)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestItemsTotalAndMainCategoryAsPython(t *testing.T) {
	ctx := i18n.With(t.Context(), i18n.DE)
	me := &auth.User{ID: "u", Role: auth.RoleParent, IsActive: true}
	for _, c := range values(t).Items {
		conn := open(t)
		accountWith(t, conn, "BANK", "a", "b", "c")
		lines := []bookings.Item{}
		for i, amount := range c.Amounts {
			lines = append(lines, bookings.Item{Name: "x", Amount: amount, CategoryID: c.Categories[i]})
		}
		err := db.InTx(ctx, conn, func(tx *q.Queries) error {
			var booking q.Transaction
			_, err := bookings.ApplyItems(ctx, tx, me, &booking, lines)
			var refused *apierr.Error
			if errors.As(err, &refused) {
				if refused.Detail != c.Refused {
					t.Errorf("%+v: refused %q", c, refused.Detail)
				}
				return nil
			}
			if err != nil || c.Refused != "" {
				return fmt.Errorf("%+v: %v", c, err)
			}
			if booking.Amount.Int64 != c.Total || booking.CategoryID.String != c.Main {
				t.Errorf("%+v: %d %s", c, booking.Amount.Int64, booking.CategoryID.String)
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
}

// counted counts the statements run.
type counted struct {
	q.DBTX
	queries int
}

func (c *counted) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.DBTX.QueryContext(ctx, query, args...)
}

func (c *counted) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.queries++
	return c.DBTX.QueryRowContext(ctx, query, args...)
}

// test_accounts_list_loads_states_in_few_queries: not one query per booking (50 bookings and 25 bank lines here).
func TestAccountsListLoadsStatesInFewQueries(t *testing.T) {
	conn := open(t)
	accountWith(t, conn, "BANK", "c")
	for i := range 50 {
		exec(t, conn, `INSERT INTO transactions (id, account_id, category_id, amount, date) VALUES (?, 'a', 'c', ?,
			'2026-09-01 12:00:00.000000')`, fmt.Sprint(i), -100*(i+1))
	}
	for i := range 25 {
		exec(t, conn, `INSERT INTO bank_rows (id, account_id, transaction_id, booked_on, text, amount, reference, imported_at)
			VALUES (?, 'a', ?, '2026-09-02', 'x', ?, ?, '2026-09-02 00:00:00.000000')`, fmt.Sprint(i), fmt.Sprint(i),
			-100*(i+1), fmt.Sprint(i))
	}
	ctx := t.Context()
	db := &counted{DBTX: conn}
	tx := q.New(db)
	account, err := tx.AccountByID(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := reconcile.Summary(ctx, tx, account); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.TransactionsPage(ctx, q.TransactionsPageParams{AccountID: sql.NullString{String: "a", Valid: true}, Limit: -1})
	if err != nil || len(rows) != 50 {
		t.Fatal(len(rows), err)
	}
	if _, err := reconcile.Annotate(ctx, tx, rows); err != nil {
		t.Fatal(err)
	}
	if db.queries >= 20 {
		t.Errorf("%d queries", db.queries)
	}
}

// reconcile.py's windows, at their edges: a line confirms a booking dated 30 days before it to 3 days after, a receipt's
// payment is 3 days before it to 30 days after.
func TestCandidateAndPaymentWindows(t *testing.T) {
	conn := open(t)
	accountWith(t, conn, "BANK", "c")
	base := day(t, "2026-09-15")
	for _, n := range []int{-31, -30, 3, 4} {
		exec(t, conn, "INSERT INTO transactions (id, account_id, category_id, amount, date) VALUES (?, 'a', 'c', -1000, ?)",
			fmt.Sprint("line", n), base.AddDate(0, 0, n).Format("2006-01-02")+" 12:00:00.000000")
	}
	for _, n := range []int{-4, -3, 30, 31} {
		id := fmt.Sprint("paid", n)
		exec(t, conn, `INSERT INTO transactions (id, account_id, category_id, amount, date) VALUES (?, 'a', 'c', -2000,
			'2026-09-15 12:00:00.000000')`, id)
		exec(t, conn, `INSERT INTO bank_rows (id, account_id, transaction_id, booked_on, text, amount, reference, imported_at)
			VALUES (?, 'a', ?, ?, 'x', -2000, ?, '2026-09-30 00:00:00.000000')`, id, id,
			base.AddDate(0, 0, n).Format("2006-01-02"), id)
	}
	ctx := t.Context()
	tx := q.New(conn)
	account, err := tx.AccountByID(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	found, err := reconcile.CandidatesForLine(ctx, tx, account, &stored.Date{Time: base}, -10, nil)
	if got := idsOf(found); err != nil || !slices.Equal(got, []string{"line3", "line-30"}) {
		t.Errorf("candidates %v %v", got, err)
	}
	found, err = reconcile.PaymentsForReceipt(ctx, tx, account, base, 20)
	if got := idsOf(found); err != nil || !slices.Equal(got, []string{"paid-3", "paid30"}) {
		t.Errorf("payments %v %v", got, err)
	}
}
