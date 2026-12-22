package people_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/frankandreas/family-hub/go/hub"
	"github.com/frankandreas/family-hub/go/hub/fakehub"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/people"
)

// The request that started a refresh may hang up while the hub answers: what the hub said is still written.
func TestARefreshIsWrittenWhenTheClientHangsUp(t *testing.T) {
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	client := &hub.Client{DefaultAppKey: "budget"}
	refresher := &people.Refresher{DB: conn, Hub: client}
	token := fakehub.New(client, refresher.Forget).Add("Admin", "PARENT")
	hungUp, hangUp := context.WithCancel(t.Context())
	hangUp()
	if _, err := refresher.Refresh(hungUp, hub.Login{Token: token}, true); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := conn.QueryRow("SELECT count(*) FROM users WHERE username = 'Admin'").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d rows, %v", rows, err)
	}
}
