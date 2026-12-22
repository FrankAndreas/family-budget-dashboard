package api_test

// tests/test_converters.py: the two tests that import what tools/converters write into the app. The files are in
// testdata (scripts/python-values.py makes them with the converters).

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func converted(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("testdata/converted.json")
	if err != nil {
		t.Fatal(err)
	}
	var data struct{ Files []map[string]string }
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	for _, f := range data.Files {
		if f["name"] == name {
			return f
		}
	}
	t.Fatalf("no %s", name)
	return nil
}

func TestBankCliOutputIsAcceptedByTheApp(t *testing.T) {
	w := apitest.New(t)
	alex := w.Register("Alex", "PARENT").Headers
	w.CreateAccount(alex, "Household")
	w.CreateAccount(alex, "Migros")
	result := sendFile(w, alex, previewPath, "x.csv", converted(t, "cli")["bank"]).Want(200).JSON()
	if result["errors"] != 0.0 {
		t.Errorf("%v", result)
	}
}

// Bank and receipts imported: the bank account matches the bank, the Migros account is at 0.
func TestBankAndMigrosBalanceOut(t *testing.T) {
	w := apitest.New(t)
	alex := w.Register("Alex", "PARENT").Headers
	household, clearing := w.CreateAccount(alex, "Household"), w.CreateAccount(alex, "Migros")
	files := converted(t, "end to end")
	for _, name := range []string{"bank", "migros"} {
		got := sendFile(w, alex, importPath, name+".csv", files[name]).Want(200).JSON()
		if got["skipped"] != 0.0 {
			t.Errorf("%s: %v", name, got)
		}
	}
	if a, b := w.Balance(alex, household), w.Balance(alex, clearing); a != 50.0 || b != 0.0 {
		t.Errorf("%v %v", a, b)
	}
	// Converting and importing the bank export again books nothing new
	got := sendFile(w, alex, importPath, "again.csv", files["bank"]).Want(200).JSON()
	wantValues(t, got, M{"imported": 0.0, "skipped": 6.0})
}
