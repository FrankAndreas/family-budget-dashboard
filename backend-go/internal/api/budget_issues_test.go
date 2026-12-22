package api_test

// tests/test_budget_issues.py (issues #131 and #134).

import (
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

// 131. A made-up login is asked about once, not on every request
func TestInvalidLoginAskedOnce(t *testing.T) {
	w := apitest.New(t)
	calls, real := []string{}, w.HubClient.Transport
	w.HubClient.Transport = func(path string, headers map[string]string) (int, []byte, error) {
		if strings.HasPrefix(path, "/api/session") {
			calls = append(calls, headers["Authorization"])
		}
		return real(path, headers)
	}
	for range 3 {
		me(w, apitest.Bearer("tok-made-up")).Want(401)
	}
	if len(calls) != 1 || calls[0] != "Bearer tok-made-up" {
		t.Errorf("%v", calls)
	}
}

func TestNoAccessIsNotRemembered(t *testing.T) {
	// Given access a moment later, the person gets in at once (only "no login at all" is remembered)
	w := apitest.New(t)
	w.Hub.Add("Max", "PARENT", noAccess, english)
	headers := apitest.Bearer(apitest.Token("Max"))
	me(w, headers).Want(403)
	w.Hub.GiveAccess("Max")
	me(w, headers).Want(200)
}

// 134. Only a child switches their own privacy
func TestParentCantEndAChildsPrivacy(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	lena := w.Register("Lena", "CHILD")
	lenaID := w.UserID(w.AdminHeaders(), "Lena")
	admin.Put(base+"/users/"+lenaID, map[string]any{"has_allowance": true})
	w.Client(lena.Headers).Patch(base+"/me/privacy", map[string]any{"privacy_enabled": true}).Want(200)
	admin.Put(base+"/users/"+lenaID, map[string]any{"privacy_enabled": false}).Want(403)
}

func TestItemsOnlyOfPeopleOneSees(t *testing.T) {
	w := apitest.New(t)
	admin := w.Client(w.AdminHeaders())
	lena := w.Register("Lena", "CHILD")
	lenaID := w.UserID(w.AdminHeaders(), "Lena")
	admin.Put(base+"/users/"+lenaID, M{"has_allowance": true}).Want(200)
	w.Client(lena.Headers).Patch(base+"/me/privacy", M{"privacy_enabled": true}).Want(200)
	admin.Get(base + "/users/" + lenaID + "/items").Want(403)
	kim := w.AddMember("Kim")
	admin.Get(base + "/users/" + kim + "/items").Want(200)
}
