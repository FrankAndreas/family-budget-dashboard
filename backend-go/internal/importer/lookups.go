package importer

import (
	"context"
	"database/sql"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// twin is the booking (or bank line) a row is a duplicate of.
type twin struct {
	id  *string
	day stored.Date
}

// sameBooking is what makes two bookings look like the same one.
type sameBooking struct {
	account string
	day     string
	amount  float64
	// category is "" for none, which no row has
	category string
}

type child struct{ id, name string }

// lookups is everything a row's names can refer to, for the current user.
type lookups struct {
	me    *auth.User
	names map[string]string // user id to name
	// The accounts me may book on, and those me only sees
	writable, viewOnly []q.Account
	// categories by pytext.Key of each of their names; keys has them in the order they came
	categories map[string]q.Category
	keys       []string
	// children, splits and assets by the key of their name
	children   map[string]child
	splits     map[string]q.Split
	assets     map[string]q.Asset
	references map[string]twin
	bookings   map[sameBooking]twin
}

func named(c q.Category) i18n.Category {
	return i18n.Category{Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String}
}

func categoryName(ctx context.Context, c q.Category) string {
	return i18n.CategoryName(i18n.Of(ctx), named(c))
}

func (l *lookups) categoriesByName(ctx context.Context, tx *q.Queries) error {
	categories, err := tx.Categories(ctx)
	if err != nil {
		return err
	}
	l.categories, l.keys = map[string]q.Category{}, nil
	for _, c := range categories {
		for _, name := range i18n.AllNames(named(c)) {
			key := pytext.Key(name)
			if _, seen := l.categories[key]; !seen {
				l.keys = append(l.keys, key)
			}
			l.categories[key] = c
		}
	}
	return nil
}

// day is the calendar day of a stored time, as it is stored (UTC), which is what Python's .date() gives.
func day(t time.Time) stored.Date {
	y, m, d := t.Date()
	return stored.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

func dayText(d stored.Date) string { return d.Format("2006-01-02") }

func load(ctx context.Context, tx *q.Queries, me *auth.User) (*lookups, error) {
	l := &lookups{
		me: me, names: map[string]string{}, children: map[string]child{}, splits: map[string]q.Split{},
		assets: map[string]q.Asset{}, references: map[string]twin{}, bookings: map[sameBooking]twin{},
	}
	users, err := tx.AllUsers(ctx)
	if err != nil {
		return nil, err
	}
	levels := map[string]privacy.Level{}
	for _, row := range users {
		u := auth.FromRow(row)
		l.names[u.ID] = u.Username
		if levels[u.ID], err = privacy.Access(ctx, tx, me, u); err != nil {
			return nil, err
		}
		if u.IsDependent() && levels[u.ID] != privacy.None {
			l.children[pytext.Key(u.Username)] = child{u.ID, u.Username}
		}
	}
	accounts, err := tx.AllAccounts(ctx)
	if err != nil {
		return nil, err
	}
	visible := []sql.NullString{}
	visibleIDs := []string{}
	for _, a := range accounts {
		level := privacy.None
		if a.UserID.Valid {
			level = levels[a.UserID.String]
		}
		if level.CanWrite() {
			l.writable = append(l.writable, a)
		}
		if level == privacy.View {
			l.viewOnly = append(l.viewOnly, a)
		}
		if level != privacy.None {
			visible = append(visible, sql.NullString{String: a.ID, Valid: true})
			visibleIDs = append(visibleIDs, a.ID)
		}
	}
	if err := l.categoriesByName(ctx, tx); err != nil {
		return nil, err
	}
	if me.IsParent() {
		splits, err := tx.Splits(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range splits {
			l.splits[pytext.Key(s.Name.String)] = s
		}
		assets, err := tx.Assets(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range assets {
			ok, err := ownership.Visible(ctx, tx, me, a.OwnerID.String, a.SplitID.String, false)
			if err != nil {
				return nil, err
			}
			if ok {
				l.assets[pytext.Key(a.Name.String)] = a
			}
		}
	}
	return l, l.booked(ctx, tx, visible, visibleIDs)
}

// booked reads what is booked on the accounts me can see: references and days, amounts and categories.
func (l *lookups) booked(ctx context.Context, tx *q.Queries, visible []sql.NullString, visibleIDs []string) error {
	byID := map[string]twin{}
	for part := range slices.Chunk(visible, db.Chunk) {
		found, err := tx.TransactionsOfAccounts(ctx, part)
		if err != nil {
			return err
		}
		for _, t := range found {
			id := t.ID
			entry := twin{&id, day(t.Date.V.Time)}
			byID[id] = entry
			if t.Reference.String != "" {
				l.references[t.Reference.String] = entry
			}
			if t.Amount.Valid {
				l.bookings[sameBooking{
					t.AccountID.String, dayText(entry.day), money.FromStored(t.Amount.Int64), t.CategoryID.String,
				}] = entry
			}
		}
	}
	// Imported bank lines are known by their own reference, also when linked to another booking (a receipt) or to none
	// any more
	for part := range slices.Chunk(visibleIDs, db.Chunk) {
		rows, err := tx.BankRowsKnown(ctx, part)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if _, ok := l.references[r.Reference]; ok {
				continue
			}
			entry, ok := byID[r.TransactionID.String]
			if !ok {
				entry = twin{nil, r.BookedOn}
			}
			l.references[r.Reference] = entry
		}
	}
	return nil
}

// account is the writable account of this name (and owner); else what is wrong.
func (l *lookups) account(ctx context.Context, name, owner string) (*q.Account, string) {
	key := pytext.Key(name)
	matches := []q.Account{}
	for _, a := range l.writable {
		if pytext.Key(a.Name.String) == key {
			matches = append(matches, a)
		}
	}
	if owner != "" {
		matches = slices.DeleteFunc(matches, func(a q.Account) bool {
			return pytext.Key(l.names[a.UserID.String]) != pytext.Key(owner)
		})
	} else if len(matches) > 1 {
		own := []q.Account{}
		for _, a := range matches {
			if a.UserID.String == l.me.ID {
				own = append(own, a)
			}
		}
		if len(own) > 0 {
			matches = own
		}
	}
	text := func(key string, args messages.Args) string { return messages.Text(i18n.Of(ctx), key, args) }
	switch {
	case len(matches) == 1:
		return &matches[0], ""
	case len(matches) > 1:
		return nil, text("several_accounts", messages.Args{"name": name})
	case slices.ContainsFunc(l.viewOnly, func(a q.Account) bool { return pytext.Key(a.Name.String) == key }):
		return nil, text("account_view_only", messages.Args{"name": name})
	case owner != "":
		return nil, text("unknown_account_of", messages.Args{"name": name, "owner": owner})
	}
	return nil, text("unknown_account", messages.Args{"name": name})
}

// grouped is an IBAN in groups of four.
func grouped(iban string) string {
	out := []byte{}
	for n := 0; iban != ""; n++ {
		_, size := utf8.DecodeRuneInString(iban)
		if n > 0 && n%4 == 0 {
			out = append(out, ' ')
		}
		out = append(out, iban[:size]...)
		iban = iban[size:]
	}
	return string(out)
}

// raw is one row of the file, with what the bank's file adds.
type raw struct {
	bankcsv.Row
	errors  []string
	account *q.Account
}

// findAccounts gives each bank line the writable account with its IBAN; without one the line says so.
func (l *lookups) findAccounts(ctx context.Context, rows []raw) {
	byIBAN := map[string]q.Account{}
	for _, a := range l.writable {
		if a.Iban.String != "" {
			byIBAN[a.Iban.String] = a
		}
	}
	for i := range rows {
		r := &rows[i]
		if a, ok := byIBAN[r.IBAN]; ok {
			r.account, r.Account, r.Owner = &a, a.Name.String, l.names[a.UserID.String]
		} else {
			r.errors = []string{messages.Text(i18n.Of(ctx), "no_account_for_iban",
				messages.Args{"iban": grouped(r.IBAN)})}
		}
	}
}
