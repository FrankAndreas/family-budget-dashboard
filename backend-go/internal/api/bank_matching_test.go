package api_test

// tests/test_bank_matching.py: a bank line confirms the booking it paid instead of booking it again. Invented data.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func matchReceipt(w *apitest.World, headers apitest.Headers, account, day string, amounts ...float64) string {
	w.T.Helper()
	if len(amounts) == 0 {
		amounts = []float64{50.0, 34.3}
	}
	body := M{"account_id": account, "date": day + "T12:00:00Z", "description": "Muster Laden",
		"items": itemsOf(w, "Groceries", amounts...)}
	return w.Client(headers).Post(base+"/transactions", body).Want(200).JSON()["id"].(string)
}

func matched(w *apitest.World, headers apitest.Headers, content string, matches ...M) []map[string]any {
	w.T.Helper()
	if len(matches) == 0 {
		return rowsOf(bankPreview(w, headers, content))
	}
	return rowsOf(bankPreview(w, headers, content, changesField(w.T, "matches", matches[0])))
}

func matchRun(w *apitest.World, headers apitest.Headers, content string, matches ...M) *apitest.Response {
	w.T.Helper()
	if len(matches) == 0 {
		return bankRun(w, headers, content)
	}
	return bankRun(w, headers, content, changesField(w.T, "matches", matches[0]))
}

const muster = "Einkauf TWINT Muster Laden"

func TestLineConfirmsReceipt(t *testing.T) {
	w, mum, account := household(t)
	booking := matchReceipt(w, mum, account, "2026-09-03")
	content := bankFile(bankCSVLine(muster, "-84.30", "2026-09-05"))
	row := matched(w, mum, content)[0]
	want := []map[string]any{{"id": booking, "description": "Muster Laden", "date": "2026-09-03", "amount": -84.3}}
	if row["match"] != booking || !reflect.DeepEqual(sub(row, "matches"), want) {
		t.Errorf("%v", row)
	}
	if n := importedCount(t, matchRun(w, mum, content)); n != 1 {
		t.Errorf("%v", n)
	}
	found := listedByID(w, mum, account)
	if len(found) != 1 || found[booking]["state"].(map[string]any)["confirmation"] != "confirmed" {
		t.Errorf("%v", found)
	}
	if got := w.Balance(mum, account); got != -84.3 {
		t.Errorf("%v", got)
	}
}

func TestTolerance(t *testing.T) {
	w, mum, account := household(t)
	booking := matchReceipt(w, mum, account, "2026-09-03")
	content := bankFile(bankCSVLine(muster, "-85.00", "2026-09-05"))
	if got := matched(w, mum, content)[0]["match"]; got != booking {
		t.Errorf("%v", got)
	}
	matchRun(w, mum, content).Want(200)
	found := listedByID(w, mum, account)[booking]
	items := sub(found, "items")
	if found["amount"] != -85.0 || items[len(items)-1]["amount"] != 0.7 || found["difference"] != 0.7 {
		t.Errorf("%v", found)
	}
}

func TestTooFarOffDoesntMatch(t *testing.T) {
	w, mum, account := household(t)
	matchReceipt(w, mum, account, "2026-09-03")
	row := matched(w, mum, bankFile(bankCSVLine("Einkauf TWINT Muster", "-85.31", "2026-09-05")))[0]
	if row["match"] != nil || len(sub(row, "matches")) != 0 {
		t.Errorf("%v", row)
	}
}

func TestNoMatchOutsideWindowOrSign(t *testing.T) {
	w, mum, account := household(t)
	matchReceipt(w, mum, account, "2026-08-01")
	book(w, mum, account, "Salary", 20, M{"date": "2026-09-04T12:00:00Z"})
	rows := matched(w, mum, bankFile(
		bankCSVLine("Einkauf TWINT Muster", "-84.30", "2026-09-05"), bankCSVLine("Gutschrift Muster", "-20", "2026-09-05"),
		bankCSVLine("Einkauf TWINT Muster", "-84.30", "2026-07-28")))
	if got := rowColumn(rows, "match"); !slices.Equal(got, []any{nil, nil, nil}) {
		t.Errorf("%v", got)
	}
}

func TestWindowEdges(t *testing.T) {
	w, mum, account := household(t)
	booking := matchReceipt(w, mum, account, "2026-09-03")
	// The booking may be up to 30 days before the line, or up to 3 days after it
	for day, want := range map[string]any{
		"2026-10-03": booking, "2026-10-04": nil, "2026-08-31": booking, "2026-08-30": nil,
	} {
		if got := matched(w, mum, bankFile(bankCSVLine("x", "-84.30", day)))[0]["match"]; got != want {
			t.Errorf("%s: %v", day, got)
		}
	}
}

func TestCandidateUsedOnce(t *testing.T) {
	w, mum, account := household(t)
	booking := matchReceipt(w, mum, account, "2026-09-03")
	content := bankFile(bankCSVLine("Muster A", "-84.30", "2026-09-04"), bankCSVLine("Muster B", "-84.30", "2026-09-05"))
	if got := rowColumn(matched(w, mum, content), "match"); !slices.Equal(got, []any{booking, nil}) {
		t.Errorf("%v", got)
	}
	if n := importedCount(t, matchRun(w, mum, content)); n != 2 {
		t.Errorf("%v", n)
	}
	if n := len(listedByID(w, mum, account)); n != 2 {
		t.Errorf("%d bookings", n)
	}
}

func TestChooseNewOrOther(t *testing.T) {
	w, mum, account := household(t)
	near := matchReceipt(w, mum, account, "2026-09-04")
	far := matchReceipt(w, mum, account, "2026-09-01")
	content := bankFile(bankCSVLine("Muster", "-84.30", "2026-09-05"))
	row := matched(w, mum, content)[0]
	if row["match"] != near || !slices.Equal(rowColumn(sub(row, "matches"), "id"), []any{near, far}) {
		t.Errorf("%v", row)
	}
	if got := matched(w, mum, content, M{"2": far})[0]["match"]; got != far {
		t.Errorf("%v", got)
	}
	if got := matched(w, mum, content, M{"2": "new"})[0]["match"]; got != nil {
		t.Errorf("%v", got)
	}
	matchRun(w, mum, content, M{"2": "new"}).Want(200)
	if n := len(listedByID(w, mum, account)); n != 3 {
		t.Errorf("%d bookings", n)
	}
}

func TestExactAmountBeforeNearerDate(t *testing.T) {
	w, mum, account := household(t)
	exact := matchReceipt(w, mum, account, "2026-09-01")
	matchReceipt(w, mum, account, "2026-09-05", 84.0)
	if got := matched(w, mum, bankFile(bankCSVLine("Muster", "-84.30", "2026-09-05")))[0]["match"]; got != exact {
		t.Errorf("%v", got)
	}
}

func TestUnknownMatchRefused(t *testing.T) {
	w, mum, _ := household(t)
	content := bankFile(bankCSVLine("Muster", "-84.30", "2026-09-05"))
	row := matched(w, mum, content, M{"2": "nope"})[0]
	if row["status"] != "error" || !slices.Equal(errorsOf(row), []string{"That booking can't be confirmed by this line"}) {
		t.Errorf("%v", row)
	}
	matchRun(w, mum, content, M{"2": "nope"}).Want(400)
}

func TestSettleUpBookingMatched(t *testing.T) {
	w, mum, account := household(t)
	dad := w.Register("dad", "PARENT").Headers
	dadAccount := w.CreateAccount(dad, "Dad bank")
	w.Client(mum).Post(base+"/settlements", M{
		"from_user_id": w.UserID(mum, "mum"), "to_user_id": w.UserID(mum, "dad"), "amount": 150,
		"from_account_id": account, "to_account_id": dadAccount, "date": "2026-09-04T12:00:00Z",
	}).Want(200)
	row := matched(w, mum, bankFile(bankCSVLine("Dauerauftrag Ausgleich", "-150", "2026-09-05")))[0]
	if row["match"] == nil {
		t.Errorf("%v", row)
	}
}

func TestBalanceCheckConfirmedOnly(t *testing.T) {
	w, mum, account := household(t)
	bankRun(w, mum, bankFile(bankCSVLine("Zahlung Muster", "-5", "2026-09-01"))).Want(200)
	typed(w, mum, account, 30, "2026-09-20")
	matchReceipt(w, mum, account, "2026-09-03")
	content := bankFile(bankCSVLine("Muster", "-84.30", "2026-09-05", "", "910.70"))
	check := sub(bankPreview(w, mum, content), "balances")[0]
	// Confirmed −5, plus the matched −84.30; the unconfirmed −30 doesn't count
	if check["app_balance"] != -89.3 {
		t.Errorf("%v", check)
	}
}

func TestIncludedDuplicateKeepsFirstBankRow(t *testing.T) {
	w, mum, account := household(t)
	content := bankFile(bankCSVLine("Zahlung Muster", "-5"))
	matchRun(w, mum, content).Want(200)
	bankRun(w, mum, content, map[string]string{"include_duplicates": "2"}).Want(200)
	if n := len(listedByID(w, mum, account)); n != 2 || count(w, "bank_rows") != 1 {
		t.Errorf("%d bookings, %d rows", n, count(w, "bank_rows"))
	}
}
