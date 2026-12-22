package api

// users_api.py and start_view.py: the family members as this app knows them (the hub has name, role and PIN), privacy
// and sharing, and deleting the data of the removed.

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"

	"github.com/frankandreas/family-hub/go/hub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/people"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
)

// User is schemas.User: a person as the API answers them.
type User struct {
	Username       string  `json:"username"`
	Role           string  `json:"role" enum:"PARENT,CHILD"`
	PrivacyEnabled bool    `json:"privacy_enabled"`
	HasAllowance   bool    `json:"has_allowance"`
	ID             string  `json:"id"`
	IsActive       bool    `json:"is_active"`
	Language       string  `json:"language"`
	Theme          string  `json:"theme"`
	StartView      *string `json:"start_view" nullable:"true"`
}

func userOf(u *auth.User) User {
	out := User{
		Username: u.Username, Role: u.Role, PrivacyEnabled: u.PrivacyEnabled, HasAllowance: u.HasAllowance, ID: u.ID,
		IsActive: u.IsActive, Language: string(u.Language()), Theme: u.Theme(),
	}
	if u.StartView.Valid {
		out.StartView = &u.StartView.String
	}
	return out
}

// RemovedUser is someone the family hub no longer lists for this app, whose data a parent may delete.
type RemovedUser struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role" enum:"PARENT,CHILD"`
}

// StartView is the person's choice; null or none goes back to the default. It takes no other key (strictBodies).
type StartView struct {
	StartView *string `json:"start_view,omitempty" nullable:"true" enum:"overview,analytics,common,budgets,bills,wishes,investments"`
}

// parentViews are the sub-tabs a child doesn't see. Common also needs a second parent, who may come later, so a parent
// may choose it and the app falls back to Accounts meanwhile.
var parentViews = []string{"common", "bills", "investments"}

// UserUpdate is what only this app knows about a person; name, role, PIN and who is in come from the family hub. It
// takes no other key (strictBodies). Null says nothing.
type UserUpdate struct {
	PrivacyEnabled *bool `json:"privacy_enabled,omitempty" nullable:"true"`
	HasAllowance   *bool `json:"has_allowance,omitempty" nullable:"true"`
}

// ShareSet is what the person lets a parent do with their money.
type ShareSet struct {
	Level string `json:"level" enum:"NONE,VIEW,EDIT"`
}

// Share is who sees whose money.
type Share struct {
	OwnerID   string `json:"owner_id"`
	GranteeID string `json:"grantee_id"`
	Level     string `json:"level" enum:"NONE,VIEW,EDIT"`
}

type userBody struct{ Body User }

// loggedIn is an operation behind the login.
func (s *server) loggedIn(id, method, path string) huma.Operation {
	return huma.Operation{
		OperationID: id, Method: method, Path: path, Middlewares: huma.Middlewares{s.Auth.LoggedIn(s.api)},
	}
}

// write runs a change in one transaction, which ends even when the client hangs up.
func (s *server) write(ctx context.Context, change func(ctx context.Context, tx *q.Queries) error) error {
	ctx = context.WithoutCancel(ctx)
	return db.InTx(ctx, s.DB, func(tx *q.Queries) error { return change(ctx, tx) })
}

// reread is the person's row as it is now.
func reread(ctx context.Context, tx *q.Queries, id string) (*auth.User, error) {
	row, err := tx.UserByID(ctx, id)
	if err != nil {
		return nil, err
	}
	return auth.FromRow(row), nil
}

func (s *server) userRoutes() {
	huma.Register(s.api, s.loggedIn("read_users", http.MethodGet, "/api/v1/users"), s.readUsers)
	huma.Register(s.api, s.loggedIn("read_users_me", http.MethodGet, "/api/v1/me"),
		func(ctx context.Context, _ *struct{}) (*userBody, error) {
			return &userBody{userOf(auth.From(ctx))}, nil
		})
	huma.Register(s.api, s.loggedIn("update_start_view", http.MethodPut, "/api/v1/me/start-view"), s.updateStartView)
	huma.Register(s.api, s.loggedIn("update_user", http.MethodPut, "/api/v1/users/{user_id}"), s.updateUser)
	huma.Register(s.api, huma.Operation{OperationID: "hub_login", Method: http.MethodGet, Path: "/api/v1/hub"},
		func(context.Context, *struct{}) (*struct {
			Body struct {
				LoginURL string `json:"login_url"`
			}
		}, error) {
			out := &struct {
				Body struct {
					LoginURL string `json:"login_url"`
				}
			}{}
			out.Body.LoginURL = s.Hub.PublicURL()
			return out, nil
		})
	huma.Register(s.api, s.loggedIn("removed_users", http.MethodGet, "/api/v1/users/removed"), s.removedUsers)
	huma.Register(s.api, s.loggedIn("delete_user", http.MethodDelete, "/api/v1/users/{user_id}"), s.deleteUser)
	huma.Register(s.api, s.parentsOnly("list_owned_items", http.MethodGet, "/api/v1/users/{user_id}/items"),
		s.listOwnedItems)
	huma.Register(s.api, s.loggedIn("update_privacy", http.MethodPatch, "/api/v1/me/privacy"), s.updatePrivacy)
	huma.Register(s.api, s.loggedIn("get_shares", http.MethodGet, "/api/v1/shares"), s.getShares)
	huma.Register(s.api, s.loggedIn("set_share", http.MethodPut, "/api/v1/shares/{grantee_id}"), s.setShare)
}

// readUsers lists the people the family hub lists for this app; removed ones stay hidden with their data.
func (s *server) readUsers(ctx context.Context, _ *struct{}) (*struct{ Body []User }, error) {
	me := auth.From(ctx)
	tx := q.New(s.DB)
	// A parent looking at the family (Settings) sees the hub's list as it is now, not up to a minute old
	if me.IsParent() {
		ran, err := s.Auth.People.Refresh(ctx, auth.LoginFrom(ctx), true)
		if errors.Is(err, hub.ErrUnavailable) {
			return nil, messages.Coded(ctx, http.StatusServiceUnavailable, "hub_unavailable")
		}
		if err != nil {
			return nil, err
		}
		if !ran {
			// Another request's refresh is running (the page asks twice at once): its list, not the one kept here,
			// which may still have someone the hub removed
			s.Auth.People.WaitForRunning(ctx, hub.TimeoutSeconds*time.Second)
		}
		// The refresh may have changed who is asking: a parent turned child sees a child's list
		if me, err = reread(ctx, tx, me.ID); err != nil {
			return nil, err
		}
	}
	rows, err := tx.ActiveUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []User }{}
	for _, row := range rows {
		if person := auth.FromRow(row); privacy.CanList(me, person) {
			out.Body = append(out.Body, userOf(person))
		}
	}
	return out, nil
}

func (s *server) updateStartView(ctx context.Context, in *struct{ Body StartView }) (*userBody, error) {
	me, key := auth.From(ctx), in.Body.StartView
	if key != nil && slices.Contains(parentViews, *key) && !me.IsParent() {
		return nil, messages.Coded(ctx, http.StatusForbidden, "start_view_parents_only")
	}
	var view sql.NullString
	if key != nil {
		view = sql.NullString{String: *key, Valid: true}
	}
	out := &userBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		if err := tx.SetStartView(ctx, q.SetStartViewParams{StartView: view, ID: me.ID}); err != nil {
			return err
		}
		person, err := reread(ctx, tx, me.ID)
		if err == nil {
			out.Body = userOf(person)
		}
		return err
	})
	return out, err
}

// updateUser sets what only this app knows about a person: Jugendlohn and privacy.
func (s *server) updateUser(ctx context.Context, in *struct {
	UserID string `path:"user_id"`
	Body   UserUpdate
}) (*userBody, error) {
	me, update := auth.From(ctx), in.Body
	if err := privacy.ParentsOnly(ctx, me, "only_parents_update_users"); err != nil {
		return nil, err
	}
	out := &userBody{}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		target, err := tx.UserByID(ctx, in.UserID)
		if errors.Is(err, sql.ErrNoRows) {
			return messages.Error(ctx, http.StatusNotFound, "user_not_found", nil)
		}
		if err != nil {
			return err
		}
		changes := func(new *bool, old sql.NullBool) bool { return new != nil && (!old.Valid || *new != old.Bool) }
		// Privacy is the person's own switch: a parent can't end a child's privacy mode
		if changes(update.PrivacyEnabled, target.PrivacyEnabled) && target.ID != me.ID {
			return messages.Error(ctx, http.StatusForbidden, "own_privacy_only", nil)
		}
		if changes(update.HasAllowance, target.HasAllowance) {
			if target.Role.String != auth.RoleChild {
				return messages.Error(ctx, http.StatusBadRequest, "allowance_children_only", nil)
			}
			if !*update.HasAllowance {
				accounts, err := tx.AccountsOfUser(ctx, sql.NullString{String: target.ID, Valid: true})
				if err != nil {
					return err
				}
				if len(accounts) > 0 {
					return messages.Error(ctx, http.StatusBadRequest, "delete_child_accounts_first", nil)
				}
			}
		}
		flags := q.SetUserFlagsParams{HasAllowance: target.HasAllowance, PrivacyEnabled: target.PrivacyEnabled, ID: target.ID}
		if update.HasAllowance != nil {
			flags.HasAllowance = sql.NullBool{Bool: *update.HasAllowance, Valid: true}
		}
		if update.PrivacyEnabled != nil {
			flags.PrivacyEnabled = sql.NullBool{Bool: *update.PrivacyEnabled, Valid: true}
		}
		if err := tx.SetUserFlags(ctx, flags); err != nil {
			return err
		}
		person, err := reread(ctx, tx, target.ID)
		if err == nil {
			out.Body = userOf(person)
		}
		return err
	})
	return out, err
}

// removedUsers lists the people the family hub no longer lists for this app: their data is kept until a parent deletes
// it here.
func (s *server) removedUsers(ctx context.Context, _ *struct{}) (*struct{ Body []RemovedUser }, error) {
	if err := privacy.ParentsOnly(ctx, auth.From(ctx), "only_parents_delete_users"); err != nil {
		return nil, err
	}
	rows, err := q.New(s.DB).RemovedUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := &struct{ Body []RemovedUser }{}
	for _, row := range rows {
		out.Body = append(out.Body, RemovedUser{ID: row.ID, Username: row.Username.String, Role: row.Role.String})
	}
	return out, nil
}

type privacyOutput struct {
	Body struct {
		Message        string `json:"message"`
		PrivacyEnabled bool   `json:"privacy_enabled"`
	}
}

// updatePrivacy is a child's own privacy switch. The body is any object, as in Python, so who may is asked before what
// was sent.
func (s *server) updatePrivacy(ctx context.Context, in *struct{ Body map[string]any }) (*privacyOutput, error) {
	me := auth.From(ctx)
	if me.Role != auth.RoleChild {
		return nil, messages.Error(ctx, http.StatusForbidden, "privacy_children_only", nil)
	}
	enabled := me.PrivacyEnabled
	// Null, as no key, says nothing
	given := in.Body["privacy_enabled"]
	if given != nil {
		value, ok := given.(bool)
		if !ok {
			return nil, huma.Error422UnprocessableEntity("validation failed",
				&huma.ErrorDetail{Location: "body.privacy_enabled", Message: validation.MsgExpectedBoolean})
		}
		enabled = value
	}
	out := &privacyOutput{}
	out.Body.Message, out.Body.PrivacyEnabled = "Privacy settings updated", enabled
	if given == nil {
		return out, nil
	}
	return out, s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		row, err := tx.UserByID(ctx, me.ID)
		if err != nil {
			return err
		}
		return tx.SetUserFlags(ctx, q.SetUserFlagsParams{
			HasAllowance: row.HasAllowance, PrivacyEnabled: sql.NullBool{Bool: enabled, Valid: true}, ID: me.ID,
		})
	})
}

// getShares lists what the person shared, and what was shared with them; not with people removed in the hub.
func (s *server) getShares(ctx context.Context, _ *struct{}) (*struct{ Body []Share }, error) {
	tx := q.New(s.DB)
	shares, err := tx.SharesOfPerson(ctx, sql.NullString{String: auth.From(ctx).ID, Valid: true})
	if err != nil {
		return nil, err
	}
	rows, err := tx.ActiveUsers(ctx)
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	for _, row := range rows {
		active[row.ID] = true
	}
	out := &struct{ Body []Share }{}
	for _, share := range shares {
		if active[share.OwnerID.String] && active[share.GranteeID.String] {
			out.Body = append(out.Body, Share{share.OwnerID.String, share.GranteeID.String, share.Level.String})
		}
	}
	return out, nil
}

func (s *server) setShare(ctx context.Context, in *struct {
	GranteeID string `path:"grantee_id"`
	Body      ShareSet
}) (*struct{ Body ShareSet }, error) {
	me := auth.From(ctx)
	if me.IsDependent() {
		return nil, messages.Error(ctx, http.StatusForbidden, "nothing_to_share_without_allowance", nil)
	}
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		grantee, err := tx.UserByID(ctx, in.GranteeID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || grantee.Role.String != auth.RoleParent || grantee.ID == me.ID {
			return messages.Error(ctx, http.StatusBadRequest, "share_with_parent_only", nil)
		}
		owner, to := sql.NullString{String: me.ID, Valid: true}, sql.NullString{String: grantee.ID, Valid: true}
		if err := tx.DeleteShare(ctx, q.DeleteShareParams{OwnerID: owner, GranteeID: to}); err != nil {
			return err
		}
		// No row means "none" for a parent's finances but "view" for a child's, so a child's NONE is stored
		if in.Body.Level == "NONE" && me.Role != auth.RoleChild {
			return nil
		}
		return tx.InsertShare(ctx, q.InsertShareParams{
			ID: db.NewID(), OwnerID: owner, GranteeID: to, Level: sql.NullString{String: in.Body.Level, Valid: true},
		})
	})
	return &struct{ Body ShareSet }{in.Body}, err
}

// ItemDecision is where an investment or yearly bill goes: "owner:<user id>", "split:<split id>" or "delete".
type ItemDecision struct {
	Kind string `json:"kind" enum:"asset,planned"`
	ID   string `json:"id"`
	To   string `json:"to"`
}

// MemberRemoval is what a parent decided about the person's things.
type MemberRemoval struct {
	Items nonNull[[]ItemDecision] `json:"items,omitempty"`
}

// removalBody is MemberRemoval, or null as no body says (Optional in Python).
type removalBody struct{ *MemberRemoval }

// Schema implements huma.SchemaProvider.
func (removalBody) Schema(r huma.Registry) *huma.Schema {
	removal := r.Schema(reflect.TypeFor[MemberRemoval](), true, "")
	return &huma.Schema{AnyOf: []*huma.Schema{removal, {Type: "null"}}}
}

// deleteUser deletes the data of someone the family hub no longer lists, in one transaction; the receipt files of
// their bookings go after it. Their investments and yearly bills go where the parent decided (409 lists any without a
// decision).
func (s *server) deleteUser(ctx context.Context, in *struct {
	UserID string       `path:"user_id"`
	Body   *removalBody `required:"false"`
}) (*userBody, error) {
	if err := privacy.ParentsOnly(ctx, auth.From(ctx), "only_parents_delete_users"); err != nil {
		return nil, err
	}
	var decisions []ownership.Decision
	if in.Body != nil && in.Body.MemberRemoval != nil {
		for _, d := range in.Body.Items.V {
			decisions = append(decisions, ownership.Decision{Kind: d.Kind, ID: d.ID, To: d.To})
		}
	}
	out := &userBody{}
	var files []string
	err := s.write(ctx, func(ctx context.Context, tx *q.Queries) error {
		target, err := tx.UserByID(ctx, in.UserID)
		if errors.Is(err, sql.ErrNoRows) {
			return messages.Error(ctx, http.StatusNotFound, "user_not_found", nil)
		}
		if err != nil {
			return err
		}
		// Only people the family hub no longer lists: an active family member's data is never deleted by mistake
		if target.IsActive.Bool {
			return messages.Error(ctx, http.StatusConflict, "still_in_hub", nil)
		}
		out.Body = userOf(auth.FromRow(target))
		if err := ownership.ApplyDecisions(ctx, tx, target.ID, decisions); err != nil {
			return err
		}
		files, err = people.Delete(ctx, tx, target.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.removeFiles(files)
	// Nothing is kept of the people as they were: the next request asks the hub again
	s.Auth.People.Forget()
	return out, nil
}

// listOwnedItems is what a person owns, for deciding where it goes when their data is deleted: of someone removed in
// the family hub (any parent may delete their data), or of someone whose money this parent sees.
func (s *server) listOwnedItems(ctx context.Context, in *struct {
	UserID string `path:"user_id"`
}) (*struct{ Body []ownership.OwnedItem }, error) {
	out := &struct{ Body []ownership.OwnedItem }{}
	err := db.InTx(ctx, s.DB, func(tx *q.Queries) error {
		row, err := tx.UserByID(ctx, in.UserID)
		if errors.Is(err, sql.ErrNoRows) {
			return messages.Error(ctx, http.StatusNotFound, "user_not_found", nil)
		}
		if err != nil {
			return err
		}
		if !row.IsActive.Valid || row.IsActive.Bool {
			level, err := privacy.Access(ctx, tx, auth.From(ctx), auth.FromRow(row))
			if err != nil {
				return err
			}
			if level == privacy.None {
				return messages.Error(ctx, http.StatusForbidden, "no_access_to_person", nil)
			}
		}
		out.Body, err = ownership.OwnedItems(ctx, tx, row.ID)
		return err
	})
	return out, err
}
