package articlerules_test

// apply_to_draft: test_article_suggestions.py's tests of it read a receipt with the AI (tasks 9 and 10).

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
)

func TestADraftTakesTheRule(t *testing.T) {
	w := apitest.New(t)
	other := w.CategoryID("Other Expense")
	d := &draft.Draft{Shop: "Migros", Items: []draft.Item{
		{Name: " BROT", Amount: draft.Float(3.5), CategoryID: "ai", TagIDs: []string{"a"}},
		{Name: "Milch", Amount: draft.Int(0), CategoryID: "ai"},
	}}
	err := db.InTx(t.Context(), w.DB, func(tx *q.Queries) error {
		if err := articlerules.ApplyToDraft(t.Context(), tx, nil); err != nil {
			return err
		}
		if err := articlerules.Learn(t.Context(), tx, "Brot ", other, nil, nil); err != nil {
			return err
		}
		return articlerules.ApplyToDraft(t.Context(), tx, d)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := stored.Dumps(d.Items)
	want := `[{"name": " BROT", "amount": 3.5, "category_id": "` + other + `", "tag_ids": [], "source": "rule"}, ` +
		`{"name": "Milch", "amount": 0, "category_id": "ai", "tag_ids": []}]`
	if err != nil || got != want {
		t.Errorf("%s %v, want %s", got, err, want)
	}
}
