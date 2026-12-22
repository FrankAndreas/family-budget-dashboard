package api_test

// tests/test_bank_ai.py: the AI suggests categories for bank rows no rule recognises; only the booking texts are sent.

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ai"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func bankAI(t *testing.T, options ...apitest.Option) (*apitest.World, apitest.Headers, *scripted) {
	t.Helper()
	w, fake := aiWorld(t, options...)
	mum := w.Register("mum", "PARENT").Headers
	ibanAccount(w, mum, "Household", householdCH)
	return w, mum, fake
}

func textsAnswer(t testing.TB, mapping any) string {
	t.Helper()
	raw, err := json.Marshal(mapping)
	if err != nil {
		t.Fatal(err)
	}
	return "Gerne:\n```json\n" + string(raw) + "\n```"
}

func sentText(t testing.TB, fake *scripted) string {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.sent) != 1 {
		t.Fatalf("%d calls", len(fake.sent))
	}
	texts := []string{}
	for _, part := range fake.sent[0] {
		texts = append(texts, part.Text)
	}
	return strings.Join(texts, " ")
}

func calls(fake *scripted) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return len(fake.sent)
}

func previewWithAI(w *apitest.World, headers apitest.Headers, content string) map[string]any {
	w.T.Helper()
	return bankPreview(w, headers, content, map[string]string{"ai": "1"})
}

func aiOf(result map[string]any) map[string]any { return result["ai"].(map[string]any) }

var aiFile = bankFile(
	bankCSVLine("Einkauf TWINT Muster Stans", "-84.30", "", "", "915.70"),
	bankCSVLine("Kiosk Beispiel", "-3.50"),
	bankCSVLine("Kiosk Beispiel", "-4.00", "2026-09-02"),
	bankCSVLine("Gutschrift Beispiel AG", "5000"),
)

func TestAiSuggestsForFallbackRowsOnly(t *testing.T) {
	w, mum, fake := bankAI(t)
	w.Client(mum).Post(importRulesPath, M{"text": "MUSTER", "category_id": w.CategoryID("Groceries")}).Want(200)
	fake.answer = textsAnswer(t, M{"Kiosk Beispiel": "Dining Out", "Gutschrift Beispiel AG": "Salary"})
	result := previewWithAI(w, mum, aiFile)
	suggestion := func(c string) map[string]any { return map[string]any{"category": c, "source": "ai"} }
	want := map[string]any{"3": suggestion("Dining Out"), "4": suggestion("Dining Out"), "5": suggestion("Salary")}
	if aiOf(result)["status"] != "ok" || !reflect.DeepEqual(aiOf(result)["suggestions"], want) {
		t.Errorf("%v", aiOf(result))
	}
	rows := rowsOf(result)
	for i, want := range [][]any{{"Groceries", "rule"}, {"Dining Out", "ai"}, {"Dining Out", "ai"}, {"Salary", "ai"}} {
		if got := rowValues(rows[i], "category", "source"); !reflect.DeepEqual(got, want) {
			t.Errorf("%d: %v", i, got)
		}
	}
	text := sentText(t, fake)
	if strings.Count(text, "Kiosk Beispiel") != 1 || strings.Contains(text, "Einkauf TWINT Muster Stans") {
		t.Errorf("%q", text)
	}
}

func TestOnlyTextsAreSent(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{})
	previewWithAI(w, mum, aiFile)
	text := sentText(t, fake)
	for _, secret := range []string{"CH93", "9300762011623852957", "84.30", "915.70", "1000.0", "2026-09", "5000"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s was sent: %q", secret, text)
		}
	}
}

func TestAiOnlyWhenAsked(t *testing.T) {
	w, mum, fake := bankAI(t)
	result := bankPreview(w, mum, aiFile)
	if _, ok := result["ai"]; ok || calls(fake) != 0 {
		t.Errorf("%v", result["ai"])
	}
}

func TestAiOff(t *testing.T) {
	w, mum := bankMum(t)
	got := aiOf(previewWithAI(w, mum, aiFile))
	if !reflect.DeepEqual(got, map[string]any{"status": "off", "message": nil, "suggestions": map[string]any{}}) {
		t.Errorf("%v", got)
	}
	if n := count(w, "receipt_reads"); n != 0 {
		t.Errorf("%d reads", n)
	}
}

func TestAiFailureKeepsFallback(t *testing.T) {
	for _, failure := range []string{"unavailable", "nonsense"} {
		t.Run(failure, func(t *testing.T) {
			w, mum, fake := bankAI(t)
			fake.answer = "no idea"
			if failure == "unavailable" {
				fake.err = ai.ErrUnavailable
			}
			result := previewWithAI(w, mum, aiFile)
			wantValues(t, aiOf(result), M{"status": "failed", "message": "The AI couldn't suggest categories this time"})
			wantCategories(t, rowColumn(rowsOf(result), "category"), "Unsorted", "Unsorted", "Unsorted", "Other Income")
		})
	}
}

func TestAiLimitKeepsFallback(t *testing.T) {
	w, mum, fake := bankAI(t, aiOn(1))
	fake.answer = textsAnswer(t, M{})
	if got := aiOf(previewWithAI(w, mum, aiFile))["status"]; got != "ok" {
		t.Errorf("%v", got)
	}
	got := aiOf(previewWithAI(w, mum, aiFile))
	if got["status"] != "limit" || !strings.Contains(got["message"].(string), "minute") || calls(fake) != 1 {
		t.Errorf("%v, %d calls", got, calls(fake))
	}
}

func TestUnknownOrWrongKindNamesDropped(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{"Kiosk Beispiel": "Salary", "Einkauf TWINT Muster Stans": "Nonsense", "Other": "Groceries"})
	got := aiOf(previewWithAI(w, mum, aiFile))
	if got["status"] != "ok" || len(got["suggestions"].(map[string]any)) != 0 {
		t.Errorf("%v", got)
	}
}

func TestAiNeverSuggestsTransfer(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{"Kiosk Beispiel": "Transfer", "Gutschrift Beispiel AG": "Settle up"})
	if got := aiOf(previewWithAI(w, mum, aiFile))["suggestions"].(map[string]any); len(got) != 0 {
		t.Errorf("%v", got)
	}
	text := sentText(t, fake)
	for _, name := range []string{"Transfer", "Settle up", "Unknown expense", "Unsorted"} {
		if strings.Contains(text, name) {
			t.Errorf("%s was sent", name)
		}
	}
}

func TestGermanNames(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{"Kiosk Beispiel": "Auswärts essen"})
	got := aiOf(previewWithAI(w, mum, aiFile))["suggestions"].(map[string]any)["3"].(map[string]any)
	if got["category"] != "Dining Out" {
		t.Errorf("%v", got)
	}
}

// Python sets MAX_TEXTS to 2; here the file has more than the 200 texts.
func TestCapped(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{})
	lines := []string{}
	for i := range 150 {
		lines = append(lines, bankCSVLine(fmt.Sprintf("Kiosk %03d", i), "-1"), bankCSVLine(fmt.Sprintf("Lohn %03d", i), "1"))
	}
	got := aiOf(previewWithAI(w, mum, bankFile(lines...)))
	wantValues(t, got, M{"status": "capped", "message": "The AI looked at the first 200 texts; the rest stay unsorted"})
	text := sentText(t, fake)
	_, asked, _ := strings.Cut(text, ai.TextMarker)
	var texts struct{ Out, In []string }
	if err := json.Unmarshal([]byte(asked), &texts); err != nil {
		t.Fatal(err)
	}
	// The money out first, then money in up to the limit
	if len(texts.Out) != 150 || len(texts.In) != 50 || !slices.Contains(texts.In, "Lohn 049") {
		t.Errorf("%d out, %d in", len(texts.Out), len(texts.In))
	}
}

func TestAiSuggestionBooksAndCanBeRemembered(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{"Kiosk Beispiel": "Dining Out"})
	suggestions := aiOf(previewWithAI(w, mum, aiFile))["suggestions"].(map[string]any)
	suggestions["3"].(map[string]any)["remember"] = "Kiosk"
	if n := importedCount(t, bankRun(w, mum, aiFile, changesField(t, "changes", suggestions))); n != 4 {
		t.Errorf("%v", n)
	}
	if got := rulePairs(ruleList(w, mum)); !slices.Equal(got, []string{"Kiosk=Dining Out"}) {
		t.Errorf("%v", got)
	}
}

func TestAlreadyBookedRowsNotSent(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{})
	if n := importedCount(t, bankRun(w, mum, aiFile)); n != 4 {
		t.Errorf("%v", n)
	}
	result := previewWithAI(w, mum, aiFile)
	if result["duplicates"] != 4.0 || calls(fake) != 0 || len(aiOf(result)["suggestions"].(map[string]any)) != 0 {
		t.Errorf("%v, %d calls", result, calls(fake))
	}
}

// Names of people in TWINT and transfer texts stay at home; those rows stay unsorted.
func TestPersonToPersonTextsAreNotSent(t *testing.T) {
	w, mum, fake := bankAI(t)
	fake.answer = textsAnswer(t, M{})
	result := previewWithAI(w, mum, bankFile(
		bankCSVLine("TWINT Geld gesendet an Max Muster", "-20"),
		bankCSVLine("TWINT Geld erhalten von Erika Beispiel", "15"),
		bankCSVLine("Gutschrift von Erika Beispiel", "50"),
		bankCSVLine("Überweisung an Max Muster", "-30"),
		bankCSVLine("Einkauf TWINT Muster Stans", "-5"),
	))
	text := sentText(t, fake)
	if strings.Contains(text, "Max Muster") || strings.Contains(text, "Erika Beispiel") ||
		!strings.Contains(text, "Einkauf TWINT Muster Stans") {
		t.Errorf("%q", text)
	}
	wantCategories(t, rowColumn(rowsOf(result), "category")[:4], "Unsorted", "Other Income", "Other Income", "Unsorted")
}
