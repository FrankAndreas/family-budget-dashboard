package privacy_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/privacy"
)

type person struct {
	Role           string
	HasAllowance   *bool `json:"has_allowance"`
	PrivacyEnabled *bool `json:"privacy_enabled"`
	IsActive       *bool `json:"is_active"`
}

// answer is [status, detail] of a check: 200 for none refused.
type answer struct {
	Status int
	Detail string
}

func (a *answer) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, &[]any{&a.Status, &a.Detail})
}

func answered(t *testing.T, err error) answer {
	t.Helper()
	if err == nil {
		return answer{Status: 200}
	}
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Code != "" {
		t.Fatal(err)
	}
	return answer{refused.Status, refused.Detail.(string)}
}

type accessCase struct {
	Me, Target     person
	Share          string
	Self, List     bool
	Level          string
	ReadUser       answer `json:"read_user"`
	WriteUser      answer `json:"write_user"`
	ReadAccount    answer `json:"read_account"`
	WriteAccount   answer `json:"write_account"`
	ReadNobodys    answer `json:"read_nobodys"`
	MissingUser    answer `json:"missing_user"`
	MissingAccount answer `json:"missing_account"`
	Accounts       []string
	Parents        []string
}

// TestAccessTable: who asks × whose money (role, Jugendlohn, privacy, removed, NULL columns) × what was shared,
// against privacy.py's answers.
func TestAccessTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/access.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct{ Cases []accessCase }
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) < 300 {
		t.Fatal(len(table.Cases), err)
	}
	conn, err := db.Open("sqlite:///:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	ctx := i18n.With(context.Background(), i18n.EN)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	levels := map[privacy.Level]string{privacy.None: "", privacy.View: "VIEW", privacy.Edit: "EDIT", privacy.Own: "OWN"}
	for _, c := range table.Cases {
		exec("DELETE FROM shares")
		exec("DELETE FROM accounts")
		exec("DELETE FROM users")
		add := func(id string, p person) {
			exec("INSERT INTO users (id, username, role, has_allowance, privacy_enabled, is_active) VALUES (?, ?, ?, ?, ?, ?)",
				id, id, p.Role, p.HasAllowance, p.PrivacyEnabled, p.IsActive)
		}
		add("me", c.Me)
		whose := "me"
		if !c.Self {
			add("target", c.Target)
			whose = "target"
		}
		exec("INSERT INTO accounts (id, user_id, name, type) VALUES ('account', ?, 'Bank', 'BANK')", whose)
		exec("INSERT INTO accounts (id, user_id, name, type) VALUES ('nobodys', NULL, 'Old', 'BANK')")
		if c.Share != "" {
			exec("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('s', ?, 'me', ?)", whose, c.Share)
		}
		if !c.Self {
			// The other way round says nothing about what "me" may do
			exec("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('r', 'me', 'target', 'EDIT')")
		}
		tx := q.New(conn)
		get := func(id string) *auth.User {
			row, err := tx.UserByID(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			return auth.FromRow(row)
		}
		me, target := get("me"), get(whose)
		level, err := privacy.Access(ctx, tx, me, target)
		if err != nil {
			t.Fatal(err)
		}
		user := func(id string, write bool) answer {
			_, err := privacy.CheckUser(ctx, tx, me, id, write)
			return answered(t, err)
		}
		account := func(id string, write bool) answer {
			_, err := privacy.CheckAccount(ctx, tx, me, id, write)
			return answered(t, err)
		}
		got := accessCase{
			Me: c.Me, Target: c.Target, Share: c.Share, Self: c.Self,
			Level: levels[level], List: privacy.CanList(me, target),
			ReadUser: user(whose, false), WriteUser: user(whose, true),
			ReadAccount: account("account", false), WriteAccount: account("account", true),
			ReadNobodys: account("nobodys", false), MissingUser: user("gone", false), MissingAccount: account("gone", false),
			Accounts: []string{}, Parents: []string{},
		}
		accounts, err := privacy.AccessibleAccounts(ctx, tx, me)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range accounts {
			got.Accounts = append(got.Accounts, a.ID)
		}
		parents, err := privacy.ActiveParents(ctx, tx)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range parents {
			got.Parents = append(got.Parents, p.ID)
		}
		slices.Sort(got.Accounts)
		slices.Sort(got.Parents)
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(c)
		if string(a) != string(b) {
			t.Fatalf("me %s, target %s, share %q:\n got %s\nwant %s", show(c.Me), show(c.Target), c.Share, a, b)
		}
	}
}

func show(p person) string {
	raw, _ := json.Marshal(p)
	return string(raw)
}

func TestParentsOnly(t *testing.T) {
	ctx := i18n.With(context.Background(), i18n.EN)
	child := &auth.User{Role: auth.RoleChild}
	if got := answered(t, privacy.ParentsOnly(ctx, child, "only_parents_emails")); got != (answer{403, "Only parents can manage e-mail addresses"}) {
		t.Errorf("%v", got)
	}
	if err := privacy.ParentsOnly(ctx, &auth.User{Role: auth.RoleParent, IsActive: true, HubID: sql.NullInt64{}}, "only_parents_emails"); err != nil {
		t.Error(err)
	}
}
