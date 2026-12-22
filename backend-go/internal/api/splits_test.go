package api_test

// splits_api.py's /splits routes, and test_common.py's tests of them that need no bookings.

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const splits = base + "/splits"

func TestSplits(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	mum := w.Register("mum", "PARENT").Headers
	adminID, mumID := w.UserID(mum, apitest.Admin), w.UserID(mum, "mum")
	// The order sent is the order kept
	body := apitest.Raw(`{"name": " Zum Teil ", "shares": {"` + mumID + `": 70, "` + adminID + `": 30}}`)
	created := admin.Post(splits, body).Want(200)
	id := created.JSON()["id"].(string)
	want := `{"name":"Zum Teil","shares":{"` + mumID + `":70,"` + adminID + `":30},"id":"` + id + `"}` + "\n"
	if string(created.Body) != want {
		t.Errorf("%s, want %s", created.Body, want)
	}
	var stored string
	if err := w.DB.QueryRow("SELECT shares FROM splits").Scan(&stored); err != nil ||
		stored != `{"`+mumID+`": 70, "`+adminID+`": 30}` {
		t.Errorf("%s %v", stored, err)
	}
	half := map[string]int{adminID: 50, mumID: 50}
	refused := func(r *apitest.Response, status int, detail string) {
		t.Helper()
		if r.Status != status || r.Detail() != detail {
			t.Errorf("%d %s, want %d %s", r.Status, r.Body, status, detail)
		}
	}
	create := func(name string, shares map[string]int) *apitest.Response {
		t.Helper()
		return w.CreateSplit(w.AdminHeaders(), name, shares)
	}
	refused(create("x", map[string]int{adminID: 100}), 400, "Give every parent a percentage")
	refused(create("x", map[string]int{adminID: 50, mumID: 50, "kid": 0}), 400, "Give every parent a percentage")
	refused(create("x", map[string]int{adminID: 50, mumID: 49}), 400, "The percentages must add up to 100")
	refused(create("Zum Teil", half), 400, "A split with that name already exists")
	// The same percentages in another order are no change (a Python dict's ==): the stored order stays
	for _, again := range []apitest.Raw{
		apitest.Raw(`{"name": "Zum Teil", "shares": {"` + adminID + `": 30, "` + mumID + `": 70}}`), body,
	} {
		if got := admin.Put(splits+"/"+id, again).Want(200); string(got.Body) != want {
			t.Errorf("%s, want %s", got.Body, want)
		}
		if err := w.DB.QueryRow("SELECT shares FROM splits").Scan(&stored); err != nil ||
			stored != `{"`+mumID+`": 70, "`+adminID+`": 30}` {
			t.Errorf("%s %v", stored, err)
		}
	}
	// Case counts, as in the database
	create("zum teil", half).Want(200)
	// Its own name is not taken
	admin.Put(splits+"/"+id, map[string]any{"name": "Zum Teil", "shares": half}).Want(200)
	refused(admin.Put(splits+"/"+id, map[string]any{"name": "zum teil", "shares": half}), 400,
		"A split with that name already exists")
	refused(admin.Put(splits+"/nope", map[string]any{"name": "y", "shares": half}), 400, "Split not found")
	refused(admin.Delete(splits+"/nope"), 400, "Split not found")
	create("Alles", half).Want(200)
	create("b", half).Want(200)
	refused(create("five", half), 400, "At most 4 splits")
	// The limit is asked before the split itself
	refused(create("five", map[string]int{}), 400, "At most 4 splits")
	var names []any
	for _, s := range admin.Get(splits).Want(200).List() {
		names = append(names, s["name"])
	}
	if !reflect.DeepEqual(names, []any{"Alles", "Zum Teil", "b", "zum teil"}) {
		t.Errorf("%v", names)
	}
	for _, body := range []apitest.Raw{
		`{}`, `{"name": "x"}`, `{"name": "  ", "shares": {}}`, `{"name": "x", "shares": {"a": 101}}`,
		`{"name": "x", "shares": {"a": -1}}`, `{"name": "x", "shares": {"a": 50.5}}`, `{"name": "x", "shares": {"a": "50"}}`,
		`{"name": "x", "shares": {"a": null}}`, `{"name": "x", "shares": null}`, `{"name": "x", "shares": []}`,
	} {
		if r := admin.Post(splits, body); r.Status != 422 {
			t.Errorf("%s: %d %s", body, r.Status, r.Body)
		}
	}
	// A whole number written with a point is one
	got := admin.Put(splits+"/"+id, apitest.Raw(`{"name": "x", "shares": {"`+adminID+`": 100.0, "`+mumID+`": 0}}`))
	if shares := got.Want(200).JSON()["shares"].(map[string]any); shares[adminID] != 100.0 || shares[mumID] != 0.0 {
		t.Errorf("%v", shares)
	}
}

func TestDeletingASplit(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	id := w.CreateSplit(w.AdminHeaders(), "All", map[string]int{w.Row(apitest.Admin).ID: 100}).Want(200).JSON()["id"].(string)
	for _, table := range []string{"planned_costs", "assets", "wishes"} {
		w.Exec("INSERT INTO "+table+" (id, split_id) VALUES ('x', ?)", id)
		r := admin.Delete(splits + "/" + id)
		if r.Status != 409 || r.Detail() != "In use by a planned cost, investment or wish; change or delete it first" {
			t.Errorf("%s: %d %s", table, r.Status, r.Body)
		}
		w.Exec("DELETE FROM " + table)
	}
	w.Exec(`INSERT INTO transactions (id, split_id, split_shares) VALUES ('t', ?, '{"a": 100}')`, id)
	got := admin.Delete(splits + "/" + id).Want(200).JSON()
	want := map[string]any{"name": "All", "shares": map[string]any{w.Row(apitest.Admin).ID: 100.0}, "id": id}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	var split *string
	var shares string
	err := w.DB.QueryRow("SELECT split_id, split_shares FROM transactions").Scan(&split, &shares)
	if err != nil || split != nil || shares != `{"a": 100}` {
		t.Errorf("%v %s %v", split, shares, err)
	}
	if count(w, "splits") != 0 {
		t.Error("still there")
	}
}

func TestSplitsAreForParents(t *testing.T) {
	w := apitest.New(t)
	teen := w.Register("teen", "CHILD").Headers
	for _, r := range []*apitest.Response{
		w.Client(teen).Get(splits), w.Client(teen).Post(splits, map[string]any{}),
		w.Client(teen).Put(splits+"/x", map[string]any{}), w.Client(teen).Delete(splits + "/x"),
	} {
		if r.Status != 403 || r.Detail() != "Only parents can use the common budget" {
			t.Errorf("%d %s", r.Status, r.Body)
		}
	}
}

// commonParents is test_common.py's fixture: mum and dad, the two parents once Admin is removed in the hub.
type commonParents struct {
	w            *apitest.World
	mum, dad     apitest.Headers
	mumID, dadID string
}

func twoCommonParents(t *testing.T) commonParents {
	w := apitest.New(t)
	p := commonParents{w: w, mum: w.Register("mum", "PARENT").Headers, dad: w.Register("dad", "PARENT").Headers}
	w.RemoveFromHub(apitest.Admin)
	p.mumID, p.dadID = w.UserID(p.mum, "mum"), w.UserID(p.mum, "dad")
	return p
}

func (p commonParents) halves(mum int) map[string]int {
	return map[string]int{p.mumID: mum, p.dadID: 100 - mum}
}

func TestCreateAndListSplits(t *testing.T) {
	p := twoCommonParents(t)
	created := p.w.CreateSplit(p.mum, "Equal", p.halves(50)).Want(200)
	shares := created.JSON()["shares"].(map[string]any)
	if len(shares) != 2 || shares[p.mumID] != 50.0 || shares[p.dadID] != 50.0 {
		t.Errorf("%v", shares)
	}
	listed := p.w.Client(p.dad).Get(splits).Want(200).List()
	if len(listed) != 1 || listed[0]["name"] != "Equal" {
		t.Errorf("%v", listed)
	}
}

func TestSplitValidation(t *testing.T) {
	p := twoCommonParents(t)
	bad := p.halves(50)
	bad[p.dadID] = 40
	p.w.CreateSplit(p.mum, "Bad sum", bad).Want(400)
	p.w.CreateSplit(p.mum, "Missing", map[string]int{p.mumID: 100}).Want(400)
	p.w.CreateSplit(p.mum, "Negative", p.halves(110)).Want(422)
	p.w.CreateSplit(p.mum, "Equal", p.halves(50))
	p.w.CreateSplit(p.mum, "Equal", p.halves(50)).Want(400)
	for i, ratio := range []int{60, 70, 80} {
		p.w.CreateSplit(p.mum, "S"+strconv.Itoa(i), p.halves(ratio)).Want(200)
	}
	p.w.CreateSplit(p.mum, "Fifth", p.halves(90)).Want(400)
}

func TestChildrenCannotUseSplits(t *testing.T) {
	p := twoCommonParents(t)
	teen := p.w.Register("teen", "CHILD").Headers
	p.w.Client(teen).Get(splits).Want(403)
	p.w.CreateSplit(teen, "Equal", p.halves(50)).Want(403)
}

func TestEditAndDeleteSplit(t *testing.T) {
	p := twoCommonParents(t)
	id := p.w.CreateSplit(p.mum, "Equal", p.halves(50)).Want(200).JSON()["id"].(string)
	dad := p.w.Client(p.dad)
	edited := dad.Put(splits+"/"+id, map[string]any{"name": "By income", "shares": p.halves(70)}).Want(200)
	if edited.JSON()["shares"].(map[string]any)[p.mumID] != 70.0 {
		t.Errorf("%s", edited.Body)
	}
	dad.Delete(splits + "/" + id).Want(200)
	if listed := p.w.Client(p.mum).Get(splits).Want(200).List(); len(listed) != 0 {
		t.Errorf("%v", listed)
	}
}

func TestNewParentMustBeAddedWhenEditing(t *testing.T) {
	p := twoCommonParents(t)
	id := p.w.CreateSplit(p.mum, "Equal", p.halves(50)).Want(200).JSON()["id"].(string)
	p.w.Register("grandma", "PARENT")
	mum := p.w.Client(p.mum)
	// Listing still works with the new parent missing
	mum.Get(splits).Want(200)
	// Saving requires a percent for every active parent
	mum.Put(splits+"/"+id, map[string]any{"name": "Equal", "shares": p.halves(50)}).Want(400)
}
