package api_test

// tests/test_hub_review_fixes.py: fixes from the security review of the family-hub login. The test that needs accounts
// waits in pending-tests.txt.

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

var (
	noAccess = fakehub.NoAccess()
	english  = fakehub.Language("en")
)

// oldRow is a person from before the family hub: no hub id yet.
func oldRow(w *apitest.World, name, role string) string {
	w.T.Helper()
	id := db.NewID()
	w.Exec(`INSERT INTO users (id, username, role, has_allowance, privacy_enabled, is_active, settings)
		VALUES (?, ?, ?, 1, 0, 1, '{}')`, id, name, role)
	return id
}

// held is a refresh that another request runs: it has asked the hub and waits with the answer.
type held struct {
	release chan struct{}
	done    sync.WaitGroup
}

func (h *held) releaseSoon() { time.AfterFunc(300*time.Millisecond, func() { close(h.release) }) }
func (h *held) wait()        { h.done.Wait() }

// holdRefresh starts a forced refresh with the person's login and stops it between the hub's answer and the write.
func holdRefresh(t *testing.T, w *apitest.World, name string) *held {
	t.Helper()
	h := &held{release: make(chan struct{})}
	started := make(chan struct{})
	real := w.HubClient.Transport
	var once sync.Once
	w.HubClient.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		status, body, err := real(path, headers)
		first := false
		if strings.HasSuffix(path, "/people") {
			once.Do(func() { first = true })
		}
		if first {
			close(started)
			select {
			case <-h.release:
			case <-time.After(5 * time.Second):
			}
		}
		return status, body, err
	}
	w.Auth.People.Forget()
	h.done.Add(1)
	go func() {
		defer h.done.Done()
		if _, err := w.Auth.People.Refresh(context.Background(), hub.Login{Token: apitest.Token(name)}, true); err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh didn't start")
	}
	return h
}

// 1. Rows from before the hub are linked by name at the switch only, never later
func TestOldRowsLinkedByNameOnlyAtTheSwitch(t *testing.T) {
	w := apitest.New(t)
	beat := oldRow(w, "Beat", "PARENT")
	me(w, w.AdminHeaders()).Want(200)
	// Months later someone new gets that name in the hub: a new person, not the old row and its money
	w.AddToHub("beat", "PARENT")
	w.Client(w.AdminHeaders()).Get(base + "/users").Want(200)
	if row := w.RowByID(beat); row.HubID.Valid || row.IsActive != (sql.NullBool{Valid: true}) {
		t.Errorf("%+v", row)
	}
}

func TestNameLinkNeedsTheSameRole(t *testing.T) {
	w := apitest.New(t)
	w.Exec("DELETE FROM users")
	mum := oldRow(w, "Mum", "PARENT")
	kid := oldRow(w, "Kid", "CHILD")
	w.AddToHub("Mum", "PARENT")
	// The hub calls "Kid" a parent: not the old child row
	w.AddToHub("Kid", "PARENT")
	me(w, apitest.Bearer(apitest.Token("Mum"))).Want(200)
	person, _ := w.Hub.Person("Mum")
	if got := w.RowByID(mum).HubID; got.Int64 != int64(person.ID) {
		t.Errorf("mum's hub id: %v", got)
	}
	if got := w.RowByID(kid).HubID; got.Valid {
		t.Errorf("kid's hub id: %v", got)
	}
}

// 3. Logging out happens in the hub now (it ends the login there, for every app): this app has no logout of its own

// 4. The app is home-only: nothing that came through the Cloudflare tunnel counts as a login
func TestNoLoginThroughTheTunnel(t *testing.T) {
	w := apitest.New(t)
	me(w, w.AdminHeaders().With(apitest.Headers{"Cf-Connecting-Ip": "203.0.113.7"})).Want(401)
}

// 5. A slow or unreachable hub doesn't hold up every request
func TestOneRefreshAtATime(t *testing.T) {
	w := apitest.New(t)
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	w.HubClient.Transport = func(string, map[string]string) (int, []byte, error) {
		calls++
		close(started)
		<-release
		return 200, []byte("[]"), nil
	}
	w.Auth.People.Forget()
	login := hub.Login{Token: "tok-Admin"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = w.Auth.People.Refresh(context.Background(), login, true)
	}()
	<-started
	// Another request meanwhile goes on with the people it has instead of waiting
	if ran, err := w.Auth.People.Refresh(context.Background(), login, true); ran || err != nil {
		t.Errorf("ran %v, %v", ran, err)
	}
	close(release)
	<-done
	if calls != 1 {
		t.Errorf("%d calls", calls)
	}
}

func TestHubDownBacksOff(t *testing.T) {
	w := apitest.New(t)
	w.Hub.Down(true)
	calls := peopleCalls(w)
	w.Auth.People.Forget()
	for range 3 {
		_, _ = w.Auth.People.Refresh(context.Background(), hub.Login{Token: "tok-Admin"}, false)
	}
	if *calls != 1 {
		t.Errorf("%d calls", *calls)
	}
}

// A machine that started less than a minute ago (a fresh CI runner, the NAS after a restart) still refreshes at first
func TestFirstRefreshSoonAfterBoot(t *testing.T) {
	w := apitest.New(t)
	calls := peopleCalls(w)
	w.Auth.People.IntervalNow = func() time.Time { return time.Time{}.Add(5 * time.Second) }
	w.Auth.People.Forget()
	if _, err := w.Auth.People.Refresh(context.Background(), hub.Login{Token: "tok-Admin"}, false); err != nil {
		t.Fatal(err)
	}
	if *calls != 1 {
		t.Errorf("%d calls", *calls)
	}
}

// A person given access a moment ago whose first two requests come together: the one that finds a refresh running
// waits for it and is let in, instead of answering "no access" (seen in the browser tests: React asks for /me twice)
func TestNewPersonWaitsForTheRunningRefresh(t *testing.T) {
	w := apitest.New(t)
	me(w, w.AdminHeaders()).Want(200)
	w.AddToHub("nina", "PARENT")
	other := holdRefresh(t, w, apitest.Admin)
	other.releaseSoon()
	// Nina's request finds the refresh running; it lets her in once that refresh has added her
	response := me(w, apitest.Bearer("tok-nina"))
	other.wait()
	if response.Want(200).JSON()["username"] != "nina" {
		t.Errorf("%s", response.Body)
	}
}

// A parent's family list is the hub's as it is now (forced refresh): when another request's refresh is running, the list
// waits for it instead of answering with the people kept here, a parent the hub removed among them (issue #217)
func TestTheFamilyListWaitsForTheRunningRefresh(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	w.Register("dad", "PARENT")
	w.RemoveFromHub("dad")
	other := holdRefresh(t, w, "mum")
	other.releaseSoon()
	found := names(w, mum.Headers)
	other.wait()
	if !slices.Contains(found, "mum") || slices.Contains(found, "dad") {
		t.Errorf("%v", found)
	}
}

func TestParentTurnedChildStaysPrivate(t *testing.T) {
	w := apitest.New(t)
	mum, dad := w.Register("mum", "PARENT").Headers, w.Register("dad", "PARENT").Headers
	dadAccount := w.CreateAccount(dad, "Dad bank")
	w.Hub.SetRole("dad", "CHILD")
	w.Client(mum).Get(base + "/users").Want(200)
	for _, a := range accountList(w, mum) {
		if a["id"] == dadAccount {
			t.Error("mum sees dad's account")
		}
	}
	if row := w.RowByID(w.UserID(dad, "dad")); !row.PrivacyEnabled.Bool {
		t.Errorf("%+v", row)
	}
}
