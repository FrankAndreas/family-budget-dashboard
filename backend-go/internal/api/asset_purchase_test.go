package api_test

// tests/test_asset_purchase.py: the booking that bought an investment. Its tests of reports and budgets wait in
// pending-tests.txt.

import (
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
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
