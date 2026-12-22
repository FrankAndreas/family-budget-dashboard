package api_test

// tests/test_import_rules.py: the import preview: change a row's category, remember it as a rule, rules applied to
// fallback rows.

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

const (
	ruleHeader = "date,account,category,amount,direction,description,reference"
	bakery     = "2026-09-06,Bank,Unsorted,22.10,,Bäckerei Muster,bank:1"
	refundLine = "2026-09-07,Bank,Other Income,15.00,,Rückzahlung Muster,bank:2"
)

func ruleCSV(lines ...string) string { return csvOf(ruleHeader, lines...) }

func importMum(t *testing.T) (*apitest.World, apitest.Headers) {
	t.Helper()
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.CreateAccount(mum, "Bank")
	return w, mum
}

// change is one line's entry of "changes".
func change(category string, remember ...string) M {
	out := M{"category": category}
	if len(remember) > 0 {
		out["remember"] = remember[0]
	}
	return out
}

func ruleRows(w *apitest.World, headers apitest.Headers, content string, changes M) []map[string]any {
	w.T.Helper()
	if changes == nil {
		return rowsOf(previewed(w, headers, content))
	}
	return rowsOf(previewed(w, headers, content, changesField(w.T, "changes", changes)))
}

func ruleImport(w *apitest.World, headers apitest.Headers, content string, changes M) *apitest.Response {
	w.T.Helper()
	return imports(w, headers, content, changesField(w.T, "changes", changes))
}

func ruleList(w *apitest.World, headers apitest.Headers) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(importRulesPath).Want(200).List()
}

func rulePairs(rules []map[string]any) []string {
	out := []string{}
	for _, r := range rules {
		out = append(out, fmt.Sprintf("%s=%s", r["text"], r["category"]))
	}
	return out
}

func TestExpenseToExpense(t *testing.T) {
	w, mum := importMum(t)
	row := ruleRows(w, mum, ruleCSV(bakery), M{"2": change("Groceries")})[0]
	wantValues(t, row, M{"status": "ok", "category": "Groceries", "file_category": "Unsorted", "rule": nil})
}

func TestToTransferTakesTheDirectionFromTheSign(t *testing.T) {
	w, mum := importMum(t)
	rows := ruleRows(w, mum, ruleCSV(bakery, refundLine), M{"2": change("Transfer"), "3": change("transfer")})
	wantValues(t, rows[0], M{"status": "ok", "direction": "out"})
	wantValues(t, rows[1], M{"status": "ok", "direction": "in"})
}

func TestNotAllowed(t *testing.T) {
	for _, target := range []string{"Salary", "Settle up", "Nonsense"} {
		t.Run(target, func(t *testing.T) {
			w, mum := importMum(t)
			row := ruleRows(w, mum, ruleCSV(bakery), M{"2": change(target)})[0]
			if row["status"] != "error" || !slices.Contains(errorsOf(row), "Can't change Unsorted to "+target) {
				t.Errorf("%v", row)
			}
		})
	}
}

func TestTransferRowCantChange(t *testing.T) {
	w, mum := importMum(t)
	row := ruleRows(w, mum, ruleCSV("2026-09-06,Bank,Transfer,5,out,Savings,"), M{"2": change("Groceries")})[0]
	if !slices.Contains(errorsOf(row), "Can't change Transfer to Groceries") {
		t.Errorf("%v", row)
	}
}

func TestImportBooksTheNewCategory(t *testing.T) {
	w, mum := importMum(t)
	changes := M{"2": change("Groceries")}
	wantValues(t, ruleImport(w, mum, ruleCSV(bakery), changes).Want(200).JSON(), M{"imported": 1.0, "skipped": 0.0})
	if got := ruleRows(w, mum, ruleCSV(bakery), changes)[0]["status"]; got != "duplicate" { // same reference
		t.Errorf("%v", got)
	}
	account := w.Client(mum).Get(accountsPath).Want(200).List()[0]["id"].(string)
	booked := listedTx(w, mum, account, "")
	if len(booked) != 1 || booked[0]["category_id"] != w.CategoryID("Groceries") || booked[0]["amount"] != -22.10 {
		t.Errorf("%v", booked)
	}
}

func TestDuplicateCheckUsesTheNewCategory(t *testing.T) {
	w, mum := importMum(t)
	noRef := "2026-09-06,Bank,Unsorted,22.10,,Bäckerei Muster,"
	ruleImport(w, mum, ruleCSV(noRef), M{"2": change("Groceries")}).Want(200)
	if got := ruleRows(w, mum, ruleCSV(noRef), nil)[0]["status"]; got != "ok" { // Unsorted: a different booking
		t.Errorf("%v", got)
	}
	if got := ruleRows(w, mum, ruleCSV(noRef), M{"2": change("Groceries")})[0]["status"]; got != "duplicate" {
		t.Errorf("%v", got)
	}
}

func TestBadChanges(t *testing.T) {
	w, mum := importMum(t)
	wantDetail(t, sendFile(w, mum, previewPath, "receipts.csv", ruleCSV(bakery), map[string]string{"changes": "{nope"}),
		400, "changes must be JSON")
	sendFile(w, mum, previewPath, "receipts.csv", ruleCSV(bakery), changesField(t, "changes", M{"9": change("Groceries")})).
		Want(400)
}

func TestImportSavesARule(t *testing.T) {
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(bakery), M{"2": change("Groceries", " Bäckerei ")}).Want(200)
	if got := rulePairs(ruleList(w, mum)); !slices.Equal(got, []string{"Bäckerei=Groceries"}) {
		t.Errorf("%v", got)
	}
}

func TestPreviewSavesNothing(t *testing.T) {
	w, mum := importMum(t)
	ruleRows(w, mum, ruleCSV(bakery), M{"2": change("Groceries", "Bäckerei")})
	if got := ruleList(w, mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestSameTextUpdates(t *testing.T) {
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(bakery), M{"2": change("Groceries", "Bäckerei")}).Want(200)
	other := "2026-09-08,Bank,Unsorted,9.00,,Bäckerei Zwei,bank:3"
	ruleImport(w, mum, ruleCSV(other), M{"2": change("Dining Out", "BÄCKEREI")}).Want(200)
	if got := rulePairs(ruleList(w, mum)); !slices.Equal(got, []string{"Bäckerei=Dining Out"}) {
		t.Errorf("%v", got)
	}
}

func TestTextLength(t *testing.T) {
	for _, text := range []string{"B", strings.Repeat("x", 121), "   "} {
		t.Run(strconv.Itoa(len(text)), func(t *testing.T) {
			w, mum := importMum(t)
			row := ruleRows(w, mum, ruleCSV(bakery), M{"2": change("Groceries", text)})[0]
			if !slices.Contains(errorsOf(row), "rule text: 2 to 120 characters") {
				t.Errorf("%v", row)
			}
		})
	}
}

func TestFailedImportSavesNoRule(t *testing.T) {
	w, mum := importMum(t)
	broken := "2026-09-09,Nowhere,Unsorted,5,,x,"
	ruleImport(w, mum, ruleCSV(bakery, broken), M{"2": change("Groceries", "Bäckerei")}).Want(400)
	if got := ruleList(w, mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestChildrenCantRemember(t *testing.T) {
	w, _ := importMum(t)
	kid := w.Register("kid", "CHILD").Headers
	w.CreateAccount(kid, "Pocket")
	content := ruleCSV("2026-09-06,Pocket,Unsorted,3,,Kiosk,")
	wantDetail(t, sendFile(w, kid, previewPath, "receipts.csv", content,
		changesField(t, "changes", M{"2": change("Groceries", "Kiosk")})), 403, "Only parents can save import rules")
}

func bakeryRule(t *testing.T) (*apitest.World, apitest.Headers) {
	t.Helper()
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(bakery), M{"2": change("Groceries", "bäckerei")}).Want(200)
	return w, mum
}

func TestFallbackRowsGetTheRule(t *testing.T) {
	w, mum := bakeryRule(t)
	row := ruleRows(w, mum, ruleCSV("2026-10-01,Bank,Unsorted,8,,BÄCKEREI Muster Bahnhof,bank:9"), nil)[0]
	wantValues(t, row, M{"category": "Groceries", "rule": "bäckerei", "file_category": "Unsorted"})
}

func TestOnlyFallbackRows(t *testing.T) {
	w, mum := bakeryRule(t)
	row := ruleRows(w, mum, ruleCSV("2026-10-01,Bank,Dining Out,8,,Bäckerei Café,bank:9"), nil)[0]
	wantValues(t, row, M{"category": "Dining Out", "rule": nil})
}

func TestSignMustFit(t *testing.T) {
	w, mum := bakeryRule(t)
	row := ruleRows(w, mum, ruleCSV("2026-10-01,Bank,Other Income,8,,Bäckerei refund,bank:9"), nil)[0]
	wantValues(t, row, M{"category": "Other Income", "rule": nil})
}

func TestOldestRuleFirstAndChangeWins(t *testing.T) {
	w, mum := bakeryRule(t)
	other := "2026-09-08,Bank,Unsorted,9.00,,Muster AG,bank:3"
	ruleImport(w, mum, ruleCSV(other), M{"2": change("Clothing", "Muster")}).Want(200)
	content := ruleCSV("2026-10-01,Bank,Unsorted,8,,Bäckerei Muster,bank:9")
	if got := ruleRows(w, mum, content, nil)[0]["category"]; got != "Groceries" {
		t.Errorf("%v", got)
	}
	wantValues(t, ruleRows(w, mum, content, M{"2": change("Healthcare")})[0], M{"category": "Healthcare", "rule": nil})
}

func TestTransferRule(t *testing.T) {
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(refundLine), M{"2": change("Transfer", "Rückzahlung")}).Want(200)
	row := ruleRows(w, mum, ruleCSV("2026-10-02,Bank,Other Income,20,,Rückzahlung X,bank:8"), nil)[0]
	wantValues(t, row, M{"category": "Transfer", "direction": "in"})
}

func TestListDeleteParentsOnly(t *testing.T) {
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(bakery), M{"2": change("Groceries", "Bäckerei")}).Want(200)
	rule := ruleList(w, mum)[0]
	if rule["category_type"] != "EXPENSE" {
		t.Errorf("%v", rule)
	}
	kid := w.Register("kid", "CHILD").Headers
	path := importRulesPath + "/" + rule["id"].(string)
	w.Client(kid).Get(importRulesPath).Want(403)
	w.Client(kid).Delete(path).Want(403)
	w.Client(mum).Delete(path).Want(200)
	if got := ruleList(w, mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

// tomlRule reads the block the converter's configuration takes: its two lines' values.
func tomlRule(t *testing.T, block string) map[string]string {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	if len(lines) != 3 || lines[0] != "[[bank.rules]]" {
		t.Fatalf("%q", block)
	}
	out := map[string]string{}
	for _, l := range lines[1:] {
		key, value, _ := strings.Cut(l, " = ")
		text, err := strconv.Unquote(value) // a TOML basic string of these has Go's escapes
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		out[key] = text
	}
	return out
}

func TestTomlBlock(t *testing.T) {
	for _, text := range []string{`Café "Zum Bären"`, `C:\Shop`, "Shop (Zürich) 50% #1 a.b"} {
		t.Run(text, func(t *testing.T) {
			w, mum := importMum(t)
			content := ruleCSV(`2026-09-06,Bank,Unsorted,5,,"` + strings.ReplaceAll(text, `"`, `""`) + `",`)
			ruleImport(w, mum, content, M{"2": change("Groceries", text)}).Want(200)
			parsed := tomlRule(t, ruleList(w, mum)[0]["toml"].(string))
			// Go's regexp takes Python's escapes of these, but not "\ " and "\#"
			pattern := strings.NewReplacer(`\ `, " ", `\#`, "#").Replace(parsed["match"])
			if parsed["category"] != "Groceries" ||
				!regexp.MustCompile("(?i)"+pattern).MatchString("Einkauf "+strings.ToUpper(text)+" 01.09.2026") {
				t.Errorf("%v", parsed)
			}
		})
	}
}

func TestTomlBlockForATransfer(t *testing.T) {
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(bakery), M{"2": change("Transfer", "Bäckerei")}).Want(200)
	got := tomlRule(t, ruleList(w, mum)[0]["toml"].(string))
	if got["match"] != "Bäckerei" || got["action"] != "transfer" || len(got) != 2 {
		t.Errorf("%v", got)
	}
}

func TestSchemaListsRules(t *testing.T) {
	w, mum := importMum(t)
	ruleImport(w, mum, ruleCSV(bakery), M{"2": change("Groceries", "Bäckerei")}).Want(200)
	schema := w.Client(mum).Get(importPath + "/schema").Want(200)
	if want := `"x-rules":[{"contains":"Bäckerei","category":"Groceries"}]`; !strings.Contains(string(schema.Body), want) {
		t.Errorf("%s", schema.Body)
	}
}

// addRule is a rule as the preview's "remember" saves it, with a fixed age.
func addRule(w *apitest.World, text, category string, day int) {
	w.T.Helper()
	w.Exec("INSERT INTO import_rules (id, text, category_id, receipt_expected, created_at) VALUES (?, ?, ?, 0, ?)",
		db.NewID(), text, w.CategoryID(category), time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05.000000"))
}

func bookedAs(w *apitest.World, headers apitest.Headers, descriptions ...string) []any {
	w.T.Helper()
	lines := []string{}
	for i, d := range descriptions {
		lines = append(lines, fmt.Sprintf("2026-09-0%d,Bank,Unsorted,10.00,,%s,m:%d", i+1, d, i))
	}
	return rowColumn(ruleRows(w, headers, ruleCSV(lines...), nil), "category")
}

func wantCategories(t *testing.T, got []any, want ...any) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestWholeWords(t *testing.T) {
	w, mum := importMum(t)
	addRule(w, "CSS", "Healthcare", 1)
	wantCategories(t, bookedAs(w, mum, "LSV CSS Versicherung", "ACCSSO Shop", "css"), "Healthcare", "Unsorted", "Healthcare")
}

func TestSeparators(t *testing.T) {
	w, mum := importMum(t)
	addRule(w, "BIKE-IMPORT", "Entertainment", 1)
	addRule(w, "H&M", "Clothing", 2)
	addRule(w, "S.OLIVER", "Clothing", 3)
	wantCategories(t, bookedAs(w, mum, "Einkauf bike-import.ch", "H&M Stans", "s.Oliver Kriens", "H&MX"),
		"Entertainment", "Clothing", "Clothing", "Unsorted")
}

func TestLongestWins(t *testing.T) {
	w, mum := importMum(t)
	addRule(w, "DOSENBACH", "Clothing", 1)
	addRule(w, "DOSENBACH SPORT", "Entertainment", 2)
	wantCategories(t, bookedAs(w, mum, "Dosenbach Sport Stans", "Dosenbach Stans"), "Entertainment", "Clothing")
}

func TestEqualLengthOlderWins(t *testing.T) {
	w, mum := importMum(t)
	addRule(w, "Muster", "Groceries", 2)
	addRule(w, "muster", "Clothing", 1)
	wantCategories(t, bookedAs(w, mum, "Bäckerei Muster"), "Clothing")
}

func TestCreateListUpdateDeleteRule(t *testing.T) {
	w, mum := importMum(t)
	groceries, clothing := w.CategoryID("Groceries"), w.CategoryID("Clothing")
	rule := w.Client(mum).Post(importRulesPath, M{"text": " Coop ", "category_id": groceries}).Want(200).JSON()
	wantValues(t, rule, M{"text": "Coop", "category_id": groceries, "category": "Groceries", "receipt_expected": false})
	if got := ruleList(w, mum); len(got) != 1 || got[0]["id"] != rule["id"] {
		t.Errorf("%v", got)
	}
	path := importRulesPath + "/" + rule["id"].(string)
	changed := w.Client(mum).Put(path, M{"text": "Coop City", "category_id": clothing, "receipt_expected": true}).Want(200).JSON()
	wantValues(t, changed, M{"text": "Coop City", "category": "Clothing", "receipt_expected": true})
	wantValues(t, w.Client(mum).Put(path, M{"receipt_expected": false}).Want(200).JSON(), M{"text": "Coop City"})
	w.Client(mum).Delete(path).Want(200)
	if got := ruleList(w, mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
	w.Client(mum).Put(path, M{"text": "x y"}).Want(404)
}

func TestRuleTextUniqueIgnoringCase(t *testing.T) {
	w, mum := importMum(t)
	groceries := w.CategoryID("Groceries")
	w.Client(mum).Post(importRulesPath, M{"text": "Coop", "category_id": groceries}).Want(200)
	wantDetail(t, w.Client(mum).Post(importRulesPath, M{"text": "COOP", "category_id": groceries}), 400,
		"There is already a rule for this text")
	other := w.Client(mum).Post(importRulesPath, M{"text": "Denner", "category_id": groceries}).Want(200).JSON()
	path := importRulesPath + "/" + other["id"].(string)
	w.Client(mum).Put(path, M{"text": "coop"}).Want(400)
	// Its own text in other spelling is fine
	w.Client(mum).Put(path, M{"text": "DENNER"}).Want(200)
}

func TestRuleTextLength(t *testing.T) {
	w, mum := importMum(t)
	for _, text := range []string{"a", "  a  ", strings.Repeat("x", 121)} {
		w.Client(mum).Post(importRulesPath, M{"text": text, "category_id": w.CategoryID("Groceries")}).Want(400)
	}
}

func TestRuleCategories(t *testing.T) {
	w, mum := importMum(t)
	ok := w.Client(mum).Post(importRulesPath, M{"text": "Übertrag", "category_id": w.CategoryID("Transfer")}).Want(200).JSON()
	if ok["category_type"] != "TRANSFER" {
		t.Errorf("%v", ok)
	}
	wantDetail(t, w.Client(mum).Post(importRulesPath, M{"text": "Ausgleich", "category_id": w.CategoryID("Settle up")}), 400,
		"Rules can only set income, expense or Transfer categories")
	w.Client(mum).Post(importRulesPath, M{"text": "Lohn AG", "category_id": "nope"}).Want(404)
}

func TestRulesParentsOnly(t *testing.T) {
	w, mum := importMum(t)
	kid := w.Register("kid", "CHILD").Headers
	groceries := w.CategoryID("Groceries")
	rule := w.Client(mum).Post(importRulesPath, M{"text": "Coop", "category_id": groceries}).Want(200).JSON()
	w.Client(kid).Post(importRulesPath, M{"text": "Migros", "category_id": groceries}).Want(403)
	w.Client(kid).Put(importRulesPath+"/"+rule["id"].(string), M{"text": "Migros"}).Want(403)
}

func TestRememberKeepsReceiptExpected(t *testing.T) {
	w, mum := importMum(t)
	rule := w.Client(mum).Post(importRulesPath,
		M{"text": "Bäckerei", "category_id": w.CategoryID("Groceries"), "receipt_expected": true}).Want(200).JSON()
	ruleImport(w, mum, ruleCSV("2026-09-06,Bank,Other Income,5.00,,Bäckerei Gutschrift,bank:9"),
		M{"2": change("Salary", "bäckerei")}).Want(200)
	got := ruleList(w, mum)
	if len(got) != 1 {
		t.Fatalf("%v", got)
	}
	wantValues(t, got[0], M{"id": rule["id"], "category": "Salary", "receipt_expected": true})
}
