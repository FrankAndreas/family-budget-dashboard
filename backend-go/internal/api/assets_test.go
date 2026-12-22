package api_test

// tests/test_assets.py: replacement planning, inventory notes and total cost of ownership.

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const assetsPath = base + "/assets"

type assetParents struct {
	commonParents
	split, mumAccount string
}

func newAssetParents(t *testing.T) assetParents {
	t.Helper()
	p := twoCommonParents(t)
	p.w.Clock.Set(time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC))
	split := p.w.CreateSplit(p.mum, "Equal", p.halves(50)).Want(200).JSON()["id"].(string)
	return assetParents{p, split, p.w.CreateAccount(p.mum, "Mum bank")}
}

func assetBody(fields ...M) M {
	body := M{"name": "Car", "price": 24000, "purchase_date": "2022-10-14", "lifespan_years": 8}
	for _, more := range fields {
		for k, v := range more {
			body[k] = v
		}
	}
	return body
}

func addAsset(w *apitest.World, headers apitest.Headers, fields ...M) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(assetsPath, assetBody(fields...))
}

// removeMember deletes the person's data, once the family hub no longer lists them; items are the decisions (nil: no
// body).
func removeMember(w *apitest.World, headers apitest.Headers, id string, items []M) *apitest.Response {
	w.T.Helper()
	w.RemoveIDFromHub(id)
	var body any
	if items != nil {
		body = M{"items": items}
	}
	return w.Client(headers).Do("DELETE", base+"/users/"+id, body)
}

func namesOf(list []map[string]any) []string {
	out := []string{}
	for _, x := range list {
		out = append(out, x["name"].(string))
	}
	return out
}

func wantValues(t testing.TB, got map[string]any, want M) {
	t.Helper()
	for key, value := range want {
		if !reflect.DeepEqual(got[key], value) {
			t.Errorf("%s is %#v, want %#v", key, got[key], value)
		}
	}
}

func TestCommonAssetWithFollowUpCosts(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	car := addAsset(w, p.mum, M{"split_id": p.split, "notes": "Warranty until 2027"}).Want(200).JSON()
	wantValues(t, car, M{"monthly_set_aside": 250.0, "age_years": 4.0, "replacement_due": "2030-10-14", "is_due": false})
	w.AddTransaction(p.mum, p.mumAccount, w.CategoryID("Transportation"), 600, M{"asset_id": car["id"]}).Want(200)
	detail := w.Client(p.dad).Get(assetsPath + "/" + car["id"].(string)).Want(200).JSON()
	wantValues(t, detail, M{"total_cost": 24600.0, "cost_per_year": 6150.0})
	if expenses := sub(detail, "expenses"); len(expenses) != 1 || expenses[0]["amount"] != -600.0 {
		t.Errorf("%v", expenses)
	}
	// Dad sees the linked expense on the asset, not Mum's account
	w.Client(p.dad).Get(base + "/accounts/" + p.mumAccount + "/transactions").Want(403)
}

func TestAssetInMonthlyOverview(t *testing.T) {
	p := newAssetParents(t)
	addAsset(p.w, p.mum, M{"split_id": p.split}).Want(200)
	addAsset(p.w, p.mum, M{"name": "Bike", "price": 3000, "lifespan_years": 5, "owner_id": p.mumID}).Want(200)
	overview := p.w.Client(p.dad).Get(base + "/common/overview").Want(200).JSON()
	if got := namesOf(sub(overview, "items")); !slices.Equal(got, []string{"Car"}) {
		t.Errorf("%v", got)
	}
	wantValues(t, overview, M{"totals": map[string]any{p.mumID: 125.0, p.dadID: 125.0}})
}

func TestPersonalAssetVisibilityAndValidation(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	bike := addAsset(w, p.mum, M{"name": "Bike", "owner_id": p.mumID}).Want(200).JSON()
	if got := w.Client(p.dad).Get(assetsPath).Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	w.Client(p.dad).Get(assetsPath + "/" + bike["id"].(string)).Want(404)
	addAsset(w, p.mum, M{"lifespan_years": 0, "owner_id": p.mumID}).Want(422)
	addAsset(w, p.mum).Want(400)
	// Linking to an investment you can't see is refused
	dadAccount := w.CreateAccount(p.dad, "Dad bank")
	w.AddTransaction(p.dad, dadAccount, w.CategoryID("Transportation"), 10, M{"asset_id": bike["id"]}).Want(400)
}

func TestChildOwnsAnAsset(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	teen := w.Register("teen", "CHILD").Headers
	teenID := w.UserID(p.mum, "teen")
	// Parents only view an allowance child's money by default
	addAsset(w, p.mum, M{"name": "MTB", "owner_id": teenID}).Want(403)
	share(w, teen, p.mumID, "EDIT").Want(200)
	addAsset(w, p.mum, M{"name": "MTB", "owner_id": teenID}).Want(200)
	if got := namesOf(w.Client(p.dad).Get(assetsPath).Want(200).List()); !slices.Equal(got, []string{"MTB"}) {
		t.Errorf("%v", got)
	}
}

func TestDeletingAssetKeepsExpenses(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	car := addAsset(w, p.mum, M{"split_id": p.split}).Want(200).JSON()
	expense := w.AddTransaction(p.mum, p.mumAccount, w.CategoryID("Transportation"), 80, M{"asset_id": car["id"]}).
		Want(200).JSON()
	w.Client(p.mum).Delete(splits + "/" + p.split).Want(409)
	w.Client(p.dad).Delete(assetsPath + "/" + car["id"].(string)).Want(200)
	kept := listedTx(w, p.mum, p.mumAccount, "")
	if len(kept) != 1 || kept[0]["id"] != expense["id"] || kept[0]["asset_id"] != nil {
		t.Errorf("%v", kept)
	}
}

func TestRemovingAMemberDecidesWhereItemsGo(t *testing.T) {
	p := newAssetParents(t)
	w, mum, dad := p.w, p.mum, p.dad
	bike := addAsset(w, dad, M{"name": "Bike", "owner_id": p.dadID}).Want(200).JSON()["id"].(string)
	tv := addAsset(w, dad, M{"name": "TV", "owner_id": p.dadID}).Want(200).JSON()["id"].(string)
	phone := w.Client(dad).Post(plannedPath, M{
		"name": "Phone", "category_id": w.CategoryID("Utilities"), "amount": 300, "frequency": "YEARLY", "due_month": 3,
		"owner_id": p.dadID,
	}).Want(200).JSON()["id"].(string)
	dadAccount := w.CreateAccount(dad, "Dad bank")
	w.AddTransaction(dad, dadAccount, w.CategoryID("Groceries"), 40, M{"split_id": p.split}).Want(200)
	w.AddTransaction(dad, dadAccount, w.CategoryID("Transportation"), 70, M{"asset_id": bike}).Want(200)
	w.Client(mum).Post(base+"/settlements", M{
		"from_user_id": p.mumID, "to_user_id": p.dadID, "amount": 20, "from_account_id": p.mumAccount,
		"to_account_id": dadAccount,
	}).Want(200)
	share(w, dad, p.mumID, "EDIT").Want(200)

	// The form lists their items, and removing them without a decision is refused
	listedItems := w.Client(mum).Get(base + "/users/" + p.dadID + "/items").Want(200).List()
	if got := sorted(namesOf(listedItems)); !slices.Equal(got, []string{"Bike", "Phone", "TV"}) {
		t.Errorf("%v", got)
	}
	refused := removeMember(w, mum, p.dadID, nil).Want(409)
	if items := refused.Detail().(map[string]any)["items"].([]any); len(items) != 3 {
		t.Errorf("%s", refused.Body)
	}
	decisions := []M{
		{"kind": "asset", "id": bike, "to": "owner:" + p.mumID},
		{"kind": "asset", "id": tv, "to": "delete"},
		{"kind": "planned", "id": phone, "to": "split:" + p.split},
	}
	// Not to the member being removed; nothing changes when a decision is invalid
	bad := []M{decisions[0], decisions[1], {"kind": "planned", "id": phone, "to": "owner:" + p.dadID}}
	removeMember(w, mum, p.dadID, bad).Want(400)
	if got := w.Client(mum).Get(base + "/users/" + p.dadID + "/items").Want(200).List(); len(got) != 3 {
		t.Errorf("%v", got)
	}
	removeMember(w, mum, p.dadID, decisions).Want(200)

	assets := w.Client(mum).Get(assetsPath).Want(200).List()
	if len(assets) != 1 || assets[0]["name"] != "Bike" || assets[0]["owner_id"] != p.mumID {
		t.Errorf("%v", assets)
	}
	bills := w.Client(mum).Get(plannedPath).Want(200).List()
	if len(bills) != 1 || bills[0]["name"] != "Phone" || bills[0]["split_id"] != p.split {
		t.Errorf("%v", bills)
	}
	for _, path := range []string{"/common/balance", "/common/expenses", "/common/overview", "/settlements", "/splits"} {
		w.Client(mum).Get(base + path).Want(200)
	}
	if got := w.Client(mum).Get(base + "/settlements").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	// The split no longer names the removed parent
	shares := w.Client(mum).Get(splits).Want(200).List()[0]["shares"]
	if !reflect.DeepEqual(shares, map[string]any{p.mumID: 50.0}) {
		t.Errorf("%v", shares)
	}
}

func TestRemovingMemberWithoutItems(t *testing.T) {
	p := newAssetParents(t)
	timmy := p.w.AddMember("timmy", p.mum)
	if got := p.w.Client(p.mum).Get(base + "/users/" + timmy + "/items").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	removeMember(p.w, p.mum, timmy, nil).Want(200)
}

func TestAssetTag(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	mobility := newTag(w, p.mum, "Mobilität")
	car := addAsset(w, p.mum, M{"split_id": p.split, "tag_ids": []string{mobility}}).Want(200).JSON()
	wantValues(t, car, M{"tag_ids": []any{mobility}})
	addAsset(w, p.mum, M{"split_id": p.split, "tag_ids": []string{"nope"}}).Want(400)
	// Deleting the tag moves the investment to "no tag"
	w.Client(p.mum).Delete(tags + "/" + mobility).Want(200)
	got := w.Client(p.mum).Get(assetsPath + "/" + car["id"].(string)).Want(200).JSON()
	wantValues(t, got, M{"tag_ids": []any{}})
}

func archive(w *apitest.World, headers apitest.Headers, id any, on ...string) *apitest.Response {
	w.T.Helper()
	day := "2026-10-01"
	if len(on) > 0 {
		day = on[0]
	}
	return w.Client(headers).Post(assetsPath+"/"+id.(string)+"/archive", M{"archived_on": day})
}

func TestArchivedAssetLeavesTheTotals(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	car := addAsset(w, p.mum, M{"split_id": p.split}).Want(200).JSON()
	transport := w.CategoryID("Transportation")
	linked := w.AddTransaction(p.mum, p.mumAccount, transport, 600, M{"asset_id": car["id"]}).Want(200).JSON()
	archived := archive(w, p.mum, car["id"]).Want(200).JSON()
	wantValues(t, archived, M{"archived_on": "2026-10-01", "monthly_set_aside": 0.0, "shares": map[string]any{},
		"is_due": false,
		// Frozen at the archive date: 2022-10-14 → 2026-10-01 is 4.0 years
		"age_years": 4.0, "total_cost": 24600.0})
	overview := w.Client(p.dad).Get(base + "/common/overview").Want(200).JSON()
	wantValues(t, overview, M{"items": []any{}, "totals": map[string]any{}})

	// No new links, but the booking that is linked keeps it when edited
	w.AddTransaction(p.mum, p.mumAccount, transport, 5, M{"asset_id": car["id"]}).Want(400)
	edit := putTx(w, p.mum, linked["id"], M{"description": "Service", "asset_id": car["id"]}).Want(200).JSON()
	wantValues(t, edit, M{"asset_id": car["id"]})

	restored := w.Client(p.mum).Delete(assetsPath + "/" + car["id"].(string) + "/archive").Want(200).JSON()
	wantValues(t, restored, M{"archived_on": nil, "monthly_set_aside": 250.0})
}

func TestArchiveChecks(t *testing.T) {
	p := newAssetParents(t)
	w := p.w
	bike := addAsset(w, p.mum, M{"name": "Bike", "owner_id": p.mumID}).Want(200).JSON()["id"].(string)
	archive(w, p.dad, bike).Want(404)
	archive(w, p.mum, bike, "2022-10-13").Want(400)
	archive(w, p.mum, bike, "2026-10-15").Want(400)
	// Editing an archived investment keeps it archived
	archive(w, p.mum, bike).Want(200)
	body := assetBody(M{"name": "E-Bike", "owner_id": p.mumID})
	edited := w.Client(p.mum).Put(assetsPath+"/"+bike, body).Want(200).JSON()
	wantValues(t, edited, M{"archived_on": "2026-10-01"})
}

func lease(more ...M) M {
	out := M{
		"name": "Leasingauto", "kind": "LEASE", "price": 5000, "purchase_date": "2025-03-01", "lifespan_years": 10,
		"lease_rate": 390, "lease_months": 48, "lease_final": 12000,
	}
	for _, m := range more {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func TestLeaseDuringTheTerm(t *testing.T) {
	p := newAssetParents(t)
	car := addAsset(p.w, p.mum, M{"split_id": p.split}, lease()).Want(200).JSON()
	// The buy-out is saved up over the term, on top of the rate
	wantValues(t, car, M{"monthly_set_aside": 250.0, "monthly_rate": 390.0, "monthly_load": 640.0,
		"lease_end": "2029-03-01", "replacement_due": "2035-03-01"})
	// The Common tab divides the whole monthly load
	overview := p.w.Client(p.dad).Get(base + "/common/overview").Want(200).JSON()
	if got := sub(overview, "items")[0]["monthly"]; got != 640.0 {
		t.Errorf("%v", got)
	}
	wantValues(t, overview, M{"totals": map[string]any{p.mumID: 320.0, p.dadID: 320.0}})
}

func TestLeaseAfterTheBuyOut(t *testing.T) {
	p := newAssetParents(t)
	car := addAsset(p.w, p.mum, M{"owner_id": p.mumID}, lease()).Want(200).JSON()
	p.w.Clock.Set(time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC))
	got := p.w.Client(p.mum).Get(assetsPath + "/" + car["id"].(string)).Want(200).JSON()
	// Down payment + 48 rates + buy-out = 35'720, set aside over the remaining 72 months for the next car
	wantValues(t, got, M{"monthly_set_aside": 496.11, "monthly_rate": 0.0, "monthly_load": 496.11})
}

func TestLeaseChecks(t *testing.T) {
	p := newAssetParents(t)
	w, mum := p.w, p.mum
	addAsset(w, mum, M{"owner_id": p.mumID}, lease(M{"lease_rate": nil})).Want(400)
	// The car must be kept longer than the lease runs
	addAsset(w, mum, M{"owner_id": p.mumID}, lease(M{"lifespan_years": 4})).Want(400)
	// A purchase has no lease fields in its output values
	bike := addAsset(w, mum, M{"name": "Bike", "owner_id": p.mumID}).Want(200).JSON()
	wantValues(t, bike, M{"kind": "PURCHASE", "lease_end": nil, "monthly_rate": 0.0, "monthly_load": 250.0})
}
