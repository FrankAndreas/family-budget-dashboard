package api_test

// What pydantic takes for a query parameter (checked against pydantic 2 with validate_strings).

import (
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestQueryParametersAsPydanticReadsThem(t *testing.T) {
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	path := base + "/accounts/" + w.CreateAccount(mum, "Bank") + "/transactions"
	for query, status := range map[string]int{
		"": 200, "?open=": 422, "?skip=": 422, "?limit=": 422, "?skip=1.0": 200, "?limit=1.00": 200, "?skip=+1": 200,
		"?limit=1_000": 200, "?limit=%201%20": 200, "?limit=-1": 200, "?skip=1.": 422, "?skip=1.5": 422, "?skip=1e3": 422,
		"?skip=1__0": 422, "?skip=1.0_0": 422, "?open=TRUE": 200, "?open=%201": 422, "?open=2": 422,
		"?limit=99999999999999999999": 422, "?skip=x&skip=1": 200, "?skip=1&skip=x": 422,
	} {
		if r := w.Client(mum).Get(path + query); r.Status != status {
			t.Errorf("%q: %d %s, want %d", query, r.Status, r.Body, status)
		}
	}
	rows := strings.TrimSuffix(path, "/transactions") + "/bank-rows"
	w.Client(mum).Get(rows).Want(200)
	w.Client(mum).Get(rows + "?unlinked=").Want(422)
}
