package ownership_test

// ownership.py has no tests of its own in Python (the routes that use it come with later tasks).

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/auth"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/finance"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ownership"
)

func setup(t *testing.T) (context.Context, *q.Queries, *sql.DB) {
	t.Helper()
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"INSERT INTO users (id, username, role, is_active, has_allowance) VALUES ('mum', 'mum', 'PARENT', 1, 1)",
		"INSERT INTO users (id, username, role, is_active, has_allowance) VALUES ('dad', 'dad', 'PARENT', 1, 1)",
		"INSERT INTO users (id, username, role, is_active, has_allowance) VALUES ('kid', 'kid', 'CHILD', 1, 0)",
		`INSERT INTO splits (id, name, shares) VALUES ('half', 'Half', '{"mum": 50, "dad": 50}')`,
		"INSERT INTO tags (id, name) VALUES ('velo', 'Velo')",
		"INSERT INTO tags (id, name) VALUES ('garden', 'Garden')",
		"INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('s', 'dad', 'mum', 'VIEW')",
	} {
		if _, err := conn.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	return i18n.With(t.Context(), i18n.EN), q.New(conn), conn
}

func person(t *testing.T, tx *q.Queries, id string) *auth.User {
	t.Helper()
	row, err := tx.UserByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return auth.FromRow(row)
}

// refusal is the status and text of err, 0 for none.
func refusal(t *testing.T, err error) (int, any) {
	t.Helper()
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Status, e.Detail
	}
	if err != nil {
		t.Fatal(err)
	}
	return 0, nil
}

func TestVisible(t *testing.T) {
	ctx, tx, _ := setup(t)
	mum := person(t, tx, "mum")
	for _, c := range []struct {
		owner, split string
		write, want  bool
	}{
		{"", "half", true, true}, {"mum", "", true, true}, {"dad", "", false, true}, {"dad", "", true, false},
		{"kid", "", true, true}, {"nobody", "", false, false}, {"", "", false, false}, {"nobody", "gone", true, true},
	} {
		got, err := ownership.Visible(ctx, tx, mum, c.owner, c.split, c.write)
		if err != nil || got != c.want {
			t.Errorf("%+v: %v %v", c, got, err)
		}
	}
}

func TestCheckOwner(t *testing.T) {
	ctx, tx, _ := setup(t)
	mum := person(t, tx, "mum")
	for _, c := range []struct {
		owner, split string
		status       int
		key          string
	}{
		{"mum", "", 0, ""}, {"", "half", 0, ""}, {"", "", 400, "owner_or_split"}, {"mum", "half", 400, "owner_or_split"},
		{"", "gone", 400, "split_not_found"}, {"dad", "", 403, "cant_manage_items"},
		{"nobody", "", 403, "cant_manage_items"},
	} {
		status, detail := refusal(t, ownership.CheckOwner(ctx, tx, mum, c.owner, c.split))
		var want any
		if c.key != "" {
			want = messages.Text(i18n.EN, c.key, nil)
		}
		if status != c.status || detail != want {
			t.Errorf("%+v: %d %v", c, status, detail)
		}
	}
}

func TestCheckTags(t *testing.T) {
	ctx, tx, _ := setup(t)
	got, err := ownership.CheckTags(ctx, tx, []string{"velo", "garden", "velo"})
	if err != nil || len(got) != 2 {
		t.Errorf("%v %v", got, err)
	}
	if got, err := ownership.CheckTags(ctx, tx, nil); err != nil || len(got) != 0 {
		t.Errorf("%v %v", got, err)
	}
	_, err = ownership.CheckTags(ctx, tx, []string{"velo", "gone"})
	if status, detail := refusal(t, err); status != 400 || detail != "Tag not found" {
		t.Errorf("%d %v", status, detail)
	}
}

func TestMonthlyShares(t *testing.T) {
	ctx, tx, _ := setup(t)
	for _, c := range []struct {
		owner, split string
		want         finance.Amounts
	}{
		{"", "half", finance.Amounts{{UserID: "mum", Amount: 50.01}, {UserID: "dad", Amount: 50.01}}},
		{"mum", "", finance.Amounts{{UserID: "mum", Amount: 100.015}}},
		{"mum", "gone", finance.Amounts{}},
		{"", "", finance.Amounts{}},
	} {
		got, err := ownership.MonthlyShares(ctx, tx, 100.015, c.owner, c.split)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: %v %v", c, got, err)
		}
	}
}
