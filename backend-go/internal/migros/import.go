package migros

// The preview and the import (migros_import.py). Each article gets a category and tags from its article rule, else from
// the AI (first preview only), else Groceries. Each receipt goes onto the bank booking that paid it or is booked new, so
// a later bank import finds it. Both are stateless: the frontend sends its choices back with the file. The file is read
// and the AI asked outside the transaction.

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bookings"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pyjson"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reconcile"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

// MaxBytes is the largest file taken. There is no limit of rows, as in Python: a year of receipts has thousands.
const MaxBytes = 1024 * 1024

// maxName is the longest name of an item (schemas.ItemName).
const maxName = 120

// Service imports Migros receipts.
type Service struct {
	DB *sql.DB
	AI *ai.Service
}

// Article is what an article (by its normalised name) is booked as, and why: change, rule, ai or fallback.
type Article struct {
	CategoryID string   `json:"category_id"`
	TagIDs     []string `json:"tag_ids"`
	Source     string   `json:"source"`
}

// PreviewLine is a line of a receipt as shown. A discount takes the receipt's main category.
type PreviewLine struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	Amount     float64  `json:"amount"`
	CategoryID *string  `json:"category_id" nullable:"true"`
	TagIDs     []string `json:"tag_ids"`
	Source     string   `json:"source"`
}

// PreviewPayment is a bank booking a receipt may have been paid with.
type PreviewPayment struct {
	ID          string  `json:"id"`
	Description *string `json:"description" nullable:"true"`
	Date        string  `json:"date"`
	Amount      float64 `json:"amount"`
}

// Row is a receipt as previewed.
type Row struct {
	Key      string           `json:"key"`
	Date     string           `json:"date"`
	Time     string           `json:"time"`
	Store    string           `json:"store"`
	Total    float64          `json:"total"`
	Lines    []PreviewLine    `json:"lines"`
	Payments []PreviewPayment `json:"payments"`
	Payment  string           `json:"payment"`
	// AccountID is what the person chose, whatever its kind, or the default
	AccountID any     `json:"account_id"`
	Error     *string `json:"error" nullable:"true"`
	Status    string  `json:"status"`
	Include   bool    `json:"include"`
}

// Account is an account the importer may book on.
type Account struct {
	ID   string  `json:"id"`
	Name *string `json:"name" nullable:"true"`
}

// Asked is what became of asking the AI.
type Asked struct {
	Status  string  `json:"status"`
	Message *string `json:"message" nullable:"true"`
}

// Preview is the preview's answer.
type Preview struct {
	Receipts       []*Row             `json:"receipts"`
	Articles       map[string]Article `json:"articles"`
	Accounts       []Account          `json:"accounts"`
	NewSuggestions int                `json:"new_suggestions"`
	AI             *Asked             `json:"ai" nullable:"true"`
}

// Result is what an import did.
type Result struct {
	OntoPayments int `json:"onto_payments"`
	Booked       int `json:"booked"`
	Suggestions  int `json:"suggestions"`
}

const (
	statusNew      = "new"
	statusMaybe    = "maybe_booked"
	statusImported = "imported"
	statusError    = "error"

	discount = "discount"
)

func refused(ctx context.Context, status int, key string) error {
	return messages.Error(ctx, status, key, nil)
}

// file is read_file: the receipts of an uploaded file.
func file(ctx context.Context, data []byte) ([]Receipt, error) {
	if len(data) > MaxBytes {
		return nil, refused(ctx, http.StatusBadRequest, "file_too_large")
	}
	text, ok := bankcsv.Decode(data)
	if !ok || !IsMigros(text) {
		return nil, refused(ctx, http.StatusBadRequest, "migros_file_unknown")
	}
	found, err := Read(ctx, text)
	if err == nil && len(found) == 0 {
		err = refused(ctx, http.StatusBadRequest, "file_empty")
	}
	return found, err
}

// choices are what the preview sends back: by article and by receipt's key, only what the person changed.
type choices struct{ articles, receipts *pyjson.Object }

func parseChoices(ctx context.Context, text string) (choices, error) {
	out := choices{&pyjson.Object{}, &pyjson.Object{}}
	if pytext.Strip(text) == "" {
		return out, nil
	}
	bad := refused(ctx, http.StatusBadRequest, "migros_choices_invalid")
	value, err := pyjson.Loads(text)
	// Python's RecursionError is no ValueError: the request fails
	if errors.Is(err, pyjson.ErrTooDeep) {
		return out, err
	}
	data, ok := value.(*pyjson.Object)
	if err != nil || !ok {
		return out, bad
	}
	for key, target := range map[string]**pyjson.Object{"articles": &out.articles, "receipts": &out.receipts} {
		found, present := data.Values[key]
		if !present {
			continue
		}
		if *target, ok = found.(*pyjson.Object); !ok {
			return out, bad
		}
	}
	return out, nil
}

// errType is a value Python can't take where it stands (a TypeError or AttributeError: the request fails).
var errType = errors.New("a choice of the wrong kind")

// chosenTags are the tag ids of an article's choice, each once; known says whether all of them are tags.
func chosenTags(value any, tags map[string]bool) (ids []string, known bool, err error) {
	if !pyjson.Truthy(value) {
		return []string{}, true, nil
	}
	var values []any
	switch v := value.(type) {
	case []any:
		values = v
	case *pyjson.Object:
		for _, key := range v.Keys {
			values = append(values, key)
		}
	case string: // its letters: no tag's id
		return nil, false, nil
	default:
		return nil, false, errType
	}
	known = true
	ids = []string{}
	for _, value := range values {
		switch value.(type) {
		case []any, *pyjson.Object:
			return nil, false, errType
		}
		id, isText := value.(string)
		if !isText || !tags[id] {
			known = false
		} else if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, known, nil
}

// lookups are what the articles are checked against.
type lookups struct {
	categories map[string]bool // the expense categories
	tags       map[string]bool
	rules      articlerules.Rules
	fallback   string
}

func load(ctx context.Context, tx *q.Queries) (l lookups, err error) {
	l = lookups{categories: map[string]bool{}, tags: map[string]bool{}}
	if l.rules, err = articlerules.Load(ctx, tx); err != nil {
		return l, err
	}
	categories, err := tx.Categories(ctx)
	if err != nil {
		return l, err
	}
	for _, c := range categories {
		if c.Type.String == amounts.Expense {
			l.categories[c.ID] = true
		}
		if l.fallback == "" && c.DefaultKey.String == "GROCERIES" {
			l.fallback = c.ID
		}
	}
	if l.fallback == "" {
		unsorted, err := seed.SystemCategory(ctx, tx, seed.Unsorted)
		if err != nil {
			return l, err
		}
		l.fallback = unsorted.ID
	}
	tags, err := tx.Tags(ctx)
	if err != nil {
		return l, err
	}
	for _, t := range tags {
		l.tags[t.ID] = true
	}
	return l, nil
}

// articles is what every article of the receipts is booked as.
type articles struct {
	of    map[string]Article
	names map[string]string // as first written
	// ask are the names no rule and no choice knows, on receipts that can be imported
	ask []string
}

// articlesOf is articles_of; suggested are the AI's answers by name. The AI isn't asked about articles only on receipts
// in skip (already imported, or not importable).
func articlesOf(
	ctx context.Context, l lookups, found []Receipt, chosen *pyjson.Object, suggested map[string]ai.Article,
	skip map[string]bool,
) (articles, error) {
	out := articles{of: map[string]Article{}, names: map[string]string{}, ask: []string{}}
	keys, importable := []string{}, map[string]bool{}
	for _, receipt := range found {
		for _, line := range receipt.Lines {
			if line.Amount < 0 {
				continue
			}
			key := pytext.Key(line.Name)
			if _, known := out.names[key]; !known {
				out.names[key], keys = line.Name, append(keys, key)
			}
			if !skip[receipt.Key] {
				importable[key] = true
			}
		}
	}
	bad := refused(ctx, http.StatusBadRequest, "migros_choices_invalid")
	open := []string{}
	for _, key := range keys {
		rule := l.rules[key]
		if choice, ok := chosen.Values[key].(*pyjson.Object); ok {
			source := choice.Get("source")
			if source == "change" || source == "ai" {
				var category string
				switch id := choice.Get("category_id").(type) {
				case []any, *pyjson.Object:
					return out, errType
				case string:
					category = id
				}
				if !l.categories[category] {
					return out, bad
				}
				tags, known, err := chosenTags(choice.Get("tag_ids"), l.tags)
				if err != nil {
					return out, err
				}
				if !known {
					return out, bad
				}
				if source == "change" || rule == nil {
					out.of[key] = Article{category, tags, source.(string)}
					continue
				}
			}
		}
		if rule != nil {
			out.of[key] = Article{rule.CategoryID, append([]string{}, rule.TagIDs...), "rule"}
		} else {
			open = append(open, key)
		}
	}
	for _, key := range open {
		name := out.names[key]
		if importable[key] {
			out.ask = append(out.ask, name)
		}
		// The AI's answer is checked again here: a category or tag may be gone since it was asked
		s, ok := suggested[name]
		if ok && l.categories[s.CategoryID] && !slices.ContainsFunc(s.TagIDs, func(id string) bool { return !l.tags[id] }) {
			out.of[key] = Article{s.CategoryID, s.TagIDs, "ai"}
		} else {
			out.of[key] = Article{l.fallback, []string{}, "fallback"}
		}
	}
	return out, nil
}

// linesOf are the receipt's lines as shown: the articles, then the discounts.
func linesOf(receipt Receipt, of map[string]Article) []PreviewLine {
	shown, discounts := []PreviewLine{}, []Line{}
	perCategory, order := map[string]float64{}, []string{}
	for _, line := range receipt.Lines {
		if line.Amount < 0 {
			discounts = append(discounts, line)
			continue
		}
		key := pytext.Key(line.Name)
		a := of[key]
		category := a.CategoryID
		shown = append(shown, PreviewLine{key, line.Name, line.Amount, &category, a.TagIDs, a.Source})
		if _, seen := perCategory[category]; !seen {
			order = append(order, category)
		}
		perCategory[category] += line.Amount
	}
	// Discounts take the category with the largest amount on the receipt
	var main *string
	for _, category := range order {
		if main == nil || perCategory[category] > perCategory[*main] {
			main = &category
		}
	}
	for _, line := range discounts {
		shown = append(shown, PreviewLine{pytext.Key(line.Name), line.Name, line.Amount, main, []string{}, discount})
	}
	return shown
}

func writableAccounts(ctx context.Context, tx *q.Queries, me *auth.User) ([]q.Account, error) {
	rows, err := tx.AllUsers(ctx)
	if err != nil {
		return nil, err
	}
	writable := map[string]bool{}
	for _, row := range rows {
		level, err := privacy.Access(ctx, tx, me, auth.FromRow(row))
		if err != nil {
			return nil, err
		}
		writable[row.ID] = level.CanWrite()
	}
	accounts, err := privacy.AccessibleAccounts(ctx, tx, me)
	return slices.DeleteFunc(accounts, func(a q.Account) bool { return !writable[a.UserID.String] }), err
}

// booked is a booking that may be a receipt booked another way (a photo, a forwarded mail).
type booked struct {
	at     time.Time
	amount float64
}

// otherwise are the bookings on the accounts that have items and say Migros, but weren't imported from an export.
func otherwise(ctx context.Context, tx *q.Queries, accounts []q.Account) ([]booked, error) {
	ids := make([]sql.NullString, len(accounts))
	for i, a := range accounts {
		ids[i] = sql.NullString{String: a.ID, Valid: true}
	}
	transactions, err := tx.TransactionsOfAccounts(ctx, ids)
	if err != nil {
		return nil, err
	}
	said := slices.DeleteFunc(transactions, func(t q.Transaction) bool {
		return !strings.Contains(pytext.Casefold(t.Description.String), "migros") ||
			strings.HasPrefix(t.Reference.String, "migros:") || !t.Date.Valid
	})
	out := []booked{}
	for part := range slices.Chunk(said, db.Chunk) {
		ids := make([]string, len(part))
		for i, t := range part {
			ids[i] = t.ID
		}
		items, err := tx.ItemsOfTransactions(ctx, ids)
		if err != nil {
			return nil, err
		}
		itemized := map[string]bool{}
		for _, item := range items {
			itemized[item.TransactionID] = true
		}
		for _, t := range part {
			if itemized[t.ID] {
				out = append(out, booked{t.Date.V.Time, money.FromStored(t.Amount.Int64)})
			}
		}
	}
	return out, nil
}

// maybeBooked says whether the receipt is booked another way already: the same Swiss day, the same total.
func maybeBooked(found []booked, receipt Receipt) (bool, error) {
	utc, err := receipt.UTC()
	if err != nil {
		return false, err
	}
	start := utc.Add(-24 * time.Hour)
	end := start.Add(48 * time.Hour)
	if err := errors.Join(inYears(start), inYears(end)); err != nil {
		return false, err
	}
	day := receipt.When.Format(time.DateOnly)
	return slices.ContainsFunc(found, func(b booked) bool {
		return !b.at.Before(start) && !b.at.After(end) && swisstime.Day(b.at).Format(time.DateOnly) == day &&
			math.Abs(-b.amount-receipt.Total()) <= reconcile.Tolerance
	}), nil
}

// alreadyImported are the keys of receipts booked before: by this import, or by the converter.
func alreadyImported(ctx context.Context, tx *q.Queries, found []Receipt) (map[string]bool, error) {
	rows, err := tx.MigrosReferences(ctx)
	if err != nil {
		return nil, err
	}
	references := make([]string, len(rows))
	for i, r := range rows {
		references[i] = r.String
	}
	slices.Sort(references)
	out := map[string]bool{}
	for _, r := range found {
		_, imported := slices.BinarySearch(references, r.Key)
		prefix := r.ConverterPrefix()
		at, _ := slices.BinarySearch(references, prefix)
		if imported || at < len(references) && strings.HasPrefix(references[at], prefix) {
			out[r.Key] = true
		}
	}
	return out, nil
}

// open is a receipt that can be booked: its row, its payments (the best first) and the person's choice.
type open struct {
	receipt  Receipt
	row      *Row
	payments []reconcile.Payment
	choice   *pyjson.Object
}

// assign says which payment each ticked receipt goes onto. A payment the person chose wins; the others get the free
// payments, the best fits across the whole file first, so a near amount never takes another receipt's exact one.
func assign(ctx context.Context, rows []open, chosen map[string]any) (map[string]reconcile.Payment, error) {
	taken, claimed := map[string]reconcile.Payment{}, map[string]bool{}
	for _, o := range rows {
		wanted, ok := chosen[o.receipt.Key]
		if !o.row.Include || !ok || wanted == "new" {
			continue
		}
		id, isText := wanted.(string)
		at := slices.IndexFunc(o.payments, func(p reconcile.Payment) bool { return p.ID == id })
		if !isText || at < 0 || claimed[id] {
			return nil, refused(ctx, http.StatusBadRequest, "migros_payment_taken")
		}
		taken[o.receipt.Key], claimed[id] = o.payments[at], true
	}
	type pair struct {
		payment reconcile.Payment
		key     string
	}
	pairs := []pair{}
	for _, o := range rows {
		if _, ok := chosen[o.receipt.Key]; ok || !o.row.Include {
			continue
		}
		for _, p := range o.payments {
			pairs = append(pairs, pair{p, o.receipt.Key})
		}
	}
	// Stable: of two that fit alike the receipt that comes first
	slices.SortStableFunc(pairs, func(a, b pair) int { return a.payment.Compare(b.payment) })
	for _, p := range pairs {
		if _, has := taken[p.key]; !has && !claimed[p.payment.ID] {
			taken[p.key], claimed[p.payment.ID] = p.payment, true
		}
	}
	return taken, nil
}

// checked is checked(): the receipts with their lines, payment, account and state, and the articles.
func checked(
	ctx context.Context, tx *q.Queries, me *auth.User, found []Receipt, chosen choices,
	suggested map[string]ai.Article,
) (Preview, articles, error) {
	out := Preview{Receipts: []*Row{}, Accounts: []Account{}}
	var none articles
	imported, err := alreadyImported(ctx, tx, found)
	if err != nil {
		return out, none, err
	}
	skip := map[string]bool{}
	for _, r := range found {
		if imported[r.Key] || r.Total() <= 0 {
			skip[r.Key] = true
		}
	}
	l, err := load(ctx, tx)
	if err != nil {
		return out, none, err
	}
	a, err := articlesOf(ctx, l, found, chosen.articles, suggested, skip)
	if err != nil {
		return out, none, err
	}
	accounts, err := writableAccounts(ctx, tx, me)
	if err != nil {
		return out, none, err
	}
	other, err := otherwise(ctx, tx, accounts)
	if err != nil {
		return out, none, err
	}
	payable := make([][]reconcile.Annotated, len(accounts))
	for i, account := range accounts {
		if payable[i], err = reconcile.Payable(ctx, tx, account); err != nil {
			return out, none, err
		}
	}
	rows := []open{}
	for _, receipt := range found {
		row := &Row{
			Key: receipt.Key, Date: receipt.When.Format(time.DateOnly), Time: receipt.When.Format(time.TimeOnly),
			Store: receipt.Store, Total: receipt.Total(), Lines: linesOf(receipt, a.of), Payments: []PreviewPayment{},
			Payment: "new",
		}
		out.Receipts = append(out.Receipts, row)
		if row.Total <= 0 {
			text := messages.Text(i18n.Of(ctx), "items_sum_positive", nil)
			row.Status, row.Error = statusError, &text
			continue
		}
		if imported[receipt.Key] {
			row.Status = statusImported
			continue
		}
		choice := &pyjson.Object{}
		if value := chosen.receipts.Values[receipt.Key]; pyjson.Truthy(value) {
			var ok bool
			if choice, ok = value.(*pyjson.Object); !ok {
				return out, none, errType
			}
		}
		maybe, err := maybeBooked(other, receipt)
		if err != nil {
			return out, none, err
		}
		row.Status = statusNew
		if maybe {
			row.Status = statusMaybe
		}
		row.Include = row.Status == statusNew
		if include := choice.Get("include"); include != nil {
			row.Include = pyjson.Truthy(include)
		}
		payments := []reconcile.Payment{}
		for i := range accounts {
			payments = append(payments, reconcile.PaymentsAmong(payable[i], receipt.When.Truncate(24*time.Hour), row.Total)...)
		}
		slices.SortStableFunc(payments, reconcile.Payment.Compare)
		for _, p := range payments {
			row.Payments = append(row.Payments, payment(p))
		}
		rows = append(rows, open{receipt, row, payments, choice})
	}
	wanted := map[string]any{}
	for _, key := range chosen.receipts.Keys {
		if choice, ok := chosen.receipts.Values[key].(*pyjson.Object); ok {
			if value := choice.Get("payment"); pyjson.Truthy(value) {
				wanted[key] = value
			}
		}
	}
	taken, err := assign(ctx, rows, wanted)
	if err != nil {
		return out, none, err
	}
	out.Articles = a.of
	for _, account := range accounts {
		shown := Account{ID: account.ID}
		if account.Name.Valid {
			shown.Name = &account.Name.String
		}
		out.Accounts = append(out.Accounts, shown)
	}
	fill(me, accounts, rows, taken)
	used := usedKeys(out.Receipts, func(*Row) bool { return true })
	for _, key := range used {
		if source := a.of[key].Source; source == "change" || source == "ai" {
			out.NewSuggestions++
		}
	}
	return out, a, nil
}

func payment(p reconcile.Payment) PreviewPayment {
	out := PreviewPayment{
		ID: p.ID, Date: swisstime.Day(p.Date.V.Time).Format(time.DateOnly), Amount: money.FromStored(p.Amount.Int64),
	}
	if p.Description.Valid {
		out.Description = &p.Description.String
	}
	return out
}

// fill sets each open receipt's payment and account. A receipt booked new goes where the newest matched one went
// (receipts are newest first), else to the person's first own bank account.
func fill(me *auth.User, accounts []q.Account, rows []open, taken map[string]reconcile.Payment) {
	var fallback any
	for _, o := range rows {
		if p, ok := taken[o.receipt.Key]; ok {
			fallback = p.AccountID.String
			break
		}
	}
	if fallback == nil {
		at := slices.IndexFunc(accounts, func(a q.Account) bool {
			return a.UserID.String == me.ID && a.Type.String == amounts.Bank
		})
		if len(accounts) > 0 {
			fallback = accounts[max(at, 0)].ID
		}
	}
	for _, o := range rows {
		if p, ok := taken[o.receipt.Key]; ok {
			o.row.Payment = p.ID
		}
		o.row.AccountID = o.choice.Get("account_id")
		if !pyjson.Truthy(o.row.AccountID) {
			o.row.AccountID = fallback
		}
	}
}

// usedKeys are the articles (not the discounts) of the ticked receipts that wanted takes, each once, sorted.
func usedKeys(rows []*Row, wanted func(*Row) bool) []string {
	keys := []string{}
	for _, row := range rows {
		if !row.Include || !wanted(row) {
			continue
		}
		for _, line := range row.Lines {
			if line.Source != discount {
				keys = append(keys, line.Key)
			}
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// jsonable is a value of the choices as the answer can carry it; an error where Python's answer can't.
func jsonable(value any) (any, error) {
	bad := errors.New("a value no answer can carry")
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, bad
		}
	case string:
		if !utf8.ValidString(v) {
			return nil, bad
		}
	case *big.Int:
		return v, nil
	case []any:
		out := make([]any, len(v))
		for i := range v {
			var err error
			if out[i], err = jsonable(v[i]); err != nil {
				return nil, err
			}
		}
		return out, nil
	case *pyjson.Object:
		out := map[string]any{}
		for _, key := range v.Keys {
			inner, err := jsonable(v.Values[key])
			if err != nil || !utf8.ValidString(key) {
				return nil, bad
			}
			out[key] = inner
		}
		return out, nil
	}
	return value, nil
}

// answered makes the preview ready to be written.
func answered(p Preview) (Preview, error) {
	var err error
	for _, row := range p.Receipts {
		if row.AccountID, err = jsonable(row.AccountID); err != nil {
			return Preview{}, err
		}
	}
	return p, nil
}

// read checks who imports, reads the file and the choices, in Python's order.
func read(ctx context.Context, me *auth.User, data []byte, sent string) ([]Receipt, choices, error) {
	var none choices
	if err := privacy.ParentsOnly(ctx, me, "only_parents_import_migros"); err != nil {
		return nil, none, err
	}
	found, err := file(ctx, data)
	if err != nil {
		return nil, none, err
	}
	chosen, err := parseChoices(ctx, sent)
	return found, chosen, err
}

// Preview is preview_migros. It writes nothing but the count of the AI's reads. With askAI, the first preview asks the AI
// once for the articles no rule knows; the frontend sends its answers back as the articles.
func (s Service) Preview(ctx context.Context, me *auth.User, data []byte, sent string, askAI bool) (Preview, error) {
	found, chosen, err := read(ctx, me, data, sent)
	if err != nil {
		return Preview{}, err
	}
	var out Preview
	var a articles
	check := func(suggested map[string]ai.Article) error {
		return db.InTx(ctx, s.DB, func(tx *q.Queries) error {
			out, a, err = checked(ctx, tx, me, found, chosen, suggested)
			return err
		})
	}
	if err := check(nil); err != nil || !askAI {
		if err != nil {
			return Preview{}, err
		}
		return answered(out)
	}
	suggested, status, message, err := s.AI.SuggestArticles(ctx, me, a.ask)
	if err != nil {
		return Preview{}, err
	}
	if len(suggested) > 0 {
		if err := check(suggested); err != nil {
			return Preview{}, err
		}
	}
	out.AI = &Asked{status, message}
	return answered(out)
}

// Run is run_migros: the file is checked and booked in one transaction, or nothing is.
func (s Service) Run(ctx context.Context, me *auth.User, data []byte, sent string) (Result, error) {
	found, chosen, err := read(ctx, me, data, sent)
	if err != nil {
		return Result{}, err
	}
	// An import that has begun ends, also when the client hangs up
	ctx = context.WithoutCancel(ctx)
	byKey := map[string]Receipt{}
	for _, r := range found {
		byKey[r.Key] = r
	}
	var out Result
	err = db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		// Checked here, so two imports at once can't book a receipt twice
		preview, a, err := checked(ctx, tx, me, found, chosen, nil)
		if err != nil {
			return err
		}
		booking := func(row *Row) bool { return row.Status == statusNew || row.Status == statusMaybe }
		for _, row := range preview.Receipts {
			if !row.Include || !booking(row) {
				continue
			}
			isNew, err := book(ctx, tx, me, byKey[row.Key], row)
			if err != nil {
				return err
			}
			if isNew {
				out.Booked++
			} else {
				out.OntoPayments++
			}
		}
		// What was booked is proposed as the articles' rules (a parent adds them in Settings), saved with the bookings
		// so a failed import proposes nothing; a fallback proposes nothing, so the AI gets another try
		proposed := []articlerules.Line{}
		for _, key := range usedKeys(preview.Receipts, booking) {
			if article := a.of[key]; article.Source == "change" || article.Source == "ai" {
				proposed = append(proposed, articlerules.Line{
					Name: a.names[key], CategoryID: article.CategoryID, TagIDs: article.TagIDs,
				})
			}
		}
		out.Suggestions, err = articlerules.Suggest(ctx, tx, me, proposed)
		return err
	})
	if err != nil {
		return Result{}, err
	}
	return out, nil
}

// book puts one receipt onto its payment or books it new; isNew says which.
func book(ctx context.Context, tx *q.Queries, me *auth.User, receipt Receipt, row *Row) (isNew bool, err error) {
	items := make([]bookings.Item, len(row.Lines))
	for i, line := range row.Lines {
		// schemas.ItemIn, which fails the whole request
		if n := pytext.Len(line.Name); n == 0 || n > maxName || line.CategoryID == nil {
			return false, errors.New("an article whose name no item can have")
		}
		items[i] = bookings.Item{Name: line.Name, Amount: line.Amount, CategoryID: *line.CategoryID, TagIDs: line.TagIDs}
	}
	var t q.Transaction
	if isNew = row.Payment == "new"; isNew {
		var id string
		switch v := row.AccountID.(type) {
		case string:
			id = v
		case []any, *pyjson.Object:
			return isNew, errType
		}
		account, err := privacy.CheckAccount(ctx, tx, me, id, true)
		if err != nil {
			return isNew, err
		}
		t = q.Transaction{ID: db.NewID(), AccountID: sql.NullString{String: account.ID, Valid: true}}
	} else {
		t, err = tx.TransactionByID(ctx, row.Payment)
		if errors.Is(err, sql.ErrNoRows) {
			return isNew, refused(ctx, http.StatusNotFound, "transaction_not_found")
		}
		if err != nil {
			return isNew, err
		}
	}
	utc, err := receipt.UTC()
	if err != nil {
		return isNew, err
	}
	t.Description = sql.NullString{String: "Migros " + receipt.Store, Valid: true}
	t.Date = stored.NullTime{V: stored.Time{Time: utc}, Valid: true}
	t.Reference = sql.NullString{String: receipt.Key, Valid: true}
	// The export is the receipt a payment rule asked for
	t.ReceiptExpected = false
	return isNew, bookings.ImportReceipt(ctx, tx, me, &t, isNew, items)
}
