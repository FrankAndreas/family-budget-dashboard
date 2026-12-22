package api_test

// Bookings in tests/test_api.py and tests/test_database.py, and the lines of the other files that waited for the
// bookings' routes.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
)

func TestCreateTransaction(t *testing.T) {
	w, p, account := parentP(t)
	got := w.Client(p).Post(txPath, M{
		"account_id": account, "category_id": w.CategoryID("Salary"), "amount": 100.50, "description": "Test transaction",
	}).Want(200).JSON()
	if got["amount"] != 100.50 || got["description"] != "Test transaction" {
		t.Errorf("%v", got)
	}
}

func TestAccountBalanceUpdate(t *testing.T) {
	w, p, account := parentP(t)
	book(w, p, account, "Salary", 500.00, M{"description": "Income"})
	if got := w.Balance(p, account); got != 500 {
		t.Errorf("%v", got)
	}
}

func TestGetTransactions(t *testing.T) {
	w, p, account := parentP(t)
	book(w, p, account, "Groceries", 50.00, M{"description": "Test"})
	if got := listedTx(w, p, account, ""); len(got) == 0 {
		t.Error("none")
	}
}

func TestSumOfTransactions(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	want := func(balance float64) {
		t.Helper()
		if got := w.Balance(mum, account); got != balance {
			t.Errorf("%v, want %v", got, balance)
		}
	}
	want(0)
	first := book(w, mum, account, "Gift", 0.1)
	book(w, mum, account, "Gift", 0.2)
	want(0.3)
	putTx(w, mum, first["id"], M{"amount": 10, "category_id": w.CategoryID("Groceries")}).Want(200)
	want(-9.8)
	deleteTx(w, mum, first["id"]).Want(200)
	want(0.2)
}

func storedAmounts(w *apitest.World) []int64 {
	w.T.Helper()
	rows, err := w.DB.Query("SELECT amount FROM transactions")
	if err != nil {
		w.T.Fatal(err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var n int64
		if err := rows.Scan(&n); err != nil {
			w.T.Fatal(err)
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func TestExactSums(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	book(w, mum, account, "Gift", 0.1)
	book(w, mum, account, "Gift", 0.2)
	if got := w.Balance(mum, account); got != 0.3 {
		t.Errorf("%v", got)
	}
	if got := storedAmounts(w); !reflect.DeepEqual(got, []int64{10, 20}) {
		t.Errorf("%v", got)
	}
}

func TestQueryLiteralInCents(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	book(w, mum, account, "Groceries", 5)
	for francs, want := range map[float64]int{-4.99: 1, -5.01: 0} {
		var n int
		err := w.DB.QueryRow("SELECT count(*) FROM transactions WHERE amount < ?", money.ToStored(francs)).Scan(&n)
		if err != nil || n != want {
			t.Errorf("%v: %d %v", francs, n, err)
		}
	}
}

// Rows are stored byte for byte as Python stores them.
func TestABookingIsStoredAsPythonStoresIt(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	id := book(w, mum, account, "Groceries", 5, M{"date": "2025-01-02"})["id"].(string)
	got := ""
	row := w.DB.QueryRow(`SELECT quote(split_shares) || ' ' || quote(split_id) || ' ' || quote(date) || ' ' ||
		quote(member_id) || ' ' || quote(asset_purchase) || ' ' || quote(receipt_expected) || ' ' || quote(difference) || ' ' ||
		quote(difference_accepted) || ' ' || quote(amount) || ' ' || quote(description) || ' ' || quote(reference)
		FROM transactions WHERE id = ?`, id)
	if err := row.Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := `'null' NULL '2025-01-02 00:00:00.000000' NULL 0 0 NULL 0 -500 NULL NULL`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
	// An SQL NULL of an older row stays one
	w.Exec("UPDATE transactions SET split_shares = NULL")
	putTx(w, mum, id, M{"description": "x", "split_id": nil}).Want(200)
	var shares string
	if err := w.DB.QueryRow("SELECT quote(split_shares) FROM transactions").Scan(&shares); err != nil || shares != "NULL" {
		t.Errorf("%s %v", shares, err)
	}
}

func TestTheAnswerOfABooking(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	got := w.AddTransaction(mum, account, w.CategoryID("Groceries"), 5, M{"date": "2025-01-02T03:04:05.5+01:00"}).Want(200)
	want := `{"amount":-5,"description":null,"date":"2025-01-02T02:04:05.500000Z","member_id":null,"split_id":null,` +
		`"asset_id":null,"asset_purchase":false,"reference":null,"id":"` + got.JSON()["id"].(string) + `","account_id":"` +
		account + `","category_id":"` + w.CategoryID("Groceries") + `","split_shares":null,"items":[],"attachments":[],` +
		`"bank_rows":[],"receipt_expected":false,"difference":null,"difference_accepted":false,"state":null}`
	if strings.TrimSpace(string(got.Body)) != want {
		t.Errorf("%s, want %s", got.Body, want)
	}
	one := w.Client(mum).Get(txPath + "/" + got.JSON()["id"].(string)).Want(200).JSON()
	if one["state"].(map[string]any)["confirmation"] != nil {
		t.Errorf("%v", one)
	}
}

func TestSomeoneElsesBookingIsNotFound(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	tx := book(w, mum, account, "Groceries", 5)
	dad := w.Register("dad", "PARENT").Headers
	wantDetail(t, w.Client(dad).Get(txPath+"/"+tx["id"].(string)), 404, "Transaction not found")
	putTx(w, dad, tx["id"], M{"description": "x"}).Want(403)
	putTx(w, dad, tx["id"], M{"receipt_expected": true}).Want(403)
	deleteTx(w, dad, tx["id"]).Want(403)
	w.Client(dad).Get(accountsPath + "/" + account + "/transactions").Want(403)
}

// What "not sent" and null mean in a change, field by field, as Python takes them.
func TestNullInAChange(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	tx := book(w, mum, account, "Groceries", 5, M{"description": "n", "date": "2025-01-02"})
	wantSame := func(body M) {
		t.Helper()
		got := putTx(w, mum, tx["id"], body).Want(200).JSON()
		if got["amount"] != -5.0 || got["date"] != "2025-01-02T00:00:00Z" || got["category_id"] != tx["category_id"] {
			t.Errorf("%v: %v", body, got)
		}
	}
	// Python stores NULL and then answers 500: null changes nothing here
	wantSame(M{"date": nil})
	wantSame(M{"category_id": nil})
	wantSame(M{"items": nil})
	wantSame(M{"refund": nil})
	wantSame(M{"asset_purchase": nil})
	// Python answers 500 and saves nothing
	putTx(w, mum, tx["id"], M{"amount": nil, "description": "lost"}).Want(500)
	if got := listedByID(w, mum, account)[tx["id"].(string)]; got["description"] != "n" {
		t.Errorf("%v", got)
	}
	if got := putTx(w, mum, tx["id"], M{"description": nil}).Want(200).JSON(); got["description"] != nil {
		t.Errorf("%v", got)
	}
	putTx(w, mum, tx["id"], M{"attachment_ids": nil}).Want(422)
	putTx(w, mum, tx["id"], M{"amount": 0}).Want(422)
	// A null mark is off
	putTx(w, mum, tx["id"], M{"receipt_expected": true}).Want(200)
	if got := putTx(w, mum, tx["id"], M{"receipt_expected": nil}).Want(200).JSON(); got["receipt_expected"] != false {
		t.Errorf("%v", got)
	}
}

func TestBadBookingBodies(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	plain := func(more M) M {
		body := M{"account_id": account, "category_id": groceries, "amount": 5}
		for k, v := range more {
			body[k] = v
		}
		return body
	}
	for _, body := range []M{
		plain(M{"attachment_ids": nil}), plain(M{"refund": nil}), plain(M{"asset_purchase": nil}),
		plain(M{"date": "tomorrow"}), plain(M{"date": "2025-02-30"}), plain(M{"reference": strings.Repeat("x", 201)}),
		plain(M{"amount": nil}), {"category_id": groceries, "amount": 5},
		{"account_id": account, "items": []M{item("  ", 1, groceries)}},
		{"account_id": account, "items": []M{item(strings.Repeat("x", 121), 1, groceries)}},
		{"account_id": account, "items": []M{item("x", 1, groceries, M{"tag_ids": nil})}},
		{"account_id": account, "items": slices.Repeat([]M{item("x", 1, groceries)}, 101)},
	} {
		if r := w.Client(mum).Post(txPath, body); r.Status != 422 {
			t.Errorf("%v: %d %s", body, r.Status, r.Body)
		}
	}
	// An empty list of items is a receipt without any
	wantDetail(t, receiptOf(w, mum, account, []M{}), 400, "The items must add up to more than 0")
	// What Python can't store is a fault and leaves nothing
	w.Client(mum).Post(txPath, plain(M{"amount": 1e300})).Want(500)
	receiptOf(w, mum, account, []M{item("x", 1e300, groceries), item("y", -1e300, groceries), item("z", 1, groceries)}).
		Want(500)
	w.Client(mum).Post(txPath, plain(M{"date": "0001-01-01T00:00:00+01:00"})).Want(500)
	if count(w, "transactions") != 0 || count(w, "transaction_items") != 0 {
		t.Error("something was saved")
	}
}

// A refusal at the last step leaves nothing behind: no booking, item, tag link, linked receipt or suggestion.
func TestARefusedReceiptLeavesNothing(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	velo := newTag(w, mum, "Velo")
	groceries := w.CategoryID("Groceries")
	pending := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	items := []M{item("Brot", 3, groceries, M{"tag_ids": []string{velo}})}
	untouched := func() {
		t.Helper()
		var linked int
		if err := w.DB.QueryRow("SELECT count(*) FROM attachments WHERE transaction_id IS NOT NULL").Scan(&linked); err != nil {
			t.Fatal(err)
		}
		if linked != 0 || count(w, "transactions") != 0 || count(w, "transaction_items") != 0 ||
			count(w, "transaction_item_tags") != 0 || count(w, "article_rule_suggestions") != 0 {
			t.Errorf("half saved: %d linked", linked)
		}
		wantFiles(w, pending)
	}
	receiptOf(w, mum, account, items, M{"attachment_ids": []string{pending, "nope"}}).Want(400)
	untouched()
	// The purchase is the last check
	receiptOf(w, mum, account, items, M{"attachment_ids": []string{pending}, "asset_purchase": true}).Want(400)
	untouched()

	booking := receiptOf(w, mum, account, items).Want(200).JSON()
	before := w.Client(mum).Get(txPath + "/" + booking["id"].(string)).Want(200).Body
	other := []M{item("Milch", 9, w.CategoryID("Clothing"))}
	suggestions := count(w, "article_rule_suggestions")
	putTx(w, mum, booking["id"], M{"items": other, "description": "new", "receipt_expected": true,
		"attachment_ids": []string{pending, "nope"}}).Want(400)
	putTx(w, mum, booking["id"], M{"items": other, "description": "new", "attachment_ids": []string{pending},
		"asset_purchase": true}).Want(400)
	if after := w.Client(mum).Get(txPath + "/" + booking["id"].(string)).Want(200).Body; string(after) != string(before) {
		t.Errorf("%s, was %s", after, before)
	}
	if count(w, "article_rule_suggestions") != suggestions {
		t.Error("a suggestion was kept")
	}
}

// hangUpBody ends the request's context once the body is read: the client has left when the handler starts.
type hangUpBody struct {
	io.Reader
	hangUp context.CancelFunc
}

func (b hangUpBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		b.hangUp()
	}
	return n, err
}

func TestBookingSurvivesAHangUp(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	pending := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	body := `{"account_id":"` + account + `","items":[{"name":"Brot","amount":3,"category_id":"` +
		w.CategoryID("Groceries") + `"},{"name":"Milch","amount":2,"category_id":"` + w.CategoryID("Groceries") +
		`"}],"attachment_ids":["` + pending + `"]}`
	ctx, hangUp := context.WithCancel(t.Context())
	defer hangUp()
	request := httptest.NewRequest(http.MethodPost, txPath, hangUpBody{strings.NewReader(body), hangUp}).WithContext(ctx)
	request.Header.Set("Content-Type", "application/json")
	for name, value := range mum {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	w.Handler.ServeHTTP(recorder, request)
	if ctx.Err() == nil {
		t.Fatal("the client didn't leave")
	}
	listed := listedTx(w, mum, account, "")
	if len(listed) != 1 || len(sub(listed[0], "items")) != 2 || len(sub(listed[0], "attachments")) != 1 {
		t.Errorf("%d %s: %v", recorder.Code, recorder.Body, listed)
	}
}

func asset(w *apitest.World, owner, archived any) string {
	w.T.Helper()
	id := "asset-" + time.Now().Format("150405.000000000")
	w.Exec(`INSERT INTO assets (id, name, price, purchase_date, lifespan_years, owner_id, archived_on)
		VALUES (?, 'Velo', 90000, '2020-01-01', 5, ?, ?)`, id, owner, archived)
	return id
}

func assetRow(w *apitest.World, id string) string {
	w.T.Helper()
	var out string
	err := w.DB.QueryRow("SELECT price || ' ' || purchase_date FROM assets WHERE id = ?", id).Scan(&out)
	if err != nil {
		w.T.Fatal(err)
	}
	return out
}

// A parent sees a child's investment but doesn't manage it: booking its purchase is refused, and nothing stays.
func TestPurchaseNeedsTheRightToManageTheInvestment(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	kid := w.Register("kid", "CHILD").Headers
	bike := asset(w, w.UserID(kid, "kid"), nil)
	more := M{"asset_id": bike, "asset_purchase": true}
	wantDetail(t, w.AddTransaction(mum, account, w.CategoryID("Clothing"), 50, more), 403,
		"You can't manage that person's items")
	if n := count(w, "transactions"); n != 0 {
		t.Errorf("%d bookings", n)
	}
}

func TestInvestmentsOfABooking(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	ids := userIDs(w, mum)
	velo, gone := asset(w, ids["mum"], nil), asset(w, ids["mum"], "2024-01-01")
	dad := w.Register("dad", "PARENT").Headers
	dads := asset(w, w.UserID(dad, "dad"), nil)
	clothing := w.CategoryID("Clothing")
	add := func(more M) *apitest.Response { return w.AddTransaction(mum, account, clothing, 50, more) }
	wantDetail(t, add(M{"asset_id": "nope"}), 400, "Investment not found")
	wantDetail(t, add(M{"asset_id": dads}), 400, "Investment not found")
	wantDetail(t, add(M{"asset_id": gone}), 400, "This investment is archived")
	wantDetail(t, add(M{"asset_purchase": true}), 400, "Choose the investment this booking bought")
	wantDetail(t, add(M{"asset_id": velo, "asset_purchase": true, "refund": true}), 400,
		"A refund can't be the purchase of an item")

	first := add(M{"asset_id": velo, "asset_purchase": true, "date": "2025-03-31T23:30:00Z"}).Want(200).JSON()
	if first["asset_purchase"] != true || assetRow(w, velo) != "5000 2025-04-01" {
		t.Errorf("%v %s", first["asset_purchase"], assetRow(w, velo))
	}
	second := add(M{"asset_id": velo, "asset_purchase": true, "date": "2025-05-02"}).Want(200).JSON()
	purchases := listedByID(w, mum, account)
	if purchases[first["id"].(string)]["asset_purchase"] != false || second["asset_purchase"] != true ||
		assetRow(w, velo) != "5000 2025-05-02" {
		t.Errorf("%v %s", purchases, assetRow(w, velo))
	}
	// Unlinked, it is no purchase any more
	got := putTx(w, mum, second["id"], M{"asset_id": nil}).Want(200).JSON()
	if got["asset_id"] != nil || got["asset_purchase"] != false {
		t.Errorf("%v", got)
	}
	// One linked to an investment that was archived since keeps it
	kept := add(M{"asset_id": velo}).Want(200).JSON()
	w.Exec("UPDATE assets SET archived_on = '2025-01-01' WHERE id = ?", velo)
	putTx(w, mum, kept["id"], M{"asset_id": velo, "amount": 6}).Want(200)
	putTx(w, mum, got["id"], M{"asset_id": velo}).Want(400)
}

func TestSharingABooking(t *testing.T) {
	w := apitest.New(t)
	admin := w.AdminHeaders()
	w.Register("mum", "PARENT")
	teen := w.Register("teen", "CHILD").Headers
	ids := userIDs(w, admin)
	half := w.CreateSplit(admin, "Halb", map[string]int{ids["mum"]: 30, ids["Admin"]: 70}).Want(200).JSON()["id"].(string)
	account, teens := w.CreateAccount(admin, "Bank"), w.CreateAccount(teen, "Teen")
	wantDetail(t, w.AddTransaction(admin, account, w.CategoryID("Salary"), 5, M{"split_id": half}), 400,
		"Only expenses can be shared")
	wantDetail(t, w.AddTransaction(teen, teens, w.CategoryID("Clothing"), 5, M{"split_id": half}), 400,
		"Only a parent's expenses can be shared")
	wantDetail(t, w.AddTransaction(admin, account, w.CategoryID("Clothing"), 5, M{"split_id": "nope"}), 400,
		"Split not found")
	shared := book(w, admin, account, "Clothing", 5, M{"split_id": half})
	stored := func() string {
		t.Helper()
		var out string
		if err := w.DB.QueryRow("SELECT split_shares FROM transactions").Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := stored()
	if !strings.HasPrefix(want, `{"`) || !strings.Contains(want, `": 30`) {
		t.Errorf("%s", want)
	}
	// The booked percents stay when the split changes, also when the split is gone
	w.Client(admin).Put(base+"/splits/"+half, M{"name": "Halb", "shares": M{ids["mum"]: 50, ids["Admin"]: 50}}).Want(200)
	putTx(w, admin, shared["id"], M{"amount": 9, "split_id": half}).Want(200)
	if stored() != want {
		t.Errorf("%s", stored())
	}
	wantDetail(t, putTx(w, admin, shared["id"], M{"category_id": w.CategoryID("Salary")}), 400, "Only expenses can be shared")
	got := putTx(w, admin, shared["id"], M{"split_id": nil}).Want(200).JSON()
	if got["split_id"] != nil || got["split_shares"] != nil || stored() != "null" {
		t.Errorf("%v %s", got, stored())
	}
}

// The lines that waited in pending-tests.txt.

func TestCategoryInUseCountsInGerman(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.SetLanguage(mum, "de")
	category := w.Client(mum).Post(base+"/categories", M{"name": "Velo", "type": "EXPENSE"}).Want(200).JSON()["id"].(string)
	account := w.CreateAccount(mum, "Bank")
	w.AddTransaction(mum, account, category, 10, nil).Want(200)
	response := w.Client(mum).Put(base+"/categories/"+category, M{"type": "INCOME"})
	if response.Detail() != "Verwendet von 1 Buchung; der Typ kann nicht mehr geändert werden" {
		t.Errorf("%s", response.Body)
	}
	w.AddTransaction(mum, account, category, 5, nil).Want(200)
	if response = w.Client(mum).Delete(base + "/categories/" + category); response.Detail() != "Verwendet von 2 Buchungen" {
		t.Errorf("%s", response.Body)
	}
}

func TestLanguageComesFromTheHub(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	language := func(want string) {
		t.Helper()
		if got := w.Client(mum).Get(base + "/me").Want(200).JSON()["language"]; got != want {
			t.Errorf("%v", got)
		}
	}
	language("en")
	w.SetLanguage(mum, "de")
	language("de")
	// Error messages too
	wantDetail(t, w.Client(mum).Get(accountsPath+"/nope/transactions"), 404, "Konto nicht gefunden")
}

func twoBanks(t *testing.T) (*apitest.World, apitest.Headers, apitest.Headers, string, string) {
	t.Helper()
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	return w, mum, dad, w.CreateAccount(mum, "Mum bank"), w.CreateAccount(dad, "Dad bank")
}

func TestParentsPrivateByDefault(t *testing.T) {
	w, mum, _, _, dadAccount := twoBanks(t)
	if got := accountNames(w, mum); !reflect.DeepEqual(got, []string{"Mum bank"}) {
		t.Errorf("%v", got)
	}
	w.Client(mum).Get(accountsPath + "/" + dadAccount + "/transactions").Want(403)
	// Still listed as family members (needed for splits and the share setting)
	ids := userIDs(w, mum)
	for _, name := range []string{"Admin", "mum", "dad"} {
		if ids[name] == "" {
			t.Errorf("no %s", name)
		}
	}
}

func TestParentReadsButDoesNotWriteChildAccount(t *testing.T) {
	w, mum, _, _, _ := twoBanks(t)
	teen := w.Register("teen", "CHILD").Headers
	teenAccount := w.CreateAccount(teen, "Teen bank")
	w.AddTransaction(mum, teenAccount, w.CategoryID("Groceries"), 5, nil).Want(403)
	w.Client(mum).Get(accountsPath + "/" + teenAccount + "/transactions").Want(200)
}

func TestTypeChangeOnlyWhenUnused(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	gift := w.CategoryID("Gift")
	update := func(kind string) *apitest.Response {
		return w.Client(mum).Put(base+"/categories/"+gift, M{"type": kind})
	}
	update("EXPENSE").Want(200)
	account := w.CreateAccount(mum, "Bank")
	w.AddTransaction(mum, account, gift, 5, nil).Want(200)
	wantDetail(t, update("INCOME"), 400, "Used by 1 transaction; its type can't change")
}

func TestUsage(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	book(w, mum, account, "Clothing", 5)
	usage := w.Client(mum).Get(base + "/categories/usage").Want(200).JSON()
	want := M{"transactions": 1.0, "budgets": 0.0, "planned_costs": 0.0, "import_rules": 0.0, "article_rules": 0.0,
		"items": 0.0}
	if !reflect.DeepEqual(usage[w.CategoryID("Clothing")], want) {
		t.Errorf("%v", usage[w.CategoryID("Clothing")])
	}
	if _, found := usage[w.CategoryID("Healthcare")]; found {
		t.Error("unused category listed")
	}
}

func attachmentIDsOf(booking map[string]any) []string { return idsOf(sub(booking, "attachments")) }

func TestStoreAndFetchAPhoto(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	account := w.CreateAccount(mum, "Bank")
	tx := book(w, mum, account, "Groceries", 12.5)["id"].(string)
	id := stored(w, mum, tx, "beleg.png", apitest.PNG)
	listed := listedTx(w, mum, account, "")
	if got := attachmentIDsOf(listed[0]); !reflect.DeepEqual(got, []string{id}) {
		t.Errorf("%v", got)
	}
}

func TestPendingAttachmentIsLinkedWhenBooking(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	id := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	got := book(w, mum, account, "Groceries", 5, M{"attachment_ids": []string{id}})
	if !reflect.DeepEqual(attachmentIDsOf(got), []string{id}) {
		t.Errorf("%v", got)
	}
}

func TestSomeoneElsesPendingAttachmentIsRefused(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	dad := w.Register("dad", "PARENT").Headers
	id := w.Client(dad).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()["id"].(string)
	wantDetail(t, w.AddTransaction(mum, account, w.CategoryID("Groceries"), 5, M{"attachment_ids": []string{id}}), 400,
		"Attachment not found")
	if count(w, "transactions") != 0 {
		t.Error("booked")
	}
}

func TestDeletingTheBookingDeletesTheFile(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	tx := book(w, mum, account, "Groceries", 12.5)["id"].(string)
	id := stored(w, mum, tx, "beleg.png", apitest.PNG)
	answer := deleteTx(w, mum, tx).Want(200).JSON()
	// The answer shows the booking as it was
	if !reflect.DeepEqual(attachmentIDsOf(answer), []string{id}) || answer["state"] != nil {
		t.Errorf("%v", answer)
	}
	if entries, err := os.ReadDir(w.Settings.AttachmentsDir); err != nil || len(entries) != 0 {
		t.Errorf("%v %v", entries, err)
	}
}

func TestUploadAPendingAttachmentForANewBooking(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	response := w.Client(mum).Upload(attachmentsPath, "beleg.png", apitest.PNG).Want(200).JSON()
	id := response["id"].(string)
	if response["content_type"] != "image/png" {
		t.Errorf("%v", response)
	}
	booked := book(w, mum, account, "Groceries", 5, M{"attachment_ids": []string{id}})
	if !reflect.DeepEqual(attachmentIDsOf(booked), []string{id}) {
		t.Errorf("%v", booked)
	}
	wantFiles(w, id)
}

func TestReceiptFormBookingSuggests(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	groceries := w.CategoryID("Groceries")
	receiptOf(w, mum, account, []M{item("Brot", 3.5, groceries), item("Rabatt", -1.0, groceries)}).Want(200)
	// The discount line proposes nothing
	found := w.Client(mum).Get(base + "/article-rules/suggestions").Want(200).List()
	if len(found) != 1 || found[0]["name"] != "Brot" || found[0]["category"] != "Groceries" {
		t.Errorf("%v", found)
	}
	if rules := w.Client(mum).Get(base + "/article-rules").Want(200).List(); len(rules) != 0 {
		t.Errorf("%v", rules)
	}
}

func TestEditingAReceiptUpdatesItsSuggestion(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	booking := receiptOf(w, mum, account, []M{item("Zahnpasta", 6.95, w.CategoryID("Groceries"))}).Want(200).JSON()
	putTx(w, mum, booking["id"], M{"items": []M{item("Zahnpasta", 6.95, w.CategoryID("Healthcare"))}}).Want(200)
	found := w.Client(mum).Get(base + "/article-rules/suggestions").Want(200).List()
	if len(found) != 1 || found[0]["name"] != "Zahnpasta" || found[0]["category"] != "Healthcare" {
		t.Errorf("%v", found)
	}
}

// Python fails on two lines of one article in two of four orders; here the booking goes through in all.
func TestBookingTwoLinesOfOneArticle(t *testing.T) {
	for _, waiting := range []bool{false, true} {
		for _, ruleFirst := range []bool{false, true} {
			w, mum, account := mumWithAccount(t)
			groceries, clothing := w.CategoryID("Groceries"), w.CategoryID("Clothing")
			w.Client(mum).Post(base+"/article-rules", M{"name": "Brot", "category_id": groceries}).Want(200)
			if waiting {
				receiptOf(w, mum, account, []M{item("Brot", 1, clothing)}).Want(200)
			}
			lines := []M{item("Brot", 1, clothing), item("Brot", 2, groceries)}
			if ruleFirst {
				slices.Reverse(lines)
			}
			booking := receiptOf(w, mum, account, lines).Want(200).JSON()
			if len(sub(booking, "items")) != 2 || booking["amount"] != -3.0 {
				t.Errorf("waiting %v, rule first %v: %v", waiting, ruleFirst, booking)
			}
		}
	}
}

func TestDeletingABookingDeletesItsItemsTagsAndAttachmentRows(t *testing.T) {
	w, mum, account := mumWithAccount(t)
	velo, garden := newTag(w, mum, "Velo"), newTag(w, mum, "Garten")
	groceries := w.CategoryID("Groceries")
	booking := receiptOf(w, mum, account, []M{
		item("Brot", 3, groceries, M{"tag_ids": []string{velo, garden}}), item("Milch", 2, groceries),
	}).Want(200).JSON()["id"].(string)
	stored(w, mum, booking, "beleg.png", apitest.PNG)
	counts := func() []int {
		return []int{count(w, "transaction_items"), count(w, "transaction_item_tags"), count(w, "attachments"), count(w, "tags")}
	}
	if got := counts(); !reflect.DeepEqual(got, []int{2, 2, 1, 2}) {
		t.Errorf("%v", got)
	}
	answer := deleteTx(w, mum, booking).Want(200).JSON()
	// The answer has the items with their tags, in the tags' order by name
	if got := sub(answer, "items")[0]["tag_ids"]; !reflect.DeepEqual(got, []any{garden, velo}) {
		t.Errorf("%v", got)
	}
	// The tags themselves stay
	if got := counts(); !reflect.DeepEqual(got, []int{0, 0, 0, 2}) {
		t.Errorf("%v", got)
	}
}
