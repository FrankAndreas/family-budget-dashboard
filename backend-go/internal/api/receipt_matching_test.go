package api_test

// tests/test_receipt_matching.py: a receipt that comes after the statement goes onto the bank booking that paid it.
// statement() stands for the import, which comes in task 11.

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func payments(w *apitest.World, headers apitest.Headers, account, day string, total float64) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Get(fmt.Sprintf("%s/%s/payments?date=%s&total=%v", accountsPath, account, day, total))
}

func wantPayments(w *apitest.World, headers apitest.Headers, account, day string, total float64, want ...string) {
	w.T.Helper()
	got := idsOf(payments(w, headers, account, day, total).Want(200).List())
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		w.T.Errorf("%s %v: %v, want %v", day, total, got, want)
	}
}

func TestPaymentsForReceipt(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, "Einkauf TWINT Muster Laden")["id"].(string)
	wantPayments(w, mum, account, "2026-08-30", 84.30, booking)
	wantPayments(w, mum, account, "2026-09-05", 84.30)
	wantPayments(w, mum, account, "2026-08-01", 84.30)
	wantPayments(w, mum, account, "2026-08-30", 90)
	wantPayments(w, mum, account, "2026-08-30", 85.0, booking)
}

func TestBookingWithItemsIsNoCandidate(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, payment)
	putTx(w, mum, booking["id"], M{"items": itemsOf(w, "Groceries", 84.3)}).Want(200)
	wantPayments(w, mum, account, "2026-08-30", 84.30)
}

func TestReceiptOntoPaymentKeepsBalance(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, payment)
	pending := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()
	result := putTx(w, mum, booking["id"], M{
		"items": itemsOf(w, "Clothing", 50.0, 33.4), "date": "2026-08-30T12:00:00", "description": "Muster Laden",
		"attachment_ids": []any{pending["id"]},
	}).Want(200).JSON()
	if result["amount"] != -84.3 || result["category_id"] != w.CategoryID("Clothing") ||
		!strings.HasPrefix(result["date"].(string), "2026-08-30") || !reflect.DeepEqual(result["state"], confirmed) {
		t.Errorf("%v", result)
	}
	if got := w.Balance(mum, account); got != -84.3 {
		t.Errorf("%v", got)
	}
}

func TestPaymentsNeedWriteAccess(t *testing.T) {
	w, mum, account := household(t)
	imported(w, mum, account, -84.30, payment)
	dad := w.Register("dad", "PARENT").Headers
	w.Client(mum).Put(base+"/shares/"+w.UserID(mum, "dad"), M{"level": "VIEW"}).Want(200)
	payments(w, dad, account, "2026-08-30", 84.30).Want(403)
}
