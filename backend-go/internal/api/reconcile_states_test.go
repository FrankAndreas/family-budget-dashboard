package api_test

// tests/test_reconcile_states.py: whether the bank confirmed a booking, and the account's open points. Invented data.

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const accountsPath = base + "/accounts"

func household(t *testing.T) (*apitest.World, apitest.Headers, string) {
	t.Helper()
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	got := w.Client(mum).Post(accountsPath, M{"name": "Household", "type": "BANK", "iban": "CH93 0076 2011 6238 5295 7"})
	return w, mum, got.Want(200).JSON()["id"].(string)
}

// typed books by hand.
func typed(w *apitest.World, headers apitest.Headers, account string, amount float64, day ...string) string {
	w.T.Helper()
	at := "2026-09-03"
	if len(day) > 0 {
		at = day[0]
	}
	return book(w, headers, account, "Groceries", amount, M{"date": at + "T12:00:00Z"})["id"].(string)
}

func listedByID(w *apitest.World, headers apitest.Headers, account string) map[string]map[string]any {
	w.T.Helper()
	return byID(listedTx(w, headers, account, ""))
}

func stateOf(w *apitest.World, headers apitest.Headers, account, transaction string) map[string]any {
	w.T.Helper()
	return listedByID(w, headers, account)[transaction]["state"].(map[string]any)
}

func card(w *apitest.World, headers apitest.Headers, account string) map[string]any {
	w.T.Helper()
	for _, a := range w.Client(headers).Get(accountsPath).Want(200).List() {
		if a["id"] == account {
			return a
		}
	}
	w.T.Fatal("no such account")
	return nil
}

func only(w *apitest.World, headers apitest.Headers, account string) string {
	w.T.Helper()
	listed := listedTx(w, headers, account, "")
	if len(listed) != 1 {
		w.T.Fatalf("%v", listed)
	}
	return listed[0]["id"].(string)
}

func TestNoStatesBeforeFirstImport(t *testing.T) {
	w, mum, account := household(t)
	booking := typed(w, mum, account, 30)
	want := M{"confirmation": nil, "receipt_missing": false, "differs": false}
	if got := stateOf(w, mum, account, booking); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if c := card(w, mum, account); c["open_points"] != 0.0 || c["not_confirmed"] != 0.0 {
		t.Errorf("%v", c)
	}
}

func TestConfirmedByImport(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, bankLine("Zahlung Muster", -5))
	booking := listedByID(w, mum, account)[only(w, mum, account)]
	if booking["state"].(map[string]any)["confirmation"] != "confirmed" {
		t.Errorf("%v", booking["state"])
	}
	rows := sub(booking, "bank_rows")
	if len(rows) != 1 || rows[0]["text"] != "Zahlung Muster" || rows[0]["amount"] != -5.0 {
		t.Errorf("%v", rows)
	}
}

func TestNotConfirmedThenNoPayment(t *testing.T) {
	w, mum, account := household(t)
	booking := typed(w, mum, account, 30)
	statement(w, mum, account, bankLine("Zahlung Muster", -5, "2026-09-09"))
	if got := stateOf(w, mum, account, booking)["confirmation"]; got != "not_confirmed" {
		t.Errorf("%v", got)
	}
	statement(w, mum, account, bankLine("Zahlung Beispiel", -6, "2026-09-10"))
	if got := stateOf(w, mum, account, booking)["confirmation"]; got != "no_payment" {
		t.Errorf("%v", got)
	}
}

func TestPartlyPaid(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, bankLine("Zahlung Muster", -40))
	booking := typed(w, mum, account, 100)
	w.Exec("UPDATE bank_rows SET transaction_id = ?", booking)
	if got := stateOf(w, mum, account, booking)["confirmation"]; got != "partly_paid" {
		t.Errorf("%v", got)
	}
}

func TestReceiptMissingFromRule(t *testing.T) {
	w, mum, account := household(t)
	w.Client(mum).Post(importRulesPath, M{"text": "MUSTER", "category_id": w.CategoryID("Groceries"), "receipt_expected": true}).
		Want(200)
	statement(w, mum, account, bankLine("Einkauf TWINT Muster", -84.30), bankLine("Zahlung Beispiel", -5))
	bookings := map[any]map[string]any{}
	for _, b := range listedTx(w, mum, account, "") {
		bookings[b["description"]] = b
	}
	muster, other := bookings["Einkauf TWINT Muster"], bookings["Zahlung Beispiel"]
	missing := func(b map[string]any) any { return b["state"].(map[string]any)["receipt_missing"] }
	if muster["receipt_expected"] != true || missing(muster) != true || missing(other) != false {
		t.Errorf("%v %v", muster, other)
	}
	uploadTo(w, mum, muster["id"].(string), "beleg.png", apitest.PNG).Want(200)
	if got := stateOf(w, mum, account, muster["id"].(string))["receipt_missing"]; got != false {
		t.Errorf("%v", got)
	}
}

func TestDiffersAndAccept(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, bankLine("Zahlung Muster", -5))
	booking := only(w, mum, account)
	w.Exec("UPDATE transactions SET difference = -250 WHERE id = ?", booking)
	if stateOf(w, mum, account, booking)["differs"] != true {
		t.Error("doesn't differ")
	}
	putTx(w, mum, booking, M{"difference_accepted": true}).Want(200)
	if stateOf(w, mum, account, booking)["differs"] != false {
		t.Error("still differs")
	}
}

func TestSmallDifferenceDoesntWarn(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, bankLine("Zahlung Muster", -5))
	booking := only(w, mum, account)
	w.Exec("UPDATE transactions SET difference = 90 WHERE id = ?", booking)
	if stateOf(w, mum, account, booking)["differs"] != false {
		t.Error("differs")
	}
}

func TestCashHasNoState(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, bankLine("Zahlung Muster", -5))
	w.Client(mum).Put(accountsPath+"/"+account, M{"type": "CASH"}).Want(200)
	booking := typed(w, mum, account, 30)
	if got := stateOf(w, mum, account, booking)["confirmation"]; got != nil {
		t.Errorf("%v", got)
	}
	if got := card(w, mum, account)["open_points"]; got != 0.0 {
		t.Errorf("%v", got)
	}
}

func TestOpenFilterAndSummary(t *testing.T) {
	w, mum, account := household(t)
	statement(w, mum, account, bankLine("Zahlung Muster", -5, "2026-09-20"))
	openOne := typed(w, mum, account, 30)
	typed(w, mum, account, 12, "2026-09-25")
	all := listedByID(w, mum, account)
	if len(all) != 3 {
		t.Fatalf("%v", all)
	}
	want := map[string]bool{openOne: true}
	for id, b := range all {
		if b["state"].(map[string]any)["confirmation"] == "not_confirmed" {
			want[id] = true
		}
	}
	open := listedTx(w, mum, account, "?open=1")
	got := map[string]bool{}
	for _, id := range idsOf(open) {
		got[id] = true
	}
	if !reflect.DeepEqual(got, want) || len(open) != 2 {
		t.Errorf("%v, want %v", got, want)
	}
	if c := card(w, mum, account); fmt.Sprint(c["open_points"], " ", c["not_confirmed"]) != "2 -42" {
		t.Errorf("%v", c)
	}
}

func TestToggleReceiptExpected(t *testing.T) {
	w, mum, account := household(t)
	booking := typed(w, mum, account, 30)
	response := putTx(w, mum, booking, M{"receipt_expected": true}).Want(200).JSON()
	if response["receipt_expected"] != true || response["state"].(map[string]any)["receipt_missing"] != true {
		t.Errorf("%v", response)
	}
	receipt := receiptOf(w, mum, account, []M{item("Brot", 3.5, w.CategoryID("Groceries"))}).Want(200).JSON()
	putTx(w, mum, receipt["id"], M{"receipt_expected": true}).Want(200)
}
