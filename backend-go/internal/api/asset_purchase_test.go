package api_test

// tests/test_asset_purchase.py: the booking that bought an investment.

import (
	"maps"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
)

const boughtAt = "2026-10-10T12:00:00Z"

type buying struct {
	w                             *apitest.World
	mum, dad                      apitest.Headers
	mumID, account, car, mobility string
}

func newBuying(t *testing.T) buying {
	t.Helper()
	p := twoCommonParents(t)
	w := p.w
	w.Clock.Set(time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC))
	split := w.CreateSplit(p.mum, "Equal", p.halves(50)).Want(200).JSON()["id"].(string)
	mobility := newTag(w, p.mum, "Mobilität")
	car := addAsset(w, p.mum, M{"name": "Auto", "price": 28000, "purchase_date": "2026-09-01", "lifespan_years": 8,
		"split_id": split, "tag_ids": []string{mobility}}).Want(200).JSON()
	return buying{w, p.mum, p.dad, p.mumID, w.CreateAccount(p.mum, "Mum bank"), car["id"].(string), mobility}
}

func (f buying) asset() map[string]any {
	f.w.T.Helper()
	return f.w.Client(f.mum).Get(assetsPath + "/" + f.car).Want(200).JSON()
}

func (f buying) book(amount float64, extra M) map[string]any {
	f.w.T.Helper()
	body := M{"date": boughtAt}
	for k, v := range extra {
		body[k] = v
	}
	return f.w.AddTransaction(f.mum, f.account, f.w.CategoryID("Transportation"), amount, body).Want(200).JSON()
}

func TestPurchaseFillsPriceAndDateAndIsNoFollowUp(t *testing.T) {
	f := newBuying(t)
	if got := f.asset()["purchase"]; got != nil {
		t.Errorf("%v", got)
	}
	paid := f.book(30000, M{"asset_id": f.car, "asset_purchase": true})
	wantValues(t, paid, M{"asset_purchase": true})
	car := f.asset()
	wantValues(t, car, M{"price": 30000.0, "purchase_date": "2026-10-10"})
	purchase := car["purchase"].(map[string]any)
	wantValues(t, purchase, M{"transaction_id": paid["id"], "amount": 30000.0})
	f.book(600, M{"asset_id": f.car})
	car = f.asset()
	wantValues(t, car, M{"total_cost": 30600.0})
	if expenses := sub(car, "expenses"); len(expenses) != 1 || expenses[0]["amount"] != -600.0 {
		t.Errorf("%v", expenses)
	}

	// Changed by hand afterwards (a trade-in): saving the booking again keeps it
	body := M{"name": "Auto", "price": 26000, "purchase_date": "2026-10-10", "lifespan_years": 8,
		"split_id": car["split_id"], "tag_ids": []string{f.mobility}}
	f.w.Client(f.mum).Put(assetsPath+"/"+f.car, body).Want(200)
	putTx(f.w, f.mum, paid["id"], M{"description": "Garage", "asset_purchase": true}).Want(200)
	wantValues(t, f.asset(), M{"price": 26000.0})
}

func TestOnePurchasePerInvestment(t *testing.T) {
	f := newBuying(t)
	first := f.book(10000, M{"asset_id": f.car, "asset_purchase": true})
	second := f.book(20000, M{"asset_id": f.car, "asset_purchase": true})
	wantValues(t, f.asset()["purchase"].(map[string]any), M{"transaction_id": second["id"]})
	bought := byID(listedTx(f.w, f.mum, f.account, ""))
	if len(bought) != 2 || bought[first["id"].(string)]["asset_purchase"] != false ||
		bought[second["id"].(string)]["asset_purchase"] != true {
		t.Errorf("%v", bought)
	}
	// The first one is a follow-up now
	wantValues(t, f.asset(), M{"total_cost": 30000.0})

	// Unlinked: no purchase any more; price and date stay
	putTx(f.w, f.mum, second["id"], M{"asset_id": nil}).Want(200)
	wantValues(t, f.asset(), M{"purchase": nil, "price": 20000.0})
}

func TestPurchaseNeedsAnInvestment(t *testing.T) {
	f := newBuying(t)
	f.w.AddTransaction(f.mum, f.account, f.w.CategoryID("Transportation"), 5, M{"asset_purchase": true}).Want(400)
}

func TestReceiptAsThePurchaseShowsItsAttachments(t *testing.T) {
	f := newBuying(t)
	pdf := f.w.Client(f.mum).Upload(attachmentsPath, "garantie.pdf", []byte("%PDF-1.4 test")).Want(200).JSON()
	f.w.Client(f.mum).Post(txPath, M{
		"account_id": f.account, "date": boughtAt, "asset_id": f.car, "asset_purchase": true,
		"attachment_ids": []any{pdf["id"]},
		"items":          []M{item("Auto", 30000, f.w.CategoryID("Transportation"))},
	}).Want(200)
	files := sub(f.asset()["purchase"].(map[string]any), "attachments")
	if len(files) != 1 || files[0]["filename"] != "garantie.pdf" {
		t.Errorf("%v", files)
	}
}

// byTag is each tag's (spent, set aside) by name.
func byTag(w *apitest.World, headers apitest.Headers) map[string][2]float64 {
	w.T.Helper()
	out := map[string][2]float64{}
	for _, row := range sub(summaryOf(w, headers), "by_tag") {
		out[row["name"].(string)] = [2]float64{row["amount"].(float64), row["set_aside"].(float64)}
	}
	return out
}

func wantTags(t testing.TB, got, want map[string][2]float64) {
	t.Helper()
	if !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestAnalyticsSpentAndSetAsidePerTag(t *testing.T) {
	f := newBuying(t)
	f.book(30000, M{"asset_id": f.car, "asset_purchase": true})
	f.book(600, M{"asset_id": f.car})
	// A receipt linked to the car: its items count under the car's tag, an item with that tag only once
	f.w.Client(f.mum).Post(base+"/transactions", M{"account_id": f.account, "date": boughtAt, "asset_id": f.car,
		"items": []M{
			{"name": "Reifen", "amount": 400, "category_id": f.w.CategoryID("Transportation"), "tag_ids": []string{f.mobility}},
			{"name": "Wischer", "amount": 40, "category_id": f.w.CategoryID("Transportation")},
		}}).Want(200)
	// 30000 over 8 years = 312.50 a month, half each
	wantTags(t, byTag(f.w, f.mum), map[string][2]float64{"Mobilität": {31040, 156.25}})
	// Dad paid nothing but sets aside his half
	wantTags(t, byTag(f.w, f.dad), map[string][2]float64{"Mobilität": {0, 156.25}})

	budget := addBudget(f.w, f.mum, M{"limit": 40000, "period": "MONTHLY", "tag_id": f.mobility}).Want(200).JSON()
	wantValues(t, budget, M{"spent": 31040.0})

	f.w.Client(f.mum).Post(assetsPath+"/"+f.car+"/archive", M{"archived_on": "2026-10-15"}).Want(200)
	wantTags(t, byTag(f.w, f.dad), map[string][2]float64{})
}

func TestLeaseSetsAsideTheBuyOutOnly(t *testing.T) {
	f := newBuying(t)
	before := byTag(f.w, f.mum)["Mobilität"][1]
	addAsset(f.w, f.mum, M{"name": "Leasing", "kind": "LEASE", "price": 5000, "purchase_date": "2026-03-01",
		"lifespan_years": 10, "lease_rate": 390, "lease_months": 48, "lease_final": 12000, "owner_id": f.mumID,
		"split_id": nil, "tag_ids": []string{f.mobility}}).Want(200)
	// The rates are booked (spent); set aside on top of the common car's half: the buy-out over the term
	wantTags(t, byTag(f.w, f.mum), map[string][2]float64{"Mobilität": {0, money.Cents(before + 250)}})
}
