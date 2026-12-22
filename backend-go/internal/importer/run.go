package importer

// The preview and the import. Reading the file and asking the AI happen outside the transaction.

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/importrules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

// Service imports files.
type Service struct {
	DB  *sql.DB
	AI  *ai.Service
	Now func() time.Time
}

// Balance is an account of a bank file: the balance of its latest line, next to the app's after the import.
type Balance struct {
	AccountID   string   `json:"account_id"`
	Account     *string  `json:"account"`
	FileBalance *float64 `json:"file_balance"`
	AppBalance  float64  `json:"app_balance"`
}

// Public is the checked file as the API gives it.
type Public struct {
	Rows       []*Row     `json:"rows"`
	OK         int        `json:"ok"`
	Duplicates int        `json:"duplicates"`
	Errors     int        `json:"errors"`
	Skipped    int        `json:"skipped"`
	Balances   *[]Balance `json:"balances,omitempty"`
}

// Suggestion is the AI's category for a line.
type Suggestion struct {
	Category string `json:"category"`
	Source   string `json:"source"`
}

// Asked is what became of asking the AI.
type Asked struct {
	Status      string                `json:"status"`
	Message     *string               `json:"message" nullable:"true"`
	Suggestions map[string]Suggestion `json:"suggestions"`
}

// Preview is the preview's answer.
type Preview struct {
	Public
	AI *Asked `json:"ai,omitempty"`
}

// Result is what an import did.
type Result struct {
	Imported int `json:"imported"`
	Skipped  int `json:"skipped"`
}

func balances(ctx context.Context, tx *q.Queries, rows []*Row) ([]Balance, error) {
	type when struct {
		day  stored.Date
		line int
	}
	latest, balance := map[string]when{}, map[string]float64{}
	added := map[string]float64{}
	accounts := []q.Account{}
	for _, row := range rows {
		if row.account == nil {
			continue
		}
		id := row.account.ID
		if !slices.ContainsFunc(accounts, func(a q.Account) bool { return a.ID == id }) {
			accounts = append(accounts, *row.account)
		}
		if row.balance != nil && row.booked != nil {
			at, seen := latest[id]
			if !seen || row.booked.After(at.day.Time) || row.booked.Equal(at.day.Time) && row.Line > at.line {
				latest[id], balance[id] = when{*row.booked, row.Line}, *row.balance
			}
		}
		if row.Status == ok {
			added[id] += row.create.signed
		}
	}
	out := make([]Balance, len(accounts))
	for i, a := range accounts {
		bookings, err := tx.TransactionsWithBankRow(ctx, sql.NullString{String: a.ID, Valid: true})
		if err != nil {
			return nil, err
		}
		confirmed := make([]float64, len(bookings))
		for j, t := range bookings {
			confirmed[j] = money.FromStored(t.Amount.Int64)
		}
		out[i] = Balance{AccountID: a.ID, AppBalance: money.Cents(money.Sum(confirmed...) + added[a.ID])}
		if a.Name.Valid {
			out[i].Account = &a.Name.String
		}
		if value, known := balance[a.ID]; known {
			out[i].FileBalance = &value
		}
		// No JSON has such a number: Python fails
		if !finite(out[i].AppBalance) || out[i].FileBalance != nil && !finite(*out[i].FileBalance) {
			return nil, errors.New("a balance that is no number")
		}
	}
	return out, nil
}

func finite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func public(ctx context.Context, tx *q.Queries, checked Checked) (Public, error) {
	out := Public{Rows: checked.Rows}
	for _, r := range checked.Rows {
		switch r.Status {
		case ok:
			out.OK++
		case duplicate:
			out.Duplicates++
		case failed:
			out.Errors++
		case skipped:
			out.Skipped++
		}
	}
	if !checked.Bank {
		return out, nil
	}
	found, err := balances(ctx, tx, checked.Rows)
	out.Balances = &found
	return out, err
}

// checked checks the parsed rows in a transaction of their own, which changes nothing.
func (s Service) checked(
	ctx context.Context, me *auth.User, rows []bankcsv.Row, bank bool, choices Choices,
) (checked Checked, out Public, err error) {
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		if checked, err = checkRows(ctx, tx, me, rows, bank, choices); err != nil {
			return err
		}
		out, err = public(ctx, tx, checked)
		return err
	})
	return checked, out, err
}

// Preview is preview_import. With askAI, the first preview of a bank file asks the AI once for the lines no rule
// recognises; the frontend sends its answers back as changes.
func (s Service) Preview(
	ctx context.Context, me *auth.User, file File, choices Choices, askAI bool,
) (Preview, error) {
	rows, bank, err := Parse(ctx, file)
	if err != nil {
		return Preview{}, err
	}
	checked, out, err := s.checked(ctx, me, rows, bank, choices)
	if err != nil || !bank || !askAI {
		return Preview{Public: out}, err
	}
	// Only rows that will be booked: an already booked one needs no suggestion
	open := []*Row{}
	for _, r := range checked.Rows {
		if r.Source != nil && *r.Source == "fallback" && r.Status == ok {
			open = append(open, r)
		}
	}
	var income string
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		category, err := seed.SystemCategory(ctx, tx, seed.OtherIncome)
		income = categoryName(ctx, category)
		return err
	})
	if err != nil {
		return Preview{}, err
	}
	// Each text once, in the order of the rows
	texts := func(moneyIn bool) []string {
		found, seen := []string{}, map[string]bool{}
		for _, r := range open {
			if (r.Category == income) == moneyIn && !seen[r.Description] {
				found, seen[r.Description] = append(found, r.Description), true
			}
		}
		return found
	}
	found, status, message, err := s.AI.Suggest(ctx, me, texts(false), texts(true))
	if err != nil {
		return Preview{}, err
	}
	asked := &Asked{Status: status, Message: message, Suggestions: map[string]Suggestion{}}
	changes := maps.Clone(choices.Changes)
	for _, r := range open {
		if category, suggested := found[r.Description]; suggested {
			asked.Suggestions[itoa(r.Line)] = Suggestion{category, "ai"}
			changes[itoa(r.Line)] = Change{Category: category, Source: "ai"}
		}
	}
	if len(asked.Suggestions) > 0 {
		_, out, err = s.checked(ctx, me, rows, bank, Choices{changes, choices.Matches})
	}
	return Preview{out, asked}, err
}

// included are the lines of include_duplicates.
func included(value string) map[string]bool {
	out := map[string]bool{}
	for _, part := range strings.Split(value, ",") {
		digits := pytext.Strip(part)
		isDigit := func(r rune) bool { _, ok := pytext.Digit(r); return ok }
		if digits == "" || strings.ContainsFunc(digits, func(r rune) bool { return !isDigit(r) }) {
			continue
		}
		if n, ok := pytext.Int(digits); ok {
			out[n.String()] = true
		}
	}
	return out
}

// Refused is the answer to a file with errors: nothing is booked.
type Refused struct {
	Message string `json:"message"`
	Public
}

// Run is run_import: the whole file is checked and booked in one transaction, or nothing is.
func (s Service) Run(
	ctx context.Context, me *auth.User, file File, choices Choices, includeDuplicates string,
) (Result, error) {
	rows, bank, err := Parse(ctx, file)
	if err != nil {
		return Result{}, err
	}
	// An import that has begun ends, also when the client hangs up
	ctx = context.WithoutCancel(ctx)
	include := included(includeDuplicates)
	var out Result
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		// Checked here, so two imports at once can't book a line twice
		checked, err := checkRows(ctx, tx, me, rows, bank, choices)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(checked.Rows, func(r *Row) bool { return r.Status == failed }) {
			detail, err := public(ctx, tx, checked)
			if err != nil {
				return err
			}
			return &apierr.Error{
				Status: http.StatusBadRequest, Detail: Refused{text(ctx, "file_has_errors", nil), detail},
			}
		}
		chosen := []*Row{}
		for _, r := range checked.Rows {
			if r.Status == ok || include[itoa(r.Line)] {
				chosen = append(chosen, r)
			}
		}
		if err := s.book(ctx, tx, chosen, bank); err != nil {
			return err
		}
		out = Result{Imported: len(chosen), Skipped: len(checked.Rows) - len(chosen)}
		return s.remember(ctx, tx, checked.Rows, choices.Changes)
	})
	return out, err
}

func (s Service) book(ctx context.Context, tx *q.Queries, rows []*Row, bank bool) error {
	known := map[string]bool{}
	if bank {
		references, err := tx.BankReferences(ctx)
		if err != nil {
			return err
		}
		for _, r := range references {
			known[r] = true
		}
	}
	for _, row := range rows {
		if row.match != nil {
			// The line confirms a booking that exists (a receipt typed in before the statement came)
			line, err := s.bankRow(row, row.match.AccountID.String, day(row.match.Date.V.Time))
			if err != nil {
				return err
			}
			if err := bookings.AddBankRow(ctx, tx, row.match.ID, line); err != nil {
				return err
			}
			continue
		}
		if row.create == nil {
			return errors.New("a line that can't be booked") // one of amount 0 asked for as a duplicate
		}
		c := row.create
		t, err := bookings.Book(ctx, tx, c.in, c.category, c.shares, row.receiptExpected)
		if err != nil {
			return err
		}
		// A line booked again on purpose (a duplicate included) keeps its first bank row
		if bank && !known[row.Reference] {
			line, err := s.bankRow(row, c.in.AccountID, day(*c.in.Date))
			if err != nil {
				return err
			}
			line.TransactionID = sql.NullString{String: t.ID, Valid: true}
			if err := tx.InsertBankRow(ctx, line); err != nil {
				return err
			}
			known[row.Reference] = true
		}
	}
	return nil
}

// bankRow is the statement line behind a booked bank row, kept as the proof that the money moved.
func (s Service) bankRow(row *Row, accountID string, booking stored.Date) (q.InsertBankRowParams, error) {
	out := q.InsertBankRowParams{
		ID: db.NewID(), AccountID: accountID, BookedOn: booking, Text: row.Description, Reference: row.Reference,
		ImportedAt: stored.Time{Time: s.Now().UTC().Truncate(time.Microsecond)},
	}
	if row.booked != nil {
		out.BookedOn = *row.booked
	}
	if row.valuta != nil {
		out.ValutaOn = stored.NullDate{V: *row.valuta, Valid: true}
	}
	var err error
	if out.Amount, err = reconcile.Cents(row.create.signed); err != nil {
		return out, err
	}
	if row.balance != nil {
		out.Balance.Valid = true
		out.Balance.Int64, err = reconcile.Cents(*row.balance)
	}
	return out, err
}

// remember saves the remembered rules with the bookings, so a failed import saves none.
func (s Service) remember(ctx context.Context, tx *q.Queries, rows []*Row, changes map[string]Change) error {
	l := &lookups{}
	if err := l.categoriesByName(ctx, tx); err != nil {
		return err
	}
	for _, row := range rows {
		change, changed := changes[strconv.Itoa(row.Line)]
		if !changed || !pyjson.Truthy(change.Remember) {
			continue
		}
		// A skipped line's text was never checked
		remember, isText := change.Remember.(string)
		category, found := l.categories[pytext.Key(row.Category)]
		if !isText || !found || !utf8.ValidString(remember) {
			return errors.New("a rule that can't be saved")
		}
		if err := importrules.Remember(ctx, tx, remember, category.ID, s.Now()); err != nil {
			return err
		}
	}
	return nil
}
