package api_test

// tests/test_one_save_per_request.py: a booking request saves once, after every check passed; a rejected change leaves
// nothing half saved.

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func oneBooking(t *testing.T) (*apitest.World, apitest.Headers, string, map[string]any) {
	t.Helper()
	w, mum, account := mumWithAccount(t)
	return w, mum, account, book(w, mum, account, "Groceries", 10, M{"description": "Coop"})
}

func TestFlagNotKeptWhenTheRestIsRejected(t *testing.T) {
	w, mum, account, created := oneBooking(t)
	putTx(w, mum, created["id"], M{"receipt_expected": true, "category_id": "missing"}).Want(400)
	if byID(listedTx(w, mum, account, ""))[created["id"].(string)]["receipt_expected"] != false {
		t.Error("the flag was kept")
	}
}

func TestTextNotKeptWhenThePurchaseIsRejected(t *testing.T) {
	w, mum, account, created := oneBooking(t)
	putTx(w, mum, created["id"], M{"description": "Changed", "asset_purchase": true}).Want(400)
	if got := byID(listedTx(w, mum, account, ""))[created["id"].(string)]["description"]; got != "Coop" {
		t.Errorf("%v", got)
	}
}

func TestNoBookingWhenThePurchaseIsRejected(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	w.AddTransaction(mum, account, w.CategoryID("Groceries"), 10, M{"asset_purchase": true}).Want(400)
	if got := listedTx(w, mum, account, ""); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestFlagAloneIsSaved(t *testing.T) {
	w, mum, account, created := oneBooking(t)
	putTx(w, mum, created["id"], M{"receipt_expected": true}).Want(200)
	if byID(listedTx(w, mum, account, ""))[created["id"].(string)]["receipt_expected"] != true {
		t.Error("the flag wasn't kept")
	}
}
