package api_test

// tests/test_planned_costs.py: yearly bills and common monthly costs, with set-asides and each parent's monthly share.

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const plannedPath = base + "/planned-costs"

type plannedParents struct {
	commonParents
	split string
}

func newPlannedParents(t *testing.T) plannedParents {
	t.Helper()
	p := twoCommonParents(t)
	p.w.Clock.Set(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	split := p.w.CreateSplit(p.mum, "By income", p.halves(70)).Want(200).JSON()["id"].(string)
	return plannedParents{p, split}
}

func addCost(w *apitest.World, headers apitest.Headers, fields M) *apitest.Response {
	w.T.Helper()
	body := M{"name": "Insurance", "category_id": w.CategoryID("Healthcare"), "amount": 1200, "frequency": "YEARLY",
		"due_month": 1}
	for k, v := range fields {
		body[k] = v
	}
	return w.Client(headers).Post(plannedPath, body)
}

func TestCommonYearlyBill(t *testing.T) {
	p := newPlannedParents(t)
	addCost(p.w, p.mum, M{"split_id": p.split}).Want(200)
	bill := p.w.Client(p.dad).Get(plannedPath + "?frequency=YEARLY").Want(200).List()[0]
	if bill["monthly"] != 100.0 || bill["next_due"] != "2027-01-01" || bill["due_soon"] != true ||
		!reflect.DeepEqual(bill["shares"], map[string]any{p.mumID: 70.0, p.dadID: 30.0}) {
		t.Errorf("%v", bill)
	}
}

func TestPersonalBillPrivateUnlessShared(t *testing.T) {
	p := newPlannedParents(t)
	addCost(p.w, p.mum, M{"owner_id": p.mumID, "name": "Phone", "due_month": 6}).Want(200)
	dad := p.w.Client(p.dad)
	if got := dad.Get(plannedPath).Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	share(p.w, p.mum, p.dadID, "VIEW").Want(200)
	bills := dad.Get(plannedPath).Want(200).List()
	if len(bills) != 1 || bills[0]["name"] != "Phone" || bills[0]["due_soon"] != false {
		t.Fatalf("%v", bills)
	}
	dad.Delete(plannedPath + "/" + bills[0]["id"].(string)).Want(404)
}

func TestPlannedCostValidation(t *testing.T) {
	p := newPlannedParents(t)
	w, mum := p.w, p.mum
	addCost(w, mum, nil).Want(400) // neither owner nor split
	addCost(w, mum, M{"owner_id": p.mumID, "split_id": p.split}).Want(400)
	addCost(w, mum, M{"owner_id": p.mumID, "due_month": nil}).Want(400)
	addCost(w, mum, M{"owner_id": p.mumID, "frequency": "MONTHLY", "due_month": nil}).Want(400)
	addCost(w, mum, M{"owner_id": p.dadID}).Want(403)
	addCost(w, mum, M{"owner_id": p.mumID, "due_month": 13}).Want(422)
	addCost(w, mum, M{"owner_id": p.mumID, "amount": -5}).Want(422)
	teen := w.Register("teen", "CHILD").Headers
	w.Client(teen).Get(plannedPath).Want(403)
	// A younger child's bills are managed by the parents
	timmy := w.AddMember("timmy", mum)
	addCost(w, p.dad, M{"owner_id": timmy, "name": "Football club"}).Want(200)
}

func TestMonthlyOverview(t *testing.T) {
	p := newPlannedParents(t)
	w, mum := p.w, p.mum
	addCost(w, mum, M{"split_id": p.split}).Want(200) // 1200 a year -> 100 a month
	addCost(w, mum, M{"name": "Rent", "frequency": "MONTHLY", "due_month": nil, "amount": 2000, "split_id": p.split}).
		Want(200)
	addCost(w, mum, M{"name": "Phone", "owner_id": p.mumID}).Want(200) // personal: not in the common overview
	overview := w.Client(p.dad).Get(base + "/common/overview").Want(200).JSON()
	names := []string{}
	for _, i := range sub(overview, "items") {
		names = append(names, i["name"].(string))
	}
	if got := sorted(names); !slices.Equal(got, []string{"Insurance", "Rent"}) {
		t.Errorf("%v", got)
	}
	if !reflect.DeepEqual(overview["totals"], map[string]any{p.mumID: 1470.0, p.dadID: 630.0}) {
		t.Errorf("%v", overview["totals"])
	}
}

func TestEditAndSplitInUse(t *testing.T) {
	p := newPlannedParents(t)
	bill := addCost(p.w, p.mum, M{"split_id": p.split}).Want(200).JSON()
	bill["amount"] = 600
	path := plannedPath + "/" + bill["id"].(string)
	edited := p.w.Client(p.dad).Put(path, bill).Want(200).JSON()
	if edited["monthly"] != 50.0 {
		t.Errorf("%v", edited)
	}
	p.w.Client(p.mum).Delete(splits + "/" + p.split).Want(409)
	p.w.Client(p.dad).Delete(path).Want(200)
	p.w.Client(p.mum).Delete(splits + "/" + p.split).Want(200)
}

// Go only: an amount that rounds to 0.00 is refused like 0 (Python stores 0, and its lists then fail).
func TestAmountsThatRoundToNothing(t *testing.T) {
	p := newPlannedParents(t)
	w := p.w
	for _, amount := range []float64{0, 0.001, 0.004, 0.0049} {
		addCost(w, p.mum, M{"owner_id": p.mumID, "amount": amount}).Want(422)
		addAsset(w, p.mum, M{"owner_id": p.mumID, "price": amount}).Want(422)
	}
	bill := addCost(w, p.mum, M{"owner_id": p.mumID, "amount": 0.005}).Want(200).JSON()
	asset := addAsset(w, p.mum, M{"owner_id": p.mumID, "price": 0.006}).Want(200).JSON()
	if bill["amount"] != 0.01 || asset["price"] != 0.01 {
		t.Errorf("%v %v", bill["amount"], asset["price"])
	}
	w.Client(p.mum).Put(plannedPath+"/"+bill["id"].(string), M{"name": "x", "category_id": w.CategoryID("Healthcare"),
		"amount": 0.004, "frequency": "YEARLY", "due_month": 1, "owner_id": p.mumID}).Want(422)
}
