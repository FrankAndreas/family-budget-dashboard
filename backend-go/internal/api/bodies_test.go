package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// Two conventions every route will rely on, shown with a route of the test's own: a body's unknown keys are ignored (as
// pydantic does), an empty list is [] and not null.
func TestUnknownKeysAreIgnoredAndEmptyListsAreLists(t *testing.T) {
	s, mux := newServer(Deps{})
	type input struct {
		Body struct {
			Name string `json:"name"`
		}
	}
	type output struct {
		Body struct {
			Tags []string `json:"tags"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "x", Method: http.MethodPost, Path: "/x"},
		func(context.Context, *input) (*output, error) { return &output{}, nil })
	allowUnknownProperties(s.api.OpenAPI().Components.Schemas)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"name":"a","other":1}`))
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"tags":[]}` {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
