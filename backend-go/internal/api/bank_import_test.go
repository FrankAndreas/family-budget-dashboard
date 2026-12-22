package api_test

// tests/test_bank_import.py: the Raiffeisen CSV uploaded directly in the import: lines find their account by IBAN.
// All IBANs, texts and amounts are invented (the repository is public).

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apitest"
)

func bankMum(t *testing.T) (*apitest.World, apitest.Headers) {
	t.Helper()
	w := apitest.New(t)
	mum := w.Register("mum", "PARENT").Headers
	ibanAccount(w, mum, "Household", householdCH)
	return w, mum
}

func TestBankRowsGoToAccountByIban(t *testing.T) {
	w, mum := bankMum(t)
	joint := ibanAccount(w, mum, "Joint", jointCH)
	compact := strings.ReplaceAll(jointCH, " ", "")
	result := bankPreview(w, mum, bankFile(
		bankCSVLine("Zahlung Muster Versand", "-2.0"), bankCSVLine("Gutschrift Muster AG", "100", "", compact)))
	out, credit := rowsOf(result)[0], rowsOf(result)[1]
	wantValues(t, out, M{"status": "ok", "account": "Household", "amount": "2.00", "category": "Unsorted"})
	wantValues(t, credit, M{"status": "ok", "account": "Joint", "category": "Other Income"})
	got := bankRun(w, mum, bankFile(bankCSVLine("Gutschrift Muster AG", "100", "", jointCH)))
	if n := importedCount(t, got); n != 1 {
		t.Errorf("%v", n)
	}
	if got := w.Balance(mum, joint); got != 100 {
		t.Errorf("%v", got)
	}
}

func TestCardLineUsesPurchaseDateAndMerchant(t *testing.T) {
	w, mum := bankMum(t)
	row := rowsOf(bankPreview(w, mum, bankFile(bankCSVLine(cardText, "-22.10", "2026-09-08"))))[0]
	wantValues(t, row, M{"description": "Bäckerei Muster", "date": "2026-09-06T08:45:00+02:00"})
	bankRun(w, mum, bankFile(bankCSVLine(cardText, "-22.10"))).Want(200)
	household := w.Client(mum).Get(accountsPath).Want(200).List()[0]["id"].(string)
	booked := listedTx(w, mum, household, "")
	if len(booked) != 1 || !strings.HasPrefix(booked[0]["date"].(string), "2026-09-06T06:45") {
		t.Errorf("%v", booked)
	}
}

func TestTextLosesIbanAndCardNumber(t *testing.T) {
	w, mum := bankMum(t)
	text := "Zahlung an CH56 0483 5012 3456 7800 9 Muster, Debit Mastercard-Nr. 123456xxxxxx1234"
	got := rowsOf(bankPreview(w, mum, bankFile(bankCSVLine(text, "-5"))))[0]["description"].(string)
	if strings.Contains(got, "CH56") || strings.Contains(got, "1234") || got != "Zahlung an Muster" {
		t.Errorf("%q", got)
	}
}

func TestUnknownIbanIsAnError(t *testing.T) {
	w, mum := bankMum(t)
	content := bankFile(bankCSVLine("Zahlung Muster", "-5", "", strings.ReplaceAll(jointCH, " ", "")))
	row := rowsOf(bankPreview(w, mum, content))[0]
	want := []string{"No account has the IBAN " + jointCH + " (add it to the account in Settings)"}
	if row["status"] != "error" || !reflect.DeepEqual(errorsOf(row), want) {
		t.Errorf("%v", row)
	}
	bankRun(w, mum, content).Want(400)
}

func TestIbanOfUnwritableAccount(t *testing.T) {
	w, mum := bankMum(t)
	dad := w.Register("dad", "PARENT").Headers
	ibanAccount(w, dad, "Dad bank", jointCH)
	w.Client(dad).Put(base+"/shares/"+w.UserID(mum, "mum"), M{"level": "VIEW"}).Want(200)
	row := rowsOf(bankPreview(w, mum, bankFile(bankCSVLine("Zahlung Muster", "-5", "", jointCH))))[0]
	if row["status"] != "error" || !strings.Contains(errorsOf(row)[0], "No account has the IBAN") {
		t.Errorf("%v", row)
	}
}

func TestChildCannotUploadBankFile(t *testing.T) {
	w, _ := bankMum(t)
	teen := w.Register("teen", "CHILD").Headers
	wantDetail(t, sendFile(w, teen, previewPath, "receipts.csv", bankFile(bankCSVLine("Zahlung Muster", "-5"))),
		403, "Only parents can import bank statements")
}

func TestZeroAmountSkipped(t *testing.T) {
	w, mum := bankMum(t)
	result := bankPreview(w, mum, bankFile(bankCSVLine("Zinsabschluss", "0.0"), bankCSVLine("Zahlung Muster", "-5")))
	wantValues(t, rowsOf(result)[0], M{"status": "skipped", "note": "Amount 0, not booked"})
	wantValues(t, result, M{"ok": 1.0, "skipped": 1.0})
	if n := importedCount(t, bankRun(w, mum, bankFile(bankCSVLine("Zinsabschluss", "0.0")))); n != 0 {
		t.Errorf("%v", n)
	}
}

func cp1252(t testing.TB, text string) string {
	t.Helper()
	out, err := charmap.Windows1252.NewEncoder().String(text)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWindows1252File(t *testing.T) {
	w, mum := bankMum(t)
	row := rowsOf(bankPreview(w, mum, cp1252(t, bankFile(bankCSVLine("Übertrag auf Sparkonto", "-50")))))[0]
	wantValues(t, row, M{"status": "ok", "description": "Übertrag auf Sparkonto"})
	other := cp1252(t, "date,account,category,amount\n2026-09-01,Bäckerei,Unsorted,5\n")
	sendFile(w, mum, previewPath, "receipts.csv", other).Want(400)
}

func TestReferenceMatchesConverter(t *testing.T) {
	// tools/converters/bank.py: "bank:" + sha256 of the raw iban|booked at|text|amount|balance, first 16 hex
	w, mum := bankMum(t)
	raw := bankCSVLine("Zahlung Muster", "-5.5")
	digest := sha256.Sum256([]byte(strings.Join(strings.Split(raw, ";")[:5], "|")))
	row := rowsOf(bankPreview(w, mum, bankFile(raw)))[0]
	if want := "bank:" + hex.EncodeToString(digest[:])[:16]; row["reference"] != want {
		t.Errorf("%v, want %s", row["reference"], want)
	}
}

func TestOverlapIsDuplicate(t *testing.T) {
	w, mum := bankMum(t)
	first := []string{bankCSVLine("Zahlung Muster", "-5"), bankCSVLine("Gutschrift Muster", "20", "2026-09-02")}
	if n := importedCount(t, bankRun(w, mum, bankFile(first...))); n != 2 {
		t.Errorf("%v", n)
	}
	result := bankPreview(w, mum, bankFile(append(first, bankCSVLine("Zahlung Beispiel", "-7", "2026-09-03"))...))
	wantValues(t, result, M{"ok": 1.0, "duplicates": 2.0})
	if n := importedCount(t, bankRun(w, mum, bankFile(first...))); n != 0 {
		t.Errorf("%v", n)
	}
}

func rowValues(row map[string]any, keys ...string) []any {
	out := []any{}
	for _, k := range keys {
		out = append(out, row[k])
	}
	return out
}

func TestRulesAndFallback(t *testing.T) {
	w, mum := bankMum(t)
	w.Client(mum).Post(importRulesPath, M{"text": "MUSTER", "category_id": w.CategoryID("Groceries")}).Want(200)
	rows := rowsOf(bankPreview(w, mum, bankFile(
		bankCSVLine("Einkauf TWINT Muster Stans", "-5"), bankCSVLine("Zahlung Beispiel", "-7"), bankCSVLine("Zins", "1"))))
	for i, want := range [][]any{
		{"Groceries", "rule", "MUSTER"}, {"Unsorted", "fallback", nil}, {"Other Income", "fallback", nil},
	} {
		if got := rowValues(rows[i], "category", "source", "rule"); !reflect.DeepEqual(got, want) {
			t.Errorf("%d: %v", i, got)
		}
	}
}

func TestChangeSource(t *testing.T) {
	w, mum := bankMum(t)
	row := rowsOf(bankPreview(w, mum, bankFile(bankCSVLine("Zahlung Beispiel", "-7")),
		changesField(t, "changes", M{"2": change("Clothing")})))[0]
	wantValues(t, row, M{"category": "Clothing", "source": "change"})
}

func TestBankTransferRule(t *testing.T) {
	w, mum := bankMum(t)
	w.Client(mum).Post(importRulesPath, M{"text": "Übertrag", "category_id": w.CategoryID("Transfer")}).Want(200)
	row := rowsOf(bankPreview(w, mum, bankFile(bankCSVLine("Übertrag auf Sparkonto", "-50"))))[0]
	wantValues(t, row, M{"category": "Transfer", "direction": "out", "status": "ok"})
}

func TestBalanceCheck(t *testing.T) {
	w, mum := bankMum(t)
	household := w.Client(mum).Get(accountsPath).Want(200).List()[0]["id"]
	content := bankFile(
		bankCSVLine("Zahlung Muster", "-5", "2026-09-02", "", "995.0"),
		bankCSVLine("Gutschrift Muster", "20", "2026-09-01", "", "1000.0"),
	)
	got := sub(bankPreview(w, mum, content), "balances")
	want := []map[string]any{{"account_id": household, "account": "Household", "file_balance": 995.0, "app_balance": 15.0}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestNormalCsvUnchanged(t *testing.T) {
	w, mum := bankMum(t)
	result := bankPreview(w, mum, "date,account,category,amount\n2026-09-01,Household,Groceries,5\n")
	if rowsOf(result)[0]["source"] != nil || result["balances"] != nil {
		t.Errorf("%v", result)
	}
}
