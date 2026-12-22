package api_test

// tests/test_review_fixes.py: the fixes of the 2026-10 functional review. Budgets come later.

import (
	"net/http"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestCategoriesSeeded(t *testing.T) {
	w := apitest.New(t)
	if got := len(w.Client().Get(base + "/categories").Want(200).List()); got != 22 {
		t.Errorf("%d", got)
	}
	// "Settle up" is only booked by settling up in the common budget
	p := w.Register("p", "PARENT").Headers
	account := w.CreateAccount(p, "Bank")
	w.AddTransaction(p, account, w.CategoryID("Settle up"), 5, nil).Want(400)
}

func TestNoSignUp(t *testing.T) {
	w := apitest.New(t)
	body := M{"username": "x", "pin": "1234"}
	w.Client(w.AdminHeaders()).Post(base+"/users", body).Want(405)
	if got := w.Client().Post(base+"/register", body).Status; got != http.StatusNotFound && got != 405 {
		t.Errorf("%d", got)
	}
}

func TestRemovedUserLockedOut(t *testing.T) {
	w := apitest.New(t)
	w.Register("p", "PARENT")
	child := w.Register("kid", "CHILD").Headers
	w.RemoveFromHub("kid")
	w.Client(child).Get(base + "/me").Want(403)
}

func parentP(t *testing.T) (*apitest.World, apitest.Headers, string) {
	t.Helper()
	w := apitest.New(t)
	p := w.Register("p", "PARENT").Headers
	return w, p, w.CreateAccount(p, "Bank")
}

func TestCategoryDecidesSign(t *testing.T) {
	w, p, account := parentP(t)
	if got := book(w, p, account, "Groceries", 50)["amount"]; got != -50.0 {
		t.Errorf("%v", got)
	}
	if got := book(w, p, account, "Salary", -200)["amount"]; got != 200.0 {
		t.Errorf("%v", got)
	}
	if got := w.Balance(p, account); got != 150 {
		t.Errorf("%v", got)
	}
}

func TestRejectsZeroAndUnknownCategory(t *testing.T) {
	w, p, account := parentP(t)
	w.AddTransaction(p, account, w.CategoryID("Groceries"), 0, nil).Want(422)
	w.AddTransaction(p, account, "nope", 5, nil).Want(400)
}

func TestEditAdjustsBalance(t *testing.T) {
	w, p, account := parentP(t)
	tx := book(w, p, account, "Groceries", 30)
	putTx(w, p, tx["id"], M{"amount": 40}).Want(200)
	if got := w.Balance(p, account); got != -40 {
		t.Errorf("%v", got)
	}
	edited := putTx(w, p, tx["id"], M{"category_id": w.CategoryID("Salary")}).Want(200).JSON()
	if edited["amount"] != 40.0 || w.Balance(p, account) != 40 {
		t.Errorf("%v", edited)
	}
}

func TestDeleteReversesBalance(t *testing.T) {
	w, p, account := parentP(t)
	tx := book(w, p, account, "Groceries", 30)
	deleteTx(w, p, tx["id"]).Want(200)
	if got := w.Balance(p, account); got != 0 {
		t.Errorf("%v", got)
	}
	wantDetail(t, deleteTx(w, p, tx["id"]), 404, "Transaction not found")
}

func TestPaginationReturnsEverything(t *testing.T) {
	w, p, account := parentP(t)
	groceries := w.CategoryID("Groceries")
	for range 105 {
		w.AddTransaction(p, account, groceries, 1, nil).Want(200)
	}
	seen := map[string]bool{}
	for _, skip := range []string{"0", "100"} {
		for _, id := range idsOf(listedTx(w, p, account, "?skip="+skip+"&limit=100")) {
			seen[id] = true
		}
	}
	if len(seen) != 105 {
		t.Errorf("%d", len(seen))
	}
}

func TestDatesAreUTC(t *testing.T) {
	w, p, account := parentP(t)
	got := book(w, p, account, "Groceries", 1, M{"date": "2026-11-01T00:30:00+01:00"})
	if got["date"] != "2026-10-31T23:30:00Z" {
		t.Errorf("%v", got["date"])
	}
	// Old exports have naive dates, which were always UTC
	got = book(w, p, account, "Groceries", 1, M{"date": "2026-01-20T14:28:36"})
	if got["date"] != "2026-01-20T14:28:36Z" {
		t.Errorf("%v", got["date"])
	}
}

func TestAmountsRoundedToCents(t *testing.T) {
	w, p, account := parentP(t)
	for range 10 {
		book(w, p, account, "Salary", 0.1)
	}
	if got := w.Balance(p, account); got != 1.0 {
		t.Errorf("%v", got)
	}
	if got := book(w, p, account, "Salary", 1.005)["amount"]; got != 1.0 && got != 1.01 {
		t.Errorf("%v", got)
	}
}

func TestAccountDeleteOwnerOnly(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	w.Client(dad).Delete(accountsPath + "/" + account).Want(403)
	w.Client(mum).Delete(accountsPath + "/" + account).Want(200)
}

func TestAccountRename(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	response := w.Client(mum).Put(accountsPath+"/"+account, M{"name": "Savings", "type": "SAVINGS"}).Want(200).JSON()
	if response["name"] != "Savings" || response["type"] != "SAVINGS" {
		t.Errorf("%v", response)
	}
	w.Client(dad).Put(accountsPath+"/"+account, M{"name": "x"}).Want(403)
}

// Only someone the family hub no longer lists can be deleted here
func TestActiveParentProtected(t *testing.T) {
	w := apitest.New(t)
	parent := w.AdminHeaders()
	id := w.UserID(parent, apitest.Admin)
	w.Client(parent).Delete(base + "/users/" + id).Want(409)
}

func TestDeleteUserRemovesTheirData(t *testing.T) {
	w := apitest.New(t)
	parent := w.Register("p", "PARENT").Headers
	child := w.Register("kid", "CHILD").Headers
	account := w.CreateAccount(child, "Bank")
	w.AddTransaction(child, account, w.CategoryID("Groceries"), 5, nil).Want(200)
	kid := w.UserID(parent, "kid")
	w.RemoveFromHub("kid")
	w.Client(parent).Delete(base + "/users/" + kid).Want(200)
	w.Client(parent).Get(base + "/accounts/" + account + "/transactions").Want(404)
}
