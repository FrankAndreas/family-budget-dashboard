package api_test

// tests/test_article_suggestions.py: bookings only propose rules; parents add or ignore them. Invented data.

import (
	"maps"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
)

const suggestionsPath = rulesPath + "/suggestions"

func line(name, categoryID string, tagIDs ...string) articlerules.Line {
	return articlerules.Line{Name: name, CategoryID: categoryID, TagIDs: tagIDs}
}

// suggest books the lines on an account of this person, as a receipt, and suggests them.
func (r ruleWorld) suggest(username string, lines ...articlerules.Line) (made int) {
	r.w.T.Helper()
	me := auth.FromRow(r.w.Row(username))
	account, booking := db.NewID(), db.NewID()
	r.w.Exec("INSERT INTO accounts (id, user_id, name) VALUES (?, ?, ?)", account, me.ID, account)
	r.w.Exec("INSERT INTO transactions (id, account_id) VALUES (?, ?)", booking, account)
	for i, line := range lines {
		item := db.NewID()
		r.w.Exec("INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id) VALUES (?, ?, ?, ?, 100, ?)",
			item, booking, i, line.Name, line.CategoryID)
		for _, tag := range line.TagIDs {
			r.w.Exec("INSERT OR IGNORE INTO transaction_item_tags (item_id, tag_id) SELECT ?, id FROM tags WHERE id = ?", item, tag)
		}
	}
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
	// The booking moves to another category, its suggestion stays
	r.w.Exec("UPDATE transaction_items SET category_id = ? WHERE category_id = ?", r.w.CategoryID("Groceries"), ferien)
	// A suggestion is only a proposal: it doesn't keep its category from being deleted
	client.Delete(base + "/categories/" + ferien).Want(200)
	found := r.listed()
	if len(found) != 1 || found[0]["name"] != "Windeln" || !reflect.DeepEqual(found[0]["tag_ids"], []any{}) {
		t.Error(found)
	}
}

// A parent's money is private unless shared, and so are the articles on their receipts.
func TestSuggestionsOnlyFromBookingsTheParentSees(t *testing.T) {
	r := ruleMum(t)
	dad := r.w.Register("dad", "PARENT").Headers
	mumsID, dadsID := r.w.Row("mum").ID, r.w.Row("dad").ID
	groceries, other := r.w.CategoryID("Groceries"), r.w.CategoryID("Other Expense")
	kinder := r.tag("Kinder")
	seen := func(headers apitest.Headers) map[string]string {
		return byName(r.w.Client(headers).Get(suggestionsPath).Want(200).List())
	}
	wantSeen := func(who string, headers apitest.Headers, names ...string) {
		t.Helper()
		if got := slices.Sorted(maps.Keys(seen(headers))); !slices.Equal(got, names) {
			t.Errorf("%s sees %v, want %v", who, got, names)
		}
	}
	r.suggest("mum", line("Geschenk", other), line("Milch", groceries))
	r.suggest("dad", line("Brot", groceries))
	wantSeen("mum", r.mum, "Geschenk", "Milch")
	wantSeen("dad", dad, "Brot")

	// By its id it isn't there for the other parent either
	hidden := suggestionsPath + "/" + seen(r.mum)["Geschenk"]
	for _, got := range []*apitest.Response{
		r.w.Client(dad).Post(hidden+"/add", map[string]any{}), r.w.Client(dad).Delete(hidden),
	} {
		if got.Status != 404 || got.Detail() != "Suggestion not found" {
			t.Errorf("%d %s", got.Status, got.Body)
		}
	}
	wantSeen("mum", r.mum, "Geschenk", "Milch")

	// Add all adds one's own
	added := r.w.Client(dad).Post(suggestionsPath+"/add-all", nil).Want(200).JSON()
	if !reflect.DeepEqual(added, map[string]any{"added": 1.0}) {
		t.Error(added)
	}
	if got := r.rules(); !reflect.DeepEqual(got, map[string][]any{"Brot": rule("Groceries")}) {
		t.Error(got)
	}
	wantSeen("mum", r.mum, "Geschenk", "Milch")

	// An article both buy, booked otherwise by mum: how she books it stays hers
	r.suggest("dad", line("Milch", groceries))
	wantSeen("dad", dad, "Milch")
	r.suggest("mum", line("milch ", groceries, kinder))
	wantSeen("dad", dad)
	r.suggest("mum", line("Milch", other))
	wantSeen("dad", dad)
	wantSeen("mum", r.mum, "Geschenk", "Milch")

	// Shared, dad sees them; no longer shared, not any more
	r.w.Client(r.mum).Put(base+"/shares/"+dadsID, map[string]any{"level": "VIEW"}).Want(200)
	wantSeen("dad", dad, "Geschenk", "Milch")
	r.w.Exec("DELETE FROM shares WHERE owner_id = ?", mumsID)
	wantSeen("dad", dad)
}

// A receipt with one article on two lines, one as its rule says and one different, in both orders. Python fails on two
// of these (rule last without a suggestion waiting, rule first with one: its session flushes too late); here the lines
// count one after the other.
func TestTwoLinesOfOneArticle(t *testing.T) {
	for _, c := range []struct {
		name               string
		waiting, ruleFirst bool
		made               int
		suggested          string // the category of the suggestion left, "" for none
	}{
		{"rule, different", false, true, 1, "Other Expense"},
		{"different, rule", false, false, 1, ""},
		{"waiting; rule, different", true, true, 1, "Other Expense"},
		{"waiting; different, rule", true, false, 1, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := ruleMum(t)
			groceries := r.w.CategoryID("Groceries")
			r.w.Client(r.mum).Post(rulesPath, map[string]any{"name": "Brot", "category_id": groceries}).Want(200)
			if c.waiting {
				r.suggest("mum", line("Brot", r.w.CategoryID("Healthcare")))
			}
			lines := []articlerules.Line{line("Brot", groceries), line("brot", r.w.CategoryID("Other Expense"), r.tag("Kinder"))}
			if !c.ruleFirst {
				slices.Reverse(lines)
			}
			if made := r.suggest("mum", lines...); made != c.made {
				t.Errorf("made %d, want %d", made, c.made)
			}
			found, tags := r.listed(), 0
			switch {
			case c.suggested == "":
				if len(found) != 0 {
					t.Error(found)
				}
			case len(found) != 1 || found[0]["category"] != c.suggested:
				t.Error(found)
			default:
				tags = 1
			}
			var links int
			err := r.w.DB.QueryRow("SELECT count(*) FROM article_rule_suggestion_tags").Scan(&links)
			if err != nil || links != tags {
				t.Error(links, err)
			}
		})
	}
}

// The rule is made after the photo was read: opening it still uses the rule.
func TestScannedPhotoOpenedAfterANewRule(t *testing.T) {
	w, _ := photoWorld(t)
	mum := w.Register("mum", "PARENT").Headers
	photo := scanned(w, mum, "x")
	healthcare := w.CategoryID("Healthcare")
	w.Client(mum).Post(rulesPath, M{"name": "Brot", "category_id": healthcare}).Want(http.StatusOK)
	items := opened(w, mum, photo["id"])["draft"].(map[string]any)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("%v", items)
	}
	if line := items[0].(map[string]any); line["category_id"] != healthcare || line["source"] != "rule" {
		t.Errorf("%v", line)
	}
}
