package api_test

// tests/test_import.py: bulk import of transactions from a CSV or JSON file written by an external tool.

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

type importFamily struct {
	w                                           *apitest.World
	mum, dad                                    apitest.Headers
	mumID, dadID, mumAccount, dadAccount, split string
}

func newImportFamily(t *testing.T) importFamily {
	t.Helper()
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	w.RemoveFromHub("Admin")
	f := importFamily{w: w, mum: mum, dad: dad, mumID: w.UserID(mum, "mum"), dadID: w.UserID(mum, "dad")}
	w.AddMember("Timmy", mum)
	f.mumAccount, f.dadAccount = w.CreateAccount(mum, "Postfinance"), w.CreateAccount(dad, "Postfinance")
	f.split = w.CreateSplit(mum, "Equal 50/50", map[string]int{f.mumID: 50, f.dadID: 50}).Want(200).JSON()["id"].(string)
	return f
}

func (f importFamily) transactions(account string) []map[string]any {
	f.w.T.Helper()
	return listedTx(f.w, f.mum, account, "")
}

func TestTransactionKeepsReference(t *testing.T) {
	w := apitest.New(t)
	p := w.Register("p", "PARENT").Headers
	account, groceries := w.CreateAccount(p, "Bank"), w.CategoryID("Groceries")
	got := w.AddTransaction(p, account, groceries, 5, M{"reference": "r1"}).Want(200).JSON()
	if got["reference"] != "r1" {
		t.Errorf("%v", got)
	}
	if got := w.AddTransaction(p, account, groceries, 5, nil).Want(200).JSON(); got["reference"] != nil {
		t.Errorf("%v", got)
	}
}

func TestReferenceLengthLimited(t *testing.T) {
	w := apitest.New(t)
	p := w.Register("p", "PARENT").Headers
	account := w.CreateAccount(p, "Bank")
	w.AddTransaction(p, account, w.CategoryID("Groceries"), 5, M{"reference": strings.Repeat("x", 201)}).Want(422)
}

func TestCsvWithCommas(t *testing.T) {
	f := newImportFamily(t)
	result := previewed(f.w, f.mum, csvFile("2026-10-12,Postfinance,Groceries,84.30,Migros,,,,r1"))
	wantValues(t, result, M{"ok": 1.0, "duplicates": 0.0, "errors": 0.0})
	wantValues(t, rowsOf(result)[0], M{"line": 2.0, "status": "ok", "account": "Postfinance", "amount": "84.30"})
	if got := f.transactions(f.mumAccount); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestCsvWithSemicolonsBomAndUpperCaseHeader(t *testing.T) {
	f := newImportFamily(t)
	content := "\ufeffDate;Account;Category;Amount;Description\n2026-10-12;postfinance ; GROCERIES;84.30;Coop\n\n"
	wantValues(t, previewed(f.w, f.mum, content), M{"ok": 1.0, "errors": 0.0})
}

func TestJson(t *testing.T) {
	f := newImportFamily(t)
	content := `{"transactions": [{"date": "2026-10-12", "account": "Postfinance", "category": "Groceries", "amount": 5}]}`
	result := sendFile(f.w, f.mum, previewPath, "receipts.json", content).Want(200).JSON()
	row := rowsOf(result)[0]
	if result["ok"] != 1.0 || row["line"] != 1.0 || row["amount"] != "5" {
		t.Errorf("%v", result)
	}
}

func TestLimitsAndBadFiles(t *testing.T) {
	f := newImportFamily(t)
	tooMany := csvFile(slices.Repeat([]string{"2026-10-12,Postfinance,Groceries,1"}, 1001)...)
	for _, c := range [][2]string{
		{"receipts.csv", tooMany}, {"receipts.csv", strings.Repeat("x", 1024*1024+1)}, {"a.json", "{not json"},
		{"receipts.csv", "\xff\xfe\x00bad"}, {"receipts.csv", importHeader + "\n"}, {"a.json", `{"rows": []}`},
	} {
		sendFile(f.w, f.mum, previewPath, c[0], c[1]).Want(400)
	}
}

func (f importFamily) errors(headers apitest.Headers, header string, lines ...string) [][]string {
	f.w.T.Helper()
	out := [][]string{}
	for _, r := range rowsOf(previewed(f.w, headers, csvOf(header, lines...))) {
		out = append(out, errorsOf(r))
	}
	return out
}

func TestFieldErrors(t *testing.T) {
	f := newImportFamily(t)
	rows := f.errors(f.mum, importHeader,
		",Postfinance,Groceries,5",
		"12.10.2026,Postfinance,Groceries,5",
		"2026-10-12,Postfinance,Groceries,",
		"2026-10-12,Postfinance,Groceries,0",
		"2026-10-12,Postfinance,Groceries,-5",
		`2026-10-12,Postfinance,Groceries,"84,30"`,
		"2026-10-12,Nope,Groceries,5",
		"2026-10-12,Postfinance,Nope,5",
		"2026-10-12,Postfinance,Settle up,5",
		"2026-10-12,Postfinance,Groceries,5,,Nobody",
		"2026-10-12,Postfinance,Groceries,5,,,No split",
		"2026-10-12,Postfinance,Groceries,5,,,,No item",
		"2026-10-12,Postfinance,Salary,5,,,Equal 50/50",
		"2026-10-12,Postfinance,Groceries,5,"+strings.Repeat("x", 201),
	)
	for i, message := range []string{
		"date", "date", "amount", "amount", "amount", "amount", "Unknown account", "Unknown category", "Settle up",
		"Unknown child", "Unknown split", "Unknown investment", "Only expenses can be shared", "description",
	} {
		if len(rows[i]) != 1 || !strings.Contains(rows[i][0], message) {
			t.Errorf("%d: %q, want %q", i, rows[i], message)
		}
	}
}

func TestErrorStatusAndCounts(t *testing.T) {
	f := newImportFamily(t)
	result := previewed(f.w, f.mum, csvFile("2026-10-12,Nope,Groceries,5", "2026-10-12,Postfinance,Groceries,5"))
	wantValues(t, result, M{"ok": 1.0, "errors": 1.0})
	if rowsOf(result)[0]["status"] != "error" {
		t.Errorf("%v", result)
	}
}

const ownerHeader = "date,account,owner,category,amount"

func TestViewAccountRejected(t *testing.T) {
	f := newImportFamily(t)
	f.w.Client(f.dad).Put(base+"/shares/"+f.mumID, M{"level": "VIEW"}).Want(200)
	// own account with that name wins
	if got := f.errors(f.mum, importHeader, "2026-10-12,Postfinance,Groceries,5,,,,,")[0]; len(got) != 0 {
		t.Errorf("%q", got)
	}
	got := f.errors(f.mum, ownerHeader, "2026-10-12,Postfinance,dad,Groceries,5")[0]
	if !strings.Contains(got[0], "viewing only") {
		t.Errorf("%q", got)
	}
}

func TestAmbiguousAccountNeedsOwner(t *testing.T) {
	f := newImportFamily(t)
	f.w.Client(f.dad).Put(base+"/shares/"+f.mumID, M{"level": "EDIT"}).Want(200)
	rows := f.errors(f.mum, ownerHeader, "2026-10-12,Postfinance,,Groceries,5", "2026-10-12,Postfinance,Dad,Groceries,6")
	if len(rows[0]) != 0 || len(rows[1]) != 0 {
		t.Errorf("%q", rows)
	}
	// Neither account is mum's own: she has to say whose
	f.w.CreateAccount(f.dad, "Cash")
	teen := f.w.Register("teen", "CHILD").Headers
	f.w.CreateAccount(teen, "Cash")
	f.w.Client(teen).Put(base+"/shares/"+f.mumID, M{"level": "EDIT"}).Want(200)
	if got := f.errors(f.mum, ownerHeader, "2026-10-12,Cash,,Groceries,5")[0]; !strings.Contains(got[0], "Several accounts") {
		t.Errorf("%q", got)
	}
	if got := f.errors(f.mum, ownerHeader, "2026-10-12,Cash,teen,Groceries,5")[0]; len(got) != 0 {
		t.Errorf("%q", got)
	}
}

func TestTagsSharedAndItemResolved(t *testing.T) {
	f := newImportFamily(t)
	f.w.Client(f.mum).Post(base+"/assets", M{
		"name": "Car", "price": 100, "purchase_date": "2022-01-01", "lifespan_years": 8, "split_id": f.split,
	}).Want(200)
	row := row0(f.w, f.mum, csvFile("2026-10-12,Postfinance,Transportation,5,,timmy,equal 50/50,car,"))
	if row["status"] != "ok" {
		t.Errorf("%v", row)
	}
}

func TestChildCannotShareOrTag(t *testing.T) {
	f := newImportFamily(t)
	teen := f.w.Register("teen", "CHILD").Headers
	f.w.CreateAccount(teen, "Pocket")
	rows := f.errors(teen, importHeader, "2026-10-12,Pocket,Groceries,5,,Timmy", "2026-10-12,Pocket,Groceries,5,,,Equal 50/50")
	if len(rows[0]) == 0 || len(rows[1]) == 0 {
		t.Errorf("%q", rows)
	}
}

func TestByReferenceAndByDayAmountCategory(t *testing.T) {
	f := newImportFamily(t)
	groceries := f.w.CategoryID("Groceries")
	existing := f.w.AddTransaction(f.mum, f.mumAccount, groceries, 84.3,
		M{"date": "2026-10-12T15:00:00Z", "reference": "r1"}).Want(200).JSON()
	f.w.AddTransaction(f.mum, f.mumAccount, groceries, 9, M{"date": "2026-10-01T08:00:00Z"}).Want(200)
	rows := rowsOf(previewed(f.w, f.mum, csvFile(
		"2026-10-20,Postfinance,Groceries,1,,,,,r1",
		"2026-10-01,Postfinance,Groceries,9,,,,,",
		"2026-10-02,Postfinance,Groceries,9,,,,,",
		"2026-10-03,Postfinance,Groceries,3,,,,,r2",
		"2026-10-04,Postfinance,Groceries,4,,,,,r2",
	)))
	if got := rowColumn(rows, "status"); !slices.Equal(got, []any{"duplicate", "duplicate", "ok", "ok", "duplicate"}) {
		t.Errorf("%v", got)
	}
	if rows[0]["duplicate_of"] != existing["id"] || !strings.Contains(rows[0]["note"].(string), "2026-10-12") {
		t.Errorf("%v", rows[0])
	}
	if rows[4]["duplicate_of"] != nil || !strings.Contains(rows[4]["note"].(string), "line 5") {
		t.Errorf("%v", rows[4])
	}
}

func TestImportsRowsInOneGo(t *testing.T) {
	f := newImportFamily(t)
	content := csvFile(
		"2026-10-12,Postfinance,Groceries,84.30,Migros,,Equal 50/50,,r1",
		"2026-10-13T08:00:00+02:00,Postfinance,Salary,100,,,,,",
	)
	got := imports(f.w, f.mum, content).Want(200).JSON()
	wantValues(t, got, M{"imported": 2.0, "skipped": 0.0})
	booked := f.transactions(f.mumAccount)
	slices.SortFunc(booked, func(a, b map[string]any) int { return strings.Compare(a["date"].(string), b["date"].(string)) })
	wantValues(t, booked[0], M{"amount": -84.3, "date": "2026-10-12T12:00:00Z", "reference": "r1",
		"split_shares": map[string]any{f.mumID: 50.0, f.dadID: 50.0}})
	wantValues(t, booked[1], M{"amount": 100.0, "date": "2026-10-13T06:00:00Z", "reference": nil})
	if got := f.w.Balance(f.mum, f.mumAccount); got != 15.7 {
		t.Errorf("%v", got)
	}
}

func TestDuplicatesSkippedUnlessIncluded(t *testing.T) {
	f := newImportFamily(t)
	content := csvFile("2026-10-12,Postfinance,Groceries,5,,,,,r1", "2026-10-12,Postfinance,Groceries,6,,,,,r1")
	wantValues(t, imports(f.w, f.mum, content).Want(200).JSON(), M{"imported": 1.0, "skipped": 1.0})
	wantValues(t, imports(f.w, f.mum, content).Want(200).JSON(), M{"imported": 0.0, "skipped": 2.0})
	got := imports(f.w, f.mum, content, map[string]string{"include_duplicates": "2,3"}).Want(200).JSON()
	wantValues(t, got, M{"imported": 2.0, "skipped": 0.0})
	if n := len(f.transactions(f.mumAccount)); n != 3 {
		t.Errorf("%d bookings", n)
	}
}

func TestErrorStoresNothing(t *testing.T) {
	f := newImportFamily(t)
	content := csvOf("date,account,category,amount", "2026-10-12,Postfinance,Groceries,5", "2026-10-12,Nope,Groceries,5")
	r := imports(f.w, f.mum, content).Want(400)
	if got := rowsOf(r.JSON()["detail"].(map[string]any))[1]["status"]; got != "error" {
		t.Errorf("%v", got)
	}
	if len(f.transactions(f.mumAccount)) != 0 || f.w.Balance(f.mum, f.mumAccount) != 0 {
		t.Error("something was stored")
	}
}

func TestSchemaListsValidNames(t *testing.T) {
	f := newImportFamily(t)
	schema := f.w.Client(f.mum).Get(importPath + "/schema").Want(200).JSON()
	item := schema["properties"].(map[string]any)["transactions"].(map[string]any)["items"].(map[string]any)
	if got := item["required"]; !slices.Equal(got.([]any), []any{"date", "account", "category", "amount"}) {
		t.Errorf("%v", got)
	}
	props := item["properties"].(map[string]any)
	enum := func(name string) []any { return props[name].(map[string]any)["enum"].([]any) }
	if !slices.Equal(enum("account"), []any{"Postfinance"}) || !slices.Equal(enum("for"), []any{"Timmy"}) ||
		!slices.Equal(enum("shared"), []any{"Equal 50/50"}) {
		t.Errorf("%v", props)
	}
	if !slices.Contains(enum("category"), any("Groceries")) || slices.Contains(enum("category"), any("Settle up")) {
		t.Errorf("%v", enum("category"))
	}
	for name, p := range props {
		if d, _ := p.(map[string]any)["description"].(string); d == "" {
			t.Errorf("%s has no description", name)
		}
	}
}

func TestChildSchemaHasNoSharing(t *testing.T) {
	f := newImportFamily(t)
	teen := f.w.Register("teen", "CHILD").Headers
	f.w.CreateAccount(teen, "Pocket")
	schema := f.w.Client(teen).Get(importPath + "/schema").Want(200).JSON()
	item := schema["properties"].(map[string]any)["transactions"].(map[string]any)["items"].(map[string]any)
	props := item["properties"].(map[string]any)
	if !slices.Equal(props["account"].(map[string]any)["enum"].([]any), []any{"Pocket"}) ||
		props["shared"] != nil || props["for"] != nil {
		t.Errorf("%v", props)
	}
}

func TestTemplate(t *testing.T) {
	f := newImportFamily(t)
	r := f.w.Client(f.mum).Get(importPath + "/template.csv").Want(http.StatusOK)
	// Python's bytes
	want := "date,account,category,amount,description,for,shared,item,reference\n" +
		"2026-10-12,Bank,Groceries,84.30,Migros,,Equal 50/50,,receipt-0001.jpg\n" +
		"2026-10-13,Bank,Healthcare,120.00,Dentist,Timmy,,,receipt-0002.jpg\n"
	if string(r.Body) != want {
		t.Errorf("%q", r.Body)
	}
	if got := r.Header.Get("Content-Type"); got != "text/csv; charset=utf-8" {
		t.Errorf("%q", got)
	}
	if got := r.Header.Get("Content-Disposition"); got != `attachment; filename="budget-import-template.csv"` {
		t.Errorf("%q", got)
	}
}

// csvPreview is preview() of test_default_category_names.py and test_system_category_names.py.
func csvPreview(w *apitest.World, headers apitest.Headers, category string) map[string]any {
	w.T.Helper()
	content := "date,account,category,amount\n2026-10-01,Bank," + category + ",12.5\n"
	return rowsOf(sendFile(w, headers, previewPath, "a.csv", content).Want(200).JSON())[0]
}

func TestImportAcceptsBothNames(t *testing.T) {
	for _, c := range []struct {
		shown string
		names []string
	}{
		{"Lebensmittel", []string{"Groceries", "Lebensmittel"}},
		{"Unsortiert", []string{"Unsortiert", "unsorted", "Unsorted"}},
	} {
		w := apitest.New(t)
		mum := german(w, "mum")
		w.CreateAccount(mum, "Bank")
		for _, name := range c.names {
			row := csvPreview(w, mum, name)
			if len(errorsOf(row)) != 0 || row["category"] != c.shown {
				t.Errorf("%s: %v", name, row)
			}
		}
	}
}

func TestJSONSchemaKeepsTheEnglishNames(t *testing.T) {
	w := apitest.New(t)
	schema := w.Client(german(w, "mum")).Get(importPath + "/schema").Want(200).JSON()
	items := schema["properties"].(map[string]any)["transactions"].(map[string]any)["items"].(map[string]any)
	enum := items["properties"].(map[string]any)["category"].(map[string]any)["enum"].([]any)
	seen := map[any]bool{}
	for _, name := range enum {
		seen[name] = true
	}
	types := schema["x-category-types"].(map[string]any)
	if !seen["Unsorted"] || seen["Unsortiert"] || len(enum) != len(seen) || types["Unsortiert"] != nil {
		t.Errorf("%v %v", enum, types)
	}
}

func TestPreviewNamesTheFilesCategoryInThePersonsLanguage(t *testing.T) {
	w := apitest.New(t)
	mum := german(w, "mum")
	w.CreateAccount(mum, "Bank")
	// The preview's dropdown and "was <file category>" compare with the category list, which is German
	if got := csvPreview(w, mum, "unsorted")["file_category"]; got != "Unsortiert" {
		t.Errorf("%v", got)
	}
	if got := csvPreview(w, mum, "Nope")["file_category"]; got != "Nope" {
		t.Errorf("%v", got)
	}
}
