package api_test

// tests/test_spending_ask.py: the model's query is checked against the family's names, the app computes.

import (
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ask"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	dbtypes "github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

func velo(t *testing.T) asker {
	a := askWorld(t)
	addTag(a.w, a.w.AdminHeaders(), "Velo", nil).Want(200)
	return a
}

func month(year, m int) dbtypes.Date { return date(year, m, 1) }

func (a asker) parsed(answer string) (out *ask.Query) {
	a.w.T.Helper()
	err := db.InTx(a.w.T.Context(), a.w.DB, func(tx *q.Queries) (err error) {
		out, err = ask.Parse(a.w.T.Context(), tx, answer, date(2026, 11, 15))
		return err
	})
	if err != nil {
		a.w.T.Fatal(err)
	}
	return out
}

func spending(fields M) string {
	answer := M{"category": nil}
	for name, value := range fields {
		answer[name] = value
	}
	return queryAnswer(answer)
}

func TestParseCategoryQuery(t *testing.T) {
	a := velo(t)
	got := a.parsed(spending(M{"category": "groceries"}))
	if got == nil || got.Kind != "EXPENSE" || got.Category.ID != a.w.CategoryID("Groceries") || got.Tag != nil ||
		got.First != month(2026, 11) || got.Last != month(2026, 11) || got.Compare {
		t.Errorf("%+v", got)
	}
}

func TestParseJSONInsideProse(t *testing.T) {
	a := velo(t)
	got := a.parsed("Sure:\n```json\n" + spending(M{"category": "Groceries"}) + "\n```")
	if got == nil || got.Category.Name.String != "Groceries" {
		t.Errorf("%+v", got)
	}
}

func TestParseGermanDefaultName(t *testing.T) {
	a := velo(t)
	got := a.parsed(spending(M{"category": "Lebensmittel"}))
	if got == nil || got.Category.Name.String != "Groceries" {
		t.Errorf("%+v", got)
	}
}

func TestParseTagAndIncomeAndCompare(t *testing.T) {
	a := velo(t)
	got := a.parsed(spending(M{"tag": "velo", "from": "2026-01", "to": "2026-03", "compare": true}))
	if got == nil || got.Tag.Name != "Velo" || got.First != month(2026, 1) || got.Last != month(2026, 3) || !got.Compare {
		t.Errorf("%+v", got)
	}
	income := a.parsed(spending(M{"kind": "income"}))
	if income == nil || income.Kind != "INCOME" || income.Category != nil || income.Tag != nil {
		t.Errorf("%+v", income)
	}
}

func TestParseKindFollowsTheCategory(t *testing.T) {
	a := velo(t)
	if a.parsed(spending(M{"kind": "income", "category": "Groceries"})) != nil ||
		a.parsed(spending(M{"category": "Salary"})) != nil {
		t.Error("taken")
	}
}

func TestParseExtraKeysAreIgnored(t *testing.T) {
	a := velo(t)
	got := a.parsed(spending(M{"category": "Groceries", "bookings": []M{{"text": "x"}}}))
	if got == nil || got.Category.Name.String != "Groceries" {
		t.Errorf("%+v", got)
	}
}

func TestParseUnclear(t *testing.T) {
	a := velo(t)
	for _, text := range []string{
		spending(M{"kind": "unknown"}),
		spending(M{"category": "Yachts"}),
		spending(M{"tag": "Boat"}),
		spending(M{"category": "Groceries", "tag": "Velo"}),
		spending(M{"from": "2026-13"}),
		spending(M{"from": "2026-11", "to": "2026-10"}),
		spending(M{"from": "2016-01", "to": "2026-11"}),
		spending(M{"from": "2026-12", "to": "2026-12"}),
		spending(M{"kind": "transfers"}),
		spending(M{"from": "0000-05", "to": "0000-05"}),
		spending(M{"from": "0001-01", "to": "0001-01", "compare": true}),
		`{"kind": "expense", "from": "2026-11", "to": "2026-11", "compare": false}`,
		"I can't answer that",
		"{not json}",
	} {
		if got := a.parsed(text); got != nil {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

// total is the sum of one month or more, with a category or a tag by name.
func (a asker) total(kind, category, tag string, first, last dbtypes.Date) float64 {
	a.w.T.Helper()
	var sum float64
	// Looked up first: there is only one connection, which the transaction holds
	id := ""
	if category != "" {
		id = a.w.CategoryID(category)
	}
	err := db.InTx(a.w.T.Context(), a.w.DB, func(tx *q.Queries) (err error) {
		query := ask.Query{Kind: kind, First: first, Last: last}
		if category != "" {
			row, err := tx.CategoryByID(a.w.T.Context(), id)
			if err != nil {
				return err
			}
			query.Category = &row
		}
		if tag != "" {
			tags, err := tx.Tags(a.w.T.Context())
			if err != nil {
				return err
			}
			for _, row := range tags {
				if row.Name == tag {
					query.Tag = &row
				}
			}
		}
		sum, err = ask.Total(a.w.T.Context(), tx, a.id, query, first, last)
		return err
	})
	if err != nil {
		a.w.T.Fatal(err)
	}
	return sum
}

func TestTotalSums(t *testing.T) {
	a := velo(t)
	a.book("Groceries", 50, "2026-11-02")
	a.book("Groceries", 20, "2026-10-31")
	a.book("Dining Out", 30, "2026-11-03")
	a.book("Salary", 5000, "2026-11-01")
	nov, oct := month(2026, 11), month(2026, 10)
	for i, c := range [][2]float64{
		{a.total("EXPENSE", "Groceries", "", nov, nov), 50},
		{a.total("EXPENSE", "", "", nov, nov), 80},
		{a.total("EXPENSE", "Groceries", "", oct, nov), 70},
		{a.total("INCOME", "", "", nov, nov), 5000},
	} {
		if c[0] != c[1] {
			t.Error(i, c)
		}
	}
	a.book("Groceries", 10, "2026-11-04", M{"refund": true})
	if got := a.total("EXPENSE", "Groceries", "", nov, nov); got != 40 {
		t.Error(got)
	}
}

func TestTotalItemCountsUnderItsTag(t *testing.T) {
	a := velo(t)
	var tag any
	for _, row := range a.w.Client(a.headers).Get(base + "/tags").Want(200).List() {
		if row["name"] == "Velo" {
			tag = row["id"]
		}
	}
	a.w.Client(a.headers).Post(base+"/transactions", M{"account_id": a.account, "date": "2026-11-10T12:00:00Z", "items": []M{
		{"name": "Velo-Hose", "amount": 80, "category_id": a.w.CategoryID("Clothing"), "tag_ids": []any{tag}},
		{"name": "Brot", "amount": 5, "category_id": a.w.CategoryID("Groceries")},
	}}).Want(200)
	if got := a.total("EXPENSE", "", "Velo", month(2026, 11), month(2026, 11)); got != 80 {
		t.Error(got)
	}
}

func TestSpendingPrevious(t *testing.T) {
	for _, c := range [][4]dbtypes.Date{
		{month(2026, 11), month(2026, 11), month(2026, 10), month(2026, 10)},
		{month(2026, 1), month(2026, 3), month(2025, 10), month(2025, 12)},
	} {
		first, last := ask.Query{First: c[0], Last: c[1]}.Previous()
		if first != c[2] || last != c[3] {
			t.Error(c, first, last)
		}
	}
}

func TestSpendingPrompt(t *testing.T) {
	today := date(2026, 11, 15)
	text := ask.Prompt("Wie viel für Velos?", []string{"Groceries", "Salary"}, []string{"Velo"}, today, i18n.DE)
	for _, wanted := range []string{"Groceries", "Salary", "Velo", "2026-11-15"} {
		if !strings.Contains(text, wanted) {
			t.Errorf("%q lacks %q", text, wanted)
		}
	}
	if !strings.HasSuffix(text, ask.Marker+"Wie viel für Velos?") ||
		!strings.HasSuffix(ask.Prompt("q", nil, nil, today, i18n.EN), ask.Marker+"q") {
		t.Errorf("%q", text)
	}
}

func TestSpendingPromptSaysUnknownNamesAreUnknown(t *testing.T) {
	today := date(2026, 11, 15)
	if !strings.Contains(ask.Prompt("q", nil, nil, today, i18n.EN), "not in the lists") ||
		!strings.Contains(ask.Prompt("q", nil, nil, today, i18n.DE), "nicht in den Listen") {
		t.Error("not said")
	}
}

func date(year, month, day int) dbtypes.Date {
	return dbtypes.Date{Time: time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)}
}
