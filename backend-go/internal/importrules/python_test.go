package importrules

import (
	"database/sql"
	"encoding/json"
	"os"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/q"
)

func TestRulesAsPython(t *testing.T) {
	var table struct {
		Cases []struct {
			Text, Description string
			Found             bool
		}
		Toml []struct{ Text, Category, Toml, Transfer string }
	}
	raw, err := os.ReadFile("testdata/rules.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, c := range table.Cases {
		got := NewText(c.Description).has(c.Text)
		if got != c.Found {
			t.Errorf("%q in %q: %v, Python %v", c.Text, c.Description, got, c.Found)
		}
		if got {
			found++
		}
	}
	if found < 500 || found > len(table.Cases)-500 {
		t.Errorf("the table says little: %d of %d found", found, len(table.Cases))
	}
	named := func(name, kind string) q.Category {
		return q.Category{
			Name: sql.NullString{String: name, Valid: true}, Type: sql.NullString{String: kind, Valid: true},
		}
	}
	for _, c := range table.Toml {
		if got := TOML(c.Text, named(c.Category, "INCOME")); got != c.Toml {
			t.Errorf("%q, Python %q", got, c.Toml)
		}
		if got := TOML(c.Text, named("Transfer", "TRANSFER")); got != c.Transfer {
			t.Errorf("%q, Python %q", got, c.Transfer)
		}
	}
}
