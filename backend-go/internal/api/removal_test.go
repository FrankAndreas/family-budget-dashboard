package api_test

// What Python's removal of a person leaves in every table, and answers, of an invented family in which the removed have
// something of everything (testdata/removal.json, scripts/python-values.py).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

type removalTable struct {
	Setup  []string
	Tables []string
	Cases  []struct {
		Name  string
		Setup []string
		Steps []struct {
			Person string
			Body   any
			Status int
			Answer map[string]any
			Tables map[string][]string
		}
	}
}

// dumped is every row of the table, each column as SQL writes it, the columns by name.
func dumped(w *apitest.World, table string) []string {
	w.T.Helper()
	strs := func(query string) []string {
		rows, err := w.DB.Query(query)
		if err != nil {
			w.T.Fatal(err)
		}
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				w.T.Fatal(err)
			}
			out = append(out, s)
		}
		if err := rows.Err(); err != nil {
			w.T.Fatal(err)
		}
		return out
	}
	quoted := []string{}
	for _, column := range strs("SELECT name FROM pragma_table_info('" + table + "') ORDER BY name") {
		quoted = append(quoted, `quote("`+column+`")`)
	}
	return strs("SELECT " + strings.Join(quoted, " || '|' || ") + " FROM " + table + " ORDER BY 1")
}

func TestRemovalAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/removal.json")
	if err != nil {
		t.Fatal(err)
	}
	var table removalTable
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		t.Run(c.Name, func(t *testing.T) {
			w := apitest.New(t)
			// Only the table's rows: the world's own go
			w.Exec("DELETE FROM users")
			w.Exec("DELETE FROM categories")
			for _, statement := range append(slices.Clone(table.Setup), c.Setup...) {
				w.Exec(statement)
			}
			w.AddToHub("mum", "PARENT")
			// A file for every receipt and every waiting mail and photo
			ids := column(w, "SELECT id FROM attachments")
			for _, id := range ids {
				writeFile(w, id, []byte("abc"))
			}
			inbox := column(w, "SELECT id FROM inbox_mails UNION SELECT id FROM inbox_photos")
			for _, id := range inbox {
				writeFile(w, filepath.Join("inbox", id), []byte("abc"))
			}
			// The first request takes the hub's people, which changes nothing of the table's rows
			w.Client(w.AdminHeaders()).Get(base + "/me").Want(200)

			for i, step := range c.Steps {
				var body any
				if step.Body != nil {
					body = step.Body
				}
				r := w.Client(w.AdminHeaders()).Do("DELETE", base+"/users/"+step.Person, body)
				if r.Status != step.Status {
					t.Fatalf("step %d: %d %s, want %d %v", i, r.Status, r.Body, step.Status, step.Answer)
				}
				if step.Answer != nil {
					if got := r.JSON(); !reflect.DeepEqual(got, step.Answer) {
						t.Errorf("step %d: %s, want %v", i, r.Body, step.Answer)
					}
				}
				for _, name := range table.Tables {
					if got := dumped(w, name); !slices.Equal(got, step.Tables[name]) {
						t.Errorf("step %d, %s:\n got %q\nwant %q", i, name, got, step.Tables[name])
					}
				}
				// The receipts' files go with their rows, after the removal; the inbox's stay
				left := column(w, "SELECT id FROM attachments")
				for _, id := range inbox {
					left = append(left, "inbox/"+id)
				}
				wantFiles(w, left...)
			}
		})
	}
}

func column(w *apitest.World, query string) []string {
	w.T.Helper()
	rows, err := w.DB.Query(query)
	if err != nil {
		w.T.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			w.T.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		w.T.Fatal(err)
	}
	return out
}

// Go only: Python answers 500 and changes nothing when a removed person's investment that has a tag is decided "delete"
// (SQLAlchemy deletes the person before the investment: foreign key), so the table has no such case.
func TestRemovalDeletesATaggedInvestment(t *testing.T) {
	raw, err := os.ReadFile("testdata/removal.json")
	if err != nil {
		t.Fatal(err)
	}
	var table removalTable
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	w := apitest.New(t)
	w.Exec("DELETE FROM users")
	w.Exec("DELETE FROM categories")
	for _, statement := range table.Setup {
		w.Exec(statement)
	}
	w.Exec("INSERT INTO asset_tags (asset_id, tag_id) VALUES ('tv', 'garden')")
	w.AddToHub("mum", "PARENT")
	w.Client(w.AdminHeaders()).Do("DELETE", base+"/users/dad", M{"items": []M{
		{"kind": "asset", "id": "car", "to": "owner:mum"}, {"kind": "asset", "id": "tv", "to": "delete"},
		{"kind": "planned", "id": "phone", "to": "split:half"},
	}}).Want(200)
	for _, query := range []string{
		"SELECT id FROM assets WHERE id = 'tv'", "SELECT asset_id FROM asset_tags WHERE asset_id = 'tv'",
		"SELECT id FROM users WHERE id = 'dad'", "SELECT id FROM transactions WHERE asset_id = 'tv'",
	} {
		if got := column(w, query); len(got) != 0 {
			t.Errorf("%s: %v", query, got)
		}
	}
}
