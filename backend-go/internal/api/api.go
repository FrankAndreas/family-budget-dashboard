// Package api builds the HTTP handler: the family budget's routes, served with Huma on net/http.
package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	_ "github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr" // its init makes Huma's own failures answer in the contract's shape
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/config"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/scans"
)

// Deps is what the handlers need. Its fields come with the parts that use them.
type Deps struct {
	DB       *sql.DB
	Settings config.Settings
	// Hub is the hub's client (nil: NewHubClient), Auth the logins (nil: auth.New with it); a test gives its own.
	Hub  *hub.Client
	Auth *auth.Auth
	// InventoryTransport carries the calls to the household inventory (nil: the default); a test gives its own.
	InventoryTransport http.RoundTripper
	// InventoryTimeout is how long the inventory may take (0: Python's 5 seconds); a test gives a shorter one.
	InventoryTimeout time.Duration
	// AI asks the AI service (nil: the fake with RECEIPT_AI_FAKE=1, else Infomaniak over AITransport, nil: the
	// default); a test gives its own.
	AI          ai.Client
	AITransport http.RoundTripper
	// ReceiptTimeout is how long preparing a receipt for the AI may take (0: 45 seconds); a test gives a shorter one.
	ReceiptTimeout time.Duration
	// Scans keeps and reads the scanned photos (nil: NewScans); the app gives its own, which it starts and stops.
	Scans *scans.Reader
	// Now is the clock of the budget's rules (nil: the real one); tests fix it.
	Now func() time.Time
}

// NewHubClient is the budget's hub client: its app key at the hub is "budget" unless HUB_APP_KEY says otherwise (hub.py).
func NewHubClient() *hub.Client { return &hub.Client{DefaultAppKey: "budget"} }

type server struct {
	Deps
	api huma.API
	ai  *ai.Service
	// routes are all of them, "GET /path"
	routes []string
}

// handle registers a route beside Huma, the only way to do so.
func (s *server) handle(mux *http.ServeMux, pattern string, handler http.HandlerFunc) {
	s.routes = append(s.routes, pattern)
	mux.HandleFunc(pattern, handler)
}

// recorder notes the routes Huma registers, the hidden ones of its document too.
type recorder struct {
	huma.Adapter
	routes *[]string
}

func (r recorder) Handle(op *huma.Operation, handler func(huma.Context)) {
	*r.routes = append(*r.routes, op.Method+" "+op.Path)
	r.Adapter.Handle(op, handler)
}

// New returns the API handler.
func New(deps Deps) http.Handler {
	s, mux := build(deps)
	return s.handler(mux)
}

// build is the server with all its routes on mux.
func build(deps Deps) (*server, *http.ServeMux) {
	s, mux := newServer(deps)
	// Registered beside Huma, which would add the document in other versions and formats, too
	document, err := json.Marshal(s.api.OpenAPI())
	if err != nil {
		panic(err) // a type of a route can't be described: every test fails
	}
	s.handle(mux, "GET /openapi.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(document)
	})
	return s, mux
}

// handler is what answers a request: the routes of mux, and around them what holds for every path.
func (s *server) handler(mux *http.ServeMux) http.Handler {
	return cors(faults(browserLanguage(unmatched(mux))), s.Settings.CORSOrigins)
}

// browserLanguage starts every request in the browser's language, or the default (main.py's app-wide dependency); a
// checked login switches to the person's own.
func browserLanguage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang, _ := i18n.FromHeader(r.Header.Get("Accept-Language"))
		next.ServeHTTP(w, r.WithContext(i18n.With(r.Context(), lang)))
	})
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
	if deps.Hub == nil {
		deps.Hub = NewHubClient()
	}
	if deps.Auth == nil {
		deps.Auth = auth.New(deps.DB, deps.Hub)
	}
	mux := http.NewServeMux()
	if deps.Scans == nil {
		deps.Scans = NewScans(deps)
	}
	// One AI service for the routes and the reader of photos: its client remembers what the service refuses
	s := &server{Deps: deps, ai: deps.Scans.AI}
	s.api = huma.NewAPI(newConfig(), recorder{humago.NewAdapter(mux, ""), &s.routes})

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
	s.userRoutes()
	s.emailRoutes()
	s.categoryRoutes()
	s.tagRoutes()
	s.accountRoutes()
	s.splitRoutes()
	s.articleRuleRoutes()
	s.importRoutes()
	s.importRuleRoutes()
	s.migrosRoutes()
	s.attachmentRoutes()
	s.transactionRoutes()
	s.bankRowRoutes()
	s.monthCheckRoutes()
	s.assetRoutes()
	s.plannedCostRoutes()
	s.commonRoutes()
	s.childCostRoutes()
	s.reportRoutes()
	s.budgetRoutes()
	s.wishRoutes()
	s.exportRoutes()
	s.inventoryRoutes()
	s.receiptRoutes()
	s.askRoutes()
	s.inboundRoutes()
	s.inboxRoutes()
	s.photoRoutes()
	// Objects that may be null, which Huma's nullable tag can't say of a reference
	for name, field := range map[string]string{"Transaction": "state", "Asset": "purchase", "AssetDetail": "purchase"} {
		properties := s.api.OpenAPI().Components.Schemas.Map()[name].Properties
		properties[field] = &huma.Schema{AnyOf: []*huma.Schema{properties[field], {Type: "null"}}}
	}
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
// it to true, keeps "additionalProperties" out of the document's types. The strictBodies keep it. Called when every route
// is registered.
func allowUnknownProperties(r huma.Registry) {
	for name, schema := range r.Map() {
		if slices.Contains(strictBodies, name) {
			continue
		}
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
