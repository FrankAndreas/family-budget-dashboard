package api_test

// tests/test_hub_login.py: logging in through the family hub, and the people the hub gives this app. The tests that
// need accounts wait in pending-tests.txt.

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const base = apitest.Base

func me(w *apitest.World, headers apitest.Headers) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Get(base + "/me")
}

// names are the family list's, as headers see it.
func names(w *apitest.World, headers apitest.Headers) []string {
	w.T.Helper()
	names := []string{}
	for _, u := range w.Client(headers).Get(base + "/users").Want(200).List() {
		names = append(names, u["username"].(string))
	}
	return names
}

func theme(w *apitest.World, headers apitest.Headers) any {
	w.T.Helper()
	return me(w, headers).Want(200).JSON()["theme"]
}

// keepTheme writes the theme into the row kept here, as a refresh would have.
func keepTheme(w *apitest.World, name, theme string) {
	w.T.Helper()
	w.Exec("UPDATE users SET settings = json_set(settings, '$.theme', ?) WHERE username = ?", theme, name)
}

func setThemeQuietly(w *apitest.World, name, theme string) {
	w.Hub.Edit(name, func(p *hub.Person) { p.Theme = theme })
}

// peopleCalls counts the hub's "people" requests from here on.
func peopleCalls(w *apitest.World) *int {
	calls, real := new(int), w.HubClient.Transport
	var mu sync.Mutex
	w.HubClient.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if strings.HasSuffix(path, "/people") {
			mu.Lock()
			*calls++
			mu.Unlock()
		}
		return real(path, headers)
	}
	return calls
}

func TestNoToken401(t *testing.T) {
	w := apitest.New(t)
	me(w, nil).Want(401)
}

func TestUnknownToken401(t *testing.T) {
	w := apitest.New(t)
	me(w, apitest.Bearer("tok-nobody")).Want(401)
}

func TestNoAccess403(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Add("Max", "PARENT", noAccess, english)
	response := me(w, apitest.Bearer(apitest.Token("Max"))).Want(403)
	if response.Code() != "no_access" {
		t.Errorf("%s", response.Body)
	}
}

func TestHubDown503(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Down(true)
	response := me(w, w.AdminHeaders()).Want(503)
	if response.Code() != "hub_unavailable" {
		t.Errorf("%s", response.Body)
	}
}

func TestNewPersonAppears(t *testing.T) {
	w := apitest.New(t)
	w.AddToHub("Lena", "CHILD")
	found := map[any]map[string]any{}
	for _, u := range w.Client(w.AdminHeaders()).Get(base + "/users").Want(200).List() {
		found[u["username"]] = u
	}
	if found["Lena"]["role"] != "CHILD" || found["Lena"]["has_allowance"] != false {
		t.Errorf("%v", found["Lena"])
	}
}

func TestRenameFollowsHub(t *testing.T) {
	w := apitest.New(t)
	w.Register("Lena", "CHILD")
	lenaID := w.UserID(w.AdminHeaders(), "Lena")
	w.Hub.Rename("Lena", "Lea")
	if got := w.UserID(w.AdminHeaders(), "Lea"); got != lenaID {
		t.Errorf("%s, want %s", got, lenaID)
	}
}

func TestNamesSwapped(t *testing.T) {
	w := apitest.New(t)
	w.Register("Lena", "CHILD")
	w.Register("Max", "CHILD")
	admin := w.AdminHeaders()
	lena, max := w.UserID(admin, "Lena"), w.UserID(admin, "Max")
	w.Hub.Rename("Lena", "Tmp")
	w.Hub.Rename("Max", "Lena")
	w.Hub.Rename("Tmp", "Max")
	if w.UserID(admin, "Max") != lena || w.UserID(admin, "Lena") != max {
		t.Errorf("the rows didn't follow the names")
	}
}

func TestRoleAndLanguageFollowHub(t *testing.T) {
	w := apitest.New(t)
	w.Register("Lena", "CHILD")
	w.Hub.SetRole("Lena", "PARENT")
	w.Hub.SetLanguage("Lena", "de")
	found := me(w, apitest.Bearer(apitest.Token("Lena"))).Want(200).JSON()
	if found["role"] != "PARENT" || found["language"] != "de" {
		t.Errorf("%v", found)
	}
}

func TestThemeFollowsHub(t *testing.T) {
	w := apitest.New(t)
	w.Register("Lena", "CHILD")
	lena := apitest.Bearer(apitest.Token("Lena"))
	if got := theme(w, lena); got != "aurora" {
		t.Errorf("%v", got)
	}
	// Passed on as the hub sends it: the page decides what it can show
	w.Hub.SetTheme("Lena", "daely")
	if got := theme(w, lena); got != "daely" {
		t.Errorf("%v", got)
	}
}

func TestConcurrentFirstRequests(t *testing.T) {
	w := apitest.New(t)
	w.AddToHub("Lena", "CHILD")
	w.AddToHub("Max", "CHILD")
	var group sync.WaitGroup
	for range 4 {
		group.Add(1)
		go func() {
			defer group.Done()
			login := hub.Login{Token: apitest.Token(apitest.Admin)}
			if _, err := w.Auth.People.Refresh(context.Background(), login, true); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	rows, err := w.DB.Query("SELECT username FROM users ORDER BY username")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		found = append(found, name)
	}
	if !slices.Equal(found, []string{"Admin", "Lena", "Max"}) {
		t.Errorf("%v", found)
	}
}

func TestLogoutIsInTheHub(t *testing.T) {
	// "Log out" sends the browser to the hub's /logout, which ends the login for every app
	w := apitest.New(t)
	r := w.Client().Post(base+"/logout", nil, apitest.Headers{"X-Requested-With": "budget"})
	if r.Status != 404 && r.Status != 405 {
		t.Errorf("%d %s", r.Status, r.Body)
	}
}

func TestHubLoginURL(t *testing.T) {
	w := apitest.New(t)
	t.Setenv("HUB_PUBLIC_URL", "https://home.local.example.ch")
	got := w.Client().Get(base + "/hub").Want(200).JSON()
	if len(got) != 1 || got["login_url"] != "https://home.local.example.ch" {
		t.Errorf("%v", got)
	}
}

func TestRemovedEndpoints(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	gone := func(method, path string, body any) {
		t.Helper()
		if r := admin.Do(method, path, body); r.Status != 404 && r.Status != 405 {
			t.Errorf("%s %s = %d %s", method, path, r.Status, r.Body)
		}
	}
	gone("POST", base+"/login", map[string]any{"username": apitest.Admin, "pin": "0000"})
	gone("POST", base+"/users", map[string]any{"username": "X", "pin": "1234"})
	gone("POST", base+"/members", map[string]any{"username": "X"})
	gone("POST", base+"/me/logout-everywhere", nil)
	gone("PATCH", base+"/me/language", map[string]any{"language": "de"})
	adminID := w.UserID(w.AdminHeaders(), apitest.Admin)
	admin.Put(base+"/users/"+adminID, map[string]any{"username": "Boss"}).Want(http.StatusUnprocessableEntity)
}

// Someone who only opens this app never opens the hub, which renews a login. In its last week the hub says so, and the
// page sends the browser through the hub once (frontend api.ts)
func TestALoginInItsLastWeekIsRenewedThroughTheHub(t *testing.T) {
	w := apitest.New(t)
	headers := apitest.Bearer(apitest.Token(apitest.Admin))
	if _, has := me(w, headers).Header["X-Hub-Renew"]; has {
		t.Error("asked to renew")
	}
	w.Hub.Renewing(apitest.Admin)
	w.HubClient.Forget(nil)
	if got := me(w, headers).Header.Get("X-Hub-Renew"); got != "1" {
		t.Errorf("%q", got)
	}
}

// A person picks another look in the hub and comes back: the login is asked anew, but the people kept here are younger
// than their refresh interval. Their stored theme must not win
func TestThemeChangeInTheHubIsSeenAtOnce(t *testing.T) {
	w := apitest.New(t)
	headers := w.AdminHeaders()
	if got := theme(w, headers); got != "aurora" {
		t.Errorf("%v", got)
	}
	setThemeQuietly(w, apitest.Admin, "pastel")
	w.HubClient.Forget(nil)
	if got := theme(w, headers); got != "pastel" {
		t.Errorf("%v", got)
	}
}

// The kept login (or its grace answer while the hub is down) can carry an older theme than the people kept here: during
// an outage that must not turn into "hub can't be reached"
func TestALookThatDiffersDuringAnOutageKeepsThePersonIn(t *testing.T) {
	w := apitest.New(t)
	headers := w.AdminHeaders()
	me(w, headers).Want(200)
	keepTheme(w, apitest.Admin, "pastel")
	w.Hub.Down(true)
	if got := theme(w, headers); got != "pastel" {
		t.Errorf("%v", got)
	}
}

// The people kept here already have the new theme, the login the client keeps (up to a minute, or its grace answer
// during an outage) still the old one: one forced refresh can't settle that, so it isn't repeated on every request
func TestALookTheKeptLoginLagsBehindIsRefreshedOnce(t *testing.T) {
	w := apitest.New(t)
	headers := w.AdminHeaders()
	if got := theme(w, headers); got != "aurora" {
		t.Errorf("%v", got)
	}
	setThemeQuietly(w, apitest.Admin, "pastel")
	keepTheme(w, apitest.Admin, "pastel")
	calls := peopleCalls(w)
	for range 3 {
		me(w, headers).Want(200)
	}
	if *calls > 1 {
		t.Errorf("%d calls", *calls)
	}
}

// A parent changes the look A to B in the hub: the login the person keeps still says A, one refresh is forced. When they
// pick A again themselves, that must be forced anew, not mistaken for the old A
func TestALookSetBackIsSeenAtOnce(t *testing.T) {
	w := apitest.New(t)
	headers := w.AdminHeaders()
	if got := theme(w, headers); got != "aurora" {
		t.Errorf("%v", got)
	}
	setThemeQuietly(w, apitest.Admin, "pastel")
	keepTheme(w, apitest.Admin, "pastel")
	me(w, headers).Want(200) // kept login lags: forced once
	w.HubClient.Forget(nil)
	if got := theme(w, headers); got != "pastel" { // login and people agree
		t.Errorf("%v", got)
	}
	setThemeQuietly(w, apitest.Admin, "aurora")
	w.HubClient.Forget(nil)
	if got := theme(w, headers); got != "aurora" {
		t.Errorf("%v", got)
	}
}

// Another refresh was running and may have fetched the people from before the change: the skipped, forced one must not
// count as done. (Python swaps the refresh for one that skips once; here another refresh really runs.)
func TestASkippedForcedRefreshIsTriedAgain(t *testing.T) {
	w := apitest.New(t)
	headers := w.AdminHeaders()
	if got := theme(w, headers); got != "aurora" {
		t.Errorf("%v", got)
	}
	other := holdRefresh(t, w, apitest.Admin)
	setThemeQuietly(w, apitest.Admin, "pastel")
	w.HubClient.Forget(nil)
	other.releaseSoon()
	me(w, headers).Want(200)
	other.wait()
	if got := theme(w, headers); got != "pastel" {
		t.Errorf("%v", got)
	}
}

// Phone and tablet: the phone's login says the look the people kept here have, the tablet's kept login an older one. The
// phone's requests must not make the tablet's force a hub call again each time, not even with the hub down
func TestTwoLoginsOfOnePersonDontTakeTurns(t *testing.T) {
	w := apitest.New(t)
	me(w, w.AdminHeaders()).Want(200)
	setThemeQuietly(w, apitest.Admin, "pastel")
	keepTheme(w, apitest.Admin, "pastel")
	w.HubClient.Forget(nil)
	real, calls := w.HubClient.Transport, 0
	w.HubClient.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if headers["Authorization"] != "Bearer tablet-tok" {
			return real(path, headers)
		}
		if strings.HasSuffix(path, "/people") {
			calls++
		}
		status, body, err := real(path, map[string]string{"Authorization": "Bearer " + apitest.Token(apitest.Admin)})
		if strings.HasPrefix(path, "/api/session") {
			body = []byte(strings.Replace(string(body), `"theme":"pastel"`, `"theme":"aurora"`, 1))
		}
		return status, body, err
	}
	phone, tablet := apitest.Bearer(apitest.Token(apitest.Admin)), apitest.Bearer("tablet-tok")
	both := func() {
		t.Helper()
		for range 6 {
			me(w, phone).Want(200)
			me(w, tablet).Want(200)
		}
	}
	both()
	if calls > 1 {
		t.Errorf("%d calls", calls)
	}
	w.Auth.Forget()
	calls = 0
	w.Hub.Down(true)
	both()
	if calls > 1 {
		t.Errorf("%d calls with the hub down", calls)
	}
}

func TestCookieLoginNeedsHeaderForChanges(t *testing.T) {
	w := apitest.New(t)
	browser := w.Client(apitest.Cookie(apitest.Token(apitest.Admin)))
	if got := browser.Get(base + "/me").Want(200).JSON()["username"]; got != apitest.Admin {
		t.Errorf("%v", got)
	}
	body := map[string]any{"name": "Bank", "type": "BANK"}
	// Another site could make the browser send the cookie, but not this header
	refused := browser.Post(base+"/accounts", body)
	if refused.Status != 403 || refused.Detail() != "This request needs the app's own header." {
		t.Errorf("%d %s", refused.Status, refused.Body)
	}
	browser.Post(base+"/accounts", body, apitest.Headers{"X-Requested-With": "budget"}).Want(200)
}

func TestExistingRowLinkedByName(t *testing.T) {
	w := apitest.New(t)
	before := w.Row(apitest.Admin)
	if before.HubID.Valid {
		t.Errorf("%+v", before)
	}
	account := w.CreateAccount(w.AdminHeaders(), "Bank")
	after := w.Row(apitest.Admin)
	person, _ := w.Hub.Person(apitest.Admin)
	if after.ID != before.ID || after.HubID.Int64 != int64(person.ID) {
		t.Errorf("%+v", after)
	}
	var owner string
	if err := w.DB.QueryRow("SELECT user_id FROM accounts WHERE id = ?", account).Scan(&owner); err != nil || owner != before.ID {
		t.Errorf("%s %v", owner, err)
	}
}

func TestRemovedPersonHiddenAndBack(t *testing.T) {
	w := apitest.New(t)
	lena := w.Register("Lena", "CHILD").Headers
	account := w.CreateAccount(lena, "Bank")
	w.Hub.RemoveAccess("Lena")
	admin := w.AdminHeaders()
	if got := names(w, admin); slices.Contains(got, "Lena") {
		t.Errorf("%v", got)
	}
	me(w, lena).Want(403)
	w.Hub.GiveAccess("Lena")
	if got := names(w, admin); !slices.Contains(got, "Lena") {
		t.Errorf("%v", got)
	}
	found := false
	for _, a := range accountList(w, lena) {
		found = found || a["id"] == account
	}
	if !found {
		t.Error("the account is gone")
	}
}
