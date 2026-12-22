package api_test

// tests/test_inventory_view.py and test_inventory_links.py: what the household inventory reads from the budget (cents,
// people by hub id), and what the budget asks it. The inventory is always a fake, never a real one.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/inventory"
)

const (
	inventoryPath = base + "/inventory"
	linksPath     = inventoryPath + "/links"
	publicURL     = "https://inventar.example.test"
	invoice       = "%PDF-1.4\n%fake but starts like a PDF\n"
)

func hubID(w *apitest.World, name string) float64 {
	w.T.Helper()
	person, ok := w.Hub.Person(name)
	if !ok {
		w.T.Fatalf("no %s in the hub", name)
	}
	return float64(person.ID)
}

func inventoryReceipt(w *apitest.World, headers apitest.Headers, items []M, extra ...M) map[string]any {
	w.T.Helper()
	body := M{"account_id": w.CreateAccount(headers, "Bank"), "items": items}
	for _, more := range extra {
		for k, v := range more {
			body[k] = v
		}
	}
	return w.Client(headers).Post(base+"/transactions", body).Want(200).JSON()
}

func receiptLine(w *apitest.World, name string, amount float64, extra ...M) M {
	w.T.Helper()
	out := M{"name": name, "amount": amount, "category_id": w.CategoryID("Clothing")}
	for _, more := range extra {
		for k, v := range more {
			out[k] = v
		}
	}
	return out
}

func readBooking(w *apitest.World, headers apitest.Headers, id any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Get(inventoryPath + "/transactions/" + id.(string))
}

func TestBookingWithItemsForInventory(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Register("kid", "CHILD")
	kid := w.UserID(mum, "kid")
	booking := inventoryReceipt(w, mum, []M{receiptLine(w, "Velo", 899, M{"person_id": kid}), receiptLine(w, "Rabatt", -50)},
		M{"description": "Velo Shop", "date": "2026-07-01T23:30:00Z"})
	body := readBooking(w, mum, booking["id"]).Want(200).JSON()
	// 23:30 UTC is already the next day in Zurich
	wantValues(t, body, M{"amount_cents": 84900.0, "text": "Velo Shop", "date": "2026-07-02",
		"account_owner_hub_id": hubID(w, "mum"), "member_hub_id": nil, "asset_id": nil})
	items := sub(body, "items")
	wantValues(t, items[0], M{"name": "Velo", "amount_cents": 89900.0, "person_hub_id": hubID(w, "kid")})
	wantValues(t, items[1], M{"amount_cents": -5000.0, "person_hub_id": nil})
}

func TestAttachmentsListedWithType(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	booking := inventoryReceipt(w, mum, []M{receiptLine(w, "Hose", 40)})
	stored := uploadTo(w, mum, booking["id"].(string), "quittung.pdf", []byte(invoice)).Want(200).JSON()
	body := readBooking(w, mum, booking["id"]).Want(200).JSON()
	wantValues(t, body, M{"attachments": []any{map[string]any{"id": stored["id"], "filename": "quittung.pdf",
		"content_type": "application/pdf"}}})
}

func TestOtherParentsPrivateBookingIs404(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	booking := inventoryReceipt(w, mum, []M{receiptLine(w, "Hose", 40)})
	wantDetail(t, readBooking(w, dad, booking["id"]), 404, "Transaction not found")
	readBooking(w, dad, "nope").Want(404)
}

func TestJugendlohnChildReadsOwnBooking(t *testing.T) {
	w := apitest.New(t)
	kid := w.Register("kid", "CHILD").Headers
	booking := inventoryReceipt(w, kid, []M{receiptLine(w, "Mütze", 20)})
	readBooking(w, kid, booking["id"]).Want(200)
}

func TestDependentChildRefused(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	w.AddMember("little")
	wantDetail(t, readBooking(w, apitest.Bearer(apitest.Token("little")), "x"), 403,
		"You can look at your costs here, nothing else.")
}

func makeAsset(w *apitest.World, headers apitest.Headers, extra ...M) map[string]any {
	w.T.Helper()
	body := M{"name": "Velo", "price": 899, "purchase_date": "2026-07-01", "lifespan_years": 8}
	for _, more := range extra {
		for k, v := range more {
			body[k] = v
		}
	}
	if _, common := body["split_id"]; !common {
		body["owner_id"] = w.UserID(headers, "mum")
	}
	return w.Client(headers).Post(assetsPath, body).Want(200).JSON()
}

func TestPurchaseBookingNamesItsAsset(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	asset := makeAsset(w, mum)
	account := w.CreateAccount(mum, "Bank")
	category := w.CategoryID("Transportation")
	purchase := w.AddTransaction(mum, account, category, 899, M{"asset_id": asset["id"], "asset_purchase": true}).
		Want(200).JSON()
	repair := w.AddTransaction(mum, account, category, 20, M{"asset_id": asset["id"]}).Want(200).JSON()
	wantValues(t, readBooking(w, mum, purchase["id"]).Want(200).JSON(), M{"asset_id": asset["id"]})
	wantValues(t, readBooking(w, mum, repair["id"]).Want(200).JSON(), M{"asset_id": nil})
}

func TestAssetForInventory(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	kid := w.Register("kid", "CHILD").Headers
	w.RemoveFromHub("Admin")
	split := w.CreateSplit(mum, "Equal", map[string]int{w.UserID(mum, "mum"): 50, w.UserID(mum, "dad"): 50}).
		Want(200).JSON()["id"]
	common := makeAsset(w, mum, M{"split_id": split})
	purchase := w.AddTransaction(mum, w.CreateAccount(mum, "Bank"), w.CategoryID("Transportation"), 899,
		M{"asset_id": common["id"], "asset_purchase": true, "date": "2026-07-01T10:00:00Z"}).Want(200).JSON()
	read := func(headers apitest.Headers, id any) *apitest.Response {
		return w.Client(headers).Get(inventoryPath + "/assets/" + id.(string))
	}
	want := map[string]any{"id": common["id"], "name": "Velo", "price_cents": 89900.0, "purchase_date": "2026-07-01",
		"owner_hub_id": nil, "common": true, "purchase_transaction_id": purchase["id"]}
	if got := read(dad, common["id"]).Want(200).JSON(); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	read(kid, common["id"]).Want(403)
	private := makeAsset(w, mum)
	wantValues(t, read(mum, private["id"]).Want(200).JSON(),
		M{"common": false, "purchase_transaction_id": nil, "owner_hub_id": hubID(w, "mum")})
	wantDetail(t, read(dad, private["id"]), 404, "Investment not found")
}

func TestSingleTransactionRead(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	booking := inventoryReceipt(w, mum, []M{receiptLine(w, "Hose", 40)})
	uploadTo(w, mum, booking["id"].(string), "q.pdf", []byte(invoice)).Want(200)
	path := base + "/transactions/" + booking["id"].(string)
	body := w.Client(mum).Get(path).Want(200).JSON()
	if body["id"] != booking["id"] || len(sub(body, "items")) != 1 || len(sub(body, "attachments")) != 1 {
		t.Errorf("%v", body)
	}
	if _, ok := body["state"]; !ok {
		t.Errorf("no state: %v", body)
	}
	w.Client(dad).Get(path).Want(404)
}

func TestOutsideRefused(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	readBooking(w, mum.With(apitest.Headers{"Cf-Connecting-Ip": "203.0.113.7"}), "x").Want(401)
}

// fakeInventory records each call and answers what a test sets (tests/fake_inventory.py).
type fakeInventory struct {
	calls  []*http.Request
	answer string
	status int
	err    error
}

func (f *fakeInventory) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls = append(f.calls, r)
	if f.err != nil {
		return nil, f.err
	}
	header := http.Header{"Content-Type": {"application/json"}}
	if f.status == 302 {
		header.Set("Location", "https://elsewhere.example.test/")
	}
	return &http.Response{StatusCode: f.status, Header: header, Body: io.NopCloser(strings.NewReader(f.answer))}, nil
}

func (f *fakeInventory) query(i int) map[string]string {
	out := map[string]string{}
	for name, values := range f.calls[i].URL.Query() {
		out[name] = values[0]
	}
	return out
}

func inventoryWorld(t *testing.T, url string) (*apitest.World, *fakeInventory) {
	t.Helper()
	fake := &fakeInventory{answer: `{"visible": [], "hidden": 0}`, status: 200}
	w := apitest.New(t, func(deps *api.Deps) {
		// A trailing slash is stripped
		deps.Settings.InventoryURL, deps.Settings.InventoryPublicURL = url, publicURL+"/"
		deps.InventoryTransport = fake
	})
	return w, fake
}

const inventoryURL = "http://inventory.test:8089"

func paid(w *apitest.World, headers apitest.Headers, extra M) map[string]any {
	w.T.Helper()
	account := w.CreateAccount(headers, "Bank")
	return w.AddTransaction(headers, account, w.CategoryID("Transportation"), 899, extra).Want(200).JSON()
}

func links(w *apitest.World, headers apitest.Headers, query string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Get(linksPath + query)
}

func TestLinksFromInventory(t *testing.T) {
	w, fake := inventoryWorld(t, inventoryURL)
	mum := w.Register("mum", "PARENT").Headers
	b := paid(w, mum, nil)
	id := b["id"].(string)
	fake.answer = `{"visible": [{"id": "x", "name": "Velo"}], "hidden": 1}`
	body := links(w, mum, "?transaction="+id).Want(200).JSON()
	want := map[string]any{"configured": true, "reachable": true, "hidden": 1.0,
		"visible":  []any{map[string]any{"id": "x", "name": "Velo", "url": publicURL + "/sachen/x"}},
		"new_url":  publicURL + "/neu?budget_transaction=" + id,
		"list_url": publicURL + "/sachen?budget_transaction=" + id}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("%v", body)
	}
	call := fake.calls[0]
	if !strings.HasPrefix(call.URL.String(), inventoryURL+"/api/budget-links?") ||
		call.Header.Get("Authorization") != "Bearer "+apitest.Token("mum") ||
		!reflect.DeepEqual(fake.query(0), map[string]string{"transaction": id}) {
		t.Errorf("%v %v", call.URL, call.Header)
	}
}

// Go only: the token of a cookie login goes to the inventory, as auth.request_token reads it in Python.
func TestLinksWithACookieLogin(t *testing.T) {
	w, fake := inventoryWorld(t, inventoryURL)
	mum := w.Register("mum", "PARENT").Headers
	b := paid(w, mum, nil)
	links(w, apitest.Cookie(apitest.Token("mum")), "?transaction="+b["id"].(string)).Want(200)
	if got := fake.calls[0].Header.Get("Authorization"); got != "Bearer "+apitest.Token("mum") {
		t.Errorf("%q", got)
	}
}

func TestPurchaseBookingSendsBothIDs(t *testing.T) {
	w, fake := inventoryWorld(t, inventoryURL)
	mum := w.Register("mum", "PARENT").Headers
	asset := makeAsset(w, mum)
	purchase := paid(w, mum, M{"asset_id": asset["id"], "asset_purchase": true})
	body := links(w, mum, "?transaction="+purchase["id"].(string)).Want(200).JSON()
	both := map[string]string{"transaction": purchase["id"].(string), "asset": asset["id"].(string)}
	if !reflect.DeepEqual(fake.query(0), both) {
		t.Errorf("%v", fake.query(0))
	}
	if !strings.HasSuffix(body["new_url"].(string), "/neu?budget_transaction="+both["transaction"]) {
		t.Errorf("%v", body["new_url"])
	}
	// The list finds the purchase under either id, as the count does
	list := publicURL + "/sachen?budget_transaction=" + both["transaction"] + "&budget_asset=" + both["asset"]
	wantValues(t, body, M{"list_url": list})
	// From the investment's side: the same two ids
	fromAsset := links(w, mum, "?asset="+both["asset"]).Want(200).JSON()
	if !reflect.DeepEqual(fake.query(1), both) {
		t.Errorf("%v", fake.query(1))
	}
	wantValues(t, fromAsset, M{"list_url": list})
}

func TestAssetWithoutPurchaseBooking(t *testing.T) {
	w, fake := inventoryWorld(t, inventoryURL)
	mum := w.Register("mum", "PARENT").Headers
	asset := makeAsset(w, mum)["id"].(string)
	body := links(w, mum, "?asset="+asset).Want(200).JSON()
	if !reflect.DeepEqual(fake.query(0), map[string]string{"asset": asset}) {
		t.Errorf("%v", fake.query(0))
	}
	wantValues(t, body, M{"new_url": publicURL + "/neu?budget_asset=" + asset})
}

func TestNotConfigured(t *testing.T) {
	w, fake := inventoryWorld(t, "")
	mum := w.Register("mum", "PARENT").Headers
	b := paid(w, mum, nil)
	body := links(w, mum, "?transaction="+b["id"].(string)).Want(200).JSON()
	want := map[string]any{"configured": false, "reachable": false, "new_url": nil, "list_url": nil, "visible": []any{},
		"hidden": 0.0}
	if !reflect.DeepEqual(body, want) || len(fake.calls) != 0 {
		t.Errorf("%v", body)
	}
}

// logged collects what the default logger writes for the rest of the test.
func logged(t *testing.T) *bytes.Buffer {
	t.Helper()
	out, old := &bytes.Buffer{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return out
}

func TestInventoryDownIsNotAnError(t *testing.T) {
	cases := []struct {
		name, answer, logged string
		status               int
		err                  error
	}{
		{name: "raises", err: errors.New("no route to SECRET-HOST"), logged: "connection"},
		{name: "refuses", status: 401, logged: "401"},
		{name: "5xx", status: 502, logged: "502"},
		{name: "redirect", status: 302, logged: "302"},
		{name: "garbage", status: 200, answer: `["not", "a", "dict"]`, logged: "garbage"},
		{name: "not JSON", status: 200, answer: "SECRET-BODY", logged: "garbage"},
		{name: "no count", status: 200, answer: `{"visible": []}`, logged: "garbage"},
		{name: "no list", status: 200, answer: `{"hidden": 1}`, logged: "garbage"},
		{name: "a thing without a name", status: 200, answer: `{"visible": [{"id": 1}], "hidden": 0}`, logged: "garbage"},
		{name: "too large", status: 200, answer: `{"visible": [], "hidden": 0}` + strings.Repeat(" ", 1<<20), logged: "too large"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, fake := inventoryWorld(t, inventoryURL)
			fake.answer, fake.status, fake.err = c.answer, c.status, c.err
			mum := w.Register("mum", "PARENT").Headers
			b := paid(w, mum, nil)
			log := logged(t)
			body := links(w, mum, "?transaction="+b["id"].(string)).Want(200).JSON()
			want := map[string]any{"configured": true, "reachable": false, "list_url": nil, "visible": []any{}, "hidden": 0.0,
				"new_url": publicURL + "/neu?budget_transaction=" + b["id"].(string)}
			if !reflect.DeepEqual(body, want) || len(fake.calls) != 1 {
				t.Errorf("%v, %d calls", body, len(fake.calls))
			}
			if !strings.Contains(log.String(), "could not be asked for links: "+c.logged) {
				t.Errorf("log %q", log)
			}
			for _, secret := range []string{apitest.Token("mum"), "inventory.test", "SECRET", b["id"].(string)} {
				if strings.Contains(log.String(), secret) {
					t.Errorf("the log has %q: %s", secret, log)
				}
			}
		})
	}
}

func TestOtherParentsBooking404AndInventoryNotAsked(t *testing.T) {
	w, fake := inventoryWorld(t, inventoryURL)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	b := paid(w, mum, nil)
	wantDetail(t, links(w, dad, "?transaction="+b["id"].(string)), 404, "Transaction not found")
	wantDetail(t, links(w, dad, "?asset="+makeAsset(w, mum)["id"].(string)), 404, "Investment not found")
	if len(fake.calls) != 0 {
		t.Errorf("%v", fake.calls)
	}
}

func TestOneIDIsNeeded(t *testing.T) {
	w, fake := inventoryWorld(t, inventoryURL)
	mum := w.Register("mum", "PARENT").Headers
	links(w, mum, "").Want(422)
	links(w, mum, "?transaction=a&asset=b").Want(422)
	// Sent but empty is sent, as in Python
	links(w, mum, "?transaction=&asset=").Want(422)
	links(w, mum, "?transaction=").Want(404)
	if len(fake.calls) != 0 {
		t.Errorf("%v", fake.calls)
	}
}

// Two purchase bookings of one asset: preview and create must agree, so the oldest one wins.
func TestPurchaseBookingPickedByDateThenID(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	asset := makeAsset(w, mum)
	later := paid(w, mum, M{"asset_id": asset["id"], "asset_purchase": true})
	earlier := paid(w, mum, M{"asset_id": asset["id"], "asset_purchase": true})
	// A second purchase unmarks the first, so both are marked by hand
	w.Exec("UPDATE transactions SET asset_purchase = 1, date = '2026-07-20 12:00:00.000000' WHERE id = ?", later["id"])
	w.Exec("UPDATE transactions SET asset_purchase = 1, date = '2026-07-03 12:00:00.000000' WHERE id = ?", earlier["id"])
	got := w.Client(mum).Get(inventoryPath + "/assets/" + asset["id"].(string)).Want(200).JSON()
	wantValues(t, got, M{"purchase_transaction_id": earlier["id"]})
}

// A 3xx is an unavailable inventory, and the token is not sent on to the redirect's target.
func TestClientDoesNotFollowRedirects(t *testing.T) {
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path+" "+r.Header.Get("Authorization"))
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer server.Close()
	_, err := inventory.Client{URL: server.URL}.Links(t.Context(), "tok-secret", "t1", "")
	if unavailable := inventory.Unavailable(""); !errors.As(err, &unavailable) || unavailable != "302" {
		t.Errorf("%v", err)
	}
	if !slices.Equal(seen, []string{"/api/budget-links Bearer tok-secret"}) {
		t.Errorf("%q", seen)
	}
}

// Go only: an id or name that is a text or a number is taken as Python's str() takes it, a "hidden" that is a number or
// a number's text as int() takes it. Not so for true and null (Python: 1, "True", "None"): a hidden true is no usable
// answer here, and an id null or true is "null" or "true". The inventory sends neither.
func TestClientReadsTheAnswer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "transaction=a%20b%2Fc&asset=%C3%BC%2B" {
			http.Error(w, "unexpected query "+r.URL.RawQuery, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(M{"visible": []M{{"id": 7, "name": "Velo", "more": 1}}, "hidden": "3"})
	}))
	defer server.Close()
	got, err := inventory.Client{URL: server.URL + "/"}.Links(t.Context(), "t", "a b/c", "ü+")
	want := inventory.Answer{Visible: []inventory.Thing{{ID: "7", Name: "Velo"}}, Hidden: 3}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
}

// hanging is an inventory that answers nothing until the request is given up, and says when it was asked and how long
// the request may take.
type hanging struct{ asked chan time.Duration }

func (h hanging) RoundTrip(r *http.Request) (*http.Response, error) {
	var limit time.Duration
	if deadline, ok := r.Context().Deadline(); ok {
		limit = time.Until(deadline)
	}
	h.asked <- limit
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// Go only: as Python, the inventory is given 5 seconds.
func TestClientGivesTheInventoryFiveSeconds(t *testing.T) {
	stuck := hanging{make(chan time.Duration, 1)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := inventory.Client{URL: inventoryURL, Transport: stuck}.Links(ctx, "t", "t1", "")
		done <- err
	}()
	if limit := <-stuck.asked; limit < 4*time.Second || limit > 5*time.Second {
		t.Errorf("the request may take %v, want 5s", limit)
	}
	cancel()
	<-done
}

// Go only: an inventory that hangs is given up after the limit, and the app answers others meanwhile.
func TestAHangingInventoryStopsNobody(t *testing.T) {
	stuck := hanging{make(chan time.Duration, 1)}
	w := apitest.New(t, func(deps *api.Deps) {
		deps.Settings.InventoryURL, deps.Settings.InventoryPublicURL = inventoryURL, inventoryURL
		deps.InventoryTransport, deps.InventoryTimeout = stuck, time.Second
	})
	mum := w.Register("mum", "PARENT").Headers
	booking := paid(w, mum, M{})
	done := make(chan *apitest.Response, 1)
	start := time.Now()
	go func() { done <- links(w, mum, "?transaction="+booking["id"].(string)) }()
	<-stuck.asked
	other := time.Now()
	w.Client(mum).Get(apitest.Base + "/accounts").Want(200)
	paid(w, mum, M{})
	if waited := time.Since(other); waited > 500*time.Millisecond {
		t.Errorf("other requests waited %v", waited)
	}
	select {
	case answer := <-done:
		t.Fatalf("answered before the inventory was given up: %s", answer.Body)
	default:
	}
	select {
	case answer := <-done:
		answer.Want(200)
		if took := time.Since(start); took < time.Second || took > 4*time.Second {
			t.Errorf("given up after %v, want 1s", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("never given up")
	}
}
