package api_test

// What the Migros import must keep true besides Python's own tests: one transaction, a preview that writes nothing, the
// AI asked outside any transaction and its answer checked again, and who may import where.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

// tableState is every row of the tables an import writes.
func tableState(w *apitest.World) string {
	w.T.Helper()
	out := ""
	for _, table := range []string{
		"transactions", "transaction_items", "transaction_item_tags", "bank_rows", "article_rules", "article_rule_tags",
		"article_rule_suggestions", "article_rule_suggestion_tags", "categories", "tags", "accounts",
	} {
		rows, err := w.DB.Query("SELECT * FROM " + table + " ORDER BY 1, 2")
		if err != nil {
			w.T.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			w.T.Fatal(err)
		}
		for rows.Next() {
			values := make([]any, len(columns))
			for i := range values {
				values[i] = new(sql.NullString)
			}
			if err := rows.Scan(values...); err != nil {
				w.T.Fatal(err)
			}
			out += table
			for _, v := range values {
				out += "|" + v.(*sql.NullString).String
			}
			out += "\n"
		}
		if err := rows.Close(); err != nil {
			w.T.Fatal(err)
		}
	}
	return out
}

func manyReceipts(n int) string {
	rows := []string{}
	for i := range n {
		rows = append(rows, fmt.Sprintf("12.09.2026;11:35:25;Filiale Muster;270;%d;Artikel %d;1;0.00;5.00", i, i%7))
	}
	return migrosFile(rows...)
}

func TestTheSameMigrosFileTwiceAtOnce(t *testing.T) {
	w, mum, _ := household(t)
	bankImported(w, mum, bankCSVLine("Einkauf TWINT Migros", "-5.00", "2026-09-13"))
	content := manyReceipts(100)
	var done sync.WaitGroup
	answers := make([]*apitest.Response, 4)
	for i := range answers {
		done.Add(1)
		go func() {
			defer done.Done()
			answers[i] = migrosRun(w, mum, content, nil)
		}()
	}
	done.Wait()
	onto, booked := 0.0, 0.0
	for _, a := range answers {
		got := a.Want(http.StatusOK).JSON()
		onto, booked = onto+got["onto_payments"].(float64), booked+got["booked"].(float64)
	}
	if onto != 1 || booked != 99 || count(w, "transactions") != 100 || count(w, "transaction_items") != 100 {
		t.Errorf("%v onto, %v booked, %d bookings", onto, booked, count(w, "transactions"))
	}
}

func TestTheMigrosPreviewWritesNothing(t *testing.T) {
	w, mum, _, _ := migrosAIWorld(t)
	bankImported(w, mum, twint)
	w.Client(mum).Post(base+"/article-rules", M{"name": "Brot", "category_id": w.CategoryID("Groceries")}).Want(200)
	before := tableState(w)
	content := firstFile(secondReceipt()...)
	result := migrosAI(w, mum, content)
	migrosPreview(w, mum, content, choicesOf(result))
	if after := tableState(w); after != before {
		t.Errorf("%s\nbefore\n%s", after, before)
	}
	// One question to the AI, one read
	if n := count(w, "receipt_reads"); n != 1 {
		t.Errorf("%d reads", n)
	}
}

// While the AI thinks, the database is free for others, and what they change then counts: a category the AI chose may be
// gone, a rule may have been made.
func TestTheAiAnswerIsCheckedAfterItCame(t *testing.T) {
	w, mum, _, fake := migrosAIWorld(t)
	fake.answer = textsAnswer(t, M{
		"Zahnpasta": M{"category": "Healthcare"}, "Brot": M{"category": "Other Expense", "tags": []any{"Velo"}},
		"Karotten": M{"category": "Other Expense"},
	})
	velo := tagID(w, "Velo")
	healthcare := w.CategoryID("Healthcare")
	groceries := w.CategoryID("Groceries")
	fake.during = func(context.Context) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, statement := range []struct{ sql, id string }{
			{"DELETE FROM categories WHERE id = ?", healthcare}, {"DELETE FROM tags WHERE id = ?", velo},
		} {
			if _, err := w.DB.ExecContext(ctx, statement.sql, statement.id); err != nil {
				t.Errorf("the database is held while the AI is asked: %v", err)
			}
		}
	}
	result := migrosAI(w, mum, firstFile())
	sources := map[string]any{}
	for name, a := range result["articles"].(map[string]any) {
		sources[name] = a.(map[string]any)["source"]
	}
	if sources["zahnpasta"] != "fallback" || sources["brot"] != "fallback" || sources["karotten"] != "ai" {
		t.Errorf("%v", sources)
	}
	if got := sub(oneReceipt(t, result), "lines")[1]["category_id"]; got != groceries {
		t.Errorf("%v", got)
	}
}

func TestWhoImportsMigrosWhere(t *testing.T) {
	w, mum, account := household(t)
	dad := w.Register("dad", "PARENT").Headers
	teen := w.Register("teen", "CHILD").Headers
	w.AddMember("kim")
	shared := w.CreateAccount(dad, "Shared")
	teens := w.CreateAccount(teen, "Teen")
	ids := func() []string {
		return idsOf(sub(migrosPreview(w, mum, firstFile()), "accounts"))
	}
	refusedOnto := func(where string) {
		t.Helper()
		choices := M{"receipts": M{firstKey: M{"account_id": where}}}
		migrosRun(w, mum, firstFile(), choices).Want(403)
	}
	// A child with Jugendlohn is private but for viewing; a parent's account is private until shared to change
	if got := ids(); !slices.Equal(got, []string{account}) {
		t.Errorf("%v", got)
	}
	refusedOnto(teens)
	refusedOnto(shared)
	share := func(owner apitest.Headers, level string) {
		t.Helper()
		w.Exec("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES (?, ?, ?, ?)",
			level+w.UserID(owner, "dad"), w.UserID(owner, "dad"), w.UserID(mum, "mum"), level)
	}
	share(dad, "VIEW")
	refusedOnto(shared)
	w.Exec("UPDATE shares SET level = 'EDIT'")
	w.Exec("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('teen', ?, ?, 'EDIT')",
		w.UserID(teen, "teen"), w.UserID(mum, "mum"))
	got := ids()
	for _, id := range []string{account, shared, teens} {
		if !slices.Contains(got, id) {
			t.Errorf("%v misses %s", got, id)
		}
	}
	// Neither child imports, the one with Jugendlohn not even onto their own account
	for _, path := range []string{migrosPreviewPath, migrosPath} {
		migrosSend(w, teen, path, firstFile(), nil, false).Want(403)
		login, _ := w.Login("kim")
		if code := migrosSend(w, login, path, firstFile(), nil, false).Want(403).Code(); code != "read_only_child" {
			t.Errorf("%s", code)
		}
		migrosSend(w, apitest.Headers{}, path, firstFile(), nil, false).Want(401)
	}
}

// A hostile file of the largest size: very many receipts of one short line, or one line without end.
func TestHostileMigrosFiles(t *testing.T) {
	w, mum, _ := household(t)
	big := migrosHeader + "\n" + strings.Repeat("x", 1<<20)
	migrosSend(w, mum, migrosPreviewPath, big, nil, false).Want(400)
	rows := []string{}
	size := len(migrosHeader)
	for i := 0; size < 1<<20-40; i++ {
		row := fmt.Sprintf("1.1.2026;;;;%d;a;1;;1", i)
		rows, size = append(rows, row), size+len(row)+1
	}
	start := time.Now()
	got := migrosPreview(w, mum, migrosFile(rows...))
	if len(sub(got, "receipts")) != len(rows) {
		t.Errorf("%d receipts of %d", len(sub(got, "receipts")), len(rows))
	}
	t.Logf("%d receipts previewed in %v", len(rows), time.Since(start))
}
