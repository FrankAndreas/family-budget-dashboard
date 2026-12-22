package api_test

// tests/test_bank_rows.py: imported bank lines are linked to their booking. The tests of the import itself come in task
// 11.

import "testing"

func twoLines(account string) []statementLine {
	return []statementLine{bankLine("Zahlung Muster", -5.5, "2026-09-02"), bankLine("Gutschrift Muster", 20, "2026-09-03")}
}

func TestDeleteBookingKeepsRow(t *testing.T) {
	w, mum, account := household(t)
	statement(w, account, twoLines(account)...)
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
	statement(w, account, twoLines(account)...)
	w.Client(mum).Delete(accountsPath + "/" + account).Want(200)
	if count(w, "bank_rows") != 0 {
		t.Error("rows left")
	}
}
