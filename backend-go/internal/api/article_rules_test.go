package api_test

// tests/test_article_rules.py: a receipt article's whole name → category and tags. The migrations' tests are in
// parity-exceptions.txt.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/articlerules"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

const rulesPath = base + "/article-rules"

type ruleWorld struct {
	w   *apitest.World
	mum apitest.Headers
}

func ruleMum(t *testing.T) ruleWorld {
	w := apitest.New(t)
	return ruleWorld{w, w.Register("mum", "PARENT").Headers}
}

func (r ruleWorld) tag(name string) string {
	r.w.T.Helper()
	got := r.w.Client(r.mum).Post(base+"/tags", map[string]any{"name": name}).Want(200)
	return got.JSON()["id"].(string)
}

func (r ruleWorld) add(headers apitest.Headers, name, category string, tagIDs ...string) *apitest.Response {
	r.w.T.Helper()
	body := map[string]any{"name": name, "category_id": r.w.CategoryID(category), "tag_ids": append([]string{}, tagIDs...)}
	return r.w.Client(headers).Post(rulesPath, body)
}

func (r ruleWorld) names(path string) []any {
	r.w.T.Helper()
	names := []any{}
	for _, rule := range r.w.Client(r.mum).Get(path).Want(200).List() {
		names = append(names, rule["name"])
	}
	return names
}

// write runs f in one transaction.
func (r ruleWorld) write(f func(tx *q.Queries) error) {
	r.w.T.Helper()
	if err := db.InTx(r.w.T.Context(), r.w.DB, f); err != nil {
		r.w.T.Fatal(err)
	}
}

func TestCrudAndSearch(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	kinder := r.tag("Kinder")
	created := r.add(r.mum, "Zahnpasta", "Healthcare", kinder).Want(200)
	id := created.JSON()["id"].(string)
	want := `{"id":"` + id + `","name":"Zahnpasta","category_id":"` + r.w.CategoryID("Healthcare") +
		`","category":"Healthcare","tag_ids":["` + kinder + `"]}` + "\n"
	if string(created.Body) != want {
		t.Errorf("%s, want %s", created.Body, want)
	}
	r.add(r.mum, "Brot", "Groceries").Want(200)
	if got := r.names(rulesPath + "?q=zahn"); !reflect.DeepEqual(got, []any{"Zahnpasta"}) {
		t.Error(got)
	}
	if got := r.names(rulesPath); !reflect.DeepEqual(got, []any{"Brot", "Zahnpasta"}) {
		t.Error(got)
	}
	// The same name, written differently
	r.add(r.mum, "zahnpasta ", "Groceries").Want(400)
	// Only expense categories: articles are costs
	r.add(r.mum, "Lohn", "Salary").Want(400)
	r.add(r.mum, "Seife", "Groceries", "nope").Want(400)

	body := map[string]any{"name": "Zahnpasta", "category_id": r.w.CategoryID("Other Expense"), "tag_ids": []string{}}
	changed := client.Put(rulesPath+"/"+id, body).Want(200).JSON()
	if changed["category"] != "Other Expense" || !reflect.DeepEqual(changed["tag_ids"], []any{}) {
		t.Error(changed)
	}
	deleted := client.Delete(rulesPath + "/" + id).Want(200)
	if string(deleted.Body) != `{"deleted":"`+id+`"}`+"\n" {
		t.Errorf("%s", deleted.Body)
	}
	if got := r.names(rulesPath); !reflect.DeepEqual(got, []any{"Brot"}) {
		t.Error(got)
	}

	kid := r.w.Register("kid", "CHILD").Headers
	r.w.Client(kid).Get(rulesPath).Want(403)
	r.add(kid, "Glace", "Groceries").Want(403)
}

func TestLearnUpdatesByNormalisedName(t *testing.T) {
	r := ruleMum(t)
	kinder := r.tag("Kinder")
	groceries, other := r.w.CategoryID("Groceries"), r.w.CategoryID("Other Expense")
	r.write(func(tx *q.Queries) error { return articlerules.Learn(t.Context(), tx, "Brot", groceries, nil, nil) })
	r.write(func(tx *q.Queries) error {
		return articlerules.Learn(t.Context(), tx, " brot", other, []string{kinder}, nil)
	})
	r.write(func(tx *q.Queries) error {
		rules, err := articlerules.Load(t.Context(), tx)
		if err != nil {
			return err
		}
		rule := rules["brot"]
		if len(rules) != 1 || rule == nil || rule.Name != "Brot" || rule.CategoryID != other ||
			!slices.Equal(rule.TagIDs, []string{kinder}) {
			t.Errorf("%v", rules)
		}
		return nil
	})
}

func TestTagDeleteAndUsage(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	kinder := r.tag("Kinder")
	rule := r.add(r.mum, "Windeln", "Groceries", kinder).Want(200).JSON()
	usage := client.Get(base + "/tags/usage").Want(200).JSON()
	if usage[kinder].(map[string]any)["article_rules"] != 1.0 {
		t.Error(usage)
	}
	client.Delete(base + "/tags/" + kinder).Want(200)
	got := client.Get(rulesPath).Want(200).List()
	if !reflect.DeepEqual(got[0]["tag_ids"], []any{}) || got[0]["id"] != rule["id"] {
		t.Error(got)
	}
}

func TestCategoryInUse(t *testing.T) {
	r := ruleMum(t)
	r.add(r.mum, "Zahnpasta", "Healthcare").Want(200)
	usage := r.w.Client(r.mum).Get(base + "/categories/usage").Want(200).JSON()
	if usage[r.w.CategoryID("Healthcare")].(map[string]any)["article_rules"] != 1.0 {
		t.Error(usage)
	}
}

// Two imports at the same moment can't both make a rule for the same article.
func TestOneRulePerNameInTheDatabase(t *testing.T) {
	r := ruleMum(t)
	groceries := r.w.CategoryID("Groceries")
	r.write(func(tx *q.Queries) error { return articlerules.Learn(t.Context(), tx, "Brot", groceries, nil, nil) })
	// As if the other had not seen it
	err := db.InTx(t.Context(), r.w.DB, func(tx *q.Queries) error {
		return articlerules.Learn(t.Context(), tx, " brot", groceries, nil, articlerules.Rules{})
	})
	if err == nil {
		t.Error("a second rule for Brot")
	}
}

func TestRenamingOrRecategorisingKeepsTheKey(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	id := r.add(r.mum, "Brot", "Groceries").Want(200).JSON()["id"].(string)
	body := map[string]any{"name": "Brot", "category_id": r.w.CategoryID("Other Expense"), "tag_ids": []string{}}
	client.Put(rulesPath+"/"+id, body).Want(200)
	body["name"] = "Ruchbrot"
	client.Put(rulesPath+"/"+id, body).Want(200)
	r.add(r.mum, "Brot", "Groceries").Want(200)
	r.add(r.mum, "ruchbrot", "Groceries").Want(400)
	var keys string
	err := r.w.DB.QueryRow(`SELECT group_concat(name_key) FROM (SELECT name_key FROM article_rules ORDER BY name_key)`).
		Scan(&keys)
	if err != nil || keys != "brot,ruchbrot" {
		t.Error(keys, err)
	}
}

// The order of the checks, the texts, and the bodies Python refuses.
func TestArticleRuleRefusals(t *testing.T) {
	r := ruleMum(t)
	client := r.w.Client(r.mum)
	groceries := r.w.CategoryID("Groceries")
	refused := func(got *apitest.Response, status int, detail string) {
		t.Helper()
		if got.Status != status || got.Detail() != detail {
			t.Errorf("%d %s, want %d %s", got.Status, got.Body, status, detail)
		}
	}
	long := "An article rule needs a name of up to 200 characters"
	refused(r.add(r.mum, " \u001c ", "Salary", "nope"), 400, long)
	refused(r.add(r.mum, string(slices.Repeat([]rune("ä"), 201)), "Groceries"), 400, long)
	r.add(r.mum, " "+string(slices.Repeat([]rune("ä"), 200))+" ", "Groceries").Want(200)
	r.add(r.mum, "Straße", "Groceries").Want(200)
	refused(r.add(r.mum, "STRASSE", "Salary", "nope"), 400, "There is already a rule for this article")
	refused(r.add(r.mum, "x", "Salary", "nope"), 400, "Items need an expense category")
	refused(client.Post(rulesPath, map[string]any{"name": "x", "category_id": "nope"}), 400,
		"Items need an expense category")
	refused(r.add(r.mum, "x", "Groceries", "nope"), 400, "Tag not found")
	refused(client.Put(rulesPath+"/nope", map[string]any{"name": "", "category_id": "x"}), 404, "Article rule not found")
	refused(client.Delete(rulesPath+"/nope"), 404, "Article rule not found")
	refused(client.Delete(rulesPath+"/suggestions"), 404, "Article rule not found")
	kinder := r.tag("Kinder")
	// A tag named twice is that tag once; tags not sent are none
	twice := r.add(r.mum, "y", "Groceries", kinder, kinder).Want(200).JSON()
	if !reflect.DeepEqual(twice["tag_ids"], []any{kinder}) {
		t.Error(twice)
	}
	velo := r.tag("Ab")
	// Tags come by name
	both := client.Post(rulesPath, map[string]any{"name": "z", "category_id": groceries, "tag_ids": []string{kinder, velo}})
	if got := both.Want(200).JSON(); !reflect.DeepEqual(got["tag_ids"], []any{velo, kinder}) {
		t.Error(got)
	}
	client.Post(rulesPath, map[string]any{"name": "w", "category_id": groceries, "extra": 1}).Want(200)
	for _, body := range []apitest.Raw{
		`{}`, `{"name": "x"}`, `{"name": 1, "category_id": "x"}`, `{"name": "x", "category_id": "y", "tag_ids": null}`,
		`{"name": "x", "category_id": "y", "tag_ids": [1]}`,
	} {
		client.Post(rulesPath, body).Want(422)
	}
	// A child is refused after the body is looked at, as in Python
	kid := r.w.Register("kid", "CHILD").Headers
	r.w.Client(kid).Post(rulesPath, apitest.Raw(`{}`)).Want(422)
	refused(r.w.Client(kid).Delete(rulesPath+"/nope"), 403, "Only parents can save import rules")
}
