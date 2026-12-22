package api_test

// tests/test_person_emails.py: the family members' e-mail addresses (issue #57).

import (
	"context"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/emails"
)

const emailsPath = base + "/emails"

func addEmail(w *apitest.World, headers apitest.Headers, person, address string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Post(base+"/users/"+person+"/emails", map[string]any{"address": address})
}

func listed(w *apitest.World, headers apitest.Headers) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(emailsPath).Want(200).List()
}

func TestParentAddsAndListsAddresses(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	mumID := w.UserID(mum.Headers, "mum")
	response := addEmail(w, mum.Headers, mumID, "  Mum@Example.CH ").Want(200)
	if response.JSON()["address"] != "mum@example.ch" {
		t.Errorf("%s", response.Body)
	}
	found := listed(w, mum.Headers)
	if len(found) != 1 || found[0]["user_id"] != mumID || found[0]["address"] != "mum@example.ch" {
		t.Errorf("%v", found)
	}
}

func TestSeveralAddressesPerPerson(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	mumID := w.UserID(mum.Headers, "mum")
	addEmail(w, mum.Headers, mumID, "mum@example.ch")
	addEmail(w, mum.Headers, mumID, "mum.work@example.ch")
	found := []string{}
	for _, e := range listed(w, mum.Headers) {
		found = append(found, e["address"].(string))
	}
	slices.Sort(found)
	if !slices.Equal(found, []string{"mum.work@example.ch", "mum@example.ch"}) {
		t.Errorf("%v", found)
	}
}

func TestAddressBelongsToOnePerson(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	w.Register("dad", "PARENT")
	addEmail(w, mum.Headers, w.UserID(mum.Headers, "mum"), "family@example.ch")
	response := addEmail(w, mum.Headers, w.UserID(mum.Headers, "dad"), "FAMILY@example.ch").Want(400)
	if response.Detail() != "That e-mail address is already registered" {
		t.Errorf("%s", response.Body)
	}
}

func TestInvalidAddress(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	for _, address := range []string{"not-an-address", "a@b", "two words@example.ch", ""} {
		response := addEmail(w, mum.Headers, w.UserID(mum.Headers, "mum"), address)
		if response.Status != 400 && response.Status != 422 {
			t.Errorf("%q: %d %s", address, response.Status, response.Body)
		}
	}
	got := addEmail(w, mum.Headers, w.UserID(mum.Headers, "mum"), "a@b").Detail()
	if got != "That is not an e-mail address" {
		t.Errorf("%v", got)
	}
}

func TestUnknownPerson(t *testing.T) {
	w := apitest.New(t)
	addEmail(w, w.AdminHeaders(), "no-such-person", "x@example.ch").Want(404)
}

func TestChildrenCannotManage(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	kid := w.Register("kid", "CHILD")
	kidID := w.UserID(mum.Headers, "kid")
	added := addEmail(w, mum.Headers, kidID, "kid@example.ch").Want(200).JSON()
	w.Client(kid.Headers).Get(emailsPath).Want(403)
	addEmail(w, kid.Headers, kidID, "kid2@example.ch").Want(403)
	response := w.Client(kid.Headers).Delete(emailsPath + "/" + added["id"].(string)).Want(403)
	if response.Detail() != "Only parents can manage e-mail addresses" {
		t.Errorf("%s", response.Body)
	}
}

func TestDeleteAddress(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	added := addEmail(w, mum.Headers, w.UserID(mum.Headers, "mum"), "mum@example.ch").Want(200).JSON()
	path := emailsPath + "/" + added["id"].(string)
	got := w.Client(mum.Headers).Delete(path).Want(200).JSON()
	if len(got) != 1 || got["deleted"] != added["id"] {
		t.Errorf("%v", got)
	}
	if found := listed(w, mum.Headers); len(found) != 0 {
		t.Errorf("%v", found)
	}
	w.Client(mum.Headers).Delete(path).Want(404)
}

func TestPersonFor(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	addEmail(w, mum.Headers, w.UserID(mum.Headers, "mum"), "mum@example.ch")
	ctx, tx := context.Background(), q.New(w.DB)
	person, err := emails.PersonFor(ctx, tx, "MUM@example.ch")
	if err != nil || person == nil || person.Username != "mum" {
		t.Fatalf("%v %v", person, err)
	}
	if person, err := emails.PersonFor(ctx, tx, "other@example.ch"); err != nil || person != nil {
		t.Errorf("%v %v", person, err)
	}
	w.Exec("UPDATE users SET is_active = 0 WHERE username = 'mum'")
	if person, err := emails.PersonFor(ctx, tx, "mum@example.ch"); err != nil || person != nil {
		t.Errorf("%v %v", person, err)
	}
}

func TestRemovingAPersonRemovesTheirAddresses(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.Register("dad", "PARENT")
	dad := w.UserID(mum, "dad")
	addEmail(w, mum, dad, "dad@example.ch").Want(200)
	w.RemoveIDFromHub(dad)
	w.Client(mum).Delete(base + "/users/" + dad).Want(200)
	if got := listed(w, mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
}
