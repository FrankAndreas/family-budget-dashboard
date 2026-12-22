package api_test

// tests/test_shares.py: parents' (and allowance children's) finances are private unless shared with a parent. The tests
// that need accounts' routes, budgets or bookings wait in pending-tests.txt.

import (
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

type parents struct {
	mum, dad     apitest.Headers
	mumID, dadID string
}

// twoParents is the Python fixture "parents". Their accounts are written to the database: no test here reads them, and
// the route that makes them comes with task 4.
func twoParents(w *apitest.World) parents {
	w.T.Helper()
	mum, dad := w.Register("mum", "PARENT"), w.Register("dad", "PARENT")
	p := parents{mum: mum.Headers, dad: dad.Headers}
	p.mumID, p.dadID = w.UserID(mum.Headers, "mum"), w.UserID(mum.Headers, "dad")
	for owner, name := range map[string]string{p.mumID: "Mum bank", p.dadID: "Dad bank"} {
		w.Exec("INSERT INTO accounts (id, user_id, name, type) VALUES (?, ?, ?, 'BANK')", db.NewID(), owner, name)
	}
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
