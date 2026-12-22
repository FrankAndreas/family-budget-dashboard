package api_test

// What the Python tests of the common budget, investments and planned costs don't pin, and Python does.

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestSettlementAsStored(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(100, s.equal, "mum").Want(200)
	got := s.w.Client(s.mum).Post(base+"/settlements", M{
		"from_user_id": s.dadID, "to_user_id": s.mumID, "amount": 50, "from_account_id": s.dadAccount,
		"to_account_id": s.mumAccount, "date": "2026-01-02T10:00:00+01:00",
	}).Want(200).JSON()
	// Without a zone, unlike a booking's date
	wantValues(t, got, M{"date": "2026-01-02T09:00:00"})
	if count(s.w, "transactions WHERE split_shares IS NULL AND date = '2026-01-02 09:00:00.000000'") != 2 {
		t.Error("the bookings of the settlement")
	}
	// Their receipts go with them
	booking := listedTx(s.w, s.dad, s.dadAccount, "")
	var paid string
	for _, b := range booking {
		if b["description"] == "Settle up" {
			paid = b["id"].(string)
		}
	}
	stored(s.w, s.dad, paid, "beleg.png", apitest.PNG)
	s.w.Client(s.mum).Delete(base + "/settlements/" + got["id"].(string)).Want(200)
	wantFiles(s.w)
	if count(s.w, "transactions") != 1 || count(s.w, "attachments") != 0 {
		t.Error("left over")
	}
	wantDetail(t, s.w.Client(s.mum).Delete(base+"/settlements/"+got["id"].(string)), 404, "Settlement not found")
}

func TestSharedExpensesLimit(t *testing.T) {
	s := newCommonSetup(t)
	s.shared(1, s.equal, "mum", M{"date": "2026-01-01T12:00:00Z", "description": "old"}).Want(200)
	s.shared(2, s.equal, "dad", M{"date": "2026-02-01T12:00:00.5Z", "description": "new"}).Want(200)
	got := s.w.Client(s.mum).Get(base + "/common/expenses?limit=1").Want(200).List()
	if len(got) != 1 || got[0]["description"] != "new" || got[0]["date"] != "2026-02-01T12:00:00.500000" {
		t.Errorf("%v", got)
	}
	for _, bad := range []string{"0", "-1", "", "x"} {
		s.w.Client(s.mum).Get(base + "/common/expenses?limit=" + bad).Want(422)
	}
}

func TestInvestmentsAndCostsInOrder(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	for _, a := range [][2]string{{"Zelt", "2022-10-14"}, {"Sofa", "2020-01-01"}, {"Bett", "2022-10-14"}} {
		addAsset(w, p.mum, M{"name": a[0], "purchase_date": a[1], "owner_id": p.mumID}).Want(200)
	}
	// Equal days keep the order they were added in
	got := namesOf(w.Client(p.mum).Get(assetsPath).Want(200).List())
	if len(got) != 3 || got[0] != "Sofa" || got[1] != "Zelt" || got[2] != "Bett" {
		t.Errorf("%v", got)
	}
	for _, c := range []M{{"name": "b", "due_month": 12}, {"name": "c", "frequency": "MONTHLY", "due_month": nil,
		"split_id": p.split, "owner_id": nil}, {"name": "a", "due_month": 12}, {"name": "z", "due_month": 11}} {
		body := M{"owner_id": p.mumID}
		for k, v := range c {
			body[k] = v
		}
		addCost(w, p.mum, body).Want(200)
	}
	costs := namesOf(w.Client(p.mum).Get(plannedPath).Want(200).List())
	if len(costs) != 4 || costs[0] != "z" || costs[1] != "a" || costs[2] != "b" || costs[3] != "c" {
		t.Errorf("%v", costs)
	}
	if got := w.Client(p.mum).Get(plannedPath + "?frequency=WEEKLY").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestInvestmentBodies(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	for _, bad := range []M{
		{"kind": nil}, {"tag_ids": nil}, {"name": " "}, {"price": 0}, {"purchase_date": "2026-10-14T10:00:00"},
		{"lease_months": 241}, {"lease_rate": -1},
	} {
		if r := addAsset(w, p.mum, M{"owner_id": p.mumID}, bad); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%v: %d %s", bad, r.Status, r.Body)
		}
	}
	// Replaced after the year 9999: Python can't count there, and nothing is kept of it
	addAsset(w, p.mum, M{"owner_id": p.mumID, "purchase_date": "9999-01-01"}).Want(500)
	if count(w, "assets") != 0 {
		t.Error("stored")
	}
}

// The month is today's in Switzerland when not asked for.
func TestMyCostsOfThisMonth(t *testing.T) {
	k := newKim(t)
	k.w.Clock.Set(time.Date(2026, 2, 28, 23, 30, 0, 0, time.UTC))
	got := k.w.Client(k.headers).Get(myCosts).Want(200).JSON()
	wantValues(t, got, M{"month": "2026-03", "month_total": 169.90})
}

// Investments, planned costs and the common budget are for parents only (require_parent), also for a child with
// Jugendlohn.
func TestChildrenKeptOutOfTheCommonBudget(t *testing.T) {
	w := apitest.New(t)
	teen := w.Client(w.Register("teen", "CHILD").Headers)
	for _, route := range []string{
		"GET /assets", "GET /assets/x", "DELETE /assets/x", "DELETE /assets/x/archive", "GET /planned-costs",
		"DELETE /planned-costs/x", "GET /common/balance", "GET /common/expenses", "GET /common/overview",
		"GET /settlements", "DELETE /settlements/x", "GET /users/x/items",
	} {
		method, path, _ := strings.Cut(route, " ")
		if r := teen.Do(method, base+path, nil); r.Status != http.StatusForbidden {
			t.Errorf("%s: %d %s", route, r.Status, r.Body)
		}
	}
}
