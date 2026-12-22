package api_test

// tests/test_family.py: private parent finances, children with own allowance, dependent children tagged on expenses.

import (
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

type family struct {
	w                                   *apitest.World
	mum, dad, teen                      apitest.Headers
	timmy, teenID                       string
	mumAccount, dadAccount, teenAccount string
}

func newFamily(t *testing.T) family {
	t.Helper()
	w := apitest.New(t)
	f := family{w: w}
	f.mum = w.Register("mum", "PARENT").Headers
	f.dad = w.Register("dad", "PARENT").Headers
	f.teen = w.Register("teen", "CHILD").Headers
	f.timmy = w.AddMember("timmy")
	f.teenID = w.UserID(f.mum, "teen")
	f.mumAccount = w.CreateAccount(f.mum, "Mum bank")
	f.dadAccount = w.CreateAccount(f.dad, "Dad bank")
	f.teenAccount = w.CreateAccount(f.teen, "Teen bank")
	return f
}

func TestParentsArePrivate(t *testing.T) {
	f := newFamily(t)
	if got := accountNames(f.w, f.mum); !reflect.DeepEqual(got, []string{"Mum bank", "Teen bank"}) {
		t.Errorf("%v", got)
	}
	f.w.AddTransaction(f.mum, f.dadAccount, f.w.CategoryID("Groceries"), 10, nil).Want(403)
}

func TestChildSeesOnlyOwn(t *testing.T) {
	f := newFamily(t)
	if got := accountNames(f.w, f.teen); !reflect.DeepEqual(got, []string{"Teen bank"}) {
		t.Errorf("%v", got)
	}
}

func TestTaggingRules(t *testing.T) {
	f := newFamily(t)
	w, clothing := f.w, f.w.CategoryID("Clothing")
	tagged := w.AddTransaction(f.mum, f.mumAccount, clothing, 80, M{"member_id": f.timmy}).Want(200).JSON()
	if tagged["member_id"] != f.timmy {
		t.Errorf("%v", tagged)
	}
	// Only dependents can be tagged, and only on household accounts
	wantDetail(t, w.AddTransaction(f.mum, f.mumAccount, clothing, 5, M{"member_id": f.teenID}), 400,
		"Expenses can only be tagged with a child without own allowance")
	wantDetail(t, w.AddTransaction(f.teen, f.teenAccount, clothing, 5, M{"member_id": f.timmy}), 400,
		"Only household expenses can be tagged with a child")
	if untagged := putTx(w, f.mum, tagged["id"], M{"member_id": nil}).Want(200).JSON(); untagged["member_id"] != nil {
		t.Errorf("%v", untagged)
	}
}

func TestSwitchingAllowance(t *testing.T) {
	f := newFamily(t)
	w, timmy, mum := f.w, f.timmy, f.mum
	// No PIN needed any more: the child logs in through the family hub
	w.Client(mum).Put(base+"/users/"+timmy, M{"has_allowance": true}).Want(200)
	w.Client(mum).Put(base+"/users/"+timmy, M{"has_allowance": true, "pin": "5678"}).Want(422)
	// A child with own accounts can't become a dependent until those are gone
	w.Client(mum).Put(base+"/users/"+f.teenID, M{"has_allowance": false}).Want(400)
	dad := w.UserID(mum, "dad")
	w.Client(mum).Put(base+"/users/"+dad, M{"has_allowance": false}).Want(400)
}

func TestDeletingChildKeepsTaggedExpense(t *testing.T) {
	f := newFamily(t)
	w := f.w
	expense := w.AddTransaction(f.mum, f.mumAccount, w.CategoryID("Clothing"), 20, M{"member_id": f.timmy}).Want(200).JSON()
	w.RemoveIDFromHub(f.timmy)
	w.Client(f.mum).Delete(base + "/users/" + f.timmy).Want(200)
	kept := byID(listedTx(w, f.mum, f.mumAccount, ""))[expense["id"].(string)]
	if kept == nil || kept["member_id"] != nil {
		t.Errorf("%v", kept)
	}
}
