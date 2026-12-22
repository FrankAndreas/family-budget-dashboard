package api

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

// Writes finish when the client hangs up: a request's context ends then, and a change must not end with it.
func TestAWriteFinishesWhenTheClientHangsUp(t *testing.T) {
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	hungUp, hangUp := context.WithCancel(t.Context())
	hangUp()
	s := &server{Deps: Deps{DB: conn}}
	err = s.write(hungUp, func(ctx context.Context, tx *q.Queries) error {
		return tx.InsertUser(ctx, q.InsertUserParams{ID: db.NewID()})
	})
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := conn.QueryRow("SELECT count(*) FROM users").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d rows, %v", rows, err)
	}
}
