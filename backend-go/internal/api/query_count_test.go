package api_test

// tests/test_reconcile_states.py::test_accounts_list_loads_states_in_few_queries: the two routes, counted at the
// database's driver.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/api"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

// queriesRun counts the statements of the connections of the driver "sqlite3-counted".
var queriesRun atomic.Int64

type countedDriver struct{ sqlite3.SQLiteDriver }

func (d *countedDriver) Open(dsn string) (driver.Conn, error) {
	conn, err := d.SQLiteDriver.Open(dsn)
	if err != nil {
		return nil, err
	}
	return countedConn{conn.(*sqlite3.SQLiteConn)}, nil
}

type countedConn struct{ *sqlite3.SQLiteConn }

func (c countedConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	queriesRun.Add(1)
	return c.SQLiteConn.QueryContext(ctx, query, args)
}

func (c countedConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	queriesRun.Add(1)
	return c.SQLiteConn.ExecContext(ctx, query, args)
}

func init() { sql.Register("sqlite3-counted", &countedDriver{}) }

func TestAccountsListLoadsStatesInFewQueries(t *testing.T) {
	var counted *sql.DB
	w := apitest.New(t, func(deps *api.Deps) {
		path, _ := strings.CutPrefix(deps.Settings.DatabaseURL, "sqlite:///")
		conn, err := sql.Open("sqlite3-counted", "file:"+path+"?_foreign_keys=on&_busy_timeout=5000&_txlock=immediate")
		if err != nil {
			t.Fatal(err)
		}
		conn.SetMaxOpenConns(1)
		counted, deps.DB = conn, conn
	})
	t.Cleanup(func() { counted.Close() })
	mum := w.Register("mum", "PARENT").Headers
	account := ibanAccount(w, mum, "Bank", householdCH)
	velo := w.Client(mum).Post(base+"/tags", M{"name": "Velo"}).Want(200).JSON()["id"]
	lines := []statementLine{}
	for i := range 25 {
		lines = append(lines, bankLine(fmt.Sprintf("Zahlung %d", i), -5, fmt.Sprintf("2026-09-%02d", i+1)))
	}
	statement(w, mum, account, lines...)
	groceries := w.CategoryID("Groceries")
	for range 25 {
		receiptOf(w, mum, account, []M{
			item("Brot", 3, groceries, M{"tag_ids": []any{velo}}), item("Milch", 2, groceries),
		}).Want(200)
	}
	queriesRun.Store(0)
	w.Client(mum).Get(base + "/accounts").Want(200)
	listed := listedTx(w, mum, account, "?open=1")
	if len(listed) != 25 || len(sub(listed[0], "items")) != 2 {
		t.Fatalf("%d bookings", len(listed))
	}
	// Not one query per booking (50 bookings here)
	if n := queriesRun.Load(); n == 0 || n >= 40 {
		t.Errorf("%d queries", n)
	}
}
