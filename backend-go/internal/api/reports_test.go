package api_test

// tests/test_reports.py, test_item_reports.py, test_functional_review.py and the Analytics tests of test_asset_tags.py:
// budgets and analytics calculated on the server, in Swiss time. The functional review's tests of the import wait in
// pending-tests.txt.

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const (
	budgetsPath = base + "/budgets"
	summaryPath = base + "/reports/summary"
)

// fixedToday is Python's TODAY, 15 October 2026.
var fixedToday = time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)

type reporter struct {
	w              *apitest.World
	mum            apitest.Headers
	account, mumID string
	velo, sport    string
}

func newReporter(t *testing.T) reporter {
	t.Helper()
	w := apitest.New(t)
	w.Clock.Set(fixedToday)
	mum := w.Register("mum", "PARENT").Headers
	return reporter{w: w, mum: mum, account: w.CreateAccount(mum, "Bank"), mumID: w.UserID(mum, "mum")}
}

// newItemReporter has the two tags of test_item_reports.py.
func newItemReporter(t *testing.T) reporter {
	t.Helper()
	r := newReporter(t)
	r.velo = newTag(r.w, r.w.AdminHeaders(), "Velo")
	r.sport = newTag(r.w, r.w.AdminHeaders(), "Sport")
	return r
}

func bookOn(w *apitest.World, headers apitest.Headers, account, category string, amount float64, when string, extra ...M) map[string]any {
	w.T.Helper()
	body := M{"date": when}
	for _, more := range extra {
		for k, v := range more {
			body[k] = v
		}
	}
	return w.AddTransaction(headers, account, w.CategoryID(category), amount, body).Want(200).JSON()
}

func (r reporter) book(category string, amount float64, when string, extra ...M) map[string]any {
	r.w.T.Helper()
	return bookOn(r.w, r.mum, r.account, category, amount, when, extra...)
}

func summaryOf(w *apitest.World, headers apitest.Headers, period ...string) map[string]any {
	w.T.Helper()
	query := "?range=month"
	if len(period) > 0 {
		query = "?range=" + period[0]
	}
	return w.Client(headers).Get(summaryPath + query).Want(200).JSON()
}

func (r reporter) summary(period ...string) map[string]any {
	r.w.T.Helper()
	return summaryOf(r.w, r.mum, period...)
}

// pairs is each row's name (or other key) and amount.
func pairs(list []map[string]any, key string) [][2]any {
	out := [][2]any{}
	for _, row := range list {
		out = append(out, [2]any{row[key], row["amount"]})
	}
	return out
}

func amountsBy(list []map[string]any, key string) map[string]any {
	out := map[string]any{}
	for _, row := range list {
		out[row[key].(string)] = row["amount"]
	}
	return out
}

func wantPairs(t testing.TB, got, want [][2]any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestSummaryTotalsAndCategories(t *testing.T) {
	r := newReporter(t)
	r.book("Salary", 5000, "2026-10-01")
	r.book("Groceries", 80.5, "2026-10-03")
	r.book("Groceries", 20, "2026-10-04")
	r.book("Healthcare", 150, "2026-10-05")
	data := r.summary()
	wantValues(t, data, M{"income": 5000.0, "expenses": 250.5})
	wantPairs(t, pairs(sub(data, "by_category"), "name"), [][2]any{{"Healthcare", 150.0}, {"Groceries", 100.5}})
}

func TestSummaryTransfersNeverCount(t *testing.T) {
	r := newReporter(t)
	content := csvOf("date,account,category,amount,direction,description,for,item",
		"2026-10-02,Bank,Transfer,300,out,Savings,,")
	sendFile(r.w, r.mum, importPath, "receipts.csv", content).Want(200)
	data := r.summary("all")
	wantValues(t, data, M{"income": 0.0, "expenses": 0.0, "by_category": []any{}})
}

func TestSummaryRanges(t *testing.T) {
	for period, expected := range map[string]float64{"month": 10, "3months": 30, "year": 70, "all": 150} {
		t.Run(period, func(t *testing.T) {
			r := newReporter(t)
			r.book("Groceries", 10, "2026-10-01")
			r.book("Groceries", 20, "2026-08-01")
			r.book("Groceries", 40, "2026-01-01")
			r.book("Groceries", 80, "2025-12-31")
			wantValues(t, r.summary(period), M{"expenses": expected})
		})
	}
}

func monthsOf(data map[string]any) (names []string, expenses map[string]float64) {
	expenses = map[string]float64{}
	for _, m := range sub(data, "months") {
		names = append(names, m["month"].(string))
		expenses[m["month"].(string)] = m["expenses"].(float64)
	}
	return names, expenses
}

func TestSummarySwissDaysAndMonths(t *testing.T) {
	r := newReporter(t)
	r.book("Groceries", 7, "2026-09-30T21:30:00Z") // 23:30 on 30 September in Zurich
	r.book("Groceries", 3, "2026-09-30T22:30:00Z") // 00:30 on 1 October in Zurich
	data := r.summary()
	wantValues(t, data, M{"expenses": 3.0})
	days := sub(data, "days")
	wantValues(t, days[0], M{"date": "2026-10-01", "income": 0.0, "expenses": 3.0})
	if len(days) != 31 {
		t.Errorf("%d days", len(days))
	}
	names, expenses := monthsOf(data)
	if !slices.Equal(names, []string{"2026-05", "2026-06", "2026-07", "2026-08", "2026-09", "2026-10"}) ||
		expenses["2026-09"] != 7 || expenses["2026-10"] != 3 {
		t.Errorf("%v %v", names, expenses)
	}
}

func TestSummaryMonthsAcrossNewYear(t *testing.T) {
	r := newReporter(t)
	r.w.Clock.Set(time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC))
	names, _ := monthsOf(r.summary())
	if !slices.Equal(names, []string{"2026-09", "2026-10", "2026-11", "2026-12", "2027-01", "2027-02"}) {
		t.Errorf("%v", names)
	}
	r.book("Groceries", 5, "2026-12-15")
	wantValues(t, r.summary("3months"), M{"expenses": 5.0})
}

func TestSummaryChildren(t *testing.T) {
	r := newReporter(t)
	r.w.AddMember("Kim")
	kim := r.w.UserID(r.mum, "Kim")
	r.book("Clothing", 60, "2026-10-02", M{"member_id": kim})
	r.book("Clothing", 40, "2026-10-02")
	wantValues(t, r.summary(), M{"by_child": []any{map[string]any{"member_id": kim, "name": "Kim", "amount": 60.0}}})
}

func TestSummaryAccess(t *testing.T) {
	r := newReporter(t)
	dad := r.w.Register("dad", "PARENT").Headers
	r.w.Client(dad).Get(summaryPath + "?user_id=" + r.mumID).Want(403)
	share(r.w, r.mum, r.w.UserID(dad, "dad"), "VIEW").Want(200)
	r.book("Groceries", 12, "2026-10-02")
	wantValues(t, r.w.Client(dad).Get(summaryPath+"?user_id="+r.mumID).Want(200).JSON(), M{"expenses": 12.0})
	r.w.Client(dad).Get(summaryPath + "?range=week").Want(422)
}

func addBudget(w *apitest.World, headers apitest.Headers, body M) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(budgetsPath, body)
}

func (r reporter) budget(category string, limit float64, period ...string) map[string]any {
	r.w.T.Helper()
	body := M{"category_id": r.w.CategoryID(category), "limit": limit}
	if len(period) > 0 {
		body["period"] = period[0]
	}
	return addBudget(r.w, r.mum, body).Want(200).JSON()
}

func budgetsOf(w *apitest.World, headers apitest.Headers, query ...string) []map[string]any {
	w.T.Helper()
	path := budgetsPath
	if len(query) > 0 {
		path += query[0]
	}
	return w.Client(headers).Get(path).Want(200).List()
}

func spentOf(w *apitest.World, headers apitest.Headers) []any {
	w.T.Helper()
	out := []any{}
	for _, b := range budgetsOf(w, headers) {
		out = append(out, b["spent"])
	}
	return out
}

func TestBudgetSpentThisMonthAndYear(t *testing.T) {
	r := newReporter(t)
	r.book("Groceries", 30, "2026-10-02")
	r.book("Groceries", 50, "2026-03-02")
	r.book("Healthcare", 99, "2026-10-02")
	wantValues(t, r.budget("Groceries", 200), M{"spent": 30.0, "percentage": 15.0})
	r.budget("Clothing", 1000, "YEARLY")
	listed := map[any]any{}
	for _, b := range budgetsOf(r.w, r.mum) {
		listed[b["period"]] = b["spent"]
	}
	if listed["MONTHLY"] != 30.0 || listed["YEARLY"] != 0.0 {
		t.Errorf("%v", listed)
	}
}

func TestBudgetYearly(t *testing.T) {
	r := newReporter(t)
	r.book("Groceries", 30, "2026-10-02")
	r.book("Groceries", 50, "2026-03-02")
	r.book("Groceries", 70, "2025-12-02")
	wantValues(t, r.budget("Groceries", 300, "YEARLY"), M{"spent": 80.0, "percentage": 26.7})
}

func TestBudgetOnlyTheOwnersAccounts(t *testing.T) {
	r := newReporter(t)
	dad := r.w.Register("dad", "PARENT").Headers
	bookOn(r.w, dad, r.w.CreateAccount(dad, "Bank"), "Groceries", 500, "2026-10-02")
	wantValues(t, r.budget("Groceries", 100), M{"spent": 0.0})
}

func TestBudgetDeleteStillWorks(t *testing.T) {
	r := newReporter(t)
	budget := r.budget("Groceries", 100)
	r.w.Client(r.mum).Delete(budgetsPath + "/" + budget["id"].(string)).Want(200)
}

// Go only: a budget's month and year end at midnight in Switzerland, as the report's do.
func TestReportsMonthEndInSwitzerland(t *testing.T) {
	r := newReporter(t)
	// 23:59 on 31 October, then 00:00 on 1 November, Swiss winter time
	r.book("Groceries", 1, "2026-10-31T22:59:59Z")
	r.book("Groceries", 2, "2026-10-31T23:00:00Z")
	r.book("Groceries", 4, "2026-12-31T22:59:59Z")
	r.book("Groceries", 8, "2026-12-31T23:00:00Z")
	r.budget("Groceries", 100)
	r.budget("Groceries", 100, "YEARLY")
	for _, c := range []struct {
		now           time.Time
		month, year   float64
		monthExpenses float64
		day           string
	}{
		{time.Date(2026, 10, 31, 22, 59, 59, 0, time.UTC), 1, 7, 1, "2026-10-01"},
		{time.Date(2026, 10, 31, 23, 0, 0, 0, time.UTC), 2, 7, 2, "2026-11-01"},
		{time.Date(2026, 12, 31, 22, 59, 59, 0, time.UTC), 4, 7, 4, "2026-12-01"},
		{time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC), 8, 8, 8, "2027-01-01"},
	} {
		r.w.Clock.Set(c.now)
		if got := spentOf(r.w, r.mum); !reflect.DeepEqual(got, []any{c.month, c.year}) {
			t.Errorf("%v: spent %v, want %v %v", c.now, got, c.month, c.year)
		}
		data := r.summary()
		if data["expenses"] != c.monthExpenses || sub(data, "days")[0]["date"] != c.day {
			t.Errorf("%v: %v %v", c.now, data["expenses"], sub(data, "days")[0]["date"])
		}
	}
}

// test_item_reports.py

func (r reporter) item(name string, amount float64, category string, extra ...M) M {
	r.w.T.Helper()
	item := M{"name": name, "amount": amount, "category_id": r.w.CategoryID(category)}
	for _, more := range extra {
		for k, v := range more {
			item[k] = v
		}
	}
	return item
}

func receipt(w *apitest.World, headers apitest.Headers, account string, items ...M) map[string]any {
	w.T.Helper()
	body := M{"account_id": account, "date": "2026-10-10T12:00:00Z", "items": items}
	return w.Client(headers).Post(base+"/transactions", body).Want(200).JSON()
}

func (r reporter) twoTagReceipt() {
	r.w.T.Helper()
	receipt(r.w, r.mum, r.account,
		r.item("Velo-Hose", 80, "Clothing", M{"tag_ids": []string{r.velo, r.sport}}), r.item("Brot", 20, "Groceries"))
}

func TestItemWithTwoTagsCountsInEachTagOnceInCategoryAndTotal(t *testing.T) {
	r := newItemReporter(t)
	r.twoTagReceipt()
	result := r.summary()
	wantValues(t, result, M{"expenses": 100.0})
	if got := amountsBy(sub(result, "by_category"), "name"); !reflect.DeepEqual(got, map[string]any{"Clothing": 80.0, "Groceries": 20.0}) {
		t.Errorf("%v", got)
	}
	if got := amountsBy(sub(result, "by_tag"), "name"); !reflect.DeepEqual(got, map[string]any{"Velo": 80.0, "Sport": 80.0}) {
		t.Errorf("%v", got)
	}
}

func TestDiscountItemLowersItsCategory(t *testing.T) {
	r := newItemReporter(t)
	receipt(r.w, r.mum, r.account, r.item("Kaffee", 12, "Groceries"), r.item("Aktion", -2, "Groceries"))
	result := r.summary()
	wantValues(t, result, M{"expenses": 10.0})
	wantValues(t, sub(result, "by_category")[0], M{"amount": 10.0})
}

func TestCategoryBudgetCountsItems(t *testing.T) {
	r := newItemReporter(t)
	r.twoTagReceipt()
	wantValues(t, r.budget("Clothing", 200), M{"spent": 80.0})
}

func TestTagBudgetCountsItemsWithTheTag(t *testing.T) {
	r := newItemReporter(t)
	r.twoTagReceipt()
	created := addBudget(r.w, r.mum, M{"limit": 4000, "period": "YEARLY", "tag_id": r.velo}).Want(200).JSON()
	wantValues(t, created, M{"spent": 80.0, "tag_id": r.velo, "category_id": nil})
	wantValues(t, budgetsOf(r.w, r.mum)[0], M{"spent": 80.0})
}

func TestBudgetNeedsExactlyOneOfCategoryOrTag(t *testing.T) {
	r := newItemReporter(t)
	addBudget(r.w, r.mum, M{"limit": 100}).Want(422)
	addBudget(r.w, r.mum, M{"limit": 100, "category_id": r.w.CategoryID("Clothing"), "tag_id": r.velo}).Want(422)
	addBudget(r.w, r.mum, M{"limit": 100, "tag_id": "nope"}).Want(400)
}

func TestByPerson(t *testing.T) {
	r := newItemReporter(t)
	receipt(r.w, r.mum, r.account, r.item("Hose", 80, "Clothing", M{"person_id": r.mumID}), r.item("Brot", 20, "Groceries"))
	wantValues(t, r.summary(), M{"by_person": []any{map[string]any{"person_id": r.mumID, "name": "mum", "amount": 80.0}}})
}

func TestChildCostsIncludeItemsForADependentChild(t *testing.T) {
	r := newReporter(t)
	admin := r.w.AdminHeaders()
	r.w.AddMember("kid")
	kid := r.w.UserID(admin, "kid")
	account := r.w.CreateAccount(admin, "Bank")
	receipt(r.w, admin, account, r.item("Schuhe", 50, "Clothing", M{"person_id": kid}), r.item("Brot", 5, "Groceries"))
	wantValues(t, summaryOf(r.w, admin), M{"by_child": []any{map[string]any{"member_id": kid, "name": "kid", "amount": 50.0}}})
}

// test_asset_tags.py

func (r reporter) bikeWith(tags ...string) *apitest.Response {
	r.w.T.Helper()
	return r.w.Client(r.mum).Post(assetsPath, M{"name": "Velo", "price": 2400, "purchase_date": "2024-10-01",
		"lifespan_years": 10, "owner_id": r.mumID, "tag_ids": tags})
}

func TestSeveralTagsSortedByNameWithoutDuplicates(t *testing.T) {
	r := newReporter(t)
	mobility, hobby := newTag(r.w, r.mum, "Mobility"), newTag(r.w, r.mum, "Bike")
	asset := r.bikeWith(mobility, hobby, mobility).Want(200).JSON()
	wantValues(t, asset, M{"tag_ids": []any{hobby, mobility}})
	r.bikeWith(mobility, "nope").Want(400)

	// Edited down to one, then none
	path := assetsPath + "/" + asset["id"].(string)
	for _, tags := range [][]any{{mobility}, {}} {
		asset["tag_ids"] = tags
		wantValues(t, r.w.Client(r.mum).Put(path, asset).Want(200).JSON(), M{"tag_ids": tags})
	}
}

func TestCountsInFullUnderEachTag(t *testing.T) {
	r := newReporter(t)
	mobility, hobby := newTag(r.w, r.mum, "Mobility"), newTag(r.w, r.mum, "Bike")
	velo := r.bikeWith(mobility, hobby).Want(200).JSON()
	r.book("Transportation", 150, "2026-10-10T12:00:00Z", M{"asset_id": velo["id"]})
	// 2400 over 10 years = 20 a month, under each tag
	got := map[any][2]any{}
	for _, row := range sub(r.summary(), "by_tag") {
		got[row["name"]] = [2]any{row["amount"], row["set_aside"]}
	}
	if !reflect.DeepEqual(got, map[any][2]any{"Bike": {150.0, 20.0}, "Mobility": {150.0, 20.0}}) {
		t.Errorf("%v", got)
	}
	usage := r.w.Client(r.mum).Get(base + "/tags/usage").Want(200).JSON()
	for _, tag := range []string{mobility, hobby} {
		if usage[tag].(map[string]any)["assets"] != 1.0 {
			t.Errorf("%v", usage)
		}
	}
}

func TestDeletingATagKeepsTheOthers(t *testing.T) {
	r := newReporter(t)
	mobility, hobby := newTag(r.w, r.mum, "Mobility"), newTag(r.w, r.mum, "Bike")
	velo := r.bikeWith(mobility, hobby).Want(200).JSON()
	r.w.Client(r.mum).Delete(base + "/tags/" + hobby).Want(200)
	got := r.w.Client(r.mum).Get(assetsPath + "/" + velo["id"].(string)).Want(200).JSON()
	wantValues(t, got, M{"tag_ids": []any{mobility}})
}

// test_functional_review.py: bookings dated later count when their month comes, refunds lower their expense category
// everywhere spending is added up, and generated texts follow the person's language.

func TestFutureNextMonthNotInThisMonth(t *testing.T) {
	r := newReporter(t)
	r.book("Groceries", 40, "2026-10-10T12:00:00Z")
	r.book("Groceries", 100, "2026-11-03T12:00:00Z")
	r.budget("Groceries", 500)
	data := r.summary()
	wantValues(t, data, M{"expenses": 40.0})
	if got := sub(data, "by_category"); len(got) != 1 || got[0]["amount"] != 40.0 {
		t.Errorf("%v", got)
	}
	if got := spentOf(r.w, r.mum); !reflect.DeepEqual(got, []any{40.0}) {
		t.Errorf("%v", got)
	}
	// The totals match the charts, which end with this month
	months, days := sub(data, "months"), 0.0
	for _, d := range sub(data, "days") {
		days += d["expenses"].(float64)
	}
	if months[len(months)-1]["expenses"] != data["expenses"] || days != data["expenses"] {
		t.Errorf("%v %v", months, days)
	}
}

func TestFutureYearEndsWithTheYear(t *testing.T) {
	r := newReporter(t)
	r.book("Groceries", 100, "2026-11-03T12:00:00Z")
	r.book("Groceries", 7, "2027-01-05T12:00:00Z")
	r.budget("Groceries", 500, "YEARLY")
	wantValues(t, r.summary("year"), M{"expenses": 100.0})
	if got := spentOf(r.w, r.mum); !reflect.DeepEqual(got, []any{100.0}) {
		t.Errorf("%v", got)
	}
	// "All" has no end
	wantValues(t, r.summary("all"), M{"expenses": 107.0})
}

func TestRefundLowersTheCategoryEverywhere(t *testing.T) {
	r := newReporter(t)
	r.book("Salary", 1000, "2026-10-01T12:00:00Z")
	r.book("Clothing", 200, "2026-10-05T12:00:00Z")
	refund := r.book("Clothing", 80, "2026-10-08T12:00:00Z", M{"refund": true})
	wantValues(t, refund, M{"amount": 80.0})
	r.budget("Clothing", 500)
	data := r.summary()
	wantValues(t, data, M{"income": 1000.0, "expenses": 120.0})
	wantPairs(t, pairs(sub(data, "by_category"), "name"), [][2]any{{"Clothing", 120.0}})
	if got := spentOf(r.w, r.mum); !reflect.DeepEqual(got, []any{120.0}) {
		t.Errorf("%v", got)
	}
	if got := r.w.Balance(r.mum, r.account); got != 880 {
		t.Errorf("%v", got)
	}
}

func TestRefundStaysARefundWhenEdited(t *testing.T) {
	r := newReporter(t)
	refund := r.book("Clothing", 80, "2026-10-08T12:00:00Z", M{"refund": true})
	changed := putTx(r.w, r.mum, refund["id"], M{"amount": 50, "description": "Retoure"}).Want(200).JSON()
	wantValues(t, changed, M{"amount": 50.0})
	// Turned into an expense on purpose
	wantValues(t, putTx(r.w, r.mum, refund["id"], M{"refund": false}).Want(200).JSON(), M{"amount": -50.0})
}

func TestRefundIgnoredForIncome(t *testing.T) {
	r := newReporter(t)
	wantValues(t, r.book("Salary", 100, "2026-10-01T12:00:00Z", M{"refund": true}), M{"amount": 100.0})
}

func TestSharedRefundLowersWhatTheOthersOwe(t *testing.T) {
	r := newReporter(t)
	r.w.Register("dad", "PARENT")
	ids := userIDs(r.w, r.mum)
	split := r.w.CreateSplit(r.mum, "Halb", map[string]int{ids["mum"]: 50, ids["dad"]: 50, ids["Admin"]: 0}).
		Want(200).JSON()["id"]
	r.book("Groceries", 100, "2026-10-05T12:00:00Z", M{"split_id": split})
	r.book("Groceries", 20, "2026-10-06T12:00:00Z", M{"split_id": split, "refund": true})
	if got := r.w.BalanceOf(r.mum, ids["dad"]); got != -40 {
		t.Errorf("%v", got)
	}
}

func TestRefundLowersAChildsCosts(t *testing.T) {
	r := newReporter(t)
	lina := r.w.AddMember("lina")
	r.book("Clothing", 60, "2026-10-05T12:00:00Z", M{"member_id": lina})
	r.book("Clothing", 15, "2026-10-09T12:00:00Z", M{"member_id": lina, "refund": true})
	if got := sub(r.summary(), "by_child"); len(got) != 1 || got[0]["amount"] != 45.0 {
		t.Errorf("%v", got)
	}
}

func TestRefundCantBeAPurchase(t *testing.T) {
	r := newReporter(t)
	asset := addAsset(r.w, r.mum, M{"name": "Velo", "price": 900, "purchase_date": "2026-01-01", "lifespan_years": 5,
		"owner_id": r.mumID}).Want(200).JSON()
	r.w.AddTransaction(r.mum, r.account, r.w.CategoryID("Transportation"), 50,
		M{"asset_id": asset["id"], "asset_purchase": true, "refund": true}).Want(400)
}

func TestMonthCheckAndSettleUpInGerman(t *testing.T) {
	r := newReporter(t)
	r.w.SetLanguage(r.mum, "de")
	migros := r.w.Client(r.mum).Post(base+"/accounts", M{"name": "Migros", "type": "CLEARING"}).Want(200).JSON()["id"].(string)
	r.w.AddTransaction(r.mum, migros, r.w.CategoryID("Groceries"), 30, M{"date": "2026-03-10T12:00:00Z"}).Want(200)
	booked := r.w.Client(r.mum).Post(base+"/accounts/"+migros+"/month-check/2026-03", nil).Want(200).JSON()
	wantValues(t, booked, M{"description": "Monatskontrolle März 2026"})

	dad := r.w.Register("dad", "PARENT").Headers
	dadAccount := r.w.CreateAccount(dad, "Dad")
	r.w.Client(r.mum).Post(base+"/settlements", M{"from_user_id": r.mumID, "to_user_id": r.w.UserID(dad, "dad"),
		"amount": 10, "from_account_id": r.account, "to_account_id": dadAccount}).Want(200)
	descriptions := []any{}
	for _, b := range listedTx(r.w, r.mum, r.account, "") {
		descriptions = append(descriptions, b["description"])
	}
	if !slices.Contains(descriptions, any("Ausgleich")) {
		t.Errorf("%v", descriptions)
	}
}

func TestRefundImportedWithDirectionIn(t *testing.T) {
	r := newReporter(t)
	lines := ruleCSV("2026-10-07,Bank,Clothing,80,in,Retoure Muster,ref:1", "2026-10-05,Bank,Clothing,200,out,Jacke,ref:2")
	imports(r.w, r.mum, lines).Want(200)
	wantValues(t, r.summary(), M{"expenses": 120.0})
}

func TestRefundCreditChangedToAnExpenseCategoryInThePreview(t *testing.T) {
	r := newReporter(t)
	credit := ruleCSV("2026-10-07,Bank,Other Income,80,,Retoure Muster,ref:3")
	changes := M{"2": change("Clothing")}
	row := ruleRows(r.w, r.mum, credit, changes)[0]
	wantValues(t, row, M{"status": "ok", "category": "Clothing", "direction": "in"})
	ruleImport(r.w, r.mum, credit, changes).Want(200)
	want := []map[string]any{{"category_id": r.w.CategoryID("Clothing"), "name": "Clothing", "amount": -80.0}}
	if got := sub(r.summary(), "by_category"); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestRefundRulesNeverTurnACreditIntoARefund(t *testing.T) {
	r := newReporter(t)
	r.w.Client(r.mum).Post(importRulesPath, M{"text": "Muster", "category_id": r.w.CategoryID("Clothing")}).Want(200)
	row := ruleRows(r.w, r.mum, ruleCSV("2026-10-07,Bank,Other Income,80,,TWINT Muster,ref:4"), nil)[0]
	wantValues(t, row, M{"category": "Other Income"})
}
