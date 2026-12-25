// Package apitest is the world every API test runs in (tests/conftest.py and tests/helpers.py): a fresh database with
// the default categories, the parent Admin (a row from before the family hub, which the first login links to the hub's Admin by name), a fake
// family hub with Admin, a clock, and requests straight into the handler. People speak English unless a test says
// otherwise. Invented people only.
//
// One world at a time: the default language is the process's, so tests of a package don't run in parallel.
package apitest

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/config"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/scans"
	"github.com/frankandreas/family-budget-dashboard/backend/internal/seed"
)

const (
	// Base is where the API's routes are.
	Base = "/api/v1"
	// Admin is the parent every test starts with.
	Admin = "Admin"
)

// Headers are request headers.
type Headers map[string]string

// With is a copy of h with more headers (later ones win).
func (h Headers) With(more ...Headers) Headers {
	out := Headers{}
	for _, part := range append([]Headers{h}, more...) {
		for name, value := range part {
			out[name] = value
		}
	}
	return out
}

// Bearer logs in with a hub token as Authorization: Bearer.
func Bearer(token string) Headers { return Headers{"Authorization": "Bearer " + token} }

// Cookie logs in with a hub token as the hub_session cookie, as the browser does.
func Cookie(token string) Headers { return Headers{"Cookie": auth.CookieName + "=" + token} }

// Token is the hub token of the person in the fake hub.
func Token(name string) string { return fakehub.Token(name) }

// Person is a family member and the headers that log them in.
type Person struct {
	Name    string
	Headers Headers
}

// Clock is the app's clock (api.Deps.Now): the real one until a test sets it.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// Set fixes the clock.
func (c *Clock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// Now is the moment Set fixed, or the real time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.IsZero() {
		return time.Now()
	}
	return c.now
}

// World is one test's app.
type World struct {
	T        testing.TB
	DB       *sql.DB
	Settings config.Settings
	// Hub is the fake family hub; HubClient is the app's client, whose Transport goes to Hub (a test may wrap it).
	Hub       *fakehub.Hub
	HubClient *hub.Client
	Auth      *auth.Auth
	Clock     *Clock
	Handler   http.Handler
	// Scans is the app's reader of scanned photos: Wait returns once an upload's reading is done.
	Scans *scans.Reader
}

// Option changes the app's Deps before New builds it.
type Option func(*api.Deps)

// New is the setup every test starts with.
func New(t testing.TB, options ...Option) *World {
	t.Helper()
	for _, name := range []string{"HUB_URL", "HUB_PUBLIC_URL", "HUB_APP_KEY"} {
		t.Setenv(name, "")
	}
	i18n.SetDefault("en")
	dir := t.TempDir()
	url := "sqlite:///" + filepath.Join(dir, "test.db")
	conn, err := db.Open(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	// Like an installation from before a new database noted when it was made: the tests' files may be older
	if _, err := conn.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	settings, err := config.FromEnv(func(name string) (string, bool) {
		switch name {
		case "DATABASE_URL":
			return url, true
		case "DEFAULT_LANGUAGE":
			return "en", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	client := api.NewHubClient()
	login := auth.New(conn, client)
	login.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &World{
		T: t, DB: conn, Settings: settings, HubClient: client, Auth: login, Clock: &Clock{},
		Hub: fakehub.New(client, login.People.Forget),
	}
	w.AddToHub(Admin, "PARENT")
	// Every test starts like an installation from before the family hub
	w.Exec(`INSERT INTO users (id, username, role, has_allowance, privacy_enabled, is_active, settings, failed_logins,
		lockouts, wrong_pins, token_version) VALUES (?, ?, 'PARENT', 1, 0, 1, '{}', 0, 0, 0, 0)`, db.NewID(), Admin)
	// The default categories, without the presets (conftest.py)
	err = db.InTx(t.Context(), conn, func(tx *q.Queries) error {
		_, err := seed.Categories(t.Context(), tx, i18n.EN)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	deps := api.Deps{DB: conn, Settings: settings, Now: w.Clock.Now, Hub: client, Auth: login}
	for _, option := range options {
		option(&deps)
	}
	if deps.Scans == nil {
		deps.Scans = api.NewScans(deps)
	}
	w.Scans = deps.Scans
	// Before the database closes: nothing is read after the test
	t.Cleanup(func() {
		deps.Scans.Cancel()
		deps.Scans.Wait()
	})
	w.Handler = api.New(deps)
	return w
}

// DefaultLanguage sets DEFAULT_LANGUAGE for the rest of the test.
func (w *World) DefaultLanguage(lang string) {
	i18n.SetDefault(lang)
	w.T.Cleanup(func() { i18n.SetDefault("en") })
}

// Exec runs a statement on the world's database.
func (w *World) Exec(query string, args ...any) {
	w.T.Helper()
	if _, err := w.DB.Exec(query, args...); err != nil {
		w.T.Fatalf("%s: %v", query, err)
	}
}

// Row is the users row with this name.
func (w *World) Row(name string) q.User {
	w.T.Helper()
	var id string
	if err := w.DB.QueryRow("SELECT id FROM users WHERE username = ?", name).Scan(&id); err != nil {
		w.T.Fatalf("no user %q: %v", name, err)
	}
	return w.RowByID(id)
}

// RowByID is the users row with this id.
func (w *World) RowByID(id string) q.User {
	w.T.Helper()
	row, err := q.New(w.DB).UserByID(w.T.Context(), id)
	if err != nil {
		w.T.Fatalf("no user %s: %v", id, err)
	}
	return row
}

// AddToHub puts a person in the fake hub, speaking English, and returns their token. It changes nothing in the app
// until a request asks the hub.
func (w *World) AddToHub(name, role string, options ...fakehub.Option) string {
	return w.Hub.Add(name, role, append([]fakehub.Option{fakehub.Language("en")}, options...)...)
}

// AdminHeaders is admin_headers.
func (w *World) AdminHeaders() Headers { return Bearer(Token(Admin)) }

// Register is a family member added in the hub with access to the app, logged in. A child added this way has their own
// allowance, as a parent would switch it on; AddMember adds a dependent child.
func (w *World) Register(name, role string) Person {
	w.T.Helper()
	person := Person{Name: name, Headers: Bearer(w.AddToHub(name, role))}
	// The first request makes the app's row for the new person
	w.Client(person.Headers).Get(Base + "/me").Want(http.StatusOK)
	if role == "CHILD" {
		w.Exec("UPDATE users SET has_allowance = 1 WHERE username = ?", name)
	}
	return person
}

// AddMember is a dependent child (no Jugendlohn) in the hub with access to the app; returns their id in the app. by is
// a parent with access, when Admin has none.
func (w *World) AddMember(name string, by ...Headers) string {
	w.T.Helper()
	w.AddToHub(name, "CHILD")
	// Asked by a parent, so the list takes the new child over
	return w.UserID(append(by, w.AdminHeaders())[0], name)
}

// RemoveFromHub: the hub no longer lists the person for this app; their data stays, hidden.
func (w *World) RemoveFromHub(name string) { w.Hub.RemoveAccess(name) }

// RemoveIDFromHub is RemoveFromHub for a person known by their id in the app.
func (w *World) RemoveIDFromHub(id string) {
	w.T.Helper()
	w.RemoveFromHub(w.RowByID(id).Username.String)
}

// SetLanguage: the person (by their login headers) picks a language in the hub.
func (w *World) SetLanguage(headers Headers, language string) {
	w.Hub.SetLanguage(strings.TrimPrefix(headers["Authorization"], "Bearer tok-"), language)
}

// Login is the headers of a person the hub knows.
func (w *World) Login(name string) (Headers, bool) {
	if _, ok := w.Hub.Person(name); !ok {
		return nil, false
	}
	return Bearer(Token(name)), true
}

// UserID is the id of the person in the family list as `headers` see it.
func (w *World) UserID(headers Headers, name string) string {
	w.T.Helper()
	return w.find(w.Client(headers).Get(Base+"/users"), "username", name)["id"].(string)
}

// CategoryID is the category's id.
func (w *World) CategoryID(name string) string {
	w.T.Helper()
	return w.find(w.Client().Get(Base+"/categories"), "name", name)["id"].(string)
}

func (w *World) find(r *Response, key, value string) map[string]any {
	w.T.Helper()
	for _, item := range r.Want(http.StatusOK).List() {
		if item[key] == value {
			return item
		}
	}
	w.T.Fatalf("no %s %q in %s", key, value, r.Body)
	return nil
}

// CreateAccount makes a bank account and returns its id.
func (w *World) CreateAccount(headers Headers, name string) string {
	w.T.Helper()
	r := w.Client(headers).Post(Base+"/accounts", map[string]any{"name": name, "type": "BANK"})
	return r.Want(http.StatusOK).JSON()["id"].(string)
}

// Balance is the account's balance.
func (w *World) Balance(headers Headers, accountID string) float64 {
	w.T.Helper()
	return w.find(w.Client(headers).Get(Base+"/accounts"), "id", accountID)["balance"].(float64)
}

// AddTransaction books on the account; extra are more fields.
func (w *World) AddTransaction(headers Headers, account, category string, amount float64, extra map[string]any) *Response {
	w.T.Helper()
	body := map[string]any{"account_id": account, "category_id": category, "amount": amount}
	for name, value := range extra {
		body[name] = value
	}
	return w.Client(headers).Post(Base+"/transactions", body)
}

// CreateSplit makes a split; shares are user id: percent.
func (w *World) CreateSplit(headers Headers, name string, shares map[string]int) *Response {
	w.T.Helper()
	return w.Client(headers).Post(Base+"/splits", map[string]any{"name": name, "shares": shares})
}

// BalanceOf is what the parent is owed (positive) or owes (negative) in the common budget.
func (w *World) BalanceOf(headers Headers, userID string) float64 {
	w.T.Helper()
	for _, row := range w.Client(headers).Get(Base + "/common/balance").Want(http.StatusOK).List() {
		if row["user_id"] == userID {
			return row["amount"].(float64)
		}
	}
	return 0
}

// Client sends requests with its headers.
type Client struct {
	w       *World
	headers Headers
}

// Client is a client that sends these headers with every request.
func (w *World) Client(headers ...Headers) *Client { return &Client{w, Headers{}.With(headers...)} }

// Raw is a request body sent as it is, as JSON.
type Raw string

// Do sends a request; body (unless nil) goes as JSON, headers add to the client's.
func (c *Client) Do(method, path string, body any, headers ...Headers) *Response {
	c.w.T.Helper()
	var reader io.Reader
	switch b := body.(type) {
	case nil:
	case Raw:
		reader = strings.NewReader(string(b))
	default:
		raw, err := json.Marshal(body)
		if err != nil {
			c.w.T.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range c.headers.With(headers...) {
		req.Header.Set(name, value)
	}
	rec := httptest.NewRecorder()
	c.w.Handler.ServeHTTP(rec, req)
	return &Response{t: c.w.T, Status: rec.Code, Header: rec.Result().Header, Body: rec.Body.Bytes()}
}

// Get is Do with GET.
func (c *Client) Get(path string, headers ...Headers) *Response {
	c.w.T.Helper()
	return c.Do(http.MethodGet, path, nil, headers...)
}

// Post is Do with POST.
func (c *Client) Post(path string, body any, headers ...Headers) *Response {
	c.w.T.Helper()
	return c.Do(http.MethodPost, path, body, headers...)
}

// Put is Do with PUT.
func (c *Client) Put(path string, body any, headers ...Headers) *Response {
	c.w.T.Helper()
	return c.Do(http.MethodPut, path, body, headers...)
}

// Patch is Do with PATCH.
func (c *Client) Patch(path string, body any, headers ...Headers) *Response {
	c.w.T.Helper()
	return c.Do(http.MethodPatch, path, body, headers...)
}

// Delete is Do with DELETE.
func (c *Client) Delete(path string, headers ...Headers) *Response {
	c.w.T.Helper()
	return c.Do(http.MethodDelete, path, nil, headers...)
}

// Response is an answer of the app.
type Response struct {
	t      testing.TB
	Status int
	Header http.Header
	Body   []byte
}

// Want fails the test unless the answer has the status.
func (r *Response) Want(status int) *Response {
	r.t.Helper()
	if r.Status != status {
		r.t.Fatalf("got %d %s, want %d", r.Status, r.Body, status)
	}
	return r
}

// Decode reads the JSON body into v.
func (r *Response) Decode(v any) {
	r.t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		r.t.Fatalf("answer %d is not the JSON expected (%v): %s", r.Status, err, r.Body)
	}
}

// JSON is the body as a JSON object.
func (r *Response) JSON() map[string]any {
	r.t.Helper()
	var m map[string]any
	r.Decode(&m)
	return m
}

// List is the body as a JSON list of objects.
func (r *Response) List() []map[string]any {
	r.t.Helper()
	var l []map[string]any
	r.Decode(&l)
	return l
}

// Detail is the body's "detail".
func (r *Response) Detail() any {
	r.t.Helper()
	return r.JSON()["detail"]
}

// Code is the body's "code" ("" if none).
func (r *Response) Code() string {
	r.t.Helper()
	code, _ := r.JSON()["code"].(string)
	return code
}
