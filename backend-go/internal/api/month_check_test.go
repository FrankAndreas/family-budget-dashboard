package api_test

// tests/test_month_check.py: each completed month's own bookings add up to 0; the gap is booked once.

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

func clearingAccount(w *apitest.World, headers apitest.Headers, name string) string {
	w.T.Helper()
	return w.Client(headers).Post(base+"/accounts", M{"name": name, "type": "CLEARING"}).Want(200).JSON()["id"].(string)
}

func TestUnknownExpenseSeeded(t *testing.T) {
	w := apitest.New(t)
	for _, c := range w.Client().Get(base + "/categories").Want(200).List() {
		if c["name"] == "Unknown expense" {
			if c["type"] != "EXPENSE" {
				t.Errorf("%v", c)
			}
			return
		}
	}
	t.Error("not seeded")
}

func TestClearingAccountCreatedAndSwitched(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	bank := w.CreateAccount(mum, "Migros")
	w.Client(mum).Put(base+"/accounts/"+bank, M{"type": "CLEARING"}).Want(200)
	created := clearingAccount(w, mum, "Card")
	types := map[any]any{}
	for _, a := range w.Client(mum).Get(base + "/accounts").Want(200).List() {
		types[a["id"]] = a["type"]
	}
	if types[bank] != "CLEARING" || types[created] != "CLEARING" {
		t.Errorf("%v", types)
	}
}

type clearing struct {
	w       *apitest.World
	headers apitest.Headers
	migros  string
}

func clearingMum(t *testing.T) clearing {
	t.Helper()
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	return clearing{w, mum, clearingAccount(w, mum, "Migros")}
}

func (c clearing) put(category string, amount float64, date string) map[string]any {
	c.w.T.Helper()
	return book(c.w, c.headers, c.migros, category, amount, M{"date": date})
}

func checkMonths(w *apitest.World, headers apitest.Headers, account string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Get(base + "/accounts/" + account + "/month-check")
}

func bookMonth(w *apitest.World, headers apitest.Headers, account, month string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(base+"/accounts/"+account+"/month-check/"+month, nil)
}

func wantBody(t testing.TB, r *apitest.Response, want string) {
	t.Helper()
	if got := strings.TrimSpace(string(r.Want(http.StatusOK).Body)); got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func TestEachMonthOnItsOwnBookings(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 300, "2025-08-03")
	c.put("Groceries", 250, "2025-08-04")
	c.put("Gift", 100, "2025-09-03")
	c.put("Groceries", 100, "2025-09-04")
	wantBody(t, checkMonths(c.w, c.headers, c.migros),
		`[{"month":"2025-08","money_in":300,"money_out":250,"difference":50,"booked":false}]`)
}

func monthDifferences(w *apitest.World, headers apitest.Headers, account string) []string {
	w.T.Helper()
	out := []string{}
	for _, r := range checkMonths(w, headers, account).Want(200).List() {
		out = append(out, fmt.Sprint(r["month"], " ", r["difference"]))
	}
	return out
}

func TestNewestFirstBothSigns(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 10, "2025-07-03")
	c.put("Gift", 100, "2025-08-03")
	c.put("Groceries", 112.40, "2025-08-04")
	if got := fmt.Sprint(monthDifferences(c.w, c.headers, c.migros)); got != "[2025-08 -12.4 2025-07 10]" {
		t.Error(got)
	}
}

func TestSwissMonthBoundaries(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 50, "2025-08-31T21:30:00Z") // 23:30 in Zurich: August
	c.put("Groceries", 50, "2025-08-15")
	c.put("Gift", 20, "2025-08-31T22:30:00Z") // 00:30 on 1 September in Zurich
	c.put("Groceries", 20, "2025-09-10")
	wantBody(t, checkMonths(c.w, c.headers, c.migros), "[]")
}

func TestCentsAddUp(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 0.1, "2025-08-01")
	c.put("Gift", 0.2, "2025-08-01")
	c.put("Groceries", 0.3, "2025-08-02")
	wantBody(t, checkMonths(c.w, c.headers, c.migros), "[]")
}

func TestCurrentMonthLeftOut(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 20, time.Now().Format(time.RFC3339))
	wantBody(t, checkMonths(c.w, c.headers, c.migros), "[]")
}

func TestOnlyClearingAccounts(t *testing.T) {
	c := clearingMum(t)
	bank := c.w.CreateAccount(c.headers, "Bank")
	wantDetail(t, checkMonths(c.w, c.headers, bank), 400, "Only clearing accounts have a month check")
}

func TestViewShareSeesButCannotBook(t *testing.T) {
	c := clearingMum(t)
	w := c.w
	dad := w.Register("dad", "PARENT").Headers
	dads := clearingAccount(w, dad, "Migros")
	book(w, dad, dads, "Gift", 5, M{"date": "2025-08-01"})
	w.Client(dad).Put(base+"/shares/"+w.UserID(dad, "mum"), M{"level": "VIEW"}).Want(200)
	checkMonths(w, c.headers, dads).Want(200)
	bookMonth(w, c.headers, dads, "2025-08").Want(403)
}

func TestGapBookedAsUnknownExpense(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 300, "2025-08-03")
	c.put("Groceries", 250, "2025-08-04")
	booked := bookMonth(c.w, c.headers, c.migros, "2025-08").Want(200).JSON()
	if booked["category_id"] != c.w.CategoryID("Unknown expense") || booked["amount"] != -50.0 ||
		booked["description"] != "Month check August 2025" || booked["reference"] != "month-check:2025-08" ||
		booked["date"] != "2025-08-31T12:00:00Z" || booked["state"] != nil {
		t.Errorf("%v", booked)
	}
	wantBody(t, checkMonths(c.w, c.headers, c.migros), "[]")
	if got := c.w.Balance(c.headers, c.migros); got != 0 {
		t.Errorf("balance %v", got)
	}
}

func TestReceiptsOverBookedAsIncome(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 100, "2025-08-03")
	c.put("Groceries", 112.40, "2025-08-04")
	booked := bookMonth(c.w, c.headers, c.migros, "2025-08").Want(200).JSON()
	if booked["category_id"] != c.w.CategoryID("Other Income") || booked["amount"] != 12.4 {
		t.Errorf("%v", booked)
	}
}

func TestBookedOnceUntilDeleted(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 300, "2025-08-03")
	c.put("Groceries", 250, "2025-08-04")
	first := bookMonth(c.w, c.headers, c.migros, "2025-08").Want(200).JSON()
	c.put("Groceries", 5, "2025-08-05") // a receipt that turned up later
	if checkMonths(c.w, c.headers, c.migros).Want(200).List()[0]["booked"] != true {
		t.Error("not booked")
	}
	bookMonth(c.w, c.headers, c.migros, "2025-08").Want(409)
	deleteTx(c.w, c.headers, first["id"]).Want(200)
	if got := bookMonth(c.w, c.headers, c.migros, "2025-08").Want(200).JSON()["amount"]; got != -45.0 {
		t.Errorf("%v", got)
	}
}

func TestMonthCheckErrors(t *testing.T) {
	c := clearingMum(t)
	// Half past eleven at night in UTC on the last of September: in Switzerland it is October already
	now := time.Date(2026, 9, 30, 23, 30, 0, 0, time.UTC)
	c.w.Clock.Set(now)
	current := swisstime.Today(now).Format("2006-01")
	for month, detail := range map[string]string{
		"2025-13": "Month must be YYYY-MM",
		"2025-07": "This month adds up already",
		current:   "Only completed months can be checked",
		"2999-01": "Only completed months can be checked",
	} {
		wantDetail(t, bookMonth(c.w, c.headers, c.migros, month), 400, detail)
	}
}

// The month ends at midnight in Switzerland, not in UTC: for both the bookings and "completed".
func TestMonthEndInSwitzerland(t *testing.T) {
	c := clearingMum(t)
	c.put("Gift", 30, "2026-03-31T21:59:59Z") // 23:59:59 on 31 March (summer time)
	c.put("Gift", 7, "2026-03-31T22:00:00Z")  // April
	// 23:59:59 in Zurich on 31 March: March isn't over
	c.w.Clock.Set(time.Date(2026, 3, 31, 21, 59, 59, 0, time.UTC))
	wantBody(t, checkMonths(c.w, c.headers, c.migros), "[]")
	wantDetail(t, bookMonth(c.w, c.headers, c.migros, "2026-03"), 400, "Only completed months can be checked")
	c.w.Clock.Set(time.Date(2026, 3, 31, 22, 0, 0, 0, time.UTC))
	if got := fmt.Sprint(monthDifferences(c.w, c.headers, c.migros)); got != "[2026-03 30]" {
		t.Error(got)
	}
	booked := bookMonth(c.w, c.headers, c.migros, "2026-03").Want(200).JSON()
	if booked["date"] != "2026-03-31T12:00:00Z" || booked["amount"] != -30.0 {
		t.Errorf("%v", booked)
	}
}

// test_functional_review.py's German month check (its file comes in task 8): the person's language names the month.
func TestMonthCheckInGerman(t *testing.T) {
	c := clearingMum(t)
	c.w.SetLanguage(c.headers, "de")
	c.put("Groceries", 30, "2026-03-10T12:00:00Z")
	booked := bookMonth(c.w, c.headers, c.migros, "2026-03").Want(200).JSON()
	if booked["description"] != "Monatskontrolle März 2026" {
		t.Errorf("%v", booked)
	}
}
