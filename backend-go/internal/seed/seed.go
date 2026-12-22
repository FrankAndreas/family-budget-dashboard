// Package seed is seed.py and rule_presets.py's seeding: the categories every database has, and the suggested import
// rules of a new one.
package seed

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Fixed keys of the categories the code needs (categories.system_key); their names can't change.
const (
	Transfer       = "TRANSFER"
	SettleUp       = "SETTLE_UP"
	Unsorted       = "UNSORTED"
	UnknownExpense = "UNKNOWN_EXPENSE"
	OtherIncome    = "OTHER_INCOME"
)

// Category is one of the default categories; SystemKey or DefaultKey is "" for none.
type Category struct {
	Name, DefaultKey, Type, Icon, SystemKey string
}

// DefaultCategories are shown in each person's language (package i18n): the locked ones (SystemKey) always, the others
// (DefaultKey) until a parent renames them.
var DefaultCategories = []Category{
	// Income categories
	{Name: "Salary", DefaultKey: "SALARY", Type: "INCOME", Icon: "💰"},
	{Name: "Freelance", DefaultKey: "FREELANCE", Type: "INCOME", Icon: "💼"},
	{Name: "Investment", DefaultKey: "INVESTMENT", Type: "INCOME", Icon: "📈"},
	{Name: "Gift", DefaultKey: "GIFT", Type: "INCOME", Icon: "🎁"},
	// Also the month check's booking when receipts exceed the money, and the income fallback of imports
	{Name: "Other Income", Type: "INCOME", Icon: "💵", SystemKey: OtherIncome},
	// Expense categories
	{Name: "Groceries", DefaultKey: "GROCERIES", Type: "EXPENSE", Icon: "🛒"},
	{Name: "Rent", DefaultKey: "RENT", Type: "EXPENSE", Icon: "🏠"},
	{Name: "Utilities", DefaultKey: "UTILITIES", Type: "EXPENSE", Icon: "💡"},
	{Name: "Transportation", DefaultKey: "TRANSPORTATION", Type: "EXPENSE", Icon: "🚗"},
	{Name: "Entertainment", DefaultKey: "ENTERTAINMENT", Type: "EXPENSE", Icon: "🎬"},
	{Name: "Healthcare", DefaultKey: "HEALTHCARE", Type: "EXPENSE", Icon: "🏥"},
	{Name: "Education", DefaultKey: "EDUCATION", Type: "EXPENSE", Icon: "📚"},
	{Name: "Clothing", DefaultKey: "CLOTHING", Type: "EXPENSE", Icon: "👕"},
	{Name: "Dining Out", DefaultKey: "DINING_OUT", Type: "EXPENSE", Icon: "🍽️"},
	{Name: "Other Expense", DefaultKey: "OTHER_EXPENSE", Type: "EXPENSE", Icon: "💸"},
	{Name: "Sport", DefaultKey: "SPORT", Type: "EXPENSE", Icon: "🏅"},
	{Name: "Communication", DefaultKey: "COMMUNICATION", Type: "EXPENSE", Icon: "📡"},
	// Fallbacks for imported bookings no rule recognised, and money paid back by others
	{Name: "Unsorted", Type: "EXPENSE", Icon: "❓", SystemKey: Unsorted},
	{Name: "Reimbursements", DefaultKey: "REIMBURSEMENTS", Type: "INCOME", Icon: "↩️"},
	// The month check's booking for money on a clearing account without receipts
	{Name: "Unknown expense", Type: "EXPENSE", Icon: "🫥", SystemKey: UnknownExpense},
	// Booked only by settling up in the common budget
	{Name: "Settle up", Type: "TRANSFER", Icon: "🔁", SystemKey: SettleUp},
	// Money moved between the family's own accounts (imported); counts as neither income nor expense
	{Name: "Transfer", Type: "TRANSFER", Icon: "↔️", SystemKey: Transfer},
}

// SystemCategory is one of the categories the code needs, by its fixed key; sql.ErrNoRows if it isn't there.
func SystemCategory(ctx context.Context, tx *q.Queries, key string) (q.Category, error) {
	return tx.CategoryBySystemKey(ctx, text(key))
}

// name is the category's name in the language; a locked one keeps its English name in the database.
func (c Category) name(lang i18n.Lang) string {
	return i18n.CategoryName(lang, i18n.Category{Name: c.Name, DefaultKey: c.DefaultKey})
}

func insert(ctx context.Context, tx *q.Queries, c Category) error {
	return tx.InsertCategory(ctx, q.InsertCategoryParams{
		ID: db.NewID(), Name: text(c.Name), Type: text(c.Type), Icon: text(c.Icon),
		IsGlobal: sql.NullBool{Bool: true, Valid: true}, SystemKey: text(c.SystemKey), DefaultKey: text(c.DefaultKey),
	})
}

// Categories is seed_categories: a new database gets all default categories; afterwards only the system categories
// are ensured (by key), so a renamed or deleted default doesn't come back. It returns how many were created.
func Categories(ctx context.Context, tx *q.Queries, lang i18n.Lang) (created int, err error) {
	count, err := tx.CountCategories(ctx)
	if err != nil {
		return 0, err
	}
	if count == 0 {
		for _, c := range DefaultCategories {
			// A new German install stores the German name (shown when a category loses its key by a rename)
			if lang == i18n.DE && c.DefaultKey != "" {
				c.Name = c.name(lang)
			}
			if err := insert(ctx, tx, c); err != nil {
				return 0, err
			}
		}
		return len(DefaultCategories), nil
	}
	for _, c := range DefaultCategories {
		if c.SystemKey == "" {
			continue
		}
		if _, err := SystemCategory(ctx, tx, c.SystemKey); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		same, err := tx.CategoryByName(ctx, text(c.Name))
		switch {
		case err == nil:
			err = tx.SetSystemKey(ctx, q.SetSystemKeyParams{SystemKey: text(c.SystemKey), ID: same.ID})
		case errors.Is(err, sql.ErrNoRows):
			err = insert(ctx, tx, c)
			created++
		}
		if err != nil {
			return 0, err
		}
	}
	return created, nil
}

// newCategories are created by AddPresets when missing, for families that started before they were defaults.
var newCategories = []string{"SPORT", "COMMUNICATION"}

// Preset is a suggested import rule: a text of bank bookings and the default category it means.
type Preset struct{ Text, Key string }

// Presets are suggested import rules for common Swiss shops and services. They are ordinary rules afterwards. Each
// names its category by default_key, so a renamed or deleted default category simply gets none.
var Presets = slices.Concat(
	presets("GROCERIES", "COOP", "DENNER", "ALDI", "LIDL", "MIGROS", "VOLG"),
	presets("TRANSPORTATION", "SBB", "TAMOIL", "AVIA", "SOCAR", "MIGROL", "GARAGE BUCHER",
		// Whole words: both spellings
		"GARAGE WINDLIN", "GARAGE WINDLING"),
	presets("COMMUNICATION", "SWISSCOM", "SUNRISE", "SALT", "WINGO", "YALLO", "SERAFE"),
	presets("HEALTHCARE", "HELSANA", "CSS", "SWICA", "SANITAS", "CONCORDIA", "APOTHEKE"),
	presets("CLOTHING", "ESPRIT", "WE FASHION", "JACK & JONES", "CELINE", "H&M", "C&A", "ZALANDO", "S.OLIVER",
		"TOM TAILOR", "MARC O'POLO", "STREET ONE", "CECIL", "CHICOREE", "BONITA", "MODEVA", "NEW YORKER", "ANOUK",
		"CALIDA", "BLACKOUT", "BELLA DONNA", "ULLA POPKEN", "WORLD OF JEANS", "DOSENBACH", "OCHSNER SHOES"),
	// The longer texts win over DOSENBACH (Clothing)
	presets("SPORT", "OCHSNER SPORT", "DECATHLON", "DOSENBACH SPORT", "WERUN", "INTERSPORT", "SPORT XX",
		"BIKE-IMPORT", "PROPAIN", "ROSE BIKES", "VELO LUSSI"),
)

func presets(key string, texts ...string) []Preset {
	out := make([]Preset, len(texts))
	for i, t := range texts {
		out[i] = Preset{t, key}
	}
	return out
}

// ensureCategory makes sure the default category with this key exists; true if one was created.
func ensureCategory(ctx context.Context, tx *q.Queries, key string, lang i18n.Lang) (bool, error) {
	if _, err := tx.CategoryByDefaultKey(ctx, text(key)); err == nil {
		return false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	data := DefaultCategories[slices.IndexFunc(DefaultCategories, func(c Category) bool { return c.DefaultKey == key })]
	same, err := tx.CategoryByAnyName(ctx, []sql.NullString{text(data.name(i18n.EN)), text(data.name(i18n.DE))})
	if err == nil {
		if same.DefaultKey.String != "" {
			return false, nil
		}
		return false, tx.SetDefaultKey(ctx, q.SetDefaultKeyParams{DefaultKey: text(key), ID: same.ID})
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	data.Name = data.name(lang)
	return true, insert(ctx, tx, data)
}

// Added is what AddPresets added.
type Added struct {
	Rules      int `json:"rules"`
	Categories int `json:"categories"`
}

// AddPresets is rule_presets.add: the presets the family doesn't have yet (by text, ignoring case). lang is the
// language of the categories it makes: always DEFAULT_LANGUAGE (i18n.Default), never the person's.
func AddPresets(ctx context.Context, tx *q.Queries, lang i18n.Lang) (added Added, err error) {
	for _, key := range newCategories {
		created, err := ensureCategory(ctx, tx, key, lang)
		if err != nil {
			return Added{}, err
		}
		if created {
			added.Categories++
		}
	}
	categories, err := tx.Categories(ctx)
	if err != nil {
		return Added{}, err
	}
	byKey := map[string]string{}
	for _, c := range categories {
		if c.DefaultKey.Valid {
			byKey[c.DefaultKey.String] = c.ID
		}
	}
	texts, err := tx.ImportRuleTexts(ctx)
	if err != nil {
		return Added{}, err
	}
	existing := map[string]bool{}
	for _, t := range texts {
		existing[pytext.Key(t.String)] = true
	}
	var at time.Time
	for _, p := range Presets {
		category, ok := byKey[p.Key]
		if !ok || existing[pytext.Key(p.Text)] {
			continue
		}
		// The rules are listed by created_at: each later than the one before, also on a coarse clock
		now := time.Now().UTC().Truncate(time.Microsecond)
		if !now.After(at) {
			now = at.Add(time.Microsecond)
		}
		at = now
		err := tx.InsertImportRule(ctx, q.InsertImportRuleParams{
			ID: db.NewID(), Text: text(p.Text), CategoryID: text(category),
			CreatedAt: stored.NullTime{V: stored.Time{Time: at}, Valid: true},
		})
		if err != nil {
			return Added{}, err
		}
		existing[pytext.Key(p.Text)] = true
		added.Rules++
	}
	return added, nil
}

// NewDatabase is seed_new_database, run at every start: default categories for an empty database, and the presets with
// them; later starts add no presets.
func NewDatabase(ctx context.Context, conn *sql.DB, lang i18n.Lang) error {
	return db.InTx(ctx, conn, func(tx *q.Queries) error {
		created, err := Categories(ctx, tx, lang)
		if err != nil || created != len(DefaultCategories) {
			return err
		}
		_, err = AddPresets(ctx, tx, lang)
		return err
	})
}

// text is a text column's value, NULL for "".
func text(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
