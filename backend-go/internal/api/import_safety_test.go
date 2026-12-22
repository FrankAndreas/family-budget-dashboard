package api_test

// What the brief asks beyond Python's tests: two imports at once, a preview that writes nothing, and hostile files.

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func TestSameFileTwiceAtOnce(t *testing.T) {
	w, mum, _ := household(t)
	lines := []string{}
	for i := range 100 {
		lines = append(lines, bankCSVLine(fmt.Sprintf("Zahlung %d", i), "-5"))
	}
	plain := []string{}
	for i := range 100 {
		plain = append(plain, fmt.Sprintf("2026-09-01,Household,Groceries,7,,,,,r%d", i))
	}
	for name, content := range map[string]string{"bank": bankFile(lines...), "csv": csvFile(plain...)} {
		var done sync.WaitGroup
		answers := make([]*apitest.Response, 4)
		for i := range answers {
			done.Add(1)
			go func() {
				defer done.Done()
				answers[i] = imports(w, mum, content)
			}()
		}
		done.Wait()
		imported := 0.0
		for _, a := range answers {
			imported += importedCount(t, a)
		}
		if imported != 100 {
			t.Errorf("%s: %v imported", name, imported)
		}
	}
	if n, rows := count(w, "transactions"), count(w, "bank_rows"); n != 200 || rows != 100 {
		t.Errorf("%d bookings, %d bank lines", n, rows)
	}
}

func TestPreviewWritesNothing(t *testing.T) {
	w, mum, account := household(t)
	matchReceipt(w, mum, account, "2026-09-03")
	tables := []string{"transactions", "transaction_items", "bank_rows", "import_rules", "categories", "accounts"}
	state := func() string {
		out := ""
		for _, table := range tables {
			out += fmt.Sprintf("%s:%d ", table, count(w, table))
		}
		return out
	}
	before, content := state(), bankFile(bankCSVLine(muster, "-85.00", "2026-09-05"), bankCSVLine("Kiosk", "-2"))
	fields := changesField(t, "changes", M{"3": change("Groceries", "Kiosk")})
	bankPreview(w, mum, content, fields)
	if after := state(); after != before {
		t.Errorf("%s, before %s", after, before)
	}
	var amount int
	if err := w.DB.QueryRow("SELECT amount FROM transactions").Scan(&amount); err != nil || amount != -8430 {
		t.Errorf("%d %v", amount, err)
	}
}

// answeredSoon fails a request that takes so long that it would hold the database's connection from everyone.
func answeredSoon(t *testing.T, name string, send func() *apitest.Response) *apitest.Response {
	t.Helper()
	start := time.Now()
	response := send()
	// The tests run with the race detector, which is many times slower
	if took := time.Since(start); took > 30*time.Second {
		t.Errorf("%s: %v", name, took)
	}
	return response
}

func TestHostileFiles(t *testing.T) {
	w, mum, _ := household(t)
	big := strings.Repeat("x", 1024*1024-100)
	for _, c := range []struct {
		name, file, content string
		status              int
	}{
		{"one huge line", "a.csv", importHeader + "\n2026-09-01,Household,Groceries,1," + strings.Repeat("y", 100_000), 200},
		{"a field beyond csv's limit", "a.csv", importHeader + "\n" + strings.Repeat("y", 200_000), 500},
		{"100,000 rows", "a.csv", importHeader + "\n" + strings.Repeat("1\n", 100_000), 400},
		{"100,000 JSON rows", "a.json", "[" + strings.Repeat("{},", 100_000) + "{}]", 400},
		{"nested JSON", "a.json", strings.Repeat("[", 500_000), 500},
		{"nested in a field", "a.json", `[{"date":` + strings.Repeat("[", 400_000) + strings.Repeat("]", 400_000) + `}]`, 500},
		{"a huge number", "a.json", `[{"amount":` + strings.Repeat("9", 500_000) + `}]`, 500},
		{"NUL bytes", "a.csv", importHeader + "\n2026-09-01,Household,Groceries,1,a\x00b,,,,", 200},
		{"only NUL bytes", "a.csv", strings.Repeat("\x00", 100_000), 400},
		{"one huge value", "a.csv", bankHeader + "\n" + big, 500},
	} {
		got := answeredSoon(t, c.name, func() *apitest.Response { return sendFile(w, mum, previewPath, c.file, c.content) })
		if got.Status != c.status {
			t.Errorf("%s: %d %.200s", c.name, got.Status, got.Body)
		}
	}
	// Long bank texts against many rules
	for i := range 150 {
		addRule(w, fmt.Sprintf("aaaaaaaaaaaaaaaaaaaaaaaaaaa%db", i), "Groceries", 1)
	}
	lines := []string{}
	for range 1000 {
		lines = append(lines, "2026-09-01,Household,Unsorted,1,,"+strings.Repeat("a", 900)+",")
	}
	answeredSoon(t, "rules", func() *apitest.Response {
		return sendFile(w, mum, previewPath, "a.csv", ruleCSV(lines...))
	}).Want(http.StatusOK)
	w.Client(mum).Get(accountsPath).Want(200)
}

func TestImportFormFieldAsFileIsRefused(t *testing.T) {
	w, mum, _ := household(t)
	for _, name := range []string{"changes", "matches", "include_duplicates"} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, part := range []string{"file", name} {
			out, err := form.CreateFormFile(part, "a.csv")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := out.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		client := w.Client(apitest.Headers{
			"Authorization": mum["Authorization"], "Content-Type": form.FormDataContentType(),
		})
		client.Do(http.MethodPost, importPath, apitest.Raw(body.String())).Want(422)
	}
}
