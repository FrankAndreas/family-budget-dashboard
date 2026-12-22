package db_test

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
)

// backedUp is a database with Lena, her backup, and then her name changed to Mia.
func backedUp(t *testing.T) (u string, backup []byte) {
	t.Helper()
	u = withData(t)
	var buf bytes.Buffer
	if err := db.Backup(u, "-", &buf); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	exec(t, conn, "UPDATE users SET username = 'Mia'")
	return u, buf.Bytes()
}

func wantName(t *testing.T, u, want string) {
	t.Helper()
	conn, err := sql.Open("sqlite3", "file:"+pathOf(u)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var name string
	if err := conn.QueryRow("SELECT username FROM users").Scan(&name); err != nil || name != want {
		t.Errorf("the user is %q, %v; want %s", name, err, want)
	}
}

func pathOf(u string) string { return strings.TrimPrefix(u, "sqlite:///") }

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Sys().(*syscall.Stat_t).Ino
}

func TestRestorePutsABackupBack(t *testing.T) {
	u, backup := backedUp(t)
	before := inode(t, pathOf(u))
	if err := db.Restore(u, "-", bytes.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	wantName(t, u, "Lena")
	// The same file, so it keeps its owner and mode
	if after := inode(t, pathOf(u)); after != before {
		t.Errorf("inode %d, was %d", after, before)
	}
}

func TestRestoreFromAFileLeavesTheFileAlone(t *testing.T) {
	u, backup := backedUp(t)
	src := filepath.Join(t.TempDir(), "backup.db")
	if err := os.WriteFile(src, backup, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(u, src, nil); err != nil {
		t.Fatal(err)
	}
	wantName(t, u, "Lena")
	if after, err := os.ReadFile(src); err != nil || !bytes.Equal(after, backup) {
		t.Errorf("the backup changed: %v", err)
	}
	if err := db.Restore(u, src+".none", nil); err == nil {
		t.Error("a missing backup was restored")
	}
}

// databaseWith is the file of an SQLite database made by these statements.
func databaseWith(t *testing.T, statements ...string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "other.db")
	conn, err := db.Open("sqlite:///" + path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range statements {
		exec(t, conn, s)
	}
	conn.Close()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

// tables are statements making the budget's main tables, empty of columns, and Alembic's at this version.
func tables(version string, names ...string) (statements []string) {
	statements = []string{"CREATE TABLE alembic_version (version_num VARCHAR(32) NOT NULL)",
		"INSERT INTO alembic_version VALUES ('" + version + "')"}
	for _, name := range names {
		statements = append(statements, "CREATE TABLE "+name+" (id VARCHAR)")
	}
	return statements
}

// A text, a damaged file, another app's database and another version are refused, and the database stays.
func TestRestoreRefusesWhatIsNoBudget(t *testing.T) {
	u, backup := backedUp(t)
	before, err := os.ReadFile(pathOf(u))
	if err != nil {
		t.Fatal(err)
	}
	own := []string{"users", "accounts", "categories", "transactions"}
	// The Go backend does not migrate: another version is refused by name
	for _, version := range []string{"0023", "0025"} {
		other := databaseWith(t, tables(version, own...)...)
		err := db.Restore(u, "-", bytes.NewReader(other))
		if err == nil || !strings.Contains(err.Error(), version) {
			t.Errorf("restoring %s: %v, want an error naming it", version, err)
		}
	}
	damaged := bytes.Clone(backup)
	for i := 4096; i < len(damaged); i++ {
		damaged[i] = 0x5a
	}
	for name, content := range map[string][]byte{
		"nothing":            nil,
		"a text":             []byte("no database"),
		"half a backup":      backup[:len(backup)/2],
		"its first page":     backup[:4096],
		"a backup's header":  backup[:100],
		"a damaged file":     damaged,
		"a still zipped one": append([]byte{0x1f, 0x8b}, backup...),
		"no version":         databaseWith(t, "CREATE TABLE users (id VARCHAR)", "CREATE TABLE accounts (id VARCHAR)"),
		// The other family apps have Alembic's table and users too
		"another app's":            databaseWith(t, tables("0024", "users", "things")...),
		"one without transactions": databaseWith(t, tables("0024", "users", "accounts", "categories")...),
	} {
		if err := db.Restore(u, "-", bytes.NewReader(content)); err == nil {
			t.Errorf("%s was restored", name)
		}
		after, err := os.ReadFile(pathOf(u))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(after, before) {
			t.Fatalf("%s changed the database", name)
		}
	}
	wantName(t, u, "Mia")
}

// The backup comes back as it was taken.
func TestBackupRestore(t *testing.T) {
	u, backup := backedUp(t)
	wantName(t, u, "Mia")
	if err := db.Restore(u, "-", bytes.NewReader(backup)); err != nil {
		t.Fatal(err)
	}
	wantName(t, u, "Lena")
	if users, version := countsOf(t, pathOf(u)); users != 1 || version != "0024" {
		t.Errorf("%d users at version %q", users, version)
	}
}

// The update script stops the backend first; if it didn't, the restore says so instead of reporting success.
func TestRestoreFailsWhileAnotherHoldsTheDatabase(t *testing.T) {
	u, backup := backedUp(t)
	conn, err := db.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE users SET username = 'Nora'"); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(u, "-", bytes.NewReader(backup)); err == nil {
		t.Error("restored into a locked database")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	wantCopies(t, u)
	wantName(t, u, "Nora")
}

// wantCopies: these are the contents of the copies kept of a damaged database, by name.
func wantCopies(t *testing.T, u string, want ...[]byte) {
	t.Helper()
	found, err := filepath.Glob(pathOf(u) + ".damaged-*")
	if err != nil || len(found) != len(want) {
		t.Fatalf("copies %q, %v; want %d", found, err, len(want))
	}
	for i, path := range found {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want[i]) {
			t.Errorf("%s isn't what was damaged: %v", path, err)
		}
	}
}

// After a failure the restore is the way back, also when nothing of the database can be read any more.
func TestRestoreReplacesADamagedDatabase(t *testing.T) {
	for name, damage := range map[string]func([]byte) []byte{
		"cut in half":        func(b []byte) []byte { return b[:len(b)/2] },
		"header overwritten": func(b []byte) []byte { return append(bytes.Repeat([]byte{'x'}, 100), b[100:]...) },
	} {
		t.Run(name, func(t *testing.T) {
			u, backup := backedUp(t)
			path := pathOf(u)
			whole, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			damaged := damage(whole)
			if err := os.WriteFile(path, damaged, 0o600); err != nil {
				t.Fatal(err)
			}
			before := inode(t, path)
			for _, suffix := range []string{"-journal", "-wal", "-shm"} {
				if err := os.WriteFile(path+suffix, []byte("left over"+suffix), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Restore(u, "-", bytes.NewReader(backup)); err != nil {
				t.Fatal(err)
			}
			wantName(t, u, "Lena")
			// Under the names SQLite looks for beside the copy; it makes the -shm itself
			wantCopies(t, u, damaged, []byte("left over-journal"), []byte("left over-wal"))
			if after := inode(t, path); after != before {
				t.Errorf("inode %d, was %d", after, before)
			}
			for _, suffix := range []string{"-journal", "-wal", "-shm"} {
				if _, err := os.Stat(path + suffix); !os.IsNotExist(err) {
					t.Errorf("%s: %v, want it gone", suffix, err)
				}
			}
		})
	}
}

// What can't be used as a backup never costs a damaged database, which may still be repaired.
func TestARefusedBackupLeavesADamagedDatabaseAlone(t *testing.T) {
	u, backup := backedUp(t)
	if err := os.WriteFile(pathOf(u), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := db.Restore(u, "-", bytes.NewReader(backup[:len(backup)/2])); err == nil {
		t.Error("half a backup was restored")
	}
	if got, err := os.ReadFile(pathOf(u)); err != nil || string(got) != "damaged" {
		t.Errorf("the database is %q, %v", got, err)
	}
	wantCopies(t, u)
}

// Not being allowed to read or write the database isn't damage.
func TestRestoreLeavesADatabaseItMayNotOpenAlone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("root may open everything: run the tests as an ordinary user, as scripts/go-dev.sh does")
	}
	for _, mode := range []os.FileMode{0, 0o400} {
		u, backup := backedUp(t)
		content := []byte("damaged")
		if mode == 0 {
			content, _ = os.ReadFile(pathOf(u))
		}
		if err := os.WriteFile(pathOf(u), content, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(pathOf(u), mode); err != nil {
			t.Fatal(err)
		}
		if err := db.Restore(u, "-", bytes.NewReader(backup)); err == nil {
			t.Errorf("mode %o: restored", mode)
		}
		if err := os.Chmod(pathOf(u), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(pathOf(u)); err != nil || !bytes.Equal(got, content) {
			t.Errorf("mode %o: the database changed: %v", mode, err)
		}
		wantCopies(t, u)
	}
}
