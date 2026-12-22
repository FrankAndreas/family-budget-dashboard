package api_test

// tests/test_article_suggestions.py: bookings only propose rules; parents add or ignore them. The tests that book wait in
// pending-tests.txt. Invented data.

import (
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

const suggestionsPath = rulesPath + "/suggestions"

func line(name, categoryID string, tagIDs ...string) articlerules.Line {
	return articlerules.Line{Name: name, CategoryID: categoryID, TagIDs: tagIDs}
}

func (r ruleWorld) suggest(username string, lines ...articlerules.Line) (made int) {
	r.w.T.Helper()
	me := auth.FromRow(r.w.Row(username))
	r.write(func(tx *q.Queries) (err error) {
		made, err = articlerules.Suggest(r.w.T.Context(), tx, me, lines)
		return err
	})
	return made
}

func (r ruleWorld) listed() []map[string]any {
	r.w.T.Helper()
	return r.w.Client(r.mum).Get(suggestionsPath).Want(200).List()
}

func (r ruleWorld) rules() map[string][]any {
	r.w.T.Helper()
	out := map[string][]any{}
	for _, rule := range r.w.Client(r.mum).Get(rulesPath).Want(200).List() {
		out[rule["name"].(string)] = []any{rule["category"], rule["tag_ids"]}
	}
	return out
}

func rule(category string, tagIDs ...any) []any { return []any{category, append([]any{}, tagIDs...)} }

func TestSuggestOnePerArticleLatestWins(t *testing.T) {
	r := ruleMum(t)
	groceries, other := r.w.CategoryID("Groceries"), r.w.CategoryID("Other Expense")
	if n := r.suggest("mum", line("Brot", groceries), line("Milch", groceries)); n != 2 {
		t.Error(n)
	}
	if n := r.suggest("mum", line(" brot", other)); n != 1 {
		t.Error(n)
	}
	var found []any
	for _, s := range r.listed() {
		found = append(found, []any{s["name"], s["category"], s["rule"]})
	}
	want := []any{[]any{"Brot", "Other Expense", nil}, []any{"Milch", "Groceries", nil}}
	if !reflect.DeepEqual(found, want) {
		t.Error(found)
	}
	if got := r.rules(); len(got) != 0 {
		t.Error(got)
	}
	// The same again changes nothing; a line without a name proposes nothing
	if n := r.suggest("mum", line("Brot", other), line(" ", groceries)); n != 0 {
		t.Error(n)
	}
}

func TestMatchingRuleNoSuggestionDifferingRuleSuggests(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	groceries := r.w.CategoryID("Groceries")
	client.Post(rulesPath, map[string]any{"name": "Brot", "category_id": groceries}).Want(200)
	if n := r.suggest("mum", line("brot", groceries)); n != 0 {
		t.Error(n)
	}
	if got := r.listed(); len(got) != 0 {
		t.Error(got)
	}
	kinder := r.tag("Kinder")
	// Unknown tags don't count
	if n := r.suggest("mum", line("Brot", groceries, kinder, kinder, "nope")); n != 1 {
		t.Error(n)
	}
	found := r.listed()
	if len(found) != 1 || !reflect.DeepEqual(found[0]["rule"],
		map[string]any{"category": "Groceries", "tag_ids": []any{}}) ||
		!reflect.DeepEqual(found[0]["tag_ids"], []any{kinder}) {
		t.Error(found)
	}
	// Booked as the rule says: the older proposal is settled
	if n := r.suggest("mum", line("Brot", groceries)); n != 0 || len(r.listed()) != 0 {
		t.Error(n, r.listed())
	}
}

func TestChildMakesNone(t *testing.T) {
	r := ruleMum(t)
	r.w.Register("kid", "CHILD")
	if n := r.suggest("kid", line("Glace", r.w.CategoryID("Groceries"))); n != 0 {
		t.Error(n)
	}
	if got := r.listed(); len(got) != 0 {
		t.Error(got)
	}
	kid := r.w.Register("kid2", "CHILD").Headers
	r.w.Client(kid).Get(suggestionsPath).Want(403)
}

func byName(found []map[string]any) map[string]string {
	ids := map[string]string{}
	for _, s := range found {
		ids[s["name"].(string)] = s["id"].(string)
	}
	return ids
}

func TestAddMakesOrUpdatesTheRule(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	groceries, other := r.w.CategoryID("Groceries"), r.w.CategoryID("Other Expense")
	r.suggest("mum", line("Brot", other), line("Milch", groceries))
	// A rule for Brot was made by hand meanwhile: Add updates it, never a second one
	client.Post(rulesPath, map[string]any{"name": "brot", "category_id": groceries}).Want(200)
	ids := byName(r.listed())
	added := client.Post(suggestionsPath+"/"+ids["Brot"]+"/add", map[string]any{}).Want(200).JSON()
	if added["name"] != "brot" || added["category"] != "Other Expense" {
		t.Error(added)
	}
	client.Post(suggestionsPath+"/"+ids["Milch"]+"/add", map[string]any{}).Want(200)
	want := map[string][]any{"brot": rule("Other Expense"), "Milch": rule("Groceries")}
	if got := r.rules(); !reflect.DeepEqual(got, want) {
		t.Error(got)
	}
	if got := r.listed(); len(got) != 0 {
		t.Error(got)
	}
}

func TestAddWithChanges(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	kinder := r.tag("Kinder")
	r.suggest("mum", line("Windeln", r.w.CategoryID("Groceries")))
	id := r.listed()[0]["id"].(string)
	// The body is required
	client.Post(suggestionsPath+"/"+id+"/add", nil).Want(422)
	body := map[string]any{"category_id": r.w.CategoryID("Healthcare"), "tag_ids": []string{kinder}}
	client.Post(suggestionsPath+"/"+id+"/add", body).Want(200)
	if got := r.rules(); !reflect.DeepEqual(got, map[string][]any{"Windeln": rule("Healthcare", kinder)}) {
		t.Error(got)
	}
	// An empty list takes the tags away, null keeps the suggestion's
	r.suggest("mum", line("Windeln", r.w.CategoryID("Groceries"), kinder))
	id = r.listed()[0]["id"].(string)
	client.Post(suggestionsPath+"/"+id+"/add", apitest.Raw(`{"category_id": "", "tag_ids": []}`)).Want(200)
	if got := r.rules(); !reflect.DeepEqual(got, map[string][]any{"Windeln": rule("Groceries")}) {
		t.Error(got)
	}
	r.suggest("mum", line("Windeln", r.w.CategoryID("Healthcare"), kinder))
	id = r.listed()[0]["id"].(string)
	client.Post(suggestionsPath+"/"+id+"/add", apitest.Raw(`{"category_id": null, "tag_ids": null}`)).Want(200)
	if got := r.rules(); !reflect.DeepEqual(got, map[string][]any{"Windeln": rule("Healthcare", kinder)}) {
		t.Error(got)
	}
}

func TestAddNonExpense400KeepsIt(t *testing.T) {
	r := ruleMum(t)
	r.suggest("mum", line("Windeln", r.w.CategoryID("Groceries")))
	id := r.listed()[0]["id"].(string)
	body := map[string]any{"category_id": r.w.CategoryID("Salary")}
	r.w.Client(r.mum).Post(suggestionsPath+"/"+id+"/add", body).Want(400)
	if len(r.listed()) != 1 || len(r.rules()) != 0 {
		t.Error(r.listed(), r.rules())
	}
}

func TestAddAll(t *testing.T) {
	r := ruleMum(t)
	groceries := r.w.CategoryID("Groceries")
	r.suggest("mum", line("Brot", groceries), line("Milch", groceries))
	response := r.w.Client(r.mum).Post(suggestionsPath+"/add-all", nil).Want(200)
	if !reflect.DeepEqual(response.JSON(), map[string]any{"added": 2.0}) {
		t.Errorf("%s", response.Body)
	}
	if got := r.rules(); len(got) != 2 || got["Brot"] == nil || got["Milch"] == nil || len(r.listed()) != 0 {
		t.Error(got, r.listed())
	}
}

// One that can't be added: none is.
func TestAddAllIsAllOrNothing(t *testing.T) {
	r := ruleMum(t)
	r.suggest("mum", line("Brot", r.w.CategoryID("Groceries")), line("Lohn", r.w.CategoryID("Salary")))
	r.w.Client(r.mum).Post(suggestionsPath+"/add-all", nil).Want(400)
	if len(r.rules()) != 0 || len(r.listed()) != 2 {
		t.Error(r.rules(), r.listed())
	}
}

func TestIgnore(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	r.suggest("mum", line("Brot", r.w.CategoryID("Groceries")))
	id := r.listed()[0]["id"].(string)
	deleted := client.Delete(suggestionsPath + "/" + id).Want(200)
	if string(deleted.Body) != `{"deleted":"`+id+`"}`+"\n" {
		t.Errorf("%s", deleted.Body)
	}
	if len(r.listed()) != 0 || len(r.rules()) != 0 {
		t.Error(r.listed(), r.rules())
	}
	got := client.Delete(suggestionsPath + "/" + id)
	if got.Status != 404 || got.Detail() != "Suggestion not found" {
		t.Errorf("%d %s", got.Status, got.Body)
	}
	// A later booking may propose it again
	if n := r.suggest("mum", line("Brot", r.w.CategoryID("Groceries"))); n != 1 {
		t.Error(n)
	}
}

func TestTagAndCategoryDelete(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	kinder := r.tag("Kinder")
	ferien := client.Post(base+"/categories", map[string]any{"name": "Ferien", "type": "EXPENSE"}).Want(200).
		JSON()["id"].(string)
	r.suggest("mum", line("Windeln", r.w.CategoryID("Groceries"), kinder), line("Sonnencreme", ferien))
	client.Delete(base + "/tags/" + kinder).Want(200)
	// A suggestion is only a proposal: it doesn't keep its category from being deleted
	client.Delete(base + "/categories/" + ferien).Want(200)
	found := r.listed()
	if len(found) != 1 || found[0]["name"] != "Windeln" || !reflect.DeepEqual(found[0]["tag_ids"], []any{}) {
		t.Error(found)
	}
}
