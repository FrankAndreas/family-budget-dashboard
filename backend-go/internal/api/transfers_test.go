package api_test

// tests/test_transfers.py. The files of its imports come in task 11 (pending-tests.txt); the bookings they make are
// put into the database here.

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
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

// inserted is a booking of the category as an import makes it.
func inserted(w *apitest.World, account, category string, cents int) string {
	w.T.Helper()
	id := db.NewID()
	w.Exec(`INSERT INTO transactions (id, account_id, category_id, amount, date, split_shares)
		VALUES (?, ?, ?, ?, '2026-09-01 12:00:00.000000', 'null')`, id, account, w.CategoryID(category), cents)
	return id
}

func transferred(t *testing.T) (*apitest.World, apitest.Headers, string, string) {
	t.Helper()
	w, mum, bank := mumWithAccount(t)
	return w, mum, bank, inserted(w, bank, "Transfer", -8430)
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
