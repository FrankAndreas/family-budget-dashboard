// Package auth is auth.py: who is logged in, by the family hub's login.
//
// At home the browser sends the hub's cookie hub_session (set for local.<domain>, so every family app gets it); tests
// and scripts may send the same token as Authorization: Bearer. The hub says whose login it is and whether they may use
// this app; the app's people come from the hub too (package people). The app is home-only.
package auth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/people"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

const (
	CookieName = "hub_session"
	// CSRFHeader: with the cookie, a change must carry this header. Another site can make the browser send the cookie
	// (sibling apps share the site), but not a custom header without this app allowing it.
	CSRFHeader = "X-Requested-With"
	CSRFValue  = "budget"
	// TunnelHeader: Cloudflare sets it on everything through its tunnel. A hub login arriving from outside can only be
	// a stolen home cookie, so such a request is never logged in.
	TunnelHeader = "Cf-Connecting-Ip"
	// RenewHeader: the hub login is in its last week; the page sends the browser once through the hub, which renews it.
	RenewHeader = "X-Hub-Renew"
)

var safeMethods = map[string]bool{http.MethodGet: true, http.MethodHead: true, http.MethodOptions: true}

// childRoutes are all a dependent child (no Jugendlohn) may ask: who they are, and their own costs. Every other route
// behind the login is closed to them.
var childRoutes = map[string]bool{"GET /api/v1/me": true, "GET /api/v1/my-costs": true}

// wait is how long a request waits for another's refresh (hub.TIMEOUT_SECONDS).
const wait = hub.TimeoutSeconds * time.Second

type forcedKey struct {
	person int
	login  string // hub.Key of the login
}

// Auth resolves the requests' logins. It owns the app's Refresher and the memory of forced refreshes, so each test
// starts afresh.
type Auth struct {
	DB     *sql.DB
	Hub    *hub.Client
	People *people.Refresher
	Log    *slog.Logger // nil: slog.Default()

	mu sync.Mutex
	// The login theme a people refresh was last forced for, per person and login: one person's logins on several
	// devices can carry different looks and mustn't take turns forcing (family-sized, so never pruned)
	forcedFor map[forcedKey]string
}

// New is the login of the app's database, asked through client.
func New(conn *sql.DB, client *hub.Client) *Auth {
	return &Auth{DB: conn, Hub: client, People: &people.Refresher{DB: conn, Hub: client}}
}

func (a *Auth) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

// Forget drops the memory of forced refreshes (tests).
func (a *Auth) Forget() {
	a.mu.Lock()
	a.forcedFor = nil
	a.mu.Unlock()
}

// RequestToken is the hub token of the request (empty: none), and whether it came as the cookie.
func RequestToken(r *http.Request) (token string, fromCookie bool) {
	scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "bearer") && pytext.Strip(value) != "" {
		return pytext.Strip(value), false
	}
	// Starlette keeps the last of two cookies of a name
	for _, cookie := range r.Cookies() {
		if cookie.Name == CookieName {
			token = cookie.Value
		}
	}
	return token, token != ""
}

// session is a checked request: the person, their login (for another hub call) and the request's language from now on.
type session struct {
	user  *User
	login hub.Login
	lang  i18n.Lang
	renew bool
}

// resolve is auth._resolve. The refusals come in this order: 401 not_logged_in, 403 csrf, 503 hub_unavailable, 401
// (no hub login), 403 no_access, 403 read_only_child, in the context's language (the browser's). The hub is asked
// outside any transaction.
func (a *Auth) resolve(r *http.Request) (session, error) {
	ctx := r.Context()
	notLoggedIn := func() error {
		err := messages.Coded(ctx, http.StatusUnauthorized, "not_logged_in")
		var e *apierr.Error
		if errors.As(err, &e) {
			e.Headers = http.Header{"Www-Authenticate": {"Bearer"}}
		}
		return err
	}
	if _, outside := r.Header[TunnelHeader]; outside {
		return session{}, notLoggedIn()
	}
	token, fromCookie := RequestToken(r)
	if token == "" {
		return session{}, notLoggedIn()
	}
	if fromCookie && !safeMethods[r.Method] && r.Header.Get(CSRFHeader) != CSRFValue {
		return session{}, messages.Coded(ctx, http.StatusForbidden, "csrf")
	}
	login := hub.Login{Token: token}

	found, err := a.Hub.Session(login)
	var user *User
	if err == nil {
		if found.Person == nil {
			return session{}, notLoggedIn()
		}
		if !found.Access {
			return session{}, messages.Coded(ctx, http.StatusForbidden, "no_access")
		}
		user, err = a.person(ctx, login, *found.Person)
	}
	if errors.Is(err, hub.ErrUnavailable) {
		a.log().Warn("The family hub can't be reached", "error", err)
		return session{}, messages.Coded(ctx, http.StatusServiceUnavailable, "hub_unavailable")
	}
	if err != nil {
		return session{}, err
	}
	if user == nil {
		return session{}, messages.Coded(ctx, http.StatusForbidden, "no_access")
	}
	if user.IsDependent() && !childRoutes[r.Method+" "+r.URL.Path] {
		return session{}, messages.Coded(ctx, http.StatusForbidden, "read_only_child")
	}
	// The hub's language, which may be newer than the row's
	lang := i18n.Lang(found.Person.Language)
	if lang != i18n.DE && lang != i18n.EN {
		lang = user.Language()
	}
	return session{user: user, login: login, lang: lang, renew: found.Renew}, nil
}

// person is the row of the hub's person (nil: the hub doesn't list them for this app), after the refreshes their
// request calls for.
func (a *Auth) person(ctx context.Context, login hub.Login, person hub.Person) (*User, error) {
	key := forcedKey{person.ID, hub.Key(login)}
	if _, err := a.People.Refresh(ctx, login, false); err != nil {
		return nil, err
	}
	user, err := a.active(ctx, person.ID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		// Given access a moment ago: the people kept here are older than that
		if _, err := a.People.Refresh(ctx, login, true); err != nil {
			return nil, err
		}
		if user, err = a.active(ctx, person.ID); err != nil {
			return nil, err
		}
	}
	switch {
	case user == nil:
		// Another request of theirs was refreshing at the same moment: wait for it, then look again
		a.People.WaitForRunning(ctx, wait)
		return a.active(ctx, person.ID)
	case user.Theme() != person.Theme && !a.forced(key, person.Theme):
		// The look picked in the hub a moment ago. The kept login can also be older than the people: during an outage
		// the person kept here still answers. Once per person and login theme: when the login is the older one, another
		// refresh can't settle it
		ran, err := a.People.Refresh(ctx, login, true)
		if errors.Is(err, hub.ErrUnavailable) {
			ran = true
		} else if err != nil {
			return nil, err
		}
		if ran {
			a.setForced(key, person.Theme)
		} else {
			// Skipped, another refresh is running and may have fetched before the change: wait, and force again at the
			// next request
			a.People.WaitForRunning(ctx, wait)
		}
		row, err := q.New(a.DB).UserByID(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		return FromRow(row), nil
	case user.Theme() == person.Theme:
		// Settled: a look set back to an earlier one must be forced anew
		a.settled(key)
	}
	return user, nil
}

func (a *Auth) active(ctx context.Context, hubID int) (*User, error) {
	row, err := q.New(a.DB).ActiveUserByHubID(ctx, sql.NullInt64{Int64: int64(hubID), Valid: true})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return FromRow(row), nil
}

func (a *Auth) forced(key forcedKey, theme string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	was, ok := a.forcedFor[key]
	return ok && was == theme
}

func (a *Auth) setForced(key forcedKey, theme string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.forcedFor == nil {
		a.forcedFor = map[forcedKey]string{}
	}
	a.forcedFor[key] = theme
}

func (a *Auth) settled(key forcedKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.forcedFor, key)
}

type sessionKey struct{}

// From is the person LoggedIn or Optional resolved for the request (nil: nobody is logged in).
func From(ctx context.Context) *User {
	s, _ := ctx.Value(sessionKey{}).(session)
	return s.user
}

// LoginFrom is the hub login of the person From gives, for a handler that asks the hub itself.
func LoginFrom(ctx context.Context) hub.Login {
	s, _ := ctx.Value(sessionKey{}).(session)
	return s.login
}

// admit hands a checked request on: the person in the context, which speaks their language from here on.
func admit(ctx huma.Context, s session, next func(huma.Context)) {
	ctx = huma.WithContext(ctx, i18n.With(context.WithValue(ctx.Context(), sessionKey{}, s), s.lang))
	if s.renew {
		ctx = &renewing{ctx}
	}
	next(ctx)
}

// LoggedIn is the operation middleware of the routes behind the login (get_current_user_from_token). It runs before the
// parameters and the body are read, so the login's refusals come first.
func (a *Auth) LoggedIn(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		r, _ := humago.Unwrap(ctx)
		s, err := a.resolve(r.WithContext(ctx.Context()))
		if err != nil {
			apierr.Write(api, ctx, err)
			return
		}
		admit(ctx, s, next)
	}
}

// Optional is the operation middleware of the routes open to everyone that speak a logged-in person's language
// (get_optional_user): without a valid login, From is nil.
func (a *Auth) Optional(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		r, _ := humago.Unwrap(ctx)
		if token, _ := RequestToken(r); token == "" {
			next(ctx)
			return
		}
		s, err := a.resolve(r.WithContext(ctx.Context()))
		var refused *apierr.Error
		switch {
		case errors.As(err, &refused):
			next(ctx)
		case err != nil:
			apierr.Write(api, ctx, err)
		default:
			admit(ctx, s, next)
		}
	}
}

// Parent is the operation middleware of the routes only parents use (require_parent: common budget, investments,
// planned costs). It follows LoggedIn.
func (a *Auth) Parent(api huma.API) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		user := From(ctx.Context())
		if user == nil {
			apierr.Write(api, ctx, errors.New("auth: Parent without LoggedIn"))
			return
		}
		if !user.IsParent() {
			apierr.Write(api, ctx, messages.Error(ctx.Context(), http.StatusForbidden, "common_parents_only", nil))
			return
		}
		next(ctx)
	}
}

// renewing adds X-Hub-Renew to an answer that went well, as FastAPI does: an error answer doesn't ask for the renewal
// (the next request will).
type renewing struct{ inner }

// inner names the embedded context otherwise than Context, which huma.Context has as a method
type inner = huma.Context

func (c *renewing) SetStatus(code int) {
	if code < http.StatusBadRequest {
		c.inner.SetHeader(RenewHeader, "1")
	}
	c.inner.SetStatus(code)
}

// Unwrap lets humago.Unwrap reach the request.
func (c *renewing) Unwrap() huma.Context { return c.inner }
