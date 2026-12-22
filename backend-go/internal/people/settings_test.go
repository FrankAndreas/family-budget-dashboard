package people

import (
	"database/sql"
	"encoding/json"
	"os"
	"testing"
)

func TestSettingsAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct{ Old, Language, Theme, New string }
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		got, err := mergeSettings(sql.NullString{String: c.Old, Valid: true}, c.Language, c.Theme)
		if err != nil || got != c.New {
			t.Errorf("%s: %s %v, want %s", c.Old, got, err, c.New)
		}
	}
	// SQL NULL is as none
	if got, err := mergeSettings(sql.NullString{}, "de", "aurora"); err != nil || got != `{"language": "de", "theme": "aurora"}` {
		t.Errorf("NULL: %s %v", got, err)
	}
}
