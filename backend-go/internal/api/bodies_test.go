package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
)

// The conventions every route with a body will rely on, shown with a route of the test's own.
type bodyRoute struct {
	Name  string         `json:"name"`
	N     int            `json:"n,omitempty"`
	ID    string         `json:"id,omitempty" format:"uuid"`
	Mail  string         `json:"mail,omitempty" format:"email"`
	Inner *bodyItem      `json:"inner,omitempty"`
	Items []bodyItem     `json:"items,omitempty"`
	Parts map[string]int `json:"parts,omitempty"`
	Tags  []string       `json:"tags,omitempty"`
}

type bodyItem struct {
	Label string `json:"label"`
}

// send posts body to the test's route, which answers what it read.
func send(t *testing.T, contentType, body string) (int, string) {
	t.Helper()
	s, mux := newServer(Deps{})
	type input struct {
		Limit int `query:"limit"`
		Body  bodyRoute
	}
	type output struct{ Body bodyRoute }
	huma.Register(s.api, huma.Operation{OperationID: "x", Method: http.MethodPost, Path: "/x"},
		func(_ context.Context, in *input) (*output, error) { return &output{Body: in.Body}, nil })
	allowUnknownProperties(s.api.OpenAPI().Components.Schemas)
	path := "/x"
	if query, rest, ok := strings.Cut(body, " "); ok && strings.HasPrefix(query, "?") {
		path, body = path+query, rest
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	s.handler(mux).ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func TestUnknownKeysAreIgnored(t *testing.T) {
	status, got := send(t, "application/json", `{"name":"a","other":1}`)
	if status != http.StatusOK || got != `{"name":"a"}` {
		t.Errorf("%d %s", status, got)
	}
}

func TestEmptyListsAreLists(t *testing.T) {
	s, mux := newServer(Deps{})
	type output struct {
		Body struct {
			Tags []string `json:"tags"`
		}
	}
	huma.Register(s.api, huma.Operation{OperationID: "x", Method: http.MethodGet, Path: "/x"},
		func(context.Context, *struct{}) (*output, error) { return &output{}, nil })
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"tags":[]}` {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// Keys count in their exact spelling only, as in pydantic, at every depth.
func TestKeysMatchExactly(t *testing.T) {
	for body, want := range map[string]string{
		`{"name":"right","NAME":"other"}`:                                `{"name":"right"}`,
		`{"name":"a","inner":{"label":"right","Label":"other"}}`:         `{"name":"a","inner":{"label":"right"}}`,
		`{"name":"a","items":[{"label":"right","LABEL":"other"}],"N":3}`: `{"name":"a","items":[{"label":"right"}]}`,
		`{"name":"a","parts":{"Kim":1,"kim":2}}`:                         `{"name":"a","parts":{"Kim":1,"kim":2}}`,
		`{"name":"first","name":"last"}`:                                 `{"name":"last"}`,
	} {
		if status, got := send(t, "application/json", body); status != http.StatusOK || got != want {
			t.Errorf("%s: %d %s, want %s", body, status, got, want)
		}
	}
	for _, body := range []string{`{"Name":"x"}`, `{"name":"a","inner":{"Label":"x"}}`} {
		status, got := send(t, "application/json", body)
		if status != http.StatusUnprocessableEntity || !strings.Contains(got, `"type":"missing"`) {
			t.Errorf("%s: %d %s, want a missing field", body, status, got)
		}
	}
}

// FastAPI reads a body as JSON only when it says it is: else it is a 422.
func TestABodyThatIsNotSaidToBeJSONIs422(t *testing.T) {
	for _, contentType := range []string{"", "text/plain", "application/x-www-form-urlencoded"} {
		if status, got := send(t, contentType, `{"name":"a"}`); status != http.StatusUnprocessableEntity {
			t.Errorf("%q: %d %s", contentType, status, got)
		}
	}
	for _, contentType := range []string{"application/json; charset=utf-8", "application/vnd.x+json"} {
		if status, got := send(t, contentType, `{"name":"a"}`); status != http.StatusOK {
			t.Errorf("%q: %d %s", contentType, status, got)
		}
	}
}

// A 422 never repeats what was sent, and shows nothing of Go.
func TestA422NeverRepeatsWhatWasSent(t *testing.T) {
	for body, want := range map[string]string{
		`{"name":"a","n":99999999999999999999}`:                         "Invalid value",
		`{"name":"a","id":"urn:sent:99999999999999999999999999999999"}`: "expected string to be RFC 4122 uuid",
		`{"name":"a","mail":"sent99999"}`:                               "expected string to be RFC 5322 email",
		`?limit=sent99999 {"name":"a"}`:                                 "invalid integer",
		`{"name":99999}`:                                                "expected string",
	} {
		status, got := send(t, "application/json", body)
		var answer struct {
			Detail []struct{ Msg string }
		}
		if err := json.Unmarshal([]byte(got), &answer); err != nil || status != http.StatusUnprocessableEntity ||
			len(answer.Detail) != 1 || answer.Detail[0].Msg != want {
			t.Errorf("%s: %d %s, want the message %q", body, status, got, want)
		}
		for _, leak := range []string{"99999", "sent", "Go ", "json:"} {
			if strings.Contains(got, leak) {
				t.Errorf("%s: the answer has %q: %s", body, leak, got)
			}
		}
	}
}
