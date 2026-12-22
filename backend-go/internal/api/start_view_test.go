package api_test

// tests/test_start_view.py: each person's start view, stored with the person, so the same on every device.

import (
	"context"
	"database/sql"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

func startView(w *apitest.World, headers apitest.Headers) any {
	w.T.Helper()
	found := me(w, headers).Want(200).JSON()
	if _, has := found["start_view"]; !has {
		w.T.Fatalf("no start_view: %v", found)
	}
	return found["start_view"]
}

func putView(w *apitest.World, headers apitest.Headers, value any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Put(base+"/me/start-view", map[string]any{"start_view": value})
}

func TestNoStartViewByDefault(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	if got := startView(w, mum.Headers); got != nil {
		t.Errorf("%v", got)
	}
}

func TestAPersonSetsTheirStartView(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	if got := putView(w, mum.Headers, "budgets").Want(200).JSON()["start_view"]; got != "budgets" {
		t.Errorf("%v", got)
	}
	if got := startView(w, mum.Headers); got != "budgets" {
		t.Errorf("%v", got)
	}
}

func TestNullResetsToTheDefault(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	putView(w, mum.Headers, "budgets")
	putView(w, mum.Headers, nil).Want(200)
	if got := startView(w, mum.Headers); got != nil {
		t.Errorf("%v", got)
	}
}

func TestUnknownKeyIsRejected(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	putView(w, mum.Headers, "wishes")
	for _, value := range []string{"settings", "x"} {
		putView(w, mum.Headers, value).Want(422)
	}
	if got := startView(w, mum.Headers); got != "wishes" {
		t.Errorf("%v", got)
	}
}

func TestTheHubSyncKeepsTheStartView(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	putView(w, mum.Headers, "wishes")
	w.SetLanguage(mum.Headers, "de")
	found := me(w, mum.Headers).Want(200).JSON()
	if found["language"] != "de" || found["start_view"] != "wishes" {
		t.Errorf("%v", found)
	}
}

func TestAJugendlohnChildSetsTheirOwn(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	kid := w.Register("kid", "CHILD")
	putView(w, kid.Headers, "analytics").Want(200)
	if got := startView(w, kid.Headers); got != "analytics" {
		t.Errorf("%v", got)
	}
}

func TestADependentChildCannot(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	w.AddMember("kim")
	putView(w, apitest.Bearer(apitest.Token("kim")), "budgets").Want(403)
}

func TestItIsOnlyOnesOwn(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	dad := w.Register("dad", "PARENT")
	putView(w, mum.Headers, "bills")
	if got := startView(w, dad.Headers); got != nil {
		t.Errorf("%v", got)
	}
}

// Issue #215: the sync loads the person, the start view is chosen, then the sync writes the hub's language. Here the
// sync reads and writes in one transaction; its write is the one that must leave the start view alone
func TestAHubSyncThatReadThePersonBeforeTheChoiceKeepsIt(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	stale := w.Row("mum")
	putView(w, mum.Headers, "wishes").Want(200)
	err := q.New(w.DB).UpdateUserFromHub(context.Background(), q.UpdateUserFromHubParams{
		HubID: stale.HubID, Username: stale.Username, Role: stale.Role, HasAllowance: stale.HasAllowance,
		PrivacyEnabled: stale.PrivacyEnabled, IsActive: stale.IsActive, ID: stale.ID,
		Settings: sql.NullString{String: `{"language": "de", "theme": "aurora"}`, Valid: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := startView(w, mum.Headers); got != "wishes" {
		t.Errorf("%v", got)
	}
}

// Issue #216: a child doesn't see Common, Yearly bills or Investments, so they can't open with them
func TestAChildCannotChooseAParentView(t *testing.T) {
	w := apitest.New(t)
	w.Register("mum", "PARENT")
	kid := w.Register("kid", "CHILD")
	for _, value := range []string{"common", "bills", "investments"} {
		putView(w, kid.Headers, value).Want(403)
	}
	if got := startView(w, kid.Headers); got != nil {
		t.Errorf("%v", got)
	}
}

func TestAParentAloneCanStillChooseCommon(t *testing.T) {
	// Whether Common shows depends on a second parent, who may come later: the app falls back meanwhile
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT")
	putView(w, mum.Headers, "common").Want(200)
}
