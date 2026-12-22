package api_test

// tests/test_removed_people.py: people the family hub no longer lists for this app are hidden with their data; parents
// may delete it. test_removed_not_listed waits in pending-tests.txt (the export).

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestRemovedListedForParents(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	teen := w.Register("teen", "CHILD").Headers
	kid := w.AddMember("kid")
	w.RemoveFromHub("kid")
	found := w.Client(mum).Get(base + "/users/removed").Want(200).List()
	if want := []map[string]any{{"id": kid, "username": "kid", "role": "CHILD"}}; !reflect.DeepEqual(found, want) {
		t.Errorf("%v", found)
	}
	w.Client(teen).Get(base + "/users/removed").Want(403)
}

func TestDeleteNeedsRemovalFirst(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	kid := w.AddMember("kid")
	response := w.Client(mum).Delete(base + "/users/" + kid)
	wantDetail(t, response, 409, "Remove the person's access in the family hub first.")
}

func TestDeleteRemovedMember(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	teen := w.Register("teen", "CHILD").Headers
	kid := w.AddMember("kid")
	teenID := w.UserID(mum, "teen")
	teenAccount := w.CreateAccount(teen, "Teen bank")
	w.AddTransaction(teen, teenAccount, w.CategoryID("Groceries"), 5, nil).Want(200)
	mumAccount := w.CreateAccount(mum, "Mum bank")
	tagged := w.AddTransaction(mum, mumAccount, w.CategoryID("Clothing"), 30, M{"member_id": kid}).Want(200).JSON()
	w.RemoveFromHub("teen")
	w.RemoveFromHub("kid")
	w.Client(mum).Delete(base + "/users/" + teenID).Want(200)
	w.Client(mum).Delete(base + "/users/" + kid).Want(200)
	if got := w.Client(mum).Get(base + "/users/removed").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	// The household expense stays, without the tag
	kept := listedTx(w, mum, mumAccount, "")
	if len(kept) != 1 || kept[0]["id"] != tagged["id"] || kept[0]["member_id"] != nil {
		t.Errorf("%v", kept)
	}
}

func TestParentListingPeopleAsksTheHub(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.AddMember("kid")
	// Changed in the hub a moment ago, inside the app's minute between refreshes
	w.Hub.DiscardAccess("kid")
	names := []any{}
	for _, u := range w.Client(mum).Get(base + "/users").Want(200).List() {
		names = append(names, u["username"])
	}
	if slices.Contains(names, any("kid")) {
		t.Errorf("%v", names)
	}
}

// After a person's data is deleted, the next request asks the hub again: nothing is kept of the time before.
func TestDeletingAPersonRefreshesThePeople(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	kid := w.AddMember("kid")
	w.RemoveFromHub("kid")
	w.Client(mum).Get(base + "/users").Want(200)
	calls, real := 0, w.HubClient.Transport
	w.HubClient.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if path == "/api/apps/budget/people" {
			calls++
		}
		return real(path, headers)
	}
	w.Client(mum).Get(base + "/me").Want(200)
	if calls != 0 {
		t.Fatalf("%d calls before the removal", calls)
	}
	w.Client(mum).Delete(base + "/users/" + kid).Want(200)
	w.Client(mum).Get(base + "/me").Want(200)
	if calls != 1 {
		t.Errorf("%d calls after the removal, want 1", calls)
	}
	if count(w, "users WHERE username = 'kid'") != 0 {
		t.Error("back again")
	}
}

// The 409 of a removal without decisions, as Python writes it.
func TestUndecidedItemsAreListed(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	kid := w.AddMember("kid")
	id := addAsset(w, mum, M{"name": "Velo", "owner_id": kid}).Want(200).JSON()["id"].(string)
	w.RemoveFromHub("kid")
	got := w.Client(mum).Delete(base + "/users/" + kid).Want(409).Body
	want := `{"detail":{"message":"Decide where their items go","items":[{"kind":"asset","id":"` + id + `","name":"Velo"}]}}`
	var a, b any
	if json.Unmarshal(got, &a) != nil || json.Unmarshal([]byte(want), &b) != nil || !reflect.DeepEqual(a, b) {
		t.Errorf("%s", got)
	}
	// No body, null, {} and an empty list say the same; items may not be null
	for body, status := range map[apitest.Raw]int{`null`: 409, `{}`: 409, `{"items": []}`: 409, `{"items": null}`: 422} {
		if r := w.Client(mum).Do("DELETE", base+"/users/"+kid, body); r.Status != status {
			t.Errorf("%s: %d %s", body, r.Status, r.Body)
		}
	}
	if count(w, "assets") != 1 {
		t.Error("gone")
	}
}

func TestRemovedNotListed(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	dadAccount := w.CreateAccount(dad, "Dad bank")
	share(w, dad, w.UserID(mum, "mum"), "VIEW").Want(200)
	ids := func() []string { return idsOf(accountList(w, mum)) }
	if !slices.Contains(ids(), dadAccount) {
		t.Error("the shared account is not listed")
	}
	w.RemoveFromHub("dad")
	listed := w.Client(mum).Get(base + "/users").Want(200).List()
	for _, u := range listed {
		if u["username"] == "dad" {
			t.Errorf("%v", listed)
		}
	}
	if got := w.Client(mum).Get(base + "/shares").Want(200).List(); len(got) != 0 {
		t.Errorf("%v", got)
	}
	// Their money is hidden too: accounts and the export
	if slices.Contains(ids(), dadAccount) {
		t.Error("a removed person's account is listed")
	}
	members := exported(w, mum).column("members.csv", "name")
	if slices.Contains(members, "dad") || !slices.Contains(members, "mum") {
		t.Errorf("%v", members)
	}
}
