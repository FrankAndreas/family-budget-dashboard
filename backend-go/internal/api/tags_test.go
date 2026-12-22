package api_test

// tests/test_tags.py: what an item is for, across categories. Everyone reads them, parents manage them. Items and
// budgets are written to the database, as their routes come later.

import (
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

const tags = base + "/tags"

func addTag(w *apitest.World, headers apitest.Headers, name string, icon any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(tags, map[string]any{"name": name, "icon": icon})
}

func tagID(w *apitest.World, name string) string {
	w.T.Helper()
	return addTag(w, w.AdminHeaders(), name, nil).Want(200).JSON()["id"].(string)
}

func tagList(w *apitest.World, headers apitest.Headers) [][2]any {
	w.T.Helper()
	out := [][2]any{}
	for _, tag := range w.Client(headers).Get(tags).Want(200).List() {
		out = append(out, [2]any{tag["name"], tag["icon"]})
	}
	return out
}

func TestAddAndListSorted(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	addTag(w, admin, "Velo", "🚲").Want(200)
	addTag(w, admin, "  Garten ", nil).Want(200)
	kid := w.Register("kid", "CHILD").Headers
	if got := tagList(w, kid); !reflect.DeepEqual(got, [][2]any{{"Garten", nil}, {"Velo", "🚲"}}) {
		t.Errorf("%v", got)
	}
}

func TestNameRules(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	addTag(w, admin, "", nil).Want(422)
	addTag(w, admin, strings.Repeat("x", 51), nil).Want(422)
	addTag(w, admin, "Velo", nil).Want(200)
	response := addTag(w, admin, "velo", nil)
	if response.Status != 400 || response.Detail() != "A tag with that name already exists" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
}

func TestDuplicateInGerman(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	w.SetLanguage(admin, "de")
	addTag(w, admin, "Velo", nil).Want(200)
	if d := addTag(w, admin, "VELO", nil).Detail(); d != "Einen Tag mit diesem Namen gibt es schon" {
		t.Errorf("%v", d)
	}
}

func TestOnlyParentsManageTags(t *testing.T) {
	w := apitest.New(t)
	kid := w.Register("kid", "CHILD").Headers
	response := addTag(w, kid, "Velo", nil)
	if response.Status != 403 || response.Detail() != "Only parents can manage tags" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	for _, r := range []*apitest.Response{
		w.Client(kid).Get(tags + "/usage"), w.Client(kid).Put(tags+"/x", map[string]any{}), w.Client(kid).Delete(tags + "/x"),
	} {
		r.Want(403)
	}
}

func TestRename(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	id := tagID(w, "Velo")
	tagID(w, "Garten")
	got := w.Client(admin).Put(tags+"/"+id, map[string]any{"name": "Fahrrad"}).Want(200).JSON()
	if got["name"] != "Fahrrad" {
		t.Errorf("%v", got)
	}
	w.Client(admin).Put(tags+"/"+id, map[string]any{"name": "garten"}).Want(400)
}

func TestTagChanges(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	id := tagID(w, "Velo")
	put := func(fields map[string]any) map[string]any {
		t.Helper()
		return admin.Put(tags+"/"+id, fields).Want(200).JSON()
	}
	if got := put(map[string]any{"icon": "🚲"}); got["name"] != "Velo" || got["icon"] != "🚲" {
		t.Errorf("%v", got)
	}
	if got := put(map[string]any{"name": " VELO ", "icon": nil}); got["name"] != "VELO" || got["icon"] != nil {
		t.Errorf("%v", got)
	}
	put(map[string]any{"icon": "🚲"})
	if got := put(map[string]any{"icon": ""}); got["icon"] != nil {
		t.Errorf("%v", got)
	}
	if got := put(map[string]any{"name": nil}); got["name"] != "VELO" {
		t.Errorf("%v", got)
	}
	admin.Put(tags+"/"+id, map[string]any{"name": " "}).Want(422)
	admin.Put(tags+"/nope", map[string]any{}).Want(404)
	admin.Delete(tags + "/nope").Want(404)
}

// itemWithTags is a booking of 80 for Clothing with one item, "Hose", that has the tags.
func itemWithTags(w *apitest.World, tagIDs ...string) {
	w.T.Helper()
	account, transaction, item := db.NewID(), db.NewID(), db.NewID()
	clothing := w.CategoryID("Clothing")
	w.Exec("INSERT INTO accounts (id, name, type) VALUES (?, 'Bank', 'BANK')", account)
	w.Exec(`INSERT INTO transactions (id, account_id, category_id, amount, date)
		VALUES (?, ?, ?, -8000, '2026-10-01 00:00:00.000000')`, transaction, account, clothing)
	w.Exec(`INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id)
		VALUES (?, ?, 0, 'Hose', 8000, ?)`, item, transaction, clothing)
	for _, tag := range tagIDs {
		w.Exec("INSERT INTO transaction_item_tags (item_id, tag_id) VALUES (?, ?)", item, tag)
	}
}

func count(w *apitest.World, table string) (n int) {
	w.T.Helper()
	if err := w.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		w.T.Fatal(err)
	}
	return n
}

func TestDeleteRemovesTheTagFromItems(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	velo, sport := tagID(w, "Velo"), tagID(w, "Sport")
	itemWithTags(w, velo, sport)
	want := map[string]any{"items": 1.0, "budgets": 0.0, "assets": 0.0, "article_rules": 0.0}
	if got := admin.Get(tags + "/usage").Want(200).JSON()[velo]; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if got := admin.Delete(tags + "/" + velo).Want(200).JSON(); !reflect.DeepEqual(got, map[string]any{"deleted": true}) {
		t.Errorf("%v", got)
	}
	var left string
	err := w.DB.QueryRow(`SELECT group_concat(t.name) FROM transaction_item_tags i JOIN tags t ON t.id = i.tag_id`).Scan(&left)
	if err != nil || left != "Sport" {
		t.Errorf("%s %v", left, err)
	}
}

func TestTagUsedByABudgetCannotBeDeleted(t *testing.T) {
	w := apitest.New(t)
	velo := tagID(w, "Velo")
	w.Exec(`INSERT INTO budgets (id, user_id, tag_id, "limit", period) VALUES ('b', ?, ?, 400000, 'YEARLY')`,
		w.Row(apitest.Admin).ID, velo)
	response := w.Client(w.AdminHeaders()).Delete(tags + "/" + velo)
	if response.Status != 409 || response.Detail() != "A budget uses this tag; delete the budget first" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
}

func TestEveryLinkOfATag(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	velo := tagID(w, "Velo")
	unused := tagID(w, "Unused")
	category := w.CategoryID("Clothing")
	w.Exec("INSERT INTO assets (id, name) VALUES ('a', 'Velo')")
	w.Exec("INSERT INTO asset_tags (asset_id, tag_id) VALUES ('a', ?)", velo)
	w.Exec("INSERT INTO article_rules (id, name, name_key, category_id) VALUES ('r', 'x', 'x', ?)", category)
	w.Exec("INSERT INTO article_rule_tags (rule_id, tag_id) VALUES ('r', ?)", velo)
	w.Exec("INSERT INTO article_rule_suggestions (id, name, name_key, category_id) VALUES ('s', 'y', 'y', ?)", category)
	w.Exec("INSERT INTO article_rule_suggestion_tags (suggestion_id, tag_id) VALUES ('s', ?)", velo)
	usage := admin.Get(tags + "/usage").Want(200).JSON()
	want := map[string]any{
		velo:   map[string]any{"items": 0.0, "budgets": 0.0, "assets": 1.0, "article_rules": 1.0},
		unused: map[string]any{"items": 0.0, "budgets": 0.0, "assets": 0.0, "article_rules": 0.0},
	}
	if !reflect.DeepEqual(usage, want) {
		t.Errorf("%v", usage)
	}
	admin.Delete(tags + "/" + velo).Want(200)
	for _, table := range []string{"asset_tags", "article_rule_tags", "article_rule_suggestion_tags"} {
		if n := count(w, table); n != 0 {
			t.Errorf("%s: %d", table, n)
		}
	}
	for _, table := range []string{"assets", "article_rules", "article_rule_suggestions"} {
		if n := count(w, table); n != 1 {
			t.Errorf("%s: %d", table, n)
		}
	}
}

// Settings warns before deleting a tag an investment uses
func TestUsageCountsInvestments(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	velo := addTag(w, mum, "Velo", nil).Want(200).JSON()["id"].(string)
	addAsset(w, mum, M{"name": "Velo", "price": 1200, "purchase_date": "2025-04-01", "owner_id": w.UserID(mum, "mum"),
		"tag_ids": []string{velo}}).Want(200)
	got := w.Client(mum).Get(tags + "/usage").Want(200).JSON()[velo]
	if want := map[string]any{"items": 0.0, "budgets": 0.0, "assets": 1.0, "article_rules": 0.0}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}
