package auth_test

// The middlewares no route of the API uses yet (get_optional_user, require_parent), on routes of the test's own.

import (
	"context"
	"net/http"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

type answer struct {
	Body struct {
		Who  string `json:"who"`
		Lang string `json:"lang"`
	}
}

func who(ctx context.Context, _ *struct{}) (*answer, error) {
	out := &answer{}
	if user := auth.From(ctx); user != nil {
		out.Body.Who = user.Username
	}
	out.Body.Lang = string(i18n.Of(ctx))
	return out, nil
}

func world(t *testing.T) *apitest.World {
	w := apitest.New(t)
	mux := http.NewServeMux()
	config := huma.DefaultConfig("test", "0")
	config.CreateHooks = nil
	api := humago.New(mux, config)
	huma.Register(api, huma.Operation{OperationID: "open", Method: http.MethodGet, Path: "/open",
		Middlewares: huma.Middlewares{w.Auth.Optional(api)}}, who)
	huma.Register(api, huma.Operation{OperationID: "parents", Method: http.MethodGet, Path: "/parents",
		Middlewares: huma.Middlewares{w.Auth.LoggedIn(api), w.Auth.Parent(api)}}, who)
	w.Handler = mux
	return w
}

func TestOptionalAnswersEveryone(t *testing.T) {
	w := world(t)
	w.AddToHub("lena", "PARENT")
	w.Hub.SetLanguage("lena", "de")
	w.AddToHub("kim", "CHILD")
	expect := func(headers apitest.Headers, name, lang string) {
		t.Helper()
		got := w.Client(headers).Get("/open").Want(200).JSON()
		if got["who"] != name || got["lang"] != lang {
			t.Errorf("%v: %v, want %q %q", headers, got, name, lang)
		}
	}
	expect(nil, "", "en")
	expect(apitest.Bearer("tok-nobody"), "", "en")
	expect(apitest.Bearer(apitest.Token("lena")), "lena", "de")
	expect(apitest.Bearer(apitest.Token("lena")).With(apitest.Headers{"Cf-Connecting-Ip": "203.0.113.7"}), "", "en")
	// A dependent child is refused inside, so it counts as nobody (and the browser's language stays)
	expect(apitest.Bearer(apitest.Token("kim")), "", "en")
	w.Hub.Down(true)
	w.HubClient.Forget(nil)
	expect(apitest.Bearer("tok-other"), "", "en")
}

func TestParentOnly(t *testing.T) {
	w := world(t)
	w.AddToHub("teen", "CHILD")
	w.Client(w.AdminHeaders()).Get("/parents").Want(200)
	// The first request makes the row, dependent; with Jugendlohn the parents' own refusal
	w.Client(apitest.Bearer(apitest.Token("teen"))).Get("/parents").Want(403)
	w.Exec("UPDATE users SET has_allowance = 1 WHERE username = 'teen'")
	r := w.Client(apitest.Bearer(apitest.Token("teen"))).Get("/parents").Want(403)
	if got := r.JSON(); len(got) != 1 || got["detail"] != "Only parents can use the common budget" {
		t.Errorf("%v", got)
	}
}
