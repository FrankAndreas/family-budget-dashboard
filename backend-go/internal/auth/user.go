package auth

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
)

// The roles, as stored.
const (
	RoleParent = "PARENT"
	RoleChild  = "CHILD"
)

// User is a person's row in users (models.User), the columns the rules read. A flag stored as NULL is false, except
// IsActive: Python's rules ask "is False".
type User struct {
	ID       string
	Username string
	HubID    sql.NullInt64
	Role     string
	// HasAllowance: a child with Jugendlohn has own accounts and budgets (true for parents too)
	HasAllowance   bool
	PrivacyEnabled bool
	// IsActive: false once the family hub no longer lists the person for this app
	IsActive  bool
	StartView sql.NullString
	// Settings is the column's JSON text
	Settings sql.NullString
}

// FromRow is the person of a users row.
func FromRow(row q.User) *User {
	return &User{
		ID: row.ID, Username: row.Username.String, HubID: row.HubID, Role: row.Role.String,
		HasAllowance: row.HasAllowance.Bool, PrivacyEnabled: row.PrivacyEnabled.Bool,
		IsActive: !row.IsActive.Valid || row.IsActive.Bool, StartView: row.StartView, Settings: row.Settings,
	}
}

// IsParent is privacy.is_parent.
func (u *User) IsParent() bool { return u.Role == RoleParent }

// IsDependent is privacy.is_dependent: a child without own allowance, who has no accounts or budgets.
func (u *User) IsDependent() bool { return u.Role == RoleChild && !u.HasAllowance }

func (u *User) setting(key string) string {
	var settings map[string]any
	if u.Settings.Valid {
		_ = json.Unmarshal([]byte(u.Settings.String), &settings)
	}
	value, _ := settings[key].(string)
	return value
}

// Language is the person's (i18n.user_language): stored in settings, the default language if none was chosen.
func (u *User) Language() i18n.Lang {
	if lang := i18n.Lang(u.setting("language")); lang == i18n.DE || lang == i18n.EN {
		return lang
	}
	return i18n.Of(context.Background())
}

// Theme is the person's look as the hub sends it; the page falls back for one it doesn't know.
func (u *User) Theme() string {
	if theme := u.setting("theme"); theme != "" {
		return theme
	}
	return "aurora"
}
