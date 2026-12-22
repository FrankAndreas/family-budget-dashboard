package db_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

func url(dir string) string { return "sqlite:///" + filepath.Join(dir, "data", "budget.db") }

// opened is an empty database in a folder that does not exist yet.
func opened(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(url(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// migrated is a database after db.Setup.
func migrated(t *testing.T) *sql.DB {
	t.Helper()
	conn := opened(t)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// person adds a parent of this name.
func person(t *testing.T, conn *sql.DB, name string) {
	t.Helper()
	exec(t, conn, `INSERT INTO users (id, username, role, is_active) VALUES (?, ?, 'PARENT', 1)`,
		"id-"+strings.ToLower(name), name)
}

func count(t *testing.T, conn *sql.DB, table string) (n int) {
	t.Helper()
	if err := conn.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// normalised is the schema in the format of schema_0024.sql: "type|name|tbl_name|sql" per row of
// sqlite_master (no sqlite_% internals), sorted by type and name, whitespace collapsed, then the version. The
// file was written from a database Alembic had made: it is what existing databases have.
func normalised(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT type, name, tbl_name, sql FROM sqlite_master
		WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\' AND sql IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct{ typ, name, line string }
	var all []row
	for rows.Next() {
		var typ, name, tbl, stmt string
		if err := rows.Scan(&typ, &name, &tbl, &stmt); err != nil {
			t.Fatal(err)
		}
		all = append(all, row{typ, name, fmt.Sprintf("%s|%s|%s|%s", typ, name, tbl, strings.Join(strings.Fields(stmt), " "))})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].typ != all[j].typ {
			return all[i].typ < all[j].typ
		}
		return all[i].name < all[j].name
	})
	var out strings.Builder
	for _, r := range all {
		out.WriteString(r.line + "\n")
	}
	var version string
	if err := conn.QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return out.String() + "alembic_version|" + version + "\n"
}

// Another version is refused, and named; so is a filled database that records none.
func TestSetupRefusesOtherVersions(t *testing.T) {
	for _, version := range []string{"0023", "0025"} {
		conn := migrated(t)
		exec(t, conn, "UPDATE alembic_version SET version_num = ?", version)
		err := db.Setup(conn)
		if err == nil || !strings.Contains(err.Error(), version) {
			t.Errorf("Setup at %s = %v, want an error naming it", version, err)
		}
	}
	// No version row, no version table, or a table of another app
	conn := migrated(t)
	person(t, conn, "Lena")
	exec(t, conn, "DELETE FROM alembic_version")
	if err := db.Setup(conn); err == nil {
		t.Error("Setup took a filled database with no version")
	}
	exec(t, conn, "DROP TABLE alembic_version")
	if err := db.Setup(conn); err == nil {
		t.Error("Setup took a filled database without alembic_version")
	}
	if n := count(t, conn, "users"); n != 1 {
		t.Errorf("%d users after the refusals, want 1", n)
	}
	other := opened(t)
	exec(t, other, "CREATE TABLE things (id INTEGER)")
	if err := db.Setup(other); err == nil {
		t.Error("Setup took another app's database")
	}
}

var foreignKey = regexp.MustCompile(
	`(?:CONSTRAINT \w+ )?FOREIGN KEY ?\([^)]*\) REFERENCES \w+ ?\([^)]*\)(?: ON DELETE (?:CASCADE|SET NULL))?`)

// inOrder is the schema with each table's foreign keys sorted: SQLAlchemy writes them in an order that changes from one
// run of Python to the next, and it means nothing.
func inOrder(schema string) string {
	lines := strings.Split(schema, "\n")
	for i, line := range lines {
		keys := foreignKey.FindAllString(line, -1)
		sort.Strings(keys)
		next := 0
		lines[i] = foreignKey.ReplaceAllStringFunc(line, func(string) string { next++; return keys[next-1] })
	}
	return strings.Join(lines, "\n")
}

func TestTheComparisonIgnoresTheOrderOfForeignKeys(t *testing.T) {
	a := "t|x|x|CREATE TABLE x (a, b, FOREIGN KEY(a) REFERENCES y (id) ON DELETE CASCADE, FOREIGN KEY(b) REFERENCES z (id))"
	b := "t|x|x|CREATE TABLE x (a, b, FOREIGN KEY(b) REFERENCES z (id), FOREIGN KEY(a) REFERENCES y (id) ON DELETE CASCADE)"
	if inOrder(a) != inOrder(b) {
		t.Errorf("%s\n%s", inOrder(a), inOrder(b))
	}
	// What a key points to still counts
	if inOrder(a) == inOrder(strings.Replace(b, "REFERENCES z", "REFERENCES y", 1)) {
		t.Error("another target is not told apart")
	}
}

// The database Go makes is the one Alembic makes.
func TestFreshSchemaMatchesAlembic(t *testing.T) {
	want, err := os.ReadFile("schema_0024.sql")
	if err != nil {
		t.Fatal(err)
	}
	if got := normalised(t, migrated(t)); inOrder(got) != inOrder(string(want)) {
		t.Errorf("schema differs from schema_0024.sql\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestOpenRefusesWhatIsNoSQLiteFile(t *testing.T) {
	for _, u := range []string{"", "postgresql://user:secret@host/db", "sqlite://", "sqlite:///"} {
		_, err := db.Open(u)
		if err == nil {
			t.Errorf("Open(%q) worked", u)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("Open(%q) says %q: it has the password", u, err)
		}
	}
}

// What Python's SQLAlchemy wrote for these values: the same bytes.
func TestStoredLikePython(t *testing.T) {
	conn := migrated(t)
	at := time.Date(2026, 12, 20, 7, 5, 3, 400_000, time.UTC)
	value := struct {
		A float64 `json:"a"`
		B string  `json:"b"`
	}{4, "\u00c4"}
	exec(t, conn, `INSERT INTO inbox_photos (id, taken_at, size, sha256, read_state, draft) VALUES ('p', ?, 1, 'x', 'READ', ?)`,
		stored.Time{Time: at}, stored.JSON[any]{V: value})
	var taken, draft string
	err := conn.QueryRow("SELECT CAST(taken_at AS TEXT), CAST(draft AS TEXT) FROM inbox_photos").Scan(&taken, &draft)
	if err != nil || taken != "2026-12-20 07:05:03.000400" || draft != `{"a": 4.0, "b": "\u00c4"}` {
		t.Errorf("stored %q, %q, %v", taken, draft, err)
	}
	var back stored.Time
	if err := conn.QueryRow("SELECT taken_at FROM inbox_photos").Scan(&back); err != nil || !back.Equal(at) {
		t.Errorf("read back %v, %v; want %v", back.Time, err, at)
	}
	// Python's text without the fraction reads too; a zone is written as UTC
	var plain stored.Time
	if err := plain.Scan("2026-12-20 07:05:03"); err != nil || !plain.Equal(at.Add(-400*time.Microsecond)) {
		t.Errorf("read %v, %v", plain.Time, err)
	}
	zurich, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := (stored.Time{Time: at.In(zurich)}).Value(); v != "2026-12-20 07:05:03.000400" {
		t.Errorf("Value in Zurich = %v, want UTC", v)
	}

	day := stored.Date{Time: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)}
	exec(t, conn, "INSERT INTO assets (id, purchase_date) VALUES ('a', ?)", day)
	var bought string
	if err := conn.QueryRow("SELECT CAST(purchase_date AS TEXT) FROM assets").Scan(&bought); err != nil || bought != "2026-12-14" {
		t.Errorf("stored %q, %v; want 2026-12-14", bought, err)
	}
	var read stored.Date
	if err := conn.QueryRow("SELECT purchase_date FROM assets").Scan(&read); err != nil || !read.Equal(day.Time) {
		t.Errorf("read back %v, %v", read.Time, err)
	}
}
