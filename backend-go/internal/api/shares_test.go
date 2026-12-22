package api_test

// tests/test_shares.py: parents' (and allowance children's) finances are private unless shared with a parent. The tests
// that need budgets or bookings wait in pending-tests.txt.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

type parents struct {
	mum, dad     apitest.Headers
	mumID, dadID string
}

// twoParents is the Python fixture "parents".
func twoParents(w *apitest.World) parents {
	w.T.Helper()
	mum, dad := w.Register("mum", "PARENT"), w.Register("dad", "PARENT")
	p := parents{mum: mum.Headers, dad: dad.Headers}
	p.mumID, p.dadID = w.UserID(mum.Headers, "mum"), w.UserID(mum.Headers, "dad")
	w.CreateAccount(mum.Headers, "Mum bank")
	w.CreateAccount(dad.Headers, "Dad bank")
	return p
}

func share(w *apitest.World, headers apitest.Headers, grantee, level string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Put(base+"/shares/"+grantee, map[string]any{"level": level})
}

func TestSharesListedForBothParents(t *testing.T) {
	w := apitest.New(t)
	p := twoParents(w)
	if got := share(w, p.dad, p.mumID, "VIEW").Want(200).JSON(); !reflect.DeepEqual(got, map[string]any{"level": "VIEW"}) {
		t.Errorf("%v", got)
	}
	expected := []map[string]any{{"owner_id": p.dadID, "grantee_id": p.mumID, "level": "VIEW"}}
	for _, headers := range []apitest.Headers{p.mum, p.dad} {
		if got := w.Client(headers).Get(base + "/shares").Want(200).List(); !reflect.DeepEqual(got, expected) {
			t.Errorf("%v", got)
		}
	}
}

func TestShareOnlyWithAParent(t *testing.T) {
	w := apitest.New(t)
	p := twoParents(w)
	teen := w.Register("teen", "CHILD")
	teenID := w.UserID(p.mum, "teen")
	timmyID := w.AddMember("timmy")
	w.Register("sis", "CHILD")
	sisID := w.UserID(p.mum, "sis")
	share(w, p.mum, teenID, "VIEW").Want(400)
	share(w, p.mum, timmyID, "VIEW").Want(400)
	share(w, p.mum, p.mumID, "VIEW").Want(400)
	share(w, teen.Headers, sisID, "VIEW").Want(400)
	share(w, p.mum, p.dadID, "ALL").Want(422)
}

func TestShareCanBeRevoked(t *testing.T) {
	w := apitest.New(t)
	p := twoParents(w)
	share(w, p.dad, p.mumID, "EDIT").Want(200)
	share(w, p.dad, p.mumID, "NONE").Want(200)
	if got := accountNames(w, p.mum); !reflect.DeepEqual(got, []string{"Mum bank"}) {
		t.Errorf("%v", got)
	}
	if got := w.Client(p.mum).Get(base + "/shares").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestChildCanHideFromOneParent(t *testing.T) {
	w := apitest.New(t)
	p := twoParents(w)
	teen := w.Register("teen", "CHILD").Headers
	w.CreateAccount(teen, "Teen bank")
	share(w, teen, p.dadID, "NONE").Want(200)
	if got := accountNames(w, p.mum); !slices.Contains(got, "Teen bank") {
		t.Errorf("%v", got)
	}
	if got := accountNames(w, p.dad); slices.Contains(got, "Teen bank") {
		t.Errorf("%v", got)
	}
	if got := w.Client(teen).Get(base + "/shares").Want(200).List(); got[0]["level"] != "NONE" {
		t.Errorf("%v", got)
	}
	// The child sees the parents in the family list, to choose whom to share with
	found := names(w, teen)
	for _, name := range []string{"mum", "dad", "teen"} {
		if !slices.Contains(found, name) {
			t.Errorf("no %s in %v", name, found)
		}
	}
}

func TestDeletingParentRemovesTheirShares(t *testing.T) {
	w := apitest.New(t)
	p := twoParents(w)
	share(w, p.dad, p.mumID, "VIEW").Want(200)
	w.RemoveIDFromHub(p.dadID)
	w.Client(p.mum).Delete(base + "/users/" + p.dadID).Want(200)
	if got := w.Client(p.mum).Get(base + "/shares").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}
