package seed_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/seed"
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open("sqlite:///" + filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

// rows are the query's rows as JSON reads them.
func rows(t *testing.T, conn *sql.DB, query string) []map[string]any {
	t.Helper()
	found, err := conn.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer found.Close()
	columns, _ := found.Columns()
	var out []map[string]any
	for found.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := found.Scan(pointers...); err != nil {
			t.Fatal(err)
		}
		row := map[string]any{}
		for i, column := range columns {
			switch v := values[i].(type) {
			case int64:
				row[column] = float64(v)
			case bool:
				row[column] = 0.0
				if v {
					row[column] = 1.0
				}
			default:
				row[column] = v
			}
		}
		out = append(out, row)
	}
	if err := found.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	categories = "SELECT name, type, icon, is_global, system_key, default_key FROM categories"
	rules      = "SELECT r.text, c.name AS category, r.receipt_expected FROM import_rules r " +
		"JOIN categories c ON c.id = r.category_id ORDER BY r.created_at, r.id"
)

func count(t *testing.T, conn *sql.DB, query string) (n int) {
	t.Helper()
	if err := conn.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func exec(t *testing.T, conn *sql.DB, query string) {
	t.Helper()
	if _, err := conn.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func newDatabase(t *testing.T, conn *sql.DB, lang i18n.Lang) {
	t.Helper()
	if err := seed.NewDatabase(context.Background(), conn, lang); err != nil {
		t.Fatal(err)
	}
}

func TestFreshDatabaseAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/fresh.json")
	if err != nil {
		t.Fatal(err)
	}
	var table map[string][]map[string]any
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []i18n.Lang{i18n.DE, i18n.EN} {
		conn := open(t)
		newDatabase(t, conn, lang)
		for name, query := range map[string]string{"categories_": categories, "rules_": rules} {
			want := table[name+string(lang)]
			if got := rows(t, conn, query); len(want) == 0 || !reflect.DeepEqual(got, want) {
				t.Errorf("%s%s:\n got %v\nwant %v", name, lang, got, want)
			}
		}
		// Each rule after the one before: the list's order (created_at, then the random id)
		if n := count(t, conn, "SELECT count(DISTINCT created_at) FROM import_rules"); n != len(seed.Presets) {
			t.Errorf("%d different times for %d rules", n, len(seed.Presets))
		}
	}
}

func addPresets(t *testing.T, conn *sql.DB) (added seed.Added) {
	t.Helper()
	err := db.InTx(context.Background(), conn, func(tx *q.Queries) (err error) {
		added, err = seed.AddPresets(context.Background(), tx, i18n.EN)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return added
}

// AddPresets as the Python tests of the button see it (test_rule_presets.py; its route comes with task 11).
func TestAddPresets(t *testing.T) {
	conn := open(t)
	newDatabase(t, conn, i18n.EN)
	exec(t, conn, "DELETE FROM import_rules")
	exec(t, conn, "DELETE FROM categories WHERE default_key IN ('SPORT', 'COMMUNICATION', 'CLOTHING')")
	exec(t, conn, "INSERT INTO categories (id, name, type, is_global) VALUES ('sport', 'Sport', 'EXPENSE', 1)")
	exec(t, conn, "INSERT INTO import_rules (id, text, category_id) VALUES ('own', 'coop', 'sport')")
	clothing := 0
	for _, p := range seed.Presets {
		if p.Key == "CLOTHING" {
			clothing++
		}
	}
	want := seed.Added{Rules: len(seed.Presets) - clothing - 1, Categories: 1}
	if got := addPresets(t, conn); got != want {
		t.Errorf("%+v, want %+v", got, want)
	}
	if n := count(t, conn, "SELECT count(*) FROM categories WHERE name = 'Sport' AND default_key = 'SPORT'"); n != 1 {
		t.Error("the family's Sport didn't get the key")
	}
	if n := count(t, conn, "SELECT count(*) FROM import_rules WHERE text = 'COOP'"); n != 0 {
		t.Error("COOP added next to coop")
	}
	if got := addPresets(t, conn); got != (seed.Added{}) {
		t.Errorf("again: %+v", got)
	}
}

func TestSystemCategory(t *testing.T) {
	conn := open(t)
	newDatabase(t, conn, i18n.DE)
	tx := q.New(conn)
	for _, key := range []string{seed.Transfer, seed.SettleUp, seed.Unsorted, seed.UnknownExpense, seed.OtherIncome} {
		if found, err := seed.SystemCategory(t.Context(), tx, key); err != nil || found.SystemKey.String != key {
			t.Errorf("%s: %+v %v", key, found, err)
		}
	}
	if _, err := seed.SystemCategory(t.Context(), tx, "NOPE"); err == nil {
		t.Error("a category for no key")
	}
}
