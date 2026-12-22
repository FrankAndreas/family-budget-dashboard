package api_test

// The helpers of test_import.py and test_bank_import.py. All IBANs, texts and amounts are invented.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const (
	importPath      = base + "/import"
	previewPath     = importPath + "/preview"
	importRulesPath = importPath + "/rules"
	importHeader    = "date,account,category,amount,description,for,shared,item,reference"
	bankHeader      = "IBAN;Booked At;Text;Credit/Debit Amount;Balance;Valuta Date"
	householdCH     = "CH93 0076 2011 6238 5295 7"
	jointCH         = "CH56 0483 5012 3456 7800 9"
	cardText        = "Einkauf Bäckerei Muster 06.09.2026, 08:45, Debit Mastercard-Nr. 123456xxxxxx1234"
)

func csvOf(header string, lines ...string) string {
	return header + "\n" + strings.Join(lines, "\n") + "\n"
}

func csvFile(lines ...string) string { return csvOf(importHeader, lines...) }

// sendFile is upload(): the file as the import's form, with the fields.
func sendFile(w *apitest.World, headers apitest.Headers, path, name, content string, fields ...map[string]string) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Upload(path, name, []byte(content), fields...)
}

func previewed(w *apitest.World, headers apitest.Headers, content string, fields ...map[string]string) map[string]any {
	w.T.Helper()
	return sendFile(w, headers, previewPath, "receipts.csv", content, fields...).Want(http.StatusOK).JSON()
}

func imports(w *apitest.World, headers apitest.Headers, content string, fields ...map[string]string) *apitest.Response {
	w.T.Helper()
	return sendFile(w, headers, importPath, "receipts.csv", content, fields...)
}

func rowsOf(result map[string]any) []map[string]any { return sub(result, "rows") }

func row0(w *apitest.World, headers apitest.Headers, content string, fields ...map[string]string) map[string]any {
	w.T.Helper()
	return rowsOf(previewed(w, headers, content, fields...))[0]
}

func errorsOf(row map[string]any) []string {
	out := []string{}
	for _, e := range row["errors"].([]any) {
		out = append(out, e.(string))
	}
	return out
}

func rowColumn(rows []map[string]any, key string) []any {
	out := []any{}
	for _, r := range rows {
		out = append(out, r[key])
	}
	return out
}

// changesField is the form field "changes", or "matches".
func changesField(t testing.TB, name string, value any) map[string]string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{name: string(raw)}
}

// line is one line of a bank export; opts: booked day, IBAN, balance.
func bankCSVLine(text, amount string, opts ...string) string {
	booked, iban, balance := "2026-09-01", "CH9300762011623852957", "1000.0"
	if len(opts) > 0 && opts[0] != "" {
		booked = opts[0]
	}
	if len(opts) > 1 && opts[1] != "" {
		iban = opts[1]
	}
	if len(opts) > 2 && opts[2] != "" {
		balance = opts[2]
	}
	return fmt.Sprintf("%s;%s 00:00:00.0;%s;%s;%s;%s 00:00:00.0", iban, booked, text, amount, balance, booked)
}

func bankFile(lines ...string) string { return csvOf(bankHeader, lines...) }

func ibanAccount(w *apitest.World, headers apitest.Headers, name, iban string) string {
	w.T.Helper()
	got := w.Client(headers).Post(accountsPath, M{"name": name, "type": "BANK", "iban": iban})
	return got.Want(http.StatusOK).JSON()["id"].(string)
}

func bankPreview(w *apitest.World, headers apitest.Headers, content string, fields ...map[string]string) map[string]any {
	w.T.Helper()
	return sendFile(w, headers, previewPath, "export.csv", content, fields...).Want(http.StatusOK).JSON()
}

func bankRun(w *apitest.World, headers apitest.Headers, content string, fields ...map[string]string) *apitest.Response {
	w.T.Helper()
	return sendFile(w, headers, importPath, "export.csv", content, fields...)
}

func importedCount(t testing.TB, r *apitest.Response) float64 {
	t.Helper()
	return r.Want(http.StatusOK).JSON()["imported"].(float64)
}
