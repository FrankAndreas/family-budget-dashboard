// Package migros is migros_csv.py and migros_import.py: the Migros receipt export ("Kassenbeleg", from Cumulus) and its
// import, one booking per receipt with its articles as lines.
//
// A receipt is the rows with the same date, time, store, till and transaction number. Each row's "Umsatz" is what was
// paid for it. Till corrections (an article cancelled and scanned again) are added up per article; Cumulus vouchers stay
// as lines with a negative amount; rows of points only (amount 0) are dropped. The key recognises a receipt imported
// before, also under Python, so it has to be Python's to the last character.
package migros

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/bankcsv"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/messages"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

const header = "Datum;Zeit;Filiale;Kassennummer;Transaktionsnummer;Artikel;Menge;Aktion;Umsatz"

// IsMigros says whether the first line names the columns of the export.
func IsMigros(text string) bool {
	first, _, _ := strings.Cut(strings.TrimLeft(text, "\ufeff"), "\n")
	return pytext.Casefold(pytext.Strip(first)) == pytext.Casefold(header)
}

// Line is an article of a receipt, or a voucher.
type Line struct {
	Name   string
	Amount float64
}

// Receipt is one purchase of the file.
type Receipt struct {
	Key string
	// When is the Swiss local time on the receipt, written as if it were UTC
	When                time.Time
	Store, Till, Number string
	Lines               []Line
}

// Total is what was paid.
func (r Receipt) Total() float64 {
	amounts := make([]float64, len(r.Lines))
	for i, l := range r.Lines {
		amounts[i] = l.Amount
	}
	return money.Cents(money.Sum(amounts...))
}

var errYears = errors.New("a date outside the years 1 to 9999")

func inYears(t time.Time) error {
	if t.Year() < 1 || t.Year() > 9999 {
		return errYears
	}
	return nil
}

// UTC is the receipt's Swiss time as the naive UTC the database keeps.
func (r Receipt) UTC() (time.Time, error) {
	at := r.When.Add(-time.Duration(swisstime.Offset(r.When)) * time.Second)
	return at, inYears(at)
}

// ConverterPrefix starts the references of tools/converters/migros.py, which booked a receipt per category.
func (r Receipt) ConverterPrefix() string {
	return "migros:" + r.When.Format(time.DateOnly) + ":" + r.Store + ":" + r.Till + ":" + r.Number + ":"
}

// What Python's strptime takes for "%d.%m.%Y %H:%M:%S": its own pattern, alternatives in its order
const space = `[\t\n\v\f\r \x1c-\x1f\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

var stamp = regexp.MustCompile(`^(3[01]|[12]\p{Nd}|0[1-9]|[1-9]| [1-9])\.(1[0-2]|0[1-9]|[1-9])\.(\p{Nd}{4})` +
	space + `+(2[0-3]|[01]\p{Nd}|\p{Nd}| \p{Nd}):([0-5]\p{Nd}|\p{Nd}):(6[01]|[0-5]\p{Nd}|\p{Nd})`)

// parseTime is datetime.strptime; false where it raises ValueError.
func parseTime(text string) (time.Time, bool) {
	m := stamp.FindStringSubmatch(text)
	if m == nil || len(m[0]) != len(text) {
		return time.Time{}, false
	}
	var n [6]int
	for i := range n {
		for _, r := range m[i+1] {
			if digit, ok := pytext.Digit(r); ok {
				n[i] = n[i]*10 + int(digit)
			}
		}
	}
	day, month, year := n[0], n[1], n[2]
	out := time.Date(year, time.Month(month), day, n[3], n[4], n[5], 0, time.UTC)
	// No leap seconds, and no day its month doesn't have
	return out, year >= 1 && n[5] < 60 && out.Day() == day
}

type article struct {
	name  string
	total money.Decimal
}

type gathered struct {
	receipt Receipt
	// Per article (compared by norm), in the order of the file
	articles []article
	at       map[string]int
}

// Read is the file's receipts, newest first. A row with a bad date, time or amount is a 400 naming its line; an error
// without an answer is what makes Python fail (a broken CSV).
func Read(ctx context.Context, text string) ([]Receipt, error) {
	reader := bankcsv.NewReader(strings.TrimLeft(text, "\ufeff"), ';')
	if _, _, err := reader.Next(); err != nil {
		return nil, err
	}
	found := map[string]*gathered{}
	order := []*gathered{}
	for {
		values, more, err := reader.Next()
		if err != nil {
			return nil, err
		}
		if !more {
			break
		}
		if !slices.ContainsFunc(values, func(v string) bool { return pytext.Strip(v) != "" }) {
			continue
		}
		invalid := func() ([]Receipt, error) {
			return nil, messages.Error(ctx, http.StatusBadRequest, "migros_line_invalid",
				messages.Args{"line": reader.Line})
		}
		if len(values) < 9 {
			return invalid()
		}
		var v [9]string
		for i := range v {
			v[i] = pytext.Strip(values[i])
		}
		day, clock, store, till, number, name, quantity, paid := v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[8]
		// As the converter reads them: no time is midnight, amounts may have thousands apostrophes
		if clock == "" {
			clock = "00:00:00"
		}
		amount, isAmount := bankcsv.Number(paid)
		when, isTime := parseTime(day + " " + clock)
		if !isAmount || !isTime {
			return invalid()
		}
		key := fmt.Sprintf("migros:%s:%s:%s:%s:%s", day, clock, store, till, number)
		g := found[key]
		if g == nil {
			g = &gathered{
				receipt: Receipt{Key: key, When: when, Store: store, Till: till, Number: number}, at: map[string]int{},
			}
			found[key], order = g, append(order, g)
		}
		// A voucher (quantity 0, an amount) is a line of its own each time; articles add up (till corrections)
		merge := pytext.Key(name)
		if count, ok := bankcsv.Number(quantity); ok && count.Sign() == 0 && amount.Sign() != 0 {
			merge = fmt.Sprintf("%s#%d", merge, len(g.articles))
		}
		i, known := g.at[merge]
		if !known {
			i = len(g.articles)
			g.at[merge], g.articles = i, append(g.articles, article{name: name})
		}
		g.articles[i].total = g.articles[i].total.Add(amount)
	}
	out := make([]Receipt, len(order))
	for i, g := range order {
		out[i] = g.receipt
		for _, a := range g.articles {
			if a.total.Sign() == 0 {
				continue
			}
			value := money.Cents(a.total.Float())
			// No answer and no column takes such a number: Python fails too
			if math.IsInf(value, 0) {
				return nil, errors.New("an amount too large")
			}
			out[i].Lines = append(out[i].Lines, Line{a.name, value})
		}
	}
	slices.SortStableFunc(out, func(a, b Receipt) int { return b.When.Compare(a.When) })
	return out, nil
}
