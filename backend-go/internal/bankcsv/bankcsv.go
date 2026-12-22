// Package bankcsv is bank_csv.py: a bank account's CSV export (Raiffeisen: IBAN;Booked At;Text;Credit/Debit Amount;
// Balance;Valuta Date) as import rows.
//
// Each line becomes an ordinary import row: the account is found by its IBAN in the import (package importer), the
// category starts as the fallback (Unsorted / Other Income) for rules and the AI to replace. The text cleaning and the
// reference are the same as in tools/converters/bank.py, so a converted file and the raw one are the same rows. The
// reference recognises a line that was imported before, so it has to be Python's to the last character.
package bankcsv

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/db/stored"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/ibans"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/money"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/swisstime"
)

var columns = []string{"iban", "booked at", "text", "credit/debit amount"}

const (
	// The seed's names of the fallbacks, which the import's category lookup knows in every language
	fallbackOut, fallbackIn = "Unsorted", "Other Income"
	maxText                 = 200
)

// Fields are the values of an import row, as texts (import_api.FIELDS, in their order).
type Fields struct {
	Date        string `json:"date"`
	Account     string `json:"account"`
	Owner       string `json:"owner"`
	Category    string `json:"category"`
	Amount      string `json:"amount"`
	Direction   string `json:"direction"`
	Description string `json:"description"`
	For         string `json:"for"`
	Shared      string `json:"shared"`
	Item        string `json:"item"`
	Reference   string `json:"reference"`
}

// Row is one line of a file.
type Row struct {
	Fields
	// Line is the CSV line, or the position in a JSON list
	Line int
	// What a bank line has besides: its IBAN (compact), its days (nil if unreadable), its balance, and whether its
	// amount is 0
	Bank           bool
	IBAN           string
	Booked, Valuta *stored.Date
	Balance        *float64
	Skip           bool
}

// The bytes Windows-1252 has no character for
var undefined = map[byte]bool{0x81: true, 0x8d: true, 0x8f: true, 0x90: true, 0x9d: true}

// Decode is the file as text: UTF-8 (with or without BOM), or Windows-1252 for a bank export; false if neither.
func Decode(data []byte) (string, bool) {
	if utf8.Valid(data) {
		return strings.TrimPrefix(string(data), "\ufeff"), true
	}
	var out strings.Builder
	out.Grow(len(data))
	for _, b := range data {
		if undefined[b] {
			out.WriteRune(utf8.RuneError)
		} else {
			out.WriteRune(charmap.Windows1252.DecodeByte(b))
		}
	}
	return out.String(), IsBank(out.String())
}

// IsBank says whether the first line names the columns of a bank export.
func IsBank(text string) bool {
	line, _, _ := strings.Cut(text, "\n")
	header := strings.Split(line, ";")
	for i, column := range header {
		header[i] = pytext.Key(column)
	}
	return !slices.ContainsFunc(columns, func(c string) bool { return !slices.Contains(header, c) })
}

// Python's whitespace (str.isspace, which re's \s matches), and its word characters (\w)
const (
	space = `\t\n\v\f\r \x1c-\x1f\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`
	word  = `\p{L}\p{N}_`
)

var (
	// "Einkauf <merchant> 06.09.2026, 08:45, Debit Mastercard-Nr. 123456xxxxxx1234"
	card = regexp.MustCompile(`^Einkauf (.+?) (\p{Nd}{2}\.\p{Nd}{2}\.\p{Nd}{4}), (\p{Nd}{2}:\p{Nd}{2}),?` +
		`(?: [` + word + ` -]*?-Nr\. ?[^` + space + `]*)?$`)
	cardNumber = regexp.MustCompile(`,? *(?:Debit )?[` + word + `-]*-Nr\. ?[^` + space + `]*`)
	spaces     = regexp.MustCompile(`[` + space + `]+`)
)

// When is the purchase's day and time of a card line, in Switzerland.
type When struct{ Year, Month, Day, Hour, Minute int }

// number of the digits of any script.
func number(text string) int {
	n := 0
	for _, r := range text {
		d, _ := pytext.Digit(r)
		n = n*10 + int(d)
	}
	return n
}

// What strptime takes for two digits of "%d", "%m", "%H" and "%M"
var (
	dayText    = regexp.MustCompile(`^(3[01]|[12]\p{Nd}|0[1-9])$`)
	monthText  = regexp.MustCompile(`^(1[0-2]|0[1-9])$`)
	hourText   = regexp.MustCompile(`^(2[0-3]|[01]\p{Nd})$`)
	minuteText = regexp.MustCompile(`^[0-5]\p{Nd}$`)
)

// purchase is the day and time a card line names; an error where Python's strptime raises one (and the import fails).
func purchase(day, clock string) (*When, error) {
	d := strings.Split(day, ".")
	t := strings.Split(clock, ":")
	if !dayText.MatchString(d[0]) || !monthText.MatchString(d[1]) || !hourText.MatchString(t[0]) ||
		!minuteText.MatchString(t[1]) {
		return nil, fmt.Errorf("a card line with no day or time")
	}
	when := &When{number(d[2]), number(d[1]), number(d[0]), number(t[0]), number(t[1])}
	at := time.Date(when.Year, time.Month(when.Month), when.Day, 0, 0, 0, 0, time.UTC)
	if when.Year < 1 || at.Day() != when.Day {
		return nil, fmt.Errorf("a card line with a day its month doesn't have")
	}
	return when, nil
}

// Clean is the description, and the purchase's day and time of a card line: card numbers and IBANs never reach the app.
func Clean(text string) (string, *When, error) {
	if m := card.FindStringSubmatch(text); m != nil {
		when, err := purchase(m[2], m[3])
		return pytext.Strip(spaces.ReplaceAllString(m[1], " ")), when, err
	}
	without := withoutIBANs(cardNumber.ReplaceAllString(text, ""))
	return pytext.Strip(spaces.ReplaceAllString(without, " ")), nil, nil
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }

func capital(c byte) bool { return c >= 'A' && c <= 'Z' }

func capitalOrDigit(c byte) bool { return capital(c) || c >= '0' && c <= '9' }

// boundary says that no word character follows at.
func boundary(s string, at int) bool {
	r, _ := utf8.DecodeRuneInString(s[at:])
	return at == len(s) || !isWord(r)
}

// run says that n characters of an IBAN stand at at.
func run(s string, at, n int) bool {
	if at+n > len(s) {
		return false
	}
	for i := at; i < at+n; i++ {
		if !capitalOrDigit(s[i]) {
			return false
		}
	}
	return true
}

// ibanEnd is where the IBAN goes on to from at, after groups of four so far: `(?: ?[A-Z0-9]{4}){3,7}` and
// `(?: ?[A-Z0-9]{1,3})?\b`, tried in the order Python's regular expression tries them; -1 where there is none.
func ibanEnd(s string, at, groups int) int {
	starts := []int{at}
	if at < len(s) && s[at] == ' ' {
		starts = []int{at + 1, at}
	}
	if groups < 7 {
		for _, from := range starts {
			if run(s, from, 4) {
				if end := ibanEnd(s, from+4, groups+1); end >= 0 {
					return end
				}
			}
		}
	}
	if groups < 3 {
		return -1
	}
	for _, from := range starts {
		for n := 3; n > 0; n-- {
			if run(s, from, n) && boundary(s, from+n) {
				return from + n
			}
		}
	}
	if boundary(s, at) {
		return at
	}
	return -1
}

// withoutIBANs takes the IBANs out: `\b[A-Z]{2}\d{2}...\b` with Python's words and digits, which Go's \b and \d
// don't have.
func withoutIBANs(s string) string {
	var out strings.Builder
	copied, before := 0, rune(0)
	for at := 0; at < len(s); {
		r, size := utf8.DecodeRuneInString(s[at:])
		if !isWord(before) && at+2 < len(s) && capital(s[at]) && capital(s[at+1]) {
			next, digits := at+2, 0
			for ; digits < 2 && next < len(s); digits++ {
				d, n := utf8.DecodeRuneInString(s[next:])
				if !unicode.IsDigit(d) {
					break
				}
				next += n
			}
			if digits == 2 {
				if end := ibanEnd(s, next, 0); end >= 0 {
					out.WriteString(s[copied:at])
					copied = end
					before, _ = utf8.DecodeLastRuneInString(s[:end])
					at = end
					continue
				}
			}
		}
		before, at = r, at+size
	}
	out.WriteString(s[copied:])
	return out.String()
}

// Number is a number of the bank's, with apostrophes between its thousands; false if it is none.
func Number(text string) (money.Decimal, bool) {
	return money.ParseDecimal(strings.NewReplacer("'", "", "’", "").Replace(text))
}

// bookedDay is the day of "2026-09-01 00:00:00.0"; nil if there is none.
func bookedDay(value string) *stored.Date {
	day, _, _ := strings.Cut(value, " ")
	t, ok := pytext.FromISO(day)
	if !ok {
		return nil
	}
	y, m, d := t.Wall.Date()
	return &stored.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC)}
}

// isoformat is datetime.combine(day, time, tzinfo=Europe/Zurich).isoformat().
func isoformat(w When) string {
	wall := time.Date(w.Year, time.Month(w.Month), w.Day, w.Hour, w.Minute, 0, 0, time.UTC)
	zurich := swisstime.Zone()
	offsetAt := func(t time.Time) int {
		_, offset := t.In(zurich).Zone()
		return offset
	}
	// fold=0: of a time that comes twice the first; of one that is skipped the offset before
	before, after := offsetAt(wall.Add(-24*time.Hour)), offsetAt(wall.Add(24*time.Hour))
	offset := before
	if offsetAt(wall.Add(-time.Duration(before)*time.Second)) != before &&
		offsetAt(wall.Add(-time.Duration(after)*time.Second)) == after {
		offset = after
	}
	sign, seconds := "+", offset
	if offset < 0 {
		sign, seconds = "-", -offset
	}
	zone := fmt.Sprintf("%s%02d:%02d", sign, seconds/3600, seconds/60%60)
	if seconds%60 != 0 {
		zone += fmt.Sprintf(":%02d", seconds%60)
	}
	return wall.Format("2006-01-02T15:04:05") + zone
}

// Rows is one import row per line of a bank export, the first keep of them. Values that can't be read stay as they are,
// for the import to report. An error is what makes Python fail: a broken CSV, or a card line with a day there is none
// of, wherever in the file it is.
func Rows(text string, keep int) ([]Row, error) {
	reader := NewReader(text, ';')
	header, _, err := reader.Next()
	if err != nil {
		return nil, err
	}
	for i, column := range header {
		header[i] = pytext.Key(column)
	}
	out := []Row{}
	for {
		values, more, err := reader.Next()
		if err != nil {
			return nil, err
		}
		if !more {
			return out, nil
		}
		if !slices.ContainsFunc(values, func(v string) bool { return pytext.Strip(v) != "" }) {
			continue
		}
		raw := map[string]string{}
		for i := range min(len(header), len(values)) {
			raw[header[i]] = pytext.Strip(values[i])
		}
		// Past the limit only the errors count: a small file of very many lines costs no memory
		if len(out) >= keep {
			if _, _, err := Clean(raw["text"]); err != nil {
				return nil, err
			}
			continue
		}
		line, err := rowOf(raw, reader.Line)
		if err != nil {
			return nil, err
		}
		out = append(out, line)
	}
}

func rowOf(raw map[string]string, line int) (Row, error) {
	text := raw["credit/debit amount"]
	amount, isAmount := Number(text)
	day := bookedDay(raw["booked at"])
	description, when, err := Clean(raw["text"])
	if err != nil {
		return Row{}, err
	}
	out := Row{Line: line, Bank: true, IBAN: ibans.Compact(raw["iban"]), Booked: day, Skip: isAmount && amount.Sign() == 0}
	switch {
	case when != nil:
		out.Date = isoformat(*when)
	case day != nil:
		out.Date = day.Format("2006-01-02")
	default:
		out.Date = raw["booked at"]
	}
	out.Amount, out.Category = text, fallbackOut
	if isAmount {
		out.Amount = amount.Abs().Fixed2()
		if amount.Sign() > 0 {
			out.Category = fallbackIn
		}
	}
	out.Description = pytext.Cut(description, maxText)
	digest := sha256.Sum256([]byte(strings.Join([]string{
		raw["iban"], raw["booked at"], raw["text"], raw["credit/debit amount"], raw["balance"],
	}, "|")))
	out.Reference = "bank:" + hex.EncodeToString(digest[:])[:16]
	if raw["valuta date"] != "" {
		out.Valuta = bookedDay(raw["valuta date"])
	}
	if balance, ok := Number(raw["balance"]); ok {
		f := balance.Float()
		out.Balance = &f
	}
	return out, nil
}
