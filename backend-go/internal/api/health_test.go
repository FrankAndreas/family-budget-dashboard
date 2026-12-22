package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/config"
)

func get(h http.Handler, method, path string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// main.py's two routes without a login, with Python's bodies.
func TestRootAndHealth(t *testing.T) {
	h := api.New(api.Deps{})
	for path, want := range map[string]string{
		"/":       `{"message":"Welcome to the Family Budget Dashboard API"}`,
		"/health": `{"status":"ok","db":"connected"}`,
	} {
		rec := get(h, http.MethodGet, path)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want ||
			rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("GET %s = %d %s (%s), want %s", path, rec.Code, rec.Body, rec.Header().Get("Content-Type"), want)
		}
	}
}

// FastAPI's own answers: {"detail": "Not Found"} and {"detail": "Method Not Allowed"} with Allow.
func TestUnknownPathsAndMethods(t *testing.T) {
	h := api.New(api.Deps{})
	// The API's own pages and a slash at a path's end don't exist
	for _, path := range []string{"/nope", "/api/v1/nope", "/docs", "/redoc", "/schemas/x.json", "/openapi.yaml", "/health/"} {
		rec := get(h, http.MethodGet, path)
		if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != `{"detail":"Not Found"}` ||
			rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("GET %s = %d %q %q", path, rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"))
		}
	}
	for _, path := range []string{"/", "/health"} {
		rec := get(h, http.MethodPost, path)
		if rec.Code != http.StatusMethodNotAllowed || strings.TrimSpace(rec.Body.String()) != `{"detail":"Method Not Allowed"}` ||
			rec.Header().Get("Content-Type") != "application/json" || !strings.Contains(rec.Header().Get("Allow"), "GET") {
			t.Errorf("POST %s = %d %q, Allow %q", path, rec.Code, rec.Body.String(), rec.Header().Get("Allow"))
		}
	}
}

// main.py's CORSMiddleware: CORS_ORIGINS (by default the frontend's development server), every method and header, no
// credentials.
func TestCORS(t *testing.T) {
	settings, err := config.FromEnv(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	h := api.New(api.Deps{Settings: settings})
	for _, origin := range []string{"http://localhost:3000", "http://127.0.0.1:3000"} {
		rec := get(h, http.MethodGet, "/health", "Origin", origin)
		if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != origin ||
			rec.Header().Get("Access-Control-Allow-Credentials") != "" || rec.Header().Get("Vary") != "Origin" {
			t.Errorf("simple request from %s: %d %v", origin, rec.Code, rec.Header())
		}
		pre := get(h, http.MethodOptions, "/api/v1/anything", "Origin", origin, "Access-Control-Request-Method", "PATCH",
			"Access-Control-Request-Headers", "x-requested-with,authorization")
		if pre.Code != http.StatusOK || pre.Body.String() != "OK" || pre.Header().Get("Access-Control-Allow-Origin") != origin ||
			pre.Header().Get("Access-Control-Allow-Methods") != "DELETE, GET, HEAD, OPTIONS, PATCH, POST, PUT, QUERY" ||
			pre.Header().Get("Access-Control-Allow-Headers") != "x-requested-with,authorization" ||
			pre.Header().Get("Access-Control-Max-Age") != "600" || pre.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("preflight from %s: %d %q %v", origin, pre.Code, pre.Body, pre.Header())
		}
	}
	const other = "http://evil.example"
	if rec := get(h, http.MethodGet, "/health", "Origin", other); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another origin is allowed: %v", rec.Header())
	}
	pre := get(h, http.MethodOptions, "/health", "Origin", other, "Access-Control-Request-Method", "GET")
	if pre.Code != http.StatusBadRequest || pre.Body.String() != "Disallowed CORS origin" ||
		pre.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("another origin's preflight: %d %q %v", pre.Code, pre.Body, pre.Header())
	}
}

// CORS_ORIGINS set empty: no origin at all.
func TestCORSWithoutOrigins(t *testing.T) {
	settings, err := config.FromEnv(func(name string) (string, bool) { return "", name == "CORS_ORIGINS" })
	if err != nil {
		t.Fatal(err)
	}
	h := api.New(api.Deps{Settings: settings})
	for _, origin := range []string{"http://localhost:3000", ""} {
		rec := get(h, http.MethodGet, "/health", "Origin", origin)
		pre := get(h, http.MethodOptions, "/health", "Origin", origin, "Access-Control-Request-Method", "GET")
		if rec.Header().Get("Access-Control-Allow-Origin") != "" || origin != "" && pre.Code != http.StatusBadRequest {
			t.Errorf("%q: %v, preflight %d", origin, rec.Header(), pre.Code)
		}
	}
}

// FastAPI's document stays at its address.
func TestTheDocumentIsTheBudgetAPI(t *testing.T) {
	rec := get(api.New(api.Deps{}), http.MethodGet, "/openapi.json")
	for _, want := range []string{`"title":"Family Budget Dashboard API"`, `"/":`, `"/health":`} {
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("GET /openapi.json = %d, lacks %s: %s", rec.Code, want, rec.Body)
		}
	}
}
