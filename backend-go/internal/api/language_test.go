package api_test

// tests/test_language.py (its parsing tests are in package i18n)

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestChildrenHaveTheirOwnLanguage(t *testing.T) {
	w := apitest.New(t)
	kid := w.Register("kid", "CHILD")
	w.SetLanguage(kid.Headers, "de")
	if got := me(w, kid.Headers).Want(200).JSON()["language"]; got != "de" {
		t.Errorf("%v", got)
	}
	admin, _ := w.Login(apitest.Admin)
	if got := me(w, admin).Want(200).JSON()["language"]; got != "en" {
		t.Errorf("%v", got)
	}
}
