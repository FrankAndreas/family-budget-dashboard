package api_test

// tests/test_bank_rows.py: imported bank lines are linked to their booking.

import (
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func twoLines() []statementLine {
	return []statementLine{bankLine("Zahlung Muster", -5.5, "2026-09-02"), bankLine("Gutschrift Muster", 20, "2026-09-03")}
}

var twoLineFile = bankFile(
	bankCSVLine("Zahlung Muster", "-5.5", "2026-09-02", "", "994.5"),
	bankCSVLine("Gutschrift Muster", "20", "2026-09-03", "", "1014.5"),
)

// bankRowValues are the stored rows, by day.
func bankRowValues(w *apitest.World) [][]any {
	w.T.Helper()
	rows, err := w.DB.Query(`SELECT booked_on || '', valuta_on || '', text, amount, balance, coalesce(transaction_id, ''),
		account_id FROM bank_rows ORDER BY booked_on`)
	if err != nil {
		w.T.Fatal(err)
	}
	defer rows.Close()
	out := [][]any{}
	for rows.Next() {
		var booked, valuta, text, transaction, account string
		var amount, balance int64
		if err := rows.Scan(&booked, &valuta, &text, &amount, &balance, &transaction, &account); err != nil {
			w.T.Fatal(err)
		}
		out = append(out, []any{booked, valuta, text, amount, balance, transaction, account})
	}
	return out
}

func TestImportWritesBankRows(t *testing.T) {
	w, mum, account := household(t)
	if n := importedCount(t, bankRun(w, mum, twoLineFile)); n != 2 {
		t.Errorf("%v", n)
	}
	ids := map[any]string{}
	for _, b := range listedTx(w, mum, account, "") {
		ids[b["amount"]] = b["id"].(string)
	}
	want := [][]any{
		{"2026-09-02", "2026-09-02", "Zahlung Muster", int64(-550), int64(99450), ids[-5.5], account},
		{"2026-09-03", "2026-09-03", "Gutschrift Muster", int64(2000), int64(101450), ids[20.0], account},
	}
	if got := bankRowValues(w); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestNormalImportWritesNone(t *testing.T) {
	w, mum, _ := household(t)
	content := "date,account,category,amount\n2026-09-01,Household,Groceries,5\n"
	if n := importedCount(t, imports(w, mum, content)); n != 1 {
		t.Errorf("%v", n)
	}
	if got := bankRowValues(w); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestLinkedLineIsDuplicateOnReupload(t *testing.T) {
	w, mum, account := household(t)
	bankRun(w, mum, twoLineFile).Want(200)
	other := w.AddTransaction(mum, account, listedTx(w, mum, account, "")[0]["category_id"].(string), 5.5, nil).
		Want(200).JSON()["id"]
	var created string
	if err := w.DB.QueryRow("SELECT transaction_id FROM bank_rows WHERE amount = -550").Scan(&created); err != nil {
		t.Fatal(err)
	}
	w.Exec("UPDATE bank_rows SET transaction_id = ? WHERE amount = -550", other)
	deleteTx(w, mum, created).Want(200)
	got := rowColumn(rowsOf(bankPreview(w, mum, twoLineFile)), "status")
	if !reflect.DeepEqual(got, []any{"duplicate", "duplicate"}) {
		t.Errorf("%v", got)
	}
}

func TestUnlinkedLineIsDuplicateOnReupload(t *testing.T) {
	w, mum, account := household(t)
	bankRun(w, mum, twoLineFile).Want(200)
	for _, b := range listedTx(w, mum, account, "") {
		deleteTx(w, mum, b["id"]).Want(200)
	}
	got := rowColumn(rowsOf(bankPreview(w, mum, twoLineFile)), "status")
	if !reflect.DeepEqual(got, []any{"duplicate", "duplicate"}) {
		t.Errorf("%v", got)
	}
}

func TestDeleteBookingKeepsRow(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, twoLines()...)
	first := listedTx(w, mum, account, "")[0]["id"]
	deleteTx(w, mum, first).Want(200)
	var unlinked int
	if err := w.DB.QueryRow("SELECT count(*) FROM bank_rows WHERE transaction_id IS NULL").Scan(&unlinked); err != nil {
		t.Fatal(err)
	}
	if count(w, "bank_rows") != 2 || unlinked != 1 {
		t.Errorf("%d rows, %d unlinked", count(w, "bank_rows"), unlinked)
	}
}

func TestDeleteAccountWithRows(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, twoLines()...)
	w.Client(mum).Delete(accountsPath + "/" + account).Want(200)
	if count(w, "bank_rows") != 0 {
		t.Error("rows left")
	}
}
