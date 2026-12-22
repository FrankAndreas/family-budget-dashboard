package api_test

// tests/test_items.py (issue #56): the booking's amount is the items' sum, its category the largest item's.

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func newTag(w *apitest.World, headers apitest.Headers, name string) string {
	w.T.Helper()
	return w.Client(headers).Post(base+"/tags", M{"name": name}).Want(http.StatusOK).JSON()["id"].(string)
}

func mumWithAccount(t *testing.T) (*apitest.World, apitest.Headers, string) {
	t.Helper()
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	return w, mum, w.CreateAccount(mum, "Bank")
}

func TestReceiptWithItems(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	velo := newTag(w, w.AdminHeaders(), "Velo")
	account := w.CreateAccount(mum, "Bank")
	booking := receiptOf(w, mum, account, []M{
		item("Brot", 3.50, w.CategoryID("Groceries")),
		item("Velo-Hose", 79.90, w.CategoryID("Clothing"), M{"tag_ids": []string{velo}}),
	}, M{"description": "Migros"}).Want(200).JSON()
	if booking["amount"] != -83.40 || booking["category_id"] != w.CategoryID("Clothing") {
		t.Errorf("%v %v", booking["amount"], booking["category_id"])
	}
	got := []string{}
	for _, i := range sub(booking, "items") {
		got = append(got, fmt.Sprint(i["position"], i["name"], i["amount"], i["tag_ids"]))
	}
	want := []string{fmt.Sprint(0, "Brot", 3.5, []any{}), fmt.Sprint(1, "Velo-Hose", 79.9, []any{velo})}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestMainCategoryIsTheLargestSum(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries, clothing := w.CategoryID("Groceries"), w.CategoryID("Clothing")
	booking := receiptOf(w, mum, account, []M{
		item("Brot", 30, groceries), item("Socken", 40, clothing), item("Milch", 20, groceries),
	}).Want(200).JSON()
	if booking["category_id"] != groceries {
		t.Errorf("%v", booking["category_id"])
	}
}

func TestDiscountLineLowersTheAmount(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, mum, account, []M{item("Kaffee", 12.00, groceries), item("Aktion", -2.00, groceries)}).
		Want(200).JSON()
	if booking["amount"] != -10.0 {
		t.Errorf("%v", booking["amount"])
	}
}

func TestSumMustBePositive(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	response := receiptOf(w, mum, account, []M{item("Rabatt", -2, w.CategoryID("Groceries"))})
	wantDetail(t, response, 400, "The items must add up to more than 0")
}

func TestItemsNeedExpenseCategories(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	response := receiptOf(w, mum, account, []M{item("Lohn", 10, w.CategoryID("Salary"))})
	wantDetail(t, response, 400, "Items need an expense category")
}

func TestUnknownTagOrPerson(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	receiptOf(w, mum, account, []M{item("Brot", 3, groceries, M{"tag_ids": []string{"nope"}})}).Want(400)
	receiptOf(w, mum, account, []M{item("Brot", 3, groceries, M{"person_id": "nope"})}).Want(400)
}

func TestPersonMustBeVisible(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	kid := w.Register("kid", "CHILD").Headers
	w.Client(kid).Patch(base+"/me/privacy", M{"privacy_enabled": true})
	kidID := w.UserID(kid, "kid")
	receiptOf(w, admin, w.CreateAccount(admin, "Bank"), []M{
		item("Brot", 3, w.CategoryID("Groceries"), M{"person_id": kidID}),
	}).Want(400)
}

func TestPersonForAnItem(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	w.AddMember("kid")
	kid := w.UserID(admin, "kid")
	booking := receiptOf(w, admin, w.CreateAccount(admin, "Bank"), []M{
		item("Schuhe", 50, w.CategoryID("Clothing"), M{"person_id": kid}),
	}).Want(200).JSON()
	if sub(booking, "items")[0]["person_id"] != kid || booking["member_id"] != nil {
		t.Errorf("%v", booking)
	}
}

func itemNames(booking map[string]any) []any {
	names := []any{}
	for _, i := range sub(booking, "items") {
		names = append(names, i["name"])
	}
	return names
}

func TestPutReplacesItems(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, mum, account, []M{item("Brot", 3, groceries)}).Want(200).JSON()
	response := putTx(w, mum, booking["id"], M{"items": []M{
		item("  Milch ", 2, groceries), item("Käse", 8, groceries),
	}}).Want(200).JSON()
	if !reflect.DeepEqual(itemNames(response), []any{"Milch", "Käse"}) || response["amount"] != -10.0 {
		t.Errorf("%v", response)
	}
	if n := count(w, "transaction_items"); n != 2 {
		t.Errorf("%d items", n)
	}
}

func TestPutEmptyItemsMakesAPlainBooking(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, mum, account, []M{item("Brot", 3, groceries)}).Want(200).JSON()
	response := putTx(w, mum, booking["id"], M{"items": []M{}, "amount": 7, "category_id": groceries}).Want(200).JSON()
	if len(sub(response, "items")) != 0 || response["amount"] != -7.0 || count(w, "transaction_items") != 0 {
		t.Errorf("%v", response)
	}
}

func TestOldEditOnItemizedBookingIsRefused(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, mum, account, []M{item("Brot", 3, groceries)}).Want(200).JSON()
	wantDetail(t, putTx(w, mum, booking["id"], M{"amount": 5}), 400, "Change the items instead")
	response := putTx(w, mum, booking["id"], M{"description": "Migros"}).Want(200).JSON()
	if response["amount"] != -3.0 || response["description"] != "Migros" {
		t.Errorf("%v", response)
	}
}

func TestSharedReceiptFollowsItems(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	w.Register("mum", "PARENT")
	ids := userIDs(w, admin)
	split := w.CreateSplit(admin, "Halb", map[string]int{ids["Admin"]: 50, ids["mum"]: 50}).Want(200).JSON()
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, admin, w.CreateAccount(admin, "Bank"), []M{item("Brot", 10, groceries)},
		M{"split_id": split["id"]}).Want(200).JSON()
	updated := putTx(w, admin, booking["id"], M{"items": []M{item("Brot", 30, groceries)}}).Want(200).JSON()
	want := map[string]any{ids["Admin"]: 50.0, ids["mum"]: 50.0}
	if updated["amount"] != -30.0 || updated["split_id"] != split["id"] || !reflect.DeepEqual(updated["split_shares"], want) {
		t.Errorf("%v", updated)
	}
	if got := w.BalanceOf(admin, ids["Admin"]); got != 15 {
		t.Errorf("Admin %v", got)
	}
	if got := w.BalanceOf(admin, ids["mum"]); got != -15 {
		t.Errorf("mum %v", got)
	}
}

func TestCategoryUsedByItemsCannotBeDeleted(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	snacks := w.Client(admin).Post(base+"/categories", M{"name": "Snacks", "type": "EXPENSE"}).Want(200).
		JSON()["id"].(string)
	groceries := w.CategoryID("Groceries")
	receiptOf(w, admin, w.CreateAccount(admin, "Bank"), []M{item("Brot", 5, groceries), item("Chips", 3, snacks)}).Want(200)
	wantDetail(t, w.Client(admin).Delete(base+"/categories/"+snacks), 409, "Used by 1 receipt item")
}

func TestItemsListedWithTransactions(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	receiptOf(w, mum, account, []M{item("Brot", 3, w.CategoryID("Groceries"))}).Want(200)
	listed := listedTx(w, mum, account, "")
	if !reflect.DeepEqual(itemNames(listed[0]), []any{"Brot"}) {
		t.Errorf("%v", listed)
	}
}

func TestPlainBookingStillNeedsAmountAndCategory(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	w.Client(mum).Post(txPath, M{"account_id": account}).Want(http.StatusUnprocessableEntity)
}

func TestAnItemMayBeZeroOrNegative(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, mum, account, []M{
		item("Brot", 3.50, groceries), item("Gratis-Tasche", 0, groceries), item("Aktion", -1.00, groceries),
	}).Want(200).JSON()
	amounts := []any{}
	for _, i := range sub(booking, "items") {
		amounts = append(amounts, i["amount"])
	}
	if booking["amount"] != -2.50 || !reflect.DeepEqual(amounts, []any{3.5, 0.0, -1.0}) {
		t.Errorf("%v %v", booking["amount"], amounts)
	}
}
