package api_test

// The budget tests of tests/test_api.py, test_family.py and test_review_fixes.py.

import (
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestCreateBudget(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	data := addBudget(w, mum, M{"category_id": w.CategoryID("Groceries"), "limit": 500.00, "period": "MONTHLY"}).
		Want(200).JSON()
	wantValues(t, data, M{"limit": 500.0, "period": "MONTHLY"})
}

func TestGetBudgets(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	addBudget(w, mum, M{"category_id": w.CategoryID("Groceries"), "limit": 300.00, "period": "MONTHLY"}).Want(200)
	if got := budgetsOf(w, mum); len(got) == 0 {
		t.Error("no budgets")
	}
}

func TestParentAndChildBudgets(t *testing.T) {
	f := newFamily(t)
	w := f.w
	groceries, clothing := w.CategoryID("Groceries"), w.CategoryID("Clothing")
	mums := addBudget(w, f.mum, M{"category_id": groceries, "limit": 400}).Want(200).JSON()["id"].(string)
	own := addBudget(w, f.teen, M{"category_id": clothing, "limit": 50}).Want(200).JSON()["id"].(string)

	if got := budgetsOf(w, f.dad); len(got) != 0 {
		t.Errorf("%v", got)
	}
	for _, c := range []struct {
		headers apitest.Headers
		query   string
		want    string
	}{{f.mum, "", mums}, {f.teen, "", own}, {f.mum, "?user_id=" + f.teenID, own}} {
		if got := idsOf(budgetsOf(w, c.headers, c.query)); !slices.Equal(got, []string{c.want}) {
			t.Errorf("%v, want %v", got, c.want)
		}
	}
	w.Client(f.teen).Get(budgetsPath + "?user_id=" + w.UserID(f.mum, "mum")).Want(403)
	// Parents only inspect a child's budgets, and don't touch each other's without a share
	w.Client(f.mum).Delete(budgetsPath + "/" + own).Want(404)
	w.Client(f.dad).Delete(budgetsPath + "/" + mums).Want(404)
}

func TestBudgetValidation(t *testing.T) {
	w := apitest.New(t)
	p := w.Register("p", "PARENT").Headers
	groceries := w.CategoryID("Groceries")
	addBudget(w, p, M{"category_id": groceries, "limit": 0}).Want(422)
	addBudget(w, p, M{"category_id": groceries, "limit": 10, "period": "WEEKLY"}).Want(422)
	// Not sent is monthly; null is refused, as in Python
	addBudget(w, p, M{"category_id": groceries, "limit": 10, "period": nil}).Want(422)
	addBudget(w, p, M{"category_id": "nope", "limit": 10}).Want(400)
}

func TestBudgetEditAndDelete(t *testing.T) {
	w := apitest.New(t)
	p := w.Register("p", "PARENT").Headers
	budget := addBudget(w, p, M{"category_id": w.CategoryID("Groceries"), "limit": 400}).Want(200).JSON()
	path := budgetsPath + "/" + budget["id"].(string)
	updated := w.Client(p).Put(path, M{"limit": 450, "period": "YEARLY"}).Want(200).JSON()
	wantValues(t, updated, M{"limit": 450.0, "period": "YEARLY"})
	w.Client(p).Put(path, M{"limit": 0}).Want(422)
	// Go only: null changes nothing (Python fails on it)
	for _, body := range []M{{}, {"limit": nil}, {"period": nil}, {"limit": nil, "period": nil}} {
		wantValues(t, w.Client(p).Put(path, body).Want(200).JSON(), M{"limit": 450.0, "period": "YEARLY"})
	}
	wantValues(t, w.Client(p).Delete(path).Want(200).JSON(), M{"limit": 450.0, "spent": 0.0, "percentage": 0.0})
	if got := budgetsOf(w, p); len(got) != 0 {
		t.Errorf("%v", got)
	}
}
