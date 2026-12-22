// Package ask is spending_ask.py: asking about spending in plain words (design 2026-11-27).
//
// The AI only turns the question into a query: income or expenses, one category or tag (or all), a range of whole
// months, and whether to compare with the same number of months before. Its answer is untrusted: names must be the
// family's own, the months valid; otherwise the question is "unclear", never guessed. The amounts come from
// reports.Lines, so they match the Analytics tab. The prompt holds only the question, the category and tag names and
// today's date.
package ask

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/reports"
)

const (
	// Marker is where the question starts in the prompt.
	Marker = ai.QuestionMarker
	// MaxQuestion is the longest question, in characters (the API's schema says it too).
	MaxQuestion = 300
	maxMonths   = 120
)

// Query is what a question asks for. Kind is the stored category type; First and Last are the first days of months.
type Query struct {
	Kind        string
	Category    *q.Category
	Tag         *q.Tag
	First, Last stored.Date
	Compare     bool
}

// Prompt is the question to the AI; English for any language but German.
func Prompt(question string, categories, tags []string, today stored.Date, lang i18n.Lang) string {
	text, ok := prompts[lang]
	if !ok {
		text = prompts[i18n.EN]
	}
	return strings.NewReplacer(
		"{today}", today.Format("2006-01-02"), "{month}", today.Format("2006-01"),
		"{categories}", ai.List(categories), "{tags}", ai.List(tags),
	).Replace(text) + Marker + question
}

// Names are the categories and tags the prompt offers, in the language, each once, in order.
func Names(ctx context.Context, tx *q.Queries) (categories, tags []string, err error) {
	rows, err := tx.Categories(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range rows {
		if c.Type.String == "EXPENSE" || c.Type.String == "INCOME" {
			categories = append(categories, i18n.CategoryName(i18n.Of(ctx), named(c)))
		}
	}
	found, err := tx.Tags(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range found {
		tags = append(tags, t.Name)
	}
	slices.Sort(categories)
	categories = slices.Compact(categories)
	byCasefold := func(a, b string) int { return strings.Compare(pytext.Casefold(a), pytext.Casefold(b)) }
	slices.SortStableFunc(categories, byCasefold)
	slices.SortStableFunc(tags, byCasefold)
	return categories, tags, nil
}

func named(c q.Category) i18n.Category {
	return i18n.Category{Name: c.Name.String, SystemKey: c.SystemKey.String, DefaultKey: c.DefaultKey.String}
}

var kinds = map[any]string{"expense": "EXPENSE", "income": "INCOME"}

// Python's $ also stands before a last line break
var monthText = regexp.MustCompile(`^(\p{Nd}{4})-(\p{Nd}{2})\n?$`)

func month(value any) (stored.Date, bool) {
	text, _ := value.(string)
	found := monthText.FindStringSubmatch(text)
	if found == nil {
		return stored.Date{}, false
	}
	number := func(digits string) int {
		var ascii strings.Builder
		for _, r := range digits {
			digit, ok := pytext.Digit(r)
			if !ok {
				return 0
			}
			ascii.WriteRune('0' + digit)
		}
		n, _ := strconv.Atoi(ascii.String())
		return n
	}
	year, m := number(found[1]), number(found[2])
	// Before 1900 is no family's bookings (and year 0 or a month before it isn't a date at all)
	if m < 1 || m > 12 || year < 1900 {
		return stored.Date{}, false
	}
	return firstOf(year, m), true
}

// firstOf is the first day of the month; a month beyond December counts on.
func firstOf(year, month int) stored.Date {
	return stored.Date{Time: time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)}
}

func monthsBetween(first, last stored.Date) int {
	return (last.Year()-first.Year())*12 + int(last.Month()) - int(first.Month()) + 1
}

// Parse is the checked query, or nil when the answer can't be trusted to mean one (unknown name, bad months, ...).
func Parse(ctx context.Context, tx *q.Queries, answer string, today stored.Date) (*Query, error) {
	data, err := ai.Object(answer)
	if err != nil {
		return nil, nil
	}
	kindText, _ := data["kind"].(string)
	kind, known := kinds[kindText]
	categoryName, hasCategory := data["category"]
	tagName, hasTag := data["tag"]
	// Both keys must be there: a missing one would otherwise read as "all", a guess
	if !known || !hasCategory || !hasTag || categoryName != nil && tagName != nil {
		return nil, nil
	}
	query := Query{Kind: kind, Compare: data["compare"] == true}
	if name, ok := categoryName.(string); ok {
		rows, err := tx.Categories(ctx)
		if err != nil {
			return nil, err
		}
		wanted := pytext.Casefold(name)
		i := slices.IndexFunc(rows, func(c q.Category) bool {
			return slices.ContainsFunc(i18n.AllNames(named(c)), func(n string) bool { return n != "" && pytext.Casefold(n) == wanted })
		})
		if i < 0 || rows[i].Type.String != kind {
			return nil, nil
		}
		query.Category = &rows[i]
	} else if categoryName != nil {
		return nil, nil
	}
	if name, ok := tagName.(string); ok {
		rows, err := tx.Tags(ctx)
		if err != nil {
			return nil, err
		}
		wanted := pytext.Casefold(name)
		i := slices.IndexFunc(rows, func(t q.Tag) bool { return pytext.Casefold(t.Name) == wanted })
		if i < 0 {
			return nil, nil
		}
		query.Tag = &rows[i]
	} else if tagName != nil {
		return nil, nil
	}
	first, firstOK := month(data["from"])
	last, lastOK := month(data["to"])
	if !firstOK || !lastOK || last.Before(first.Time) || monthsBetween(first, last) > maxMonths {
		return nil, nil
	}
	// Months still to come have no bookings: a sum of 0 would be a wrong answer, not a known one
	if first.After(firstOf(today.Year(), int(today.Month())).Time) {
		return nil, nil
	}
	query.First, query.Last = first, last
	return &query, nil
}

// Total is the owner's income or expenses from the month first through the month last, as on the Analytics tab.
func Total(ctx context.Context, tx *q.Queries, ownerID string, query Query, first, last stored.Date) (float64, error) {
	until := firstOf(last.Year(), int(last.Month())+1)
	lines, err := reports.Lines(ctx, tx, ownerID, &first, &until)
	if err != nil {
		return 0, err
	}
	amount := 0.0
	for _, line := range lines {
		if line.Type != query.Kind ||
			query.Category != nil && line.Category.ID != query.Category.ID ||
			query.Tag != nil && !slices.Contains(line.TagIDs, query.Tag.ID) {
			continue
		}
		amount += line.Amount
	}
	return money.Cents(amount), nil
}

// Previous is the same number of months right before the query's.
func (query Query) Previous() (first, last stored.Date) {
	count := monthsBetween(query.First, query.Last)
	year, m := query.First.Year(), int(query.First.Month())
	return firstOf(year, m-count), firstOf(year, m-1)
}
