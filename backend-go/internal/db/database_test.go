package db_test

// tests/test_database.py, as far as it needs no route: the rest is in pending-tests.txt and parity-exceptions.txt.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

// TestForeignKeys::test_enforced
func TestEnforced(t *testing.T) {
	conn := migrated(t)
	var on int
	if err := conn.QueryRow("PRAGMA foreign_keys").Scan(&on); err != nil || on != 1 {
		t.Fatalf("foreign_keys = %d, %v; want 1", on, err)
	}
	_, err := conn.Exec("INSERT INTO transactions (id, account_id, amount) VALUES ('t1', 'no-such-account', 1)")
	var sqlite sqlite3.Error
	if !errors.As(err, &sqlite) || sqlite.Code != sqlite3.ErrConstraint {
		t.Errorf("insert = %v, want a constraint error", err)
	}
}

// TestMigrations::test_start_up_twice
func TestStartUpTwice(t *testing.T) {
	conn := migrated(t)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	var version string
	if err := conn.QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil || version != db.Head {
		t.Errorf("version = %q, %v; want %s", version, err, db.Head)
	}
}

// TestMigrations::test_start_up_logs_broken_links
func TestStartUpLogsBrokenLinks(t *testing.T) {
	conn := migrated(t)
	// As an older version without enforcement could have left them
	exec(t, conn, "PRAGMA foreign_keys=OFF")
	exec(t, conn, "INSERT INTO budgets (id, user_id) VALUES ('b1', 'gone')")
	exec(t, conn, "PRAGMA foreign_keys=ON")
	logged := captureLog(t)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "budgets: 1 row") || strings.Contains(logged.String(), "1 rows") {
		t.Errorf("logged %q", logged)
	}
	// Two of a table are "rows"
	exec(t, conn, "PRAGMA foreign_keys=OFF")
	exec(t, conn, "INSERT INTO budgets (id, user_id) VALUES ('b2', 'gone')")
	exec(t, conn, "PRAGMA foreign_keys=ON")
	logged.Reset()
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logged.String(), "Broken links in the database: budgets: 2 rows") {
		t.Errorf("logged %q", logged)
	}
}

// test_sqlite_folder_is_created
func TestSqliteFolderIsCreated(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open("sqlite:///" + filepath.Join(dir, "new", "folder", "budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if info, err := os.Stat(filepath.Join(dir, "new", "folder")); err != nil || !info.IsDir() {
		t.Errorf("the folder: %v", err)
	}
	// In memory, or not SQLite: nothing is created (and this backend takes neither)
	t.Chdir(t.TempDir())
	for _, url := range []string{"sqlite://", "postgresql://host/db"} {
		if conn, err := db.Open(url); err == nil {
			conn.Close()
			t.Errorf("Open(%q) worked", url)
		}
	}
	if found, err := os.ReadDir("."); err != nil || len(found) != 0 {
		t.Errorf("created %v, %v", found, err)
	}
}
