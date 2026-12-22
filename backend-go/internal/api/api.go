// Package api builds the HTTP handler: the family budget's routes, served with Huma on net/http.
package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/go/hub"

	_ "github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr" // its init makes Huma's own failures answer in the contract's shape
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/config"
)

// Deps is what the handlers need. Its fields come with the parts that use them.
type Deps struct {
	DB       *sql.DB
	Settings config.Settings
	// Now is the clock of the budget's rules (nil: the real one); tests fix it.
	Now func() time.Time
}

// NewHubClient is the budget's hub client: its app key at the hub is "budget" unless HUB_APP_KEY says otherwise (hub.py).
func NewHubClient() *hub.Client { return &hub.Client{DefaultAppKey: "budget"} }

type server struct {
	Deps
	api huma.API
}

// New returns the API handler.
func New(deps Deps) http.Handler {
	s, mux := newServer(deps)
	// Registered beside Huma, which would add the document in other versions and formats, too
	document, err := json.Marshal(s.api.OpenAPI())
	if err != nil {
		panic(err) // a type of a route can't be described: every test fails
	}
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(document)
	})
	return s.handler(mux)
}

// handler is what answers a request: the routes of mux, and around them what holds for every path.
func (s *server) handler(mux *http.ServeMux) http.Handler {
	return cors(faults(unmatched(mux)), s.Settings.CORSOrigins)
}

type rootOutput struct {
	Body struct {
		Message string `json:"message"`
	}
}

type healthOutput struct {
	Body struct {
		Status string `json:"status"`
		DB     string `json:"db"`
	}
}

func newServer(deps Deps) (*server, *http.ServeMux) {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	mux := http.NewServeMux()
	s := &server{Deps: deps, api: humago.New(mux, newConfig())}

	s.api.UseMiddleware(s.onlyKnownKeys)

	// "/{$}" is the root alone: ServeMux's "/" would take every path that no route has
	huma.Register(s.api, huma.Operation{OperationID: "root", Method: http.MethodGet, Path: "/{$}"},
		func(context.Context, *struct{}) (*rootOutput, error) {
			out := &rootOutput{}
			out.Body.Message = "Welcome to the Family Budget Dashboard API"
			return out, nil
		})
	huma.Register(s.api, huma.Operation{OperationID: "health_check", Method: http.MethodGet, Path: "/health"},
		func(context.Context, *struct{}) (*healthOutput, error) {
			out := &healthOutput{}
			out.Body.Status, out.Body.DB = "ok", "connected"
			return out, nil
		})
	paths := s.api.OpenAPI().Paths
	paths["/"] = paths["/{$}"]
	delete(paths, "/{$}")

	allowUnknownProperties(s.api.OpenAPI().Components.Schemas)
	return s, mux
}

// unmatched answers a path no route has as FastAPI does: 404 {"detail": "Not Found"}, and a path with other methods
// only 405 {"detail": "Method Not Allowed"} with the methods in Allow. ServeMux's own answers are plain text.
func unmatched(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, pattern := mux.Handler(r)
		if pattern != "" {
			// The mux itself, which sets the path's values for the handler
			mux.ServeHTTP(w, r)
			return
		}
		// What the mux would say: its status and, for a 405, the Allow header
		probe := &probeWriter{header: http.Header{}, status: http.StatusOK}
		handler.ServeHTTP(probe, r)
		if probe.status != http.StatusNotFound && probe.status != http.StatusMethodNotAllowed {
			// A redirect to the clean path, say: as it is
			handler.ServeHTTP(w, r)
			return
		}
		text := http.StatusText(probe.status)
		if allow := probe.header.Get("Allow"); allow != "" {
			w.Header().Set("Allow", allow)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(probe.status)
		_, _ = w.Write([]byte(`{"detail":"` + text + `"}`))
	})
}

type probeWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (p *probeWriter) Header() http.Header         { return p.header }
func (p *probeWriter) Write(b []byte) (int, error) { return p.body.Write(b) }
func (p *probeWriter) WriteHeader(status int)      { p.status = status }

// allowUnknownProperties makes the request bodies take properties they don't know and ignore them
// (Huma refuses them with "additionalProperties": false). Dropping the keyword, not setting
// it to true, keeps "additionalProperties" out of the document's types. Called when every route is
// registered.
func allowUnknownProperties(r huma.Registry) {
	for _, schema := range r.Map() {
		if allowed, ok := schema.AdditionalProperties.(bool); ok && !allowed {
			schema.AdditionalProperties = nil
		}
	}
}

func newConfig() huma.Config {
	cfg := huma.DefaultConfig("Family Budget Dashboard API", "0.1.0")
	// No "$schema" property in response bodies: the answers are plain JSON
	cfg.CreateHooks = nil
	cfg.Transformers = append(cfg.Transformers, emptyLists)
	// No /docs, /schemas or other forms of the document
	cfg.DocsPath, cfg.SchemasPath, cfg.OpenAPIPath = "", "", ""
	return cfg
}

// emptyLists is applied to every response body: a nil slice is sent as [], not null, so no route has to remember
// it. A field tagged nullable stays null when nil. The value is copied, never changed in place.
func emptyLists(_ huma.Context, _ string, v any) (any, error) {
	if v == nil {
		return v, nil
	}
	copied := reflect.New(reflect.TypeOf(v)).Elem()
	copied.Set(reflect.ValueOf(v))
	fillLists(copied, false)
	return copied.Interface(), nil
}

// fillLists walks v (settable) through structs, pointers, slices and maps. nullable: v is a field that may be null.
func fillLists(v reflect.Value, nullable bool) {
	switch v.Kind() {
	case reflect.Slice:
		if v.IsNil() {
			if !nullable && v.Type().Elem().Kind() != reflect.Uint8 {
				v.Set(reflect.MakeSlice(v.Type(), 0, 0))
			}
			return
		}
		// Elements are shared with the caller's slice: copy before changing them
		copied := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(copied, v)
		for i := range copied.Len() {
			fillLists(copied.Index(i), false)
		}
		v.Set(copied)
	case reflect.Pointer:
		if !v.IsNil() {
			copied := reflect.New(v.Type().Elem())
			copied.Elem().Set(v.Elem())
			fillLists(copied.Elem(), false)
			v.Set(copied)
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		copied := reflect.MakeMapWithSize(v.Type(), v.Len())
		for _, key := range v.MapKeys() {
			elem := reflect.New(v.Type().Elem()).Elem()
			elem.Set(v.MapIndex(key))
			fillLists(elem, false)
			copied.SetMapIndex(key, elem)
		}
		v.Set(copied)
	case reflect.Struct:
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if field.IsExported() {
				fillLists(v.Field(i), field.Tag.Get("nullable") == "true")
			}
		}
	}
}
