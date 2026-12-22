package ibans_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ibans"
)

func TestIBANsAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/ibans.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			In, Compact string
			Valid       bool
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		if got := ibans.Compact(c.In); got != c.Compact || ibans.Valid(c.In) != c.Valid {
			t.Errorf("%q: %q %v, want %q %v", c.In, got, ibans.Valid(c.In), c.Compact, c.Valid)
		}
	}
}
