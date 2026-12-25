package db_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/db"
)

func born(t *testing.T, u string) time.Time {
	t.Helper()
	conn, err := db.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	at, err := db.Born(t.Context(), conn)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func setBorn(t *testing.T, u, seconds string) {
	t.Helper()
	conn, err := db.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec("PRAGMA user_version = " + seconds); err != nil {
		t.Fatal(err)
	}
}

func TestANewDatabaseNotesWhenItWasMade(t *testing.T) {
	u := url(t.TempDir())
	if at := born(t, u); time.Since(at) < 0 || time.Since(at) > time.Minute {
		t.Error(at)
	}
	// A later start leaves it
	setBorn(t, u, "1700000000")
	if at := born(t, u); at.Unix() != 1700000000 {
		t.Error(at)
	}
	// One from before
	setBorn(t, u, "0")
	if at := born(t, u); !at.IsZero() {
		t.Error(at)
	}
}

// Restored into a new database, a backup is as old as the database it was made of.
func TestBackupAndRestoreKeepWhenItWasMade(t *testing.T) {
	for _, seconds := range []string{"1700000000", "0"} {
		u := withData(t)
		setBorn(t, u, seconds)
		want := born(t, u)
		copied := filepath.Join(t.TempDir(), "backup.db")
		if err := db.Backup(u, copied, nil); err != nil {
			t.Fatal(err)
		}
		other := url(t.TempDir())
		born(t, other)
		if err := db.Restore(other, copied, strings.NewReader("")); err != nil {
			t.Fatal(err)
		}
		if at := born(t, other); !at.Equal(want) {
			t.Errorf("%v, want %v", at, want)
		}
	}
}
