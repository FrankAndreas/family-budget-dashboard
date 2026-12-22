package api_test

// tests/test_bank_links.py: a receipt fits the bank amount; bank lines are linked, unlinked and booked by hand.
// statement() stands for the import, which comes in task 11.

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func itemsOf(w *apitest.World, category string, amounts ...float64) []M {
	w.T.Helper()
	out := []M{}
	for i, a := range amounts {
		out = append(out, item(fmt.Sprintf("Artikel %d", i), a, w.CategoryID(category)))
	}
	return out
}

func imported(w *apitest.World, headers apitest.Headers, account string, amount float64, text string) map[string]any {
	w.T.Helper()
	statement(w, account, bankLine(text, amount))
	for _, b := range listedTx(w, headers, account, "") {
		if b["description"] == text {
			return b
		}
	}
	w.T.Fatalf("not imported: %v", listedTx(w, headers, account, ""))
	return nil
}

const payment = "Einkauf TWINT Muster"

func putItems(w *apitest.World, headers apitest.Headers, booking any, amounts ...float64) map[string]any {
	w.T.Helper()
	return putTx(w, headers, booking, M{"items": itemsOf(w, "Groceries", amounts...)}).Want(200).JSON()
}

func bankRowsOf(w *apitest.World, headers apitest.Headers, account, query string) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(accountsPath + "/" + account + "/bank-rows" + query).Want(200).List()
}

func lastItem(booking map[string]any) map[string]any {
	items := sub(booking, "items")
	return items[len(items)-1]
}

var confirmed = M{"confirmation": "confirmed", "receipt_missing": false, "differs": false}

func TestItemsFittedToBank(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, payment)
	result := putItems(w, mum, booking["id"], 50.0, 33.4)
	if result["amount"] != -84.3 || lastItem(result)["name"] != "Difference" || lastItem(result)["amount"] != 0.9 ||
		result["difference"] != 0.9 || !reflect.DeepEqual(result["state"], confirmed) {
		t.Errorf("%v", result)
	}
	if got := w.Balance(mum, account); got != -84.3 {
		t.Errorf("%v", got)
	}
}

func TestItemsEqualToBankNoDifference(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, payment)
	result := putItems(w, mum, booking["id"], 50.0, 34.3)
	if len(sub(result, "items")) != 2 || result["difference"] != nil {
		t.Errorf("%v", result)
	}
}

func TestNegativeDifference(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, payment)
	result := putItems(w, mum, booking["id"], 86.0)
	if lastItem(result)["amount"] != -1.7 || result["amount"] != -84.3 ||
		result["state"].(map[string]any)["differs"] != true {
		t.Errorf("%v", result)
	}
}

func TestGermanDifferenceItem(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -84.30, payment)
	items := itemsOf(w, "Groceries", 80.0)
	w.SetLanguage(mum, "de")
	result := putTx(w, mum, booking["id"], M{"items": items}).Want(200).JSON()
	if lastItem(result)["name"] != "Differenz" {
		t.Errorf("%v", result)
	}
}

// unlinkedRow is a bank line whose booking was deleted.
func unlinkedRow(w *apitest.World, headers apitest.Headers, account string) map[string]any {
	w.T.Helper()
	booking := imported(w, headers, account, -30, "Zahlung Beispiel")
	deleteTx(w, headers, booking["id"]).Want(200)
	rows := bankRowsOf(w, headers, account, "?unlinked=1")
	if len(rows) != 1 {
		w.T.Fatalf("%v", rows)
	}
	return rows[0]
}

func rowPath(booking any, row map[string]any) string {
	return txPath + "/" + booking.(string) + "/bank-rows/" + row["id"].(string)
}

func TestLinkAndUnlink(t *testing.T) {
	w, mum, account := household(t)
	row := unlinkedRow(w, mum, account)
	booking := typed(w, mum, account, 30, "2026-09-01")
	response := w.Client(mum).Post(rowPath(booking, row), nil).Want(200).JSON()
	if response["state"].(map[string]any)["confirmation"] != "confirmed" {
		t.Errorf("%v", response)
	}
	if got := bankRowsOf(w, mum, account, "?unlinked=1"); len(got) != 0 {
		t.Errorf("%v", got)
	}
	response = w.Client(mum).Delete(rowPath(booking, row)).Want(200).JSON()
	if response["state"].(map[string]any)["confirmation"] != "not_confirmed" {
		t.Errorf("%v", response)
	}
	if got := idsOf(bankRowsOf(w, mum, account, "?unlinked=1")); !reflect.DeepEqual(got, []string{row["id"].(string)}) {
		t.Errorf("%v", got)
	}
	wantDetail(t, w.Client(mum).Delete(rowPath(booking, row)), 404, "Bank line not found")
}

func TestLinkMovesRow(t *testing.T) {
	w, mum, account := household(t)
	booking := imported(w, mum, account, -30, payment)
	row := sub(booking, "bank_rows")[0]
	other := typed(w, mum, account, 30)
	w.Client(mum).Post(rowPath(other, row), nil).Want(200)
	found := listedByID(w, mum, account)
	if len(sub(found[booking["id"].(string)], "bank_rows")) != 0 {
		t.Errorf("%v", found)
	}
	if got := idsOf(sub(found[other], "bank_rows")); !reflect.DeepEqual(got, []string{row["id"].(string)}) {
		t.Errorf("%v", got)
	}
}

func TestLinkOtherAccountRefused(t *testing.T) {
	w, mum, account := household(t)
	row := unlinkedRow(w, mum, account)
	joint := w.CreateAccount(mum, "Joint")
	booking := typed(w, mum, joint, 30)
	wantDetail(t, w.Client(mum).Post(rowPath(booking, row), nil), 400, "That bank line belongs to another account")
}

func TestLinkNeedsWriteAccess(t *testing.T) {
	w, mum, account := household(t)
	row := unlinkedRow(w, mum, account)
	booking := typed(w, mum, account, 30)
	dad := w.Register("dad", "PARENT").Headers
	w.Client(mum).Put(base+"/shares/"+w.UserID(mum, "dad"), M{"level": "VIEW"}).Want(200)
	w.Client(dad).Post(rowPath(booking, row), nil).Want(403)
	if len(bankRowsOf(w, dad, account, "")) == 0 {
		t.Error("no rows")
	}
	w.Client(dad).Post(base+"/bank-rows/"+row["id"].(string)+"/book", M{"category_id": "x"}).Want(403)
}

func TestListUnlinkedRows(t *testing.T) {
	w, mum, account := household(t)
	imported(w, mum, account, -84.30, payment)
	row := unlinkedRow(w, mum, account)
	if got := len(bankRowsOf(w, mum, account, "")); got != 2 {
		t.Errorf("%d", got)
	}
	if got := idsOf(bankRowsOf(w, mum, account, "?unlinked=1")); !reflect.DeepEqual(got, []string{row["id"].(string)}) {
		t.Errorf("%v", got)
	}
}

func TestBookUnlinkedRow(t *testing.T) {
	w, mum, account := household(t)
	row := unlinkedRow(w, mum, account)
	url := base + "/bank-rows/" + row["id"].(string) + "/book"
	booked := w.Client(mum).Post(url, M{"category_id": w.CategoryID("Groceries")}).Want(200).JSON()
	if booked["amount"] != -30.0 || booked["date"] != "2026-09-01T12:00:00Z" || booked["description"] != "Zahlung Beispiel" ||
		booked["state"].(map[string]any)["confirmation"] != "confirmed" {
		t.Errorf("%v", booked)
	}
	wantDetail(t, w.Client(mum).Post(url, M{"category_id": w.CategoryID("Groceries")}), 400,
		"This bank line already has a booking")
}

func TestBookCategoryMustFit(t *testing.T) {
	w, mum, account := household(t)
	row := unlinkedRow(w, mum, account)
	url := base + "/bank-rows/" + row["id"].(string) + "/book"
	w.Client(mum).Post(url, M{"category_id": w.CategoryID("Salary")}).Want(400)
	w.Client(mum).Post(url, M{"category_id": w.CategoryID("Settle up")}).Want(400)
	wantDetail(t, w.Client(mum).Post(url, M{"category_id": "nope"}), 404, "Category not found")
	response := w.Client(mum).Post(url, M{"category_id": w.CategoryID("Transfer")}).Want(200).JSON()
	if response["amount"] != -30.0 {
		t.Errorf("%v", response)
	}
}

func TestUnlinkedRowIsAnOpenPoint(t *testing.T) {
	w, mum, account := household(t)
	unlinkedRow(w, mum, account)
	if got := card(w, mum, account)["open_points"]; got != 1.0 {
		t.Errorf("%v", got)
	}
}
