package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/importrules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

// The statuses of a row
const (
	ok        = "ok"
	duplicate = "duplicate"
	failed    = "error"
	skipped   = "skipped"
)

// Match is a booking a bank line could confirm.
type Match struct {
	ID          string  `json:"id"`
	Description *string `json:"description"`
	Date        string  `json:"date"`
	Amount      float64 `json:"amount"`
}

// Row is a checked row, as the preview shows it, and what booking it takes.
type Row struct {
	Line        int      `json:"line"`
	Status      string   `json:"status"`
	Errors      []string `json:"errors"`
	DuplicateOf *string  `json:"duplicate_of"`
	Note        *string  `json:"note"`
	bankcsv.Fields
	FileCategory string  `json:"file_category"`
	Rule         *string `json:"rule"`
	// Source is where a bank row's category came from; null for other files
	Source *string `json:"source"`
	// A bank line's candidates and the one it confirms (null: none), of a line that could be booked
	Matches *[]Match        `json:"matches,omitempty"`
	Match   json.RawMessage `json:"match,omitempty"`

	create          *create
	account         *q.Account
	booked, valuta  *stored.Date
	balance         *float64
	receiptExpected bool
	match           *q.Transaction
}

// create is the booking a row without errors makes.
type create struct {
	in       bookings.In
	category q.Category
	shares   finance.Shares
	// signed is the amount with its sign, as the booking stores it
	signed float64
}

var dateOnly = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// parseDate is parse_date: the date in naive UTC; false where Python raises ValueError, an error where it raises
// another (a time whose UTC is outside the years a date holds).
func parseDate(value string) (time.Time, bool, error) {
	parsed, valid := pytext.FromISO(value)
	switch {
	case !valid:
		return time.Time{}, false, nil
	// A date alone is booked at noon UTC, so it stays on that day in Switzerland
	case dateOnly.MatchString(value):
		return parsed.Wall.Add(12 * time.Hour), true, nil
	case parsed.Offset == nil:
		return parsed.Wall, true, nil
	}
	at := parsed.Wall.Add(-*parsed.Offset)
	if at.Year() < 1 || at.Year() > 9999 {
		return at, false, errors.New("a date out of range")
	}
	return at, true, nil
}

func text(ctx context.Context, key string, args messages.Args) string {
	return messages.Text(i18n.Of(ctx), key, args)
}

// check is one row's check_row.
func check(ctx context.Context, tx *q.Queries, l *lookups, r raw, seen map[string]int) (*Row, error) {
	// A bank line found its account by IBAN already (or carries why it didn't)
	out := &Row{Line: r.Line, Status: ok, Errors: append([]string{}, r.errors...), Fields: r.Fields}
	problem := func(key string, args messages.Args) { out.Errors = append(out.Errors, text(ctx, key, args)) }

	var date time.Time
	if r.Date == "" {
		problem("date_required", nil)
	} else {
		parsed, valid, err := parseDate(r.Date)
		if err != nil {
			return nil, err
		}
		if !valid {
			problem("date_format", messages.Args{"date": r.Date})
		}
		date = parsed
	}

	amount, isNumber := pytext.Float(r.Amount)
	switch {
	case !isNumber && r.Amount == "":
		problem("amount_required", nil)
	case !isNumber:
		problem("amount_format", messages.Args{"amount": r.Amount})
	case math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0:
		problem("amount_positive", nil)
	}

	var account *q.Account
	switch {
	case r.Bank:
		account = r.account
	case r.Account == "":
		problem("account_required", nil)
	default:
		found, why := l.account(ctx, r.Account, r.Owner)
		account = found
		if why != "" {
			out.Errors = append(out.Errors, why)
		}
	}

	var category *q.Category
	if found, known := l.categories[pytext.Key(r.Category)]; known {
		category = &found
	}
	switch {
	case r.Category == "":
		problem("category_required", nil)
	case category == nil:
		problem("unknown_category", messages.Args{"name": r.Category})
	default:
		// The name of the person's language, so the preview matches the category list
		out.Category = categoryName(ctx, *category)
	}
	if category != nil && category.SystemKey.String == seed.SettleUp {
		problem("settle_up_not_importable", nil)
		category = nil
	}

	// A transfer has no income/expense type to take the sign from, so the row says which way the money went
	isTransfer := category != nil && category.Type.String == amounts.Transfer
	direction := pytext.Key(out.Direction)
	switch {
	case isTransfer && direction == "":
		problem("direction_required", nil)
	case direction != "" && direction != "in" && direction != "out":
		problem("direction_format", messages.Args{"direction": out.Direction})
	// An expense row may say "in": money back in that category (a refund)
	case direction != "" && category != nil && !isTransfer && category.Type.String != amounts.Expense:
		problem("direction_transfers_only", nil)
	}
	if isTransfer && (out.For != "" || out.Shared != "" || out.Item != "") {
		problem("transfer_plain_only", nil)
	}

	var member, split, asset *string
	if out.For != "" {
		if found, known := l.children[pytext.Key(out.For)]; known {
			member = &found.id
		} else {
			problem("unknown_child", messages.Args{"name": out.For})
		}
	}
	if out.Shared != "" {
		if found, known := l.splits[pytext.Key(out.Shared)]; known {
			split = &found.ID
		} else {
			problem("unknown_split", messages.Args{"name": out.Shared})
		}
	}
	if out.Item != "" {
		if found, known := l.assets[pytext.Key(out.Item)]; known {
			asset = &found.ID
		} else {
			problem("unknown_investment", messages.Args{"name": out.Item})
		}
	}
	for _, field := range [2][2]string{{"description", out.Description}, {"reference", out.Reference}} {
		if utf8.RuneCountInString(field[1]) > maxText {
			problem("text_too_long", messages.Args{"field": field[0], "count": maxText})
		}
	}

	var shares finance.Shares
	if account != nil && category != nil {
		var err error
		if err = bookings.CheckMemberTag(ctx, tx, member, account.ID); err == nil {
			shares, err = bookings.CheckShared(ctx, tx, split, account.ID, category.Type.String)
		}
		if err == nil {
			err = bookings.CheckAsset(ctx, tx, l.me, asset, sql.NullString{})
		}
		var refusal *apierr.Error
		if errors.As(err, &refusal) {
			detail, isText := refusal.Detail.(string)
			if !isText {
				return nil, fmt.Errorf("a refusal without a text: %w", err)
			}
			out.Errors = append(out.Errors, detail)
		} else if err != nil {
			return nil, err
		}
	}
	out.account = account

	if len(out.Errors) > 0 {
		out.Status = failed
		return out, nil
	}

	value := amount
	if isTransfer && direction == "out" {
		value = -amount
	}
	refund := category.Type.String == amounts.Expense && direction == "in"
	signed := amounts.SignedAmount(value, category.Type.String, refund)
	reference := out.Reference
	twinDay := func(key string, t twin) {
		note := text(ctx, key, messages.Args{"date": t.day})
		out.Status, out.DuplicateOf, out.Note = duplicate, t.id, &note
	}
	found, known := l.references[reference]
	line, before := seen[reference]
	same, booked := l.bookings[sameBooking{account.ID, dayText(day(date)), signed, category.ID}]
	switch {
	case reference != "" && known:
		twinDay("duplicate_reference_booked", found)
	case reference != "" && before:
		note := text(ctx, "duplicate_reference_line", messages.Args{"line": line})
		out.Status, out.Note = duplicate, &note
	case booked:
		twinDay("duplicate_booked", same)
	}
	if reference != "" && !before {
		seen[reference] = r.Line
	}

	in := bookings.In{
		AccountID: account.ID, CategoryID: &category.ID, Amount: &value, Date: &date,
		MemberID: member, SplitID: split, AssetID: asset, Refund: refund,
	}
	if out.Description != "" {
		in.Description = &out.Description
	}
	if reference != "" {
		in.Reference = &reference
	}
	out.create = &create{in, *category, shares, signed}
	return out, nil
}

// adjust is import_rules.adjust: the row with the user's change or a matching rule applied; plus a problem and the
// rule's text.
func adjust(
	ctx context.Context, r raw, change *Change, l *lookups, rules []importrules.Rule,
) (raw, string, *string) {
	fileCategory, known := l.categories[pytext.Key(r.Category)]
	kind := ""
	if known {
		kind = fileCategory.Type.String
	}
	with := func(category q.Category) raw {
		out := r
		out.Category = categoryName(ctx, category)
		switch {
		case category.Type.String == amounts.Transfer:
			// The sign stays: an expense row is money out, an income row money in
			out.Direction = "in"
			if kind == amounts.Expense {
				out.Direction = "out"
			}
		case category.Type.String == amounts.Expense && kind == amounts.Income:
			// Money that came in, put into an expense category: a refund there
			out.Direction = "in"
		}
		return out
	}
	if change != nil {
		target, found := l.categories[pytext.Key(change.Category)]
		// By hand, money that came in may be put into an expense category (a refund); rules never do that
		allowed := (kind == amounts.Income || kind == amounts.Expense) && found &&
			target.SystemKey.String != seed.SettleUp &&
			(importrules.Fits(target, kind) || kind == amounts.Income && target.Type.String == amounts.Expense)
		if !allowed {
			return r, fmt.Sprintf("Can't change %s to %s", r.Category, change.Category), nil
		}
		return with(target), "", nil
	}
	if known && (fileCategory.SystemKey.String == seed.Unsorted || fileCategory.SystemKey.String == seed.OtherIncome) {
		if rule := importrules.Find(rules, importrules.NewText(r.Description), kind); rule != nil {
			name := rule.Text.String
			return with(rule.Category), "", &name
		}
	}
	return r, "", nil
}

// Checked is a file's rows, and whether it is a bank export.
type Checked struct {
	Rows []*Row
	Bank bool
}

// checkRows is check_file after the file is read: the rows checked against the database.
func checkRows(
	ctx context.Context, tx *q.Queries, me *auth.User, parsed []bankcsv.Row, bank bool, choices Choices,
) (Checked, error) {
	out := Checked{Bank: bank, Rows: []*Row{}}
	if bank {
		if err := privacy.ParentsOnly(ctx, me, "only_parents_import_bank"); err != nil {
			return out, err
		}
	}
	lines := map[string]bool{}
	for _, r := range parsed {
		lines[itoa(r.Line)] = true
	}
	var unknown *big.Int
	for line := range choices.Changes {
		n, valid := new(big.Int).SetString(line, 10)
		if valid && !lines[line] && (unknown == nil || n.Cmp(unknown) < 0) {
			unknown = n
		}
	}
	if unknown != nil {
		return out, refused(ctx, http.StatusBadRequest, "changes_unknown_line",
			messages.Args{"line": unknown.String()})
	}
	for _, change := range choices.Changes {
		if pyjson.Truthy(change.Remember) {
			if err := privacy.ParentsOnly(ctx, me, "only_parents_import_rules"); err != nil {
				return out, err
			}
			break
		}
	}
	l, err := load(ctx, tx, me)
	if err != nil {
		return out, err
	}
	rows := make([]raw, len(parsed))
	for i, r := range parsed {
		rows[i] = raw{Row: r}
	}
	if bank {
		l.findAccounts(ctx, rows)
	}
	rules, err := importrules.Load(ctx, tx)
	if err != nil {
		return out, err
	}
	longest := importrules.Longest(rules)
	expected := map[string]bool{}
	for _, rule := range rules {
		if rule.ReceiptExpected {
			expected[rule.Text.String] = true
		}
	}
	seen := map[string]int{}
	for _, r := range rows {
		if r.Skip {
			// A bank line with amount 0 (e.g. a closing without interest): shown, never booked
			note := text(ctx, "bank_zero_amount", nil)
			out.Rows = append(out.Rows, &Row{
				Line: r.Line, Status: skipped, Errors: []string{}, Note: &note, Fields: r.Fields, FileCategory: r.Category,
			})
			continue
		}
		var change *Change
		if found, chosen := choices.Changes[itoa(r.Line)]; chosen {
			change = &found
		}
		adjusted, problem, rule := adjust(ctx, r, change, l, longest)
		row, err := check(ctx, tx, l, adjusted, seen)
		if err != nil {
			return out, err
		}
		problems := []string{problem}
		// Any non-empty text is checked, so "   " is an error rather than silently ignored
		if change != nil && pyjson.Truthy(change.Remember) {
			remember, isText := change.Remember.(string)
			if !isText {
				return out, errors.New("a rule's text that is no text")
			}
			problems = append(problems, importrules.Problem(remember))
		}
		for _, p := range problems {
			if p != "" {
				row.Errors, row.Status = append(row.Errors, p), failed
			}
		}
		// The file's category by its name in the person's language when known, like the category list
		row.FileCategory = r.Category
		if known, found := l.categories[pytext.Key(r.Category)]; found {
			row.FileCategory = categoryName(ctx, known)
		}
		row.Rule = rule
		byRule := rule != nil && *rule != ""
		if r.Bank {
			source := "fallback"
			switch {
			case change != nil && change.Source == "ai":
				source = "ai"
			case change != nil:
				source = "change"
			case byRule:
				source = "rule"
			}
			row.Source = &source
		}
		if r.Bank {
			row.booked, row.valuta, row.balance = r.Booked, r.Valuta, r.Balance
		}
		// The rule that booked it expects a receipt (reconciliation)
		row.receiptExpected = byRule && expected[*rule]
		out.Rows = append(out.Rows, row)
	}
	if bank {
		if err := matchBookings(ctx, tx, out.Rows, choices.Matches); err != nil {
			return out, err
		}
	}
	return out, valid(out.Rows)
}

// valid refuses a row with half a surrogate pair from a JSON text: Python can't write it, neither into the answer nor
// into the database.
func valid(rows []*Row) error {
	for _, r := range rows {
		texts := append([]string{r.Date, r.Account, r.Owner, r.Category, r.Amount, r.Direction, r.Description, r.For,
			r.Shared, r.Item, r.Reference, r.FileCategory}, r.Errors...)
		if slices.ContainsFunc(texts, func(s string) bool { return !utf8.ValidString(s) }) {
			return errors.New("a text that is no UTF-8")
		}
	}
	return nil
}

// matchBookings gives each bookable bank line the bookings it could confirm ("matches") and the one it will ("match"):
// the parent's choice, else the best one no earlier line took. A booking is confirmed by one line at most.
func matchBookings(ctx context.Context, tx *q.Queries, rows []*Row, matches map[string]string) error {
	chosen, taken := map[string]string{}, map[string]bool{}
	for line, target := range matches {
		if target != "new" {
			chosen[line], taken[target] = target, true
		}
	}
	open := map[string][]q.Transaction{}
	for _, row := range rows {
		if row.Status != ok || row.account == nil {
			continue
		}
		line := itoa(row.Line)
		mine, isMine := chosen[line]
		isMine = isMine && mine != ""
		found := []q.Transaction{}
		if row.booked != nil {
			bookings, loaded := open[row.account.ID]
			if !loaded {
				var err error
				bookings, err = tx.TransactionsWithoutBankRow(ctx, sql.NullString{String: row.account.ID, Valid: true})
				if err != nil {
					return err
				}
				open[row.account.ID] = bookings
			}
			// Another line's choice is out; this line's own stays
			exclude := taken
			if isMine {
				delete(taken, mine)
			}
			found = reconcile.Candidates(bookings, *row.booked, row.create.signed, exclude)
			if isMine {
				taken[mine] = true
			}
		}
		list := make([]Match, len(found))
		for i, t := range found {
			var description *string
			if t.Description.Valid {
				description = &t.Description.String
			}
			list[i] = Match{t.ID, description, dayText(day(t.Date.V.Time)), money.FromStored(t.Amount.Int64)}
		}
		row.Matches = &list
		var target *q.Transaction
		switch {
		case matches[line] == "new":
		case isMine:
			at := slices.IndexFunc(found, func(t q.Transaction) bool { return t.ID == mine })
			if at < 0 {
				row.Errors, row.Status = append(row.Errors, text(ctx, "match_unknown", nil)), failed
				continue
			}
			target = &found[at]
		case len(found) > 0:
			target = &found[0]
		}
		row.Match = json.RawMessage("null")
		if target != nil {
			taken[target.ID] = true
			row.match = target
			id, err := json.Marshal(target.ID)
			if err != nil {
				return err
			}
			row.Match = id
		}
	}
	return nil
}
