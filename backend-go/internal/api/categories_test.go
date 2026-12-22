package api_test

// tests/test_categories.py, test_default_category_names.py, test_system_category_names.py, test_rule_presets.py (the
// seeding) and test_api.py's categories. Those that need bookings, budgets, the import, reports or the export wait in
// pending-tests.txt.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

var system = map[string]string{
	"TRANSFER":        "Transfer",
	"SETTLE_UP":       "Settle up",
	"UNSORTED":        "Unsorted",
	"UNKNOWN_EXPENSE": "Unknown expense",
	"OTHER_INCOME":    "Other Income",
}

// listed are the categories as the headers see them, by the value of key.
func categoriesBy(w *apitest.World, key string, headers ...apitest.Headers) map[string]map[string]any {
	w.T.Helper()
	out := map[string]map[string]any{}
	for _, c := range w.Client(headers...).Get(base + "/categories").Want(200).List() {
		if k, ok := c[key].(string); ok {
			out[k] = c
		}
	}
	return out
}

func categoryNames(w *apitest.World, headers ...apitest.Headers) []string {
	w.T.Helper()
	return slices.Sorted(maps.Keys(categoriesBy(w, "name", headers...)))
}

// seedCategories is seed.seed_categories.
func seedCategories(w *apitest.World, lang i18n.Lang) (created int) {
	w.T.Helper()
	err := db.InTx(context.Background(), w.DB, func(tx *q.Queries) (err error) {
		created, err = seed.Categories(context.Background(), tx, lang)
		return err
	})
	if err != nil {
		w.T.Fatal(err)
	}
	return created
}

func systemCategory(w *apitest.World, key string) q.Category {
	w.T.Helper()
	found, err := seed.SystemCategory(w.T.Context(), q.New(w.DB), key)
	if err != nil {
		w.T.Fatalf("%s: %v", key, err)
	}
	return found
}

func TestKeysInTheAPI(t *testing.T) {
	w := apitest.New(t)
	found := categoriesBy(w, "name")
	for key, name := range system {
		if found[name]["system_key"] != key {
			t.Errorf("%s: %v", name, found[name])
		}
	}
	if groceries, ok := found["Groceries"]; !ok || groceries["system_key"] != nil {
		t.Errorf("%v", groceries)
	}
}

func TestSeedingKeepsRenamedAndDeletedDefaultsAway(t *testing.T) {
	w := apitest.New(t)
	w.Exec("UPDATE categories SET name = 'Essen', default_key = NULL WHERE name = 'Groceries'")
	w.Exec("DELETE FROM categories WHERE name = 'Education'")
	if n := seedCategories(w, i18n.EN); n != 0 {
		t.Errorf("created %d", n)
	}
	found := categoryNames(w)
	if !slices.Contains(found, "Essen") || slices.Contains(found, "Groceries") || slices.Contains(found, "Education") {
		t.Errorf("%v", found)
	}
}

func TestMissingSystemCategoryIsRecreated(t *testing.T) {
	w := apitest.New(t)
	w.Exec("DELETE FROM categories WHERE system_key = 'UNKNOWN_EXPENSE'")
	if n := seedCategories(w, i18n.EN); n != 1 {
		t.Errorf("created %d", n)
	}
	if found := systemCategory(w, "UNKNOWN_EXPENSE"); found.Name.String != "Unknown expense" {
		t.Errorf("%+v", found)
	}
}

func TestNameWithoutKeyGetsTheKey(t *testing.T) {
	w := apitest.New(t)
	w.Exec("UPDATE categories SET system_key = NULL WHERE system_key = 'UNSORTED'")
	seedCategories(w, i18n.EN)
	var n int
	if err := w.DB.QueryRow("SELECT count(*) FROM categories WHERE name = 'Unsorted'").Scan(&n); err != nil || n != 1 {
		t.Errorf("%d %v", n, err)
	}
	if found := systemCategory(w, "UNSORTED"); found.Name.String != "Unsorted" {
		t.Errorf("%+v", found)
	}
}

// test_finance.py::test_seed_adds_missing_categories_to_existing_database
func TestSeedAddsMissingCategoriesToExistingDatabase(t *testing.T) {
	w := apitest.New(t)
	w.Exec("DELETE FROM categories WHERE system_key = ?", seed.SettleUp)
	if n := seedCategories(w, i18n.EN); n != 1 {
		t.Errorf("created %d", n)
	}
	if n := seedCategories(w, i18n.EN); n != 0 {
		t.Errorf("created %d", n)
	}
}

func createCategory(w *apitest.World, headers apitest.Headers, name, kind string, icon any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(base+"/categories", map[string]any{"name": name, "type": kind, "icon": icon})
}

func updateCategory(w *apitest.World, headers apitest.Headers, category string, fields map[string]any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Put(base+"/categories/"+w.CategoryID(category), fields)
}

func TestCreate(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	created := createCategory(w, mum, " Car leasing ", "EXPENSE", "🚙").Want(200).JSON()
	if created["name"] != "Car leasing" || created["type"] != "EXPENSE" || created["icon"] != "🚙" ||
		created["system_key"] != nil {
		t.Errorf("%v", created)
	}
	if d := createCategory(w, mum, "car LEASING", "EXPENSE", nil).Detail(); d != "A category with that name already exists" {
		t.Errorf("%v", d)
	}
	createCategory(w, mum, "Moves", "TRANSFER", nil).Want(400)
	createCategory(w, mum, "  ", "EXPENSE", nil).Want(422)
	createCategory(w, mum, strings.Repeat("x", 51), "EXPENSE", nil).Want(422)
}

func TestChildrenCantManage(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	kid := w.Register("kid", "CHILD").Headers
	response := createCategory(w, kid, "Games", "EXPENSE", nil)
	if response.Status != 403 || response.Detail() != "Only parents can manage categories" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
}

func TestRenameADefault(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	updateCategory(w, mum, "Groceries", map[string]any{"name": "Essen", "icon": "🥖"}).Want(200)
	if found := categoryNames(w); !slices.Contains(found, "Essen") {
		t.Errorf("%v", found)
	}
}

func TestSystemCategoryLockedExceptIcon(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	locked := "This category is used by the app and can't be changed"
	for _, fields := range []map[string]any{{"name": "Misc"}, {"type": "INCOME"}} {
		if d := updateCategory(w, mum, "Unsorted", fields).Detail(); d != locked {
			t.Errorf("%v: %v", fields, d)
		}
	}
	updateCategory(w, mum, "Unsorted", map[string]any{"icon": "🗂️"}).Want(200)
	response := w.Client(mum).Delete(base + "/categories/" + w.CategoryID("Unsorted"))
	if response.Status != 400 || response.Detail() != locked {
		t.Errorf("%d %s", response.Status, response.Body)
	}
}

func TestFeaturesStillWorkAfterRenames(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	// Month check books "Unknown expense" by key, and import rules find the fallback by key
	updateCategory(w, mum, "Groceries", map[string]any{"name": "Lebensmittel"}).Want(200)
	for key := range system {
		systemCategory(w, key)
	}
}

// usedBy puts one row of each kind that can use a category, as their routes (later tasks) would.
func usedBy(w *apitest.World, category string, kinds ...string) {
	w.T.Helper()
	account := "a-" + db.NewID()
	w.Exec("INSERT INTO accounts (id, name, type) VALUES (?, 'A', 'BANK')", account)
	for _, kind := range kinds {
		id := db.NewID()
		switch kind {
		case "transactions":
			w.Exec("INSERT INTO transactions (id, account_id, category_id, amount) VALUES (?, ?, ?, -500)", id, account, category)
		case "budgets":
			w.Exec("INSERT INTO budgets (id, category_id, \"limit\", period) VALUES (?, ?, 5000, 'MONTHLY')", id, category)
		case "planned_costs":
			w.Exec("INSERT INTO planned_costs (id, name, category_id, amount) VALUES (?, 'P', ?, 1)", id, category)
		case "import_rules":
			w.Exec("INSERT INTO import_rules (id, text, category_id) VALUES (?, ?, ?)", id, id, category)
		case "article_rules":
			w.Exec("INSERT INTO article_rules (id, name, name_key, category_id) VALUES (?, ?, ?, ?)", id, id, id, category)
		case "items":
			w.Exec("INSERT INTO transactions (id, account_id, amount) VALUES (?, ?, -500)", id, account)
			w.Exec(`INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id)
				VALUES (?, ?, 0, 'x', 500, ?)`, db.NewID(), id, category)
		default:
			w.T.Fatal(kind)
		}
	}
}

func TestEverythingThatUsesACategoryKeepsIt(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	for kind, text := range map[string]string{
		"transactions": "1 transaction", "budgets": "1 budget", "planned_costs": "1 yearly bill or monthly cost",
		"import_rules": "1 import rule", "article_rules": "1 article rule", "items": "1 receipt item",
	} {
		id := createCategory(w, w.AdminHeaders(), "Cat "+kind, "EXPENSE", nil).Want(200).JSON()["id"].(string)
		usedBy(w, id, kind)
		if d := admin.Delete(base + "/categories/" + id).Want(409).Detail(); d != "Used by "+text {
			t.Errorf("%s: %v", kind, d)
		}
		retyped := admin.Put(base+"/categories/"+id, map[string]any{"type": "INCOME"}).Want(400)
		if d := retyped.Detail(); d != "Used by "+text+"; its type can't change" {
			t.Errorf("%s: %v", kind, d)
		}
		usage := admin.Get(base + "/categories/usage").Want(200).JSON()[id].(map[string]any)
		if len(usage) != 6 || usage[kind] != 1.0 {
			t.Errorf("%s: %v", kind, usage)
		}
	}
	usage := admin.Get(base + "/categories/usage").Want(200).JSON()
	if _, ok := usage[w.CategoryID("Healthcare")]; ok {
		t.Errorf("an unused category: %v", usage)
	}
}

func TestARefusedUsageAsksWhoFirst(t *testing.T) {
	w := apitest.New(t)
	kid := w.Register("kid", "CHILD").Headers
	for _, r := range []*apitest.Response{
		w.Client(kid).Get(base + "/categories/usage"),
		w.Client(kid).Delete(base + "/categories/nope"),
		w.Client(kid).Put(base+"/categories/nope", map[string]any{}),
	} {
		if r.Status != 403 || r.Detail() != "Only parents can manage categories" {
			t.Errorf("%d %s", r.Status, r.Body)
		}
	}
	// The body is checked before who may
	createCategory(w, kid, " ", "EXPENSE", nil).Want(422)
}

func TestDeletingACategoryTakesItsSuggestions(t *testing.T) {
	w := apitest.New(t)
	id := createCategory(w, w.AdminHeaders(), "Car leasing", "EXPENSE", nil).Want(200).JSON()["id"].(string)
	w.Exec("INSERT INTO article_rule_suggestions (id, name, name_key, category_id) VALUES ('s', 'x', 'x', ?)", id)
	got := w.Client(w.AdminHeaders()).Delete(base + "/categories/" + id).Want(200).JSON()
	if got["deleted"] != id || slices.Contains(categoryNames(w), "Car leasing") {
		t.Errorf("%v", got)
	}
	var n int
	if err := w.DB.QueryRow("SELECT count(*) FROM article_rule_suggestions").Scan(&n); err != nil || n != 0 {
		t.Errorf("%d %v", n, err)
	}
	w.Client(w.AdminHeaders()).Delete(base + "/categories/" + id).Want(404)
}

func TestCategoryChanges(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	id := createCategory(w, admin, "Car leasing", "EXPENSE", "").Want(200).JSON()["id"].(string)
	put := func(fields map[string]any) map[string]any {
		t.Helper()
		return w.Client(admin).Put(base+"/categories/"+id, fields).Want(200).JSON()
	}
	want := func(got map[string]any, name, kind string, icon any) {
		t.Helper()
		if got["name"] != name || got["type"] != kind || got["icon"] != icon || got["is_global"] != true {
			t.Errorf("%v, want %s %s %v", got, name, kind, icon)
		}
	}
	want(put(map[string]any{}), "Car leasing", "EXPENSE", nil)
	want(put(map[string]any{"icon": "🚙"}), "Car leasing", "EXPENSE", "🚙")
	// Null says nothing for the name and the type; for the icon it takes it away, as "" does
	want(put(map[string]any{"name": nil, "type": nil}), "Car leasing", "EXPENSE", "🚙")
	want(put(map[string]any{"icon": nil}), "Car leasing", "EXPENSE", nil)
	put(map[string]any{"icon": "🚙"})
	want(put(map[string]any{"icon": ""}), "Car leasing", "EXPENSE", nil)
	want(put(map[string]any{"name": " CAR LEASING ", "type": "INCOME"}), "CAR LEASING", "INCOME", nil)
	for fields, status := range map[*map[string]any]int{
		{"name": "groceries"}: 400, {"type": "TRANSFER"}: 400, {"name": " "}: 422,
		{"name": strings.Repeat("x", 51)}: 422, {"icon": strings.Repeat("x", 9)}: 422, {"type": "OTHER"}: 422,
		{"icon": 1}: 422,
	} {
		if r := w.Client(admin).Put(base+"/categories/"+id, *fields); r.Status != status {
			t.Errorf("%v: %d %s", *fields, r.Status, r.Body)
		}
	}
	w.Client(admin).Put(base+"/categories/nope", map[string]any{}).Want(404)
	createCategory(w, admin, "Other", "EXPENSE", strings.Repeat("ö", 8)).Want(200)
	createCategory(w, admin, "Nine", "EXPENSE", strings.Repeat("ö", 9)).Want(422)
	w.Client(admin).Post(base+"/categories", map[string]any{"name": "No type"}).Want(422)
}

// Open to everyone, a dependent child too: who has no login, or one that is refused, is nobody.
func TestCategoriesAreOpen(t *testing.T) {
	w := apitest.New(t)
	w.AddMember("timmy")
	timmy, _ := w.Login("timmy")
	w.SetLanguage(timmy, "de")
	for _, headers := range []apitest.Headers{{}, timmy, apitest.Bearer("nonsense"), {"Cf-Connecting-Ip": "203.0.113.7"}} {
		if found := categoryNames(w, headers); !slices.Contains(found, "Groceries") {
			t.Errorf("%v: %v", headers, found)
		}
	}
	w.Hub.Down(true)
	w.Client(w.AdminHeaders()).Get(base + "/categories").Want(http.StatusOK)
}

// test_api.py::TestCategories::test_get_categories
func TestGetCategories(t *testing.T) {
	w := apitest.New(t)
	person := w.Register(fmt.Sprintf("cat_test_%d", 1), "PARENT")
	if found := w.Client(person.Headers).Get(base + "/categories").Want(200).List(); len(found) < 15 {
		t.Errorf("%d categories", len(found))
	}
}

// --- test_default_category_names.py

func german(w *apitest.World, name string) apitest.Headers {
	w.T.Helper()
	headers := w.Register(name, "PARENT").Headers
	w.SetLanguage(headers, "de")
	return headers
}

func byKey(w *apitest.World, headers apitest.Headers) map[string]map[string]any {
	w.T.Helper()
	return categoriesBy(w, "default_key", headers)
}

func TestDefaultsInThePersonsLanguage(t *testing.T) {
	w := apitest.New(t)
	mum, dad := german(w, "mum"), w.Register("dad", "PARENT").Headers
	if got := byKey(w, mum); got["GROCERIES"]["name"] != "Lebensmittel" || got["SALARY"]["name"] != "Lohn" {
		t.Errorf("%v %v", got["GROCERIES"], got["SALARY"])
	}
	if got := byKey(w, dad)["GROCERIES"]["name"]; got != "Groceries" {
		t.Errorf("%v", got)
	}
}

func TestEveryDefaultHasAKeyAndBothNames(t *testing.T) {
	for _, c := range seed.DefaultCategories {
		key := c.DefaultKey
		if c.SystemKey != "" {
			key = c.SystemKey
		}
		names := i18n.AllNames(i18n.Category{Name: "~", DefaultKey: key})
		if key == "" || len(names) < 2 {
			t.Errorf("%+v: %v", c, names)
		}
	}
}

func rename(w *apitest.World, headers apitest.Headers, id, name string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Put(base+"/categories/"+id, map[string]any{"name": name})
}

func TestARenamedDefaultKeepsTheFamilysName(t *testing.T) {
	w := apitest.New(t)
	mum, dad := german(w, "mum"), w.Register("dad", "PARENT").Headers
	id := byKey(w, mum)["GROCERIES"]["id"].(string)
	rename(w, mum, id, "Essen").Want(200)
	if got := categoriesBy(w, "id", dad)[id]["name"]; got != "Essen" {
		t.Errorf("%v", got)
	}
	if _, ok := byKey(w, dad)["GROCERIES"]; ok {
		t.Error("still a default")
	}
}

// The edit form sends the name it shows (German); that keeps the category translated.
func TestSavingTheShownNameIsNoRename(t *testing.T) {
	w := apitest.New(t)
	mum, dad := german(w, "mum"), w.Register("dad", "PARENT").Headers
	id := byKey(w, mum)["GROCERIES"]["id"].(string)
	response := w.Client(mum).Put(base+"/categories/"+id, map[string]any{"name": "Lebensmittel", "icon": "🥖"})
	if response.Status != 200 || response.JSON()["name"] != "Lebensmittel" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	if got := byKey(w, dad)["GROCERIES"]; got["name"] != "Groceries" || got["icon"] != "🥖" {
		t.Errorf("%v", got)
	}
}

func refusedNames(w *apitest.World, headers apitest.Headers, names ...string) {
	w.T.Helper()
	for _, name := range names {
		if r := createCategory(w, headers, name, "EXPENSE", nil); r.Status != 400 {
			w.T.Errorf("%s: %d %s", name, r.Status, r.Body)
		}
	}
}

func TestBothNamesAreReserved(t *testing.T) {
	w := apitest.New(t)
	refusedNames(w, german(w, "mum"), "Lebensmittel", "groceries", "Lohn")
}

func emptyCategories(w *apitest.World) {
	w.T.Helper()
	w.Exec("DELETE FROM import_rules")
	w.Exec("DELETE FROM categories")
}

func TestANewGermanInstallStoresGermanNamesWithKeys(t *testing.T) {
	w := apitest.New(t)
	emptyCategories(w)
	seedCategories(w, i18n.DE)
	var name string
	err := w.DB.QueryRow("SELECT name FROM categories WHERE default_key = 'GROCERIES'").Scan(&name)
	if err != nil || name != "Lebensmittel" {
		t.Errorf("%s %v", name, err)
	}
}

// --- test_system_category_names.py

func systemNames(w *apitest.World, headers apitest.Headers) map[string]any {
	w.T.Helper()
	out := map[string]any{}
	for key, c := range categoriesBy(w, "system_key", headers) {
		out[key] = c["name"]
	}
	return out
}

func TestSystemCategoriesInThePersonsLanguage(t *testing.T) {
	w := apitest.New(t)
	mum, dad := german(w, "mum"), w.Register("dad", "PARENT").Headers
	if got := systemNames(w, mum); got["UNSORTED"] != "Unsortiert" || got["SETTLE_UP"] != "Ausgleich" {
		t.Errorf("%v", got)
	}
	if got := systemNames(w, dad); got["UNSORTED"] != "Unsorted" {
		t.Errorf("%v", got)
	}
}

func TestLoggedOutListsFollowTheBrowser(t *testing.T) {
	w := apitest.New(t)
	if got := systemNames(w, apitest.Headers{"Accept-Language": "de-CH"}); got["TRANSFER"] != "Umbuchung" {
		t.Errorf("%v", got)
	}
}

func TestTheFamilysOwnCategoriesKeepTheirName(t *testing.T) {
	w := apitest.New(t)
	mum := german(w, "mum")
	createCategory(w, mum, "Velo", "EXPENSE", nil).Want(200)
	if got := categoryNames(w, mum); !slices.Contains(got, "Velo") {
		t.Errorf("%v", got)
	}
}

// test_system_category_names.py::test_both_names_are_reserved
func TestBothNamesOfALockedCategoryAreReserved(t *testing.T) {
	w := apitest.New(t)
	refusedNames(w, german(w, "mum"), "Ausgleich", "unsorted", "Umbuchung", "Übrige Einnahmen")
}

func freshInstall(w *apitest.World, lang i18n.Lang) []string {
	w.T.Helper()
	emptyCategories(w)
	seedCategories(w, lang)
	rows, err := w.DB.Query("SELECT name FROM categories")
	if err != nil {
		w.T.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			w.T.Fatal(err)
		}
		out = append(out, name)
	}
	return out
}

func contains(t *testing.T, found []string, names ...string) {
	t.Helper()
	for _, name := range names {
		if !slices.Contains(found, name) {
			t.Errorf("no %s in %v", name, found)
		}
	}
}

func TestANewInstallGetsGermanCategories(t *testing.T) {
	w := apitest.New(t)
	created := freshInstall(w, i18n.DE)
	contains(t, created, "Lebensmittel", "Miete", "Auswärts essen", "Rückerstattungen", "Mobilität")
	if slices.Contains(created, "Groceries") {
		t.Errorf("%v", created)
	}
	// Locked categories keep their English name in the database
	contains(t, created, "Unsorted", "Settle up", "Transfer", "Other Income", "Unknown expense")
}

func TestAnEnglishInstallKeepsEnglishCategories(t *testing.T) {
	w := apitest.New(t)
	contains(t, freshInstall(w, i18n.EN), "Groceries", "Rent")
}

// --- test_rule_presets.py (the seeding)

func TestNewDatabaseGetsPresets(t *testing.T) {
	w := apitest.New(t)
	rules := func() (n int) {
		t.Helper()
		if err := w.DB.QueryRow("SELECT count(*) FROM import_rules").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	start := func() {
		t.Helper()
		if err := seed.NewDatabase(t.Context(), w.DB, i18n.EN); err != nil {
			t.Fatal(err)
		}
	}
	emptyCategories(w)
	start()
	if n := rules(); n != len(seed.Presets) {
		t.Errorf("%d rules", n)
	}
	var n int
	err := w.DB.QueryRow("SELECT count(*) FROM categories WHERE default_key = 'COMMUNICATION'").Scan(&n)
	if err != nil || n != 1 {
		t.Errorf("%d %v", n, err)
	}
	w.Exec("DELETE FROM import_rules")
	// A later start-up seeds no presets: a family that deleted them keeps them deleted
	start()
	if n := rules(); n != 0 {
		t.Errorf("%d rules", n)
	}
}

func TestNewCategoriesInBothLanguages(t *testing.T) {
	w := apitest.New(t)
	contains(t, categoryNames(w, apitest.Headers{"Accept-Language": "de"}), "Sport", "Kommunikation")
	contains(t, categoryNames(w), "Sport", "Communication")
}

// tests/test_categories.py::TestApi::test_delete
func TestDelete(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	createCategory(w, mum, "Car leasing", "EXPENSE", nil).Want(200)
	w.Client(mum).Delete(base + "/categories/" + w.CategoryID("Car leasing")).Want(200)
	account := w.CreateAccount(mum, "Bank")
	clothing := w.CategoryID("Clothing")
	for range 2 {
		w.AddTransaction(mum, account, clothing, 5, nil).Want(200)
	}
	addBudget(w, mum, M{"category_id": clothing, "limit": 50}).Want(200)
	wantDetail(t, w.Client(mum).Delete(base+"/categories/"+clothing), 409, "Used by 2 transactions and 1 budget")
}

// tests/test_system_category_names.py
func TestReportShowsTheGermanName(t *testing.T) {
	w := apitest.New(t)
	mum := german(w, "mum")
	account := w.CreateAccount(mum, "Bank")
	unsorted := categoriesBy(w, "system_key", mum)["UNSORTED"]["id"].(string)
	w.AddTransaction(mum, account, unsorted, 10, nil).Want(200)
	report := string(w.Client(mum).Get(summaryPath).Want(200).Body)
	if !strings.Contains(report, "Unsortiert") || strings.Contains(report, "Unsorted") {
		t.Error(report)
	}
}
