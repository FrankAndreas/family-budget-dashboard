package api_test

// What the tests of bookings share (tests/helpers.py, and the helpers of the test files).

import (
	"maps"
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const txPath = base + "/transactions"

type M = map[string]any

// item is one line of a receipt.
func item(name string, amount float64, category string, extra ...M) M {
	out := M{"name": name, "amount": amount, "category_id": category}
	for _, more := range extra {
		maps.Copy(out, more)
	}
	return out
}

func receiptOf(w *apitest.World, headers apitest.Headers, account string, items []M, extra ...M) *apitest.Response {
	w.T.Helper()
	body := M{"account_id": account, "items": items}
	for _, more := range extra {
		maps.Copy(body, more)
	}
	return w.Client(headers).Post(txPath, body)
}

// book books an amount in the category (by name).
func book(w *apitest.World, headers apitest.Headers, account, category string, amount float64, extra ...M) M {
	w.T.Helper()
	more := M{}
	for _, part := range extra {
		maps.Copy(more, part)
	}
	return w.AddTransaction(headers, account, w.CategoryID(category), amount, more).Want(http.StatusOK).JSON()
}

func putTx(w *apitest.World, headers apitest.Headers, id any, body M) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Put(txPath+"/"+id.(string), body)
}

func deleteTx(w *apitest.World, headers apitest.Headers, id any) *apitest.Response {
	w.T.Helper()
	return w.Client(headers).Delete(txPath + "/" + id.(string))
}

// listedTx is the account's bookings, in the list's order; query is appended to the path.
func listedTx(w *apitest.World, headers apitest.Headers, account, query string) []map[string]any {
	w.T.Helper()
	return w.Client(headers).Get(base + "/accounts/" + account + "/transactions" + query).Want(http.StatusOK).List()
}

func byID(bookings []map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, b := range bookings {
		out[b["id"].(string)] = b
	}
	return out
}

func idsOf(list []map[string]any) []string {
	out := []string{}
	for _, b := range list {
		out = append(out, b["id"].(string))
	}
	return out
}

func sorted(ids []string) []string { return slices.Sorted(slices.Values(ids)) }

// sub is a list inside an answer.
func sub(booking map[string]any, key string) []map[string]any {
	out := []map[string]any{}
	for _, x := range booking[key].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func userIDs(w *apitest.World, headers apitest.Headers) map[string]string {
	w.T.Helper()
	ids := map[string]string{}
	for _, u := range w.Client(headers).Get(base + "/users").Want(http.StatusOK).List() {
		ids[u["username"].(string)] = u["id"].(string)
	}
	return ids
}

// statementLine is a line of a bank statement: the text, the amount and the day booked.
type statementLine struct {
	text   string
	amount float64
	booked string
}

func bankLine(text string, amount float64, booked ...string) statementLine {
	l := statementLine{text, amount, "2026-09-01"}
	if len(booked) > 0 {
		l.booked = booked[0]
	}
	return l
}

// statement imports the lines as a bank export into the account, which has to have an IBAN.
func statement(w *apitest.World, headers apitest.Headers, account string, lines ...statementLine) {
	w.T.Helper()
	var iban string
	if err := w.DB.QueryRow("SELECT iban FROM accounts WHERE id = ?", account).Scan(&iban); err != nil {
		w.T.Fatal(err)
	}
	texts := []string{}
	for _, l := range lines {
		texts = append(texts, bankCSVLine(l.text, strconv.FormatFloat(l.amount, 'f', 2, 64), l.booked, iban))
	}
	if n := importedCount(w.T, bankRun(w, headers, bankFile(texts...))); int(n) != len(lines) {
		w.T.Fatalf("%v of %d lines imported", n, len(lines))
	}
}

func wantDetail(t testing.TB, r *apitest.Response, status int, detail string) {
	t.Helper()
	r.Want(status)
	if r.Detail() != detail {
		t.Errorf("detail %q, want %q", r.Detail(), detail)
	}
}
