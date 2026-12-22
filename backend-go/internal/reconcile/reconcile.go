// Package reconcile is reconcile.py: receipts matched to bank rows, one booking per payment.
//
// A bank row (an imported statement line) confirms the booking it is linked to; a receipt gives the booking its items.
// The states are derived on read. They exist only on bank and savings accounts that have had a statement imported:
// before that, every booking would look unconfirmed. The functions read and write with tx.
package reconcile

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

const (
	// Tolerance: amounts this close still match, and a receipt's difference up to this doesn't warn.
	Tolerance = 1.00
	// A booking without a bank row is "no payment found" once a statement reaches this many days past its date
	noPaymentDays = 7
)

// The confirmations of a booking.
const (
	Confirmed    = "confirmed"
	PartlyPaid   = "partly_paid"
	NotConfirmed = "not_confirmed"
	NoPayment    = "no_payment"
)

// State is a booking's reconciliation state.
type State struct {
	// nil on an account without states
	Confirmation   *string `json:"confirmation" nullable:"true"`
	ReceiptMissing bool    `json:"receipt_missing"`
	Differs        bool    `json:"differs"`
}

// Annotated is a booking with its bank lines (by day), its receipt files and, once asked, its state.
type Annotated struct {
	q.Transaction
	BankRows    []q.BankRow
	Attachments []q.Attachment
	State       *State
}

// Load is the bookings with their bank lines and files, in the order given.
func Load(ctx context.Context, tx *q.Queries, transactions []q.Transaction) ([]Annotated, error) {
	rows := map[string][]q.BankRow{}
	files := map[string][]q.Attachment{}
	ids := make([]sql.NullString, len(transactions))
	for i, t := range transactions {
		ids[i] = sql.NullString{String: t.ID, Valid: true}
	}
	for part := range slices.Chunk(ids, db.Chunk) {
		found, err := tx.BankRowsOfTransactions(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, r := range found {
			rows[r.TransactionID.String] = append(rows[r.TransactionID.String], r)
		}
		attachments, err := tx.AttachmentsOfTransactions(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, a := range attachments {
			files[a.TransactionID.String] = append(files[a.TransactionID.String], a)
		}
	}
	out := make([]Annotated, len(transactions))
	for i, t := range transactions {
		out[i] = Annotated{Transaction: t, BankRows: rows[t.ID], Attachments: files[t.ID]}
	}
	return out, nil
}

// CoveredUntil is the day of the account's latest imported bank line; nil before the first import.
func CoveredUntil(ctx context.Context, tx *q.Queries, accountID string) (*stored.Date, error) {
	day, err := tx.CoveredUntil(ctx, accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &day, nil
}

func amount(n sql.NullInt64) float64 { return money.FromStored(n.Int64) }

// paid is the sum of the bank lines.
func paid(rows []q.BankRow) float64 {
	values := make([]float64, len(rows))
	for i, r := range rows {
		values[i] = money.FromStored(r.Amount)
	}
	return money.Cents(money.Sum(values...))
}

// hasStates: only bank and savings accounts have statements, and so states.
func hasStates(accountType string) bool {
	return accountType == amounts.Bank || accountType == amounts.Savings
}

// StateOf is state(): of a booking with its bank lines and files, on an account of this type whose statements reach
// covered (nil: none).
func StateOf(t Annotated, accountType string, covered *stored.Date) State {
	state := State{
		ReceiptMissing: t.ReceiptExpected && len(t.Attachments) == 0,
		Differs:        math.Abs(amount(t.Difference)) > Tolerance && !t.DifferenceAccepted,
	}
	if !hasStates(accountType) || covered == nil {
		return state
	}
	confirmation := NotConfirmed
	switch {
	case len(t.BankRows) > 0 && paid(t.BankRows) == money.Cents(amount(t.Amount)):
		confirmation = Confirmed
	case len(t.BankRows) > 0:
		confirmation = PartlyPaid
	case !covered.Before(swisstime.Day(t.Date.V.Time).AddDate(0, 0, noPaymentDays)):
		confirmation = NoPayment
	}
	state.Confirmation = &confirmation
	return state
}

// IsOpen is is_open: something is left to do.
func IsOpen(s State) bool {
	open := s.Confirmation != nil && *s.Confirmation != Confirmed
	return open || s.ReceiptMissing || s.Differs
}

// Annotate gives each booking its state.
func Annotate(ctx context.Context, tx *q.Queries, transactions []q.Transaction) ([]Annotated, error) {
	out, err := Load(ctx, tx, transactions)
	if err != nil {
		return nil, err
	}
	type account struct {
		kind    string
		covered *stored.Date
	}
	accounts := map[string]account{}
	for i := range out {
		id := out[i].AccountID.String
		found, ok := accounts[id]
		if !ok {
			row, err := tx.AccountByID(ctx, id)
			if err != nil {
				return nil, err // a booking belongs to an account
			}
			covered, err := CoveredUntil(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			found = account{row.Type.String, covered}
			accounts[id] = found
		}
		state := StateOf(out[i], found.kind, found.covered)
		out[i].State = &state
	}
	return out, nil
}

// Summary is the account's open points (open bookings and bank lines without booking) and the sum of the unconfirmed
// bookings.
func Summary(ctx context.Context, tx *q.Queries, account q.Account) (openPoints int, notConfirmed float64, err error) {
	covered, err := CoveredUntil(ctx, tx, account.ID)
	if err != nil || !hasStates(account.Type.String) || covered == nil {
		return 0, 0, err
	}
	rows, err := tx.TransactionsOfAccount(ctx, sql.NullString{String: account.ID, Valid: true})
	if err != nil {
		return 0, 0, err
	}
	bookings, err := Load(ctx, tx, rows)
	if err != nil {
		return 0, 0, err
	}
	unconfirmed := []float64{}
	for _, t := range bookings {
		state := StateOf(t, account.Type.String, covered)
		if IsOpen(state) {
			openPoints++
		}
		if c := state.Confirmation; c != nil && (*c == NotConfirmed || *c == NoPayment) {
			unconfirmed = append(unconfirmed, amount(t.Amount))
		}
	}
	unlinked, err := tx.CountUnlinkedBankRows(ctx, account.ID)
	return openPoints + int(unlinked), money.Cents(money.Sum(unconfirmed...)) + 0.0, err
}

// Fit gives a booking with bank rows the bank's amount. With items, the difference to the receipt's total becomes an
// item of its own ("Difference", in the booking's main category); a plain booking only within Tolerance. The item is
// written here; t's amount and difference are the caller's to write.
func Fit(ctx context.Context, tx *q.Queries, t *q.Transaction) error {
	id := sql.NullString{String: t.ID, Valid: true}
	rows, err := tx.BankRowsOfTransactions(ctx, []sql.NullString{id})
	if err != nil || len(rows) == 0 {
		return err
	}
	target := paid(rows)
	items, err := tx.ItemsOfTransactions(ctx, []string{t.ID})
	if err != nil {
		return err
	}
	stored := func() (sql.NullInt64, error) {
		cents, err := Cents(target)
		return sql.NullInt64{Int64: cents, Valid: true}, err
	}
	if len(items) == 0 {
		if math.Abs(target-amount(t.Amount)) <= Tolerance {
			t.Amount, err = stored()
		}
		return err
	}
	if target >= 0 {
		// Items are costs: money coming in can't be a receipt's payment
		return nil
	}
	values := make([]float64, len(items))
	for i, item := range items {
		values[i] = money.FromStored(item.Amount)
	}
	total := money.Cents(money.Sum(values...))
	difference := money.Cents(-target - total)
	if difference == 0 {
		t.Difference = sql.NullInt64{}
		return nil
	}
	cents, err := Cents(difference)
	if err != nil {
		return err
	}
	err = tx.InsertItem(ctx, q.InsertItemParams{
		ID: db.NewID(), TransactionID: t.ID, Position: int64(len(items)),
		Name: messages.Text(i18n.Of(ctx), "difference_item", nil), Amount: cents, CategoryID: t.CategoryID.String,
	})
	if err != nil {
		return err
	}
	t.Difference = sql.NullInt64{Int64: cents, Valid: true}
	t.Amount, err = stored()
	return err
}

// Cents is an amount as stored. One that no integer of cents holds (or no number) is a fault, as in Python.
func Cents(francs float64) (int64, error) {
	if !(math.Abs(francs) < math.MaxInt64/100) {
		return 0, errors.New("an amount too large to store")
	}
	return money.ToStored(francs), nil
}

func days(from, to stored.Date) int { return int(math.Round(to.Sub(from.Time).Hours() / 24)) }

func abs(n int) int { return max(n, -n) }

// ranked is a candidate with what sorts it: the exact amount first, then the nearest day.
type ranked struct {
	t        q.Transaction
	inexact  int
	distance int
}

func best(found []ranked) []q.Transaction {
	slices.SortStableFunc(found, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(a.inexact, b.inexact), cmp.Compare(a.distance, b.distance))
	})
	out := make([]q.Transaction, len(found))
	for i, f := range found {
		out[i] = f.t
	}
	return out
}

func inexact(a, b float64) int {
	if money.Cents(a) != money.Cents(b) {
		return 1
	}
	return 0
}

// CandidatesForLine are the bookings a bank line could confirm: on its account, no bank row yet, same direction, the
// amount within Tolerance, dated from 30 days before the line to 3 days after it. Exact amounts first, then the nearest
// date. exclude: bookings' ids; day nil: none.
func CandidatesForLine(
	ctx context.Context, tx *q.Queries, account q.Account, day *stored.Date, lineAmount float64, exclude map[string]bool,
) ([]q.Transaction, error) {
	if day == nil {
		return []q.Transaction{}, nil
	}
	bookings, err := tx.TransactionsWithoutBankRow(ctx, sql.NullString{String: account.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	return Candidates(bookings, *day, lineAmount, exclude), nil
}

// Candidates is CandidatesForLine among these bookings of the account (those without a bank row).
func Candidates(bookings []q.Transaction, day stored.Date, lineAmount float64, exclude map[string]bool) []q.Transaction {
	found := []ranked{}
	for _, t := range bookings {
		value := amount(t.Amount)
		if exclude[t.ID] || (value < 0) != (lineAmount < 0) || !(math.Abs(value-lineAmount) <= Tolerance) {
			continue
		}
		distance := days(day, swisstime.Day(t.Date.V.Time))
		if distance >= -30 && distance <= 3 {
			found = append(found, ranked{t, inexact(value, lineAmount), abs(distance)})
		}
	}
	return best(found)
}

// Payable are the account's bookings a receipt could go onto at all: expenses with a bank row and no items.
func Payable(ctx context.Context, tx *q.Queries, account q.Account) ([]Annotated, error) {
	bookings, err := tx.TransactionsWithBankRow(ctx, sql.NullString{String: account.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	loaded, err := Load(ctx, tx, bookings)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(bookings))
	for i, t := range bookings {
		ids[i] = t.ID
	}
	itemized := map[string]bool{}
	for part := range slices.Chunk(ids, db.Chunk) {
		items, err := tx.ItemsOfTransactions(ctx, part)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			itemized[item.TransactionID] = true
		}
	}
	return slices.DeleteFunc(loaded, func(t Annotated) bool { return itemized[t.ID] || amount(t.Amount) >= 0 }), nil
}

// Payment is a booking that may have paid a receipt, and how well: whether the amount differs, and the days between.
type Payment struct {
	q.Transaction
	Inexact, Days int
}

// Compare puts the better payment first: the exact amount, then the nearest day.
func (p Payment) Compare(other Payment) int {
	return cmp.Or(cmp.Compare(p.Inexact, other.Inexact), cmp.Compare(p.Days, other.Days))
}

// PaymentsAmong are those of payable (Payable's) that may have paid a receipt: the amount within Tolerance, paid from 3
// days before the receipt to 30 days after it. Exact amounts first, then the nearest date.
func PaymentsAmong(payable []Annotated, day time.Time, total float64) []Payment {
	found := []Payment{}
	for _, t := range payable {
		value := amount(t.Amount)
		// Not ">": a total that is no number fits every amount, as in Python
		if math.Abs(-value-total) > Tolerance {
			continue
		}
		// The lines come by day: the first is the earliest
		distance := days(stored.Date{Time: day}, t.BankRows[0].BookedOn)
		if distance >= -3 && distance <= 30 {
			found = append(found, Payment{t.Transaction, inexact(-value, total), abs(distance)})
		}
	}
	slices.SortStableFunc(found, Payment.Compare)
	return found
}

// PaymentsForReceipt are the bank bookings a receipt could go onto: PaymentsAmong the account's Payable.
func PaymentsForReceipt(
	ctx context.Context, tx *q.Queries, account q.Account, day time.Time, total float64,
) ([]q.Transaction, error) {
	payable, err := Payable(ctx, tx, account)
	if err != nil {
		return nil, err
	}
	payments := PaymentsAmong(payable, day, total)
	out := make([]q.Transaction, len(payments))
	for i, p := range payments {
		out[i] = p.Transaction
	}
	return out, nil
}
