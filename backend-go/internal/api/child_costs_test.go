package api_test

// tests/test_child_costs.py: a dependent child sees their own costs, and nothing else.

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

type kim struct {
	w            *apitest.World
	mum, headers apitest.Headers
	account, id  string
}

// newKim is mum's household bookings, some for the dependent child Kim.
func newKim(t *testing.T) kim {
	t.Helper()
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	kimID := w.AddMember("Kim")
	account := w.CreateAccount(mum, "Bank")
	clothing, groceries := w.CategoryID("Clothing"), w.CategoryID("Groceries")
	book := func(category string, amount float64, day, description string, tagged bool) {
		extra := M{"date": day + "T12:00:00", "description": description}
		if tagged {
			extra["member_id"] = kimID
		}
		w.AddTransaction(mum, account, category, amount, extra).Want(200)
	}
	book(clothing, 80, "2026-03-10", "Jacke", true)
	book(groceries, 20, "2026-03-15", "Znüni", true)
	book(clothing, 30, "2026-01-05", "Mütze", true)
	book(groceries, 99, "2026-03-01", "Kauf", false)
	// A receipt whose items name who they were for: a pair of trousers for Kim, with a discount, and bread for all
	id := db.NewID()
	w.Exec(`INSERT INTO transactions (id, account_id, category_id, amount, date, split_shares)
		VALUES (?, ?, ?, -7340, '2026-03-20 11:00:00.000000', 'null')`, id, account, clothing)
	for position, i := range []struct {
		name, category string
		cents          int
		person         any
	}{{"Velo-Hose", clothing, 7990, kimID}, {"Rabatt", clothing, -1000, kimID}, {"Brot", groceries, 350, nil}} {
		w.Exec(`INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id, person_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, db.NewID(), id, position, i.name, i.cents, i.category, i.person)
	}
	return kim{w, mum, apitest.Bearer(apitest.Token("Kim")), account, kimID}
}

const myCosts = base + "/my-costs"

func (k kim) costs(headers apitest.Headers, month ...string) *apitest.Response {
	k.w.T.Helper()
	query := "?month=2026-03"
	if len(month) > 0 {
		query = "?month=" + month[0]
	}
	return k.w.Client(headers).Get(myCosts + query)
}

func (k kim) bookings() []map[string]any {
	k.w.T.Helper()
	return sub(k.costs(k.headers).Want(200).JSON(), "bookings")
}

func TestMonthAndYearTotals(t *testing.T) {
	k := newKim(t)
	found := k.costs(k.headers).Want(200).JSON()
	wantValues(t, found, M{"month": "2026-03", "month_total": 169.90, "year_total": 199.90})
}

func TestByCategoryLargestFirst(t *testing.T) {
	k := newKim(t)
	got := k.costs(k.headers).Want(200).JSON()["by_category"]
	want := []any{
		map[string]any{"category": "Clothing", "amount": 149.90},
		map[string]any{"category": "Groceries", "amount": 20.0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestBookingsNewestFirst(t *testing.T) {
	k := newKim(t)
	got := []string{}
	for _, b := range k.bookings() {
		got = append(got, fmt.Sprint(b["date"], b["description"], b["amount"]))
	}
	want := []string{
		fmt.Sprint("2026-03-20", "Velo-Hose", 79.9), fmt.Sprint("2026-03-20", "Rabatt", -10.0),
		fmt.Sprint("2026-03-15", "Znüni", 20.0), fmt.Sprint("2026-03-10", "Jacke", 80.0),
	}
	if !slices.Equal(got, want) {
		t.Errorf("%v", got)
	}
}

func TestNoAttachmentOrAccountFields(t *testing.T) {
	k := newKim(t)
	for _, booking := range k.bookings() {
		for key := range booking {
			if !slices.Contains([]string{"date", "description", "category", "amount"}, key) || len(booking) != 4 {
				t.Errorf("%v", booking)
			}
		}
	}
}

func TestChildCannotChangeAnything(t *testing.T) {
	k := newKim(t)
	child := k.w.Client(k.headers)
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/accounts", M{"name": "Mine", "type": "CASH"}},
		{"PUT", "/accounts/" + k.account, M{"name": "x"}},
		{"GET", "/accounts", nil},
		{"GET", "/users", nil},
		{"GET", "/accounts/" + k.account + "/transactions", nil},
		{"GET", "/export/analysis.zip", nil},
	} {
		response := child.Do(c.method, base+c.path, c.body)
		if response.Status != 403 || response.Code() != "read_only_child" {
			t.Errorf("%s: %d %s", c.path, response.Status, response.Body)
		}
	}
	if got := child.Get(base + "/me").Want(200).JSON()["username"]; got != "Kim" {
		t.Errorf("%v", got)
	}
}

func TestParentAndAllowanceChild403(t *testing.T) {
	k := newKim(t)
	teen := k.w.Register("teen", "CHILD").Headers
	k.costs(k.mum).Want(403)
	k.costs(teen).Want(403)
}

func TestBadMonth422(t *testing.T) {
	k := newKim(t)
	for _, bad := range []string{"2026-13", "March", "2026-3-1", ""} {
		if r := k.costs(k.headers, bad); r.Status != 422 {
			t.Errorf("%q: %d %s", bad, r.Status, r.Body)
		}
	}
}

// Issue #132: a bank line's text can hold a payer's name or account details; the child sees its category instead
func TestBankLinesShowOnlyTheirCategory(t *testing.T) {
	k := newKim(t)
	k.w.Exec(`INSERT INTO transactions (id, account_id, category_id, amount, date, description, member_id, reference,
		split_shares) VALUES (?, ?, ?, -4500, '2026-03-25 12:00:00.000000',
		'Zahlung an Erika Muster, CH93 0076 2011 6238 5295 7', ?, 'bank:0123456789abcdef', 'null')`,
		db.NewID(), k.account, k.w.CategoryID("Clothing"), k.id)
	bookings := k.bookings()
	want := map[string]any{"date": "2026-03-25", "description": "Clothing", "category": "Clothing", "amount": 45.0}
	if !reflect.DeepEqual(bookings[0], want) {
		t.Errorf("%v", bookings[0])
	}
	// What a parent typed in the app, and receipt items, keep their text
	got := []any{}
	for _, b := range bookings {
		got = append(got, b["description"])
	}
	if !reflect.DeepEqual(got[1:3], []any{"Velo-Hose", "Rabatt"}) || !slices.Contains(got, any("Jacke")) {
		t.Errorf("%v", got)
	}
}
