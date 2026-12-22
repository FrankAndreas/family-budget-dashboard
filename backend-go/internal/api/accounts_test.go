package api_test

// tests/test_account_iban.py and test_api.py (accounts, privacy). The export's test waits in pending-tests.txt.

import (
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

const (
	accounts = base + "/accounts"
	iban     = "CH9300762011623852957"
)

func addAccount(w *apitest.World, headers apitest.Headers, iban, name string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(accounts, map[string]any{"name": name, "type": "BANK", "iban": iban})
}

func accountList(w *apitest.World, headers apitest.Headers) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(accounts).Want(200).List()
}

func accountNames(w *apitest.World, headers apitest.Headers) []string {
	w.T.Helper()
	out := []string{}
	for _, a := range accountList(w, headers) {
		out = append(out, a["name"].(string))
	}
	slices.Sort(out)
	return out
}

func TestParentSetsIBAN(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	response := addAccount(w, mum, "ch93 0076 2011 6238 5295 7", "Bank").Want(200)
	if got := response.JSON()["iban"]; got != iban {
		t.Errorf("%v", got)
	}
	if got := accountList(w, mum)[0]["iban"]; got != iban {
		t.Errorf("%v", got)
	}
}

func TestUpdateIBANAndClear(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	put := func(value any) map[string]any {
		t.Helper()
		return w.Client(mum).Put(accounts+"/"+account, map[string]any{"iban": value}).Want(200).JSON()
	}
	if got := put("CH93 0076 2011 6238 5295 7")["iban"]; got != iban {
		t.Errorf("%v", got)
	}
	if got := put("")["iban"]; got != nil {
		t.Errorf("%v", got)
	}
	// Null takes it away too, as spaces do
	for _, nothing := range []any{nil, "  "} {
		put(iban)
		if got := put(nothing)["iban"]; got != nil {
			t.Errorf("%v: %v", nothing, got)
		}
	}
}

func TestInvalidIBAN(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	for _, value := range []string{
		"CH93 0076 2011 6238 5295 8", "CH93", "9300762011623852957", "CH93 0076 2011 6238 5295 7!",
	} {
		response := addAccount(w, mum, value, "Bank")
		if response.Status != 400 || response.Detail() != "That is not a valid IBAN" {
			t.Errorf("%s: %d %s", value, response.Status, response.Body)
		}
	}
	account := w.CreateAccount(mum, "Bank")
	w.Client(mum).Put(accounts+"/"+account, map[string]any{"iban": "CH00 1234"}).Want(400)
}

func TestIBANUnique(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	addAccount(w, mum, iban, "Bank").Want(200)
	response := addAccount(w, dad, "CH93 0076 2011 6238 5295 7", "Dad bank")
	if response.Status != 400 || response.Detail() != "Another account already has this IBAN" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	other := w.CreateAccount(mum, "Savings")
	w.Client(mum).Put(accounts+"/"+other, map[string]any{"iban": iban}).Want(400)
}

func TestSameAccountKeepsItsIBAN(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := addAccount(w, mum, iban, "Bank").Want(200).JSON()["id"].(string)
	w.Client(mum).Put(accounts+"/"+account, map[string]any{"name": "Raiffeisen", "iban": iban}).Want(200)
}

func TestChildCannotSetIBAN(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	teen := w.Register("teen", "CHILD").Headers
	response := addAccount(w, teen, iban, "Teen bank")
	if response.Status != 403 || response.Detail() != "Only parents can set an IBAN" {
		t.Errorf("%d %s", response.Status, response.Body)
	}
	account := w.CreateAccount(teen, "Teen bank")
	for _, value := range []any{iban, nil, ""} {
		w.Client(teen).Put(accounts+"/"+account, map[string]any{"iban": value}).Want(403)
	}
	// Asked before the account is looked up
	w.Client(teen).Put(accounts+"/nope", map[string]any{"iban": iban}).Want(403)
	w.Client(teen).Put(accounts+"/"+account, map[string]any{"name": "Teen"}).Want(200)
}

// --- test_api.py

func TestGetCurrentUser(t *testing.T) {
	w := apitest.New(t)
	person := w.Register("current_user", "PARENT")
	if got := me(w, person.Headers).Want(200).JSON()["username"]; got != "current_user" {
		t.Errorf("%v", got)
	}
}

func TestCreateAccount(t *testing.T) {
	w := apitest.New(t)
	person := w.Register("account_test", "PARENT")
	data := w.Client(person.Headers).Post(accounts, map[string]any{"name": "Test Account", "type": "BANK"}).Want(200).JSON()
	if data["name"] != "Test Account" || data["type"] != "BANK" || data["balance"] != 0.0 {
		t.Errorf("%v", data)
	}
}

func TestGetAccounts(t *testing.T) {
	w := apitest.New(t)
	person := w.Register("account_test", "PARENT")
	w.Client(person.Headers).Post(accounts, map[string]any{"name": "Test Account", "type": "CASH"}).Want(200)
	if got := accountList(w, person.Headers); len(got) == 0 {
		t.Errorf("%v", got)
	}
}

func childWithAccount(w *apitest.World, parent, child, account string) (apitest.Headers, apitest.Headers) {
	w.T.Helper()
	p, c := w.Register(parent, "PARENT").Headers, w.Register(child, "CHILD").Headers
	w.Client(c).Post(accounts, map[string]any{"name": account, "type": "CASH"}).Want(200)
	return p, c
}

func TestParentSeesChildWithoutPrivacy(t *testing.T) {
	w := apitest.New(t)
	parent, _ := childWithAccount(w, "parent", "child", "Child Account")
	if got := accountNames(w, parent); !slices.Contains(got, "Child Account") {
		t.Errorf("%v", got)
	}
}

func TestParentCannotSeeChildWithPrivacy(t *testing.T) {
	w := apitest.New(t)
	parent, child := childWithAccount(w, "parent_priv", "child_priv", "Private Account")
	w.Client(child).Patch(base+"/me/privacy", map[string]any{"privacy_enabled": true}).Want(200)
	if got := accountNames(w, parent); slices.Contains(got, "Private Account") {
		t.Errorf("%v", got)
	}
}

func TestChildCanTogglePrivacy(t *testing.T) {
	w := apitest.New(t)
	child := w.Register("child_toggle", "CHILD").Headers
	for _, on := range []bool{true, false} {
		got := w.Client(child).Patch(base+"/me/privacy", map[string]any{"privacy_enabled": on}).Want(200).JSON()
		if got["privacy_enabled"] != on {
			t.Errorf("%v", got)
		}
	}
}

func TestParentCannotTogglePrivacy(t *testing.T) {
	w := apitest.New(t)
	parent := w.Register("parent_no_priv", "PARENT").Headers
	w.Client(parent).Patch(base+"/me/privacy", map[string]any{"privacy_enabled": true}).Want(403)
}

// --- accounts_api.py and crud.py, beyond the tests

func TestAccountRefusals(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	mumID, dadID := w.UserID(mum, "mum"), w.UserID(mum, "dad")
	timmy := w.AddMember("timmy")
	refused := func(r *apitest.Response, status int, detail string) {
		t.Helper()
		if r.Status != status || r.Detail() != detail {
			t.Errorf("%d %s, want %d %s", r.Status, r.Body, status, detail)
		}
	}
	post := func(headers apitest.Headers, body map[string]any) *apitest.Response {
		t.Helper()
		return w.Client(headers).Post(accounts, body)
	}
	refused(post(mum, map[string]any{"name": "x", "user_id": timmy}), 403, "Children without own allowance can't have accounts")
	refused(post(mum, map[string]any{"name": "x", "user_id": "nobody"}), 404, "User not found")
	refused(post(mum, map[string]any{"name": "x", "user_id": dadID}), 403, "You do not have permission to access this user's data")
	share(w, dad, mumID, "VIEW").Want(200)
	refused(post(mum, map[string]any{"name": "x", "user_id": dadID}), 403, "You do not have permission to access this user's data")
	mumsForDad := post(mum, map[string]any{"name": "Own", "user_id": ""}).Want(200).JSON()
	if mumsForDad["user_id"] != mumID || mumsForDad["type"] != "BANK" {
		t.Errorf("%v", mumsForDad)
	}
	share(w, dad, mumID, "EDIT").Want(200)
	got := post(mum, map[string]any{"name": "For dad", "type": "CLEARING", "user_id": dadID}).Want(200).JSON()
	if got["user_id"] != dadID || got["type"] != "CLEARING" || got["iban"] != nil {
		t.Errorf("%v", got)
	}
	account := got["id"].(string)
	share(w, dad, mumID, "VIEW").Want(200)
	refused(w.Client(mum).Put(accounts+"/"+account, map[string]any{"name": "y"}), 403, "You do not have permission to access this account")
	refused(w.Client(mum).Delete(accounts+"/"+account), 403, "You do not have permission to access this account")
	refused(w.Client(mum).Put(accounts+"/nope", map[string]any{}), 404, "Account not found")
	refused(w.Client(mum).Delete(accounts+"/nope"), 404, "Account not found")
	for _, body := range []map[string]any{{}, {"name": "x", "type": "GOLD"}, {"name": 1}} {
		post(mum, body).Want(422)
	}
}

func TestAccountChanges(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	account := addAccount(w, admin, iban, "Bank").Want(200).JSON()["id"].(string)
	put := func(body map[string]any) map[string]any {
		t.Helper()
		return w.Client(admin).Put(accounts+"/"+account, body).Want(200).JSON()
	}
	got := put(map[string]any{})
	if got["name"] != "Bank" || got["type"] != "BANK" || got["iban"] != iban {
		t.Errorf("%v", got)
	}
	// Null says nothing for the name and the type
	got = put(map[string]any{"name": nil, "type": nil})
	if got["name"] != "Bank" || got["type"] != "BANK" || got["iban"] != iban {
		t.Errorf("%v", got)
	}
	got = put(map[string]any{"name": " Cash ", "type": "CASH"})
	if got["name"] != " Cash " || got["type"] != "CASH" || got["iban"] != iban {
		t.Errorf("%v", got)
	}
	w.Client(admin).Put(accounts+"/"+account, map[string]any{"type": "GOLD"}).Want(422)
}

func TestBalanceIsTheSumInCents(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	account := w.CreateAccount(admin, "Bank")
	for _, cents := range []int{10, 20, -5} {
		w.Exec("INSERT INTO transactions (id, account_id, amount) VALUES (?, ?, ?)", db.NewID(), account, cents)
	}
	if got := w.Balance(admin, account); got != 0.25 {
		t.Errorf("%v", got)
	}
	got := w.Client(admin).Put(accounts+"/"+account, map[string]any{"name": "New"}).Want(200).JSON()
	want := map[string]any{
		"name": "New", "type": "BANK", "iban": nil, "id": account, "user_id": w.Row(apitest.Admin).ID, "balance": 0.25,
		"open_points": 0.0, "not_confirmed": 0.0,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestDeletingAnAccountDeletesItsBookings(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	account, other := w.CreateAccount(admin, "Bank"), w.CreateAccount(admin, "Other")
	for _, a := range []string{account, other} {
		w.Exec("INSERT INTO transactions (id, account_id, amount) VALUES (?, ?, 1250)", a, a)
		w.Exec(`INSERT INTO bank_rows (id, account_id, booked_on, text, amount, reference, imported_at)
			VALUES (?, ?, '2026-10-01', 'x', 1250, ?, '2026-10-01 00:00:00.000000')`, a, a, a)
	}
	got := w.Client(admin).Delete(accounts + "/" + account).Want(200).JSON()
	// As Python: the balance it had
	if got["id"] != account || got["balance"] != 12.5 {
		t.Errorf("%v", got)
	}
	for _, table := range []string{"accounts", "transactions", "bank_rows"} {
		if n := count(w, table); n != 1 {
			t.Errorf("%s: %d", table, n)
		}
	}
}

// A settlement points at its bookings: Python's database refuses the delete (a 500), and nothing is gone.
func TestAnAccountWithASettlementStays(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	account := w.CreateAccount(admin, "Bank")
	w.Exec("INSERT INTO transactions (id, account_id, amount) VALUES ('t', ?, 100)", account)
	w.Exec("INSERT INTO settlements (id, from_transaction_id) VALUES ('s', 't')")
	w.Client(admin).Delete(accounts + "/" + account).Want(500)
	if count(w, "transactions") != 1 || count(w, "accounts") != 1 {
		t.Error("something was deleted")
	}
}
