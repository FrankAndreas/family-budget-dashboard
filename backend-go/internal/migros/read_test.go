package migros_test

// tests/test_migros_csv.py: the Migros receipt export ("Kassenbeleg") read into receipts. Invented stores and articles
// only.

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/i18n"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/migros"
)

const header = "Datum;Zeit;Filiale;Kassennummer;Transaktionsnummer;Artikel;Menge;Aktion;Umsatz"

func file(rows ...string) string { return header + "\n" + strings.Join(rows, "\n") + "\n" }

func english() context.Context { return i18n.With(context.Background(), i18n.EN) }

func read(t *testing.T, text string) []migros.Receipt {
	t.Helper()
	found, err := migros.Read(english(), text)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func at(y int, m time.Month, d, h, min, s int) time.Time {
	return time.Date(y, m, d, h, min, s, 0, time.UTC)
}

func TestIsMigros(t *testing.T) {
	if !migros.IsMigros("\ufeff" + header + "\r\n12.09.2026;...") {
		t.Error("not taken")
	}
	if migros.IsMigros("IBAN;Booked At;Text;Credit/Debit Amount;Balance;Valuta Date\n") {
		t.Error("taken")
	}
}

func TestReceiptsGroupedAndCleaned(t *testing.T) {
	found := read(t, file(
		"12.09.2026;11:35:25;Filiale Muster;270;133;Karotten;2;0.00;3.90",
		"12.09.2026;11:35:25;Filiale Muster;270;133;Karotten;-2;0.00;-3.90",
		"12.09.2026;11:35:25;Filiale Muster;270;133;Karotten;1;0.00;1.95",
		"12.09.2026;11:35:25;Filiale Muster;270;133;Brot;1;0.00;3.50",
		"12.09.2026;11:35:25;Filiale Muster;270;133;brot ;1;0.00;3.50",
		"12.09.2026;11:35:25;Filiale Muster;270;133;Milch;0.424;0.10;1.95",
		"12.09.2026;11:35:25;Filiale Muster;270;133;Bonus-Coupon 2x;1;0;0",
		"12.09.2026;11:35:25;Filiale Muster;270;133;CUM10x Pkt Brot;1;0;0",
		"12.09.2026;11:35:25;Filiale Muster;270;133;CUMULUS BON 5.-;0;0;-5.00",
		"05.09.2026;10:42:10;Beispiel Markt;267;14;Zahnpasta;1;0.00;6.95",
		"12.09.2026;09:01:00;Filiale Muster;002;84;Seife;1;0.00;2.40",
	))
	keys := []string{}
	for _, r := range found {
		keys = append(keys, r.Key)
	}
	want := []string{
		"migros:12.09.2026:11:35:25:Filiale Muster:270:133",
		"migros:12.09.2026:09:01:00:Filiale Muster:002:84",
		"migros:05.09.2026:10:42:10:Beispiel Markt:267:14",
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("%v", keys)
	}
	first := found[0]
	if !first.When.Equal(at(2026, 9, 12, 11, 35, 25)) || first.Store != "Filiale Muster" {
		t.Errorf("%v %s", first.When, first.Store)
	}
	items := []migros.Line{{"Karotten", 1.95}, {"Brot", 7.0}, {"Milch", 1.95}, {"CUMULUS BON 5.-", -5.0}}
	if !reflect.DeepEqual(first.Lines, items) {
		t.Errorf("%v", first.Lines)
	}
	if first.Total() != 5.9 || found[2].Total() != 6.95 {
		t.Errorf("%v %v", first.Total(), found[2].Total())
	}
}

func TestBadAmountNamesTheLine(t *testing.T) {
	_, err := migros.Read(english(), file("12.09.2026;11:35:25;Filiale Muster;270;133;Brot;1;0.00;abc"))
	var refusal *apierr.Error
	if !errors.As(err, &refusal) || refusal.Status != http.StatusBadRequest || !strings.Contains(refusal.Error(), "2") {
		t.Errorf("%v", err)
	}
}

func TestAmountsAndTimesLikeTheConverter(t *testing.T) {
	found := read(t, file(
		"12.09.2026;11:35:25;Filiale Muster;270;133;Velo;1;0.00;1'234.50",
		"13.09.2026;;Filiale Muster;270;134;Brot;1;0.00;3.50",
	))
	if len(found) != 2 || !found[0].When.Equal(at(2026, 9, 13, 0, 0, 0)) || found[0].Total() != 3.5 ||
		!found[1].When.Equal(at(2026, 9, 12, 11, 35, 25)) || found[1].Total() != 1234.5 {
		t.Errorf("%v", found)
	}
	if _, err := migros.Read(english(), file("12.09.2026;11:35:25;Filiale Muster;270;133;Brot;1;0.00;NaN")); err == nil {
		t.Error("NaN read")
	}
}

func TestEachVoucherIsItsOwnLine(t *testing.T) {
	found := read(t, file(
		"12.09.2026;11:35:25;Filiale Muster;270;133;Brot;1;0.00;30.00",
		"12.09.2026;11:35:25;Filiale Muster;270;133;CUMULUS BON 5.-;0;0;-5.00",
		"12.09.2026;11:35:25;Filiale Muster;270;133;CUMULUS BON 5.-;0;0;-5.00",
	))
	want := []migros.Line{{"Brot", 30.0}, {"CUMULUS BON 5.-", -5.0}, {"CUMULUS BON 5.-", -5.0}}
	if len(found) != 1 || !reflect.DeepEqual(found[0].Lines, want) {
		t.Errorf("%v", found)
	}
}
