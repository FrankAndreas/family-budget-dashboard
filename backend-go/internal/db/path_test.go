package db_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

// SQLite reads a "file:" address as a URI: "%" starts an escape, "?" the options and "#" a fragment. A path with one of
// them must still name its own file, or a new, empty database is made beside the receipts. So must the folder of the
// temporary copies of Backup and Restore.
func TestPathsWithSpecialCharacters(t *testing.T) {
	for _, name := range []string{"a b", "a%41", "a?b", "a#b"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			temporary := filepath.Join(dir, "tmp "+name)
			if err := os.MkdirAll(temporary, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMPDIR", temporary)
			path := filepath.Join(dir, name+".db")
			u := "sqlite:///" + path

			conn, err := db.Open(u)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := db.Setup(conn); err != nil {
				t.Fatal(err)
			}
			exec(t, conn, "CREATE TABLE marker (name TEXT)")
			wantEntries(t, dir, name+".db", "tmp "+name)

			var backup bytes.Buffer
			if err := db.Backup(u, "-", &backup); err != nil {
				t.Fatal(err)
			}
			exec(t, conn, "DROP TABLE marker")
			if err := db.Restore(u, "-", &backup); err != nil {
				t.Fatal(err)
			}
			exec(t, conn, "INSERT INTO marker VALUES ('back')")
			wantEntries(t, dir, name+".db", "tmp "+name)
		})
	}
}

// wantEntries: the folder holds these and nothing else.
func wantEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, entry.Name())
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the folder holds %q, want %q", got, want)
	}
}
