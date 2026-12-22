package api_test

// What Python's reports, budgets, wishes, export and inventory views answer each person of an invented family
// (testdata/views.json and wish_steps.json, scripts/python-values.py).

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
	"github.com/frankandreas/family-hub/go/hub/fakehub"
)

func viewsTable(t *testing.T, name string, table any) {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, table); err != nil {
		t.Fatal(err)
	}
}

// firstDifference names the first place two decoded JSON values differ.
func firstDifference(at string, got, want any) string {
	switch g := got.(type) {
	case map[string]any:
		if w, ok := want.(map[string]any); ok {
			keys := slices.Collect(maps.Keys(w))
			for key := range g {
				if _, ok := w[key]; !ok {
					keys = append(keys, key)
				}
			}
			slices.Sort(keys)
			for _, key := range keys {
				if !reflect.DeepEqual(g[key], w[key]) {
					return firstDifference(at+"."+key, g[key], w[key])
				}
			}
		}
	case []any:
		if w, ok := want.([]any); ok {
			for i := range min(len(g), len(w)) {
				if !reflect.DeepEqual(g[i], w[i]) {
					return firstDifference(fmt.Sprintf("%s[%d]", at, i), g[i], w[i])
				}
			}
			if len(g) != len(w) {
				return fmt.Sprintf("%s has %d, want %d", at, len(g), len(w))
			}
		}
	}
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	return fmt.Sprintf("%s got %s, want %s", at, a, b)
}

// viewsWorld is a world with only the table's rows, its people in the hub, on the table's day.
func viewsWorld(t *testing.T, setup []string) *apitest.World {
	t.Helper()
	w := apitest.New(t)
	w.Exec("DELETE FROM users")
	w.Exec("DELETE FROM categories")
	for _, statement := range setup {
		w.Exec(statement)
	}
	for i, person := range []struct{ name, role, language string }{
		{"mum", "PARENT", "de"}, {"dad", "PARENT", "en"}, {"teen", "CHILD", "de"}, {"Kim", "CHILD", "en"},
		{"shy", "CHILD", "en"},
	} {
		w.AddToHub(person.name, person.role, fakehub.ID(i+2), fakehub.Language(person.language))
	}
	w.Clock.Set(time.Date(2026, 10, 15, 10, 0, 0, 0, time.UTC))
	return w
}

// viewsHeaders logs in a person of the table by their id.
func viewsHeaders(person string) apitest.Headers {
	if person == "admin" {
		person = apitest.Admin
	}
	return apitest.Bearer(apitest.Token(person))
}

func TestViewsAsPython(t *testing.T) {
	var table struct {
		Setup []string
		Cases []struct {
			Person, Path string
			Status       int
			Answer       any
		}
		Exports []struct {
			Person string
			Files  [][2]string
		}
	}
	viewsTable(t, "views.json", &table)
	if len(table.Cases) == 0 || len(table.Exports) == 0 {
		t.Fatal("empty table")
	}
	w := viewsWorld(t, table.Setup)
	failed := 0
	for _, c := range table.Cases {
		r := w.Client(viewsHeaders(c.Person)).Get(base + c.Path)
		var got any
		_ = json.Unmarshal(r.Body, &got)
		if r.Status != c.Status || !reflect.DeepEqual(got, c.Answer) {
			t.Errorf("%s %s: %d, want %d: %s", c.Person, c.Path, r.Status, c.Status, firstDifference("", got, c.Answer))
			if failed++; failed == 8 {
				t.FailNow()
			}
		}
	}
	for _, export := range table.Exports {
		a := exported(w, viewsHeaders(export.Person))
		var want []string
		for _, f := range export.Files {
			want = append(want, f[0])
		}
		if !slices.Equal(a.names, want) {
			t.Fatalf("%s: files %v, want %v", export.Person, a.names, want)
		}
		for _, f := range export.Files {
			if got := a.files[f[0]]; got != f[1] {
				t.Errorf("%s %s:\n got %q\nwant %q", export.Person, f[0], got, f[1])
			}
		}
	}
}

func TestWishStepsAsPython(t *testing.T) {
	var table struct {
		Setup []string
		Steps []struct {
			Person, Method, Path string
			Body                 any
			Status               int
			Answer               any
			Wishes               []string
		}
	}
	viewsTable(t, "wish_steps.json", &table)
	if len(table.Steps) == 0 {
		t.Fatal("empty table")
	}
	w := viewsWorld(t, table.Setup)
	const dump = `SELECT quote(id) || '|' || quote(name) || '|' || quote(estimate) || '|' || quote(notes) || '|' ||
		quote(owner_id) || '|' || quote(split_id) || '|' || quote(best_price) || '|' || quote(best_shop) || '|' ||
		quote(best_url) || '|' || quote(best_checked) || '|' || quote(position) || '|' || quote(family_position) || '|' ||
		quote(bought_on) FROM wishes ORDER BY id`
	for i, step := range table.Steps {
		r := w.Client(viewsHeaders(step.Person)).Do(step.Method, base+step.Path, step.Body)
		var got any
		_ = json.Unmarshal(r.Body, &got)
		if r.Status != step.Status || !reflect.DeepEqual(got, step.Answer) {
			want, _ := json.Marshal(step.Answer)
			t.Fatalf("step %d, %s %s %s %v:\n got %d %s\nwant %d %s", i, step.Person, step.Method, step.Path, step.Body,
				r.Status, r.Body, step.Status, want)
		}
		if got := column(w, dump); !slices.Equal(got, step.Wishes) {
			t.Fatalf("step %d, %s %s %s %v:\n got %q\nwant %q", i, step.Person, step.Method, step.Path, step.Body, got,
				step.Wishes)
		}
	}
}
