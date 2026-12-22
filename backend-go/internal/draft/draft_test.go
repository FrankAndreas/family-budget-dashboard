package draft_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/draft"
)

func table(t *testing.T) (table struct {
	Drafts  []struct{ Stored string }
	Numbers []struct {
		In   float64
		Text string
	}
}) {
	raw, err := os.ReadFile("testdata/drafts.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Drafts) < 5 || len(table.Numbers) < 10 {
		t.Fatal(len(table.Drafts), len(table.Numbers))
	}
	return table
}

// A draft Python stored is stored again byte for byte.
func TestAStoredDraftKeepsItsText(t *testing.T) {
	for _, c := range table(t).Drafts {
		var d draft.Draft
		if err := json.Unmarshal([]byte(c.Stored), &d); err != nil {
			t.Fatal(c.Stored, err)
		}
		if got, err := stored.Dumps(d); err != nil || got != c.Stored {
			t.Errorf("%s %v, want %s", got, err, c.Stored)
		}
	}
}

func TestNumbersAsPythonWritesThem(t *testing.T) {
	for _, c := range table(t).Numbers {
		if got, err := stored.Dumps(draft.Float(c.In)); err != nil || got != c.Text {
			t.Errorf("Float(%v) = %s %v, want %s", c.In, got, err, c.Text)
		}
		if got := draft.Float(c.In).Value(); got != c.In {
			t.Errorf("Value of %v: %v", c.In, got)
		}
	}
	if got, err := stored.Dumps(draft.Draft{}); err != nil ||
		got != `{"shop": "", "date": "", "total": null, "items": [], "difference": 0}` {
		t.Error(got, err)
	}
	if got, err := json.Marshal(draft.Int(7)); err != nil || string(got) != "7" {
		t.Error(string(got), err)
	}
	for _, text := range []string{`"4"`, `null`, `{}`, `true`} {
		var n draft.Number
		if err := json.Unmarshal([]byte(text), &n); err == nil && text != "null" {
			t.Error("a number from", text)
		}
	}
}
