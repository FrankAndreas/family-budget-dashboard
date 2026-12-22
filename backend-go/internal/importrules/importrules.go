// Package importrules is import_rules.py: text in a row's description gives its category. Rules are learnt in the import
// preview ("remember"), applied to rows that arrive in a fallback category, and handed to the bank converter through the
// import's JSON Schema (x-rules). The functions read and write with tx.
package importrules

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/amounts"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// The lengths of a rule's text, without the whitespace around it
const (
	MinText = 2
	MaxText = 120
)

// Rule is an import rule with its category.
type Rule struct {
	q.ImportRule
	Category q.Category
}

// Load is all rules, the oldest first.
func Load(ctx context.Context, tx *q.Queries) ([]Rule, error) {
	rules, err := tx.ImportRules(ctx)
	if err != nil {
		return nil, err
	}
	categories, err := tx.Categories(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]q.Category{}
	for _, c := range categories {
		byID[c.ID] = c
	}
	out := make([]Rule, len(rules))
	for i, r := range rules {
		category, ok := byID[r.CategoryID.String]
		if !ok {
			return nil, fmt.Errorf("the import rule %s has no category", r.ID)
		}
		out[i] = Rule{r, category}
	}
	return out, nil
}

// Fits says whether a row of the kind (a category type) may get the category.
func Fits(category q.Category, kind string) bool {
	return category.Type.String == kind || category.Type.String == amounts.Transfer
}

// Longest is the rules in the order they are tried: the longest text first, of equal lengths the older one.
func Longest(rules []Rule) []Rule {
	length := func(r Rule) int { return utf8.RuneCountInString(pytext.Strip(r.Text.String)) }
	out := slices.Clone(rules)
	slices.SortStableFunc(out, func(a, b Rule) int { return cmp.Compare(length(b), length(a)) })
	return out
}

// Find is the first of the rules (as Longest gives them) whose category fits and whose text is in the description; nil
// if none is.
func Find(rules []Rule, description Text, kind string) *Rule {
	for i := range rules {
		if Fits(rules[i].Category, kind) && description.has(rules[i].Text.String) {
			return &rules[i]
		}
	}
	return nil
}

// Text is a description made ready to be searched.
type Text struct {
	runes  []rune
	folded string
}

// NewText readies a description.
func NewText(description string) Text {
	return Text{[]rune(description), fold(description)}
}

// wordRune is Python's [^\W_]: a letter or a digit of any script.
func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }

// has says whether the text, without the whitespace around it, is in the description as whole words: no letter or digit
// directly before or after it, ignoring case as Python's regular expressions do.
func (t Text) has(text string) bool {
	needle := fold(pytext.Strip(text))
	length := utf8.RuneCountInString(needle)
	// at is the byte where the search goes on in folded, and index the rune there
	for at, index := 0, 0; ; {
		found := strings.Index(t.folded[at:], needle)
		if found < 0 {
			return false
		}
		index += utf8.RuneCountInString(t.folded[at : at+found])
		at += found
		end := index + length
		if (index == 0 || !wordRune(t.runes[index-1])) && (end >= len(t.runes) || !wordRune(t.runes[end])) {
			return true
		}
		if at >= len(t.folded) {
			return false
		}
		_, size := utf8.DecodeRuneInString(t.folded[at:])
		at, index = at+size, index+1
	}
}

// The characters Python's IGNORECASE takes for one another beyond their lower case (re._casefix), each by the smallest
// of its group
var alike = func() map[rune]rune {
	groups := [][]rune{
		{'i', 'ı'}, {'s', 'ſ'}, {'µ', 'μ'}, {0x345, 'ι', 0x1fbe}, {0x390, 0x1fd3}, {0x3b0, 0x1fe3}, {'β', 'ϐ'},
		{'ε', 'ϵ'}, {'θ', 'ϑ'}, {'κ', 'ϰ'}, {'π', 'ϖ'}, {'ρ', 'ϱ'}, {'ς', 'σ'}, {'φ', 'ϕ'}, {'в', 0x1c80},
		{'д', 0x1c81}, {'о', 0x1c82}, {'с', 0x1c83}, {'т', 0x1c84, 0x1c85}, {'ъ', 0x1c86}, {'ѣ', 0x1c87},
		{0x1c88, 0xa64b}, {0x1e61, 0x1e9b}, {0xfb05, 0xfb06},
	}
	out := map[rune]rune{}
	for _, group := range groups {
		for _, r := range group {
			out[r] = slices.Min(group)
		}
	}
	return out
}()

// fold is the text rune by rune as it is compared ignoring case.
func fold(s string) string {
	return strings.Map(func(r rune) rune {
		r = unicode.ToLower(r)
		if same, ok := alike[r]; ok {
			return same
		}
		return r
	}, s)
}

// Problem is what is wrong with a rule's text; "" if nothing is.
func Problem(text string) string {
	if n := utf8.RuneCountInString(pytext.Strip(text)); n < MinText || n > MaxText {
		return fmt.Sprintf("rule text: %d to %d characters", MinText, MaxText)
	}
	return ""
}

// Remember saves text → category; the same text (ignoring case) updates the existing rule.
func Remember(ctx context.Context, tx *q.Queries, text, categoryID string, now time.Time) error {
	text = pytext.Strip(text)
	rules, err := tx.ImportRules(ctx)
	if err != nil {
		return err
	}
	category := sql.NullString{String: categoryID, Valid: true}
	for _, r := range rules {
		if pytext.Key(r.Text.String) == pytext.Key(text) {
			return tx.UpdateImportRule(ctx, q.UpdateImportRuleParams{
				Text: r.Text, CategoryID: category, ReceiptExpected: r.ReceiptExpected, ID: r.ID,
			})
		}
	}
	_, err = Insert(ctx, tx, text, categoryID, false, now)
	return err
}

// Insert adds a rule and returns its id.
func Insert(ctx context.Context, tx *q.Queries, text, categoryID string, receiptExpected bool, now time.Time) (string, error) {
	id := db.NewID()
	return id, tx.InsertImportRule(ctx, q.InsertImportRuleParams{
		ID: id, Text: sql.NullString{String: text, Valid: true},
		CategoryID: sql.NullString{String: categoryID, Valid: true}, ReceiptExpected: receiptExpected,
		CreatedAt: stored.NullTime{V: stored.Time{Time: amounts.ToNaiveUTC(now)}, Valid: true},
	})
}

// What Python's re.escape puts a backslash before
const special = "()[]{}?*+-|^$\\.&~# \t\n\r\v\f"

// Escape is re.escape.
func Escape(text string) string {
	var out strings.Builder
	for _, r := range text {
		if strings.ContainsRune(special, r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

func tomlString(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}

// TOML is the rule for converter.toml: the text as a regular expression (bank.py matches ignoring case). The category
// is named by its stored name.
func TOML(text string, category q.Category) string {
	target := `action = "transfer"`
	if category.Type.String != amounts.Transfer {
		target = "category = " + tomlString(category.Name.String)
	}
	return "[[bank.rules]]\nmatch = " + tomlString(Escape(text)) + "\n" + target + "\n"
}
