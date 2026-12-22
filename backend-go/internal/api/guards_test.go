package api_test

// What the Python tests don't ask: the order of the refusals, before anything of a request is read.

import (
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

// refused fails unless the answer is this refusal, with its code, in English.
func refused(t *testing.T, r *apitest.Response, status int, code string) {
	t.Helper()
	got := r.Want(status).JSON()
	want := map[string]any{"detail": messages.Text(i18n.EN, code, nil), "code": code}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func TestGuardOrder(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	w.AddMember("kim")
	kim := apitest.Bearer(apitest.Token("kim"))
	const view = base + "/me/start-view"
	broken := apitest.Raw(`{"start_view": `)
	token := apitest.Token("mum")

	// A broken body without a login
	r := w.Client().Put(view, broken)
	refused(t, r, 401, "not_logged_in")
	if r.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("%v", r.Header)
	}
	// From outside, even with a good token and whatever else
	refused(t, w.Client(mum.Headers, apitest.Headers{"Cf-Connecting-Ip": ""}).Put(view, broken), 401, "not_logged_in")
	// A cookie change without the header: before the hub is asked, so also for a made-up cookie and with the hub down
	refused(t, w.Client(apitest.Cookie(token)).Put(view, broken), 403, "csrf")
	refused(t, w.Client(apitest.Cookie("tok-nobody")).Put(view, broken), 403, "csrf")
	refused(t, w.Client(apitest.Cookie(token), apitest.Headers{"X-Requested-With": "Budget"}).Put(view, broken), 403, "csrf")
	// Bearer and cookie both sent: the Bearer counts, and no header is needed
	both := mum.Headers.With(apitest.Cookie("tok-nobody"))
	w.Client(both).Put(view, map[string]any{"start_view": "bills"}).Want(200)
	refused(t, w.Client(apitest.Bearer("tok-nobody"), apitest.Cookie(token)).Put(view, broken), 401, "not_logged_in")
	// The cookie with the header
	w.Client(apitest.Cookie(token), apitest.Headers{"X-Requested-With": "budget"}).Put(view, map[string]any{}).Want(200)
	// The last of two cookies of the name counts
	me(w, apitest.Headers{"Cookie": "hub_session=" + token + "; hub_session=tok-nobody"}).Want(401)
	me(w, apitest.Headers{"Cookie": "hub_session=tok-nobody; hub_session=" + token}).Want(200)

	// A dependent child, with a broken body, parameters or a route of another: only /me
	for _, r := range []*apitest.Response{
		w.Client(kim).Put(view, broken),
		w.Client(kim).Put(base+"/users/nobody", broken),
		w.Client(kim).Post(base+"/users/nobody/emails", broken),
		w.Client(kim).Get(base + "/users"),
		w.Client(kim).Get(base + "/users/removed"),
		w.Client(kim).Get(base + "/shares"),
		w.Client(kim).Patch(base+"/me/privacy", broken),
	} {
		refused(t, r, 403, "read_only_child")
	}
	me(w, kim).Want(200)

	// The body is read only then
	w.Client(mum.Headers).Put(view, broken).Want(422)

	// The hub down: a made-up token is a 503, not a 401
	w.Hub.Down(true)
	w.HubClient.Forget(nil)
	refused(t, w.Client(apitest.Bearer("tok-other")).Put(view, broken), 503, "hub_unavailable")
}

// The person's language from the login on, the browser's before.
func TestTheLoginSwitchesTheLanguage(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	german := apitest.Headers{"Accept-Language": "de"}
	if got := w.Client(mum.Headers, german).Delete(base + "/emails/nope").Want(404).Detail(); got != messages.Text(i18n.EN, "email_not_found", nil) {
		t.Errorf("%v", got)
	}
	w.Hub.Add("Max", "PARENT", noAccess, english)
	got := w.Client(apitest.Bearer(apitest.Token("Max")), german).Get(base + "/me").Want(403).Detail()
	if got != messages.Text(i18n.DE, "no_access", nil) {
		t.Errorf("%v", got)
	}
}

// pydantic's extra="forbid" (StartView, UserUpdate): a key they don't have is a 422, in any spelling, and the answer
// doesn't repeat it. Every other body ignores such keys.
func TestStrictBodies(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	admin := w.Client(mum.Headers)
	id := w.UserID(mum.Headers, "mum")
	for path, body := range map[string]string{
		base + "/me/start-view": `{"start_view": "bills", "secret99": 1}`,
		base + "/users/" + id:   `{"Has_Allowance": true}`,
	} {
		r := admin.Put(path, apitest.Raw(body)).Want(422)
		if strings.Contains(string(r.Body), "99") || strings.Contains(string(r.Body), "Has_") {
			t.Errorf("repeats what was sent: %s", r.Body)
		}
	}
	admin.Put(base+"/me/start-view", apitest.Raw(`{"START_VIEW": "bills"}`)).Want(422)
	if got := startView(w, mum.Headers); got != nil {
		t.Errorf("%v", got)
	}
	admin.Put(base+"/users/"+id, apitest.Raw(`{}`)).Want(200)
	admin.Put(base+"/shares/nope", apitest.Raw(`{"level": "VIEW", "more": 1}`)).Want(400)
}

// The rules of the user routes and their order (users_api.py).
func TestUserRoutesRefusals(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	teen := w.Register("teen", "CHILD")
	mumID, teenID := w.UserID(mum.Headers, "mum"), w.UserID(mum.Headers, "teen")
	refusal := func(r *apitest.Response, status int, key string) {
		t.Helper()
		if got := r.Want(status).JSON(); len(got) != 1 || got["detail"] != messages.Text(i18n.EN, key, nil) {
			t.Errorf("%v, want %s", got, key)
		}
	}
	parent, child := w.Client(mum.Headers), w.Client(teen.Headers)
	refusal(child.Put(base+"/users/nope", map[string]any{}), 403, "only_parents_update_users")
	refusal(parent.Put(base+"/users/nope", map[string]any{}), 404, "user_not_found")
	refusal(parent.Put(base+"/users/"+teenID, map[string]any{"privacy_enabled": true, "has_allowance": false}), 403,
		"own_privacy_only")
	// Saying what is, is no change
	parent.Put(base+"/users/"+teenID, map[string]any{"privacy_enabled": false, "has_allowance": true}).Want(200)
	refusal(parent.Put(base+"/users/"+mumID, map[string]any{"has_allowance": false}), 400, "allowance_children_only")
	w.Exec("INSERT INTO accounts (id, user_id, name, type) VALUES ('a', ?, 'Teen bank', 'BANK')", teenID)
	refusal(parent.Put(base+"/users/"+teenID, map[string]any{"has_allowance": false}), 400, "delete_child_accounts_first")
	w.Exec("DELETE FROM accounts")
	got := parent.Put(base+"/users/"+teenID, map[string]any{"has_allowance": false}).Want(200).JSON()
	want := map[string]any{
		"username": "teen", "role": "CHILD", "privacy_enabled": false, "has_allowance": false, "id": teenID,
		"is_active": true, "language": "en", "theme": "aurora", "start_view": nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	// null is no value: nothing changes
	got = parent.Put(base+"/users/"+teenID, apitest.Raw(`{"has_allowance": null, "privacy_enabled": null}`)).Want(200).JSON()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}

	refusal(parent.Patch(base+"/me/privacy", map[string]any{"privacy_enabled": "x"}), 403, "privacy_children_only")
	parent.Patch(base+"/me/privacy", apitest.Raw(`[]`)).Want(422)
	parent.Put(base+"/users/"+teenID, map[string]any{"has_allowance": true}).Want(200)
	refusal(child.Get(base+"/users/removed"), 403, "only_parents_delete_users")
	refusal(share(w, teen.Headers, teenID, "VIEW"), 400, "share_with_parent_only")
}

func TestPrivacySwitch(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	teen := w.Register("teen", "CHILD")
	child := w.Client(teen.Headers)
	set := func(body string, want bool) {
		t.Helper()
		got := child.Patch(base+"/me/privacy", apitest.Raw(body)).Want(200).JSON()
		expected := map[string]any{"message": "Privacy settings updated", "privacy_enabled": want}
		if !reflect.DeepEqual(got, expected) || w.Row("teen").PrivacyEnabled.Bool != want {
			t.Errorf("%s: %v", body, got)
		}
	}
	set(`{}`, false)
	set(`{"privacy_enabled": true, "other": 1}`, true)
	set(`{}`, true)
	set(`{"privacy_enabled": null}`, true)
	for _, body := range []string{`{"privacy_enabled": "false"}`, `{"privacy_enabled": 0}`} {
		child.Patch(base+"/me/privacy", apitest.Raw(body)).Want(422)
	}
	set(`{"privacy_enabled": false}`, false)
}

// A share given and taken back; "NONE" is stored for a child, whose finances parents may view by default; people removed
// in the hub are in no list.
func TestSharesAndRemovedPeople(t *testing.T) {
	w := apitest.New(t)
	p := twoParents(w)
	teen := w.Register("teen", "CHILD")
	list := func(headers apitest.Headers) []map[string]any {
		t.Helper()
		return w.Client(headers).Get(base + "/shares").Want(200).List()
	}
	share(w, p.dad, p.mumID, "EDIT").Want(200)
	share(w, p.dad, p.mumID, "NONE").Want(200)
	if got := list(p.mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
	share(w, teen.Headers, p.dadID, "NONE").Want(200)
	if got := list(teen.Headers); len(got) != 1 || got[0]["level"] != "NONE" {
		t.Errorf("%v", got)
	}
	share(w, p.dad, p.mumID, "VIEW").Want(200)
	w.RemoveFromHub("dad")
	w.Client(p.mum).Get(base + "/users").Want(200)
	if got := list(p.mum); len(got) != 0 {
		t.Errorf("%v", got)
	}
	removed := w.Client(p.mum).Get(base + "/users/removed").Want(200).List()
	want := []map[string]any{{"id": p.dadID, "username": "dad", "role": "PARENT"}}
	if !reflect.DeepEqual(removed, want) {
		t.Errorf("%v", removed)
	}
}

// A parent the hub turns into a child while looking at the family: the list is already a child's (Python reads the
// person anew after the refresh).
func TestTheListFollowsARoleChangeAtOnce(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	w.Register("teen", "CHILD")
	me(w, mum.Headers).Want(200)
	w.Hub.Edit("mum", func(p *hub.Person) { p.Role = "CHILD" })
	found := strings.Join(names(w, mum.Headers), " ")
	if strings.Contains(found, "teen") || !strings.Contains(found, "Admin") {
		t.Errorf("%s", found)
	}
}

// A parent the hub turns into a child keeps their money private from the other parents, although parents manage a new
// child's. (test_parent_turned_child_stays_private sees it through the accounts, which come with task 4.)
func TestAParentTurnedChildIsPrivateWithAllowance(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	w.Register("dad", "PARENT")
	w.Hub.SetRole("dad", "CHILD")
	if found := strings.Join(names(w, mum.Headers), " "); strings.Contains(found, "dad") {
		t.Errorf("%s", found)
	}
	if row := w.Row("dad"); row.Role.String != "CHILD" || !row.PrivacyEnabled.Bool || !row.HasAllowance.Bool {
		t.Errorf("%+v", row)
	}
}
