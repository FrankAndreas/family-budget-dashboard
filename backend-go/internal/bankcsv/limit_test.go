package bankcsv_test

import (
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
)

// Task 11's review: a small file of very many lines built them all before the import counted them. Lines past the limit
// are still read, for the errors Python finds in them.
func TestRowsPastTheLimitAreNotKept(t *testing.T) {
	head := "IBAN;Booked At;Text;Credit/Debit Amount\n"
	line := "CH9300762011623852957;2026-09-01;Muster;-5\n"
	rows, err := bankcsv.Rows(head+strings.Repeat(line, 50), 3)
	if err != nil || len(rows) != 3 || rows[2].Line != 4 {
		t.Errorf("%d rows, %v", len(rows), err)
	}
	for _, bad := range []string{
		";;Einkauf Muster 31.02.2026, 08:45;-1\n", // a card line with no such day
		"a\rb;1\n", // a broken CSV
	} {
		if _, err := bankcsv.Rows(head+strings.Repeat(line, 50)+bad, 3); err == nil {
			t.Errorf("%q past the limit: no error", bad)
		}
	}
}
