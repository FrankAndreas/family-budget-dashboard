package api_test

// tests/test_migros_import.py: Migros receipts from the Cumulus export, onto their bank payment, articles by rule → AI →
// fallback, learnt as rules. Invented stores and articles only.

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

const (
	migrosPath        = importPath + "/migros"
	migrosPreviewPath = migrosPath + "/preview"
	migrosHeader      = "Datum;Zeit;Filiale;Kassennummer;Transaktionsnummer;Artikel;Menge;Aktion;Umsatz"
	firstKey          = "migros:12.09.2026:11:35:25:Filiale Muster:270:133"
	newerKey          = "migros:12.09.2026:17:02:00:Filiale Muster:270:140"
)

// Brot 3.50 + Zahnpasta 6.95 + Karotten 1.95 = 12.40
var firstReceipt = []string{
	"12.09.2026;11:35:25;Filiale Muster;270;133;Brot;1;0.00;3.50",
	"12.09.2026;11:35:25;Filiale Muster;270;133;Zahnpasta;1;0.00;6.95",
	"12.09.2026;11:35:25;Filiale Muster;270;133;Karotten;1;0.00;1.95",
}

func migrosFile(rows ...string) string { return csvOf(migrosHeader, rows...) }

func firstFile(more ...string) string { return migrosFile(slices.Concat(firstReceipt, more)...) }

// migrosSend is send(): the file, the choices if there are any, and whether the AI is asked.
func migrosSend(w *apitest.World, headers apitest.Headers, path, content string, choices any, askAI bool) *apitest.Response {
	w.T.Helper()
	data := map[string]string{}
	if choices != nil {
		data = changesField(w.T, "choices", choices)
	}
	if askAI {
		data["ai"] = "1"
	}
	return w.Client(headers).Upload(path, "kassenbeleg.csv", []byte(content), data)
}

func migrosPreview(w *apitest.World, headers apitest.Headers, content string, choices ...any) map[string]any {
	w.T.Helper()
	var sent any
	if len(choices) > 0 {
		sent = choices[0]
	}
	return migrosSend(w, headers, migrosPreviewPath, content, sent, false).Want(200).JSON()
}

func migrosAI(w *apitest.World, headers apitest.Headers, content string) map[string]any {
	w.T.Helper()
	return migrosSend(w, headers, migrosPreviewPath, content, nil, true).Want(200).JSON()
}

func migrosRun(w *apitest.World, headers apitest.Headers, content string, choices any) *apitest.Response {
	w.T.Helper()
	return migrosSend(w, headers, migrosPath, content, choices, false)
}

// choicesOf is what the frontend sends back: the preview's articles and receipts as shown, with some receipts changed.
func choicesOf(result map[string]any, changed ...map[string]M) M {
	receipts := M{}
	for _, r := range sub(result, "receipts") {
		choice := M{"include": r["include"], "payment": r["payment"], "account_id": r["account_id"]}
		for _, c := range changed {
			for key, value := range c[r["key"].(string)] {
				choice[key] = value
			}
		}
		receipts[r["key"].(string)] = choice
	}
	return M{"articles": result["articles"], "receipts": receipts}
}

func oneReceipt(t testing.TB, result map[string]any) map[string]any {
	t.Helper()
	found := sub(result, "receipts")
	if len(found) != 1 {
		t.Fatalf("%d receipts", len(found))
	}
	return found[0]
}

func receiptsBy(result map[string]any, key string, value func(map[string]any) any) map[any]any {
	out := map[any]any{}
	for _, r := range sub(result, "receipts") {
		out[r[key]] = value(r)
	}
	return out
}

func paymentIDs(receipt map[string]any) []string { return idsOf(sub(receipt, "payments")) }

func ruleBook(w *apitest.World, headers apitest.Headers, path string) map[any]any {
	w.T.Helper()
	out := map[any]any{}
	for _, r := range w.Client(headers).Get(base + path).Want(200).List() {
		out[r["name"]] = []any{r["category"], r["tag_ids"]}
	}
	return out
}

func migrosSuggestions(w *apitest.World, headers apitest.Headers) map[any]any {
	w.T.Helper()
	return ruleBook(w, headers, "/article-rules/suggestions")
}

func migrosRules(w *apitest.World, headers apitest.Headers) map[any]any {
	w.T.Helper()
	return ruleBook(w, headers, "/article-rules")
}

func migrosAIWorld(t *testing.T) (*apitest.World, apitest.Headers, string, *scripted) {
	t.Helper()
	w, fake := aiWorld(t)
	fake.answer = textsAnswer(t, M{"Zahnpasta": M{"category": "Healthcare", "tags": []any{}}})
	mum := w.Register("mum", "PARENT").Headers
	return w, mum, ibanAccount(w, mum, "Household", householdCH), fake
}

// asked are the article names of the one question.
func askedNames(t testing.TB, fake *scripted) []string {
	t.Helper()
	_, list, _ := strings.Cut(sentText(t, fake), ai.ArticleMarker)
	var names []string
	if err := json.Unmarshal([]byte(list), &names); err != nil {
		t.Fatal(err)
	}
	return names
}

func debit(booked, balance string) string {
	return bankCSVLine("Einkauf Debit Migros", "-12.40", booked, "", balance)
}

var twint = bankCSVLine("Einkauf TWINT Migros", "-12.40", "2026-09-13")

func bankImported(w *apitest.World, headers apitest.Headers, lines ...string) {
	w.T.Helper()
	bankRun(w, headers, bankFile(lines...)).Want(200)
}

func TestPreviewFindsThePaymentAndBooksOntoIt(t *testing.T) {
	w, mum, account := household(t)
	bankImported(w, mum, twint)
	payment := only(w, mum, account)
	result := migrosPreview(w, mum, firstFile())
	found := oneReceipt(t, result)
	wantValues(t, found, M{"key": firstKey, "total": 12.4, "status": "new", "include": true,
		"date": "2026-09-12", "time": "11:35:25", "store": "Filiale Muster", "payment": payment})
	if got := paymentIDs(found); !reflect.DeepEqual(got, []string{payment}) {
		t.Errorf("%v", got)
	}

	got := migrosRun(w, mum, firstFile(), choicesOf(result)).Want(200).JSON()
	wantValues(t, got, M{"onto_payments": 1.0, "booked": 0.0})
	listed := listedTx(w, mum, account, "")
	if len(listed) != 1 {
		t.Fatalf("%v", listed)
	}
	booking := listed[0]
	wantValues(t, booking, M{"id": payment, "description": "Migros Filiale Muster", "reference": firstKey, "amount": -12.4})
	if got := rowColumn(sub(booking, "items"), "name"); !reflect.DeepEqual(got, []any{"Brot", "Zahnpasta", "Karotten"}) {
		t.Errorf("%v", got)
	}
	if got := booking["state"].(map[string]any)["confirmation"]; got != "confirmed" {
		t.Errorf("%v", got)
	}
}

func TestNoPaymentBooksNewAndBankImportFindsItLater(t *testing.T) {
	w, mum, account := household(t)
	result := migrosPreview(w, mum, firstFile())
	wantValues(t, oneReceipt(t, result), M{"payment": "new", "account_id": account})
	if got := migrosRun(w, mum, firstFile(), choicesOf(result)).Want(200).JSON()["booked"]; got != 1.0 {
		t.Errorf("%v", got)
	}
	booking := only(w, mum, account)
	bankImported(w, mum, twint)
	if got := only(w, mum, account); got != booking {
		t.Errorf("%v", got)
	}
	if got := stateOf(w, mum, account, booking)["confirmation"]; got != "confirmed" {
		t.Errorf("%v", got)
	}
}

func TestRuleThenAiThenFallback(t *testing.T) {
	w, mum, _, fake := migrosAIWorld(t)
	w.Client(mum).Post(base+"/article-rules", M{"name": "Brot", "category_id": w.CategoryID("Other Expense")}).Want(200)
	content := firstFile("12.09.2026;11:35:25;Filiale Muster;270;133;brot ;1;0.00;1.00")
	result := migrosAI(w, mum, content)
	sources := map[string]any{}
	for name, a := range result["articles"].(map[string]any) {
		sources[name] = []any{a.(map[string]any)["source"], a.(map[string]any)["category_id"]}
	}
	want := map[string]any{
		"brot":      []any{"rule", w.CategoryID("Other Expense")},
		"zahnpasta": []any{"ai", w.CategoryID("Healthcare")},
		"karotten":  []any{"fallback", w.CategoryID("Groceries")},
	}
	if !reflect.DeepEqual(sources, want) {
		t.Errorf("%v", sources)
	}
	// One question, with each unknown article once
	if got := askedNames(t, fake); !reflect.DeepEqual(got, []string{"Zahnpasta", "Karotten"}) {
		t.Errorf("%v", got)
	}
	// The AI's answer is only proposed; the fallback proposes nothing
	if result["ai"].(map[string]any)["status"] != "ok" || result["new_suggestions"] != 1.0 {
		t.Errorf("%v %v", result["ai"], result["new_suggestions"])
	}
	// The receipt's Brot lines are one line (3.50 + 1.00)
	line := sub(sub(result, "receipts")[0], "lines")[0]
	wantValues(t, line, M{"name": "Brot", "amount": 4.5})

	if got := migrosRun(w, mum, content, choicesOf(result)).Want(200).JSON()["suggestions"]; got != 1.0 {
		t.Errorf("%v", got)
	}
	if got := migrosRules(w, mum); !reflect.DeepEqual(got, map[any]any{"Brot": []any{"Other Expense", []any{}}}) {
		t.Errorf("%v", got)
	}
	if got := migrosSuggestions(w, mum); !reflect.DeepEqual(got, map[any]any{"Zahnpasta": []any{"Healthcare", []any{}}}) {
		t.Errorf("%v", got)
	}
}

func TestAiOffLeavesTheFallbackWithoutRules(t *testing.T) {
	w, mum, _ := household(t)
	result := migrosAI(w, mum, firstFile())
	for name, a := range result["articles"].(map[string]any) {
		if a.(map[string]any)["source"] != "fallback" {
			t.Errorf("%s: %v", name, a)
		}
	}
	if result["ai"].(map[string]any)["status"] != "off" || result["new_suggestions"] != 0.0 {
		t.Errorf("%v %v", result["ai"], result["new_suggestions"])
	}
	if got := migrosRun(w, mum, firstFile(), choicesOf(result)).Want(200).JSON()["suggestions"]; got != 0.0 {
		t.Errorf("%v", got)
	}
	if r, s := migrosRules(w, mum), migrosSuggestions(w, mum); len(r)+len(s) != 0 {
		t.Errorf("%v %v", r, s)
	}
}

func TestChangedArticleUpdatesItsRule(t *testing.T) {
	w, mum, _ := household(t)
	kinder := w.Client(mum).Post(base+"/tags", M{"name": "Kinder"}).Want(200).JSON()["id"]
	w.Client(mum).Post(base+"/article-rules", M{"name": "Brot", "category_id": w.CategoryID("Groceries")}).Want(200)
	choices := choicesOf(migrosPreview(w, mum, firstFile()))
	choices["articles"].(map[string]any)["brot"] = M{
		"category_id": w.CategoryID("Other Expense"), "tag_ids": []any{kinder}, "source": "change",
	}
	again := migrosPreview(w, mum, firstFile(), choices)
	if again["articles"].(map[string]any)["brot"].(map[string]any)["source"] != "change" || again["new_suggestions"] != 1.0 {
		t.Errorf("%v", again)
	}
	if got := migrosRun(w, mum, firstFile(), choices).Want(200).JSON()["suggestions"]; got != 1.0 {
		t.Errorf("%v", got)
	}
	// The rule stays until a parent adds the suggestion
	if got := migrosRules(w, mum); !reflect.DeepEqual(got, map[any]any{"Brot": []any{"Groceries", []any{}}}) {
		t.Errorf("%v", got)
	}
	want := map[any]any{"Brot": []any{"Other Expense", []any{kinder}}}
	if got := migrosSuggestions(w, mum); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestReimportIsAlreadyImported(t *testing.T) {
	w, mum, _ := household(t)
	result := migrosPreview(w, mum, firstFile())
	migrosRun(w, mum, firstFile(), choicesOf(result)).Want(200)
	wantValues(t, oneReceipt(t, migrosPreview(w, mum, firstFile())), M{"status": "imported", "include": false})
	// Ticked anyway: still not booked again
	if got := migrosRun(w, mum, firstFile(), choicesOf(result)).Want(200).JSON()["booked"]; got != 0.0 {
		t.Errorf("%v", got)
	}
}

func TestMaybeBookedIsUnticked(t *testing.T) {
	w, mum, account := household(t)
	body := M{"account_id": account, "date": "2026-09-12T10:00:00Z", "description": "Migros",
		"items": []M{{"name": "Einkauf", "amount": 12.4, "category_id": w.CategoryID("Groceries")}}}
	w.Client(mum).Post(txPath, body).Want(200)
	wantValues(t, oneReceipt(t, migrosPreview(w, mum, firstFile())), M{"status": "maybe_booked", "include": false})
}

func TestReceiptNotPositiveIsAnError(t *testing.T) {
	w, mum, _ := household(t)
	content := firstFile("05.09.2026;10:42:10;Beispiel Markt;267;14;CUMULUS BON 5.-;0;0;-5.00")
	result := migrosPreview(w, mum, content)
	states := receiptsBy(result, "store", func(r map[string]any) any { return []any{r["status"], r["include"]} })
	want := map[any]any{"Filiale Muster": []any{"new", true}, "Beispiel Markt": []any{"error", false}}
	if !reflect.DeepEqual(states, want) {
		t.Errorf("%v", states)
	}
	choices := choicesOf(result)
	for _, found := range choices["receipts"].(M) {
		found.(M)["include"] = true
	}
	if got := migrosRun(w, mum, content, choices).Want(200).JSON()["booked"]; got != 1.0 {
		t.Errorf("%v", got)
	}
}

func TestVoucherIsADiscountLineInTheMainCategory(t *testing.T) {
	w, mum, _ := household(t)
	result := migrosPreview(w, mum, firstFile("12.09.2026;11:35:25;Filiale Muster;270;133;CUMULUS BON 5.-;0;0;-5.00"))
	found := oneReceipt(t, result)
	if found["total"] != 7.4 {
		t.Errorf("%v", found["total"])
	}
	lines := sub(found, "lines")
	want := map[string]any{"key": "cumulus bon 5.-", "name": "CUMULUS BON 5.-", "amount": -5.0,
		"category_id": w.CategoryID("Groceries"), "tag_ids": []any{}, "source": "discount"}
	if got := lines[len(lines)-1]; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if _, there := result["articles"].(map[string]any)["cumulus bon 5.-"]; there {
		t.Errorf("%v", result["articles"])
	}
}

func secondReceipt(amount ...string) []string {
	rows := []string{}
	for _, row := range firstReceipt {
		rows = append(rows, strings.ReplaceAll(strings.ReplaceAll(row, "11:35:25", "17:02:00"), ";133;", ";140;"))
	}
	if len(amount) > 0 {
		return []string{strings.ReplaceAll(rows[0], ";3.50", ";"+amount[0])}
	}
	return rows
}

func onDay(day string, rows []string) []string {
	for i := range rows {
		rows[i] = strings.ReplaceAll(rows[i], "12.09.2026", day)
	}
	return rows
}

func TestTwoReceiptsNeverShareAPayment(t *testing.T) {
	w, mum, _ := household(t)
	bankImported(w, mum, twint, debit("2026-09-14", "987.6"))
	content := firstFile(secondReceipt()...)
	result := migrosPreview(w, mum, content)
	payments := rowColumn(sub(result, "receipts"), "payment")
	if len(payments) != 2 || payments[0] == payments[1] || slices.Contains(payments, any("new")) {
		t.Fatalf("%v", payments)
	}
	// Chosen twice on purpose: refused
	choices := choicesOf(result)
	receipts := choices["receipts"].(M)
	receipts[newerKey].(M)["payment"] = receipts[firstKey].(M)["payment"]
	migrosSend(w, mum, migrosPreviewPath, content, choices, false).Want(400)
}

func TestFailedImportSavesNothing(t *testing.T) {
	w, mum, account, _ := migrosAIWorld(t)
	result := migrosAI(w, mum, firstFile())
	choices := choicesOf(result, map[string]M{firstKey: {"account_id": "nope"}})
	if got := migrosRun(w, mum, firstFile(), choices).Status; got != 403 && got != 404 {
		t.Errorf("%d", got)
	}
	if got := listedTx(w, mum, account, ""); len(got) != 0 {
		t.Errorf("%v", got)
	}
	if r, s := migrosRules(w, mum), migrosSuggestions(w, mum); len(r)+len(s) != 0 {
		t.Errorf("%v %v", r, s)
	}
}

func TestOtherParentsUnsharedAccountIsNotOffered(t *testing.T) {
	w, mum, account := household(t)
	dad := w.Register("dad", "PARENT").Headers
	dads := w.CreateAccount(dad, "Dad bank")
	result := migrosPreview(w, mum, firstFile())
	if got := rowColumn(sub(result, "accounts"), "id"); !reflect.DeepEqual(got, []any{account}) {
		t.Errorf("%v", got)
	}
	migrosRun(w, mum, firstFile(), choicesOf(result, map[string]M{firstKey: {"account_id": dads}})).Want(403)
}

func TestParentsOnlyAndMigrosFilesOnly(t *testing.T) {
	w, mum, _ := household(t)
	kid := w.Register("kid", "CHILD").Headers
	migrosSend(w, kid, migrosPreviewPath, firstFile(), nil, false).Want(403)
	migrosSend(w, mum, migrosPreviewPath, "date,amount\n2026-09-01,3\n", nil, false).Want(400)
}

func TestTypedReceiptOnAnotherDayIsNotMaybeBooked(t *testing.T) {
	w, mum, account := household(t)
	body := M{"account_id": account, "date": "2026-09-20T12:00:00Z", "description": "Muster Laden",
		"items": []M{{"name": "Einkauf", "amount": 12.4, "category_id": w.CategoryID("Groceries")}}}
	w.Client(mum).Post(txPath, body).Want(200)
	wantValues(t, oneReceipt(t, migrosPreview(w, mum, firstFile())), M{"status": "new"})
}

// The whole-branch review's findings (2026-10-28)

func TestExactMatchWinsOverANearOne(t *testing.T) {
	w, mum, account := household(t)
	bankImported(w, mum, twint)
	payment := only(w, mum, account)
	// A newer receipt of 12.90 (paid by card) is within CHF 1.00, but the older one is exact
	result := migrosPreview(w, mum, firstFile(onDay("14.09.2026", secondReceipt("12.90"))...))
	got := receiptsBy(result, "total", func(r map[string]any) any { return r["payment"] })
	if !reflect.DeepEqual(got, map[any]any{12.4: payment, 12.9: "new"}) {
		t.Errorf("%v", got)
	}
}

func TestUntickedReceiptLeavesItsPayment(t *testing.T) {
	w, mum, account := household(t)
	bankImported(w, mum, twint)
	payment := only(w, mum, account)
	content := firstFile(secondReceipt()...)
	result := migrosPreview(w, mum, content, M{"articles": M{}, "receipts": M{newerKey: M{"include": false}}})
	got := receiptsBy(result, "key", func(r map[string]any) any { return []any{r["include"], r["payment"]} })
	want := map[any]any{newerKey: []any{false, "new"}, firstKey: []any{true, payment}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestPaymentChosenForAnotherReceiptMoves(t *testing.T) {
	w, mum, _ := household(t)
	bankImported(w, mum, twint, debit("2026-09-14", "987.6"))
	content := firstFile(secondReceipt()...)
	payment := func(r map[string]any) any { return r["payment"] }
	first := receiptsBy(migrosPreview(w, mum, content), "key", payment)
	// The person gives the newer receipt the payment the older one had: only that choice is sent
	wanted := first[firstKey]
	result := migrosPreview(w, mum, content, M{"articles": M{}, "receipts": M{newerKey: M{"payment": wanted}}})
	after := receiptsBy(result, "key", payment)
	if after[newerKey] != wanted || after[firstKey] != first[newerKey] {
		t.Errorf("%v, before %v", after, first)
	}
	// Every payment is offered, also the one another receipt holds
	for _, r := range sub(result, "receipts") {
		if len(sub(r, "payments")) != 2 {
			t.Errorf("%v", r["payments"])
		}
	}
}

func TestNewReceiptsDefaultToTheNewestMatchedAccount(t *testing.T) {
	w, mum, account := household(t)
	joint := ibanAccount(w, mum, "Joint", jointCH)
	bankImported(w, mum, bankCSVLine("Einkauf TWINT Migros", "-12.40", "2026-09-13", "CH5604835012345678009"))
	// The newest receipt has no statement line yet: it goes where the matched one went
	result := migrosPreview(w, mum, firstFile(onDay("20.09.2026", secondReceipt("20.00"))...))
	got := receiptsBy(result, "total", func(r map[string]any) any { return []any{r["payment"] != "new", r["account_id"]} })
	if got[12.4].([]any)[0] != true || !reflect.DeepEqual(got[20.0], []any{false, joint}) || account == joint {
		t.Errorf("%v", got)
	}
}

func TestConverterBookingIsAlreadyImported(t *testing.T) {
	w, mum, account := household(t)
	w.AddTransaction(mum, account, w.CategoryID("Groceries"), 12.4, M{"date": "2026-09-12T10:00:00Z",
		"description": "Migros Filiale Muster", "reference": "migros:2026-09-12:Filiale Muster:270:133:Groceries:",
	}).Want(200)
	wantValues(t, oneReceipt(t, migrosPreview(w, mum, firstFile())), M{"status": "imported", "include": false})
}

func TestReceiptExpectedIsMetByTheImport(t *testing.T) {
	w, mum, account := household(t)
	bankImported(w, mum, twint)
	payment := only(w, mum, account)
	putTx(w, mum, payment, M{"receipt_expected": true}).Want(200)
	if stateOf(w, mum, account, payment)["receipt_missing"] != true {
		t.Error("no receipt is missing")
	}
	migrosRun(w, mum, firstFile(), choicesOf(migrosPreview(w, mum, firstFile()))).Want(200)
	if stateOf(w, mum, account, payment)["receipt_missing"] != false {
		t.Error("the receipt is still missing")
	}
}

func TestLineKeyIsTheServers(t *testing.T) {
	w, mum, _ := household(t)
	content := migrosFile("12.09.2026;11:35:25;Filiale Muster;270;133;Weißwurst;1;0.00;4.20")
	found := oneReceipt(t, migrosPreview(w, mum, content))
	if got := sub(found, "lines")[0]["key"]; got != "weisswurst" {
		t.Errorf("%v", got)
	}
	choices := M{"articles": M{"weisswurst": M{
		"category_id": w.CategoryID("Other Expense"), "tag_ids": []any{}, "source": "change",
	}}, "receipts": M{}}
	again := oneReceipt(t, migrosPreview(w, mum, content, choices))
	if got := sub(again, "lines")[0]["category_id"]; got != w.CategoryID("Other Expense") {
		t.Errorf("%v", got)
	}
}

func TestFailedImportRollsBackReceiptsAlreadyBooked(t *testing.T) {
	w, mum, account := household(t)
	// The newer receipt (booked first) is fine, the older one's account is not
	choices := M{"articles": M{}, "receipts": M{firstKey: M{"account_id": "nope"}}}
	migrosRun(w, mum, firstFile(secondReceipt()...), choices).Want(404)
	if got := listedTx(w, mum, account, ""); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestAiAskedOnlyAboutReceiptsToImport(t *testing.T) {
	w, mum, _, fake := migrosAIWorld(t)
	result := migrosPreview(w, mum, firstFile())
	migrosRun(w, mum, firstFile(), choicesOf(result)).Want(200)
	migrosAI(w, mum, firstFile("20.09.2026;10:00:00;Filiale Muster;270;150;Seife;1;0.00;2.40"))
	if got := askedNames(t, fake); !reflect.DeepEqual(got, []string{"Seife"}) {
		t.Errorf("%v", got)
	}
}

func TestReceiptJustAfterMidnight(t *testing.T) {
	// 13.09. 00:30 in Zurich is 12.09. 22:30 UTC: the Swiss day counts, for the payment and for "possibly booked"
	w, mum, account := household(t)
	bankImported(w, mum, bankCSVLine("Einkauf TWINT Migros", "-12.40", "2026-09-09"))
	night := []string{}
	for _, row := range firstReceipt {
		night = append(night, strings.ReplaceAll(row, "12.09.2026;11:35:25", "13.09.2026;00:30:00"))
	}
	// Paid 3 days before the Swiss day at the most: the 9th is too early for the 13th (but not for the UTC 12th)
	wantValues(t, oneReceipt(t, migrosPreview(w, mum, migrosFile(night...))), M{"date": "2026-09-13", "payment": "new"})
	body := M{"account_id": account, "date": "2026-09-12T22:40:00Z", "description": "Migros",
		"items": []M{{"name": "Einkauf", "amount": 12.4, "category_id": w.CategoryID("Groceries")}}}
	w.Client(mum).Post(txPath, body).Want(200)
	wantValues(t, oneReceipt(t, migrosPreview(w, mum, migrosFile(night...))), M{"status": "maybe_booked"})
}
