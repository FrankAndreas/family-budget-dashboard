package emails_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/emails"
)

func TestAddressesAsPython(t *testing.T) {
	raw, err := os.ReadFile("testdata/addresses.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			In, Address string
			OK          bool
		}
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Cases) == 0 {
		t.Fatal(err)
	}
	for _, c := range table.Cases {
		if got := emails.Normalize(c.In); got != c.Address || emails.Valid(got) != c.OK {
			t.Errorf("%q: %q %v, want %q %v", c.In, got, emails.Valid(got), c.Address, c.OK)
		}
	}
}
