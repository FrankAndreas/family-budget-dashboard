package api_test

// tests/test_wishes.py: each owner's list in its own order, and the parents' family plan with a running total.

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const (
	wishesPath = base + "/wishes"
	planPath   = wishesPath + "/family-plan"
)

type wishFamily struct {
	w            *apitest.World
	mum, dad     apitest.Headers
	mumID, dadID string
	split        string
}

func newWishFamily(t *testing.T) wishFamily {
	t.Helper()
	w := apitest.New(t)
	f := wishFamily{w: w, mum: w.Register("mum", "PARENT").Headers, dad: w.Register("dad", "PARENT").Headers}
	w.RemoveFromHub("Admin")
	f.mumID, f.dadID = w.UserID(f.mum, "mum"), w.UserID(f.mum, "dad")
	f.split = w.CreateSplit(f.mum, "Half", map[string]int{f.mumID: 50, f.dadID: 50}).Want(200).JSON()["id"].(string)
	return f
}

// add posts a wish; owner and split "" are sent as null.
func (f wishFamily) add(headers apitest.Headers, name, owner, split string, fields ...M) *apitest.Response {
	f.w.T.Helper()
	body := M{"name": name, "owner_id": nil, "split_id": nil}
	if owner != "" {
		body["owner_id"] = owner
	}
	if split != "" {
		body["split_id"] = split
	}
	for _, more := range fields {
		for k, v := range more {
			body[k] = v
		}
	}
	return f.w.Client(headers).Post(wishesPath, body)
}

func (f wishFamily) wish(headers apitest.Headers, name, owner, split string, fields ...M) map[string]any {
	f.w.T.Helper()
	return f.add(headers, name, owner, split, fields...).Want(200).JSON()
}

func (f wishFamily) list(headers apitest.Headers) []map[string]any {
	f.w.T.Helper()
	return f.w.Client(headers).Get(wishesPath).Want(200).List()
}

func (f wishFamily) names(headers apitest.Headers) []string {
	f.w.T.Helper()
	return namesOf(f.list(headers))
}

func (f wishFamily) wantNames(headers apitest.Headers, want ...string) {
	f.w.T.Helper()
	if got := f.names(headers); !slices.Equal(got, append([]string{}, want...)) {
		f.w.T.Errorf("%v, want %v", got, want)
	}
}

func wishAt(w map[string]any) string { return wishesPath + "/" + w["id"].(string) }

func (f wishFamily) move(headers apitest.Headers, w map[string]any, direction string, list ...string) *apitest.Response {
	f.w.T.Helper()
	which := "own"
	if len(list) > 0 {
		which = list[0]
	}
	return f.w.Client(headers).Post(wishAt(w)+"/move", M{"list": which, "direction": direction})
}

func (f wishFamily) pin(headers apitest.Headers, w map[string]any) *apitest.Response {
	f.w.T.Helper()
	return f.w.Client(headers).Post(wishAt(w)+"/family-plan", nil)
}

func (f wishFamily) plan(headers apitest.Headers) *apitest.Response {
	f.w.T.Helper()
	return f.w.Client(headers).Get(planPath)
}

func TestWishCreateEditDelete(t *testing.T) {
	f := newWishFamily(t)
	created := f.wish(f.mum, " Bike ", f.mumID, "", M{"estimate": 800})
	wantValues(t, created, M{"name": "Bike", "price": 800.0, "can_edit": true, "in_family_plan": false})
	body := M{"name": "E-bike", "owner_id": f.mumID, "estimate": 2500, "best_price": 2199.9, "best_shop": "Shop A",
		"best_url": "https://example.com/e-bike", "best_checked": "2026-10-01"}
	edited := f.w.Client(f.mum).Put(wishAt(created), body).Want(200).JSON()
	wantValues(t, edited, M{"price": 2199.9, "best_shop": "Shop A", "best_checked": "2026-10-01"})
	f.w.Client(f.mum).Delete(wishAt(created)).Want(200)
	f.wantNames(f.mum)
}

func TestWishPriceWithoutEstimate(t *testing.T) {
	f := newWishFamily(t)
	wantValues(t, f.wish(f.mum, "Something", f.mumID, ""), M{"price": nil})
}

func TestWishFieldValidation(t *testing.T) {
	f := newWishFamily(t)
	for _, fields := range []M{{"name": ""}, {"name": strings.Repeat("x", 121)}, {"estimate": -1}, {"best_price": -1},
		{"best_url": "ftp://example.com"}} {
		f.add(f.mum, "Bike", f.mumID, "", fields).Want(422)
	}
}

func TestWishOwnerOrSplit(t *testing.T) {
	f := newWishFamily(t)
	wantDetail(t, f.add(f.mum, "Sofa", f.mumID, f.split), 400, "Choose either an owner or a split")
	f.add(f.mum, "Sofa", "", "").Want(400)
	f.add(f.mum, "Sofa", "", "nope").Want(400)
}

func TestNewWishesAtTheEnd(t *testing.T) {
	f := newWishFamily(t)
	for _, name := range []string{"A", "B", "C"} {
		f.wish(f.mum, name, f.mumID, "")
	}
	f.wantNames(f.mum, "A", "B", "C")
}

func TestWishPrivateWithoutShare(t *testing.T) {
	f := newWishFamily(t)
	dads := f.wish(f.dad, "Drill", f.dadID, "")
	f.wantNames(f.mum)
	f.w.Client(f.mum).Delete(wishAt(dads)).Want(404)
	f.add(f.mum, "Drill", f.dadID, "").Want(403)
}

func TestWishViewShareSeesButCannotChange(t *testing.T) {
	f := newWishFamily(t)
	dads := f.wish(f.dad, "Drill", f.dadID, "")
	share(f.w, f.dad, f.mumID, "VIEW").Want(200)
	rows := f.list(f.mum)
	if len(rows) != 1 || rows[0]["name"] != "Drill" || rows[0]["can_edit"] != false {
		t.Errorf("%v", rows)
	}
	f.w.Client(f.mum).Put(wishAt(dads), M{"name": "Big drill", "owner_id": f.dadID}).Want(403)
	f.w.Client(f.mum).Delete(wishAt(dads)).Want(403)
}

func TestWishEditShareCanChange(t *testing.T) {
	f := newWishFamily(t)
	share(f.w, f.dad, f.mumID, "EDIT").Want(200)
	wantValues(t, f.wish(f.mum, "Drill", f.dadID, ""), M{"can_edit": true})
}

func (f wishFamily) kid() apitest.Headers {
	f.w.T.Helper()
	return f.w.Register("kid", "CHILD").Headers
}

func TestCommonWishForParentsOnly(t *testing.T) {
	f := newWishFamily(t)
	f.wish(f.mum, "Sofa", "", f.split)
	f.wantNames(f.dad, "Sofa")
	kid := f.kid()
	f.wantNames(kid)
	f.add(kid, "Sofa", "", f.split).Want(403)
}

func TestWishChildOwnList(t *testing.T) {
	f := newWishFamily(t)
	kid := f.kid()
	f.wish(kid, "Game", f.w.UserID(f.mum, "kid"), "")
	f.wish(f.mum, "Bike", f.mumID, "")
	f.wantNames(kid, "Game")
	// Parents see an allowance child's money unless the child turned privacy on
	if got := f.names(f.mum); !slices.Contains(got, "Game") {
		t.Errorf("%v", got)
	}
}

func (f wishFamily) three(fields ...M) (a, b, c map[string]any) {
	f.w.T.Helper()
	return f.wish(f.mum, "A", f.mumID, "", fields...), f.wish(f.mum, "B", f.mumID, "", fields...),
		f.wish(f.mum, "C", f.mumID, "", fields...)
}

func TestWishMoveUpAndDown(t *testing.T) {
	f := newWishFamily(t)
	a, _, c := f.three()
	f.move(f.mum, c, "up").Want(200)
	f.wantNames(f.mum, "A", "C", "B")
	f.move(f.mum, a, "down").Want(200)
	f.wantNames(f.mum, "C", "A", "B")
}

func TestWishTopAndBottomAreNoOps(t *testing.T) {
	f := newWishFamily(t)
	a, b := f.wish(f.mum, "A", f.mumID, ""), f.wish(f.mum, "B", f.mumID, "")
	f.move(f.mum, a, "up").Want(200)
	f.move(f.mum, b, "down").Want(200)
	f.wantNames(f.mum, "A", "B")
}

func positions(list []map[string]any) map[string]float64 {
	out := map[string]float64{}
	for _, w := range list {
		out[w["name"].(string)] = w["position"].(float64)
	}
	return out
}

func TestWishListsAreSeparate(t *testing.T) {
	f := newWishFamily(t)
	share(f.w, f.dad, f.mumID, "EDIT").Want(200)
	_, b, c := f.three()
	f.w.Client(f.mum).Delete(wishAt(b)).Want(200) // mum's list: A=1, C=3
	for _, name := range []string{"X", "Y"} {
		f.wish(f.mum, name, f.dadID, "") // dad's list: X=1, Y=2
	}
	f.move(f.mum, c, "up").Want(200) // swaps with A, not with dad's Y
	want := map[string]float64{"C": 1, "A": 3, "X": 1, "Y": 2}
	if got := positions(f.list(f.mum)); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestWishViewShareCannotMove(t *testing.T) {
	f := newWishFamily(t)
	dads := f.wish(f.dad, "Drill", f.dadID, "")
	share(f.w, f.dad, f.mumID, "VIEW").Want(200)
	f.move(f.mum, dads, "up").Want(403)
}

func TestWishOwnerChangeGoesToTheEnd(t *testing.T) {
	f := newWishFamily(t)
	share(f.w, f.dad, f.mumID, "EDIT").Want(200)
	f.wish(f.mum, "His", f.dadID, "")
	mine := f.wish(f.mum, "Mine", f.mumID, "")
	moved := f.w.Client(f.mum).Put(wishAt(mine), M{"name": "Mine", "owner_id": f.dadID}).Want(200).JSON()
	wantValues(t, moved, M{"position": 2.0})
}

func totals(rows []map[string]any) [][2]any {
	out := [][2]any{}
	for _, r := range rows {
		out = append(out, [2]any{r["name"], r["running_total"]})
	}
	return out
}

func TestFamilyPlanPinOrderAndRunningTotal(t *testing.T) {
	f := newWishFamily(t)
	a := f.wish(f.mum, "Bike", f.mumID, "", M{"estimate": 800})
	b := f.wish(f.mum, "Lamp", f.mumID, "", M{"estimate": 120, "best_price": 99.5})
	sofa := f.wish(f.mum, "Sofa", "", f.split, M{"estimate": 1500})
	wantValues(t, sofa, M{"in_family_plan": true})
	f.pin(f.mum, a).Want(200)
	f.pin(f.mum, b).Want(200)
	f.pin(f.mum, b).Want(200) // already in: no change
	// Dad doesn't see mum's personal wishes (no share), so he can't move them
	f.move(f.dad, b, "up", "family").Want(404)
	f.move(f.mum, b, "up", "family").Want(200)
	wantPairs(t, totals(f.plan(f.mum).Want(200).List()), [][2]any{{"Sofa", 1500.0}, {"Lamp", 1599.5}, {"Bike", 2399.5}})
	if got := namesOf(f.plan(f.dad).Want(200).List()); !slices.Equal(got, []string{"Sofa"}) {
		t.Errorf("%v", got)
	}
}

func TestFamilyPlanRemove(t *testing.T) {
	f := newWishFamily(t)
	a := f.wish(f.mum, "Bike", f.mumID, "")
	f.pin(f.mum, a).Want(200)
	f.w.Client(f.mum).Delete(wishAt(a) + "/family-plan").Want(200)
	if got := f.plan(f.mum).Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestCommonWishStaysInPlan(t *testing.T) {
	f := newWishFamily(t)
	sofa := f.wish(f.mum, "Sofa", "", f.split)
	wantDetail(t, f.w.Client(f.mum).Delete(wishAt(sofa)+"/family-plan"), 400, "Common wishes are always in the family plan")
}

func TestHiddenWishesKeepTheirPlace(t *testing.T) {
	// Dad pins his own wish without sharing it: mum doesn't see it, and her moves skip it
	f := newWishFamily(t)
	f.wish(f.mum, "First", "", f.split)
	hidden := f.wish(f.dad, "Hidden", f.dadID, "")
	f.pin(f.dad, hidden).Want(200)
	last := f.wish(f.mum, "Last", "", f.split)
	planned := func(headers apitest.Headers, want ...string) {
		t.Helper()
		if got := namesOf(f.plan(headers).Want(200).List()); !slices.Equal(got, want) {
			t.Errorf("%v, want %v", got, want)
		}
	}
	planned(f.mum, "First", "Last")
	f.move(f.mum, last, "up", "family").Want(200)
	planned(f.mum, "Last", "First")
	planned(f.dad, "Last", "Hidden", "First")
}

func TestViewShareParentMayReorderPlanNotPin(t *testing.T) {
	f := newWishFamily(t)
	dads := f.wish(f.dad, "Drill", f.dadID, "")
	share(f.w, f.dad, f.mumID, "VIEW").Want(200)
	f.pin(f.mum, dads).Want(403)
	f.pin(f.dad, dads).Want(200)
	f.wish(f.mum, "Sofa", "", f.split)
	f.move(f.mum, dads, "down", "family").Want(200)
}

func TestChildrenHaveNoPlan(t *testing.T) {
	f := newWishFamily(t)
	kid := f.kid()
	game := f.wish(kid, "Game", f.w.UserID(f.mum, "kid"), "")
	f.plan(kid).Want(403)
	f.pin(kid, game).Want(403)
}

func TestWishMoveNeedsPlan(t *testing.T) {
	f := newWishFamily(t)
	a := f.wish(f.mum, "Bike", f.mumID, "")
	wantDetail(t, f.move(f.mum, a, "up", "family"), 400, "Not in the family plan")
}

func TestBoughtLeavesListsAndComesBack(t *testing.T) {
	f := newWishFamily(t)
	_, b, c := f.three(M{"estimate": 10})
	f.pin(f.mum, b).Want(200)
	bought := f.w.Client(f.mum).Post(wishAt(b)+"/bought", M{"bought_on": "2026-10-10"}).Want(200).JSON()
	wantValues(t, bought, M{"bought_on": "2026-10-10"})
	if got := f.plan(f.mum).Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	f.move(f.mum, c, "up").Want(200) // skips the bought wish
	if rows := positions(f.list(f.mum)); !(rows["C"] < rows["A"]) {
		t.Errorf("%v", rows)
	}
	f.w.Client(f.mum).Delete(wishAt(b) + "/bought").Want(200)
	if got := namesOf(f.plan(f.mum).Want(200).List()); !slices.Equal(got, []string{"B"}) {
		t.Errorf("%v", got)
	}
}

func TestBoughtDefaultsToToday(t *testing.T) {
	f := newWishFamily(t)
	// 1 January in Switzerland
	f.w.Clock.Set(time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC))
	a := f.wish(f.mum, "Bike", f.mumID, "")
	for _, body := range []M{{}, {"bought_on": nil}} {
		wantValues(t, f.w.Client(f.mum).Post(wishAt(a)+"/bought", body).Want(200).JSON(), M{"bought_on": "2027-01-01"})
	}
}

func TestBoughtWishCannotMove(t *testing.T) {
	f := newWishFamily(t)
	a := f.wish(f.mum, "Bike", f.mumID, "")
	f.w.Client(f.mum).Post(wishAt(a)+"/bought", M{}).Want(200)
	f.move(f.mum, a, "up").Want(400)
}

func TestWishesGoWithTheirOwner(t *testing.T) {
	f := newWishFamily(t)
	kid := f.kid()
	kidID := f.w.UserID(f.mum, "kid")
	f.wish(kid, "Game", kidID, "")
	removeMember(f.w, f.mum, kidID, nil).Want(200)
	if got := column(f.w, "SELECT id FROM wishes"); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestSplitInUseByAWish(t *testing.T) {
	f := newWishFamily(t)
	f.wish(f.mum, "Sofa", "", f.split)
	f.w.Client(f.mum).Delete(splits + "/" + f.split).Want(409)
}
