package bankcsv_test

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
)

type pythonRow struct {
	Date, Amount, Category, Description, Reference, IBAN string
	Line                                                 int
	Booked, Valuta, Balance                              *string
	Skip                                                 bool
}

func table(t *testing.T) (out struct {
	Files []struct {
		Data string
		Rows []pythonRow
	}
	Failing []struct {
		Text   string
		Raises bool
	}
}) {
	t.Helper()
	raw, err := os.ReadFile("testdata/references.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func day(d *stored.Date) string {
	if d == nil {
		return "-"
	}
	return d.Format("2006-01-02")
}

func text(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// A line imported under Python has to be recognised: the same dates, amounts, texts and "bank:" references.
func TestReferencesAsPython(t *testing.T) {
	lines := 0
	for n, file := range table(t).Files {
		data, err := base64.StdEncoding.DecodeString(file.Data)
		if err != nil {
			t.Fatal(err)
		}
		content, ok := bankcsv.Decode(data)
		if !ok || !bankcsv.IsBank(content) {
			t.Fatalf("file %d not read", n)
		}
		rows, err := bankcsv.Rows(content, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != len(file.Rows) {
			t.Fatalf("file %d: %d rows, Python %d", n, len(rows), len(file.Rows))
		}
		for i, want := range file.Rows {
			got := rows[i]
			lines++
			balance := "-"
			if got.Balance != nil {
				balance = strconv.FormatFloat(*got.Balance, 'g', -1, 64)
			}
			wantBalance := text(want.Balance)
			if want.Balance != nil {
				f, err := strconv.ParseFloat(*want.Balance, 64)
				if err != nil {
					t.Fatal(err)
				}
				wantBalance = strconv.FormatFloat(f, 'g', -1, 64)
			}
			for _, c := range [][3]string{
				{"date", got.Date, want.Date}, {"amount", got.Amount, want.Amount},
				{"category", got.Category, want.Category}, {"description", got.Description, want.Description},
				{"reference", got.Reference, want.Reference}, {"iban", got.IBAN, want.IBAN},
				{"booked", day(got.Booked), text(want.Booked)}, {"valuta", day(got.Valuta), text(want.Valuta)},
				{"balance", balance, wantBalance},
				{"line", strconv.Itoa(got.Line), strconv.Itoa(want.Line)},
				{"skip", strconv.FormatBool(got.Skip), strconv.FormatBool(want.Skip)},
			} {
				if c[1] != c[2] {
					t.Errorf("file %d, row %d, %s: %q, Python %q", n, i, c[0], c[1], c[2])
				}
			}
		}
	}
	if lines < 200 {
		t.Errorf("only %d lines", lines)
	}
}

func TestCardLinesPythonFailsOn(t *testing.T) {
	for _, c := range table(t).Failing {
		if _, err := bankcsv.Rows(c.Text, 1<<20); (err != nil) != c.Raises {
			t.Errorf("%q: %v", c.Text, err)
		}
	}
}

// Task 3 left this: the bank writes apostrophes between the thousands, which Decimal doesn't take.
func TestApostrophesAreNoPartOfANumber(t *testing.T) {
	for given, want := range map[string]string{
		"1'234.50": "1234.50", "-12’000": "-12000.00", "1'000’000.005": "1000000.00", "0'.5": "0.50",
	} {
		got, ok := bankcsv.Number(given)
		if !ok || got.Fixed2() != want {
			t.Errorf("%s: %s %v", given, got.Fixed2(), ok)
		}
	}
	for _, given := range []string{"1,000", "1 000", "'", ""} {
		if _, ok := bankcsv.Number(given); ok {
			t.Errorf("%q read", given)
		}
	}
}
