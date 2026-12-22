package api

// import_rules.py's routes and rule_presets.py's. The rules are in packages importrules and seed.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/importrules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

// ImportRuleIn is a new import rule (import_rules.RuleIn).
type ImportRuleIn struct {
	Text            string        `json:"text"`
	CategoryID      string        `json:"category_id"`
	ReceiptExpected nonNull[bool] `json:"receipt_expected,omitempty"`
}

// ImportRuleUpdate is what of a rule changes (import_rules.RuleUpdate).
type ImportRuleUpdate struct {
	Text            *string `json:"text,omitempty" nullable:"true"`
	CategoryID      *string `json:"category_id,omitempty" nullable:"true"`
	ReceiptExpected *bool   `json:"receipt_expected,omitempty" nullable:"true"`
}

type importRule struct {
	ID              string `json:"id"`
	Text            string `json:"text"`
	Category        string `json:"category"`
	CategoryType    string `json:"category_type"`
	CategoryID      string `json:"category_id"`
	ReceiptExpected bool   `json:"receipt_expected"`
	TOML            string `json:"toml"`
}

func importRuleOf(ctx context.Context, r importrules.Rule) importRule {
	return importRule{
		ID: r.ID, Text: r.Text.String, Category: i18n.CategoryName(i18n.Of(ctx), i18nCategory(r.Category)),
		CategoryType: r.Category.Type.String, CategoryID: r.CategoryID.String, ReceiptExpected: r.ReceiptExpected,
		TOML: importrules.TOML(r.Text.String, r.Category),
	}
}

// ruleOf is the rule as answered, read again.
func ruleOf(ctx context.Context, tx *q.Queries, id string) (importRule, error) {
	rules, err := importrules.Load(ctx, tx)
	if err != nil {
		return importRule{}, err
	}
	at := slices.IndexFunc(rules, func(r importrules.Rule) bool { return r.ID == id })
	if at < 0 {
		return importRule{}, errors.New("a rule that was just written is gone")
	}
	return importRuleOf(ctx, rules[at]), nil
}

// checkedText is a new text of the rule id ("" for a new one), without the whitespace around it.
func checkedText(ctx context.Context, tx *q.Queries, text, id string) (string, error) {
	if problem := importrules.Problem(text); problem != "" {
		return "", apierr.New(http.StatusBadRequest, problem)
	}
	rules, err := importrules.Load(ctx, tx)
	if err != nil {
		return "", err
	}
	for _, r := range rules {
		if pytext.Key(r.Text.String) == pytext.Key(text) && r.ID != id {
			return "", messages.Error(ctx, http.StatusBadRequest, "rule_exists", nil)
		}
	}
	return pytext.Strip(text), nil
}

// checkedCategory: income, expense or the Transfer category; Settle up and the like are booked by the app itself.
func checkedCategory(ctx context.Context, tx *q.Queries, id string) (string, error) {
	category, err := tx.CategoryByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", messages.Error(ctx, http.StatusNotFound, "category_not_found", nil)
	}
	if err != nil {
		return "", err
	}
	kind := category.Type.String
	if kind != amounts.Income && kind != amounts.Expense && category.SystemKey.String != seed.Transfer {
		return "", messages.Error(ctx, http.StatusBadRequest, "rule_category_invalid", nil)
	}
	return category.ID, nil
}

func importRuleByID(ctx context.Context, tx *q.Queries, id string) (q.ImportRule, error) {
	rule, err := tx.ImportRuleByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return rule, messages.Error(ctx, http.StatusNotFound, "rule_not_found", nil)
	}
	return rule, err
}

func (s *server) importRuleRoutes() {
	const rules, one, presets = "/api/v1/import/rules", "/api/v1/import/rules/{rule_id}", "/api/v1/import/rules/presets"

	huma.Register(s.api, s.loggedIn("create_import_rule", http.MethodPost, rules),
		func(ctx context.Context, in *struct{ Body ImportRuleIn }) (*struct{ Body any }, error) {
			var out importRule
			err := s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) error {
				text, err := checkedText(ctx, tx, in.Body.Text, "")
				if err != nil {
					return err
				}
				category, err := checkedCategory(ctx, tx, in.Body.CategoryID)
				if err != nil {
					return err
				}
				id, err := importrules.Insert(ctx, tx, text, category, in.Body.ReceiptExpected.V, s.Now())
				if err != nil {
					return err
				}
				out, err = ruleOf(ctx, tx, id)
				return err
			})
			return &struct{ Body any }{out}, err
		})
	huma.Register(s.api, s.loggedIn("update_import_rule", http.MethodPut, one),
		func(ctx context.Context, in *struct {
			RuleID string `path:"rule_id"`
			Body   ImportRuleUpdate
		}) (*struct{ Body any }, error) {
			var out importRule
			err := s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) error {
				rule, err := importRuleByID(ctx, tx, in.RuleID)
				if err != nil {
					return err
				}
				change := q.UpdateImportRuleParams{
					Text: rule.Text, CategoryID: rule.CategoryID, ReceiptExpected: rule.ReceiptExpected, ID: rule.ID,
				}
				if in.Body.Text != nil {
					text, err := checkedText(ctx, tx, *in.Body.Text, rule.ID)
					if err != nil {
						return err
					}
					change.Text = sql.NullString{String: text, Valid: true}
				}
				if in.Body.CategoryID != nil {
					category, err := checkedCategory(ctx, tx, *in.Body.CategoryID)
					if err != nil {
						return err
					}
					change.CategoryID = sql.NullString{String: category, Valid: true}
				}
				if in.Body.ReceiptExpected != nil {
					change.ReceiptExpected = *in.Body.ReceiptExpected
				}
				if err := tx.UpdateImportRule(ctx, change); err != nil {
					return err
				}
				out, err = ruleOf(ctx, tx, rule.ID)
				return err
			})
			return &struct{ Body any }{out}, err
		})
	huma.Register(s.api, s.loggedIn("list_import_rules", http.MethodGet, rules),
		func(ctx context.Context, _ *struct{}) (*struct{ Body any }, error) {
			out := []importRule{}
			err := s.ruleRead(ctx, func(tx *q.Queries) error {
				found, err := importrules.Load(ctx, tx)
				for _, r := range found {
					out = append(out, importRuleOf(ctx, r))
				}
				return err
			})
			return &struct{ Body any }{out}, err
		})
	huma.Register(s.api, s.loggedIn("delete_import_rule", http.MethodDelete, one),
		func(ctx context.Context, in *struct {
			RuleID string `path:"rule_id"`
		}) (*deletedIDOutput, error) {
			return deletedID(in.RuleID), s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) error {
				rule, err := importRuleByID(ctx, tx, in.RuleID)
				if err != nil {
					return err
				}
				return tx.DeleteImportRule(ctx, rule.ID)
			})
		})
	huma.Register(s.api, s.loggedIn("add_presets", http.MethodPost, presets),
		func(ctx context.Context, _ *struct{}) (*struct{ Body any }, error) {
			var out seed.Added
			err := s.ruleChange(ctx, func(ctx context.Context, tx *q.Queries) (err error) {
				// A category made again is named in DEFAULT_LANGUAGE, not in this person's
				out, err = seed.AddPresets(ctx, tx, i18n.Default())
				return err
			})
			return &struct{ Body any }{out}, err
		})
}
