package api_test

// tests/test_transfers.py.

import (
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestNewCategories(t *testing.T) {
	w := apitest.New(t)
	types := map[any]any{}
	for _, c := range w.Client().Get(base + "/categories").Want(200).List() {
		types[c["name"]] = c["type"]
	}
	if types["Transfer"] != "TRANSFER" || types["Unsorted"] != "EXPENSE" || types["Reimbursements"] != "INCOME" {
		t.Errorf("%v", types)
	}
}

const transferHeader = "date,account,category,amount,direction,description,for,item"

func transferMum(t *testing.T) (w *apitest.World, mum apitest.Headers, bank, migros string) {
	t.Helper()
	w = apitest.New(t)
	mum = w.Register("mum", "PARENT").Headers
	return w, mum, w.CreateAccount(mum, "Bank"), w.CreateAccount(mum, "Migros")
}

func importFileOf(w *apitest.World, headers apitest.Headers, lines ...string) map[string]any {
	w.T.Helper()
	return imports(w, headers, csvOf(transferHeader, lines...)).Want(200).JSON()
}

func transferRows(w *apitest.World, headers apitest.Headers, lines ...string) []map[string]any {
	w.T.Helper()
	return rowsOf(previewed(w, headers, csvOf(transferHeader, lines...)))
}

func transferID(w *apitest.World, headers apitest.Headers, account string) string {
	w.T.Helper()
	for _, b := range listedTx(w, headers, account, "") {
		if b["category_id"] == w.CategoryID("Transfer") {
			return b["id"].(string)
		}
	}
	w.T.Fatal("no transfer")
	return ""
}

func transferred(t *testing.T) (*apitest.World, apitest.Headers, string, string) {
	t.Helper()
	w, mum, bank, _ := transferMum(t)
	importFileOf(w, mum, "2026-09-01,Bank,Transfer,84.30,out,,,")
	return w, mum, bank, transferID(w, mum, bank)
}

func TestImportBothDirections(t *testing.T) {
	w, mum, bank, migros := transferMum(t)
	result := importFileOf(w, mum,
		"2026-09-01,Bank,Transfer,84.30,out,Migros,,", "2026-09-01,Migros,Transfer,84.30,in,From bank,,")
	wantValues(t, result, M{"imported": 2.0, "skipped": 0.0})
	if a, b := w.Balance(mum, bank), w.Balance(mum, migros); a != -84.30 || b != 84.30 {
		t.Errorf("%v %v", a, b)
	}
}

func TestImportDirectionCaseAndSpaces(t *testing.T) {
	w, mum, _, _ := transferMum(t)
	if rows := transferRows(w, mum, "2026-09-01,Bank,transfer,5, OUT ,,,"); rows[0]["status"] != "ok" {
		t.Errorf("%v", rows)
	}
}

func TestImportErrors(t *testing.T) {
	for _, c := range [][2]string{
		{"2026-09-01,Bank,Transfer,5,,,,", "direction is required for a transfer (in or out)"},
		{"2026-09-01,Bank,Transfer,5,sideways,,,", "direction 'sideways': use in or out"},
		// An expense row may say "in" (a refund) or "out"; income rows take their sign from the category
		{"2026-09-01,Bank,Salary,5,out,,,", "direction is only for transfers, and in for a refund in an expense category"},
		{"2026-09-01,Bank,Settle up,5,out,,,", "Settle up can't be imported; use the Common tab"},
	} {
		w, mum, _, _ := transferMum(t)
		row := transferRows(w, mum, c[0])[0]
		if row["status"] != "error" || !slices.Contains(errorsOf(row), c[1]) {
			t.Errorf("%s: %v", c[0], row)
		}
	}
}

func TestImportTransferTakesNoTags(t *testing.T) {
	w, mum, _, _ := transferMum(t)
	w.AddMember("Kim")
	row := transferRows(w, mum, "2026-09-01,Bank,Transfer,5,out,,Kim,")[0]
	if !slices.Contains(errorsOf(row), "A transfer can't be for a child, shared or linked to an investment") {
		t.Errorf("%v", row)
	}
}

func TestImportDuplicateByDayAmountAndDirection(t *testing.T) {
	w, mum, _, _ := transferMum(t)
	importFileOf(w, mum, "2026-09-01,Bank,Transfer,5,out,,,")
	rows := transferRows(w, mum, "2026-09-01,Bank,Transfer,5,out,,,", "2026-09-01,Bank,Transfer,5,in,,,")
	if got := rowColumn(rows, "status"); !slices.Equal(got, []any{"duplicate", "ok"}) {
		t.Errorf("%v", got)
	}
}

func TestImportSchema(t *testing.T) {
	w, mum, _, _ := transferMum(t)
	schema := w.Client(mum).Get(importPath + "/schema").Want(200).JSON()
	items := schema["properties"].(map[string]any)["transactions"].(map[string]any)["items"].(map[string]any)
	props := items["properties"].(map[string]any)
	enum := props["category"].(map[string]any)["enum"].([]any)
	if !slices.Contains(enum, any("Transfer")) || slices.Contains(enum, any("Settle up")) ||
		!slices.Equal(props["direction"].(map[string]any)["enum"].([]any), []any{"in", "out"}) {
		t.Errorf("%v", props)
	}
	types := schema["x-category-types"].(map[string]any)
	wantValues(t, types, M{"Transfer": "TRANSFER", "Groceries": "EXPENSE", "Salary": "INCOME"})
	if _, ok := types["Settle up"]; ok {
		t.Errorf("%v", types)
	}
}

func TestDeleteRestoresBalance(t *testing.T) {
	w, mum, bank, transfer := transferred(t)
	deleteTx(w, mum, transfer).Want(200)
	if got := w.Balance(mum, bank); got != 0 {
		t.Errorf("%v", got)
	}
}

func TestDescriptionAndDateEditable(t *testing.T) {
	w, mum, bank, transfer := transferred(t)
	response := putTx(w, mum, transfer, M{"description": "To Migros", "date": "2026-09-02T12:00:00Z"}).Want(200).JSON()
	if response["amount"] != -84.30 || response["date"] != "2026-09-02T12:00:00Z" || response["description"] != "To Migros" {
		t.Errorf("%v", response)
	}
	if got := w.Balance(mum, bank); got != -84.30 {
		t.Errorf("%v", got)
	}
}

func TestAmountAndCategoryFixed(t *testing.T) {
	w, mum, _, transfer := transferred(t)
	for _, change := range []M{
		{"amount": 10}, {"category_id": w.CategoryID("Groceries")}, {"description": "x", "amount": 84.30},
	} {
		wantDetail(t, putTx(w, mum, transfer, change), 400,
			"Only the date and description of a transfer can be changed")
	}
	// Its own category again is no change
	putTx(w, mum, transfer, M{"category_id": w.CategoryID("Transfer")}).Want(200)
	wantDetail(t, putTx(w, mum, transfer, M{"items": []M{item("x", 1, w.CategoryID("Groceries"))}}), 400,
		"Items need an expense category")
}

func TestNothingBecomesATransfer(t *testing.T) {
	w, mum, bank := mumWithAccount(t)
	expense := book(w, mum, bank, "Groceries", 5)
	putTx(w, mum, expense["id"], M{"category_id": w.CategoryID("Transfer")}).Want(400)
}

func TestFormCannotBookATransfer(t *testing.T) {
	w, mum, bank := mumWithAccount(t)
	w.AddTransaction(mum, bank, w.CategoryID("Transfer"), 5, nil).Want(400)
}

// TestSettleUpUnchanged: what a settlement booked can be neither deleted nor changed.
func settled(t *testing.T) (*apitest.World, apitest.Headers, string) {
	t.Helper()
	w, mum, bank := mumWithAccount(t)
	// Admin pays mum: her booking of the settlement
	admin := w.AdminHeaders()
	w.Client(admin).Post(base+"/settlements", M{
		"from_user_id": w.UserID(mum, apitest.Admin), "to_user_id": w.UserID(mum, "mum"), "amount": 50,
		"from_account_id": w.CreateAccount(admin, "Admin bank"), "to_account_id": bank,
	}).Want(200)
	return w, mum, listedTx(w, mum, bank, "")[0]["id"].(string)
}

func TestCannotDelete(t *testing.T) {
	w, mum, transaction := settled(t)
	wantDetail(t, deleteTx(w, mum, transaction), 400, "Undo the settlement in the Common tab instead")
	if count(w, "transactions") != 2 || count(w, "settlements") != 1 {
		t.Error("deleted")
	}
}

func TestCannotEdit(t *testing.T) {
	w, mum, transaction := settled(t)
	putTx(w, mum, transaction, M{"description": "x"}).Want(400)
	// The marks of the reconciliation may change on any booking
	putTx(w, mum, transaction, M{"receipt_expected": true}).Want(200)
}
