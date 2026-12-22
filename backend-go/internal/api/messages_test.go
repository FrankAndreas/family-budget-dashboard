package api_test

// tests/test_messages.py: error messages in the caller's language (the catalog's tests are in package messages)

import (
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
)

func TestNotLoggedInFollowsTheBrowser(t *testing.T) {
	w := apitest.New(t)
	german := w.Client(apitest.Headers{"Accept-Language": "de-CH,de;q=0.9"}).Get(base + "/me")
	english := w.Client(apitest.Headers{"Accept-Language": "en-US"}).Get(base + "/me")
	if german.Detail() != messages.Text(i18n.DE, "not_logged_in", nil) {
		t.Errorf("%s", german.Body)
	}
	if english.Detail() != messages.Text(i18n.EN, "not_logged_in", nil) {
		t.Errorf("%s", english.Body)
	}
}

func TestWithoutAHeaderTheDefaultApplies(t *testing.T) {
	w := apitest.New(t)
	w.DefaultLanguage("de")
	if got := w.Client().Get(base + "/me").Detail(); got != messages.Text(i18n.DE, "not_logged_in", nil) {
		t.Errorf("%v", got)
	}
}

func TestThePersonsSettingBeatsTheBrowser(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	w.SetLanguage(mum, "de")
	response := w.Client(mum).Delete(base+"/categories/nope", apitest.Headers{"Accept-Language": "en"})
	if response.Detail() != messages.Text(i18n.DE, "category_not_found", nil) {
		t.Errorf("%s", response.Body)
	}
}
